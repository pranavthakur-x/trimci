package ghapp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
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
	"github.com/trimci/trimci/internal/pricing"
	"github.com/trimci/trimci/internal/store"
)

// Orchestrator coordinates end-to-end repository backfills, 14-rule analysis, surgical Draft-PR opening,
// Zero-Login GitHub Issue checkbox updates, 10 GB cache GC, and live 2-pass benchmark promotions.
type Orchestrator struct {
	store      store.Store
	gh         GitHubGateway
	analyzer   *analyzer.Engine
	patcher    *patcher.Engine
	confidence *benchmark.ConfidenceTracker
	reviewer   assist.Client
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
	if o.store != nil && repo.IsPrivate {
		if limErr := o.enforcePrivateRepoLimit(ctx, ownerLogin(repo.FullName, owner), repo); limErr != nil {
			return SyncAuditResult{}, limErr
		}
	}
	runs, jobs, cacheEvents, cacheSnap, openPRRefs, tErr := o.gh.FetchRecentTelemetry(ctx, installationID, repo, 35)
	if tErr != nil {
		return SyncAuditResult{}, tErr
	}
	runs, jobs, observationDays := analyzer.BoundObservationWindow(runs, jobs, time.Now().UTC(), 14)

	repo.BackfillStatus = "completed"
	if o.store != nil {
		if pErr := EnsureOrgAndInstallation(ctx, o.store, installationID, repo.OwnerGitHubID, ownerLogin(repo.FullName, owner), repo.Config.Mode); pErr != nil {
			return SyncAuditResult{}, pErr
		}
		if uErr := o.store.UpsertRepository(ctx, repo); uErr != nil {
			return SyncAuditResult{}, uErr
		}
		for _, wf := range workflows {
			if wErr := o.store.UpsertWorkflowFile(ctx, wf); wErr != nil {
				return SyncAuditResult{}, wErr
			}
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

		for _, f := range wfFindings {
			pRes, pErr := o.patcher.PatchAndVerify(ctx, repo, wf, f)
			if pErr != nil {
				// Any candidate patch that fails any of the 4 compilers is silently filtered out!
				continue
			}
			f.UnifiedDiffPreview = guard.ScrubSecrets(pRes.UnifiedDiff)
			f.PatchedYAML = pRes.PatchedYAML
			if o.store != nil {
				saved, uErr := o.store.UpsertFinding(ctx, f)
				if uErr != nil {
					return SyncAuditResult{}, uErr
				}
				saved.PatchedYAML = pRes.PatchedYAML
				f = saved
			}
			out.Findings = append(out.Findings, f)
		}
	}

	out.Repo = repo
	if readOnlyCLI || repo.Config.Mode == domain.ModeReadOnly {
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
			if f.Status != domain.FindingOpen || f.Evidence.SampledRunsCount == 0 || o.confidence.ShouldDemoteRule(f.RuleID) {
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
	issueBody := firewall.RenderControlCenterIssue(repo, out.Findings, len(runs), 0)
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
			if fErr != nil || f.RepoID != repoID || f.Status != domain.FindingOpen || repo.Config.Mode == domain.ModeReadOnly {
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
func (o *Orchestrator) HandleBenchmarkRunCompleted(
	ctx context.Context,
	repoID int64,
	branchName string,
	runID int64,
	conclusion string,
	measuredSec int,
	measuredBilledMins int,
	cacheVerified bool,
	failedStepName string,
	historicalFlakeRates map[string]float64,
) (action benchmark.NextAction, err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.Orchestrator.HandleBenchmarkRunCompleted",
		slog.String("branch", branchName),
		slog.String("conclusion", conclusion),
	)
	defer span.End(&err)

	repo, rErr := o.store.GetRepository(ctx, repoID)
	if rErr != nil {
		return benchmark.ActionWait, rErr
	}
	pr, found, pErr := o.store.GetOptimizationPRByBranch(ctx, repoID, branchName)
	if pErr != nil || !found {
		return benchmark.ActionWait, pErr
	}
	finding, fErr := o.store.GetFinding(ctx, pr.FindingID)
	if fErr != nil {
		return benchmark.ActionWait, fErr
	}

	prevBMs, _ := o.store.ListBenchmarksForPR(ctx, pr.ID)
	passNum := len(prevBMs) + 1

	baseP50 := finding.Evidence.BaselineP50Seconds
	baseMins := 0
	if baseP50 > 0 {
		baseMins = (baseP50 + 59) / 60
	} else if runnerSwapRule(finding.RuleID) {
		// Same duration, different price: compare billed minutes without inventing a runtime baseline.
		baseMins = measuredBilledMins
	}
	if finding.RuleID.RequiresTwoPassCacheBenchmark() && passNum >= 2 && conclusion == "success" {
		cacheVerified = true
	}

	bm := domain.PRBenchmark{
		ID:                 obs.NewID(obs.PrefixBenchmark),
		PRID:               pr.ID,
		RunID:              runID,
		PassNumber:         passNum,
		BaselineP50Sec:     baseP50,
		MeasuredSec:        measuredSec,
		BaselineBilledMins: baseMins,
		MeasuredBilledMins: measuredBilledMins,
		CacheVerified:      cacheVerified,
		FailedStepName:     failedStepName,
		Conclusion:         conclusion,
		CapturedAt:         time.Now().UTC(),
	}
	_ = o.store.RecordBenchmark(ctx, bm)

	oldRate, newRate := benchmarkRates(ctx, repo, finding)
	monthlyRuns := 100.0
	if finding.Evidence.SampledRunsCount > 0 && finding.Evidence.ObservationDays > 0 {
		monthlyRuns = float64(finding.Evidence.SampledRunsCount) * 30.0 / float64(finding.Evidence.ObservationDays)
	}

	outcome, evalErr := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR:                         pr,
		Finding:                    finding,
		Benchmark:                  bm,
		BaselineRatePerMinUSD:      oldRate,
		NewRatePerMinUSD:           newRate,
		MonthlyRunsEstimate:        monthlyRuns,
		HistoricalStepFlakeRatePct: historicalFlakeRates,
	})
	if evalErr != nil {
		return benchmark.ActionWait, evalErr
	}

	_ = o.store.UpsertOptimizationPR(ctx, outcome.UpdatedPR)
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return outcome.Action, nil
	}
	owner, repoName := parts[0], parts[1]

	switch outcome.Action {
	case benchmark.ActionTriggerWarmRerun:
		_ = o.gh.RerunSingleWorkflow(ctx, repo.InstallationID, owner, repoName, runID)
	case benchmark.ActionPromoteReadyForReview:
		o.confidence.RecordBenchmark(pr.RuleID, "github-actions", true, outcome.UpdatedPR.VerifiedDeltaPct)
		badge := o.confidence.RenderConfidenceBadge(pr.RuleID, "github-actions")
		updatedBody := benchmark.RenderPRBody(repo.FullName, finding, outcome.UpdatedPR, &bm, badge)
		_ = o.gh.UpdatePRBody(ctx, repo.InstallationID, owner, repoName, pr.GitHubPRNumber, updatedBody)
		_ = o.gh.PromoteDraftPRReady(ctx, repo.InstallationID, owner, repoName, pr.GitHubPRNumber)
	case benchmark.ActionAutoCloseAndSuppress:
		o.confidence.RecordBenchmark(pr.RuleID, "github-actions", false, 0)
		_ = o.store.UpdateFindingStatus(ctx, finding.ID, domain.FindingOpen, nil)
		_ = o.gh.ClosePRWithComment(ctx, repo.InstallationID, owner, repoName, pr.GitHubPRNumber,
			"🛡️ **TrimCI Silent Self-Check:** "+outcome.Reason)
	}

	return outcome.Action, nil
}

func runnerSwapRule(rule domain.RuleID) bool {
	switch rule {
	case domain.RuleMacOSWindowsOverkill, domain.RuleARM64RunnerArbitrage, domain.RuleOversizedRunnerRightsize:
		return true
	default:
		return false
	}
}

func benchmarkRates(ctx context.Context, repo domain.Repository, finding domain.Finding) (float64, float64) {
	oldLabel := strings.TrimSpace(finding.Patch.CurrentRunner)
	newLabel := strings.TrimSpace(finding.Patch.RecommendedRunner)
	if oldLabel == "" {
		oldLabel = "ubuntu-latest"
	}
	if newLabel == "" {
		newLabel = oldLabel
	}
	oldSpec := pricing.ResolveRunnerSpec(ctx, []string{oldLabel}, repo.IsPrivate, repo.Config.CustomRunnerRatesPerMin)
	newSpec := pricing.ResolveRunnerSpec(ctx, []string{newLabel}, repo.IsPrivate, repo.Config.CustomRunnerRatesPerMin)
	return oldSpec.RatePerMinUSD, newSpec.RatePerMinUSD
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

func (o *Orchestrator) enforcePrivateRepoLimit(ctx context.Context, owner string, repo domain.Repository) error {
	if existing, err := o.store.GetRepository(ctx, repo.ID); err == nil && existing.ID == repo.ID {
		return nil
	}
	plan := domain.PlanFree
	if org, err := o.store.GetOrganizationByLogin(ctx, owner); err == nil && org.Plan.IsValid() {
		plan = org.Plan
	}
	limit := plan.MaxPrivateRepos()
	if limit < 0 {
		return nil
	}
	repos, _ := o.store.ListRepositories(ctx)
	count := 0
	for _, existing := range repos {
		if !existing.IsPrivate || !existing.IsEnabled {
			continue
		}
		if parts := strings.SplitN(existing.FullName, "/", 2); len(parts) == 2 && strings.EqualFold(parts[0], owner) {
			count++
		}
	}
	if count >= limit {
		return apperr.New(apperr.CodeForbidden, "ghapp.enforcePrivateRepoLimit", "this plan's private repository limit is reached")
	}
	return nil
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
