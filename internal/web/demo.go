package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/ledger"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/probe"
	"github.com/trimci/trimci/internal/store"
)

var reValidOwnerRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)

// sampleRepoIdentity is the single source of truth for seeded sample repositories.
// A repository is a sample only when both the ID and the full name match.
type sampleRepoIdentity struct {
	ID       int64
	FullName string
}

var sampleRepoIdentities = []sampleRepoIdentity{
	{ID: 101, FullName: "acme-cloud/web-monorepo"},
	{ID: 102, FullName: "acme-cloud/payment-ledger-go"},
}

func isSampleRepository(repo domain.Repository) bool {
	for _, s := range sampleRepoIdentities {
		if repo.ID == s.ID && strings.EqualFold(repo.FullName, s.FullName) {
			return true
		}
	}
	return false
}

func sampleRepoIDs() []int64 {
	ids := make([]int64, 0, len(sampleRepoIdentities))
	for _, s := range sampleRepoIdentities {
		ids = append(ids, s.ID)
	}
	return ids
}

const sampleObservationDays = 14

// realizedMonthlyFromWindow applies the ledger formula:
// (before - after) * runs / windowDays * 30.
func realizedMonthlyFromWindow(baseline, post float64, runs, windowDays int) float64 {
	if windowDays <= 0 {
		windowDays = sampleObservationDays
	}
	delta := baseline - post
	if delta <= 0 || runs <= 0 {
		return 0
	}
	return math.Round(delta*float64(runs)/float64(windowDays)*30.0*100) / 100
}

// sampleWindowSavings picks per-run costs and a 14-day run count whose ledger
// monthly total stays close to the finding estimate.
func sampleWindowSavings(estimateUSD float64) (baseline, post float64, runs int, monthly float64) {
	runs = 140
	post = 0.048
	if estimateUSD < 0 {
		estimateUSD = 0
	}
	cadence := float64(runs) / float64(sampleObservationDays) * 30.0
	delta := 0.0
	if cadence > 0 {
		delta = estimateUSD / cadence
	}
	baseline = math.Round((post+delta)*1000) / 1000
	monthly = realizedMonthlyFromWindow(baseline, post, runs, sampleObservationDays)
	return baseline, post, runs, monthly
}

type usageDay struct {
	Date     string  `json:"date"`
	JobCount int     `json:"job_count"`
	Minutes  int     `json:"minutes"`
	Cost     float64 `json:"cost"`
}

func recentUsage(now time.Time, jobs []domain.WorkflowJob) []usageDay {
	start := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -13)
	days := make([]usageDay, 14)
	for i := range days {
		days[i].Date = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	for _, job := range jobs {
		if job.StartedAt.Before(start) || job.StartedAt.After(now) || job.BilledMinutes <= 0 {
			continue
		}
		day := &days[int(job.StartedAt.Sub(start).Hours()/24)]
		day.JobCount++
		day.Minutes += job.BilledMinutes
		day.Cost += job.EstimatedCostUSD
	}
	for i := range days {
		days[i].Cost = math.Round(days[i].Cost*1000) / 1000
	}
	return days
}

// repoSnapshotView enriches a Repository with its latest 10 GB cache cliff telemetry for the UI.
type repoSnapshotView struct {
	WorkflowCount   *int              `json:"workflow_count,omitempty"`
	Usage           []usageDay        `json:"usage"`
	Repository      domain.Repository `json:"repository"`
	CacheActiveGB   float64           `json:"cache_active_gb"`
	CacheUsagePct   float64           `json:"cache_usage_pct"`
	CacheEntryCount int               `json:"cache_entry_count"`
	NearTenGBCliff  bool              `json:"near_ten_gb_cliff"`
	IsSample        bool              `json:"is_sample"`
}

// dashboardResponse is the rich JSON state consumed by the interactive Control Plane UI.
type dashboardResponse struct {
	RequestID          string                   `json:"request_id"`
	RealizedMonthlyUSD float64                  `json:"realized_monthly_usd"`
	PendingMonthlyUSD  float64                  `json:"pending_monthly_usd"`
	PendingMinsSaved   int                      `json:"pending_mins_saved"`
	RepoCount          int                      `json:"repo_count"`
	DraftPRCount       int                      `json:"draft_pr_count"`
	ReadyPRCount       int                      `json:"ready_pr_count"`
	MergedPRCount      int                      `json:"merged_pr_count"`
	Repositories       []repoSnapshotView       `json:"repositories"`
	Findings           []domain.Finding         `json:"findings"`
	PRs                []domain.OptimizationPR  `json:"prs"`
	RealizedSavings    []domain.RealizedSavings `json:"realized_savings"`
	SlackDigestPreview string                   `json:"slack_digest_preview"`
	ProbeSnippetYAML   string                   `json:"probe_snippet_yaml"`
}

func (s *Server) buildDashboardSnapshot(r *http.Request) dashboardResponse {
	ctx := r.Context()
	st := s.activeStore()
	user, signedIn := s.currentUser(r)
	resp := dashboardResponse{
		RequestID:        obs.RequestID(ctx),
		Repositories:     []repoSnapshotView{},
		Findings:         []domain.Finding{},
		PRs:              []domain.OptimizationPR{},
		RealizedSavings:  []domain.RealizedSavings{},
		ProbeSnippetYAML: probe.GenerateZeroEgressProbeStepsYAML(),
	}

	repos, _ := st.ListRepositories(ctx)
	visible := make(map[int64]bool, len(repos))
	filtered := repos[:0]
	for _, repo := range repos {
		if !repo.IsEnabled && !isSampleRepository(repo) {
			continue
		}
		if s.oauthEnabled() {
			if !signedIn || !s.canSeeOwner(user, repo.FullName) || isSampleRepository(repo) {
				continue
			}
		}
		filtered = append(filtered, repo)
		visible[repo.ID] = true
	}
	repos = filtered
	resp.RepoCount = len(repos)
	const tenGB = 10.0 * 1024 * 1024 * 1024
	now := time.Now().UTC()
	for _, r := range repos {
		rv := repoSnapshotView{Repository: r, IsSample: isSampleRepository(r)}
		if files, err := st.ListWorkflowFiles(ctx, r.ID); err == nil {
			count := len(files)
			rv.WorkflowCount = &count
		}
		if jobs, err := st.ListWorkflowJobs(ctx, r.ID, now.AddDate(0, 0, -14)); err == nil {
			rv.Usage = recentUsage(now, jobs)
		}
		if snap, ok, _ := st.LatestCacheSnapshot(ctx, r.ID); ok {
			rv.CacheActiveGB = math.Round((float64(snap.ActiveSizeBytes)/(1024*1024*1024))*100) / 100
			rv.CacheUsagePct = math.Min(100, math.Round((float64(snap.ActiveSizeBytes)/tenGB)*1000)/10)
			rv.CacheEntryCount = snap.ActiveCount
			rv.NearTenGBCliff = snap.NearTenGBCliff()
		}
		resp.Repositories = append(resp.Repositories, rv)
	}

	findings, _ := st.ListAllFindings(ctx)
	for _, f := range findings {
		if visible[f.RepoID] {
			resp.Findings = append(resp.Findings, f)
		}
	}
	for _, f := range resp.Findings {
		if f.Status == domain.FindingOpen || f.Status == domain.FindingPRCreated {
			resp.PendingMonthlyUSD += f.EstMonthlySavingsUSD
			resp.PendingMinsSaved += f.EstMonthlyMinsSaved
		}
	}
	resp.PendingMonthlyUSD = math.Round(resp.PendingMonthlyUSD*100) / 100

	prs, _ := st.ListAllOptimizationPRs(ctx)
	for _, pr := range prs {
		if visible[pr.RepoID] {
			resp.PRs = append(resp.PRs, pr)
		}
	}
	for _, pr := range resp.PRs {
		switch pr.State {
		case domain.PRStateDraft:
			resp.DraftPRCount++
		case domain.PRStateOpenReady:
			resp.ReadyPRCount++
		case domain.PRStateMerged:
			resp.MergedPRCount++
		}
	}

	realized, _ := st.ListRealizedSavings(ctx)
	for _, rs := range realized {
		if visible[rs.RepoID] {
			resp.RealizedSavings = append(resp.RealizedSavings, rs)
		}
	}
	for _, rs := range resp.RealizedSavings {
		resp.RealizedMonthlyUSD += rs.RealizedMonthlyUSD
	}
	resp.RealizedMonthlyUSD = math.Round(resp.RealizedMonthlyUSD*100) / 100

	if len(repos) > 0 {
		login := strings.SplitN(repos[0].FullName, "/", 2)[0]
		org, _ := st.GetOrganizationByLogin(ctx, login)
		if !org.Plan.IsValid() {
			org.Plan = domain.PlanFree
		}
		rows, _ := ledger.OrganizationSavings(ctx, st, login)
		resp.SlackDigestPreview = ledger.RenderSlackMonthlyDigest(login, org.Plan, 0, rows, 0, 0)
	}
	return resp
}

func (s *Server) activeStore() store.Store {
	if s.cfg.Store != nil {
		return s.cfg.Store
	}
	return s.fallbackStore
}

func (s *Server) handleAPIDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

// handleAPIDemoSeed populates realistic, AST-analyzed, 4-compiler-verified multi-repository data in <30ms
// so developers exploring TrimCI locally never get stuck on a $0.00 empty dashboard.
func (s *Server) handleAPIDemoSeed(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIDemoSeed", "cross-origin POST rejected"))
		return
	}
	if s.oauthEnabled() {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIDemoSeed", "sample data is only available on a local workspace"))
		return
	}
	ctx, span := obs.StartSpan(r.Context(), "web.handleAPIDemoSeed")
	var err error
	defer span.End(&err)

	if err = s.seedRealisticWorkspace(ctx); err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

// SeedDemoWorkspace populates realistic, AST-analyzed, 4-compiler-verified multi-repository data
// for zero-DB local exploration and interactive demos.
func (s *Server) SeedDemoWorkspace(ctx context.Context) error {
	return s.seedRealisticWorkspace(ctx)
}

func (s *Server) seedRealisticWorkspace(ctx context.Context) error {
	st := s.activeStore()
	if cleaner, ok := st.(interface{ DeleteRepositoryData(int64) }); ok {
		for _, id := range sampleRepoIDs() {
			cleaner.DeleteRepositoryData(id)
		}
	}
	now := time.Now().UTC()

	type sampleRepo struct {
		repo     domain.Repository
		path     string
		yaml     string
		cacheGB  float64
		cacheCnt int
		monthlyN int
	}

	samples := []sampleRepo{
		{
			repo: domain.Repository{
				ID:             101,
				FullName:       "acme-cloud/web-monorepo",
				DefaultBranch:  "main",
				IsPrivate:      true,
				IsEnabled:      true,
				RootLockfiles:  []string{"pnpm-lock.yaml"},
				Governance:     domain.BranchGovernance{RequiredStatusChecks: []string{"frontend-ci"}, RequireSignedCommits: true},
				Config:         domain.DefaultRepoConfig(),
				BackfillStatus: "completed",
			},
			path:     ".github/workflows/frontend-ci.yml",
			cacheGB:  8.74,
			cacheCnt: 142,
			monthlyN: 420,
			yaml: `# Web Monorepo CI — Maintained by Platform Team
name: Frontend Monorepo CI
on: [push, pull_request] # triggers duplicate builds on every feature push!

jobs:
  frontend-ci:
    runs-on: macos-latest # accidentally copied from iOS workflow
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0 # full git history clone on every PR
      - uses: pnpm/action-setup@v4
        with:
          version: 9
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - name: Install & Test
        run: |
          pnpm install --frozen-lockfile
          pnpm run lint
          pnpm test
      - uses: actions/upload-artifact@v4
        with:
          name: coverage-bundle
          path: coverage/
`,
		},
		{
			repo: domain.Repository{
				ID:             102,
				FullName:       "acme-cloud/payment-ledger-go",
				DefaultBranch:  "main",
				IsPrivate:      true,
				IsEnabled:      true,
				RootLockfiles:  []string{"go.sum"},
				Governance:     domain.BranchGovernance{RequiredStatusChecks: []string{"docker-release"}},
				Config:         domain.DefaultRepoConfig(),
				BackfillStatus: "completed",
			},
			path:     ".github/workflows/release-container.yml",
			cacheGB:  5.20,
			cacheCnt: 68,
			monthlyN: 260,
			yaml: `# Core Payment Container Pipeline (SHA-pinned supply-chain policy)
name: Payment Container CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  docker-release:
    runs-on: ubuntu-latest-8-cores
    steps:
      - uses: actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683
      - uses: docker/build-push-action@4f58ea79222b3b9dc2c8bbdd6debcef730109a75
        with:
          context: .
          push: false
`,
		},
	}

	var seededFindings []domain.Finding
	for _, sr := range samples {
		_ = st.UpsertRepository(ctx, sr.repo)
		wf := domain.WorkflowFile{
			ID:           obs.NewID("wf"),
			RepoID:       sr.repo.ID,
			Path:         sr.path,
			RawYAML:      []byte(sr.yaml),
			LastSyncedAt: now,
		}
		_ = st.UpsertWorkflowFile(ctx, wf)
		_ = st.SaveCacheSnapshot(ctx, domain.CacheSnapshot{
			RepoID:          sr.repo.ID,
			ActiveCount:     sr.cacheCnt,
			ActiveSizeBytes: int64(sr.cacheGB * 1024 * 1024 * 1024),
			CapturedAt:      now,
		})

		// Synthesize 14-day runtime telemetry runs & jobs so counterfactual savings reflect realistic team traffic!
		var runs []domain.WorkflowRun
		var jobs []domain.WorkflowJob
		tBase := now.Add(-13 * 24 * time.Hour)
		runnerLabel := "macos-latest"
		rate := 0.062
		if sr.repo.ID == 102 {
			runnerLabel = "ubuntu-latest-8-cores"
			rate = 0.022
		}
		for i := 0; i < 42; i++ {
			tRun := tBase.Add(time.Duration(i*7) * time.Hour)
			runID := sr.repo.ID*1000 + int64(i+1)
			ev := "pull_request"
			if i%4 == 0 {
				ev = "push"
			}
			// Simulate superseded overlapping runs on same PR so CONCURRENCY_CANCEL computes true overlap waste!
			prNum := 40 + (i / 3)
			if i%3 == 1 {
				tRun = tBase.Add(time.Duration((i-1)*7)*time.Hour + 90*time.Second)
			}
			changed := []string{"src/app.tsx"}
			if i%5 == 0 {
				changed = []string{"docs/architecture.md", "README.md"}
			}
			runs = append(runs, domain.WorkflowRun{
				ID:           runID,
				RepoID:       sr.repo.ID,
				WorkflowPath: sr.path,
				Event:        ev,
				HeadBranch:   fmt.Sprintf("feat/sprint-%d", prNum),
				HeadSHA:      fmt.Sprintf("sha-%d", i),
				PRNumber:     prNum,
				ChangedFiles: changed,
				RunAttempt:   1,
				Status:       "completed",
				Conclusion:   "success",
				CreatedAt:    tRun,
				StartedAt:    tRun,
				CompletedAt:  tRun.Add(380 * time.Second),
			})
			jobName := "frontend-ci"
			if sr.repo.ID == 102 {
				jobName = "docker-release"
			}
			jobs = append(jobs, domain.WorkflowJob{
				ID:               runID*10 + 1,
				RunID:            runID,
				RunAttempt:       1,
				RepoID:           sr.repo.ID,
				Name:             jobName,
				RunnerLabels:     []string{runnerLabel},
				Status:           "completed",
				Conclusion:       "success",
				DurationSeconds:  380,
				BilledMinutes:    7,
				RatePerMinUSD:    rate,
				EstimatedCostUSD: 7 * rate,
				StartedAt:        tRun,
				CompletedAt:      tRun.Add(380 * time.Second),
			})
		}
		_ = st.RecordWorkflowRuns(ctx, runs)
		_ = st.RecordWorkflowJobs(ctx, jobs)

		rawFindings, aErr := s.cfg.Analyzer.Analyze(ctx, &analyzer.AnalysisInput{
			Repo:              sr.repo,
			Workflow:          wf,
			Runs:              runs,
			Jobs:              jobs,
			IncludeBelowFloor: true,
		})
		if aErr != nil {
			continue
		}
		for _, f := range rawFindings {
			pRes, pErr := s.cfg.Patcher.PatchAndVerify(ctx, sr.repo, wf, f)
			if pErr != nil {
				continue
			}
			f.UnifiedDiffPreview = guard.ScrubSecrets(pRes.UnifiedDiff)
			saved, uErr := st.UpsertFinding(ctx, f)
			if uErr == nil {
				seededFindings = append(seededFindings, saved)
			}
		}
	}

	samplePRCount := 0
	for _, id := range sampleRepoIDs() {
		prs, _ := st.ListOptimizationPRs(ctx, id)
		samplePRCount += len(prs)
	}
	if samplePRCount == 0 && len(seededFindings) >= 3 {
		byRepo := map[int64][]domain.Finding{}
		for _, f := range seededFindings {
			byRepo[f.RepoID] = append(byRepo[f.RepoID], f)
		}
		pick := func(repoID int64, skip map[string]bool) (domain.Finding, bool) {
			for _, f := range byRepo[repoID] {
				if skip[f.ID] {
					continue
				}
				return f, true
			}
			return domain.Finding{}, false
		}
		used := map[string]bool{}

		if fMerged, ok := pick(101, used); ok {
			used[fMerged.ID] = true
			mergedTime := now.Add(-14 * 24 * time.Hour)
			baseline, post, runs, monthly := sampleWindowSavings(fMerged.EstMonthlySavingsUSD)
			prMerged := domain.OptimizationPR{
				ID:                 obs.NewID(obs.PrefixPR),
				FindingID:          fMerged.ID,
				RepoID:             fMerged.RepoID,
				WorkflowPath:       fMerged.WorkflowPath,
				RuleID:             fMerged.RuleID,
				GitHubPRNumber:     184,
				BranchName:         "trimci/opt-" + strings.ToLower(string(fMerged.RuleID)) + "-184",
				HeadSHA:            "8f91e3a",
				State:              domain.PRStateMerged,
				BenchmarkStatus:    domain.BenchVerified,
				VerifiedMonthlyUSD: monthly,
				MergedAt:           &mergedTime,
				CreatedAt:          mergedTime.Add(-2 * time.Hour),
			}
			_ = st.UpsertOptimizationPR(ctx, prMerged)
			_ = st.UpdateFindingStatus(ctx, fMerged.ID, domain.FindingResolved, nil)
			_ = st.RecordRealizedSavings(ctx, domain.RealizedSavings{
				PRID:                prMerged.ID,
				RepoID:              prMerged.RepoID,
				BaselineCostPerRun:  baseline,
				PostMergeCostPerRun: post,
				PostMergeRunsCount:  runs,
				RealizedMonthlyUSD:  monthly,
				WindowStart:         mergedTime,
				WindowEnd:           now,
				ComputedAt:          now,
			})
		}

		readyRepo := int64(102)
		if _, ok := pick(readyRepo, used); !ok {
			readyRepo = 101
		}
		if fReady, ok := pick(readyRepo, used); ok {
			used[fReady.ID] = true
			_, _, _, monthly := sampleWindowSavings(fReady.EstMonthlySavingsUSD)
			prReady := domain.OptimizationPR{
				ID:                 obs.NewID(obs.PrefixPR),
				FindingID:          fReady.ID,
				RepoID:             fReady.RepoID,
				WorkflowPath:       fReady.WorkflowPath,
				RuleID:             fReady.RuleID,
				GitHubPRNumber:     209,
				BranchName:         "trimci/opt-" + strings.ToLower(string(fReady.RuleID)) + "-209",
				HeadSHA:            "c42d9b1",
				State:              domain.PRStateOpenReady,
				BenchmarkStatus:    domain.BenchVerified,
				VerifiedMonthlyUSD: monthly,
				CreatedAt:          now.Add(-3 * time.Hour),
			}
			_ = st.UpsertOptimizationPR(ctx, prReady)
			_ = st.UpdateFindingStatus(ctx, fReady.ID, domain.FindingPRCreated, nil)
		}

		draftRepo := int64(101)
		if _, ok := pick(draftRepo, used); !ok {
			draftRepo = 102
		}
		if fDraft, ok := pick(draftRepo, used); ok {
			benchState := domain.BenchBenchmarking
			if fDraft.RuleID.RequiresTwoPassCacheBenchmark() {
				benchState = domain.BenchPass1Priming
			}
			prDraft := domain.OptimizationPR{
				ID:              obs.NewID(obs.PrefixPR),
				FindingID:       fDraft.ID,
				RepoID:          fDraft.RepoID,
				WorkflowPath:    fDraft.WorkflowPath,
				RuleID:          fDraft.RuleID,
				GitHubPRNumber:  214,
				BranchName:      "trimci/opt-" + strings.ToLower(string(fDraft.RuleID)) + "-214",
				HeadSHA:         "a917f04",
				State:           domain.PRStateDraft,
				BenchmarkStatus: benchState,
				CreatedAt:       now.Add(-18 * time.Minute),
			}
			_ = st.UpsertOptimizationPR(ctx, prDraft)
			_ = st.UpdateFindingStatus(ctx, fDraft.ID, domain.FindingPRCreated, nil)
		}
	}

	return nil
}

// handleAPIFindingAction drives interactive lifecycle transitions right from the Web Control Plane:
// `open_draft_pr` | `simulate_ci_pass` | `merge_pr` | `snooze_30d` | `reopen` | `ignore`.
func (s *Server) handleAPIFindingAction(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIFindingAction", "cross-origin POST rejected"))
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		FindingID string `json:"finding_id"`
		Action    string `json:"action"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.FindingID) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFindingAction", "invalid action payload"))
		return
	}

	ctx := r.Context()
	st := s.activeStore()
	f, fErr := st.GetFinding(ctx, req.FindingID)
	if fErr != nil {
		writeAppError(w, fErr)
		return
	}

	repo, repoErr := st.GetRepository(ctx, f.RepoID)
	if repoErr != nil || (!repo.IsEnabled && !isSampleRepository(repo)) || (s.oauthEnabled() && !s.canSeeOwner(user, repo.FullName)) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIFindingAction", "you cannot change that repository"))
		return
	}
	sample := repoErr == nil && isSampleRepository(repo)
	switch req.Action {
	case "open_draft_pr", "simulate_ci_pass", "merge_pr":
		if !sample {
			writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFindingAction", "pull request steps are only available for sample repositories"))
			return
		}
	}

	now := time.Now().UTC()
	prs, _ := st.ListOptimizationPRs(ctx, f.RepoID)
	var linkedPR *domain.OptimizationPR
	for i := range prs {
		if prs[i].FindingID == f.ID {
			linkedPR = &prs[i]
			break
		}
	}

	switch req.Action {
	case "open_draft_pr":
		if linkedPR == nil {
			bench := domain.BenchBenchmarking
			if f.RuleID.RequiresTwoPassCacheBenchmark() {
				bench = domain.BenchPass1Priming
			}
			prNum := 220 + len(prs) + 1
			newPR := domain.OptimizationPR{
				ID:              obs.NewID(obs.PrefixPR),
				FindingID:       f.ID,
				RepoID:          f.RepoID,
				WorkflowPath:    f.WorkflowPath,
				RuleID:          f.RuleID,
				GitHubPRNumber:  prNum,
				BranchName:      fmt.Sprintf("trimci/opt-%s-%d", strings.ToLower(string(f.RuleID)), prNum),
				HeadSHA:         obs.NewID("sha")[4:11],
				State:           domain.PRStateDraft,
				BenchmarkStatus: bench,
				CreatedAt:       now,
			}
			_ = st.UpsertOptimizationPR(ctx, newPR)
		}
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingPRCreated, nil)

	case "simulate_ci_pass":
		if linkedPR == nil {
			writeAppError(w, apperr.New(apperr.CodeNotFound, "web.handleAPIFindingAction", "open a silent Draft PR first"))
			return
		}
		if linkedPR.BenchmarkStatus == domain.BenchPass1Priming {
			// Pass 1 primed cold cache -> advance to Pass 2 warm-cache benchmark!
			linkedPR.BenchmarkStatus = domain.BenchBenchmarking
			_ = st.UpsertOptimizationPR(ctx, *linkedPR)
		} else {
			linkedPR.BenchmarkStatus = domain.BenchVerified
			linkedPR.State = domain.PRStateOpenReady
			_, _, _, monthly := sampleWindowSavings(f.EstMonthlySavingsUSD)
			linkedPR.VerifiedMonthlyUSD = monthly
			_ = st.UpsertOptimizationPR(ctx, *linkedPR)
		}

	case "merge_pr":
		if linkedPR == nil {
			writeAppError(w, apperr.New(apperr.CodeNotFound, "web.handleAPIFindingAction", "no PR found for finding"))
			return
		}
		if linkedPR.State == domain.PRStateMerged {
			writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
			return
		}
		baseline, post, runs, monthly := sampleWindowSavings(f.EstMonthlySavingsUSD)
		linkedPR.State = domain.PRStateMerged
		linkedPR.BenchmarkStatus = domain.BenchVerified
		linkedPR.MergedAt = &now
		linkedPR.VerifiedMonthlyUSD = monthly
		_ = st.UpsertOptimizationPR(ctx, *linkedPR)
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingResolved, nil)
		_ = st.RecordRealizedSavings(ctx, domain.RealizedSavings{
			PRID:                linkedPR.ID,
			RepoID:              f.RepoID,
			BaselineCostPerRun:  baseline,
			PostMergeCostPerRun: post,
			PostMergeRunsCount:  runs,
			RealizedMonthlyUSD:  monthly,
			WindowStart:         now.Add(-14 * 24 * time.Hour),
			WindowEnd:           now,
			ComputedAt:          now,
		})

	case "snooze_30d":
		until := now.Add(30 * 24 * time.Hour)
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingSnoozed, &until)

	case "ignore":
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingIgnored, nil)

	case "reopen":
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingOpen, nil)

	default:
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFindingAction", "unsupported action: "+req.Action))
		return
	}

	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

// handleAPIAuditGitHub audits any live GitHub `owner/repo` directly from the Web UI in 1 click!
func (s *Server) handleAPIAuditGitHub(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIAuditGitHub", "cross-origin POST rejected"))
		return
	}
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now().UTC()) {
		w.Header().Set("Retry-After", "1")
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleAPIAuditGitHub", "per-IP GitHub scan rate limit exceeded"))
		return
	}

	var req struct {
		Repo  string `json:"repo"`
		Token string `json:"token"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIAuditGitHub", "invalid JSON body"))
		return
	}
	slug := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(req.Repo, "https://github.com/"), "http://github.com/"))
	slug = strings.Trim(slug, "/")
	if !reValidOwnerRepo.MatchString(slug) || strings.Contains(slug, "..") || strings.HasPrefix(slug, "./") || strings.HasSuffix(slug, "/.") {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIAuditGitHub", "expected GitHub repository as owner/repo (e.g. cli/cli)"))
		return
	}
	parts := strings.SplitN(slug, "/", 2)
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if s.oauthEnabled() && !s.canSeeOwner(user, slug) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIAuditGitHub", "Choose a repository you own or one in an organization you administer."))
		return
	}
	scanCtx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()

	userToken := strings.TrimSpace(req.Token)
	if userToken == "" {
		userToken = s.userTokenForSession(user)
	}
	instID := s.resolveInstallationForOwner(scanCtx, parts[0], userToken)
	if !s.billingConfigured() {
		st := s.activeStore()
		if _, gErr := st.GetOrganizationByLogin(scanCtx, parts[0]); gErr != nil {
			_ = st.UpsertOrganization(scanCtx, domain.Organization{
				GitHubOrgID:      stripeOrgID(parts[0]),
				Login:            parts[0],
				Plan:             domain.PlanTeam,
				DefaultObjective: domain.ObjectiveCostFirst,
				CreatedAt:        time.Now().UTC(),
			})
		} else {
			_ = st.UpdateOrganizationPlan(scanCtx, "", parts[0], domain.PlanTeam)
		}
	}

	gw := s.gatewayForRepoSync(instID, userToken)
	orch := ghapp.NewOrchestrator(s.activeStore(), gw, s.cfg.Analyzer, s.cfg.Patcher, nil)
	if _, sErr := orch.SyncAndAuditRepository(scanCtx, instID, parts[0], parts[1], true); sErr != nil {
		writeAppError(w, sErr)
		return
	}

	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

// handleAPIFirewallEvaluate runs Shift-Left PR Cost Guardrail (`firewall.EvaluateWorkflowPRDiff`) interactively.
func (s *Server) handleAPIFirewallEvaluate(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.compare", "Cross-origin request rejected."))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now().UTC()) {
		w.Header().Set("Retry-After", "1")
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleAPIFirewallEvaluate", "per-IP rate limit exceeded"))
		return
	}
	var req struct {
		BeforeYAML string `json:"before_yaml"`
		AfterYAML  string `json:"after_yaml"`
		firewall.Scenario
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFirewallEvaluate", "invalid JSON body"))
		return
	}
	repo := domain.Repository{
		ID:        1,
		FullName:  "preview/pr-guardrail",
		IsPrivate: true,
		Config:    domain.DefaultRepoConfig(),
	}
	rep, gErr := firewall.Compare(r.Context(), repo, ".github/workflows/ci.yml", []byte(req.BeforeYAML), []byte(req.AfterYAML), req.Scenario)
	if gErr != nil {
		writeAppError(w, gErr)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
