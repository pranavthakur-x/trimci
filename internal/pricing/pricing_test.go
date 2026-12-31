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

func replayFixture() ([]domain.WorkflowRun, map[int64][]domain.WorkflowJob) {
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	run := domain.WorkflowRun{ID: 101, RepoID: 7, WorkflowID: 9, WorkflowPath: "ci.yml", RunAttempt: 1, Event: "pull_request", PRNumber: 42, HeadSHA: "a", HeadBranch: "feature", CreatedAt: start, CompletedAt: start.Add(10 * time.Minute), Status: "completed", Conclusion: "success"}
	next := run
	next.ID, next.HeadSHA = 102, "b"
	next.CreatedAt = start.Add(2 * time.Minute)
	next.CompletedAt = next.CreatedAt.Add(10 * time.Minute)
	job := domain.WorkflowJob{ID: 1, RepoID: 7, WorkflowID: 9, RunID: 101, RunAttempt: 1, Name: "test", Status: "completed", Conclusion: "success", StartedAt: start, CompletedAt: run.CompletedAt}
	return []domain.WorkflowRun{run, next}, map[int64][]domain.WorkflowJob{101: {job}}
}

func TestReplayOnlySamePRFirstAttempts(t *testing.T) {
	for _, event := range []string{"push", "workflow_dispatch", "pull_request_target", "merge_group", "schedule", "release", "pull_request"} {
		runs, jobs := replayFixture()
		for i := range runs {
			runs[i].Event = event
			if event != "pull_request" {
				runs[i].PRNumber = 0
			}
		}
		got := pricing.SimulateConcurrencyCancellation(context.Background(), runs, jobs)
		if (got.Overlaps == 1) != (event == "pull_request") {
			t.Errorf("%s: %d superseded", event, got.Overlaps)
		}
	}
}
func TestReplayOverlapAndRounding(t *testing.T) {
	for _, tc := range []struct{ duration, cutoff, seconds, minutes int }{{600, 120, 480, 8}, {119, 90, 29, 0}, {120, 120, 0, 0}} {
		runs, jobs := replayFixture()
		start := runs[0].CreatedAt
		jobs[101][0].CompletedAt = start.Add(time.Duration(tc.duration) * time.Second)
		runs[1].CreatedAt = start.Add(time.Duration(tc.cutoff) * time.Second)
		got := pricing.SimulateConcurrencyCancellation(context.Background(), runs, jobs)
		if got.Seconds != tc.seconds || (tc.seconds > 0 && (got.Overlaps != 1 || got.RoundedMinutes == nil || *got.RoundedMinutes != tc.minutes || got.Pairs[0].OlderID != 101 || got.Pairs[0].NewerID != 102)) {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
}

func TestReplayAmbiguity(t *testing.T) {
	for name, change := range map[string]func(*domain.WorkflowRun){
		"fork":             func(r *domain.WorkflowRun) { r.IsForkPR = true },
		"same revision":    func(r *domain.WorkflowRun) { r.HeadSHA = "a" },
		"no revision":      func(r *domain.WorkflowRun) { r.HeadSHA = "" },
		"no PR":            func(r *domain.WorkflowRun) { r.PRNumber = 0 },
		"another PR":       func(r *domain.WorkflowRun) { r.PRNumber++ },
		"another workflow": func(r *domain.WorkflowRun) { r.WorkflowID++ },
		"another repo":     func(r *domain.WorkflowRun) { r.RepoID++ },
		"rerun":            func(r *domain.WorkflowRun) { r.RunAttempt++ },
		"same time":        func(r *domain.WorkflowRun) { r.CreatedAt = r.CreatedAt.Add(-2 * time.Minute) },
	} {
		runs, jobs := replayFixture()
		change(&runs[1])
		if got := pricing.SimulateConcurrencyCancellation(context.Background(), runs, jobs); got.Overlaps != 0 || got.RoundedMinutes != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	runs, jobs := replayFixture()
	j := jobs[101][0]
	later := j
	later.ID++
	later.StartedAt = runs[1].CreatedAt.Add(2 * time.Minute)
	rerun := j
	rerun.ID += 2
	rerun.RunAttempt++
	jobs[101] = []domain.WorkflowJob{j, j, rerun, later}
	got := pricing.SimulateConcurrencyCancellation(context.Background(), append(runs, runs...), jobs)
	if got.EligibleRuns != 2 || got.Overlaps != 1 || got.Seconds != 840 || *got.RoundedMinutes != 14 || got.Pairs[0].Jobs != 2 {
		t.Fatalf("double count or missed job %+v", got)
	}
	runs[0].Conclusion = "cancelled"
	if got := pricing.SimulateConcurrencyCancellation(context.Background(), runs, jobs); got.Overlaps != 0 {
		t.Fatal(got)
	}
}
