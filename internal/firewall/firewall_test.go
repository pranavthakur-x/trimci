package firewall_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
)

func TestPRCostGuardrail_CatchesRunnerEscalationAndConcurrencyRemoval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	before := []byte(`
name: CI
on:
  pull_request:
    paths-ignore: ['**.md']
concurrency:
  group: ci-${{ github.ref }}
  cancel-in-progress: true
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - run: npm test
`)
	after := []byte(`
name: CI
on:
  pull_request:
jobs:
  test:
    runs-on: macos-latest
    steps:
      - run: npm test
`)

	repo := domain.Repository{FullName: "acme/core", IsPrivate: true, Config: domain.DefaultRepoConfig()}
	rep, err := firewall.EvaluateWorkflowPRDiff(ctx, repo, ".github/workflows/ci.yml", before, after, 200)
	if err != nil {
		t.Fatalf("unexpected guardrail error: %v", err)
	}
	if !rep.HasCostIncrease || rep.MonthlyDeltaUSD < 40.0 || len(rep.Regressions) != 3 {
		t.Fatalf("expected 3 regressions and major monthly cost increase, got %+v", rep)
	}
	if !strings.Contains(rep.MarkdownComment, "TrimCI Cost Guardrail") {
		t.Fatalf("expected markdown comment rendered")
	}
}

func TestCacheGarbageCollector_ProtectsDefaultBranchOpenPRsAndInFlightJobs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)

	snap := domain.CacheSnapshot{
		ActiveSizeBytes: 8_500_000_000, // 8.5 GB > 7.5 GB trigger
		Entries: []domain.CacheEntryMeta{
			// 1. Default branch -> MUST NEVER BE DELETED even if oldest!
			{ID: 1, Ref: "refs/heads/main", SizeInBytes: 1_500_000_000, LastAccessedAt: now.Add(-72 * time.Hour)},
			// 2. Open PR #55 -> MUST NEVER BE DELETED!
			{ID: 2, Ref: "refs/pull/55/merge", SizeInBytes: 1_500_000_000, LastAccessedAt: now.Add(-48 * time.Hour)},
			// 3. Closed PR #12 accessed 20 mins ago (in-flight job!) -> MUST NEVER BE DELETED!
			{ID: 3, Ref: "refs/pull/12/merge", SizeInBytes: 1_500_000_000, LastAccessedAt: now.Add(-20 * time.Minute)},
			// 4. Stale merged PR #10 (oldest) -> EVICT FIRST!
			{ID: 4, Ref: "refs/pull/10/merge", SizeInBytes: 1_800_000_000, LastAccessedAt: now.Add(-96 * time.Hour)},
			// 5. Stale merged PR #11 -> EVICT SECOND (8.5GB - 1.8GB - 1.8GB = 4.9GB <= 5.5GB target -> stops!)
			{ID: 5, Ref: "refs/pull/11/merge", SizeInBytes: 1_800_000_000, LastAccessedAt: now.Add(-60 * time.Hour)},
			// 6. Stale merged PR #14 -> spared once 5.5GB headroom target is reached!
			{ID: 6, Ref: "refs/pull/14/merge", SizeInBytes: 800_000_000, LastAccessedAt: now.Add(-30 * time.Hour)},
		},
	}

	evict := firewall.SelectEvictableCaches(ctx, snap, "main", map[string]bool{"refs/pull/55/merge": true}, now)
	if len(evict) != 2 || evict[0] != 4 || evict[1] != 5 {
		t.Fatalf("expected strictly stale merged PR cache IDs [4, 5], got %v", evict)
	}
}

func TestControlCenterCheckboxes_IgnoresFencedCodeBlockInjectionAndDetectsToggles(t *testing.T) {
	t.Parallel()

	repo := domain.Repository{
		FullName: "acme/api",
		Config:   domain.DefaultRepoConfig(),
	}
	findings := []domain.Finding{
		{ID: "find_abc", WorkflowPath: ".github/workflows/ci.yml", Title: "Enable npm cache", EstMonthlySavingsUSD: 145, Status: domain.FindingOpen},
	}
	before := firewall.RenderControlCenterIssue(repo, findings, 420, 90.0)

	// User ticks `find_abc`, unticks `draft_first`, AND someone pastes a fake checkbox inside a ```markdown fence!
	after := strings.Replace(before, "- [ ] **`.github/workflows/ci.yml`**", "- [x] **`.github/workflows/ci.yml`**", 1)
	after = strings.Replace(after, "- [x] Verify PRs silently as **Draft PRs**", "- [ ] Verify PRs silently as **Draft PRs**", 1)
	after += "\n```markdown\n- [x] Fake injected checkbox <!-- trimci:finding:find_malicious -->\n```\n"

	diffs := firewall.ParseCheckboxDiff(before, after)
	if len(diffs) != 2 {
		t.Fatalf("expected 2 real checkbox mutations (and fenced code block ignored), got %d: %+v", len(diffs), diffs)
	}
	if diffs[0].Namespace != "finding" || diffs[0].Target != "find_abc" || !diffs[0].Checked {
		t.Fatalf("unexpected mutation[0]: %+v", diffs[0])
	}
	if diffs[1].Namespace != "setting" || diffs[1].Target != "draft_first" || diffs[1].Checked {
		t.Fatalf("unexpected mutation[1]: %+v", diffs[1])
	}
}

func TestWatchdog_ZombieCronAndFlakyRerunTax(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now().UTC()

	var runs []domain.WorkflowRun
	for i := 0; i < 12; i++ {
		runs = append(runs, domain.WorkflowRun{
			ID:         int64(100 + i),
			WorkflowID: 999,
			Event:      "schedule",
			Conclusion: "failure",
			CreatedAt:  now.Add(-time.Duration(i) * time.Hour),
		})
	}
	jobs := []domain.WorkflowJob{
		{ID: 1, Name: "e2e-checkout", RunAttempt: 1, EstimatedCostUSD: 0.50},
		{ID: 2, Name: "e2e-checkout", RunAttempt: 2, EstimatedCostUSD: 0.50},
		{ID: 3, Name: "e2e-checkout", RunAttempt: 3, EstimatedCostUSD: 0.50},
	}

	got := firewall.AuditCronAndFlakyWaste(ctx, runs, jobs, 15)
	if len(got.ZombieWorkflowIDs) != 1 || got.ZombieWorkflowIDs[0] != 999 || got.ConsecutiveScheduleFail[999] != 12 {
		t.Fatalf("expected zombie workflow 999 with 12 consecutive failures, got %+v", got)
	}
	if got.FlakyRerunAttempts != 2 || got.FlakyRerunMonthlyUSD != 2.00 {
		t.Fatalf("expected 2 flaky rerun attempts ($2.00/mo), got %+v", got)
	}
}

func TestGuardrailWithoutCadence(t *testing.T) {
	before := []byte("on: push\njobs:\n  ci:\n    runs-on: ubuntu-latest\n    steps: [{run: make}]\n")
	after := []byte(strings.Replace(string(before), "ubuntu-latest", "macos-latest", 1))
	report, err := firewall.EvaluateWorkflowPRDiff(t.Context(), domain.Repository{IsPrivate: true}, "ci.yml", before, after, 0)
	if err != nil || report.HasCostIncrease || !report.After.Partial || !strings.Contains(report.MarkdownComment, "Monthly impact unknown") || strings.Contains(report.MarkdownComment, "$") {
		t.Fatal(err, report)
	}
}
