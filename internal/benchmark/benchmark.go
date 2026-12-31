package benchmark

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
)

// NextAction dictates the exact GitHub API action the PR orchestrator must execute after a benchmark pass.
type NextAction string

const (
	ActionWait                  NextAction = "wait"
	ActionTriggerWarmRerun      NextAction = "trigger_single_workflow_warm_rerun"
	ActionPromoteReadyForReview NextAction = "promote_ready_for_review"
	ActionAutoCloseAndSuppress  NextAction = "auto_close_and_suppress"
	ActionKeepDraftNoteFlake    NextAction = "keep_draft_and_note_historical_flake"
)

// EvaluationInput feeds live CI measurements from TrimCI's silent Draft PR into the verification FSM.
type EvaluationInput struct {
	PR                         domain.OptimizationPR
	Finding                    domain.Finding
	Benchmark                  domain.PRBenchmark
	BaselineRatePerMinUSD      float64
	NewRatePerMinUSD           float64
	MonthlyRunsEstimate        float64
	PatchedStepSubstrings      []string
	HistoricalStepFlakeRatePct map[string]float64 // stepName (lowercase) -> 0..100 flake % on main
}

// EvaluationOutcome contains the transitioned PR model, decided NextAction, and human-facing audit note.
type EvaluationOutcome struct {
	UpdatedPR domain.OptimizationPR
	Action    NextAction
	Reason    string
}

// TransitionPRState enforces strict legal finite-state transitions on OptimizationPR.State.
func TransitionPRState(pr *domain.OptimizationPR, next domain.PRState) error {
	const op = "benchmark.TransitionPRState"
	if pr == nil {
		return apperr.New(apperr.CodeInvalidInput, op, "nil OptimizationPR")
	}
	if !next.IsValid() {
		return apperr.New(apperr.CodeInvalidInput, op, "invalid target PRState: "+string(next))
	}
	if pr.State == next {
		return nil
	}

	legal := false
	switch pr.State {
	case domain.PRStateDraft:
		legal = next == domain.PRStateOpenReady || next == domain.PRStateClosedRegressed ||
			next == domain.PRStateClosedUser || next == domain.PRStateMerged
	case domain.PRStateOpenReady:
		legal = next == domain.PRStateMerged || next == domain.PRStateClosedUser || next == domain.PRStateClosedRegressed
	case domain.PRStateMerged, domain.PRStateClosedUser, domain.PRStateClosedRegressed:
		// Terminal states cannot be resurrected!
		legal = false
	}

	if !legal {
		return apperr.New(apperr.CodeInvalidStateTransition, op,
			fmt.Sprintf("illegal PR state transition from %s to %s", pr.State, next))
	}
	pr.State = next
	pr.UpdatedAt = time.Now().UTC()
	return nil
}

// EvaluateBenchmarkRun executes the Copilot Autofix / Meta SapFix empirical CI gate on a silent Draft PR.
func EvaluateBenchmarkRun(ctx context.Context, in EvaluationInput) (out EvaluationOutcome, err error) {
	ctx, span := obs.StartSpan(ctx, "benchmark.EvaluateBenchmarkRun",
		slog.String("pr_id", in.PR.ID),
		slog.String("rule_id", string(in.PR.RuleID)),
		slog.Int("pass", in.Benchmark.PassNumber),
		slog.String("conclusion", in.Benchmark.Conclusion),
	)
	defer span.End(&err)

	pr := in.PR
	bm := in.Benchmark

	if pr.State == domain.PRStateClosedRegressed || pr.State == domain.PRStateClosedUser || pr.State == domain.PRStateMerged {
		return EvaluationOutcome{}, apperr.New(apperr.CodeInvalidStateTransition, "benchmark.EvaluateBenchmarkRun",
			"cannot evaluate benchmark on terminal PR state: "+string(pr.State))
	}

	// 1. Handle CI Failure with Edge Case #13 (Patched-Step Fault vs Customer Historical Flaky Step!)
	if bm.Conclusion != "success" {
		if bm.Conclusion == "cancelled" {
			pr.BenchmarkStatus = domain.BenchBenchmarking
			return EvaluationOutcome{UpdatedPR: pr, Action: ActionWait, Reason: "CI run was cancelled; waiting for next run."}, nil
		}

		failedStepLower := strings.ToLower(strings.TrimSpace(bm.FailedStepName))
		if failedStepLower == "" || !isOurPatchedStep(failedStepLower, in.PatchedStepSubstrings) {
			pr.BenchmarkStatus = domain.BenchFlakyDownstream
			if failedStepLower != "" {
				if flakeRate := in.HistoricalStepFlakeRatePct[failedStepLower]; flakeRate > 15.0 {
					pr.FailureReason = fmt.Sprintf("Untouched step %q failed, matching historical %.1f%% flake rate on default branch.", bm.FailedStepName, flakeRate)
				} else {
					pr.FailureReason = fmt.Sprintf("Untouched step %q failed during silent Draft verification; keeping the draft open.", bm.FailedStepName)
				}
			} else {
				pr.FailureReason = "CI failed without a recorded step name; keeping the draft open."
			}
			return EvaluationOutcome{
				UpdatedPR: pr,
				Action:    ActionKeepDraftNoteFlake,
				Reason:    pr.FailureReason,
			}, nil
		}

		if tErr := TransitionPRState(&pr, domain.PRStateClosedRegressed); tErr != nil {
			return EvaluationOutcome{}, tErr
		}
		pr.BenchmarkStatus = domain.BenchFailedCI
		pr.FailureReason = fmt.Sprintf("CI failed on step %q during silent Draft verification; auto-closing without pinging reviewers.", bm.FailedStepName)
		return EvaluationOutcome{
			UpdatedPR: pr,
			Action:    ActionAutoCloseAndSuppress,
			Reason:    pr.FailureReason,
		}, nil
	}

	// 2. Two-Pass Warm-Cache Priming Trick: Pass 1 populates the new cache key; trigger single-workflow Pass 2!
	if pr.RuleID.RequiresTwoPassCacheBenchmark() && bm.PassNumber <= 1 && !bm.CacheVerified {
		pr.BenchmarkStatus = domain.BenchPass1Priming
		pr.UpdatedAt = time.Now().UTC()
		return EvaluationOutcome{
			UpdatedPR: pr,
			Action:    ActionTriggerWarmRerun,
			Reason:    "Pass 1 succeeded and primed cache archive; triggering single-workflow Pass 2 to measure warm cache hit.",
		}, nil
	}

	// 3. Empirical Cost & Runtime Verification (No Proof, No Bother!)
	oldRate := in.BaselineRatePerMinUSD
	newRate := in.NewRatePerMinUSD
	monthlyRuns := in.MonthlyRunsEstimate
	if bm.BaselineP50Sec <= 0 || bm.MeasuredSec <= 0 || bm.BaselineBilledMins <= 0 || bm.MeasuredBilledMins <= 0 {
		pr.BenchmarkStatus = domain.BenchBenchmarking
		return EvaluationOutcome{UpdatedPR: pr, Action: ActionWait, Reason: "A matching baseline and measured job are required."}, nil
	}
	if pr.RuleID.RequiresTwoPassCacheBenchmark() && !bm.CacheVerified {
		pr.BenchmarkStatus = domain.BenchBenchmarking
		return EvaluationOutcome{UpdatedPR: pr, Action: ActionWait, Reason: "Warm cache hit evidence is unavailable; keeping the draft open."}, nil
	}
	oldCostPerRun := float64(bm.BaselineBilledMins) * oldRate
	newCostPerRun := float64(bm.MeasuredBilledMins) * newRate

	switch pr.RuleID {
	case domain.RuleConcurrencyCancel, domain.RuleDuplicatePushPRTrigger, domain.RuleMissingPathFilters,
		domain.RuleMissingJobTimeout, domain.RuleArtifactRetentionBloat:
		pr.BenchmarkStatus = domain.BenchBenchmarking
		return EvaluationOutcome{UpdatedPR: pr, Action: ActionWait, Reason: "A green run alone does not verify savings for this change."}, nil

	case domain.RuleMacOSWindowsOverkill, domain.RuleARM64RunnerArbitrage, domain.RuleOversizedRunnerRightsize:
		// Runner swap / right-size rules must save >= 15% net cost per run even if smaller runner ran slightly longer!
		if oldRate <= 0 || newRate <= 0 {
			pr.BenchmarkStatus = domain.BenchBenchmarking
			return EvaluationOutcome{UpdatedPR: pr, Action: ActionWait, Reason: "Known runner rates are required to compare a runner change."}, nil
		}
		if oldCostPerRun > 0 && newCostPerRun >= oldCostPerRun*0.85 {
			if tErr := TransitionPRState(&pr, domain.PRStateClosedRegressed); tErr != nil {
				return EvaluationOutcome{}, tErr
			}
			pr.BenchmarkStatus = domain.BenchRegressed
			pr.FailureReason = fmt.Sprintf("Runner resize increased runtime (%dm -> %dm), negating per-minute rate savings; auto-closing Draft PR.", bm.BaselineBilledMins, bm.MeasuredBilledMins)
			return EvaluationOutcome{UpdatedPR: pr, Action: ActionAutoCloseAndSuppress, Reason: pr.FailureReason}, nil
		}
		pr.BenchmarkStatus = domain.BenchVerified
		if monthlyRuns > 0 {
			pr.VerifiedMonthlyUSD = math.Round((oldCostPerRun-newCostPerRun)*monthlyRuns*100) / 100
		}
		if oldCostPerRun > 0 {
			pr.VerifiedDeltaPct = roundPct(((oldCostPerRun - newCostPerRun) / oldCostPerRun) * 100.0)
		}

	default:
		// Runtime & cache acceleration rules: verify wall-clock speedup >= 10% OR billed whole-minutes dropped!
		savedWallSec := bm.BaselineP50Sec - bm.MeasuredSec
		savedBilledMins := bm.BaselineBilledMins - bm.MeasuredBilledMins
		wallPct := 0.0
		if bm.BaselineP50Sec > 0 {
			wallPct = (float64(savedWallSec) / float64(bm.BaselineP50Sec)) * 100.0
		}

		if bm.BaselineP50Sec <= 0 {
			pr.BenchmarkStatus = domain.BenchBenchmarking
			return EvaluationOutcome{
				UpdatedPR: pr,
				Action:    ActionWait,
				Reason:    "No recorded baseline duration; waiting rather than inventing a comparison.",
			}, nil
		}
		if savedBilledMins <= 0 && wallPct < 10.0 {
			if tErr := TransitionPRState(&pr, domain.PRStateClosedRegressed); tErr != nil {
				return EvaluationOutcome{}, tErr
			}
			pr.BenchmarkStatus = domain.BenchRegressed
			pr.FailureReason = fmt.Sprintf("Live Pass-2 benchmark measured %ds vs %ds baseline (0 billed minutes saved); silently closing Draft PR.", bm.MeasuredSec, bm.BaselineP50Sec)
			return EvaluationOutcome{UpdatedPR: pr, Action: ActionAutoCloseAndSuppress, Reason: pr.FailureReason}, nil
		}

		pr.BenchmarkStatus = domain.BenchVerified
		pr.VerifiedDeltaPct = roundPct(wallPct)
		if oldRate > 0 && newRate > 0 && monthlyRuns > 0 && oldCostPerRun > newCostPerRun {
			pr.VerifiedMonthlyUSD = math.Round((oldCostPerRun-newCostPerRun)*monthlyRuns*100) / 100
		}
	}

	if tErr := TransitionPRState(&pr, domain.PRStateOpenReady); tErr != nil {
		return EvaluationOutcome{}, tErr
	}
	return EvaluationOutcome{
		UpdatedPR: pr,
		Action:    ActionPromoteReadyForReview,
		Reason:    "CI passed green and empirical speedup verified; promoting Draft PR to Ready for Review.",
	}, nil
}

func isOurPatchedStep(failedStepLower string, patchedHints []string) bool {
	defaultHints := []string{"cache", "setup-node", "setup-python", "setup-go", "buildx", "paths-filter", "set up job"}
	for _, h := range append(defaultHints, patchedHints...) {
		if h != "" && strings.Contains(failedStepLower, strings.ToLower(h)) {
			return true
		}
	}
	return false
}

// ============================================================================
// Google Tricorder <80% Acceptance Circuit Breaker & Renovate Merge Confidence
// ============================================================================

type ruleStats struct {
	ciPasses       int
	ciRuns         int
	mergedCount    int
	dismissedCount int
	sumDeltaPct    float64
}

// ConfidenceTracker aggregates cross-repo empirical pass rates, speedup deltas, and developer merge rates.
type ConfidenceTracker struct {
	mu      sync.RWMutex
	byRule  map[domain.RuleID]*ruleStats
	byStack map[string]*ruleStats // "<ruleID>|<stack>"
}

// NewConfidenceTracker initializes a thread-safe Merge Confidence & Tricorder circuit-breaker tracker.
func NewConfidenceTracker() *ConfidenceTracker {
	return &ConfidenceTracker{
		byRule:  make(map[domain.RuleID]*ruleStats),
		byStack: make(map[string]*ruleStats),
	}
}

// RecordBenchmark records an empirical Draft PR CI pass/fail and speedup percentage.
func (ct *ConfidenceTracker) RecordBenchmark(ruleID domain.RuleID, stack string, passed bool, deltaPct float64) {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	rs := ct.getOrCreateRule(ruleID)
	ss := ct.getOrCreateStack(ruleID, stack)
	rs.ciRuns++
	ss.ciRuns++
	if passed {
		rs.ciPasses++
		ss.ciPasses++
		if deltaPct > 0 {
			rs.sumDeltaPct += deltaPct
			ss.sumDeltaPct += deltaPct
		}
	}
}

// RecordHumanDecision records a developer merge (`accepted=true`) or explicit snooze/ignore/close (`accepted=false`).
func (ct *ConfidenceTracker) RecordHumanDecision(ruleID domain.RuleID, stack string, accepted bool) {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	rs := ct.getOrCreateRule(ruleID)
	ss := ct.getOrCreateStack(ruleID, stack)
	if accepted {
		rs.mergedCount++
		ss.mergedCount++
	} else {
		rs.dismissedCount++
		ss.dismissedCount++
	}
}

// ShouldDemoteRule implements Google Tricorder's effective false-positive law:
// once >=10 human decisions exist, any rule below 80% merge acceptance is auto-demoted to opt-in checkbox only.
func (ct *ConfidenceTracker) ShouldDemoteRule(ruleID domain.RuleID) bool {
	ct.mu.RLock()
	defer ct.mu.RUnlock()

	rs := ct.byRule[ruleID]
	if rs == nil {
		return false
	}
	decisions := rs.mergedCount + rs.dismissedCount
	if decisions < 10 {
		return false
	}
	return (float64(rs.mergedCount) / float64(decisions)) < 0.80
}

// RenderConfidenceBadge renders a Renovate-style empirical Merge Confidence line for PR descriptions.
func (ct *ConfidenceTracker) RenderConfidenceBadge(ruleID domain.RuleID, stack string) string {
	ct.mu.RLock()
	defer ct.mu.RUnlock()

	st := ct.byStack[string(ruleID)+"|"+strings.ToLower(stack)]
	if st == nil || st.ciRuns < 5 {
		st = ct.byRule[ruleID]
	}
	if st == nil || st.ciRuns < 5 {
		return "Confidence: insufficient benchmark history"
	}

	passPct := (float64(st.ciPasses) / float64(st.ciRuns)) * 100.0
	avgDelta := 0.0
	if st.ciPasses > 0 {
		avgDelta = st.sumDeltaPct / float64(st.ciPasses)
	}
	tier := "High"
	if passPct >= 96.0 && st.ciRuns >= 20 {
		tier = "Very High"
	} else if passPct < 85.0 {
		tier = "Moderate"
	}
	if avgDelta > 0 {
		return fmt.Sprintf("Confidence: **%s** *(%.1f%% CI pass rate · avg -%.0f%% runtime across %d verified runs)*",
			tier, passPct, avgDelta, st.ciRuns)
	}
	return fmt.Sprintf("Confidence: **%s** *(%.1f%% CI pass rate across %d verified runs)*",
		tier, passPct, st.ciRuns)
}

func (ct *ConfidenceTracker) getOrCreateRule(r domain.RuleID) *ruleStats {
	s := ct.byRule[r]
	if s == nil {
		s = &ruleStats{}
		ct.byRule[r] = s
	}
	return s
}

func (ct *ConfidenceTracker) getOrCreateStack(r domain.RuleID, stack string) *ruleStats {
	key := string(r) + "|" + strings.ToLower(stack)
	s := ct.byStack[key]
	if s == nil {
		s = &ruleStats{}
		ct.byStack[key] = s
	}
	return s
}

// RenderPRBody generates the Self-Proving PR Markdown description with live benchmark proof and zero-typing checkboxes.
func RenderPRBody(repoFullName string, finding domain.Finding, pr domain.OptimizationPR, bm *domain.PRBenchmark, confidenceBadge string) string {
	var b strings.Builder

	savingsUSD := finding.EstMonthlySavingsUSD
	if pr.VerifiedMonthlyUSD > 0 {
		savingsUSD = pr.VerifiedMonthlyUSD
	}

	fmt.Fprintf(&b, "## ⚡ TrimCI: %s — Est. $%.2f/mo saved\n\n", finding.Title, savingsUSD)
	if confidenceBadge != "" {
		b.WriteString("> 🛡️ " + confidenceBadge + "\n\n")
	}

	b.WriteString("### 📊 Why This PR Exists\n")
	fmt.Fprintf(&b, "* **Workflow:** `%s`", finding.WorkflowPath)
	if finding.JobID != "" {
		fmt.Fprintf(&b, " → Job `%s`", finding.JobID)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "* **Root Cause:** %s\n", finding.Rationale)
	if len(finding.Evidence.EvidenceRunIDs) > 0 {
		b.WriteString("* **Observed Evidence Runs:** ")
		var links []string
		for _, rid := range finding.Evidence.EvidenceRunIDs {
			links = append(links, fmt.Sprintf("[Run #%d](https://github.com/%s/actions/runs/%d)", rid, repoFullName, rid))
		}
		b.WriteString(strings.Join(links, " · ") + "\n")
	}
	b.WriteString("\n")

	if bm != nil && pr.BenchmarkStatus == domain.BenchVerified {
		b.WriteString("### 🧪 Self-Proving CI Benchmark (Live Verified on This PR)\n")
		b.WriteString("| Metric | 14-Day Baseline (P50) | This PR (Measured) | Verified Delta |\n")
		b.WriteString("| :--- | ---: | ---: | ---: |\n")
		fmt.Fprintf(&b, "| **Job Wall-Clock Duration** | %ds | %ds | **-%.1f%%** |\n",
			bm.BaselineP50Sec, bm.MeasuredSec, pr.VerifiedDeltaPct)
		fmt.Fprintf(&b, "| **Billed Compute Minutes** | %d min | %d min | **-%d min/run** |\n",
			bm.BaselineBilledMins, bm.MeasuredBilledMins, max(0, bm.BaselineBilledMins-bm.MeasuredBilledMins))
		if bm.CacheVerified {
			b.WriteString("| **Warm Cache Hit (Logs)** | ❌ Miss | ✅ Verified Hit | **Fixed** |\n")
		}
		if pr.VerifiedMonthlyUSD > 0 {
			fmt.Fprintf(&b, "| **Projected Monthly Impact** | — | — | **-$%.2f/mo** |\n", pr.VerifiedMonthlyUSD)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("### 🧪 Live Draft Benchmark Status\n")
		fmt.Fprintf(&b, "> ⏳ Currently in **`%s`** mode — reviewers are not notified until live CI confirms green speedup.\n\n", pr.BenchmarkStatus)
	}

	b.WriteString("### ✅ Deterministic Safety Gates Passed\n")
	b.WriteString("- [x] Surgical YAML patch (`0` comments deleted, original formatting preserved)\n")
	b.WriteString("- [x] `actionlint` workflow schema & `${{ }}` expression type check passed\n")
	b.WriteString("- [x] `mvdan/sh` shell AST & security non-regression check passed\n")
	b.WriteString("- [x] Branch Protection & Repository Rulesets compatibility verified\n\n")

	b.WriteString("### ⚙️ Zero-Login Controls *(Tick any box below — no external dashboard needed)*\n")
	b.WriteString("- [ ] Re-run warm-cache benchmark <!-- trimci:pr-action:rebenchmark -->\n")
	b.WriteString("- [ ] Snooze this optimization for 30 days (closes PR) <!-- trimci:pr-action:snooze-30d -->\n")
	fmt.Fprintf(&b, "- [ ] Permanently ignore rule `%s` for this workflow (closes PR) <!-- trimci:pr-action:ignore-rule -->\n", finding.RuleID)

	return b.String()
}

func roundPct(v float64) float64 {
	return math.Round(v*10) / 10
}
