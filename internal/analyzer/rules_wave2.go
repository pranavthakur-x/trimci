package analyzer

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/rhysd/actionlint"

	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

// ============================================================================
// Rule 7: MISSING_JOB_TIMEOUT
// ============================================================================

type missingJobTimeoutRule struct{}

func (r *missingJobTimeoutRule) ID() domain.RuleID { return domain.RuleMissingJobTimeout }

func (r *missingJobTimeoutRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	var out []domain.Finding

	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || job.WorkflowCall != nil || job.TimeoutMinutes != nil {
			continue
		}

		jobTelemetry := filterJobsByName(in.Jobs, jobID, job)
		var healthy []domain.WorkflowJob
		for _, j := range jobTelemetry {
			if j.Conclusion == "success" {
				healthy = append(healthy, j)
			}
		}
		p99Sec := percentileDurationSec(healthy, 99)
		p50Sec := percentileDurationSec(jobTelemetry, 50)

		recTimeout := 20
		if p99Sec > 0 {
			recTimeout = maxInt(15, pricing.BilledMinutesFromSeconds(p99Sec)*2)
		}
		if recTimeout >= 360 {
			continue
		}
		hasHungOutlier := false
		var wastedHungMins int
		var wastedHungUSD float64
		for _, j := range jobTelemetry {
			if (p50Sec > 0 && j.DurationSeconds > p50Sec*4 && j.DurationSeconds > 1200) || j.DurationSeconds >= 3600 {
				hasHungOutlier = true
				safeCapMins := recTimeout
				if delta := j.BilledMinutes - safeCapMins; delta > 0 {
					wastedHungMins += delta
					wastedHungUSD += float64(delta) * j.RatePerMinUSD
				}
			}
		}

		var monthlyUSD float64
		var monthlyMins int
		confidence := domain.ConfidenceMedium
		if hasHungOutlier {
			confidence = domain.ConfidenceHigh
			scale := 30.0 / float64(in.ObservationDays)
			monthlyMins = int(math.Round(float64(wastedHungMins) * scale))
			monthlyUSD = roundUSD(wastedHungUSD * scale)
		} else if len(jobTelemetry) != 0 {
			continue // No hung outliers observed in healthy telemetry -> zero PR spam!
		} else if job.Environment != nil || workflowHasStatefulDeploy(pw) || isReleaseOrAuditWorkflow(in.Workflow.Path, pw) {
			continue // Never impose an arbitrary static timeout on stateful deploy/release jobs without telemetry!
		}

		out = append(out, domain.Finding{
			JobID:                jobID,
			Confidence:           confidence,
			EstMonthlySavingsUSD: monthlyUSD,
			EstMonthlyMinsSaved:  monthlyMins,
			Title:                fmt.Sprintf("Set `timeout-minutes: %d` on job `%s` (prevents 360m hung runner drain)", recTimeout, jobID),
			Rationale:            fmt.Sprintf("Without `timeout-minutes`, a deadlocked test or DB connection burns up to 360 minutes per job. Check that %d minutes covers your slowest successful runs.", recTimeout),
			Evidence: domain.Evidence{
				ObservationDays:    in.ObservationDays,
				SampledRunsCount:   len(jobTelemetry),
				BaselineP50Seconds: p50Sec,
				Summary:            fmt.Sprintf("Job `%s` lacks `timeout-minutes` (default 360m).", jobID),
			},
			Patch: domain.PatchSpec{
				RuleID:                domain.RuleMissingJobTimeout,
				TargetJobID:           jobID,
				RecommendedTimeoutMin: recTimeout,
			},
		})
	}
	return out, nil
}

// ============================================================================
// Rule 8: ARTIFACT_RETENTION_BLOAT
// ============================================================================

type artifactRetentionBloatRule struct{}

func (r *artifactRetentionBloatRule) ID() domain.RuleID { return domain.RuleArtifactRetentionBloat }

func (r *artifactRetentionBloatRule) Detect(_ context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	if isReleaseOrAuditWorkflow(in.Workflow.Path, pw) {
		return nil, nil
	}

	var out []domain.Finding
	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil {
			continue
		}
		for stepIdx, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			act, ok := step.Exec.(*actionlint.ExecAction)
			if !ok || act.Uses == nil || !strings.HasPrefix(strings.ToLower(act.Uses.Value), "actions/upload-artifact@") {
				continue
			}
			if ret, exists := act.Inputs["retention-days"]; exists && ret != nil && ret.Value != nil && strings.TrimSpace(ret.Value.Value) != "" {
				continue
			}

			out = append(out, domain.Finding{
				JobID:                jobID,
				Confidence:           domain.ConfidenceMedium,
				EstMonthlySavingsUSD: 0, // Storage savings require actual artifact sizes and plan allowances.
				EstMonthlyMinsSaved:  0,
				Title:                fmt.Sprintf("Cap PR artifact `retention-days: 7` in job `%s`", jobID),
				Rationale:            "`actions/upload-artifact` defaults to 90 days of billed storage accumulation. Ephemeral PR/test artifacts rarely need retention past 7 days.",
				Evidence: domain.Evidence{
					ObservationDays: in.ObservationDays,
					Summary:         fmt.Sprintf("`actions/upload-artifact` in job `%s` omits `retention-days` (90-day default).", jobID),
				},
				Patch: domain.PatchSpec{
					RuleID:               domain.RuleArtifactRetentionBloat,
					TargetJobID:          jobID,
					TargetStepIndex:      stepIdx,
					RecommendedRetention: 7,
				},
			})
		}
	}
	return out, nil
}

// ============================================================================
// Rule 9: MICRO_JOB_ROUNDING_TAX
// ============================================================================

type microJobRoundingTaxRule struct{}

func (r *microJobRoundingTaxRule) ID() domain.RuleID { return domain.RuleMicroJobRoundingTax }

func (r *microJobRoundingTaxRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	if pw.HasAnchorsOrAliases || len(in.Jobs) == 0 {
		return nil, nil
	}

	var candidates []string
	var targetRunner string
	var totalRoundingTaxMins int
	var totalRoundingTaxUSD float64

	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || job.WorkflowCall != nil || job.Strategy != nil || job.Container != nil || len(job.Needs) > 0 {
			continue
		}
		// Never merge a job that is individually listed as a Required Status Check!
		if in.Repo.Governance.IsCheckRequired(jobID) || (job.Name != nil && in.Repo.Governance.IsCheckRequired(job.Name.Value)) {
			continue
		}
		labels, ok := jobStaticLabels(job)
		if !ok || len(labels) != 1 {
			continue
		}
		jt := filterJobsByName(in.Jobs, jobID, job)
		p50 := percentileDurationSec(jt, 50)
		if len(jt) >= 3 && p50 > 0 && p50 <= 35 {
			if targetRunner == "" || strings.EqualFold(targetRunner, labels[0]) {
				targetRunner = labels[0]
				candidates = append(candidates, jobID)
				for _, execJob := range jt {
					totalRoundingTaxMins += execJob.BilledMinutes
					totalRoundingTaxUSD += execJob.EstimatedCostUSD
				}
			}
		}
	}

	if len(candidates) < 3 {
		return nil, nil
	}

	// Merging N ~20s jobs into 1 job drops N billed minutes -> ~1-2 billed minutes (~65% reduction).
	scale := 30.0 / float64(in.ObservationDays)
	savedMins := int(math.Round(float64(totalRoundingTaxMins) * 0.65 * scale))
	savedUSD := roundUSD(totalRoundingTaxUSD * 0.65 * scale)
	_ = ctx

	return []domain.Finding{{
		JobID:                candidates[0],
		Confidence:           domain.ConfidenceHigh,
		EstMonthlySavingsUSD: savedUSD,
		EstMonthlyMinsSaved:  savedMins,
		Title:                fmt.Sprintf("Consolidate %d sub-35s micro-jobs to eliminate whole-minute rounding tax", len(candidates)),
		Rationale:            fmt.Sprintf("GitHub rounds every job up to 1 full minute (`ceil(sec/60)`). Jobs `%s` each finish in <35s on `%s`, paying %dx whole-minute rounding and duplicate checkout overhead.", strings.Join(candidates, "`, `"), targetRunner, len(candidates)),
		Evidence: domain.Evidence{
			ObservationDays:  in.ObservationDays,
			SampledRunsCount: len(in.Runs),
			Summary:          fmt.Sprintf("%d independent micro-jobs (<35s P50) billed at 1 full minute each.", len(candidates)),
		},
		Patch: domain.PatchSpec{
			RuleID:             domain.RuleMicroJobRoundingTax,
			TargetJobID:        candidates[0],
			MergeCandidateJobs: candidates,
		},
	}}, nil
}

// ============================================================================
// Rule 10: MACOS_WINDOWS_OVERKILL (10x Cost Multiplier Detection!)
// ============================================================================

type macOSWindowsOverkillRule struct{}

func (r *macOSWindowsOverkillRule) ID() domain.RuleID { return domain.RuleMacOSWindowsOverkill }

func (r *macOSWindowsOverkillRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	var out []domain.Finding

	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || job.WorkflowCall != nil {
			continue
		}
		// Skip OS compatibility matrix jobs (`matrix.os`).
		if job.Strategy != nil && job.Strategy.Matrix != nil {
			if _, hasOSAxis := job.Strategy.Matrix.Rows["os"]; hasOSAxis {
				continue
			}
		}
		labels, ok := jobStaticLabels(job) // Edge Case #11: dynamic ${{ }} skipped automatically!
		if !ok {
			continue
		}

		curSpec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		if curSpec.OS != domain.OSMacOS && curSpec.OS != domain.OSWindows {
			continue
		}
		if jobUsesPlatformSpecificToolchain(pw, jobID, job) {
			continue
		}

		linuxSpec := pricing.ResolveRunnerSpec(ctx, []string{"ubuntu-latest"}, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		if !curSpec.RateKnown || !linuxSpec.RateKnown || curSpec.RatePerMinUSD <= linuxSpec.RatePerMinUSD {
			continue
		}

		jt := filterJobsByName(in.Jobs, jobID, job)
		var monthlyUSD float64
		if len(jt) > 0 {
			var billedMins int
			for _, execJob := range jt {
				billedMins += execJob.BilledMinutes
			}
			scale := 30.0 / float64(in.ObservationDays)
			monthlyBilled := float64(billedMins) * scale
			monthlyUSD = roundUSD(monthlyBilled * (curSpec.RatePerMinUSD - linuxSpec.RatePerMinUSD))

		}

		out = append(out, domain.Finding{
			JobID:                jobID,
			Confidence:           domain.ConfidenceHigh,
			EstMonthlySavingsUSD: monthlyUSD,
			EstMonthlyMinsSaved:  0,
			Title:                fmt.Sprintf("Move OS-agnostic job `%s` from `%s` ($%.3f/m) to `ubuntu-latest` ($%.3f/m)", jobID, labels[0], curSpec.RatePerMinUSD, linuxSpec.RatePerMinUSD),
			Rationale:            fmt.Sprintf("No platform-specific tools were recognized in job `%s` on `%s`. Check native dependencies and required OS coverage before switching.", jobID, labels[0]),
			Evidence: domain.Evidence{
				ObservationDays:  in.ObservationDays,
				SampledRunsCount: len(jt),
				Summary:          fmt.Sprintf("Zero macOS/Windows-specific binaries detected in job `%s` running on `%s`.", jobID, labels[0]),
			},
			Patch: domain.PatchSpec{
				RuleID:            domain.RuleMacOSWindowsOverkill,
				TargetJobID:       jobID,
				CurrentRunner:     labels[0],
				RecommendedRunner: "ubuntu-latest",
			},
		})
	}
	return out, nil
}

var platformSpecificTokens = []string{
	"xcodebuild", "xcrun", "xcpretty", "simctl", "swift", "pod", "cocoapods", "fastlane", "brew",
	"codesign", "productbuild", "pkgbuild", "notarytool", "altool", "hdiutil", "dmgbuild", "electron-builder", "tauri",
	"msbuild", "signtool", "powershell", "pwsh", "choco", "winget", "scoop", "nuget", "candle", "iscc",
}

func jobUsesPlatformSpecificToolchain(pw *astutil.ParsedWorkflow, jobID string, job *actionlint.Job) bool {
	for _, step := range job.Steps {
		if step == nil || step.Exec == nil {
			continue
		}
		switch ex := step.Exec.(type) {
		case *actionlint.ExecAction:
			if ex.Uses != nil {
				u := strings.ToLower(ex.Uses.Value)
				if strings.Contains(u, "xcode") || strings.Contains(u, "macos") ||
					strings.Contains(u, "apple-") || strings.Contains(u, "swift") ||
					strings.Contains(u, "msbuild") || strings.Contains(u, "msvc") ||
					strings.Contains(u, "visualstudio") || strings.Contains(u, "windows") {
					return true
				}
			}
		case *actionlint.ExecRun:
			if ex.Shell != nil {
				sh := strings.ToLower(ex.Shell.Value)
				if sh == "pwsh" || sh == "powershell" || sh == "cmd" {
					return true
				}
			}
		}
	}
	for _, stepCmds := range pw.JobShellCommands[jobID] {
		for _, c := range stepCmds {
			low := strings.ToLower(c.Name)
			for _, tok := range platformSpecificTokens {
				if low == strings.TrimSpace(tok) {
					return true
				}
			}
			joinedArgs := strings.ToLower(strings.Join(c.Args, " "))
			if strings.Contains(joinedArgs, ".dmg") || strings.Contains(joinedArgs, ".ipa") ||
				strings.Contains(joinedArgs, ".xcworkspace") || strings.Contains(joinedArgs, ".xcodeproj") ||
				strings.Contains(joinedArgs, ".exe") || strings.Contains(joinedArgs, ".msi") ||
				strings.Contains(joinedArgs, ".sln") || strings.Contains(joinedArgs, "build ios") ||
				strings.Contains(joinedArgs, "build macos") {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// Rule 11: ARM64_RUNNER_ARBITRAGE (~35-40% Savings on Larger Linux x64 Runners)
// ============================================================================

type arm64RunnerArbitrageRule struct{}

func (r *arm64RunnerArbitrageRule) ID() domain.RuleID { return domain.RuleARM64RunnerArbitrage }

func (r *arm64RunnerArbitrageRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	var out []domain.Finding

	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || job.WorkflowCall != nil || job.Container != nil {
			continue
		}
		labels, ok := jobStaticLabels(job)
		if !ok || len(labels) != 1 {
			continue
		}
		curSpec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		if curSpec.OS != domain.OSLinux || curSpec.Arch != domain.ArchX64 || !curSpec.IsLargerRunner || curSpec.IsSelfHosted {
			continue
		}
		if strings.Contains(strings.ToLower(labels[0]), "gpu") || jobHasX86SpecificDependency(pw, jobID, job) {
			continue
		}

		armLabel := fmt.Sprintf("ubuntu-24.04-arm-%d-cores", curSpec.VCPU)
		armSpec := pricing.ResolveRunnerSpec(ctx, []string{armLabel}, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		if !curSpec.RateKnown || !armSpec.RateKnown || armSpec.RatePerMinUSD >= curSpec.RatePerMinUSD {
			continue
		}

		jt := filterJobsByName(in.Jobs, jobID, job)
		var monthlyBilled float64
		confidence := domain.ConfidenceMedium
		if len(jt) > 0 {
			var billed int
			for _, j := range jt {
				billed += j.BilledMinutes
			}
			monthlyBilled = float64(billed) * (30.0 / float64(in.ObservationDays))
			confidence = domain.ConfidenceHigh
		}
		monthlyUSD := roundUSD(monthlyBilled * (curSpec.RatePerMinUSD - armSpec.RatePerMinUSD))

		out = append(out, domain.Finding{
			JobID:                jobID,
			Confidence:           confidence,
			EstMonthlySavingsUSD: monthlyUSD,
			Title:                fmt.Sprintf("Switch larger x64 runner `%s` to ARM64 `%s` (-35%% per-min rate)", labels[0], armLabel),
			Rationale:            fmt.Sprintf("Job `%s` executes managed-runtime workloads on `%s` ($%.3f/m). ARM64 `%s` ($%.3f/m) cuts compute rate by ~35%% and is live-verified on the silent Draft PR before review.", jobID, labels[0], curSpec.RatePerMinUSD, armLabel, armSpec.RatePerMinUSD),
			Evidence: domain.Evidence{
				ObservationDays:  in.ObservationDays,
				SampledRunsCount: len(jt),
				Summary:          fmt.Sprintf("Pure managed-runtime steps on %d-core x64 runner `%s`.", curSpec.VCPU, labels[0]),
			},
			Patch: domain.PatchSpec{
				RuleID:            domain.RuleARM64RunnerArbitrage,
				TargetJobID:       jobID,
				CurrentRunner:     labels[0],
				RecommendedRunner: armLabel,
			},
		})
	}
	return out, nil
}

func jobHasX86SpecificDependency(pw *astutil.ParsedWorkflow, jobID string, job *actionlint.Job) bool {
	for _, step := range job.Steps {
		if step != nil && step.Exec != nil {
			if act, ok := step.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
				u := strings.ToLower(act.Uses.Value)
				if strings.Contains(u, "docker/build-push-action") || strings.Contains(u, "qemu") ||
					strings.Contains(u, "playwright") || strings.Contains(u, "cypress") ||
					strings.Contains(u, "android") {
					return true
				}
			}
		}
	}
	for _, cmds := range pw.JobShellCommands[jobID] {
		for _, c := range cmds {
			joined := strings.ToLower(c.Name + " " + strings.Join(c.Args, " "))
			if strings.Contains(joined, "amd64") || strings.Contains(joined, "x86_64") ||
				strings.Contains(joined, "wine") || strings.Contains(joined, "playwright") ||
				strings.Contains(joined, "cypress") || strings.Contains(joined, "puppeteer") ||
				strings.Contains(joined, "selenium") || strings.Contains(joined, "kvm") {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// Rule 12: OVERSIZED_RUNNER_RIGHTSIZE (Tier-1 Heuristic + Tier-2 Probe Metrics!)
// ============================================================================

type oversizedRunnerRightsizeRule struct{}

func (r *oversizedRunnerRightsizeRule) ID() domain.RuleID { return domain.RuleOversizedRunnerRightsize }

func (r *oversizedRunnerRightsizeRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	var out []domain.Finding

	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || job.WorkflowCall != nil {
			continue
		}
		labels, ok := jobStaticLabels(job)
		if !ok || len(labels) != 1 {
			continue
		}
		curSpec := pricing.ResolveRunnerSpec(ctx, labels, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		if curSpec.VCPU < 8 || curSpec.OS != domain.OSLinux {
			continue
		}

		jt := filterJobsByName(in.Jobs, jobID, job)
		p50 := percentileDurationSec(jt, 50)

		// Check Tier-2 empirical probe metrics first!
		var probeCount int
		var maxP95CPU float64
		var maxPeakRAMMB int
		for _, j := range jt {
			if j.Probe != nil {
				probeCount++
				if j.Probe.P95CPUPct > maxP95CPU {
					maxP95CPU = j.Probe.P95CPUPct
				}
				if j.Probe.PeakRAMMB > maxPeakRAMMB {
					maxPeakRAMMB = j.Probe.PeakRAMMB
				}
			}
		}

		smallerCores := curSpec.VCPU / 2
		smallerRAMMB := smallerCores * 4 * 1024

		tier2Underutilized := probeCount >= 3 && maxP95CPU < 30.0 && maxPeakRAMMB < int(float64(smallerRAMMB)*0.45)
		tier1SubMinuteWaste := len(jt) >= 3 && p50 > 0 && p50 < 50
		tier1SingleThread := isPureSingleThreadLintJob(pw, jobID)

		if !tier2Underutilized && !tier1SubMinuteWaste && !tier1SingleThread {
			continue
		}

		newLabel := fmt.Sprintf("ubuntu-latest-%d-cores", smallerCores)
		if curSpec.Arch == domain.ArchARM64 {
			newLabel = fmt.Sprintf("ubuntu-24.04-arm-%d-cores", smallerCores)
		}
		newSpec := pricing.ResolveRunnerSpec(ctx, []string{newLabel}, in.Repo.IsPrivate, in.Repo.Config.CustomRunnerRatesPerMin)
		if !curSpec.RateKnown || !newSpec.RateKnown || newSpec.RatePerMinUSD >= curSpec.RatePerMinUSD {
			continue
		}

		var monthlyBilled float64
		if len(jt) > 0 {
			var billed int
			for _, j := range jt {
				billed += j.BilledMinutes
			}
			monthlyBilled = float64(billed) * (30.0 / float64(in.ObservationDays))
		}
		monthlyUSD := roundUSD(monthlyBilled * (curSpec.RatePerMinUSD - newSpec.RatePerMinUSD))

		summary := fmt.Sprintf("Job `%s` runs on %d-core runner `%s`.", jobID, curSpec.VCPU, labels[0])
		if tier2Underutilized {
			summary = fmt.Sprintf("Empirical probe verified P95 CPU %.1f%% and Peak RAM %d MB across %d runs on %d-core runner.", maxP95CPU, maxPeakRAMMB, probeCount, curSpec.VCPU)
		} else if tier1SubMinuteWaste {
			summary = fmt.Sprintf("Job P50 duration is %ds (<50s), paying whole-minute rounding tax at %d-core pricing.", p50, curSpec.VCPU)
		}

		out = append(out, domain.Finding{
			JobID:                jobID,
			Confidence:           domain.ConfidenceHigh,
			EstMonthlySavingsUSD: monthlyUSD,
			Title:                fmt.Sprintf("Right-size oversized %d-core runner to `%s` in job `%s`", curSpec.VCPU, newLabel, jobID),
			Rationale:            summary,
			Evidence: domain.Evidence{
				ObservationDays:    in.ObservationDays,
				SampledRunsCount:   len(jt),
				BaselineP50Seconds: p50,
				Summary:            summary,
			},
			Patch: domain.PatchSpec{
				RuleID:            domain.RuleOversizedRunnerRightsize,
				TargetJobID:       jobID,
				CurrentRunner:     labels[0],
				RecommendedRunner: newLabel,
			},
		})
	}
	return out, nil
}

func isPureSingleThreadLintJob(pw *astutil.ParsedWorkflow, jobID string) bool {
	stepCmds := pw.JobShellCommands[jobID]
	var sawCmd bool
	for _, cmds := range stepCmds {
		for _, c := range cmds {
			sawCmd = true
			joined := strings.ToLower(c.Name + " " + strings.Join(c.Args, " "))
			if strings.Contains(joined, "eslint") || strings.Contains(joined, "prettier") || strings.Contains(joined, "npm ci") {
				continue
			}
			return false
		}
	}
	return sawCmd
}

// ============================================================================
// Rule 13: SHALLOW_CHECKOUT_OPTIMIZATION
// ============================================================================

type shallowCheckoutOptRule struct{}

func (r *shallowCheckoutOptRule) ID() domain.RuleID { return domain.RuleShallowCheckoutOpt }

func (r *shallowCheckoutOptRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	if isReleaseOrAuditWorkflow(in.Workflow.Path, pw) {
		return nil, nil
	}

	var out []domain.Finding
	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || jobUsesGitHistory(pw, jobID, job) {
			continue
		}
		for stepIdx, step := range job.Steps {
			if step == nil || step.Exec == nil {
				continue
			}
			act, ok := step.Exec.(*actionlint.ExecAction)
			if !ok || act.Uses == nil || !strings.HasPrefix(strings.ToLower(act.Uses.Value), "actions/checkout@") {
				continue
			}
			fd, exists := act.Inputs["fetch-depth"]
			if !exists || fd == nil || fd.Value == nil || strings.TrimSpace(fd.Value.Value) != "0" {
				continue
			}

			jt := filterJobsByName(in.Jobs, jobID, job)
			if len(jt) > 0 {
				sim := pricing.SimulateStepReduction(ctx, jt, 45, in.ObservationDays)
				if sim.MonthlyMinsSaved == 0 && in.Repo.IsPrivate {
					continue
				}
				out = append(out, domain.Finding{
					JobID:                jobID,
					Confidence:           domain.ConfidenceHigh,
					EstMonthlySavingsUSD: sim.MonthlySavingsUSD,
					EstMonthlyMinsSaved:  sim.MonthlyMinsSaved,
					EstPRLatencySavedSec: 45,
					Title:                fmt.Sprintf("Use shallow checkout (`fetch-depth: 1`) in job `%s`", jobID),
					Rationale:            "`fetch-depth: 0` clones full repository git history even though zero steps in this job inspect git history or diffs.",
					Evidence: domain.Evidence{
						ObservationDays:  in.ObservationDays,
						SampledRunsCount: len(jt),
						Summary:          "Unnecessary `fetch-depth: 0` full git clone with zero git-history consumers.",
					},
					Patch: domain.PatchSpec{
						RuleID:          domain.RuleShallowCheckoutOpt,
						TargetJobID:     jobID,
						TargetStepIndex: stepIdx,
					},
				})
			}
		}
	}
	return out, nil
}

func jobUsesGitHistory(pw *astutil.ParsedWorkflow, jobID string, job *actionlint.Job) bool {
	for _, step := range job.Steps {
		if step != nil && step.Exec != nil {
			if act, ok := step.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
				u := strings.ToLower(act.Uses.Value)
				if strings.Contains(u, "sonar") || strings.Contains(u, "codeql") ||
					strings.Contains(u, "goreleaser") || strings.Contains(u, "semantic-release") ||
					strings.Contains(u, "gitleaks") || strings.Contains(u, "trufflehog") ||
					strings.Contains(u, "changesets") || strings.Contains(u, "release-please") ||
					strings.Contains(u, "changed-files") || strings.Contains(u, "paths-filter") ||
					strings.Contains(u, "codecov") || strings.Contains(u, "coveralls") {
					return true
				}
			}
		}
	}
	for _, cmds := range pw.JobShellCommands[jobID] {
		for _, c := range cmds {
			joined := strings.ToLower(c.Name + " " + strings.Join(c.Args, " "))
			if strings.Contains(joined, "git log") || strings.Contains(joined, "git diff") ||
				strings.Contains(joined, "git describe") || strings.Contains(joined, "git rev-list") ||
				strings.Contains(joined, "git blame") || strings.Contains(joined, "git shortlog") ||
				strings.Contains(joined, "git merge-base") ||
				strings.Contains(joined, "changedsince") || strings.Contains(joined, "affected") ||
				strings.Contains(joined, "changesets") || strings.Contains(joined, "changeset") ||
				strings.Contains(joined, "standard-version") || strings.Contains(joined, "lerna") ||
				strings.Contains(joined, "turbo") {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// Rule 14: CRITICAL_PATH_PARALLEL_SHARD (DAG Serialization & Slow Test Suite)
// ============================================================================

type criticalPathParallelShardRule struct{}

func (r *criticalPathParallelShardRule) ID() domain.RuleID {
	return domain.RuleCriticalPathParallelShard
}

func (r *criticalPathParallelShardRule) Detect(_ context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	var out []domain.Finding

	// 14a: Cost-neutral DAG parallelization (removing artificial `needs: [lint]` before `test` when `lint` emits 0 outputs/artifacts!)
	for _, jobID := range sortedJobIDs(pw.Workflow) {
		job := pw.Workflow.Jobs[jobID]
		if job == nil || len(job.Needs) != 1 || job.Environment != nil {
			continue
		}
		if strings.Contains(strings.ToLower(jobID), "deploy") || strings.Contains(strings.ToLower(jobID), "release") {
			continue
		}
		upstreamID := strings.ToLower(job.Needs[0].Value)
		upstreamJob := pw.Workflow.Jobs[upstreamID]
		if upstreamJob == nil || len(upstreamJob.Outputs) > 0 || jobUploadsArtifacts(upstreamJob) || jobDownloadsArtifacts(job) {
			continue
		}
		if !strings.Contains(upstreamID, "lint") && !strings.Contains(upstreamID, "format") && !strings.Contains(upstreamID, "style") {
			continue
		}

		upTelemetry := filterJobsByName(in.Jobs, upstreamID, upstreamJob)
		savedLatency := percentileDurationSec(upTelemetry, 50)

		// Only surface when repo objective is balanced/speed-first (since raw billed minutes stay equal).
		if in.Repo.Config.Objective == domain.ObjectiveCostFirst && !in.IncludeBelowFloor {
			continue
		}

		out = append(out, domain.Finding{
			JobID:                jobID,
			Confidence:           domain.ConfidenceHigh,
			EstMonthlySavingsUSD: 0,
			EstMonthlyMinsSaved:  0,
			EstPRLatencySavedSec: savedLatency,
			Title:                fmt.Sprintf("Check whether `%s` can run in parallel with `%s`", jobID, upstreamID),
			Rationale:            fmt.Sprintf("Job `%s` waits for `%s` via `needs:`, even though `%s` produces zero outputs or build artifacts.", jobID, upstreamID, upstreamID),
			Evidence: domain.Evidence{
				ObservationDays:    in.ObservationDays,
				SampledRunsCount:   len(upTelemetry),
				BaselineP50Seconds: savedLatency,
				Summary:            fmt.Sprintf("Check whether `needs: [%s]` is a required gate before removing it.", upstreamID),
			},
			Patch: domain.PatchSpec{
				RuleID:          domain.RuleCriticalPathParallelShard,
				TargetJobID:     jobID,
				RemoveNeedsEdge: upstreamID,
			},
		})
	}
	return out, nil
}

func jobUploadsArtifacts(job *actionlint.Job) bool {
	for _, s := range job.Steps {
		if s != nil && s.Exec != nil {
			if act, ok := s.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
				if strings.Contains(strings.ToLower(act.Uses.Value), "upload-artifact") ||
					strings.Contains(strings.ToLower(act.Uses.Value), "cache/save") {
					return true
				}
			}
		}
	}
	return false
}

func jobDownloadsArtifacts(job *actionlint.Job) bool {
	for _, s := range job.Steps {
		if s != nil && s.Exec != nil {
			if act, ok := s.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
				if strings.Contains(strings.ToLower(act.Uses.Value), "download-artifact") {
					return true
				}
			}
		}
	}
	return false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
