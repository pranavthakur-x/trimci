package analyzer

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/rhysd/actionlint"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/pricing"
)

const defaultObservationDays = 14

// BoundObservationWindow keeps runs from the last maxDays and reports the span those runs actually cover.
// A short sample is not treated as a full 14-day window.
func BoundObservationWindow(runs []domain.WorkflowRun, jobs []domain.WorkflowJob, now time.Time, maxDays int) ([]domain.WorkflowRun, []domain.WorkflowJob, int) {
	if maxDays <= 0 {
		maxDays = defaultObservationDays
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := now.Add(-time.Duration(maxDays) * 24 * time.Hour)

	kept := make([]domain.WorkflowRun, 0, len(runs))
	keepID := make(map[int64]bool, len(runs))
	var oldest time.Time
	for _, run := range runs {
		ts := run.CreatedAt
		if ts.IsZero() {
			ts = run.StartedAt
		}
		if !ts.IsZero() && ts.Before(cutoff) {
			continue
		}
		kept = append(kept, run)
		keepID[run.ID] = true
		if !ts.IsZero() && (oldest.IsZero() || ts.Before(oldest)) {
			oldest = ts
		}
	}

	keptJobs := make([]domain.WorkflowJob, 0, len(jobs))
	for _, job := range jobs {
		if keepID[job.RunID] {
			keptJobs = append(keptJobs, job)
		}
	}

	days := maxDays
	if !oldest.IsZero() {
		span := int(now.Sub(oldest).Hours()/24) + 1
		if span < 1 {
			span = 1
		}
		if span < days {
			days = span
		}
	}
	return kept, keptJobs, days
}

// AnalysisInput encapsulates all static AST, governance, and runtime telemetry for analyzing one workflow file.
type AnalysisInput struct {
	Repo            domain.Repository
	Workflow        domain.WorkflowFile
	Parsed          *astutil.ParsedWorkflow
	Runs            []domain.WorkflowRun
	Jobs            []domain.WorkflowJob
	JobsByRun       map[int64][]domain.WorkflowJob
	CacheEvents     []domain.CacheEvent
	CacheSnap       domain.CacheSnapshot
	ObservationDays int
	// IncludeBelowFloor keeps findings below MinMonthlySavingsUSD for read-only audit reports.
	IncludeBelowFloor bool
}

// RuleDetector is the Strategy interface implemented by every deterministic waste detector.
type RuleDetector interface {
	ID() domain.RuleID
	Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error)
}

// Engine executes all registered RuleDetectors against a workflow with per-rule tracing and circuit-breaking.
type Engine struct {
	detectors     []RuleDetector
	demotedRules  map[domain.RuleID]bool // Advisory-only circuit-breaker set (no Auto-PR)
	disabledRules map[domain.RuleID]bool // Hard-blocked rules (e.g., unsafe edit detected in field trial)
}

// NewDefaultEngine constructs an Engine loaded with all 14 Wave-1 and Wave-2 deterministic detectors.
func NewDefaultEngine() *Engine {
	return &Engine{
		detectors: []RuleDetector{
			// Wave 1
			&concurrencyCancelRule{},
			&duplicatePushPRTriggerRule{},
			&missingPathFiltersRule{},
			&missingDepCacheRule{},
			&brokenOrThrashingCacheRule{},
			&missingDockerGHACacheRule{},
			// Wave 2
			&missingJobTimeoutRule{},
			&artifactRetentionBloatRule{},
			&microJobRoundingTaxRule{},
			&macOSWindowsOverkillRule{},
			&arm64RunnerArbitrageRule{},
			&oversizedRunnerRightsizeRule{},
			&shallowCheckoutOptRule{},
			&criticalPathParallelShardRule{},
		},
		demotedRules:  make(map[domain.RuleID]bool),
		disabledRules: make(map[domain.RuleID]bool),
	}
}

// SetRuleDemoted toggles Google Tricorder's <80% acceptance circuit breaker for a rule.
func (e *Engine) SetRuleDemoted(ruleID domain.RuleID, demoted bool) {
	if e.demotedRules == nil {
		e.demotedRules = make(map[domain.RuleID]bool)
	}
	e.demotedRules[ruleID] = demoted
}

// IsRuleDemoted reports whether a rule has been demoted from Auto-PR to opt-in checkbox only.
func (e *Engine) IsRuleDemoted(ruleID domain.RuleID) bool {
	return e != nil && e.demotedRules[ruleID]
}

// SetRuleDisabled hard-blocks a rule (e.g., after an unsafe checked edit in a field trial).
func (e *Engine) SetRuleDisabled(ruleID domain.RuleID, disabled bool) {
	if e.disabledRules == nil {
		e.disabledRules = make(map[domain.RuleID]bool)
	}
	e.disabledRules[ruleID] = disabled
}

// IsRuleDisabled reports whether a rule is disabled from emitting findings.
func (e *Engine) IsRuleDisabled(ruleID domain.RuleID) bool {
	return e != nil && e.disabledRules[ruleID]
}

// Analyze runs all eligible rules against a workflow, enforces repo ignore settings & edge-case deduplication,
// and returns findings sorted deterministically by highest monthly USD (then minutes) saved.
func (e *Engine) Analyze(ctx context.Context, in *AnalysisInput) (findings []domain.Finding, err error) {
	ctx, span := obs.StartSpan(ctx, "analyzer.Engine.Analyze")
	defer span.End(&err)

	if in == nil {
		return nil, apperr.New(apperr.CodeInvalidInput, "analyzer.Engine.Analyze", "nil AnalysisInput")
	}
	if in.Repo.Config.Version == 0 {
		in.Repo.Config = domain.DefaultRepoConfig()
	}
	if in.Repo.DefaultBranch == "" {
		in.Repo.DefaultBranch = "main"
	}
	if in.ObservationDays <= 0 {
		in.ObservationDays = 14
	}
	if in.Repo.Config.IsWorkflowIgnored(in.Workflow.Path) {
		span.AddAttr(slog.Bool("workflow_ignored", true))
		return nil, nil
	}

	if in.Parsed == nil {
		parsed, pErr := astutil.ParseWorkflow(ctx, in.Workflow.Path, in.Workflow.RawYAML)
		if pErr != nil {
			return nil, pErr
		}
		in.Parsed = parsed
	}

	// Normalize telemetry: deduplicate rerun skew (Edge Case #16) and map jobs by RunID if not pre-indexed.
	normalizeTelemetry(in)

	now := time.Now().UTC()
	for _, det := range e.detectors {
		ruleID := det.ID()
		if e.IsRuleDisabled(ruleID) || in.Repo.Config.IsRuleIgnored(ruleID) {
			continue
		}

		ruleCtx, ruleSpan := obs.StartSpan(ctx, "analyzer.rule."+string(ruleID), slog.String("workflow", in.Workflow.Path))
		found, dErr := det.Detect(ruleCtx, in)
		ruleSpan.End(&dErr)
		if dErr != nil {
			return nil, dErr
		}

		for _, f := range found {
			// Enforce repository noise floor unless IncludeBelowFloor is requested for full audit display
			// or repo is public (where dollar rate on standard runners is $0, so we check >= 60 min/mo).
			// Overlaps are read-only evidence, never candidates for automated work.
			observed := ruleID == domain.RuleConcurrencyCancel && f.Evidence.SupersededRunsCount > 0
			if !in.IncludeBelowFloor && !observed {
				meetsUSD := f.EstMonthlySavingsUSD >= in.Repo.Config.MinMonthlySavingsUSD
				meetsPublicMins := !in.Repo.IsPrivate && f.EstMonthlyMinsSaved >= 60
				meetsSpeedGoal := in.Repo.Config.Objective != domain.ObjectiveCostFirst && f.EstPRLatencySavedSec >= 120
				if !meetsUSD && !meetsPublicMins && !meetsSpeedGoal {
					continue
				}
			}

			if f.ID == "" {
				f.ID = obs.NewID(obs.PrefixFinding)
			}
			f.RepoID = in.Repo.ID
			f.WorkflowPath = in.Workflow.Path
			f.RuleID = ruleID
			f.Fingerprint = domain.ComputeFingerprint(in.Repo.ID, in.Workflow.Path, ruleID, f.JobID)
			if f.Status == "" {
				f.Status = domain.FindingOpen
			}
			if f.Title == "" {
				f.Title = ruleID.Title()
			}
			f.CreatedAt = now
			f.UpdatedAt = now
			findings = append(findings, f)
		}
	}

	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].EstMonthlySavingsUSD != findings[j].EstMonthlySavingsUSD {
			return findings[i].EstMonthlySavingsUSD > findings[j].EstMonthlySavingsUSD
		}
		if findings[i].EstMonthlyMinsSaved != findings[j].EstMonthlyMinsSaved {
			return findings[i].EstMonthlyMinsSaved > findings[j].EstMonthlyMinsSaved
		}
		return findings[i].Fingerprint < findings[j].Fingerprint
	})

	span.AddAttr(slog.Int("findings_count", len(findings)))
	return findings, nil
}

func normalizeTelemetry(in *AnalysisInput) {
	if in.JobsByRun == nil {
		in.JobsByRun = make(map[int64][]domain.WorkflowJob)
	}
	forkRuns := make(map[int64]bool, len(in.Runs))
	for _, r := range in.Runs {
		if r.IsForkPR {
			forkRuns[r.ID] = true
		}
	}

	for idx := range in.Jobs {
		j := &in.Jobs[idx]
		if forkRuns[j.RunID] {
			j.IsForkPR = true
		}
		if !j.StartedAt.IsZero() && !j.CompletedAt.IsZero() {
			j.DurationSeconds = pricing.SafeDurationSeconds(j.StartedAt, j.CompletedAt)
		} else if j.DurationSeconds < 0 {
			j.DurationSeconds = 0
		}
		j.BilledMinutes = pricing.BilledMinutesFromSeconds(j.DurationSeconds)
	}

	pricing.ResolveJobRates(context.Background(), in.Repo, in.Jobs)
	if len(in.JobsByRun) == 0 && len(in.Jobs) > 0 {
		for _, j := range in.Jobs {
			in.JobsByRun[j.RunID] = append(in.JobsByRun[j.RunID], j)
		}
	}
}

// Shared AST & Telemetry helpers across Wave 1 and Wave 2 detectors.

var statefulDeployCommands = map[string]bool{
	"terraform":  true,
	"tofu":       true,
	"pulumi":     true,
	"kubectl":    true,
	"helm":       true,
	"serverless": true,
	"flyctl":     true,
	"fly":        true,
	"eb":         true,
}

// workflowHasStatefulDeploy detects Edge Case #3 (Terraform / Kubernetes / Package Publish / Environment Deploys).
func workflowHasStatefulDeploy(pw *astutil.ParsedWorkflow) bool {
	if pw == nil || pw.Workflow == nil {
		return false
	}
	for jobID, job := range pw.Workflow.Jobs {
		if job == nil {
			continue
		}
		if job.Environment != nil {
			return true
		}
		for _, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			if act, ok := step.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
				u := strings.ToLower(act.Uses.Value)
				if strings.Contains(u, "deploy") || strings.Contains(u, "release") ||
					strings.Contains(u, "publish") || strings.Contains(u, "terraform") ||
					strings.Contains(u, "aws-actions/amazon-ecs") {
					return true
				}
			}
		}
		for _, stepCmds := range pw.JobShellCommands[jobID] {
			for _, cmd := range stepCmds {
				base := strings.ToLower(cmd.Name)
				if statefulDeployCommands[base] {
					return true
				}
				joined := base + " " + strings.ToLower(strings.Join(cmd.Args, " "))
				if strings.Contains(joined, "npm publish") ||
					strings.Contains(joined, "pnpm publish") ||
					strings.Contains(joined, "cargo publish") ||
					strings.Contains(joined, "twine upload") ||
					strings.Contains(joined, "gh release") ||
					strings.Contains(joined, "docker push") {
					return true
				}
			}
		}
	}
	return false
}

func isReleaseOrAuditWorkflow(path string, pw *astutil.ParsedWorkflow) bool {
	lower := strings.ToLower(path)
	if strings.Contains(lower, "release") || strings.Contains(lower, "deploy") ||
		strings.Contains(lower, "publish") || strings.Contains(lower, "sbom") ||
		strings.Contains(lower, "compliance") {
		return true
	}
	if pw != nil && (pw.HasEvent("release") || pw.HasEvent("deployment")) {
		return true
	}
	return false
}

func sortedJobIDs(wf *actionlint.Workflow) []string {
	if wf == nil {
		return nil
	}
	ids := make([]string, 0, len(wf.Jobs))
	for id := range wf.Jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func jobStaticLabels(job *actionlint.Job) ([]string, bool) {
	if job == nil || job.RunsOn == nil {
		return nil, false
	}
	// Edge Case #11: Dynamic ${{ ... }} expression in runs-on MUST NOT be overwritten statically!
	if job.RunsOn.LabelsExpr != nil && job.RunsOn.LabelsExpr.Value != "" {
		return nil, false
	}
	var out []string
	for _, l := range job.RunsOn.Labels {
		if l == nil {
			continue
		}
		if l.ContainsExpression() {
			return nil, false
		}
		out = append(out, l.Value)
	}
	return out, len(out) > 0
}

func filterJobsByName(jobs []domain.WorkflowJob, jobID string, jobObj *actionlint.Job) []domain.WorkflowJob {
	targetDisplay := ""
	if jobObj != nil && jobObj.Name != nil && !jobObj.Name.ContainsExpression() {
		targetDisplay = strings.ToLower(strings.TrimSpace(jobObj.Name.Value))
	}
	idLower := strings.ToLower(jobID)
	var matched []domain.WorkflowJob
	for _, j := range jobs {
		jn := strings.ToLower(strings.TrimSpace(j.Name))
		if jn == idLower || (targetDisplay != "" && (jn == targetDisplay || strings.HasPrefix(jn, targetDisplay+" ("))) || strings.HasPrefix(jn, idLower+" (") {
			matched = append(matched, j)
		}
	}
	return matched
}

func percentileDurationSec(jobs []domain.WorkflowJob, pct float64) int {
	var vals []int
	for _, j := range jobs {
		if j.DurationSeconds > 0 {
			vals = append(vals, j.DurationSeconds)
		}
	}
	if len(vals) == 0 {
		return 0
	}
	sort.Ints(vals)
	idx := int(math.Ceil((pct/100.0)*float64(len(vals)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(vals) {
		idx = len(vals) - 1
	}
	return vals[idx]
}

func roundUSD(v float64) float64 {
	return math.Round(v*100) / 100
}
