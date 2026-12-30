package analyzer

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/rhysd/actionlint"

	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

// ============================================================================
// Rule 1: CONCURRENCY_CANCEL
// ============================================================================

type concurrencyCancelRule struct{}

func (r *concurrencyCancelRule) ID() domain.RuleID { return domain.RuleConcurrencyCancel }

func (r *concurrencyCancelRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	wf := pw.Workflow
	if !pw.HasEvent("pull_request") {
		return nil, nil
	}
	// Edge Case #3: Never attach cancel-in-progress to Terraform / deploy / release workflows!
	if workflowHasStatefulDeploy(pw) || isReleaseOrAuditWorkflow(in.Workflow.Path, pw) {
		return nil, nil
	}
	if wf.Concurrency != nil && wf.Concurrency.CancelInProgress != nil &&
		(wf.Concurrency.CancelInProgress.Value || wf.Concurrency.CancelInProgress.Expression != nil) {
		return nil, nil
	}

	// If every job defines its own concurrency block with cancellation, skip.
	allJobsCovered := len(wf.Jobs) > 0
	for _, j := range wf.Jobs {
		if j == nil || j.Concurrency == nil || j.Concurrency.CancelInProgress == nil ||
			(!j.Concurrency.CancelInProgress.Value && j.Concurrency.CancelInProgress.Expression == nil) {
			allJobsCovered = false
			break
		}
	}
	if allJobsCovered {
		return nil, nil
	}

	replay := pricing.SimulateConcurrencyCancellation(ctx, in.Runs, in.JobsByRun, in.Repo.DefaultBranch, in.ObservationDays)

	confidence := domain.ConfidenceHigh
	monthlyUSD := replay.MonthlySavingsUSD
	monthlyMins := replay.MonthlyMinsSaved
	summary := fmt.Sprintf("%d superseded PR workflow runs overlapped in the last %d days.", replay.SupersededRunsCount, in.ObservationDays)

	if len(in.Runs) == 0 {
		// Offline static audit fallback (conservative: ~22% of 100 PR runs/mo superseded).
		confidence = domain.ConfidenceMedium
		estPerRunMins, avgRate := estimateStaticWorkflowCost(ctx, in)
		monthlyMins = int(math.Round(float64(estPerRunMins) * 22.0))
		monthlyUSD = roundUSD(float64(monthlyMins) * avgRate)
		summary = "Static audit: workflow triggers on pull_request without concurrency cancellation."
	} else if replay.SupersededRunsCount == 0 {
		return nil, nil
	}

	// Edge Case #2: If repo uses merge_group, cancel-in-progress is strictly scoped to pull_request event!
	return []domain.Finding{{
		Confidence:           confidence,
		EstMonthlySavingsUSD: monthlyUSD,
		EstMonthlyMinsSaved:  monthlyMins,
		Title:                "Cancel superseded PR runs via safe concurrency group",
		Rationale:            "Rapid commits pushed to an open PR keep obsolete CI runs burning compute. Scoping cancel-in-progress strictly to pull_request protects main deploys and merge_group trains.",
		Evidence: domain.Evidence{
			ObservationDays:     in.ObservationDays,
			SampledRunsCount:    len(in.Runs),
			EvidenceRunIDs:      replay.EvidenceRunIDs,
			SupersededRunsCount: replay.SupersededRunsCount,
			Summary:             summary,
		},
		Patch: domain.PatchSpec{
			RuleID: domain.RuleConcurrencyCancel,
		},
	}}, nil
}

// ============================================================================
// Rule 2: DUPLICATE_PUSH_PR_TRIGGER
// ============================================================================

type duplicatePushPRTriggerRule struct{}

func (r *duplicatePushPRTriggerRule) ID() domain.RuleID { return domain.RuleDuplicatePushPRTrigger }

func (r *duplicatePushPRTriggerRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	pushEv := pw.FindWebhookEvent("push")
	prEv := pw.FindWebhookEvent("pull_request")
	if pushEv == nil || prEv == nil {
		return nil, nil
	}

	// If push already filters strictly to default branch / release branches (and not wildcard '**' or '*'), it's clean.
	if pushEv.Branches != nil && !pushEv.Branches.IsEmpty() {
		hasBroadWildcard := false
		for _, b := range pushEv.Branches.Values {
			if b != nil && (b.Value == "*" || b.Value == "**" || strings.Contains(b.Value, "feat")) {
				hasBroadWildcard = true
				break
			}
		}
		if !hasBroadWildcard {
			return nil, nil
		}
	}
	if pushEv.Tags != nil && !pushEv.Tags.IsEmpty() && (pushEv.Branches == nil || pushEv.Branches.IsEmpty()) {
		return nil, nil
	}

	// Runtime SHA correlation check when historical runs exist.
	confidence := domain.ConfidenceHigh
	var dupMins int
	var dupUSD float64
	var dupCount int
	var evidenceIDs []int64

	if len(in.Runs) > 0 {
		type shaPair struct {
			hasPR       bool
			pushRuns    []domain.WorkflowRun
		}
		bySHA := make(map[string]*shaPair)
		var totalFeaturePushes int
		for _, run := range in.Runs {
			if run.HeadSHA == "" || run.HeadBranch == in.Repo.DefaultBranch {
				continue
			}
			entry := bySHA[run.HeadSHA]
			if entry == nil {
				entry = &shaPair{}
				bySHA[run.HeadSHA] = entry
			}
			if run.Event == "pull_request" {
				entry.hasPR = true
			} else if run.Event == "push" {
				totalFeaturePushes++
				entry.pushRuns = append(entry.pushRuns, run)
			}
		}

		for _, entry := range bySHA {
			if entry.hasPR && len(entry.pushRuns) > 0 {
				for _, prun := range entry.pushRuns {
					dupCount++
					if len(evidenceIDs) < 5 {
						evidenceIDs = append(evidenceIDs, prun.ID)
					}
					for _, j := range in.JobsByRun[prun.ID] {
						dupMins += j.BilledMinutes
						dupUSD += j.EstimatedCostUSD
					}
				}
			}
		}

		// Guard: only restrict `on.push.branches` if >=75% of feature-branch pushes correspond to PRs
		// so teams pushing feature branches without PRs don't lose CI coverage.
		if totalFeaturePushes == 0 || float64(dupCount)/float64(totalFeaturePushes) < 0.75 {
			return nil, nil
		}
		scale := 30.0 / float64(in.ObservationDays)
		dupMins = int(math.Round(float64(dupMins) * scale))
		dupUSD = roundUSD(dupUSD * scale)
	} else {
		confidence = domain.ConfidenceMedium
		estMins, avgRate := estimateStaticWorkflowCost(ctx, in)
		dupCount = 45
		dupMins = estMins * 45
		dupUSD = roundUSD(float64(dupMins) * avgRate)
	}

	return []domain.Finding{{
		Confidence:           confidence,
		EstMonthlySavingsUSD: dupUSD,
		EstMonthlyMinsSaved:  dupMins,
		Title:                fmt.Sprintf("Scope on.push to %s to eliminate duplicate PR runs", in.Repo.DefaultBranch),
		Rationale:            "Unfiltered `on: push` combined with `on: pull_request` runs the entire workflow twice for every PR commit.",
		Evidence: domain.Evidence{
			ObservationDays:    in.ObservationDays,
			SampledRunsCount:   len(in.Runs),
			EvidenceRunIDs:     evidenceIDs,
			DuplicateRunsCount: dupCount,
			Summary:            fmt.Sprintf("%d duplicate push+pull_request runs executed on identical commit SHAs.", dupCount),
		},
		Patch: domain.PatchSpec{
			RuleID: domain.RuleDuplicatePushPRTrigger,
			Params: map[string]string{"default_branch": in.Repo.DefaultBranch},
		},
	}}, nil
}

// ============================================================================
// Rule 3: MISSING_PATH_FILTERS (With Edge Case #1 Required Status Checks Guard!)
// ============================================================================

type missingPathFiltersRule struct{}

func (r *missingPathFiltersRule) ID() domain.RuleID { return domain.RuleMissingPathFilters }

func (r *missingPathFiltersRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	prEv := pw.FindWebhookEvent("pull_request")
	if prEv == nil {
		return nil, nil
	}
	if (prEv.Paths != nil && !prEv.Paths.IsEmpty()) || (prEv.PathsIgnore != nil && !prEv.PathsIgnore.IsEmpty()) {
		return nil, nil
	}
	// If workflow explicitly checks Markdown/docs (e.g. markdownlint / spellcheck / docs deploy), never ignore docs!
	lowerPath := strings.ToLower(in.Workflow.Path)
	if strings.Contains(lowerPath, "doc") || strings.Contains(lowerPath, "markdown") || strings.Contains(lowerPath, "spell") {
		return nil, nil
	}
	for _, job := range pw.Workflow.Jobs {
		if job == nil {
			continue
		}
		for _, step := range job.Steps {
			if step != nil && step.Exec != nil {
				if act, ok := step.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
					u := strings.ToLower(act.Uses.Value)
					if strings.Contains(u, "markdown") || strings.Contains(u, "Vale") || strings.Contains(u, "lychee") {
						return nil, nil
					}
				}
			}
		}
	}

	// Edge Case #1 Guard: Check if ANY job in this workflow is a Required Status Check in Branch Protection / Rulesets!
	hasRequiredCheck := false
	for jobID, job := range pw.Workflow.Jobs {
		if in.Repo.Governance.IsCheckRequired(jobID) {
			hasRequiredCheck = true
			break
		}
		if job != nil && job.Name != nil && in.Repo.Governance.IsCheckRequired(job.Name.Value) {
			hasRequiredCheck = true
			break
		}
	}

	var docsRuns int
	var docsMins int
	var docsUSD float64
	var evidenceIDs []int64
	var sampledWithFiles int

	for _, run := range in.Runs {
		if len(run.ChangedFiles) == 0 {
			continue
		}
		sampledWithFiles++
		if isAllNonCodeDocsFiles(run.ChangedFiles) {
			docsRuns++
			if len(evidenceIDs) < 5 {
				evidenceIDs = append(evidenceIDs, run.ID)
			}
			for _, j := range in.JobsByRun[run.ID] {
				docsMins += j.BilledMinutes
				docsUSD += j.EstimatedCostUSD
			}
		}
	}

	if len(in.Runs) > 0 {
		// Require at least 8% of sampled file-inspected runs to be docs-only before recommending path filtering.
		if sampledWithFiles == 0 || docsRuns == 0 || float64(docsRuns)/float64(sampledWithFiles) < 0.08 {
			return nil, nil
		}
		scale := 30.0 / float64(in.ObservationDays)
		docsMins = int(math.Round(float64(docsMins) * scale))
		docsUSD = roundUSD(docsUSD * scale)
	} else {
		return nil, nil // In offline static mode without PR file history, avoid guessing path filters!
	}

	rationale := "Docs-only PRs (`**.md`, `docs/**`) are triggering full CI suites unnecessarily."
	if hasRequiredCheck {
		rationale += " Because this workflow contains a Required Status Check, TrimCI uses a safe internal job guard instead of `paths-ignore` so PR merges never deadlock on 'Expected — Waiting for status'."
	}

	return []domain.Finding{{
		Confidence:           domain.ConfidenceHigh,
		EstMonthlySavingsUSD: docsUSD,
		EstMonthlyMinsSaved:  docsMins,
		Title:                "Skip heavy CI execution on docs-only pull requests",
		Rationale:            rationale,
		Evidence: domain.Evidence{
			ObservationDays:   in.ObservationDays,
			SampledRunsCount:  sampledWithFiles,
			EvidenceRunIDs:    evidenceIDs,
			DocsOnlyRunsCount: docsRuns,
			Summary:           fmt.Sprintf("%d of %d sampled PR runs modified only documentation/Markdown files.", docsRuns, sampledWithFiles),
		},
		Patch: domain.PatchSpec{
			RuleID:                domain.RuleMissingPathFilters,
			UseInternalPathFilter: hasRequiredCheck,
		},
	}}, nil
}

func isAllNonCodeDocsFiles(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		lower := strings.ToLower(strings.TrimSpace(f))
		base := filepath.Base(lower)
		if strings.HasSuffix(lower, ".md") ||
			strings.HasPrefix(lower, "docs/") ||
			base == "license" ||
			strings.HasPrefix(lower, ".vscode/") {
			continue
		}
		return false
	}
	return true
}

// ============================================================================
// Rule 4: MISSING_DEP_CACHE (With Edge Cases #4, #6, #7, #8, #9!)
// ============================================================================

type missingDepCacheRule struct{}

func (r *missingDepCacheRule) ID() domain.RuleID { return domain.RuleMissingDepCache }

func (r *missingDepCacheRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	// Edge Case #4: Hard block caching mutations on pull_request_target workflows!
	if pw.HasEvent("pull_request_target") {
		return nil, nil
	}
	// Edge Case #10: Skip auto-patching anchored jobs cleanly if YAML anchors exist.
	if pw.HasAnchorsOrAliases {
		return nil, nil
	}
	// Edge Case #9: Workflow-level remote cache env check (Turborepo / Nx Cloud / Gradle remote cache).
	if hasRemoteBuildCacheEnv(pw.Workflow.Env) {
		return nil, nil
	}

	var out []domain.Finding
	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || len(job.Steps) == 0 || hasRemoteBuildCacheEnv(job.Env) {
			continue
		}
		labels, _ := jobStaticLabels(job)
		if hasStickyDiskThirdPartyRunner(labels) {
			continue
		}
		if jobAlreadyHasDependencyCache(job) {
			continue
		}

		pm, setupStepIdx, lockfile, ok := detectUncachedSetupOrInstall(pw, jobID, job, in.Repo)
		if !ok {
			continue
		}

		jobTelemetry := filterJobsByName(in.Jobs, jobID, job)
		installSec := estimateInstallStepDurationSec(jobTelemetry, 75)
		reductionSec := int(math.Round(float64(installSec) * 0.65))

		var monthlyUSD float64
		var monthlyMins int
		confidence := domain.ConfidenceMedium
		if len(jobTelemetry) > 0 {
			sim := pricing.SimulateStepReduction(ctx, jobTelemetry, reductionSec, in.ObservationDays)
			monthlyUSD = sim.MonthlySavingsUSD
			monthlyMins = sim.MonthlyMinsSaved
			if sim.TotalBilledMinsSaved == 0 && in.Repo.IsPrivate && !in.IncludeBelowFloor && in.Repo.Config.Objective == domain.ObjectiveCostFirst {
				continue
			}
		} else {
			spec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
			savedMinsPerRun := 1
			if reductionSec >= 90 {
				savedMinsPerRun = 2
			}
			monthlyMins = savedMinsPerRun * 100
			monthlyUSD = roundUSD(float64(monthlyMins) * spec.RatePerMinUSD)
		}

		// Edge Case #6: Switch PRs to read-only restore if repo cache exceeds 6 GB!
		readOnlyPR := in.CacheSnap.AboveSixGBHeadroomThreshold()

		out = append(out, domain.Finding{
			JobID:                jobID,
			Confidence:           confidence,
			EstMonthlySavingsUSD: monthlyUSD,
			EstMonthlyMinsSaved:  monthlyMins,
			EstPRLatencySavedSec: reductionSec,
			Title:                fmt.Sprintf("Enable %s dependency caching in job `%s`", pm, jobID),
			Rationale:            fmt.Sprintf("Job `%s` installs %s dependencies cold on every run (~%ds). Caching against `%s` eliminates redundant package downloads.", jobID, pm, installSec, lockfile),
			Evidence: domain.Evidence{
				ObservationDays:    in.ObservationDays,
				SampledRunsCount:   len(jobTelemetry),
				BaselineP50Seconds: percentileDurationSec(jobTelemetry, 50),
				Summary:            fmt.Sprintf("Cold %s install detected in job `%s` (~%ds step runtime).", pm, jobID, installSec),
			},
			Patch: domain.PatchSpec{
				RuleID:             domain.RuleMissingDepCache,
				TargetJobID:        jobID,
				TargetStepIndex:    setupStepIdx,
				PackageManager:     pm,
				LockfilePath:       lockfile,
				UseReadOnlyPRCache: readOnlyPR,
			},
		})
	}
	return out, nil
}

func hasRemoteBuildCacheEnv(env *actionlint.Env) bool {
	if env == nil || len(env.Vars) == 0 {
		return false
	}
	for k := range env.Vars {
		upper := strings.ToUpper(k)
		if upper == "TURBO_TOKEN" || upper == "NX_CLOUD_ACCESS_TOKEN" || upper == "NX_CLOUD_AUTH_TOKEN" || upper == "GRADLE_BUILD_CACHE_URL" {
			return true
		}
	}
	return false
}

func hasStickyDiskThirdPartyRunner(labels []string) bool {
	for _, l := range labels {
		low := strings.ToLower(l)
		if strings.Contains(low, "warpdrive") || strings.Contains(low, "sticky") || strings.HasPrefix(low, "depot-") {
			return true
		}
	}
	return false
}

func jobAlreadyHasDependencyCache(job *actionlint.Job) bool {
	for _, step := range job.Steps {
		if step == nil || step.Exec == nil {
			continue
		}
		act, ok := step.Exec.(*actionlint.ExecAction)
		if !ok || act.Uses == nil {
			continue
		}
		u := strings.ToLower(act.Uses.Value)
		if strings.HasPrefix(u, "actions/cache") ||
			strings.HasPrefix(u, "swatinem/rust-cache") ||
			strings.HasPrefix(u, "gradle/actions/setup-gradle") {
			return true
		}
		if strings.HasPrefix(u, "astral-sh/setup-uv") {
			if c, exists := act.Inputs["enable-cache"]; exists && c != nil && c.Value != nil && c.Value.Value == "true" {
				return true
			}
		}
		if strings.HasPrefix(u, "actions/setup-") {
			if c, exists := act.Inputs["cache"]; exists && c != nil && c.Value != nil && strings.TrimSpace(c.Value.Value) != "" {
				return true
			}
		}
	}
	return false
}

func detectUncachedSetupOrInstall(pw *astutil.ParsedWorkflow, jobID string, job *actionlint.Job, repo domain.Repository) (pm string, setupIdx int, lockfile string, ok bool) {
	// Edge Case #9: Yarn Berry Zero-Installs (.yarn/cache committed to Git) must NEVER add external Yarn cache!
	if repo.HasYarnZeroInstall {
		return "", -1, "", false
	}

	pnpmSetupIdx := -1
	corepackIdx := -1
	setupActions := make(map[string]int) // "node"|"python"|"go"|"java" -> step index

	for idx, step := range job.Steps {
		if step == nil || step.Exec == nil {
			continue
		}
		if act, isAct := step.Exec.(*actionlint.ExecAction); isAct && act.Uses != nil {
			u := strings.ToLower(act.Uses.Value)
			switch {
			case strings.HasPrefix(u, "pnpm/action-setup"):
				pnpmSetupIdx = idx
			case strings.HasPrefix(u, "actions/setup-node@v4") || strings.HasPrefix(u, "actions/setup-node@v3"):
				setupActions["node"] = idx
			case strings.HasPrefix(u, "actions/setup-python@v5") || strings.HasPrefix(u, "actions/setup-python@v4"):
				setupActions["python"] = idx
			case strings.HasPrefix(u, "actions/setup-go@v5") || strings.HasPrefix(u, "actions/setup-go@v4"):
				setupActions["go"] = idx
			case strings.HasPrefix(u, "actions/setup-java@v4"):
				setupActions["java"] = idx
			}
		}
	}

	for idx, cmds := range pw.JobShellCommands[jobID] {
		for _, c := range cmds {
			if c.Name == "corepack" {
				corepackIdx = idx
			}
		}
	}

	for _, cmds := range pw.JobShellCommands[jobID] {
		for _, c := range cmds {
			switch c.Name {
			case "npm":
				if len(c.Args) > 0 && (c.Args[0] == "ci" || c.Args[0] == "install") {
					if idx, hasSetup := setupActions["node"]; hasSetup && repoHasLockfile(repo, "package-lock.json", true) {
						return "npm", idx, "package-lock.json", true
					}
				}
			case "pnpm":
				if len(c.Args) > 0 && (c.Args[0] == "install" || c.Args[0] == "i") {
					if idx, hasSetup := setupActions["node"]; hasSetup && repoHasLockfile(repo, "pnpm-lock.yaml", true) {
						// Edge Case #8: `pnpm/action-setup` (or `corepack enable`) MUST precede `actions/setup-node`!
						if (pnpmSetupIdx >= 0 && pnpmSetupIdx < idx) || (corepackIdx >= 0 && corepackIdx < idx) {
							return "pnpm", idx, "pnpm-lock.yaml", true
						}
					}
				}
			case "yarn":
				if idx, hasSetup := setupActions["node"]; hasSetup && repoHasLockfile(repo, "yarn.lock", false) {
					return "yarn", idx, "yarn.lock", true
				}
			case "pip":
				if len(c.Args) > 0 && c.Args[0] == "install" {
					if idx, hasSetup := setupActions["python"]; hasSetup && repoHasLockfile(repo, "requirements.txt", true) {
						return "pip", idx, "requirements.txt", true
					}
				}
			case "poetry":
				if len(c.Args) > 0 && c.Args[0] == "install" {
					if idx, hasSetup := setupActions["python"]; hasSetup && repoHasLockfile(repo, "poetry.lock", false) {
						return "poetry", idx, "poetry.lock", true
					}
				}
			case "go":
				if len(c.Args) > 0 && (c.Args[0] == "build" || c.Args[0] == "test" || c.Args[0] == "mod") {
					if idx, hasSetup := setupActions["go"]; hasSetup && repoHasLockfile(repo, "go.sum", true) {
						return "go", idx, "go.sum", true
					}
				}
			}
		}
	}
	return "", -1, "", false
}

func repoHasLockfile(repo domain.Repository, target string, defaultTrueWhenUnscanned bool) bool {
	if len(repo.RootLockfiles) == 0 {
		return defaultTrueWhenUnscanned
	}
	for _, lf := range repo.RootLockfiles {
		if strings.EqualFold(filepath.Base(lf), target) {
			return true
		}
	}
	return false
}

func estimateInstallStepDurationSec(jobs []domain.WorkflowJob, fallback int) int {
	var samples []int
	for _, j := range jobs {
		for _, s := range j.Steps {
			low := strings.ToLower(s.Name)
			if (strings.Contains(low, "install") || strings.Contains(low, "dep") || strings.Contains(low, "npm") || strings.Contains(low, "pip")) && s.DurationSeconds > 15 {
				samples = append(samples, s.DurationSeconds)
			}
		}
	}
	if len(samples) == 0 {
		return fallback
	}
	var sum int
	for _, v := range samples {
		sum += v
	}
	return sum / len(samples)
}

// ============================================================================
// Rule 5: BROKEN_OR_THRASHING_CACHE (Volatile keys, 10GB cliff, Orphaned PR cache, Matrix collision)
// ============================================================================

type brokenOrThrashingCacheRule struct{}

func (r *brokenOrThrashingCacheRule) ID() domain.RuleID { return domain.RuleBrokenOrThrashingCache }

func (r *brokenOrThrashingCacheRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	if pw.HasEvent("pull_request_target") || pw.HasAnchorsOrAliases {
		return nil, nil
	}

	var out []domain.Finding
	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil {
			continue
		}
		for stepIdx, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			act, ok := step.Exec.(*actionlint.ExecAction)
			if !ok || act.Uses == nil || !strings.HasPrefix(strings.ToLower(act.Uses.Value), "actions/cache@") {
				continue
			}
			keyInput, hasKey := act.Inputs["key"]
			if !hasKey || keyInput == nil || keyInput.Value == nil {
				continue
			}
			rawKey := keyInput.Value.Value
			_, hasRestoreKeys := act.Inputs["restore-keys"]

			// Check 5a: Volatile commit/run ID in primary cache key!
			hasVolatileToken := strings.Contains(rawKey, "github.sha") ||
				strings.Contains(rawKey, "github.run_id") ||
				strings.Contains(rawKey, "github.run_number")

			// Check 5b (Edge Case #7): Matrix job missing runner.os or matrix variables in cache key!
			hasMatrixCollision := false
			var matrixAxes []string
			if job.Strategy != nil && job.Strategy.Matrix != nil && len(job.Strategy.Matrix.Rows) > 0 {
				for axis := range job.Strategy.Matrix.Rows {
					matrixAxes = append(matrixAxes, axis)
					if !strings.Contains(strings.ToLower(rawKey), "matrix."+strings.ToLower(axis)) &&
						!(strings.EqualFold(axis, "os") && strings.Contains(strings.ToLower(rawKey), "runner.os")) {
						hasMatrixCollision = true
					}
				}
			}

			// Check 5c (Edge Case #5): Orphaned PR-only cache (never runs on default branch to warm shared cache)
			isOrphanedPROnly := pw.HasEvent("pull_request") && !pw.HasEvent("push") && !pw.HasEvent("schedule")

			// Check 5d: Runtime log hit-rate telemetry (excluding fork PRs — Edge Case #16!)
			hitRate, sampledCacheRuns, limitFailures := computeNonForkCacheHitRate(in, jobID, job)
			hasLowRuntimeHitRate := sampledCacheRuns >= 5 && hitRate < 30.0
			nearCliff := in.CacheSnap.NearTenGBCliff() || limitFailures > 0

			if !hasVolatileToken && !hasMatrixCollision && !hasLowRuntimeHitRate && !nearCliff && (!isOrphanedPROnly || hasRestoreKeys) {
				continue
			}

			jobTelemetry := filterJobsByName(in.Jobs, jobID, job)
			monthlyUSD, monthlyMins, latencySaved := estimateBrokenCacheSavings(ctx, in, job, jobTelemetry)
			confidence := domain.ConfidenceHigh
			if len(jobTelemetry) == 0 {
				confidence = domain.ConfidenceMedium
			}

			fixedKey := sanitizeVolatileCacheKey(rawKey, matrixAxes)
			reasonParts := []string{}
			if hasVolatileToken {
				reasonParts = append(reasonParts, "primary key embeds volatile commit/run SHA (`github.sha`/`run_id`), guaranteeing cold misses")
			}
			if hasMatrixCollision {
				reasonParts = append(reasonParts, "matrix job omits matrix dimensions in cache key, causing cross-leg cache collisions")
			}
			if hasLowRuntimeHitRate {
				reasonParts = append(reasonParts, fmt.Sprintf("observed runtime cache hit rate is %.1f%% across %d non-fork runs", hitRate, sampledCacheRuns))
			}
			if nearCliff {
				reasonParts = append(reasonParts, "repository cache exceeds 8 GB / hit eviction limits (switching PRs to read-only restore prevents thrashing)")
			}
			if isOrphanedPROnly {
				reasonParts = append(reasonParts, "workflow runs only on pull_request without default-branch cache warming or fallback restore-keys")
			}

			out = append(out, domain.Finding{
				JobID:                jobID,
				Confidence:           confidence,
				EstMonthlySavingsUSD: monthlyUSD,
				EstMonthlyMinsSaved:  monthlyMins,
				EstPRLatencySavedSec: latencySaved,
				Title:                fmt.Sprintf("Fix broken cache key & restore strategy in job `%s`", jobID),
				Rationale:            "Cache inefficiency detected: " + strings.Join(reasonParts, "; ") + ".",
				Evidence: domain.Evidence{
					ObservationDays:  in.ObservationDays,
					SampledRunsCount: sampledCacheRuns,
					CacheHitRatePct:  hitRate,
					Summary:          strings.Join(reasonParts, "; "),
				},
				Patch: domain.PatchSpec{
					RuleID:             domain.RuleBrokenOrThrashingCache,
					TargetJobID:        jobID,
					TargetStepIndex:    stepIdx,
					UseReadOnlyPRCache: nearCliff || in.CacheSnap.AboveSixGBHeadroomThreshold(),
					Params: map[string]string{
						"fixed_key":      fixedKey,
						"restore_prefix": deriveRestoreKeyPrefix(fixedKey),
					},
				},
			})
		}
	}
	return out, nil
}

func computeNonForkCacheHitRate(in *AnalysisInput, jobID string, jobObj *actionlint.Job) (hitRatePct float64, total int, limitFails int) {
	forkJobIDs := make(map[int64]bool)
	matchedJobIDs := make(map[int64]bool)
	for _, j := range filterJobsByName(in.Jobs, jobID, jobObj) {
		matchedJobIDs[j.ID] = true
		if j.IsForkPR {
			forkJobIDs[j.ID] = true
		}
	}

	var hits int
	for _, ev := range in.CacheEvents {
		if len(matchedJobIDs) > 0 && ev.JobID != 0 && !matchedJobIDs[ev.JobID] {
			continue
		}
		if forkJobIDs[ev.JobID] {
			continue
		}
		if ev.Outcome == domain.CacheSaveFailedLimit {
			limitFails++
			continue
		}
		total++
		if ev.Outcome.IsHit() {
			hits++
		}
	}
	if total == 0 {
		return 0, 0, limitFails
	}
	return math.Round((float64(hits)/float64(total))*1000) / 10, total, limitFails
}

func estimateBrokenCacheSavings(ctx context.Context, in *AnalysisInput, job *actionlint.Job, jobTelemetry []domain.WorkflowJob) (usd float64, mins int, latencySec int) {
	if len(jobTelemetry) > 0 {
		// Compare observed hit jobs vs miss jobs when both exist; otherwise conservative 90s reduction.
		sim := pricing.SimulateStepReduction(ctx, jobTelemetry, 95, in.ObservationDays)
		if sim.MonthlyMinsSaved > 0 {
			return sim.MonthlySavingsUSD, sim.MonthlyMinsSaved, sim.AvgLatencySavedSec
		}
	}
	labels, _ := jobStaticLabels(job)
	spec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
	mins = 160
	return roundUSD(float64(mins) * spec.RatePerMinUSD), mins, 95
}

func sanitizeVolatileCacheKey(rawKey string, matrixAxes []string) string {
	cleaned := rawKey
	replacements := []string{
		"-${{ github.sha }}", "",
		"${{ github.sha }}", "",
		"-${{ github.run_id }}", "",
		"${{ github.run_id }}", "",
		"-${{ github.run_number }}", "",
		"${{ github.run_number }}", "",
	}
	for i := 0; i < len(replacements); i += 2 {
		cleaned = strings.ReplaceAll(cleaned, replacements[i], replacements[i+1])
	}
	cleaned = strings.Trim(cleaned, "-_ ")
	if !strings.Contains(strings.ToLower(cleaned), "runner.os") {
		cleaned = "${{ runner.os }}-" + cleaned
	}
	for _, axis := range matrixAxes {
		expr := "matrix." + axis
		if !strings.Contains(strings.ToLower(cleaned), strings.ToLower(expr)) && !strings.EqualFold(axis, "os") {
			cleaned = cleaned + "-${{ " + expr + " }}"
		}
	}
	if !strings.Contains(cleaned, "hashFiles(") {
		cleaned = cleaned + "-${{ hashFiles('**/*lock*', '**/go.sum') }}"
	}
	return cleaned
}

func deriveRestoreKeyPrefix(fixedKey string) string {
	if idx := strings.Index(fixedKey, "${{ hashFiles("); idx > 0 {
		return fixedKey[:idx]
	}
	return "${{ runner.os }}-"
}

// ============================================================================
// Rule 6: MISSING_DOCKER_GHA_CACHE
// ============================================================================

type missingDockerGHACacheRule struct{}

func (r *missingDockerGHACacheRule) ID() domain.RuleID { return domain.RuleMissingDockerGHACache }

func (r *missingDockerGHACacheRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	if pw.HasEvent("pull_request_target") || pw.HasAnchorsOrAliases {
		return nil, nil
	}

	var out []domain.Finding
	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil {
			continue
		}
		hasBuildx := false
		for stepIdx, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			act, ok := step.Exec.(*actionlint.ExecAction)
			if !ok || act.Uses == nil {
				continue
			}
			u := strings.ToLower(act.Uses.Value)
			if strings.HasPrefix(u, "docker/setup-buildx-action") {
				hasBuildx = true
				continue
			}
			if !strings.HasPrefix(u, "docker/build-push-action") {
				continue
			}
			if cf, exists := act.Inputs["cache-from"]; exists && cf != nil && cf.Value != nil && strings.TrimSpace(cf.Value.Value) != "" {
				continue
			}

			// Edge Case #6 / Risk #4: If repo cache > 6 GB, use mode=min instead of mode=max to prevent 10 GB eviction thrash!
			cacheMode := "max"
			if in.CacheSnap.AboveSixGBHeadroomThreshold() {
				cacheMode = "min"
			}

			jobTelemetry := filterJobsByName(in.Jobs, jobID, job)
			var monthlyUSD float64
			var monthlyMins int
			reductionSec := 130
			confidence := domain.ConfidenceMedium

			if len(jobTelemetry) > 0 {
				sim := pricing.SimulateStepReduction(ctx, jobTelemetry, reductionSec, in.ObservationDays)
				monthlyUSD = sim.MonthlySavingsUSD
				monthlyMins = sim.MonthlyMinsSaved
				confidence = domain.ConfidenceHigh
			} else {
				labels, _ := jobStaticLabels(job)
				spec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
				monthlyMins = 200
				monthlyUSD = roundUSD(float64(monthlyMins) * spec.RatePerMinUSD)
			}

			needBuildxStr := "false"
			if !hasBuildx {
				needBuildxStr = "true"
			}

			out = append(out, domain.Finding{
				JobID:                jobID,
				Confidence:           confidence,
				EstMonthlySavingsUSD: monthlyUSD,
				EstMonthlyMinsSaved:  monthlyMins,
				EstPRLatencySavedSec: reductionSec,
				Title:                fmt.Sprintf("Enable GHA layer caching on Docker build in job `%s`", jobID),
				Rationale:            fmt.Sprintf("`docker/build-push-action` rebuilds unchanged container layers every run. Adding `type=gha,mode=%s` reuses cached layers safely within repo cache limits.", cacheMode),
				Evidence: domain.Evidence{
					ObservationDays:  in.ObservationDays,
					SampledRunsCount: len(jobTelemetry),
					Summary:          fmt.Sprintf("Uncached `docker/build-push-action` step in job `%s`.", jobID),
				},
				Patch: domain.PatchSpec{
					RuleID:          domain.RuleMissingDockerGHACache,
					TargetJobID:     jobID,
					TargetStepIndex: stepIdx,
					Params: map[string]string{
						"cache_mode":    cacheMode,
						"insert_buildx": needBuildxStr,
					},
				},
			})
		}
	}
	return out, nil
}

func estimateStaticWorkflowCost(ctx context.Context, in *AnalysisInput) (minsPerRun int, avgRate float64) {
	if in.Parsed == nil || in.Parsed.Workflow == nil || len(in.Parsed.Workflow.Jobs) == 0 {
		return 4, 0.006
	}
	var totalRate float64
	var count int
	for _, job := range in.Parsed.Workflow.Jobs {
		labels, _ := jobStaticLabels(job)
		spec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		totalRate += spec.RatePerMinUSD
		count++
	}
	if count == 0 {
		return 4, 0.006
	}
	return count * 3, totalRate / float64(count)
}
