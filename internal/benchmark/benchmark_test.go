package benchmark_test

import (
	"context"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/benchmark"
	"github.com/trimci/trimci/internal/domain"
)

func TestBenchmarkFSM_TwoPassCacheWarmupPromotionAndAutoClose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	pr := domain.OptimizationPR{
		ID:              "pr_001",
		RuleID:          domain.RuleMissingDepCache,
		State:           domain.PRStateDraft,
		BenchmarkStatus: domain.BenchPending,
	}
	finding := domain.Finding{
		RuleID:               domain.RuleMissingDepCache,
		Title:                "Enable npm cache",
		WorkflowPath:         ".github/workflows/ci.yml",
		JobID:                "test",
		EstMonthlySavingsUSD: 148.00,
		Evidence:             domain.Evidence{EvidenceRunIDs: []int64{901, 902}},
	}

	// Pass 1 (Cold cache prime): must stay Draft and request single-workflow warm rerun!
	pass1Out, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR:      pr,
		Finding: finding,
		Benchmark: domain.PRBenchmark{
			PassNumber:         1,
			Conclusion:         "success",
			BaselineP50Sec:     240,
			MeasuredSec:        235,
			BaselineBilledMins: 4,
			MeasuredBilledMins: 4,
			CacheVerified:      false,
		},
	})
	if err != nil {
		t.Fatalf("pass 1 error: %v", err)
	}
	if pass1Out.Action != benchmark.ActionTriggerWarmRerun || pass1Out.UpdatedPR.State != domain.PRStateDraft {
		t.Fatalf("expected ActionTriggerWarmRerun in Draft state, got %+v", pass1Out)
	}

	// Pass 2 (Warm cache hit!): 240s (4m) -> 95s (2m) => promotes to Ready for Review!
	pass2Out, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR:                    pass1Out.UpdatedPR,
		Finding:               finding,
		BaselineRatePerMinUSD: 0.012,
		NewRatePerMinUSD:      0.012,
		MonthlyRunsEstimate:   200,
		Benchmark: domain.PRBenchmark{
			PassNumber:         2,
			Conclusion:         "success",
			BaselineP50Sec:     240,
			MeasuredSec:        95,
			BaselineBilledMins: 4,
			MeasuredBilledMins: 2,
			CacheVerified:      true,
		},
	})
	if err != nil {
		t.Fatalf("pass 2 error: %v", err)
	}
	if pass2Out.Action != benchmark.ActionPromoteReadyForReview || pass2Out.UpdatedPR.State != domain.PRStateOpenReady {
		t.Fatalf("expected promotion to Ready for Review, got %+v", pass2Out)
	}
	if pass2Out.UpdatedPR.VerifiedMonthlyUSD != 4.80 { // 2 min * $0.012 * 200 runs = $4.80
		t.Fatalf("expected exact empirical VerifiedMonthlyUSD=4.80, got %f", pass2Out.UpdatedPR.VerifiedMonthlyUSD)
	}

	body := benchmark.RenderPRBody("acme/web", finding, pass2Out.UpdatedPR, &domain.PRBenchmark{
		BaselineP50Sec:     240,
		MeasuredSec:        95,
		BaselineBilledMins: 4,
		MeasuredBilledMins: 2,
		CacheVerified:      true,
	}, "Confidence: **Very High**")
	if !strings.Contains(body, "✅ Verified Hit") || !strings.Contains(body, "trimci:pr-action:snooze-30d") {
		t.Fatalf("expected verified hit and interactive checkbox marker in PR body:\n%s", body)
	}
}

func TestBenchmarkFSM_EdgeCases_FlakyTestAttributionRegressionAndTerminalGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	draftPR := domain.OptimizationPR{ID: "pr_002", RuleID: domain.RuleMissingDepCache, State: domain.PRStateDraft}

	// Edge Case #13a: Untouched E2E step fails, and historical flake rate on main is 28% -> Keep Draft, do NOT self-close!
	flakyOut, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR: draftPR,
		Benchmark: domain.PRBenchmark{
			PassNumber:     1,
			Conclusion:     "failure",
			FailedStepName: "Run Cypress E2E",
		},
		HistoricalStepFlakeRatePct: map[string]float64{"run cypress e2e": 28.5},
	})
	if err != nil {
		t.Fatalf("flaky eval error: %v", err)
	}
	if flakyOut.Action != benchmark.ActionKeepDraftNoteFlake || flakyOut.UpdatedPR.State != domain.PRStateDraft {
		t.Fatalf("EDGE CASE #13 FAILED: expected keep draft on known flaky E2E step, got %+v", flakyOut)
	}

	// Edge Case #13b: Our patched step (`actions/setup-node`) fails -> MUST auto-close immediately even if other steps flake!
	ourFaultOut, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR: draftPR,
		Benchmark: domain.PRBenchmark{
			PassNumber:     1,
			Conclusion:     "failure",
			FailedStepName: "Run actions/setup-node@v4",
		},
		HistoricalStepFlakeRatePct: map[string]float64{"run actions/setup-node@v4": 40.0},
	})
	if err != nil {
		t.Fatalf("our fault eval error: %v", err)
	}
	if ourFaultOut.Action != benchmark.ActionAutoCloseAndSuppress || ourFaultOut.UpdatedPR.State != domain.PRStateClosedRegressed {
		t.Fatalf("expected immediate auto-close when patched setup-node step fails, got %+v", ourFaultOut)
	}

	// Edge Case: Resurrecting a closed regressed PR is an illegal FSM transition!
	closedPR := ourFaultOut.UpdatedPR
	if err := benchmark.TransitionPRState(&closedPR, domain.PRStateOpenReady); !apperr.IsCode(err, apperr.CodeInvalidStateTransition) {
		t.Fatalf("expected CodeInvalidStateTransition on terminal PR resurrection, got %v", err)
	}

	// Edge Case: Runner downsize (8-core $0.022 -> 4-core $0.012) causes 3x slowdown (2m -> 6m: $0.044 -> $0.072) -> Auto-close!
	resizePR := domain.OptimizationPR{ID: "pr_003", RuleID: domain.RuleOversizedRunnerRightsize, State: domain.PRStateDraft}
	regOut, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR:                    resizePR,
		BaselineRatePerMinUSD: 0.022,
		NewRatePerMinUSD:      0.012,
		Benchmark: domain.PRBenchmark{
			PassNumber:         1,
			Conclusion:         "success",
			BaselineBilledMins: 2,
			MeasuredBilledMins: 6,
			BaselineP50Sec:     120, MeasuredSec: 360,
		},
	})
	if err != nil {
		t.Fatalf("resize eval error: %v", err)
	}
	if regOut.Action != benchmark.ActionAutoCloseAndSuppress {
		t.Fatalf("expected auto-close when runner downsize causes cost regression, got %+v", regOut)
	}

	// Unrelated failure with no flake history must keep the draft open.
	unknownOut, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR: domain.OptimizationPR{ID: "pr_004", RuleID: domain.RuleMissingDepCache, State: domain.PRStateDraft},
		Benchmark: domain.PRBenchmark{
			PassNumber:     1,
			Conclusion:     "failure",
			FailedStepName: "Run Cypress E2E",
		},
	})
	if err != nil {
		t.Fatalf("unknown failure eval error: %v", err)
	}
	if unknownOut.Action != benchmark.ActionKeepDraftNoteFlake || unknownOut.UpdatedPR.State != domain.PRStateDraft {
		t.Fatalf("expected unrelated CI failure to keep draft, got %+v", unknownOut)
	}

	sameSpeedSwap, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{
		PR:                    domain.OptimizationPR{ID: "pr_005", RuleID: domain.RuleMacOSWindowsOverkill, State: domain.PRStateDraft},
		Finding:               domain.Finding{EstMonthlySavingsUSD: 100},
		BaselineRatePerMinUSD: 0.062,
		NewRatePerMinUSD:      0.006,
		MonthlyRunsEstimate:   100,
		Benchmark: domain.PRBenchmark{
			PassNumber:         1,
			Conclusion:         "success",
			BaselineBilledMins: 4,
			MeasuredBilledMins: 4,
			BaselineP50Sec:     240,
			MeasuredSec:        240,
		},
	})
	if err != nil {
		t.Fatalf("macos swap eval error: %v", err)
	}
	if sameSpeedSwap.Action != benchmark.ActionPromoteReadyForReview {
		t.Fatalf("expected macOS to Linux swap at the same speed to promote, got %+v", sameSpeedSwap)
	}
}

func TestConfidenceTracker_TricorderCircuitBreakerAndRenovateBadge(t *testing.T) {
	t.Parallel()

	ct := benchmark.NewConfidenceTracker()
	for i := 0; i < 25; i++ {
		ct.RecordBenchmark(domain.RuleMissingDepCache, "node-pnpm", true, 64.0)
	}
	badge := ct.RenderConfidenceBadge(domain.RuleMissingDepCache, "node-pnpm")
	if !strings.Contains(badge, "Very High") || !strings.Contains(badge, "100.0% CI pass rate") {
		t.Fatalf("unexpected confidence badge: %s", badge)
	}

	// Simulate 3 merges + 8 dismissals (27% acceptance < 80% Tricorder threshold across 11 decisions) -> Demote!
	for i := 0; i < 3; i++ {
		ct.RecordHumanDecision(domain.RuleArtifactRetentionBloat, "generic", true)
	}
	for i := 0; i < 8; i++ {
		ct.RecordHumanDecision(domain.RuleArtifactRetentionBloat, "generic", false)
	}
	if !ct.ShouldDemoteRule(domain.RuleArtifactRetentionBloat) {
		t.Fatalf("expected Tricorder circuit breaker to demote rule with 27%% acceptance!")
	}
}

func TestBenchmarkRequiresEvidenceAndDoesNotInventSavings(t *testing.T) {
	ctx := context.Background()
	pr := domain.OptimizationPR{ID: "pr", RuleID: domain.RuleMissingDepCache, State: domain.PRStateDraft, BenchmarkStatus: domain.BenchPass1Priming}
	bm := domain.PRBenchmark{PassNumber: 2, Conclusion: "success", BaselineP50Sec: 240, MeasuredSec: 100, BaselineBilledMins: 4, MeasuredBilledMins: 2}
	out, err := benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{PR: pr, Benchmark: bm, Finding: domain.Finding{EstMonthlySavingsUSD: 100}})
	if err != nil || out.Action != benchmark.ActionWait {
		t.Fatalf("no cache hit: %+v %v", out, err)
	}
	bm.CacheVerified = true
	out, err = benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{PR: pr, Benchmark: bm, Finding: domain.Finding{EstMonthlySavingsUSD: 100}})
	if err != nil || out.Action != benchmark.ActionPromoteReadyForReview || out.UpdatedPR.VerifiedMonthlyUSD != 0 {
		t.Fatalf("missing pricing should not invent savings: %+v %v", out, err)
	}
	bm.BaselineP50Sec = 0
	out, err = benchmark.EvaluateBenchmarkRun(ctx, benchmark.EvaluationInput{PR: pr, Benchmark: bm})
	if err != nil || out.Action != benchmark.ActionWait {
		t.Fatalf("no baseline: %+v %v", out, err)
	}
}
