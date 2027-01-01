package investigation

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/patcher"
)

type Input struct {
	ProfileAt        time.Time
	Repo             domain.Repository
	Files            []domain.WorkflowFile
	Runs             []domain.WorkflowRun
	Jobs             []domain.WorkflowJob
	Findings         []domain.Finding
	Preferences      map[string]int
	Client           assist.Client
	AI               bool
	Request          string
	Previous         []PriorNote
	Context          *FindingContext
	PreviousRequests []string
}

// Only bounded, structured values are provided to the model; no scripts or raw diffs.
type EditValues struct {
	Kind              string `json:"kind,omitempty"`
	Timeout           int    `json:"timeout_minutes,omitempty"`
	Retention         int    `json:"retention_days,omitempty"`
	Step              int    `json:"step,omitempty"`
	CurrentRunner     string `json:"current_runner,omitempty"`
	RecommendedRunner string `json:"recommended_runner,omitempty"`
}
type PRContext struct {
	Number    int    `json:"number"`
	Status    string `json:"status"`
	Benchmark string `json:"benchmark"`
}
type FindingContext struct {
	Workflow       string     `json:"workflow"`
	Job            string     `json:"job"`
	Rule           string     `json:"rule"`
	Recommendation string     `json:"recommendation"`
	Edit           EditValues `json:"edit"`
	PR             *PRContext `json:"pr,omitempty"`
}
type PriorNote struct {
	Workflow string     `json:"workflow"`
	Job      string     `json:"job"`
	Title    string     `json:"title"`
	Decision string     `json:"decision"`
	Edit     EditValues `json:"edit"`
}

type Job struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Line            int      `json:"line"`
	Needs           []string `json:"needs"`
	Reusable        string   `json:"reusable"`
	Actions         []string `json:"actions"`
	DurationSamples []int    `json:"duration_samples_seconds"`
}
type Workflow struct {
	Path string `json:"path"`
	Jobs []Job  `json:"jobs"`
}
type Failure struct {
	Workflow       string `json:"workflow"`
	Job            string `json:"job"`
	Step           string `json:"step"`
	Category       string `json:"category"`
	Test           string `json:"test"`
	Line           int    `json:"line"`
	SourceLine     int    `json:"source_line,omitempty"`
	RunID          int64  `json:"run_id"`
	Retries        int    `json:"retries"`
	SuspectedFlaky bool   `json:"suspected_flaky"`
}
type Note struct {
	Workflow string          `json:"workflow"`
	Job      string          `json:"job"`
	Line     int             `json:"line"`
	Title    string          `json:"title"`
	Reason   string          `json:"reason"`
	Check    string          `json:"check"`
	Diff     string          `json:"diff"`
	Patch    *domain.Finding `json:"-"`
}
type Selection struct {
	Workflow string `json:"workflow"`
	Job      string `json:"job"`
}
type Report struct {
	NotesHistorical bool         `json:"notes_historical,omitempty"`
	Profile         *StepProfile `json:"profile,omitempty"`
	Workflows       []Workflow   `json:"workflows"`
	Failures        []Failure    `json:"failures"`
	Notes           []Note       `json:"notes"`
	AINotice        string       `json:"ai_notice"`
	Inspected       []Selection  `json:"inspected"`
}

type entry struct {
	file    domain.WorkflowFile
	parsed  *astutil.ParsedWorkflow
	summary Job
}

func Build(ctx context.Context, in Input) (Report, error) {
	out := Report{Workflows: []Workflow{}, Failures: []Failure{}, Notes: []Note{}, Inspected: []Selection{}}
	entries := map[string]entry{}
	files := append([]domain.WorkflowFile(nil), in.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if len(files) > 40 {
		files = files[:40]
	}
	runs := map[[2]int64]domain.WorkflowRun{}
	for _, r := range in.Runs {
		if !r.IsForkPR {
			runs[[2]int64{r.ID, int64(max(1, r.RunAttempt))}] = r
		}
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		pw, err := astutil.ParseWorkflow(ctx, f.Path, f.RawYAML)
		if err != nil || pw.Workflow == nil {
			continue
		}
		w := Workflow{Path: f.Path, Jobs: []Job{}}
		ids := make([]string, 0, len(pw.Workflow.Jobs))
		for id := range pw.Workflow.Jobs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if len(ids) > 64 {
			ids = ids[:64]
		}
		for _, id := range ids {
			j := pw.Workflow.Jobs[id]
			if j == nil || j.Pos == nil {
				continue
			}
			s := Job{ID: id, Name: id, Line: j.Pos.Line, Needs: []string{}, Actions: []string{}, DurationSamples: []int{}}
			if j.Name != nil {
				s.Name = j.Name.Value
			}
			for _, n := range j.Needs {
				if n != nil {
					s.Needs = append(s.Needs, n.Value)
				}
			}
			if j.WorkflowCall != nil && j.WorkflowCall.Uses != nil {
				s.Reusable = j.WorkflowCall.Uses.Value
			}
			for _, st := range j.Steps {
				if st != nil {
					if a, ok := st.Exec.(*actionlint.ExecAction); ok && a.Uses != nil {
						s.Actions = append(s.Actions, a.Uses.Value)
					}
				}
			}
			for _, x := range in.Jobs {
				r, ok := runs[[2]int64{x.RunID, int64(max(1, x.RunAttempt))}]
				if ok && !x.IsForkPR && matchesWorkflow(r, f) && (x.Name == id || x.Name == s.Name) && x.Conclusion == "success" && x.DurationSeconds > 0 && len(s.DurationSamples) < 30 {
					s.DurationSamples = append(s.DurationSamples, x.DurationSeconds)
				}
			}
			w.Jobs = append(w.Jobs, s)
			entries[f.Path+"\x00"+id] = entry{f, pw, s}
		}
		out.Workflows = append(out.Workflows, w)
	}
	for _, j := range in.Jobs {
		r, ok := runs[[2]int64{j.RunID, int64(max(1, j.RunAttempt))}]
		if !ok || j.IsForkPR || j.Conclusion != "failure" {
			continue
		}
		for _, s := range j.Steps {
			if s.Conclusion != "failure" {
				continue
			}
			fail := Failure{Workflow: r.WorkflowPath, Job: j.Name, Step: s.Name, RunID: r.ID, Retries: max(0, r.RunAttempt-1)}
			for _, sig := range j.Signals {
				if sig.Category != "cache" {
					fail.Category = sig.Category
					fail.Test = sig.Test
					fail.SourceLine = sig.Line
					break
				}
			}
			for _, later := range in.Jobs {
				lr, exists := runs[[2]int64{later.RunID, int64(max(1, later.RunAttempt))}]
				if !exists || later.IsForkPR || later.Conclusion != "success" || later.RunID != j.RunID || max(1, later.RunAttempt) <= max(1, j.RunAttempt) || r.HeadSHA == "" || lr.HeadSHA != r.HeadSHA || (!sameWorkflow(r, lr)) || later.Name != j.Name || !later.CompletedAt.After(j.CompletedAt) {
					continue
				}
				fail.Retries = max(fail.Retries, later.RunAttempt-max(1, j.RunAttempt))
				for _, ls := range later.Steps {
					if ls.Name == s.Name && ls.Conclusion == "success" {
						fail.SuspectedFlaky = true
					}
				}
			}
			out.Failures = append(out.Failures, fail)
			if len(out.Failures) >= 100 {
				break
			}
		}
		if len(out.Failures) >= 100 {
			break
		}
	}

	// Rank known findings by team feedback and expose only verified changes.
	findings := append([]domain.Finding(nil), in.Findings...)
	sort.SliceStable(findings, func(i, j int) bool {
		return in.Preferences[string(findings[i].RuleID)] > in.Preferences[string(findings[j].RuleID)]
	})
	for _, f := range findings {
		if len(out.Notes) >= 4 {
			break
		}
		e, ok := entries[f.WorkflowPath+"\x00"+f.JobID]
		if !ok {
			continue
		}
		p, err := patcher.NewEngine(nil).PatchAndVerify(ctx, in.Repo, e.file, f)
		if err != nil {
			continue
		}
		f.UnifiedDiffPreview = p.UnifiedDiff
		f.PatchedYAML = p.PatchedYAML
		out.Notes = append(out.Notes, Note{Workflow: f.WorkflowPath, Job: f.JobID, Line: e.summary.Line, Title: guard.ScrubSecretsAndPII(f.Title), Reason: guard.ScrubSecretsAndPII(f.Rationale), Check: "Run the workflow and compare the results.", Diff: SafeNumericDiff(f.WorkflowPath, p.UnifiedDiff), Patch: &f})
	}
	if !in.AI {
		if !in.ProfileAt.IsZero() {
			out.Profile = buildProfile(in, entries)
		}
		out.AINotice = "AI investigation has not been requested."
		return out, nil
	}
	if !in.Client.Enabled() {
		out.AINotice = "AI investigation is unavailable; showing repository evidence."
		return out, nil
	}
	// Only identifiers and well-known lockfile names cross the model boundary.
	modelWorkflows := []Workflow{}
	for _, w := range out.Workflows {
		if !safeID(w.Path) {
			continue
		}
		mw := Workflow{Path: w.Path, Jobs: []Job{}}
		for _, j := range w.Jobs {
			if !safeID(j.ID) {
				continue
			}
			j.Name = j.ID
			j.Reusable = cleanID(j.Reusable)
			j.Needs = cleanIDs(j.Needs)
			j.Actions = cleanIDs(j.Actions)
			mw.Jobs = append(mw.Jobs, j)
		}
		modelWorkflows = append(modelWorkflows, mw)
	}
	locks := []string{}
	for _, l := range in.Repo.RootLockfiles {
		switch l {
		case "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "go.sum", "Cargo.lock", "poetry.lock", "Pipfile.lock", "Gemfile.lock", "composer.lock":
			locks = append(locks, l)
		}
	}
	manifest := map[string]any{"workflows": modelWorkflows, "root_lockfiles": locks, "preferences": in.Preferences, "request": in.Request, "previous": in.Previous, "prior_requests": in.PreviousRequests, "finding": in.Context}
	raw, selected, err := in.Client.Investigate(ctx, manifest, func(w, j string) (any, bool) {
		e, ok := entries[w+"\x00"+j]
		if !ok || !safeID(w) || !safeID(j) {
			return nil, false
		}
		failures := []Failure{}
		for _, f := range out.Failures {
			if f.Workflow == w && (f.Job == e.summary.ID || f.Job == e.summary.Name) {
				f.Job = cleanID(f.Job)
				f.Step = ""
				f.Category = cleanID(f.Category)
				// Test names are extracted from logs and are not sent to the model.
				f.Test = ""
				switch f.Category {
				case "timeout", "network", "test_failure":
				default:
					f.Category = ""
				}
				failures = append(failures, f)
			}
		}
		summary := e.summary
		summary.Name = summary.ID
		summary.Needs = cleanIDs(summary.Needs)
		summary.Actions = cleanIDs(summary.Actions)
		summary.Reusable = cleanID(summary.Reusable)
		cacheHits := 0
		for _, job := range in.Jobs {
			run, ok := runs[[2]int64{job.RunID, int64(max(1, job.RunAttempt))}]
			if !ok || job.IsForkPR || !matchesWorkflow(run, e.file) || (job.Name != summary.ID && job.Name != e.summary.Name) {
				continue
			}
			for _, sig := range job.Signals {
				if sig.CacheHit {
					cacheHits++
					break
				}
			}
		}
		job := e.parsed.Workflow.Jobs[j]
		var uploads []int
		for i, step := range job.Steps {
			if step == nil {
				continue
			}
			if a, ok := step.Exec.(*actionlint.ExecAction); ok && a.Uses != nil && strings.HasPrefix(a.Uses.Value, "actions/upload-artifact@") && a.Inputs["retention-days"] == nil {
				uploads = append(uploads, i+1)
			}
		}
		return map[string]any{"has_timeout": job.TimeoutMinutes != nil, "upload_steps_without_retention": uploads, "job": summary, "failures": failures, "cache_hit_samples": min(cacheHits, 30)}, true
	})
	if err != nil {
		out.AINotice = "AI investigation was unavailable; showing repository evidence."
		return out, nil
	}
	for _, s := range selected {
		out.Inspected = append(out.Inspected, Selection{s[0], s[1]})
	}
	var response struct {
		Notes []struct {
			Workflow string `json:"workflow"`
			Job      string `json:"job"`
			Step     int    `json:"step"`
			Title    string `json:"title"`
			Reason   string `json:"reason"`
			Check    string `json:"check"`
			Edit     struct {
				Kind  string `json:"kind"`
				Value int    `json:"value"`
			} `json:"edit"`
		} `json:"notes"`
	}
	if json.Unmarshal(raw, &response) != nil || len(response.Notes) > 4 {
		out.AINotice = "AI returned an invalid investigation; showing repository evidence."
		return out, nil
	}
	// AI suggestions take precedence when available, including requested revisions.
	out.Notes = []Note{}
	invalidNote := false
	for _, n := range response.Notes {
		e, ok := entries[n.Workflow+"\x00"+n.Job]
		inspected := false
		for _, s := range selected {
			if s[0] == n.Workflow && s[1] == n.Job {
				inspected = true
			}
		}
		if !ok || !inspected || !safe(n.Title, 120) || !safe(n.Reason, 500) || !safe(n.Check, 360) {
			invalidNote = true
			break
		}
		j := e.parsed.Workflow.Jobs[n.Job]
		if n.Step < 0 || n.Step > len(j.Steps) {
			invalidNote = true
			break
		}
		line := j.Pos.Line
		if n.Step > 0 {
			if j.Steps[n.Step-1] == nil || j.Steps[n.Step-1].Pos == nil {
				invalidNote = true
				break
			}
			line = j.Steps[n.Step-1].Pos.Line
		}
		note := Note{Workflow: n.Workflow, Job: n.Job, Line: line, Title: n.Title, Reason: n.Reason, Check: n.Check}
		spec := domain.PatchSpec{TargetJobID: n.Job}
		switch n.Edit.Kind {
		case "timeout":
			if n.Step != 0 || j.TimeoutMinutes != nil || len(e.summary.DurationSamples) < 3 || n.Edit.Value < 1 || n.Edit.Value > 360 {
				break
			}
			maxSec := 0
			for _, v := range e.summary.DurationSamples {
				maxSec = max(maxSec, v)
			}
			if n.Edit.Value*60 < maxSec*2 {
				break
			}
			spec.RuleID = domain.RuleMissingJobTimeout
			spec.RecommendedTimeoutMin = n.Edit.Value
		case "retention":
			if n.Step < 1 || n.Edit.Value < 7 || n.Edit.Value > 90 {
				break
			}
			st := j.Steps[n.Step-1]
			a, yes := st.Exec.(*actionlint.ExecAction)
			if !yes || a.Uses == nil || !strings.HasPrefix(a.Uses.Value, "actions/upload-artifact@") || a.Inputs["retention-days"] != nil {
				break
			}
			spec.RuleID = domain.RuleArtifactRetentionBloat
			spec.TargetStepIndex = n.Step - 1
			spec.RecommendedRetention = n.Edit.Value
		}
		if n.Edit.Kind != "none" && spec.RuleID == "" {
			invalidNote = true
			break
		}
		if spec.RuleID != "" {
			finding := domain.Finding{RepoID: in.Repo.ID, WorkflowPath: n.Workflow, JobID: n.Job, RuleID: spec.RuleID, Title: n.Title, Rationale: n.Reason, Patch: spec}
			finding.Fingerprint = domain.ComputeFingerprint(in.Repo.ID, n.Workflow, spec.RuleID, n.Job)
			if p, err := patcher.NewEngine(nil).PatchAndVerify(ctx, in.Repo, e.file, finding); err == nil {
				finding.UnifiedDiffPreview = p.UnifiedDiff
				finding.PatchedYAML = p.PatchedYAML
				note.Diff = SafeNumericDiff(n.Workflow, p.UnifiedDiff)
				note.Patch = &finding
				if note.Diff == "" {
					invalidNote = true
					break
				}
			} else {
				invalidNote = true
				break
			}
		}
		out.Notes = append(out.Notes, note)
	}
	if invalidNote {
		out.Notes = []Note{}
		out.AINotice = "AI returned an invalid investigation; showing repository evidence."
		return out, nil
	}
	if len(out.Notes) == 0 {
		out.AINotice = "AI returned no valid actionable notes; showing repository evidence."
	}
	return out, nil
}
func matchesWorkflow(r domain.WorkflowRun, f domain.WorkflowFile) bool {
	if r.WorkflowPath != "" {
		return r.WorkflowPath == f.Path
	}
	return r.WorkflowID != 0 && f.GitHubWorkflowID != 0 && r.WorkflowID == f.GitHubWorkflowID
}
func safe(s string, n int) bool {
	return len(strings.TrimSpace(s)) > 0 && len(s) <= n && !strings.ContainsAny(s, "<>`$\n\r") && guard.ScrubSecretsAndPII(s) == s
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_./@-]{1,200}$`)

func safeID(s string) bool { return identifier.MatchString(s) && guard.ScrubSecretsAndPII(s) == s }
func cleanID(s string) string {
	if safeID(s) {
		return s
	}
	return ""
}
func cleanIDs(v []string) []string {
	out := []string{}
	for _, s := range v {
		if safeID(s) && len(out) < 60 {
			out = append(out, s)
		}
	}
	return out
}

func sameWorkflow(a, b domain.WorkflowRun) bool {
	if a.WorkflowID != 0 && b.WorkflowID != 0 {
		return a.WorkflowID == b.WorkflowID
	}
	return a.WorkflowPath != "" && a.WorkflowPath == b.WorkflowPath
}

var numericEdit = regexp.MustCompile(`^[+-]\s*(timeout-minutes|retention-days):\s*[0-9]+\s*$`)
var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// SafeNumericDiff emits zero-context, applicable hunks only when every changed line
// is an allowlisted integer field. Context and arbitrary shell text never leave the server.
func SafeNumericDiff(path, diff string) string {
	if !safeID(path) || len(diff) > 65536 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", path, path)
	oldLine, newLine := 0, 0
	var changes []string
	oldStart, newStart, oldCount, newCount := 0, 0, 0, 0
	flush := func() {
		if len(changes) == 0 {
			return
		}
		a, b := oldStart, newStart
		if oldCount == 0 {
			a--
		}
		if newCount == 0 {
			b--
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", a, oldCount, b, newCount)
		for _, l := range changes {
			out.WriteString(l + "\n")
		}
		changes = nil
		oldCount = 0
		newCount = 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || line == "" {
			continue
		}
		if strings.HasPrefix(line, "@@") {
			flush()
			m := hunkHeader.FindStringSubmatch(line)
			if len(m) != 5 {
				return ""
			}
			oldLine, _ = strconv.Atoi(m[1])
			newLine, _ = strconv.Atoi(m[3])
			if m[2] == "0" {
				oldLine++
			}
			if m[4] == "0" {
				newLine++
			}
			continue
		}
		switch line[0] {
		case ' ':
			flush()
			oldLine++
			newLine++
		case '+', '-':
			if !numericEdit.MatchString(line) || oldLine == 0 || newLine == 0 {
				return ""
			}
			if len(changes) == 0 {
				oldStart, newStart = oldLine, newLine
			}
			changes = append(changes, line)
			if line[0] == '+' {
				newCount++
				newLine++
			} else {
				oldCount++
				oldLine++
			}
		default:
			return ""
		}
	}
	flush()
	if out.Len() == len("--- a/"+path+"\n+++ b/"+path+"\n") {
		return ""
	}
	return out.String()
}

func EditContext(p domain.PatchSpec) EditValues {
	e := EditValues{Step: p.TargetStepIndex}
	switch p.RuleID {
	case domain.RuleMissingJobTimeout:
		e.Kind = "timeout"
		e.Timeout = p.RecommendedTimeoutMin
	case domain.RuleArtifactRetentionBloat:
		e.Kind = "retention"
		e.Retention = p.RecommendedRetention
	}
	e.CurrentRunner = safeRunner(p.CurrentRunner)
	e.RecommendedRunner = safeRunner(p.RecommendedRunner)
	return e
}
func safeRunner(s string) string {
	lower := strings.ToLower(s)
	if len(s) <= 64 && safeID(s) && (strings.HasPrefix(lower, "ubuntu-") || strings.HasPrefix(lower, "windows-") || strings.HasPrefix(lower, "macos-") || lower == "self-hosted") {
		return s
	}
	return ""
}
func ContextFor(f domain.Finding, pr *domain.OptimizationPR) *FindingContext {
	rule := cleanID(string(f.RuleID))
	workflow, job := cleanID(f.WorkflowPath), cleanID(f.JobID)
	if rule == "" || workflow == "" || job == "" {
		return nil
	}
	patch := f.Patch
	if patch.RuleID == "" {
		patch.RuleID = f.RuleID
	}
	c := &FindingContext{Workflow: workflow, Job: job, Rule: rule, Recommendation: strings.ToLower(strings.ReplaceAll(rule, "_", " ")), Edit: EditContext(patch)}
	if c.Edit.Timeout > 0 {
		c.Recommendation = fmt.Sprintf("Set the job timeout to %d minutes", c.Edit.Timeout)
	}
	if c.Edit.Retention > 0 {
		c.Recommendation = fmt.Sprintf("Set artifact retention to %d days", c.Edit.Retention)
	}
	if pr != nil {
		c.PR = &PRContext{Number: pr.GitHubPRNumber, Status: cleanID(string(pr.State)), Benchmark: cleanID(string(pr.BenchmarkStatus))}
	}
	return c
}
func PreviousNote(n Note, decision string, f *domain.Finding) PriorNote {
	title := ""
	if safe(n.Title, 120) {
		title = n.Title
	}
	p := PriorNote{Workflow: cleanID(n.Workflow), Job: cleanID(n.Job), Title: title, Decision: decision}
	if f != nil {
		p.Edit = EditContext(f.Patch)
	}
	return p
}
