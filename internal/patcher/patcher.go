package patcher

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/rhysd/actionlint"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
)

// PatchResult contains the verified patched YAML bytes, git-style unified diff, and diff hygiene metrics.
type PatchResult struct {
	PatchedYAML []byte
	UnifiedDiff string
	Stats       DiffStats
}

// Engine applies surgical line/byte-preserving YAML mutations and enforces the 4-compiler verification gate.
type Engine struct {
	analyzerEngine *analyzer.Engine
}

// NewEngine creates a surgical YAML patcher wired to an analyzer Engine for Getafix efficacy re-verification.
func NewEngine(ae *analyzer.Engine) *Engine {
	if ae == nil {
		ae = analyzer.NewDefaultEngine()
	}
	return &Engine{analyzerEngine: ae}
}

// PatchAndVerify applies a surgical mutation for `finding.Patch` and runs the 4-stage Copilot Autofix / SapFix gate:
//  1. Comment-preserving surgical line/byte splice (preserving CRLF or LF and inline `# comments`)
//  2. `actionlint` + `mvdan/sh` schema & expression non-regression check
//  3. `astutil.VerifyNoSecurityRegression` (`findings(after) ⊆ findings(before)`)
//  4. `VerifyDiffHygiene` (`0` deleted comments, `<= 4` hunks) + Getafix efficacy re-analysis
func (e *Engine) PatchAndVerify(ctx context.Context, repo domain.Repository, wf domain.WorkflowFile, finding domain.Finding) (res PatchResult, err error) {
	ctx, span := obs.StartSpan(ctx, "patcher.Engine.PatchAndVerify",
		slog.String("workflow", wf.Path),
		slog.String("rule_id", string(finding.RuleID)),
		slog.String("job_id", finding.JobID),
	)
	defer span.End(&err)

	if finding.RuleID == domain.RuleConcurrencyCancel || finding.Patch.RuleID == domain.RuleConcurrencyCancel {
		if replay := finding.Evidence.Replay; replay != nil {
			if replay.ReviewReason != "" {
				return PatchResult{}, apperr.New(apperr.CodeValidationFailed, "patcher.Engine.PatchAndVerify", replay.ReviewReason)
			}
			if replay.Overlaps > 0 && !replay.HistoryChecked {
				return PatchResult{}, apperr.New(apperr.CodeValidationFailed, "patcher.Engine.PatchAndVerify", "Run another audit to review the historical jobs before considering cancellation.")
			}
		}
	}

	beforeParsed, pErr := astutil.ParseWorkflow(ctx, wf.Path, wf.RawYAML)
	if pErr != nil {
		return PatchResult{}, pErr
	}

	patchedBytes, mErr := applySurgicalPatch(wf.RawYAML, beforeParsed, finding.Patch, repo.DefaultBranch)
	if mErr != nil {
		return PatchResult{}, mErr
	}

	// Gate 1: Full YAML + actionlint + mvdan/sh AST parse & lint non-regression check.
	afterParsed, afterErr := astutil.ParseWorkflow(ctx, wf.Path, patchedBytes)
	if afterErr != nil {
		return PatchResult{}, apperr.Wrap(apperr.CodeValidationFailed, "patcher.Engine.PatchAndVerify", "patched YAML failed actionlint schema parse", afterErr)
	}
	if regErr := verifyNoNewLintErrors(beforeParsed, afterParsed); regErr != nil {
		return PatchResult{}, regErr
	}

	// Gate 2: Security non-regression check (pull_request_target, template injection, permissions).
	if secErr := astutil.VerifyNoSecurityRegression(beforeParsed, afterParsed); secErr != nil {
		return PatchResult{}, secErr
	}

	// Gate 3: Unified diff & zero-deleted-comments hygiene check.
	uDiff, stats := BuildUnifiedDiff(wf.Path, wf.RawYAML, patchedBytes)
	if hygErr := VerifyDiffHygiene(stats); hygErr != nil {
		return PatchResult{}, hygErr
	}

	// Gate 4: Meta Getafix Efficacy Check — re-run analyzer statically on patched YAML to ensure the static issue vanished.
	if isStaticallyVerifiableRule(finding.RuleID) {
		reFindings, reErr := e.analyzerEngine.Analyze(ctx, &analyzer.AnalysisInput{
			Repo:              repo,
			Workflow:          domain.WorkflowFile{Path: wf.Path, RawYAML: patchedBytes},
			Parsed:            afterParsed,
			IncludeBelowFloor: true,
		})
		if reErr != nil {
			return PatchResult{}, reErr
		}
		for _, rf := range reFindings {
			if rf.RuleID == finding.RuleID && rf.JobID == finding.JobID {
				return PatchResult{}, apperr.New(apperr.CodeValidationFailed, "patcher.Engine.PatchAndVerify",
					"efficacy check failed: finding "+string(finding.RuleID)+" still present after patch")
			}
		}
	}

	span.AddAttr(slog.Int("added_lines", stats.AddedLines), slog.Int("removed_lines", stats.RemovedLines))
	return PatchResult{
		PatchedYAML: patchedBytes,
		UnifiedDiff: uDiff,
		Stats:       stats,
	}, nil
}

func isStaticallyVerifiableRule(r domain.RuleID) bool {
	switch r {
	case domain.RuleConcurrencyCancel,
		domain.RuleDuplicatePushPRTrigger,
		domain.RuleMissingDepCache,
		domain.RuleMissingDockerGHACache,
		domain.RuleMissingJobTimeout,
		domain.RuleArtifactRetentionBloat,
		domain.RuleMacOSWindowsOverkill,
		domain.RuleARM64RunnerArbitrage:
		return true
	default:
		return false
	}
}

func verifyNoNewLintErrors(before, after *astutil.ParsedWorkflow) error {
	beforeMsgs := make(map[string]bool, len(before.LintErrors))
	for _, e := range before.LintErrors {
		// Ignore line numbers because inserting lines shifts downstream line indices.
		beforeMsgs[e.Kind+"|"+e.Message] = true
	}
	for _, e := range after.LintErrors {
		// Allow benign shellcheck binary-not-installed informational messages if any.
		if e.Kind == "shellcheck" && strings.Contains(e.Message, "executable file not found") {
			continue
		}
		if !beforeMsgs[e.Kind+"|"+e.Message] {
			return apperr.New(apperr.CodeValidationFailed, "patcher.verifyNoNewLintErrors",
				fmt.Sprintf("patch introduced actionlint error [%s]: %s", e.Kind, e.Message))
		}
	}
	return nil
}

// applySurgicalPatch performs line/column surgical edits on raw YAML while preserving original EOLs (`\r\n` vs `\n`),
// blank lines, quoting styles, and every single comment line.
func applySurgicalPatch(raw []byte, pw *astutil.ParsedWorkflow, spec domain.PatchSpec, defaultBranch string) ([]byte, error) {
	const op = "patcher.applySurgicalPatch"
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	rawStr := string(raw)
	hasUTF8BOM := strings.HasPrefix(rawStr, "\xef\xbb\xbf")
	if hasUTF8BOM {
		rawStr = strings.TrimPrefix(rawStr, "\xef\xbb\xbf")
	}
	eol := "\n"
	if strings.Contains(rawStr, "\r\n") {
		eol = "\r\n"
	}
	trailingNewline := strings.HasSuffix(rawStr, "\n")
	norm := strings.ReplaceAll(rawStr, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	lines := strings.Split(norm, "\n")

	var patchedLines []string
	var err error

	switch spec.RuleID {
	case domain.RuleConcurrencyCancel:
		patchedLines, err = patchConcurrencyCancel(lines, pw)
	case domain.RuleDuplicatePushPRTrigger:
		branch := spec.Params["default_branch"]
		if branch == "" {
			branch = defaultBranch
		}
		patchedLines, err = patchDuplicatePushTrigger(lines, pw, branch)
	case domain.RuleMissingPathFilters:
		patchedLines, err = patchMissingPathFilters(lines, pw, spec.UseInternalPathFilter)
	case domain.RuleMissingDepCache:
		patchedLines, err = patchMissingDepCache(lines, pw, spec)
	case domain.RuleBrokenOrThrashingCache:
		patchedLines, err = patchBrokenCache(lines, pw, spec)
	case domain.RuleMissingDockerGHACache:
		patchedLines, err = patchMissingDockerCache(lines, pw, spec)
	case domain.RuleMissingJobTimeout:
		patchedLines, err = patchJobTimeout(lines, pw, spec)
	case domain.RuleArtifactRetentionBloat:
		patchedLines, err = patchArtifactRetention(lines, pw, spec)
	case domain.RuleMacOSWindowsOverkill, domain.RuleARM64RunnerArbitrage, domain.RuleOversizedRunnerRightsize:
		patchedLines, err = patchJobRunsOn(lines, pw, spec.TargetJobID, spec.RecommendedRunner)
	case domain.RuleShallowCheckoutOpt:
		patchedLines, err = patchShallowCheckout(lines, pw, spec)
	case domain.RuleCriticalPathParallelShard:
		patchedLines, err = patchRemoveNeedsEdge(lines, pw, spec.TargetJobID)
	default:
		return nil, apperr.New(apperr.CodeInvalidInput, op, "unsupported auto-patch rule: "+string(spec.RuleID))
	}
	if err != nil {
		return nil, err
	}

	out := strings.Join(patchedLines, eol)
	if trailingNewline {
		out += eol
	}
	if hasUTF8BOM {
		out = "\xef\xbb\xbf" + out
	}
	return []byte(out), nil
}

// 1. Patch CONCURRENCY_CANCEL: Insert safe PR-scoped concurrency block immediately before `jobs:`.
func patchConcurrencyCancel(lines []string, pw *astutil.ParsedWorkflow) ([]string, error) {
	if reason := analyzer.ConcurrencyReviewReason(pw); reason != "" {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchConcurrencyCancel", reason)
	}
	// Workflow display names can collide. Use the actual file path as the namespace.
	pathID := sha256.Sum256([]byte(pw.Path))
	jobsIdx := findTopLevelKeyLine(lines, "jobs")
	if jobsIdx < 0 {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchConcurrencyCancel", "could not locate top-level jobs: key")
	}
	block := []string{
		"concurrency:",
		fmt.Sprintf("  group: trimci-%x-pr-${{ github.event.pull_request.number || github.run_id }}", pathID[:8]),
		"  cancel-in-progress: ${{ github.event_name == 'pull_request' }}",
		"",
	}
	return insertBeforeLine(lines, jobsIdx, block), nil
}

// 2. Patch DUPLICATE_PUSH_PR_TRIGGER: Scope `on.push` strictly to `[defaultBranch]`.
func patchDuplicatePushTrigger(lines []string, pw *astutil.ParsedWorkflow, defaultBranch string) ([]string, error) {
	pushEv := pw.FindWebhookEvent("push")
	if pushEv == nil || pushEv.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchDuplicatePushTrigger", "missing push event AST position")
	}

	onIdx := findTopLevelKeyLine(lines, "on")
	if onIdx >= 0 {
		trimmedOn := strings.TrimSpace(stripInlineComment(lines[onIdx]))
		// Handle compact inline `on: [push, pull_request]` syntax cleanly!
		if strings.HasPrefix(trimmedOn, "on:") && strings.Contains(trimmedOn, "[") {
			// A compact rewrite must never silently remove dispatch or other events.
			for _, ev := range pw.Workflow.On {
				if ev.EventName() != "push" && ev.EventName() != "pull_request" {
					return nil, apperr.New(apperr.CodeValidationFailed, "patcher.trigger", "additional workflow triggers require manual review")
				}
			}
			comment := extractTrailingComment(lines[onIdx])
			header := "on:"
			if comment != "" {
				header += " " + comment
			}
			replacement := []string{
				header,
				"  push:",
				fmt.Sprintf("    branches: [%s]", defaultBranch),
				"  pull_request:",
			}
			out := make([]string, 0, len(lines)+3)
			out = append(out, lines[:onIdx]...)
			out = append(out, replacement...)
			out = append(out, lines[onIdx+1:]...)
			return out, nil
		}
	}

	pushLineIdx := pushEv.Pos.Line - 1
	indent := leadingSpaces(lines[pushLineIdx])
	childIndent := indent + "  "

	// If push already had a `branches:` wildcard line immediately under `push:`, replace that line in-place.
	if pushEv.Branches != nil && pushEv.Branches.Name != nil && pushEv.Branches.Name.Pos != nil {
		bIdx := pushEv.Branches.Name.Pos.Line - 1
		bIndent := leadingSpaces(lines[bIdx])
		comment := extractTrailingComment(lines[bIdx])
		newLine := fmt.Sprintf("%sbranches: [%s]", bIndent, defaultBranch)
		if comment != "" {
			newLine += " " + comment
		}
		// Remove multi-line `- '*'` list items directly beneath `branches:` if present.
		endIdx := bIdx + 1
		for endIdx < len(lines) {
			t := strings.TrimSpace(lines[endIdx])
			if strings.HasPrefix(t, "- ") && len(leadingSpaces(lines[endIdx])) > len(bIndent) {
				endIdx++
			} else {
				break
			}
		}
		out := make([]string, 0, len(lines))
		out = append(out, lines[:bIdx]...)
		out = append(out, newLine)
		out = append(out, lines[endIdx:]...)
		return out, nil
	}

	return insertAfterLine(lines, pushLineIdx, []string{
		fmt.Sprintf("%sbranches: [%s]", childIndent, defaultBranch),
	}), nil
}

// 3. Patch MISSING_PATH_FILTERS (Supports both `paths-ignore` AND Edge Case #1 safe Required-Check mode!)
func patchMissingPathFilters(lines []string, pw *astutil.ParsedWorkflow, useInternalGuard bool) ([]string, error) {
	prEv := pw.FindWebhookEvent("pull_request")
	if prEv == nil || prEv.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchMissingPathFilters", "missing pull_request event")
	}

	if !useInternalGuard {
		onIdx := findTopLevelKeyLine(lines, "on")
		if onIdx >= 0 && strings.Contains(stripInlineComment(lines[onIdx]), "[") {
			// Expand inline `on: [pull_request]`
			// A compact rewrite must never silently remove dispatch or other events.
			for _, ev := range pw.Workflow.On {
				if ev.EventName() != "push" && ev.EventName() != "pull_request" {
					return nil, apperr.New(apperr.CodeValidationFailed, "patcher.trigger", "additional workflow triggers require manual review")
				}
			}
			comment := extractTrailingComment(lines[onIdx])
			header := "on:"
			if comment != "" {
				header += " " + comment
			}
			var block []string
			block = append(block, header)
			if pw.HasEvent("push") {
				block = append(block, "  push:")
			}
			block = append(block,
				"  pull_request:",
				"    paths-ignore:",
				"      - '**.md'",
				"      - 'docs/**'",
			)
			out := make([]string, 0, len(lines)+5)
			out = append(out, lines[:onIdx]...)
			out = append(out, block...)
			out = append(out, lines[onIdx+1:]...)
			return out, nil
		}

		prLineIdx := prEv.Pos.Line - 1
		childIndent := leadingSpaces(lines[prLineIdx]) + "  "
		insert := []string{
			childIndent + "paths-ignore:",
			childIndent + "  - '**.md'",
			childIndent + "  - 'docs/**'",
		}
		return insertAfterLine(lines, prLineIdx, insert), nil
	}

	// Keep required checks present. Only skip work when checkout contains the
	// expected PR merge and Git can read the complete diff, including renames.
	type edit struct {
		job      *actionlint.Job
		checkout *actionlint.ExecAction
	}
	invalid := func() ([]string, error) {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchMissingPathFilters", "cannot safely guard all steps in this workflow")
	}
	var edits []edit
	for _, job := range pw.Workflow.Jobs {
		if job == nil || len(job.Steps) < 2 || job.Environment != nil || len(job.Outputs) > 0 || job.Container != nil || job.RunsOn == nil || len(job.RunsOn.Labels) != 1 || job.RunsOn.Labels[0] == nil {
			return invalid()
		}
		runner := job.RunsOn.Labels[0].Value
		if !strings.HasPrefix(runner, "ubuntu-") && !strings.HasPrefix(runner, "macos-") {
			return invalid()
		}
		for _, step := range job.Steps {
			if step == nil || step.Pos == nil || step.If != nil || (step.ID != nil && strings.EqualFold(step.ID.Value, "trimci_changes")) || !strings.HasPrefix(strings.TrimSpace(lines[step.Pos.Line-1]), "- ") {
				return invalid()
			}
		}
		act, ok := job.Steps[0].Exec.(*actionlint.ExecAction)
		if !ok || act.Uses == nil || !strings.HasPrefix(act.Uses.Value, "actions/checkout@") || act.Inputs["path"] != nil || act.Inputs["ref"] != nil || act.Inputs["repository"] != nil {
			return invalid()
		}
		if fd := act.Inputs["fetch-depth"]; fd != nil && (fd.Value == nil || (fd.Value.Value != "0" && fd.Value.Value != "2")) {
			return invalid()
		}
		edits = append(edits, edit{job, act})
	}
	if len(edits) == 0 {
		return invalid()
	}
	// Apply bottom-up so all AST positions remain valid.
	sort.Slice(edits, func(i, j int) bool { return edits[i].job.Pos.Line > edits[j].job.Pos.Line })
	for _, e := range edits {
		steps := e.job.Steps
		for i := len(steps) - 1; i >= 1; i-- {
			idx := steps[i].Pos.Line - 1
			indent := leadingSpaces(lines[idx])
			lines[idx] = indent + "  " + strings.TrimPrefix(lines[idx], indent+"- ")
			lines = insertBeforeLine(lines, idx, []string{indent + "- if: steps.trimci_changes.outputs.docs_only != 'true'"})
		}
		at := steps[1].Pos.Line - 1
		indent := leadingSpaces(lines[at])
		guard := []string{
			"- name: Check for documentation-only changes",
			"  id: trimci_changes",
			"  if: github.event_name == 'pull_request'",
			"  env:",
			"    BASE_SHA: ${{ github.event.pull_request.base.sha }}",
			"  shell: bash",
			"  run: |",
			`    [[ -n "$BASE_SHA" && "$(git rev-parse HEAD^1)" == "$BASE_SHA" ]] || exit 0`,
			`    changed=$(mktemp) || exit 0`,
			`    trap 'rm -f "$changed"' EXIT`,
			`    git diff --name-only --no-renames -z "$BASE_SHA" HEAD -- > "$changed" || exit 0`,
			`    [[ -s "$changed" ]] || exit 0`,
			`    while IFS= read -r -d '' path; do`,
			`      case "$path" in *.md|docs/*) ;; *) exit 0 ;; esac`,
			`    done < "$changed"`,
			`    echo "docs_only=true" >> "$GITHUB_OUTPUT"`,
		}
		for i := range guard {
			guard[i] = indent + guard[i]
		}
		lines = insertBeforeLine(lines, at, guard)
		if e.checkout.Inputs["fetch-depth"] == nil {
			lines = injectActionWithInputs(lines, steps[0], e.checkout, []string{"fetch-depth: 2"})
		}
	}
	return lines, nil
}

// 4. Patch MISSING_DEP_CACHE: Inject `cache: '<pm>'` into `actions/setup-*` `with:` block.
func patchMissingDepCache(lines []string, pw *astutil.ParsedWorkflow, spec domain.PatchSpec) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(spec.TargetJobID)]
	if job == nil || spec.TargetStepIndex < 0 || spec.TargetStepIndex >= len(job.Steps) {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchMissingDepCache", "invalid target job or step index")
	}
	step := job.Steps[spec.TargetStepIndex]
	act, ok := step.Exec.(*actionlint.ExecAction)
	if !ok || act.Uses == nil || act.Uses.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchMissingDepCache", "target step is not an action step")
	}

	return injectActionWithInputs(lines, step, act, []string{
		fmt.Sprintf("cache: '%s'", spec.PackageManager),
	}), nil
}

// 5. Patch BROKEN_OR_THRASHING_CACHE: Fix volatile cache key, add restore-keys, and switch to read-only restore near 10GB cliff.
func patchBrokenCache(lines []string, pw *astutil.ParsedWorkflow, spec domain.PatchSpec) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(spec.TargetJobID)]
	if job == nil || spec.TargetStepIndex < 0 || spec.TargetStepIndex >= len(job.Steps) {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchBrokenCache", "invalid target job or step index")
	}
	step := job.Steps[spec.TargetStepIndex]
	act, ok := step.Exec.(*actionlint.ExecAction)
	if !ok || act.Uses == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchBrokenCache", "target step is not actions/cache")
	}

	out := append([]string(nil), lines...)

	// If near 10GB cliff and workflow only triggers on pull_request, switch actions/cache@v4 -> actions/cache/restore@v4!
	if spec.UseReadOnlyPRCache && pw.HasEvent("pull_request") && !pw.HasEvent("push") && act.Uses.Pos != nil {
		uIdx := act.Uses.Pos.Line - 1
		out[uIdx] = strings.Replace(out[uIdx], "actions/cache@", "actions/cache/restore@", 1)
	}

	keyIn := act.Inputs["key"]
	if keyIn == nil || keyIn.Name == nil || keyIn.Name.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchBrokenCache", "missing cache key input position")
	}
	kIdx := keyIn.Name.Pos.Line - 1
	kIndent := leadingSpaces(out[kIdx])
	comment := extractTrailingComment(out[kIdx])
	fixedKey := spec.Params["fixed_key"]
	newKeyLine := fmt.Sprintf("%skey: %s", kIndent, fixedKey)
	if comment != "" {
		newKeyLine += " " + comment
	}
	out[kIdx] = newKeyLine

	if _, hasRestore := act.Inputs["restore-keys"]; !hasRestore {
		prefix := spec.Params["restore_prefix"]
		if prefix != "" {
			out = insertAfterLine(out, kIdx, []string{
				kIndent + "restore-keys: |",
				kIndent + "  " + prefix,
			})
		}
	}
	return out, nil
}

// 6. Patch MISSING_DOCKER_GHA_CACHE: Insert setup-buildx if missing + cache-from/cache-to on docker/build-push-action.
func patchMissingDockerCache(lines []string, pw *astutil.ParsedWorkflow, spec domain.PatchSpec) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(spec.TargetJobID)]
	if job == nil || spec.TargetStepIndex < 0 || spec.TargetStepIndex >= len(job.Steps) {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchMissingDockerCache", "invalid target job or step index")
	}
	step := job.Steps[spec.TargetStepIndex]
	act, ok := step.Exec.(*actionlint.ExecAction)
	if !ok || act.Uses == nil || step.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchMissingDockerCache", "target step is not docker/build-push-action")
	}

	mode := spec.Params["cache_mode"]
	if mode == "" {
		mode = "max"
	}

	out := injectActionWithInputs(lines, step, act, []string{
		"cache-from: type=gha",
		fmt.Sprintf("cache-to: type=gha,mode=%s", mode),
	})

	if spec.Params["insert_buildx"] == "true" {
		stepLineIdx := step.Pos.Line - 1
		sIndent := leadingSpaces(out[stepLineIdx])
		buildxRef := "docker/setup-buildx-action@v3"
		// Supply-chain guard: if the repo enforces 40-char commit SHA pinning on actions, respect SHA pinning!
		if workflowUsesPinnedSHAs(pw) {
			buildxRef = "docker/setup-buildx-action@c47758b77c9736f4b2ef4073d4d51994fabfe349 # v3.7.1"
		}
		buildxBlock := []string{
			sIndent + "- name: Set up Docker Buildx",
			sIndent + "  uses: " + buildxRef,
		}
		out = insertBeforeLine(out, stepLineIdx, buildxBlock)
	}
	return out, nil
}

// 7. Patch MISSING_JOB_TIMEOUT: Insert `timeout-minutes: <N>` right below `runs-on:` of the job.
func patchJobTimeout(lines []string, pw *astutil.ParsedWorkflow, spec domain.PatchSpec) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(spec.TargetJobID)]
	if job == nil || job.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchJobTimeout", "missing job AST position")
	}
	runsOnIdx := findJobSubkeyLine(lines, job.Pos.Line-1, "runs-on")
	if runsOnIdx < 0 {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchJobTimeout", "could not locate runs-on line in job")
	}
	indent := leadingSpaces(lines[runsOnIdx])
	timeout := spec.RecommendedTimeoutMin
	if timeout <= 0 {
		timeout = 20
	}
	return insertAfterLine(lines, runsOnIdx, []string{
		fmt.Sprintf("%stimeout-minutes: %d", indent, timeout),
	}), nil
}

// 8. Patch ARTIFACT_RETENTION_BLOAT: Inject `retention-days: 7` into `actions/upload-artifact`.
func patchArtifactRetention(lines []string, pw *astutil.ParsedWorkflow, spec domain.PatchSpec) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(spec.TargetJobID)]
	if job == nil || spec.TargetStepIndex < 0 || spec.TargetStepIndex >= len(job.Steps) {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchArtifactRetention", "invalid target job or step index")
	}
	step := job.Steps[spec.TargetStepIndex]
	act, ok := step.Exec.(*actionlint.ExecAction)
	if !ok || act.Uses == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchArtifactRetention", "target step is not upload-artifact")
	}
	days := spec.RecommendedRetention
	if days <= 0 {
		days = 7
	}
	return injectActionWithInputs(lines, step, act, []string{
		fmt.Sprintf("retention-days: %d", days),
	}), nil
}

// 10/11/12. Patch runs-on label in-place while preserving inline `# comments` and collapsing multi-line sequences!
func patchJobRunsOn(lines []string, pw *astutil.ParsedWorkflow, targetJobID, recommendedRunner string) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(targetJobID)]
	if job == nil || job.Pos == nil || recommendedRunner == "" {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchJobRunsOn", "invalid target job or recommended runner")
	}
	runsOnIdx := findJobSubkeyLine(lines, job.Pos.Line-1, "runs-on")
	if runsOnIdx < 0 {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchJobRunsOn", "could not locate runs-on line")
	}

	indent := leadingSpaces(lines[runsOnIdx])
	comment := extractTrailingComment(lines[runsOnIdx])
	newLine := fmt.Sprintf("%sruns-on: %s", indent, recommendedRunner)
	if comment != "" {
		newLine += " " + comment
	}

	// Collapse indented `- macos-latest` child list items if `runs-on:` was formatted as a multi-line YAML sequence!
	endIdx := skipIndentedSequenceItems(lines, runsOnIdx+1, len(indent))
	out := make([]string, 0, len(lines))
	out = append(out, lines[:runsOnIdx]...)
	out = append(out, newLine)
	out = append(out, lines[endIdx:]...)
	return out, nil
}

// 13. Patch SHALLOW_CHECKOUT_OPTIMIZATION: Update `fetch-depth: 0` -> `fetch-depth: 1`.
func patchShallowCheckout(lines []string, pw *astutil.ParsedWorkflow, spec domain.PatchSpec) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(spec.TargetJobID)]
	if job == nil || spec.TargetStepIndex < 0 || spec.TargetStepIndex >= len(job.Steps) {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchShallowCheckout", "invalid target job or step index")
	}
	act, ok := job.Steps[spec.TargetStepIndex].Exec.(*actionlint.ExecAction)
	if !ok {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchShallowCheckout", "target step is not actions/checkout")
	}
	fd := act.Inputs["fetch-depth"]
	if fd == nil || fd.Name == nil || fd.Name.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchShallowCheckout", "missing fetch-depth position")
	}
	fIdx := fd.Name.Pos.Line - 1
	out := append([]string(nil), lines...)
	indent := leadingSpaces(out[fIdx])
	comment := extractTrailingComment(out[fIdx])
	newLine := indent + "fetch-depth: 1"
	if comment != "" {
		newLine += " " + comment
	}
	out[fIdx] = newLine
	return out, nil
}

// 14a. Patch CRITICAL_PATH_PARALLEL_SHARD: Remove unnecessary `needs:` line while keeping any comment line intact.
func patchRemoveNeedsEdge(lines []string, pw *astutil.ParsedWorkflow, targetJobID string) ([]string, error) {
	job := pw.Workflow.Jobs[strings.ToLower(targetJobID)]
	if job == nil || job.Pos == nil {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchRemoveNeedsEdge", "missing job AST position")
	}
	needsIdx := findJobSubkeyLine(lines, job.Pos.Line-1, "needs")
	if needsIdx < 0 {
		return nil, apperr.New(apperr.CodeValidationFailed, "patcher.patchRemoveNeedsEdge", "could not locate needs: line")
	}
	// If the `needs:` line has an inline `# comment`, convert it into a standalone comment line so 0 comments are lost!
	comment := extractTrailingComment(lines[needsIdx])
	indent := leadingSpaces(lines[needsIdx])
	endIdx := skipIndentedSequenceItems(lines, needsIdx+1, len(indent))
	out := make([]string, 0, len(lines))
	out = append(out, lines[:needsIdx]...)
	if comment != "" {
		out = append(out, indent+comment)
	}
	out = append(out, lines[endIdx:]...)
	return out, nil
}

func skipIndentedSequenceItems(lines []string, startIdx int, parentIndent int) int {
	idx := startIdx
	for idx < len(lines) {
		t := strings.TrimSpace(lines[idx])
		if strings.HasPrefix(t, "- ") && len(leadingSpaces(lines[idx])) > parentIndent {
			idx++
		} else {
			break
		}
	}
	return idx
}

func workflowUsesPinnedSHAs(pw *astutil.ParsedWorkflow) bool {
	if pw == nil || pw.Workflow == nil {
		return false
	}
	for _, job := range pw.Workflow.Jobs {
		if job == nil {
			continue
		}
		for _, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			if act, ok := step.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
				if at := strings.LastIndexByte(act.Uses.Value, '@'); at > 0 {
					ref := act.Uses.Value[at+1:]
					if len(ref) == 40 && isHexString(ref) {
						return true
					}
				}
			}
		}
	}
	return false
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

// Helper: inject key-value lines into an action step's `with:` block (or create `with:` cleanly beneath `uses:`).
func injectActionWithInputs(lines []string, step *actionlint.Step, act *actionlint.ExecAction, kvLines []string) []string {
	if len(act.Inputs) > 0 {
		// Append immediately after the last existing `with:` input line at the exact same indentation!
		maxInputLineIdx := -1
		var inputIndent string
		for _, in := range act.Inputs {
			if in != nil && in.Name != nil && in.Name.Pos != nil {
				idx := in.Name.Pos.Line - 1
				if idx > maxInputLineIdx {
					maxInputLineIdx = idx
					inputIndent = leadingSpaces(lines[idx])
				}
			}
		}
		if maxInputLineIdx >= 0 {
			formatted := make([]string, len(kvLines))
			for i, kv := range kvLines {
				formatted[i] = inputIndent + kv
			}
			return insertAfterLine(lines, maxInputLineIdx, formatted)
		}
	}

	// Step has no `with:` block yet -> create `with:` right under `uses:`!
	usesIdx := act.Uses.Pos.Line - 1
	usesLine := lines[usesIdx]
	propIndent := leadingSpaces(usesLine)
	if strings.HasPrefix(strings.TrimSpace(usesLine), "- ") {
		// `- uses: actions/setup-node@v4` -> `with:` aligns with `uses:` (+2 spaces)
		propIndent += "  "
	}
	block := make([]string, 0, len(kvLines)+1)
	block = append(block, propIndent+"with:")
	for _, kv := range kvLines {
		block = append(block, propIndent+"  "+kv)
	}
	return insertAfterLine(lines, usesIdx, block)
}

func findTopLevelKeyLine(lines []string, key string) int {
	prefix1 := key + ":"
	prefix2 := `"` + key + `":`
	prefix3 := `'` + key + `':`
	for idx, l := range lines {
		if len(leadingSpaces(l)) != 0 {
			continue
		}
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, prefix1) || strings.HasPrefix(trimmed, prefix2) || strings.HasPrefix(trimmed, prefix3) {
			return idx
		}
	}
	return -1
}

func findJobSubkeyLine(lines []string, jobHeaderIdx int, subkey string) int {
	if jobHeaderIdx < 0 || jobHeaderIdx >= len(lines) {
		return -1
	}
	jobIndent := len(leadingSpaces(lines[jobHeaderIdx]))
	targetPrefix := subkey + ":"
	for idx := jobHeaderIdx + 1; idx < len(lines); idx++ {
		trimmed := strings.TrimSpace(lines[idx])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		ind := len(leadingSpaces(lines[idx]))
		if ind <= jobIndent {
			break // Left the job block
		}
		if strings.HasPrefix(trimmed, targetPrefix) {
			return idx
		}
	}
	return -1
}

func leadingSpaces(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func stripInlineComment(line string) string {
	if idx := findYAMLCommentIndex(line); idx >= 0 {
		return line[:idx]
	}
	return line
}

func insertBeforeLine(lines []string, idx int, block []string) []string {
	out := make([]string, 0, len(lines)+len(block))
	out = append(out, lines[:idx]...)
	out = append(out, block...)
	out = append(out, lines[idx:]...)
	return out
}

func insertAfterLine(lines []string, idx int, block []string) []string {
	return insertBeforeLine(lines, idx+1, block)
}
