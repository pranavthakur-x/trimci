package pricing_test

import (
	"context"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

func TestResolveRunnerSpec_2026RatesAndEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	custom := map[string]float64{
		"my-arc-runner": 0.0025,
	}

	cases := []struct {
		name      string
		labels    []string
		isPrivate bool
		wantRate  float64
		wantOS    domain.RunnerOS
		wantArch  domain.RunnerArch
		wantVCPU  int
	}{
		{"standard_linux_private", []string{"ubuntu-latest"}, true, 0.006, domain.OSLinux, domain.ArchX64, 2},
		{"standard_linux_public_free", []string{"ubuntu-latest"}, false, 0.0, domain.OSLinux, domain.ArchX64, 2},
		{"arm64_linux_standard", []string{"ubuntu-24.04-arm"}, true, 0.005, domain.OSLinux, domain.ArchARM64, 2},
		{"slim_1core_linux", []string{"ubuntu-slim"}, true, 0.002, domain.OSLinux, domain.ArchX64, 1},
		{"larger_16core_x64_still_billed_on_public", []string{"ubuntu-latest-16-cores"}, false, 0.042, domain.OSLinux, domain.ArchX64, 16},
		{"larger_16core_arm64_discount", []string{"ubuntu-24.04-arm-16-cores"}, true, 0.026, domain.OSLinux, domain.ArchARM64, 16},
		{"macos_standard", []string{"macos-15"}, true, 0.062, domain.OSMacOS, domain.ArchARM64, 4},
		{"macos_xlarge", []string{"macos-latest-xlarge"}, true, 0.102, domain.OSMacOS, domain.ArchARM64, 12},
		{"windows_8core", []string{"windows-2022-8-cores"}, true, 0.042, domain.OSWindows, domain.ArchX64, 8},
		{"self_hosted_zero_github_fee", []string{"self-hosted", "linux", "arm64"}, true, 0.0, domain.OSSelfHosted, domain.ArchARM64, 2},
		{"custom_override_case_insensitive", []string{"MY-ARC-RUNNER"}, true, 0.0025, domain.OSLinux, domain.ArchX64, 2},
		{"empty_labels_safe_fallback", nil, true, 0.006, domain.OSLinux, domain.ArchX64, 2},
	}

	for _, tc := range cases {
		spec := pricing.ResolveRunnerSpec(ctx, tc.labels, tc.isPrivate, custom)
		if spec.RatePerMinUSD != tc.wantRate || spec.OS != tc.wantOS || spec.Arch != tc.wantArch || spec.VCPU != tc.wantVCPU {
			t.Errorf("%s: got (%f, %s, %s, %d), want (%f, %s, %s, %d)",
				tc.name, spec.RatePerMinUSD, spec.OS, spec.Arch, spec.VCPU,
				tc.wantRate, tc.wantOS, tc.wantArch, tc.wantVCPU)
		}
	}
}

func TestWholeMinuteRoundingAndClockSkewEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Edge case: Clock skew (completedAt BEFORE startedAt) must clamp to 0, never negative!
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if got := pricing.SafeDurationSeconds(t0, t0.Add(-15*time.Second)); got != 0 {
		t.Fatalf("expected clock skew to clamp to 0s, got %d", got)
	}
	if pricing.BilledMinutesFromSeconds(-45) != 0 || pricing.BilledMinutesFromSeconds(0) != 0 {
		t.Fatalf("expected <=0s to bill 0 mins")
	}
	if pricing.BilledMinutesFromSeconds(1) != 1 || pricing.BilledMinutesFromSeconds(60) != 1 || pricing.BilledMinutesFromSeconds(61) != 2 {
		t.Fatalf("whole-minute ceiling boundary failed")
	}

	// Edge case: Shaving 15s off a 3m25s (205s -> 190s) job crosses ZERO minute boundaries (4 min -> 4 min) => $0 saved!
	noBoundaryJobs := []domain.WorkflowJob{
		{DurationSeconds: 205, RatePerMinUSD: 0.012},
		{DurationSeconds: 200, RatePerMinUSD: 0.012},
	}
	resZero := pricing.SimulateStepReduction(ctx, noBoundaryJobs, 15, 14)
	if resZero.TotalBilledMinsSaved != 0 || resZero.MonthlySavingsUSD != 0 {
		t.Fatalf("expected $0 billed savings when minute boundary is not crossed, got %+v", resZero)
	}

	// Crossing boundary: Shaving 120s off 250s (5 billed min -> 130s = 3 billed min => 2 min saved per job).
	boundaryJobs := []domain.WorkflowJob{
		{DurationSeconds: 250, RatePerMinUSD: 0.062}, // macOS
		{DurationSeconds: 250, RatePerMinUSD: 0.062},
	}
	resReal := pricing.SimulateStepReduction(ctx, boundaryJobs, 120, 15) // 15d -> 2x scale for 30d
	if resReal.TotalBilledMinsSaved != 4 || resReal.MonthlyMinsSaved != 8 {
		t.Fatalf("expected 4 observed / 8 monthly mins saved, got %+v", resReal)
	}
}

func TestSimulateConcurrencyCancellation_ProtectsMainAndMergeQueue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	runs := []domain.WorkflowRun{
		// Superseded PR #42 run: runs 12:00 -> 12:10, superseded at 12:02 (saves 8 mins!)
		{ID: 101, Event: "pull_request", PRNumber: 42, HeadBranch: "feat-a", CreatedAt: base, CompletedAt: base.Add(10 * time.Minute)},
		{ID: 102, Event: "pull_request", PRNumber: 42, HeadBranch: "feat-a", CreatedAt: base.Add(2 * time.Minute), CompletedAt: base.Add(12 * time.Minute)},

		// Overlapping main branch push runs MUST NEVER be counted as cancellable!
		{ID: 201, Event: "push", HeadBranch: "main", CreatedAt: base, CompletedAt: base.Add(10 * time.Minute)},
		{ID: 202, Event: "push", HeadBranch: "main", CreatedAt: base.Add(1 * time.Minute), CompletedAt: base.Add(11 * time.Minute)},

		// Overlapping merge_group runs MUST NEVER be counted as cancellable!
		{ID: 301, Event: "merge_group", HeadBranch: "gh-readonly-queue/main/pr-1", CreatedAt: base, CompletedAt: base.Add(10 * time.Minute)},
		{ID: 302, Event: "merge_group", HeadBranch: "gh-readonly-queue/main/pr-1", CreatedAt: base.Add(1 * time.Minute), CompletedAt: base.Add(11 * time.Minute)},
	}

	jobsByRun := map[int64][]domain.WorkflowJob{
		101: {{ID: 1, RunID: 101, StartedAt: base, CompletedAt: base.Add(10 * time.Minute), RatePerMinUSD: 0.012}},
		201: {{ID: 2, RunID: 201, StartedAt: base, CompletedAt: base.Add(10 * time.Minute), RatePerMinUSD: 0.062}},
		301: {{ID: 3, RunID: 301, StartedAt: base, CompletedAt: base.Add(10 * time.Minute), RatePerMinUSD: 0.062}},
	}

	got := pricing.SimulateConcurrencyCancellation(ctx, runs, jobsByRun, "main", 15)
	if got.SupersededRunsCount != 1 || len(got.EvidenceRunIDs) != 1 || got.EvidenceRunIDs[0] != 101 {
		t.Fatalf("expected ONLY PR #42 run 101 to be superseded, got %+v", got)
	}
	// 8 mins saved over 15 days => 16 mins/month * $0.012 = $0.19/mo
	if got.MonthlyMinsSaved != 16 {
		t.Fatalf("expected 16 monthly mins saved, got %d", got.MonthlyMinsSaved)
	}
}
