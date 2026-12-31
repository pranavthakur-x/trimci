package pricing

import (
	"context"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
)

// RunnerSpec describes resolved hardware & 2026 per-minute USD billing rate for a workflow job.
type RunnerSpec struct {
	CanonicalLabel string
	OS             domain.RunnerOS
	Arch           domain.RunnerArch
	VCPU           int
	RAMGB          int
	IsLargerRunner bool
	IsSelfHosted   bool
	RatePerMinUSD  float64
	RateKnown      bool
}

// ResolveRunnerSpec maps a job's `runs-on` labels to its 2026 GitHub Actions rate (or custom org override).
func ResolveRunnerSpec(ctx context.Context, labels []string, isPrivateRepo bool, customRates map[string]float64) RunnerSpec {
	_, span := obs.StartSpan(ctx, "pricing.ResolveRunnerSpec", slog.Int("label_count", len(labels)))
	defer span.End(nil)

	// 1. Check custom org/repo runner overrides first (e.g. Blacksmith, RunsOn, WarpBuild, K8s ARC).
	for _, raw := range labels {
		trimmed := strings.TrimSpace(raw)
		if rate, ok := lookupCaseInsensitive(customRates, trimmed); ok && rate >= 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) {
			osFam, arch, vcpu := inferHardwareFromLabel(trimmed)
			return RunnerSpec{
				CanonicalLabel: trimmed,
				OS:             osFam,
				Arch:           arch,
				VCPU:           vcpu,
				RAMGB:          vcpu * 4,
				IsSelfHosted:   true,
				RatePerMinUSD:  rate,
				RateKnown:      true,
			}
		}
	}

	// 2. The platform fee does not establish the total cost of a self-hosted fleet.
	for _, raw := range labels {
		if strings.EqualFold(strings.TrimSpace(raw), "self-hosted") {
			_, arch, vcpu := inferMultiLabelHardware(labels)
			return RunnerSpec{
				CanonicalLabel: "self-hosted",
				OS:             domain.OSSelfHosted,
				Arch:           arch,
				VCPU:           vcpu,
				RAMGB:          vcpu * 4,
				IsSelfHosted:   true,
				RatePerMinUSD:  0.0,
			}
		}
	}

	primary := ""
	if len(labels) > 0 && strings.TrimSpace(labels[0]) != "" {
		primary = strings.ToLower(strings.TrimSpace(labels[0]))
	}

	if len(labels) != 1 || !isHostedRunnerLabel(primary) {
		return RunnerSpec{CanonicalLabel: primary}
	}
	spec := lookup2026GitHubCatalog(primary)
	spec.RateKnown = true

	// Public repositories receive standard GitHub-hosted runners for $0/min; larger/GPU runners remain billable.
	if !isPrivateRepo && !spec.IsLargerRunner {
		spec.RatePerMinUSD = 0.0
	}
	return spec
}

// ResolveJobRates refreshes persisted rates from current repository settings. Legacy
// standalone unlabeled positive cost telemetry is retained as an explicit observation.
func ResolveJobRates(ctx context.Context, repo domain.Repository, jobs []domain.WorkflowJob) {
	for i := range jobs {
		j := &jobs[i]
		if len(j.RunnerLabels) == 0 {
			// A legacy rate without labels cannot be verified. A standalone positive
			// cost may instead be an explicitly supplied observation.
			if j.RateKnown {
				if j.RatePerMinUSD > 0 {
					j.EstimatedCostUSD = float64(j.BilledMinutes) * j.RatePerMinUSD
				}
				continue
			}
			j.RateKnown = j.RatePerMinUSD == 0 && j.EstimatedCostUSD > 0
			if !j.RateKnown {
				j.RatePerMinUSD, j.EstimatedCostUSD = 0, 0
			}
			continue
		}
		spec := ResolveRunnerSpec(ctx, j.RunnerLabels, repo.IsPrivate, repo.Config.CustomRunnerRatesPerMin)
		j.RateKnown, j.RatePerMinUSD = spec.RateKnown, spec.RatePerMinUSD
		j.OS, j.Arch, j.VCPUEstimate = spec.OS, spec.Arch, spec.VCPU
		j.EstimatedCostUSD = float64(j.BilledMinutes) * j.RatePerMinUSD
	}
}

// Standard images are named by GitHub. Larger runners have tier labels in
// the catalog separately; arbitrary platform-prefixed names are not enough.
var standardHostedLabels = map[string]bool{
	"ubuntu-slim":   true,
	"ubuntu-latest": true, "ubuntu-20.04": true, "ubuntu-22.04": true, "ubuntu-24.04": true, "ubuntu-26.04": true,
	"ubuntu-latest-arm": true, "ubuntu-20.04-arm": true, "ubuntu-22.04-arm": true, "ubuntu-24.04-arm": true, "ubuntu-26.04-arm": true,
	"windows-latest": true, "windows-2019": true, "windows-2022": true, "windows-2025": true,
	"windows-2025-vs2026": true, "windows-11-arm": true, "windows-11-vs2026-arm": true,
	"macos-latest": true, "macos-13": true, "macos-14": true, "macos-15": true, "macos-26": true,
	"macos-latest-intel": true, "macos-13-intel": true, "macos-14-intel": true, "macos-15-intel": true, "macos-26-intel": true,
	"xcode-27": true,
}

var largerHostedLabels = []*regexp.Regexp{
	regexp.MustCompile(`^ubuntu-(latest|20\.04|22\.04|24\.04|26\.04)(-arm)?(-(4|8|16|32|64)-cores?|-(4|8|16|32|64)core|-gpu)$`),
	regexp.MustCompile(`^windows-(latest|2019|2022|2025)(-(4|8|16|32|64)-cores?|-gpu)$`),
	regexp.MustCompile(`^macos-(latest|13|14|15|26)-(large|xlarge)$`),
}

func isHostedRunnerLabel(label string) bool {
	if standardHostedLabels[label] {
		return true
	}
	for _, pattern := range largerHostedLabels {
		if pattern.MatchString(label) {
			return true
		}
	}
	return false
}

func lookupCaseInsensitive(m map[string]float64, target string) (float64, bool) {
	if len(m) == 0 {
		return 0, false
	}
	if v, ok := m[target]; ok {
		return v, true
	}
	lower := strings.ToLower(target)
	for k, v := range m {
		if strings.ToLower(k) == lower {
			return v, true
		}
	}
	return 0, false
}

// lookup2026GitHubCatalog implements GitHub's Jan 1, 2026 hosted runner pricing schedule.
func lookup2026GitHubCatalog(label string) RunnerSpec {
	isARM := strings.Contains(label, "-arm") || strings.Contains(label, "arm64")
	arch := domain.ArchX64
	if isARM {
		arch = domain.ArchARM64
	}

	// macOS family
	if strings.HasPrefix(label, "macos") || label == "xcode-27" {
		if strings.Contains(label, "xlarge") {
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSMacOS, Arch: domain.ArchARM64, VCPU: 12, RAMGB: 30, IsLargerRunner: true, RatePerMinUSD: 0.102}
		}
		if strings.Contains(label, "large") {
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSMacOS, Arch: domain.ArchX64, VCPU: 12, RAMGB: 30, IsLargerRunner: true, RatePerMinUSD: 0.077}
		}
		arch := domain.ArchARM64
		if strings.HasSuffix(label, "-intel") {
			arch = domain.ArchX64
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSMacOS, Arch: arch, VCPU: 4, RAMGB: 14, IsLargerRunner: false, RatePerMinUSD: 0.062}
	}

	// Windows family
	if strings.HasPrefix(label, "windows") {
		if strings.Contains(label, "gpu") {
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 4, RAMGB: 16, IsLargerRunner: true, RatePerMinUSD: 0.102}
		}
		vcpu := parseCoreTier(label, 2)
		switch vcpu {
		case 64:
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 64, RAMGB: 256, IsLargerRunner: true, RatePerMinUSD: 0.322}
		case 32:
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 32, RAMGB: 128, IsLargerRunner: true, RatePerMinUSD: 0.162}
		case 16:
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 16, RAMGB: 64, IsLargerRunner: true, RatePerMinUSD: 0.082}
		case 8:
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 8, RAMGB: 32, IsLargerRunner: true, RatePerMinUSD: 0.042}
		case 4:
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 4, RAMGB: 16, IsLargerRunner: true, RatePerMinUSD: 0.022}
		default:
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSWindows, Arch: arch, VCPU: 2, RAMGB: 7, IsLargerRunner: false, RatePerMinUSD: 0.010}
		}
	}

	// Linux family (standard, slim, GPU, larger x64 & ARM64)
	if strings.Contains(label, "slim") || strings.Contains(label, "1-core") || strings.Contains(label, "1core") {
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 1, RAMGB: 4, IsLargerRunner: false, RatePerMinUSD: 0.002}
	}
	if strings.Contains(label, "gpu") {
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 4, RAMGB: 16, IsLargerRunner: true, RatePerMinUSD: 0.052}
	}

	vcpu := parseCoreTier(label, 2)
	switch vcpu {
	case 64:
		rate := 0.162
		if isARM {
			rate = 0.098
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 64, RAMGB: 256, IsLargerRunner: true, RatePerMinUSD: rate}
	case 32:
		rate := 0.082
		if isARM {
			rate = 0.050
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 32, RAMGB: 128, IsLargerRunner: true, RatePerMinUSD: rate}
	case 16:
		rate := 0.042
		if isARM {
			rate = 0.026
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 16, RAMGB: 64, IsLargerRunner: true, RatePerMinUSD: rate}
	case 8:
		rate := 0.022
		if isARM {
			rate = 0.014
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 8, RAMGB: 32, IsLargerRunner: true, RatePerMinUSD: rate}
	case 4:
		rate := 0.012
		if isARM {
			rate = 0.008
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 4, RAMGB: 16, IsLargerRunner: true, RatePerMinUSD: rate}
	default:
		rate := 0.006
		if isARM {
			rate = 0.005
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: 2, RAMGB: 7, IsLargerRunner: false, RatePerMinUSD: rate}
	}
}

func parseCoreTier(label string, fallback int) int {
	tiers := []struct {
		tokens []string
		cores  int
	}{
		{[]string{"64-core", "64core", "64vcpu", "-64-"}, 64},
		{[]string{"32-core", "32core", "32vcpu", "-32-"}, 32},
		{[]string{"16-core", "16core", "16vcpu", "-16-"}, 16},
		{[]string{"8-core", "8core", "8vcpu", "-8-"}, 8},
		{[]string{"4-core", "4core", "4vcpu", "-4-"}, 4},
		{[]string{"2-core", "2core", "2vcpu"}, 2},
	}
	for _, t := range tiers {
		for _, tok := range t.tokens {
			if strings.Contains(label, tok) {
				return t.cores
			}
		}
	}
	return fallback
}

func inferHardwareFromLabel(label string) (domain.RunnerOS, domain.RunnerArch, int) {
	lower := strings.ToLower(label)
	var osFam domain.RunnerOS
	if strings.Contains(lower, "linux") || strings.Contains(lower, "ubuntu") {
		osFam = domain.OSLinux
	} else if strings.Contains(lower, "mac") || strings.Contains(lower, "darwin") {
		osFam = domain.OSMacOS
	} else if strings.Contains(lower, "win") {
		osFam = domain.OSWindows
	}
	var arch domain.RunnerArch
	if strings.Contains(lower, "arm") || strings.Contains(lower, "aarch64") {
		arch = domain.ArchARM64
	} else if strings.Contains(lower, "x64") || strings.Contains(lower, "x86") {
		arch = domain.ArchX64
	}
	return osFam, arch, parseCoreTier(lower, 0)
}

func inferMultiLabelHardware(labels []string) (domain.RunnerOS, domain.RunnerArch, int) {
	joined := strings.ToLower(strings.Join(labels, " "))
	return inferHardwareFromLabel(joined)
}

// BilledMinutesFromSeconds implements GitHub Actions' whole-minute per-job billing ceiling.
// Clamps negative or zero values (e.g., skipped jobs or runner clock skew) safely to 0.
func BilledMinutesFromSeconds(durationSeconds int) int {
	if durationSeconds <= 0 {
		return 0
	}
	return (durationSeconds + 59) / 60
}

// SafeDurationSeconds computes (completed - started) in seconds, clamping runner clock skew (<0) to 0.
func SafeDurationSeconds(startedAt, completedAt time.Time) int {
	if startedAt.IsZero() || completedAt.IsZero() || !completedAt.After(startedAt) {
		return 0
	}
	return int(completedAt.Sub(startedAt).Round(time.Second).Seconds())
}

// StepReductionSavings summarizes exact counterfactual savings across an observed set of jobs.
type StepReductionSavings struct {
	SampledJobs          int
	TotalBilledMinsSaved int
	TotalCostSavedUSD    float64
	AvgLatencySavedSec   int
	MonthlyMinsSaved     int
	MonthlySavingsUSD    float64
}

// SimulateStepReduction replays exact whole-minute `ceil((duration - delta)/60)` rounding across
// every observed job so minor sub-minute reductions that fail to cross a minute boundary are never over-promised.
func SimulateStepReduction(ctx context.Context, jobs []domain.WorkflowJob, stepReductionSeconds int, observationDays int) StepReductionSavings {
	_, span := obs.StartSpan(ctx, "pricing.SimulateStepReduction",
		slog.Int("jobs", len(jobs)),
		slog.Int("reduction_sec", stepReductionSeconds),
	)
	defer span.End(nil)

	if len(jobs) == 0 || stepReductionSeconds <= 0 {
		return StepReductionSavings{}
	}
	if observationDays <= 0 {
		observationDays = 14
	}

	var minsSaved int
	var usdSaved float64
	var latencyTotal int
	var validCount int

	for _, job := range jobs {
		if job.DurationSeconds <= 0 {
			continue
		}
		validCount++
		oldBilled := BilledMinutesFromSeconds(job.DurationSeconds)
		// Every active job still takes at least 5 seconds of runner setup/teardown.
		newDur := job.DurationSeconds - stepReductionSeconds
		if newDur < 5 {
			newDur = 5
		}
		newBilled := BilledMinutesFromSeconds(newDur)
		deltaMins := oldBilled - newBilled
		if deltaMins > 0 {
			minsSaved += deltaMins
			usdSaved += float64(deltaMins) * job.RatePerMinUSD
		}
		latencyTotal += (job.DurationSeconds - newDur)
	}

	if validCount == 0 {
		return StepReductionSavings{}
	}

	scale := 30.0 / float64(observationDays)
	monthlyMins := int(math.Round(float64(minsSaved) * scale))
	monthlyUSD := roundCents(usdSaved * scale)

	return StepReductionSavings{
		SampledJobs:          validCount,
		TotalBilledMinsSaved: minsSaved,
		TotalCostSavedUSD:    roundCents(usdSaved),
		AvgLatencySavedSec:   latencyTotal / validCount,
		MonthlyMinsSaved:     monthlyMins,
		MonthlySavingsUSD:    monthlyUSD,
	}
}

func roundCents(v float64) float64 {
	return math.Round(v*100) / 100
}
