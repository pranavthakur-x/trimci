package pricing

import (
	"context"
	"log/slog"
	"math"
	"sort"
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
}

// ResolveRunnerSpec maps a job's `runs-on` labels to its 2026 GitHub Actions rate (or custom org override).
func ResolveRunnerSpec(ctx context.Context, labels []string, isPrivateRepo bool, customRates map[string]float64) RunnerSpec {
	_, span := obs.StartSpan(ctx, "pricing.ResolveRunnerSpec", slog.Int("label_count", len(labels)))
	defer span.End(nil)

	// 1. Check custom org/repo runner overrides first (e.g. Blacksmith, RunsOn, WarpBuild, K8s ARC).
	for _, raw := range labels {
		trimmed := strings.TrimSpace(raw)
		if rate, ok := lookupCaseInsensitive(customRates, trimmed); ok {
			osFam, arch, vcpu := inferHardwareFromLabel(trimmed)
			return RunnerSpec{
				CanonicalLabel: trimmed,
				OS:             osFam,
				Arch:           arch,
				VCPU:           vcpu,
				RAMGB:          vcpu * 4,
				IsSelfHosted:   true,
				RatePerMinUSD:  rate,
			}
		}
	}

	// 2. Self-hosted fleet check (`self-hosted` label has $0 GitHub platform fee in 2026).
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

	primary := "ubuntu-latest"
	if len(labels) > 0 && strings.TrimSpace(labels[0]) != "" {
		primary = strings.ToLower(strings.TrimSpace(labels[0]))
	}

	spec := lookup2026GitHubCatalog(primary)

	// Public repositories receive standard GitHub-hosted runners for $0/min; larger/GPU runners remain billable.
	if !isPrivateRepo && !spec.IsLargerRunner {
		spec.RatePerMinUSD = 0.0
	}
	return spec
}

const osFamPlaceholder = ""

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
	if strings.HasPrefix(label, "macos") {
		if strings.Contains(label, "xlarge") {
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSMacOS, Arch: domain.ArchARM64, VCPU: 12, RAMGB: 30, IsLargerRunner: true, RatePerMinUSD: 0.102}
		}
		if strings.Contains(label, "large") {
			return RunnerSpec{CanonicalLabel: label, OS: domain.OSMacOS, Arch: domain.ArchX64, VCPU: 12, RAMGB: 30, IsLargerRunner: true, RatePerMinUSD: 0.077}
		}
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSMacOS, Arch: domain.ArchARM64, VCPU: 4, RAMGB: 14, IsLargerRunner: false, RatePerMinUSD: 0.062}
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

	// Third-party managed defaults when user hasn't configured customRunnerRatesPerMin yet.
	if strings.HasPrefix(label, "blacksmith") || strings.HasPrefix(label, "warpbuild") {
		vcpu := parseCoreTier(label, 4)
		rate := 0.004 * float64(vcpu/2)
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: vcpu, RAMGB: vcpu * 4, IsSelfHosted: true, RatePerMinUSD: rate}
	}
	if strings.HasPrefix(label, "runs-on") {
		vcpu := parseCoreTier(label, 4)
		rate := 0.0018 * float64(vcpu/2)
		return RunnerSpec{CanonicalLabel: label, OS: domain.OSLinux, Arch: arch, VCPU: vcpu, RAMGB: vcpu * 4, IsSelfHosted: true, RatePerMinUSD: rate}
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
	osFam := domain.OSLinux
	if strings.Contains(lower, "mac") || strings.Contains(lower, "darwin") {
		osFam = domain.OSMacOS
	} else if strings.Contains(lower, "win") {
		osFam = domain.OSWindows
	}
	arch := domain.ArchX64
	if strings.Contains(lower, "arm") || strings.Contains(lower, "aarch64") {
		arch = domain.ArchARM64
	}
	return osFam, arch, parseCoreTier(lower, 2)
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

// ConcurrencyReplayResult holds deterministic historical savings from cancelling superseded PR runs.
type ConcurrencyReplayResult struct {
	SupersededRunsCount int
	EvidenceRunIDs      []int64
	MonthlyMinsSaved    int
	MonthlySavingsUSD   float64
}

// SimulateConcurrencyCancellation performs an exact interval-overlap replay across historical workflow runs.
// Safely excludes defaultBranch pushes, merge_group queue batches, release tags, and schedule runs.
func SimulateConcurrencyCancellation(
	ctx context.Context,
	runs []domain.WorkflowRun,
	jobsByRun map[int64][]domain.WorkflowJob,
	defaultBranch string,
	observationDays int,
) ConcurrencyReplayResult {
	_, span := obs.StartSpan(ctx, "pricing.SimulateConcurrencyCancellation", slog.Int("runs", len(runs)))
	defer span.End(nil)

	if len(runs) < 2 {
		return ConcurrencyReplayResult{}
	}
	if observationDays <= 0 {
		observationDays = 14
	}
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	// Group eligible PR / feature-branch runs by branch key.
	grouped := make(map[string][]domain.WorkflowRun)
	for _, r := range runs {
		if r.Event == "merge_group" || r.Event == "schedule" || r.Event == "release" {
			continue
		}
		if r.Event == "push" && (r.HeadBranch == defaultBranch || strings.HasPrefix(r.HeadBranch, "refs/tags/")) {
			continue
		}
		key := r.HeadBranch
		if r.PRNumber > 0 {
			key = "pr-" + intToStr(r.PRNumber)
		}
		if key == "" || key == defaultBranch {
			continue
		}
		grouped[key] = append(grouped[key], r)
	}

	var supersededCount int
	var evidenceIDs []int64
	var totalSavedMins int
	var totalSavedUSD float64

	for _, seq := range grouped {
		if len(seq) < 2 {
			continue
		}
		sort.Slice(seq, func(i, j int) bool {
			return seq[i].CreatedAt.Before(seq[j].CreatedAt)
		})

		for i := 0; i < len(seq)-1; i++ {
			older := seq[i]
			newer := seq[i+1]
			// Superseded overlap occurs iff newer run was queued BEFORE older run completed!
			if older.CompletedAt.IsZero() || newer.CreatedAt.IsZero() || !newer.CreatedAt.Before(older.CompletedAt) {
				continue
			}

			var runSavedMins int
			var runSavedUSD float64
			for _, job := range jobsByRun[older.ID] {
				if job.StartedAt.IsZero() || job.CompletedAt.IsZero() || !job.CompletedAt.After(newer.CreatedAt) {
					continue
				}
				actualBilled := BilledMinutesFromSeconds(SafeDurationSeconds(job.StartedAt, job.CompletedAt))
				var cancelledBilled int
				if newer.CreatedAt.After(job.StartedAt) {
					// Job was mid-flight when newer commit arrived -> cancelled immediately at newer.CreatedAt.
					cancelledBilled = BilledMinutesFromSeconds(SafeDurationSeconds(job.StartedAt, newer.CreatedAt))
				} else {
					// Job hadn't even started when newer commit arrived -> 0 billed minutes!
					cancelledBilled = 0
				}
				if delta := actualBilled - cancelledBilled; delta > 0 {
					runSavedMins += delta
					runSavedUSD += float64(delta) * job.RatePerMinUSD
				}
			}

			if runSavedMins > 0 {
				supersededCount++
				if len(evidenceIDs) < 5 {
					evidenceIDs = append(evidenceIDs, older.ID)
				}
				totalSavedMins += runSavedMins
				totalSavedUSD += runSavedUSD
			}
		}
	}

	scale := 30.0 / float64(observationDays)
	return ConcurrencyReplayResult{
		SupersededRunsCount: supersededCount,
		EvidenceRunIDs:      evidenceIDs,
		MonthlyMinsSaved:    int(math.Round(float64(totalSavedMins) * scale)),
		MonthlySavingsUSD:   roundCents(totalSavedUSD * scale),
	}
}

func roundCents(v float64) float64 {
	return math.Round(v*100) / 100
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		digits[i] = '-'
	}
	return string(digits[i:])
}
