package ghapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/benchmark"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/validation"
)

// Orchestrator coordinates end-to-end repository backfills, 14-rule analysis, surgical Draft-PR opening,
// Zero-Login GitHub Issue checkbox updates, 10 GB cache GC, and live 2-pass benchmark promotions.
type Orchestrator struct {
	benchmarkMu sync.Mutex
	reviewerMu  sync.RWMutex
	store       store.Store
	gh          GitHubGateway
	analyzer    *analyzer.Engine
	patcher     *patcher.Engine
	confidence  *benchmark.ConfidenceTracker
	reviewer    assist.Client
}

// NewOrchestrator constructs a full TrimCI domain orchestrator.
func NewOrchestrator(
	st store.Store,
	gh GitHubGateway,
	ae *analyzer.Engine,
	pe *patcher.Engine,
	ct *benchmark.ConfidenceTracker,
) *Orchestrator {
	if ae == nil {
		ae = analyzer.NewDefaultEngine()
	}
	if pe == nil {
		pe = patcher.NewEngine(ae)
	}
	if ct == nil {
		ct = benchmark.NewConfidenceTracker()
	}
	return &Orchestrator{
		store:      st,
		gh:         gh,
		analyzer:   ae,
		patcher:    pe,
		confidence: ct,
	}
}

// SyncAuditResult summarizes a complete repository backfill, waste audit, cache GC, and Auto-PR pass.
type SyncAuditResult struct {
	Checks         []validation.Check
	Repo           domain.Repository
	Findings       []domain.Finding
	EvictedCaches  int
	OpenedDraftPRs []domain.OptimizationPR
	IssueNumber    int
}

// SyncAndAuditRepository executes the <90s instant 14-day backfill, runs all 14 detectors + 4-compiler patcher,
// purges stale closed-PR caches if >7.5 GB, updates the Zero-Login Control Center Issue, and opens up to
// `MaxOpenPRs` silent Draft PRs when Auto-PR mode is enabled.
func (o *Orchestrator) SyncAndAuditRepository(
	ctx context.Context,
	installationID int64,
	owner, repoName string,
	readOnlyCLI bool,
) (out SyncAuditResult, err error) {
	ctx = obs.WithInstallationID(ctx, installationID)
	ctx = obs.WithRepo(ctx, owner+"/"+repoName)
	ctx, span := obs.StartSpan(ctx, "ghapp.Orchestrator.SyncAndAuditRepository", slog.Bool("read_only_cli", readOnlyCLI))
	defer span.End(&err)

	repo, workflows, fErr := o.gh.FetchRepositorySnapshot(ctx, installationID, owner, repoName)
	if fErr != nil {
		return SyncAuditResult{}, fErr
	}
	runs, jobs, cacheEvents, cacheSnap, openPRRefs, tErr := o.gh.FetchRecentTelemetry(ctx, installationID, repo, 35)
	if tErr != nil {
		if !errors.Is(tErr, errActionsUnavailable) || len(workflows) != 0 {
			return SyncAuditResult{}, tErr
		}
		cacheSnap = domain.CacheSnapshot{RepoID: repo.ID, CapturedAt: time.Now().UTC()}
	}
	if err := ctx.Err(); err != nil {
		return SyncAuditResult{}, err
	}
	runs, jobs, observationDays := analyzer.BoundObservationWindow(runs, jobs, time.Now().UTC(), 14)

	repo.BackfillStatus = "scanning"
	if o.store != nil {
		if pErr := EnsureOrgAndInstallation(ctx, o.store, installationID, repo.OwnerGitHubID, ownerLogin(repo.FullName, owner), repo.Config.Mode); pErr != nil {
			return SyncAuditResult{}, pErr
		}
		if uErr := o.store.UpsertRepository(ctx, repo); uErr != nil {
			return SyncAuditResult{}, uErr
		}
		if wErr := o.store.ReplaceWorkflowFiles(ctx, repo.ID, workflows); wErr != nil {
			return SyncAuditResult{}, wErr
		}
		if rErr := o.store.RecordWorkflowRuns(ctx, runs); rErr != nil {
			return SyncAuditResult{}, rErr
		}
		if jErr := o.store.RecordWorkflowJobs(ctx, jobs); jErr != nil {
			return SyncAuditResult{}, jErr
		}
		if cErr := o.store.RecordCacheEvents(ctx, cacheEvents); cErr != nil {
			return SyncAuditResult{}, cErr
		}
		if sErr := o.store.SaveCacheSnapshot(ctx, cacheSnap); sErr != nil {
			return SyncAuditResult{}, sErr
		}
	}

	var currentCancellationIDs []string
	unknownIncompleteWorkflow := false
	for _, run := range runs {
		if !run.JobsIncomplete || run.WorkflowPath != "" {
			continue
		}
		matched := false
		for _, wf := range workflows {
			if wf.GitHubWorkflowID != 0 && wf.GitHubWorkflowID == run.WorkflowID {
				matched = true
				break
			}
		}
		if !matched {
			unknownIncompleteWorkflow = true
			break
		}
	}
	wfByPath := make(map[string]domain.WorkflowFile, len(workflows))
	for _, wf := range workflows {
		wfByPath[wf.Path] = wf
		wfRuns, wfJobs, wfEvents := workflowTelemetry(runs, jobs, cacheEvents, wf)
		wfFindings, aErr := o.analyzer.Analyze(ctx, &analyzer.AnalysisInput{
			Repo:              repo,
			Workflow:          wf,
			Runs:              wfRuns,
			Jobs:              wfJobs,
			CacheEvents:       wfEvents,
			CacheSnap:         cacheSnap,
			ObservationDays:   observationDays,
			IncludeBelowFloor: readOnlyCLI || repo.Config.Mode == domain.ModeReadOnly,
		})
		if aErr != nil {
			continue
		}

		incompleteJobs := unknownIncompleteWorkflow
		for _, run := range wfRuns {
			if run.JobsIncomplete {
				incompleteJobs = true
				break
			}
		}
		for _, f := range wfFindings {
			if f.RuleID == domain.RuleConcurrencyCancel && incompleteJobs && f.Evidence.Replay != nil {
				f.Evidence.Replay.ReviewReason = "Some workflow job history could not be retrieved; run a fresh scan before considering cancellation."
				f.Evidence.Replay.RoundedMinutes = nil
				f.EstMonthlySavingsUSD, f.EstMonthlyMinsSaved, f.EstPRLatencySavedSec = 0, 0, 0
			}
			// Evidence remains useful when a workflow needs manual review.
			if r := f.Evidence.Replay; r == nil || r.ReviewReason == "" {
				pRes, pErr := o.patcher.PatchAndVerify(ctx, repo, wf, f)
				if pErr != nil {
					// Any candidate patch that fails any of the 4 compilers is silently filtered out!
					continue
				}
				f.UnifiedDiffPreview = guard.ScrubSecrets(pRes.UnifiedDiff)
				f.PatchedYAML = pRes.PatchedYAML
			}
			if o.store != nil {
				saved, uErr := o.store.UpsertFinding(ctx, f)
				if uErr != nil {
					return SyncAuditResult{}, uErr
				}
				saved.PatchedYAML = f.PatchedYAML
				f = saved
			}
			if f.RuleID == domain.RuleConcurrencyCancel {
				currentCancellationIDs = append(currentCancellationIDs, f.ID)
			}
			out.Findings = append(out.Findings, f)
		}
	}

	if err := ctx.Err(); err != nil {
		return SyncAuditResult{}, err
	}
	if o.store != nil {
		if e := o.store.ReconcileCancellationFindings(ctx, repo.ID, currentCancellationIDs); e != nil {
			return SyncAuditResult{}, e
		}
	}

	repo.BackfillStatus = "completed"
	if o.store != nil {
		if e := o.store.UpsertRepository(ctx, repo); e != nil {
			return SyncAuditResult{}, e
		}
	}
	out.Repo = repo
	if readOnlyCLI {
		out.Checks = validation.Repository(ctx, repo, workflows).Checks
		return out, nil
	}
	if repo.Config.Mode == domain.ModeReadOnly {
		return out, nil
	}

	// Lock 2: Active 10 GB Merged-Branch Cache Garbage Collector
	if repo.Config.EnableCacheAutoCleaner && openPRRefs != nil {
		evictIDs := firewall.SelectEvictableCaches(ctx, cacheSnap, repo.DefaultBranch, openPRRefs, time.Now().UTC())
		for _, cid := range evictIDs {
			if o.gh.DeleteCacheEntry(ctx, installationID, owner, repoName, cid) == nil {
				out.EvictedCaches++
			}
		}
	}

	// Open silent Draft PRs up to MaxOpenPRs cap when not in Read-Only mode
	if repo.Config.Mode != domain.ModeReadOnly && repo.Config.MaxOpenPRs > 0 {
		openCount := o.countActiveRepoPRs(ctx, repo.ID)
		for idx := range out.Findings {
			if openCount >= repo.Config.MaxOpenPRs {
				break
			}
			f := &out.Findings[idx]
			if f.RuleID == domain.RuleConcurrencyCancel || f.Status != domain.FindingOpen || f.Evidence.SampledRunsCount == 0 || o.confidence.ShouldDemoteRule(f.RuleID) {
				continue
			}
			wf := wfByPath[f.WorkflowPath]
			pr, prErr := o.openDraftPRForFinding(ctx, repo, wf, *f)
			if prErr == nil {
				openCount++
				f.Status = domain.FindingPRCreated
				out.OpenedDraftPRs = append(out.OpenedDraftPRs, pr)
			}
		}
	}

	// Lock 4: Upsert Zero-Login Pinned GitHub Issue "Savings Control Center"
	var actionable []domain.Finding
	for _, f := range out.Findings {
		if f.RuleID != domain.RuleConcurrencyCancel {
			actionable = append(actionable, f)
		}
	}
	issueBody := firewall.RenderControlCenterIssue(repo, actionable, len(runs), 0)
	if issNum, iErr := o.gh.UpsertControlCenterIssue(ctx, installationID, owner, repoName, repo.ControlCenterIssueNum, "⚡ TrimCI Savings Control Center", issueBody); iErr == nil {
		repo.ControlCenterIssueNum = issNum
		out.IssueNumber = issNum
		if o.store != nil {
			_ = o.store.UpsertRepository(ctx, repo)
		}
	}

	return out, nil
}

func (o *Orchestrator) openDraftPRForFinding(ctx context.Context, repo domain.Repository, wf domain.WorkflowFile, f domain.Finding) (domain.OptimizationPR, error) {
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return domain.OptimizationPR{}, apperr.New(apperr.CodeInvalidInput, "ghapp.openDraftPRForFinding", "invalid repo name")
	}
	patched := f.PatchedYAML
	if len(patched) == 0 {
		pRes, err := o.patcher.PatchAndVerify(ctx, repo, wf, f)
		if err != nil {
			return domain.OptimizationPR{}, err
		}
		patched = pRes.PatchedYAML
	}

	shortFP := f.Fingerprint
	if len(shortFP) > 8 {
		shortFP = shortFP[:8]
	}
	branchName := fmt.Sprintf("%s%s-%s", TrimCIBranchPrefix, strings.ToLower(string(f.RuleID)), shortFP)

	prRecord := domain.OptimizationPR{
		ID:              obs.NewID(obs.PrefixPR),
		FindingID:       f.ID,
		RepoID:          repo.ID,
		WorkflowPath:    f.WorkflowPath,
		RuleID:          f.RuleID,
		BranchName:      branchName,
		State:           domain.PRStateDraft,
		BenchmarkStatus: domain.BenchBenchmarking,
	}

	badge := o.confidence.RenderConfidenceBadge(f.RuleID, "github-actions")
	prBody := benchmark.RenderPRBody(repo.FullName, f, prRecord, nil, badge)
	prTitle := fmt.Sprintf("ci(trimci): %s (Est. -$%.0f/mo)", strings.ToLower(f.Title), f.EstMonthlySavingsUSD)

	created, err := o.gh.OpenSignedDraftPR(
		ctx,
		repo.InstallationID,
		repo,
		branchName,
		f.WorkflowPath,
		patched,
		prTitle,
		prTitle,
		prBody,
	)
	if err != nil {
		return domain.OptimizationPR{}, err
	}

	prRecord.GitHubPRNumber = created.Number
	prRecord.HeadSHA = created.HeadSHA
	if o.store != nil {
		_ = o.store.UpsertOptimizationPR(ctx, prRecord)
		_ = o.store.UpdateFindingStatus(ctx, f.ID, domain.FindingPRCreated, nil)
	}
	return prRecord, nil
}

// HandleIssueCheckboxEdit processes user ticks inside the Zero-Login Control Center GitHub Issue.
func (o *Orchestrator) HandleIssueCheckboxEdit(ctx context.Context, repoID int64, issueNumber int, beforeMD, afterMD string) (openedPRs int, err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.Orchestrator.HandleIssueCheckboxEdit", slog.Int64("repo_id", repoID), slog.Int("issue", issueNumber))
	defer span.End(&err)

	if o.store == nil {
		return 0, apperr.New(apperr.CodeInternal, "ghapp.HandleIssueCheckboxEdit", "store not configured")
	}
	repo, rErr := o.store.GetRepository(ctx, repoID)
	if rErr != nil {
		return 0, rErr
	}
	if repo.ControlCenterIssueNum <= 0 || issueNumber != repo.ControlCenterIssueNum {
		return 0, nil
	}

	mutations := firewall.ParseCheckboxDiff(beforeMD, afterMD)
	wfs, _ := o.store.ListWorkflowFiles(ctx, repoID)
	wfMap := make(map[string]domain.WorkflowFile, len(wfs))
	for _, wf := range wfs {
		wfMap[wf.Path] = wf
	}

	configChanged := false
	for _, m := range mutations {
		switch m.Namespace {
		case "finding":
			if !m.Checked {
				continue
			}
			f, fErr := o.store.GetFinding(ctx, m.Target)
			if fErr != nil || f.RuleID == domain.RuleConcurrencyCancel || f.RepoID != repoID || f.Status != domain.FindingOpen || repo.Config.Mode == domain.ModeReadOnly {
				continue
			}
			wf, ok := wfMap[f.WorkflowPath]
			if !ok {
				continue
			}
			if _, prErr := o.openDraftPRForFinding(ctx, repo, wf, f); prErr == nil {
				openedPRs++
			}
		case "setting":
			configChanged = true
			switch m.Target {
			case "auto_pr":
				if m.Checked {
					repo.Config.Mode = domain.ModeAutoPR
				} else {
					repo.Config.Mode = domain.ModeReadOnly
				}
			case "draft_first":
				repo.Config.OpenAsDraftFirst = m.Checked
			case "cost_guardrail":
				repo.Config.EnablePRCostGuardrail = m.Checked
			case "cache_cleaner":
				repo.Config.EnableCacheAutoCleaner = m.Checked
			}
		}
	}

	if configChanged {
		_ = o.store.UpsertRepository(ctx, repo)
	}
	return openedPRs, nil
}

// HandlePRCheckboxEdit processes zero-typing checkboxes inside an active TrimCI optimization PR.
func (o *Orchestrator) HandlePRCheckboxEdit(ctx context.Context, repoID int64, prNumber int, beforeMD, afterMD string) (err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.Orchestrator.HandlePRCheckboxEdit", slog.Int("pr", prNumber))
	defer span.End(&err)

	if o.store == nil {
		return nil
	}
	repo, rErr := o.store.GetRepository(ctx, repoID)
	if rErr != nil {
		return rErr
	}
	pr, ok, pErr := o.store.GetOptimizationPRByNumber(ctx, repoID, prNumber)
	if pErr != nil || !ok {
		return pErr
	}
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return nil
	}
	owner, repoName := parts[0], parts[1]

	for _, m := range firewall.ParseCheckboxDiff(beforeMD, afterMD) {
		if m.Namespace != "pr-action" || !m.Checked {
			continue
		}
		switch m.Target {
		case "snooze-30d":
			until := time.Now().UTC().Add(30 * 24 * time.Hour)
			_ = o.store.UpdateFindingStatus(ctx, pr.FindingID, domain.FindingSnoozed, &until)
			_ = benchmark.TransitionPRState(&pr, domain.PRStateClosedUser)
			_ = o.store.UpsertOptimizationPR(ctx, pr)
			o.confidence.RecordHumanDecision(pr.RuleID, "github-actions", false)
			_ = o.gh.ClosePRWithComment(ctx, repo.InstallationID, owner, repoName, prNumber, "⏸️ Snoozed for 30 days per checkbox request.")
		case "ignore-rule":
			_ = o.store.UpdateFindingStatus(ctx, pr.FindingID, domain.FindingIgnored, nil)
			_ = benchmark.TransitionPRState(&pr, domain.PRStateClosedUser)
			_ = o.store.UpsertOptimizationPR(ctx, pr)
			o.confidence.RecordHumanDecision(pr.RuleID, "github-actions", false)
			_ = o.gh.ClosePRWithComment(ctx, repo.InstallationID, owner, repoName, prNumber, fmt.Sprintf("🔕 Rule `%s` permanently muted for `%s`.", pr.RuleID, pr.WorkflowPath))
		case "rebenchmark":
			bms, _ := o.store.ListBenchmarksForPR(ctx, pr.ID)
			if len(bms) > 0 {
				_ = o.gh.RerunSingleWorkflow(ctx, repo.InstallationID, owner, repoName, bms[len(bms)-1].RunID)
			}
		}
	}
	return nil
}

// HandleBenchmarkRunCompleted drives the Silent Draft-PR 2-Pass Empirical Gate when CI finishes on `trimci/opt-*`.
// HandleBenchmarkRunCompleted retains the old API but cannot verify delivery identity.
func (o *Orchestrator) HandleBenchmarkRunCompleted(ctx context.Context, repoID int64, branchName string, runID int64, conclusion string, measuredSec, measuredBilledMins int, cacheVerified bool, failedStepName string, historicalFlakeRates map[string]float64) (benchmark.NextAction, error) {
	return benchmark.ActionWait, nil
}

type benchmarkEvidenceGateway interface {
	FetchBenchmarkEvidence(context.Context, domain.Repository, int, int64) (string, string, domain.WorkflowRun, []domain.WorkflowJob, error)
	FetchBenchmarkCacheHit(context.Context, domain.Repository, domain.WorkflowJob) (bool, error)
}

// HandleBenchmarkDelivery only evaluates a matching completed job against same-job default-branch history.
func (o *Orchestrator) HandleBenchmarkDelivery(ctx context.Context, repoID int64, branchName string, runID int64, attempt int, headSHA string) (benchmark.NextAction, error) {
	o.benchmarkMu.Lock()
	defer o.benchmarkMu.Unlock()
	if runID <= 0 || attempt <= 0 || headSHA == "" || !IsTrimCIBotBranch(branchName) {
		return benchmark.ActionWait, nil
	}
	repo, err := o.store.GetRepository(ctx, repoID)
	if err != nil {
		return benchmark.ActionWait, err
	}
	pr, found, err := o.store.GetOptimizationPRByBranch(ctx, repoID, branchName)
	if err != nil || !found {
		return benchmark.ActionWait, err
	}
	if pr.State != domain.PRStateDraft || pr.HeadSHA == "" || pr.HeadSHA != headSHA {
		return benchmark.ActionWait, nil
	}
	finding, err := o.store.GetFinding(ctx, pr.FindingID)
	if err != nil {
		return benchmark.ActionWait, err
	}
	gateway, ok := o.gh.(benchmarkEvidenceGateway)
	if !ok {
		return benchmark.ActionWait, nil
	}
	branch, sha, run, jobs, err := gateway.FetchBenchmarkEvidence(ctx, repo, pr.GitHubPRNumber, runID)
	if err != nil {
		return benchmark.ActionWait, err
	}
	if branch != branchName || sha != headSHA || run.ID != runID || run.RepoID != repoID || run.HeadBranch != branchName || run.HeadSHA != headSHA || run.RunAttempt != attempt || run.Status != "completed" || run.WorkflowPath != finding.WorkflowPath || run.IsForkPR {
		return benchmark.ActionWait, nil
	}
	var measured domain.WorkflowJob
	matches := 0
	for _, j := range jobs {
		if j.Name == finding.JobID && j.RunID == runID && j.RunAttempt == attempt && j.Status == "completed" {
			measured = j
			matches++
		}
	}
	if matches != 1 || measured.DurationSeconds <= 0 || measured.BilledMinutes <= 0 || measured.Conclusion == "" || (run.Conclusion != "success" && measured.Conclusion == "success") {
		return benchmark.ActionWait, nil
	}
	prev, err := o.store.ListBenchmarksForPR(ctx, pr.ID)
	if err != nil {
		return benchmark.ActionWait, err
	}
	deliveryID := fmt.Sprintf("%s-%d-%d", pr.ID, runID, attempt)
	for _, bm := range prev {
		if bm.ID == deliveryID {
			return benchmark.ActionWait, nil
		}
	}
	// Only same-workflow, same-job successes on the default branch provide a baseline.
	since := time.Now().UTC().Add(-14 * 24 * time.Hour)
	runs, err := o.store.ListWorkflowRuns(ctx, repoID, since)
	if err != nil {
		return benchmark.ActionWait, err
	}
	history, err := o.store.ListWorkflowJobs(ctx, repoID, since)
	if err != nil {
		return benchmark.ActionWait, err
	}
	valid := map[int64]domain.WorkflowRun{}
	for _, r := range runs {
		if r.HeadBranch == repo.DefaultBranch && r.WorkflowPath == finding.WorkflowPath && r.Status == "completed" && r.Conclusion == "success" && !r.IsForkPR {
			valid[r.ID] = r
		}
	}
	var durations []int
	var baselineRates []float64
	candidates := map[int64][]domain.WorkflowJob{}
	for _, j := range history {
		r, ok := valid[j.RunID]
		if ok && j.RunAttempt == r.RunAttempt && j.Name == finding.JobID && j.Conclusion == "success" && j.DurationSeconds > 0 {
			candidates[j.RunID] = append(candidates[j.RunID], j)
		}
	}
	for _, matches := range candidates {
		if len(matches) == 1 {
			j := matches[0]
			durations = append(durations, j.DurationSeconds)
			baselineRates = append(baselineRates, knownBenchmarkRate(repo, j))
		}
	}

	if len(durations) == 0 {
		return benchmark.ActionWait, nil
	}
	sort.Ints(durations)
	baseline := durations[len(durations)/2]
	oldRate := baselineRates[0]
	for _, rate := range baselineRates {
		if rate != oldRate {
			oldRate = 0
			break
		}
	}
	cacheHit := false
	if finding.RuleID.RequiresTwoPassCacheBenchmark() && len(prev) > 0 {
		// A warm pass must be the immediate rerun of our successful priming run.
		primed := false
		for _, prior := range prev {
			if prior.ID == fmt.Sprintf("%s-%d-%d", pr.ID, runID, attempt-1) && prior.PassNumber == 1 && prior.Conclusion == "success" {
				primed = true
				break
			}
		}
		if !primed {
			return benchmark.ActionWait, nil
		}
		if measured.Conclusion == "success" {
			cacheHit, _ = gateway.FetchBenchmarkCacheHit(ctx, repo, measured)
		}
	}
	failedStep := ""
	for _, step := range measured.Steps {
		if step.Conclusion == "failure" {
			failedStep = step.Name
			break
		}
	}
	bm := domain.PRBenchmark{ID: deliveryID, PRID: pr.ID, RunID: runID, PassNumber: len(prev) + 1, BaselineP50Sec: baseline, MeasuredSec: measured.DurationSeconds, BaselineBilledMins: (baseline + 59) / 60, MeasuredBilledMins: measured.BilledMinutes, CacheVerified: cacheHit, FailedStepName: failedStep, Conclusion: measured.Conclusion, CapturedAt: time.Now().UTC()}
	// A monthly projection requires a known observation window.
	monthly := 0.0 // No observed window is supplied here; omit a monthly projection.
	outcome, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{PR: pr, Finding: finding, Benchmark: bm, BaselineRatePerMinUSD: oldRate, NewRatePerMinUSD: knownBenchmarkRate(repo, measured), MonthlyRunsEstimate: monthly})
	if err != nil {
		return benchmark.ActionWait, err
	}
	if err = o.store.RecordBenchmark(ctx, bm); err != nil {
		return benchmark.ActionWait, err
	}
	owner, name, ok := strings.Cut(repo.FullName, "/")
	if !ok {
		return benchmark.ActionWait, nil
	}
	switch outcome.Action {
	case benchmark.ActionTriggerWarmRerun:
		err = o.gh.RerunSingleWorkflow(ctx, repo.InstallationID, owner, name, runID)
	case benchmark.ActionPromoteReadyForReview:
		o.confidence.RecordBenchmark(pr.RuleID, "github-actions", true, outcome.UpdatedPR.VerifiedDeltaPct)
		body := benchmark.RenderPRBody(repo.FullName, finding, outcome.UpdatedPR, &bm, o.confidence.RenderConfidenceBadge(pr.RuleID, "github-actions"))
		if err = o.gh.UpdatePRBody(ctx, repo.InstallationID, owner, name, pr.GitHubPRNumber, body); err == nil {
			err = o.gh.PromoteDraftPRReady(ctx, repo.InstallationID, owner, name, pr.GitHubPRNumber)
		}
	case benchmark.ActionAutoCloseAndSuppress:
		err = o.gh.ClosePRWithComment(ctx, repo.InstallationID, owner, name, pr.GitHubPRNumber, "TrimCI check: "+outcome.Reason)
	}
	if err != nil {
		return benchmark.ActionWait, err
	}
	if err = o.store.UpsertOptimizationPR(ctx, outcome.UpdatedPR); err != nil {
		return benchmark.ActionWait, err
	}
	return outcome.Action, nil
}

// Only explicit known runner labels or configured rates can support a cost claim.
func knownBenchmarkRate(repo domain.Repository, job domain.WorkflowJob) float64 {
	if !repo.IsPrivate || len(job.RunnerLabels) == 0 {
		return 0
	}
	for _, label := range job.RunnerLabels {
		for key, rate := range repo.Config.CustomRunnerRatesPerMin {
			if strings.EqualFold(key, label) && rate > 0 {
				return rate
			}
		}
	}
	for _, label := range job.RunnerLabels {
		if strings.EqualFold(label, "self-hosted") {
			return 0
		}
	}
	switch strings.ToLower(strings.TrimSpace(job.RunnerLabels[0])) {
	case "ubuntu-latest", "ubuntu-22.04", "ubuntu-24.04", "windows-latest", "windows-2022", "windows-2025", "macos-latest", "macos-13", "macos-14", "macos-15":
		return job.RatePerMinUSD
	default:
		return 0
	}
}

func (o *Orchestrator) countActiveRepoPRs(ctx context.Context, repoID int64) int {
	if o.store == nil {
		return 0
	}
	prs, err := o.store.ListOptimizationPRs(ctx, repoID)
	if err != nil {
		return 0
	}
	var count int
	for _, p := range prs {
		if p.State == domain.PRStateDraft || p.State == domain.PRStateOpenReady {
			count++
		}
	}
	return count
}

// Match by run ID as job names are only unique within a workflow.
func workflowTelemetry(runs []domain.WorkflowRun, jobs []domain.WorkflowJob, events []domain.CacheEvent, wf domain.WorkflowFile) ([]domain.WorkflowRun, []domain.WorkflowJob, []domain.CacheEvent) {
	ids := map[int64]bool{}
	var matchedRuns []domain.WorkflowRun
	for _, r := range runs {
		if (wf.Path != "" && r.WorkflowPath == wf.Path) || (r.WorkflowPath == "" && wf.GitHubWorkflowID != 0 && r.WorkflowID == wf.GitHubWorkflowID) {
			matchedRuns = append(matchedRuns, r)
			ids[r.ID] = true
		}
	}
	var matchedJobs []domain.WorkflowJob
	jobIDs := map[int64]bool{}
	for _, j := range jobs {
		if ids[j.RunID] {
			matchedJobs = append(matchedJobs, j)
			jobIDs[j.ID] = true
		}
	}
	var matchedEvents []domain.CacheEvent
	for _, e := range events {
		if jobIDs[e.JobID] {
			matchedEvents = append(matchedEvents, e)
		}
	}
	return matchedRuns, matchedJobs, matchedEvents
}
