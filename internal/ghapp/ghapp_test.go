package ghapp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/benchmark"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/store"
)

type fakeGitHubGateway struct {
	repo            domain.Repository
	workflows       []domain.WorkflowFile
	runs            []domain.WorkflowRun
	jobs            []domain.WorkflowJob
	cacheSnap       domain.CacheSnapshot
	openPRRefs      map[string]bool
	evictedCacheIDs []int64
	openedPRs       []ghapp.CreatedPR
	promotedPRNums  []int
	closedPRNums    []int
	rerunIDs        []int64
	issueBody       string
}

func (f *fakeGitHubGateway) FetchRepositorySnapshot(_ context.Context, _ int64, _, _ string) (domain.Repository, []domain.WorkflowFile, error) {
	return f.repo, f.workflows, nil
}

func (f *fakeGitHubGateway) FetchRecentTelemetry(_ context.Context, _ int64, _ domain.Repository, _ int) ([]domain.WorkflowRun, []domain.WorkflowJob, []domain.CacheEvent, domain.CacheSnapshot, map[string]bool, error) {
	return f.runs, f.jobs, nil, f.cacheSnap, f.openPRRefs, nil
}

func (f *fakeGitHubGateway) OpenSignedDraftPR(_ context.Context, _ int64, _ domain.Repository, branchName, _, _, _ string, _ []byte, _, _, _ string, stage ghapp.BeforeDraftSend) (ghapp.CreatedPR, error) {
	if err := stage("base", "signed-sha-123"); err != nil {
		return ghapp.CreatedPR{}, err
	}
	c := ghapp.CreatedPR{
		Number:     100 + len(f.openedPRs) + 1,
		NodeID:     "PR_node_1",
		HeadSHA:    "signed-sha-123",
		BranchName: branchName,
		HTMLURL:    "https://github.com/acme/app/pull/101",
	}
	f.openedPRs = append(f.openedPRs, c)
	return c, nil
}

func (f *fakeGitHubGateway) UpdatePRBody(_ context.Context, _ int64, _, _ string, _ int, _ string) error {
	return nil
}

func (f *fakeGitHubGateway) PromoteDraftPRReady(_ context.Context, _ int64, _, _ string, prNumber int) error {
	f.promotedPRNums = append(f.promotedPRNums, prNumber)
	return nil
}

func (f *fakeGitHubGateway) ClosePRWithComment(_ context.Context, _ int64, _, _ string, prNumber int, _ string) error {
	f.closedPRNums = append(f.closedPRNums, prNumber)
	return nil
}

func (f *fakeGitHubGateway) RerunSingleWorkflow(_ context.Context, _ int64, _, _ string, runID int64) error {
	f.rerunIDs = append(f.rerunIDs, runID)
	return nil
}

func (f *fakeGitHubGateway) UpsertControlCenterIssue(_ context.Context, _ int64, _, _ string, _ int, _, body string) (int, error) {
	f.issueBody = body
	return 7, nil
}

func (f *fakeGitHubGateway) DeleteCacheEntry(_ context.Context, _ int64, _, _ string, cacheID int64) error {
	f.evictedCacheIDs = append(f.evictedCacheIDs, cacheID)
	return nil
}

func (f *fakeGitHubGateway) CreatePRComment(_ context.Context, _ int64, _, _ string, _ int, body string) error {
	f.issueBody = body
	return nil
}

func (f *fakeGitHubGateway) ListPullRequestFiles(_ context.Context, _ int64, _, _ string, _ int) ([]string, error) {
	return []string{".github/workflows/ci.yml"}, nil
}

func (f *fakeGitHubGateway) FetchFileAtRef(_ context.Context, _ int64, _, _, _, _ string) ([]byte, error) {
	if len(f.workflows) == 0 {
		return nil, nil
	}
	return f.workflows[0].RawYAML, nil
}

func TestWebhookHMACVerificationAndBotLoopGuards(t *testing.T) {
	t.Parallel()

	secret := []byte("whsec_top_secret_key")
	body := []byte(`{"action":"completed"}`)
	validSig := ghapp.ComputeWebhookSignature(secret, body)

	if err := ghapp.VerifyWebhookSignature(secret, validSig, body); err != nil {
		t.Fatalf("expected valid HMAC to pass, got %v", err)
	}
	if err := ghapp.VerifyWebhookSignature(secret, validSig, []byte(`{"action":"tampered"}`)); !apperr.IsCode(err, apperr.CodeUnauthorized) {
		t.Fatalf("expected tampered body to fail with CodeUnauthorized")
	}
	if err := ghapp.VerifyWebhookSignature(secret, "sha256=not_hex", body); !apperr.IsCode(err, apperr.CodeUnauthorized) {
		t.Fatalf("expected malformed hex signature to fail")
	}
	if !ghapp.IsTrimCIBotBranch("refs/heads/trimci/opt-missing_dep_cache-a1b2") || ghapp.IsTrimCIBotBranch("feat/login") {
		t.Fatalf("unexpected IsTrimCIBotBranch result")
	}
	if !ghapp.IsTrimCIBotActor("trimci[bot]") {
		t.Fatalf("expected trimci[bot] actor recognized")
	}
}

func TestOrchestrator_EndToEndBackfillCacheGCDraftPRBenchmarkAndCheckboxSnooze(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now().UTC()

	cfg := domain.DefaultRepoConfig()
	cfg.Mode = domain.ModeAutoPR
	cfg.EnableCacheAutoCleaner = true
	cfg.MinMonthlySavingsUSD = 5.0

	st := store.NewMemoryStore()
	fakeGH := &fakeGitHubGateway{
		repo: domain.Repository{
			ID:             555,
			IsEnabled:      true,
			InstallationID: 88,
			FullName:       "acme/app",
			DefaultBranch:  "main",
			IsPrivate:      true,
			RootLockfiles:  []string{"package-lock.json"},
			Config:         cfg, // MaxOpenPRs = 1!
		},
		workflows: []domain.WorkflowFile{{
			ID:   "wf_1",
			Path: ".github/workflows/ci.yml",
			RawYAML: []byte(`
name: CI
on: [push, pull_request]
jobs:
  lint:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - run: |
          npm ci
          npx eslint .
`),
		}},
		openPRRefs: map[string]bool{}, // Successful lookup with no open pull requests.
		cacheSnap: domain.CacheSnapshot{
			RepoID:          555,
			ActiveSizeBytes: 8_200_000_000, // > 7.5 GB -> triggers Lock 2 Cache GC!
			Entries: []domain.CacheEntryMeta{
				{ID: 1, Ref: "refs/heads/main", SizeInBytes: 2_000_000_000, LastAccessedAt: now.Add(-48 * time.Hour)},
				{ID: 9, Ref: "refs/pull/4/merge", SizeInBytes: 3_000_000_000, LastAccessedAt: now.Add(-72 * time.Hour)},
			},
		},
	}

	// Six overlapping pairs. Only runner savings should be eligible for automation.
	for i := 0; i < 12; i++ {
		start := now.Add(-20 * time.Hour).Add(time.Duration(i) * time.Minute)
		end := start.Add(4 * time.Minute)
		id := int64(i + 1)
		fakeGH.runs = append(fakeGH.runs, domain.WorkflowRun{
			ID: id, RepoID: 555, RunAttempt: 1, HeadSHA: fmt.Sprintf("head-%d", i), WorkflowPath: fakeGH.workflows[0].Path, Event: "pull_request", HeadBranch: "feature", PRNumber: i/2 + 1,
			CreatedAt: start, StartedAt: start, CompletedAt: end, Conclusion: "success",
		})
		fakeGH.jobs = append(fakeGH.jobs, domain.WorkflowJob{
			ID: id + 100, RepoID: 555, RunAttempt: 1, RunID: id, Name: "lint", RunnerLabels: []string{"macos-latest"}, StartedAt: start, CompletedAt: end, Conclusion: "success",
		})
	}

	orch := ghapp.NewOrchestrator(st, fakeGH, nil, nil, nil)

	// 1. Run full SyncAndAuditRepository
	res, err := orch.SyncAndAuditRepository(ctx, 88, "acme", "app", false)
	if err != nil {
		t.Fatalf("SyncAndAuditRepository error: %v", err)
	}
	if len(res.Findings) < 2 {
		t.Fatalf("expected >=2 findings, got %d", len(res.Findings))
	}
	var observation *domain.Finding
	for i := range res.Findings {
		if res.Findings[i].RuleID == domain.RuleConcurrencyCancel {
			observation = &res.Findings[i]
		}
	}
	if observation == nil || observation.Evidence.Replay == nil || observation.Evidence.Replay.Overlaps != 6 || observation.UnifiedDiffPreview != "" || observation.Status != domain.FindingOpen || strings.Contains(fakeGH.issueBody, observation.ID) {
		t.Fatalf("mixed event observation escaped into automation or missing: %+v", observation)
	}
	// MaxOpenPRs=1 must cap Auto-PRs at exactly 1 silent Draft PR!
	if len(res.OpenedDraftPRs) != 1 || len(fakeGH.openedPRs) != 1 {
		t.Fatalf("expected MaxOpenPRs=1 cap enforced, got %d PRs", len(res.OpenedDraftPRs))
	}
	// Lock 2 Cache GC must have evicted stale PR #4 cache ID 9 while sparing main cache ID 1!
	if res.EvictedCaches != 1 || len(fakeGH.evictedCacheIDs) != 1 || fakeGH.evictedCacheIDs[0] != 9 {
		t.Fatalf("expected stale cache ID 9 evicted, got %v", fakeGH.evictedCacheIDs)
	}
	if res.IssueNumber != 7 || !strings.Contains(fakeGH.issueBody, "TrimCI Savings Control Center") {
		t.Fatalf("expected pinned Control Center Issue #7 created")
	}

	openedPR := res.OpenedDraftPRs[0]

	// 2. Live CI finishes green on the Draft PR -> must promote to Ready for Review via GraphQL!
	act, bErr := orch.HandleBenchmarkRunCompleted(ctx, 555, openedPR.BranchName, 7001, "success", 90, 2, true, "", nil)
	if bErr != nil {
		t.Fatalf("benchmark eval error: %v", bErr)
	}
	if act != benchmark.ActionWait || len(fakeGH.promotedPRNums) != 0 {
		t.Fatalf("expected unverifiable Draft PR #%d to remain draft, got action=%s promoted=%v", openedPR.GitHubPRNumber, act, fakeGH.promotedPRNums)
	}

	// 3. Developer ticks `- [x] Snooze this optimization for 30 days` inside the PR body -> closes PR cleanly!
	prBefore := "- [ ] Snooze this optimization for 30 days (closes PR) <!-- trimci:pr-action:snooze-30d -->"
	prAfter := "- [x] Snooze this optimization for 30 days (closes PR) <!-- trimci:pr-action:snooze-30d -->"
	if err := orch.HandlePRCheckboxEdit(ctx, 555, openedPR.GitHubPRNumber, prBefore, prAfter); err != nil {
		t.Fatalf("PR checkbox edit error: %v", err)
	}
	if len(fakeGH.closedPRNums) != 1 || fakeGH.closedPRNums[0] != openedPR.GitHubPRNumber {
		t.Fatalf("expected PR #%d closed on snooze checkbox tick, got %v", openedPR.GitHubPRNumber, fakeGH.closedPRNums)
	}
}

func TestOrchestrator_PersistsParentsAndIgnoresForeignIssueEdits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := store.NewMemoryStore()
	cfg := domain.DefaultRepoConfig()
	cfg.MinMonthlySavingsUSD = 5
	fakeGH := &fakeGitHubGateway{
		repo: domain.Repository{
			ID: 555, InstallationID: 88, OwnerGitHubID: 42, FullName: "acme/app",
			DefaultBranch: "main", IsPrivate: true, RootLockfiles: []string{"package-lock.json"}, Config: cfg,
		},
		workflows: []domain.WorkflowFile{{
			ID: "wf_1", Path: ".github/workflows/ci.yml",
			RawYAML: []byte("name: CI\non: [push, pull_request]\njobs:\n  lint:\n    runs-on: macos-latest\n    steps:\n      - uses: actions/checkout@v4\n      - run: npm ci\n"),
		}},
	}
	orch := ghapp.NewOrchestrator(st, fakeGH, nil, nil, nil)
	res, err := orch.SyncAndAuditRepository(ctx, 88, "acme", "app", false)
	if err != nil {
		t.Fatalf("audit error: %v", err)
	}
	if len(res.OpenedDraftPRs) != 0 {
		t.Fatalf("default install must stay read-only, opened %d PRs", len(res.OpenedDraftPRs))
	}
	if _, err := st.GetOrganizationByLogin(ctx, "acme"); err != nil {
		t.Fatalf("expected organization row after audit: %v", err)
	}
	if _, err := st.GetInstallation(ctx, 88); err != nil {
		t.Fatalf("expected installation row after audit: %v", err)
	}
	if _, err := st.GetRepository(ctx, 555); err != nil {
		t.Fatalf("expected repository row after audit: %v", err)
	}

	repo, _ := st.GetRepository(ctx, 555)
	repo.ControlCenterIssueNum = 7
	_ = st.UpsertRepository(ctx, repo)
	before := "- [ ] Automatically open **max 1 PR per week** <!-- trimci:setting:auto_pr -->"
	after := "- [x] Automatically open **max 1 PR per week** <!-- trimci:setting:auto_pr -->"
	if _, err := orch.HandleIssueCheckboxEdit(ctx, 555, 999, before, after); err != nil {
		t.Fatalf("foreign issue edit error: %v", err)
	}
	got, _ := st.GetRepository(ctx, 555)
	if got.Config.Mode != domain.ModeReadOnly {
		t.Fatalf("stranger issue edit changed mode to %s", got.Config.Mode)
	}
	if _, err := orch.HandleIssueCheckboxEdit(ctx, 555, 7, before, after); err != nil {
		t.Fatalf("control issue edit error: %v", err)
	}
	got, _ = st.GetRepository(ctx, 555)
	if got.Config.Mode == domain.ModeReadOnly {
		t.Fatalf("control center checkbox should enable pull requests")
	}
}

func TestOrchestrator_MacSwapAndCacheSecondPass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := store.NewMemoryStore()
	fakeGH := &fakeGitHubGateway{repo: domain.Repository{ID: 555, InstallationID: 88, FullName: "acme/app", DefaultBranch: "main", IsPrivate: true, Config: domain.DefaultRepoConfig()}}
	_ = st.UpsertRepository(ctx, fakeGH.repo)
	orch := ghapp.NewOrchestrator(st, fakeGH, nil, nil, nil)

	mac, err := st.UpsertFinding(ctx, domain.Finding{
		RepoID: 555, WorkflowPath: ".github/workflows/ci.yml", RuleID: domain.RuleMacOSWindowsOverkill, JobID: "lint",
		EstMonthlySavingsUSD: 100,
		Patch:                domain.PatchSpec{CurrentRunner: "macos-latest", RecommendedRunner: "ubuntu-latest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertOptimizationPR(ctx, domain.OptimizationPR{
		ID: "pr_mac", FindingID: mac.ID, RepoID: 555, GitHubPRNumber: 9,
		RuleID: domain.RuleMacOSWindowsOverkill, BranchName: "trimci/opt-mac", State: domain.PRStateDraft,
	})
	act, err := orch.HandleBenchmarkRunCompleted(ctx, 555, "trimci/opt-mac", 1, "success", 240, 4, false, "", nil)
	if err != nil {
		t.Fatalf("mac swap benchmark error: %v", err)
	}
	if act != "wait" {
		t.Fatalf("expected missing evidence to keep draft, got %s", act)
	}

	cache, err := st.UpsertFinding(ctx, domain.Finding{
		RepoID: 555, WorkflowPath: ".github/workflows/ci.yml", RuleID: domain.RuleMissingDepCache, JobID: "lint",
		EstMonthlySavingsUSD: 50, Evidence: domain.Evidence{BaselineP50Seconds: 240},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertOptimizationPR(ctx, domain.OptimizationPR{
		ID: "pr_cache", FindingID: cache.ID, RepoID: 555, GitHubPRNumber: 10,
		RuleID: domain.RuleMissingDepCache, BranchName: "trimci/opt-cache", State: domain.PRStateDraft,
	})
	act, err = orch.HandleBenchmarkRunCompleted(ctx, 555, "trimci/opt-cache", 2, "success", 100, 2, false, "", nil)
	if err != nil {
		t.Fatalf("cache pass 1 error: %v", err)
	}
	if act != "wait" || len(fakeGH.rerunIDs) != 0 {
		t.Fatalf("expected missing identity to keep draft, got action=%s reruns=%v", act, fakeGH.rerunIDs)
	}
}
