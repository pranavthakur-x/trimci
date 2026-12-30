package domain

import "github.com/trimci/trimci/internal/apperr"

// RuleID uniquely identifies each deterministic optimization detector and patcher.
type RuleID string

const (
	// Wave 1 (Core Deterministic, High ROI)
	RuleConcurrencyCancel        RuleID = "CONCURRENCY_CANCEL"
	RuleDuplicatePushPRTrigger   RuleID = "DUPLICATE_PUSH_PR_TRIGGER"
	RuleMissingPathFilters       RuleID = "MISSING_PATH_FILTERS"
	RuleMissingDepCache          RuleID = "MISSING_DEP_CACHE"
	RuleBrokenOrThrashingCache   RuleID = "BROKEN_OR_THRASHING_CACHE"
	RuleMissingDockerGHACache    RuleID = "MISSING_DOCKER_GHA_CACHE"

	// Wave 2 (Structural, Arbitrage & Reliability)
	RuleMissingJobTimeout         RuleID = "MISSING_JOB_TIMEOUT"
	RuleArtifactRetentionBloat    RuleID = "ARTIFACT_RETENTION_BLOAT"
	RuleMicroJobRoundingTax       RuleID = "MICRO_JOB_ROUNDING_TAX"
	RuleMacOSWindowsOverkill      RuleID = "MACOS_WINDOWS_OVERKILL"
	RuleARM64RunnerArbitrage      RuleID = "ARM64_RUNNER_ARBITRAGE"
	RuleOversizedRunnerRightsize  RuleID = "OVERSIZED_RUNNER_RIGHTSIZE"
	RuleShallowCheckoutOpt        RuleID = "SHALLOW_CHECKOUT_OPTIMIZATION"
	RuleCriticalPathParallelShard RuleID = "CRITICAL_PATH_PARALLEL_SHARD"
)

// AllRules returns the complete ordered set of registered RuleIDs.
func AllRules() []RuleID {
	return []RuleID{
		RuleConcurrencyCancel,
		RuleDuplicatePushPRTrigger,
		RuleMissingPathFilters,
		RuleMissingDepCache,
		RuleBrokenOrThrashingCache,
		RuleMissingDockerGHACache,
		RuleMissingJobTimeout,
		RuleArtifactRetentionBloat,
		RuleMicroJobRoundingTax,
		RuleMacOSWindowsOverkill,
		RuleARM64RunnerArbitrage,
		RuleOversizedRunnerRightsize,
		RuleShallowCheckoutOpt,
		RuleCriticalPathParallelShard,
	}
}

// IsValid reports whether r is a known RuleID.
func (r RuleID) IsValid() bool {
	for _, candidate := range AllRules() {
		if r == candidate {
			return true
		}
	}
	return false
}

// Wave returns 1 for MVP core rules and 2 for structural/arbitrage rules.
func (r RuleID) Wave() int {
	switch r {
	case RuleConcurrencyCancel,
		RuleDuplicatePushPRTrigger,
		RuleMissingPathFilters,
		RuleMissingDepCache,
		RuleBrokenOrThrashingCache,
		RuleMissingDockerGHACache:
		return 1
	default:
		return 2
	}
}

// RequiresTwoPassCacheBenchmark reports whether PR verification must prime a cold cache on Pass 1
// and verify a warm cache hit on Pass 2.
func (r RuleID) RequiresTwoPassCacheBenchmark() bool {
	switch r {
	case RuleMissingDepCache, RuleBrokenOrThrashingCache, RuleMissingDockerGHACache:
		return true
	default:
		return false
	}
}

// Title returns a concise human-readable title for PRs and Control Center checkboxes.
func (r RuleID) Title() string {
	switch r {
	case RuleConcurrencyCancel:
		return "Cancel superseded PR workflow runs"
	case RuleDuplicatePushPRTrigger:
		return "Deduplicate redundant push + pull_request runs"
	case RuleMissingPathFilters:
		return "Skip CI on non-code documentation changes"
	case RuleMissingDepCache:
		return "Enable package manager dependency caching"
	case RuleBrokenOrThrashingCache:
		return "Fix volatile or thrashing cache configuration"
	case RuleMissingDockerGHACache:
		return "Enable GitHub Actions Docker Buildx layer caching"
	case RuleMissingJobTimeout:
		return "Enforce safe job timeout-minutes ceiling"
	case RuleArtifactRetentionBloat:
		return "Bound short-lived PR artifact retention-days"
	case RuleMicroJobRoundingTax:
		return "Consolidate sub-40s micro-jobs paying whole-minute rounding tax"
	case RuleMacOSWindowsOverkill:
		return "Migrate OS-agnostic job from macOS/Windows to Ubuntu Linux"
	case RuleARM64RunnerArbitrage:
		return "Migrate managed-runtime x64 larger runner to ARM64"
	case RuleOversizedRunnerRightsize:
		return "Right-size underutilized larger runner tier"
	case RuleShallowCheckoutOpt:
		return "Replace full git history clone (fetch-depth: 0) with shallow clone"
	case RuleCriticalPathParallelShard:
		return "Parallelize independent jobs / shard slow test suite"
	default:
		return string(r)
	}
}

// ConfidenceLevel classifies statistical & counterfactual certainty for a finding.
type ConfidenceLevel string

const (
	ConfidenceHigh   ConfidenceLevel = "high"
	ConfidenceMedium ConfidenceLevel = "medium"
	ConfidenceLow    ConfidenceLevel = "low"
)

func (c ConfidenceLevel) IsValid() bool {
	return c == ConfidenceHigh || c == ConfidenceMedium || c == ConfidenceLow
}

// OptimizationObjective defines how a repository trades off raw compute dollars vs PR wall-clock speed.
type OptimizationObjective string

const (
	ObjectiveCostFirst  OptimizationObjective = "cost-first"
	ObjectiveBalanced   OptimizationObjective = "balanced"
	ObjectiveSpeedFirst OptimizationObjective = "speed-first"
)

func (o OptimizationObjective) IsValid() bool {
	return o == ObjectiveCostFirst || o == ObjectiveBalanced || o == ObjectiveSpeedFirst
}

// PermissionMode tracks Progressive Trust onboarding state.
type PermissionMode string

const (
	ModeReadOnly PermissionMode = "audit-only"
	ModeDraftPR  PermissionMode = "draft-pr"
	ModeAutoPR   PermissionMode = "auto-pr"
)

func (m PermissionMode) IsValid() bool {
	return m == ModeReadOnly || m == ModeDraftPR || m == ModeAutoPR
}

// RunnerOS classifies runner billing OS families.
type RunnerOS string

const (
	OSLinux      RunnerOS = "linux"
	OSWindows    RunnerOS = "windows"
	OSMacOS      RunnerOS = "macos"
	OSSelfHosted RunnerOS = "self-hosted"
)

func (o RunnerOS) IsValid() bool {
	return o == OSLinux || o == OSWindows || o == OSMacOS || o == OSSelfHosted
}

// RunnerArch classifies CPU architecture for x64 vs ARM64 arbitrage.
type RunnerArch string

const (
	ArchX64   RunnerArch = "x64"
	ArchARM64 RunnerArch = "arm64"
)

func (a RunnerArch) IsValid() bool {
	return a == ArchX64 || a == ArchARM64
}

// CacheOutcome classifies observed runtime cache events parsed from streamed logs.
type CacheOutcome string

const (
	CacheExactHit        CacheOutcome = "exact_hit"
	CacheRestoreHit      CacheOutcome = "restore_hit"
	CacheMiss            CacheOutcome = "miss"
	CacheSaveFailedLimit CacheOutcome = "save_failed_limit"
)

func (c CacheOutcome) IsValid() bool {
	return c == CacheExactHit || c == CacheRestoreHit || c == CacheMiss || c == CacheSaveFailedLimit
}

// IsHit reports whether the cache restored usable artifacts (exact or restore-key hit).
func (c CacheOutcome) IsHit() bool {
	return c == CacheExactHit || c == CacheRestoreHit
}

// FindingStatus tracks the lifecycle of an optimization finding.
type FindingStatus string

const (
	FindingOpen      FindingStatus = "open"
	FindingPRCreated FindingStatus = "pr_created"
	FindingSnoozed   FindingStatus = "snoozed"
	FindingIgnored   FindingStatus = "ignored"
	FindingResolved  FindingStatus = "resolved"
)

func (s FindingStatus) IsValid() bool {
	switch s {
	case FindingOpen, FindingPRCreated, FindingSnoozed, FindingIgnored, FindingResolved:
		return true
	default:
		return false
	}
}

// PRState tracks the GitHub Pull Request lifecycle managed by TrimCI.
type PRState string

const (
	PRStateDraft           PRState = "draft"
	PRStateOpenReady       PRState = "open_ready"
	PRStateMerged          PRState = "merged"
	PRStateClosedUser      PRState = "closed_user"
	PRStateClosedRegressed PRState = "closed_regressed"
)

func (s PRState) IsValid() bool {
	switch s {
	case PRStateDraft, PRStateOpenReady, PRStateMerged, PRStateClosedUser, PRStateClosedRegressed:
		return true
	default:
		return false
	}
}

// BenchmarkStatus tracks the Silent Draft-PR self-proving verification FSM.
type BenchmarkStatus string

const (
	BenchPending         BenchmarkStatus = "pending"
	BenchPass1Priming    BenchmarkStatus = "pass1_priming"
	BenchBenchmarking    BenchmarkStatus = "benchmarking"
	BenchVerified        BenchmarkStatus = "verified"
	BenchRegressed       BenchmarkStatus = "regressed"
	BenchFailedCI        BenchmarkStatus = "failed_ci"
	BenchFlakyDownstream BenchmarkStatus = "flaky_downstream"
)

func (s BenchmarkStatus) IsValid() bool {
	switch s {
	case BenchPending, BenchPass1Priming, BenchBenchmarking, BenchVerified, BenchRegressed, BenchFailedCI, BenchFlakyDownstream:
		return true
	default:
		return false
	}
}

// PlanTier defines commercial subscription entitlements.
type PlanTier string

const (
	PlanFree       PlanTier = "free"
	PlanPro        PlanTier = "pro"
	PlanTeam       PlanTier = "team"
	PlanEnterprise PlanTier = "enterprise"
)

func (p PlanTier) IsValid() bool {
	return p == PlanFree || p == PlanPro || p == PlanTeam || p == PlanEnterprise
}

// MaxPrivateRepos returns the entitled private repository limit (-1 for unlimited).
func (p PlanTier) MaxPrivateRepos() int {
	switch p {
	case PlanFree:
		return 1
	case PlanPro:
		return 15
	case PlanTeam, PlanEnterprise:
		return -1
	default:
		return 1
	}
}

// ValidateEnum is a generic helper returning CodeInvalidInput when an enum fails IsValid.
func ValidateEnum[T interface{ IsValid() bool }](op, field string, val T) error {
	if !val.IsValid() {
		return apperr.New(apperr.CodeInvalidInput, op, "invalid enum value for "+field).WithMeta("field", field)
	}
	return nil
}
