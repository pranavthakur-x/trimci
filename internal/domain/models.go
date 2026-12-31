package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// Organization represents a paying or free GitHub organization / user account.
type Organization struct {
	ID               string                `json:"id"`
	GitHubOrgID      int64                 `json:"github_org_id"`
	Login            string                `json:"login"`
	Plan             PlanTier              `json:"plan_tier"`
	StripeCustomerID string                `json:"stripe_customer_id,omitempty"`
	StripeSubID      string                `json:"stripe_sub_id,omitempty"`
	DefaultObjective OptimizationObjective `json:"default_objective"`
	SlackWebhookURL  string                `json:"-"` // never serialized in JSON API responses
	CreatedAt        time.Time             `json:"created_at"`
}

// Installation tracks a GitHub App installation and its adaptive API rate-limit budget.
type Installation struct {
	ID               int64          `json:"id"`
	OrgID            string         `json:"org_id"`
	Mode             PermissionMode `json:"permission_mode"`
	HasWorkflowWrite bool           `json:"has_workflow_write"`
	SuspendedAt      *time.Time     `json:"suspended_at,omitempty"`
	RateLimitRem     int            `json:"rate_limit_remaining"`
	RateLimitResetAt time.Time      `json:"rate_limit_reset_at"`
	CreatedAt        time.Time      `json:"created_at"`
}

// BranchGovernance aggregates both Legacy Branch Protection and Modern Repository Rulesets
// so optimizers never deadlock Required Status Checks or break GitHub Merge Queues.
type BranchGovernance struct {
	RequiredStatusChecks []string `json:"required_status_checks"`
	RequireSignedCommits bool     `json:"require_signed_commits"`
	MergeQueueEnabled    bool     `json:"merge_queue_enabled"`
}

// IsCheckRequired checks whether a job name matches any required status check context.
func (g BranchGovernance) IsCheckRequired(jobName string) bool {
	for _, req := range g.RequiredStatusChecks {
		if req == jobName {
			return true
		}
	}
	return false
}

// Repository represents an onboarded GitHub repository.
type Repository struct {
	ID                    int64            `json:"id"`
	InstallationID        int64            `json:"installation_id"`
	OwnerGitHubID         int64            `json:"owner_github_id,omitempty"`
	FullName              string           `json:"full_name"`
	DefaultBranch         string           `json:"default_branch"`
	IsPrivate             bool             `json:"is_private"`
	IsEnabled             bool             `json:"is_enabled"`
	RootLockfiles         []string         `json:"root_lockfiles"`
	HasYarnZeroInstall    bool             `json:"has_yarn_zero_install"` // .yarn/cache committed to git
	ControlCenterIssueNum int              `json:"control_center_issue_num,omitempty"`
	BackfillStatus        string           `json:"backfill_status"`
	Governance            BranchGovernance `json:"governance"`
	Config                RepoConfig       `json:"config"`
	CreatedAt             time.Time        `json:"created_at"`
}

// WorkflowFile represents a single `.github/workflows/*.yml` file in a repository.
type WorkflowFile struct {
	ActionLocks      map[string]string `json:"-"` // Directly referenced actions can be resolved by a workflow-specific actions.lock entry.
	ID               string            `json:"id"`
	RepoID           int64             `json:"repo_id"`
	Path             string            `json:"path"`
	GitHubWorkflowID int64             `json:"github_workflow_id"`
	ContentSHA       string            `json:"content_sha"`
	RawYAML          []byte            `json:"-"`
	LastSyncedAt     time.Time         `json:"last_synced_at"`
}

// WorkflowRun represents a macro-level GitHub Actions workflow execution (`workflow_run`).
type WorkflowRun struct {
	JobsIncomplete bool      `json:"-"` // transient; the latest job list was incomplete
	ID             int64     `json:"id"`
	RepoID         int64     `json:"repo_id"`
	WorkflowID     int64     `json:"workflow_id"`
	WorkflowPath   string    `json:"workflow_path"`
	Event          string    `json:"event"`
	HeadBranch     string    `json:"head_branch"`
	HeadSHA        string    `json:"head_sha"`
	PRNumber       int       `json:"pr_number,omitempty"`
	IsForkPR       bool      `json:"is_fork_pr"`
	AuthorLogin    string    `json:"author_login,omitempty"`
	ChangedFiles   []string  `json:"changed_files,omitempty"` // populated for sampled PR runs
	RunAttempt     int       `json:"run_attempt"`
	Status         string    `json:"status"`
	Conclusion     string    `json:"conclusion"`
	CreatedAt      time.Time `json:"created_at"`
	StartedAt      time.Time `json:"started_at"`
	CompletedAt    time.Time `json:"completed_at"`
}

// ProbeMetrics holds optional Tier-2 zero-egress CPU & RAM utilization metrics.
type ProbeMetrics struct {
	PeakCPUPct float64 `json:"peak_cpu_pct"`
	P95CPUPct  float64 `json:"p95_cpu_pct"`
	PeakRAMMB  int     `json:"peak_ram_mb"`
	TotalRAMMB int     `json:"total_ram_mb"`
	VCPUCount  int     `json:"vcpu_count,omitempty"`
}

// JobStep represents an individual step within a WorkflowJob (`workflow_job.steps`).
type JobStep struct {
	Number          int    `json:"number"`
	Name            string `json:"name"`
	Conclusion      string `json:"conclusion"`
	DurationSeconds int    `json:"duration_seconds"`
}

// LogSignals holds sanitized evidence extracted from CI logs; raw log text is never stored.
type LogSignals struct {
	Category string `json:"category"`
	Test     string `json:"test"`
	Line     int    `json:"line"`
	CacheHit bool   `json:"cache_hit"`
}

// WorkflowJob represents an executed runner job (`workflow_job`) with normalized billing metrics.
type WorkflowJob struct {
	ID               int64         `json:"id"`
	RunID            int64         `json:"run_id"`
	RunAttempt       int           `json:"run_attempt"`
	RepoID           int64         `json:"repo_id"`
	WorkflowID       int64         `json:"workflow_id"`
	Name             string        `json:"name"`
	RunnerLabels     []string      `json:"runner_labels"`
	RunnerName       string        `json:"runner_name"`
	OS               RunnerOS      `json:"os_family"`
	Arch             RunnerArch    `json:"arch"`
	VCPUEstimate     int           `json:"vcpu_estimate"`
	IsForkPR         bool          `json:"is_fork_pr"`
	Status           string        `json:"status"`
	Conclusion       string        `json:"conclusion"`
	QueueSeconds     int           `json:"queue_seconds"`
	DurationSeconds  int           `json:"duration_seconds"`
	BilledMinutes    int           `json:"billed_minutes"`
	RatePerMinUSD    float64       `json:"rate_per_min_usd"`
	RateKnown        bool          `json:"rate_known"`
	EstimatedCostUSD float64       `json:"estimated_cost_usd"`
	Signals          []LogSignals  `json:"signals,omitempty"`
	Steps            []JobStep     `json:"steps,omitempty"`
	Probe            *ProbeMetrics `json:"probe_metrics,omitempty"`
	StartedAt        time.Time     `json:"started_at"`
	CompletedAt      time.Time     `json:"completed_at"`
}

// CacheEvent represents a single cache hit/miss/save extracted in-memory from a job log stream.
type CacheEvent struct {
	RepoID           int64        `json:"repo_id"`
	WorkflowID       int64        `json:"workflow_id"`
	JobID            int64        `json:"job_id"`
	JobName          string       `json:"job_name"`
	StepName         string       `json:"step_name"`
	Outcome          CacheOutcome `json:"outcome"`
	PrimaryKeyPrefix string       `json:"primary_key_prefix"`
	CacheSizeMB      int          `json:"cache_size_mb,omitempty"`
	ObservedAt       time.Time    `json:"observed_at"`
}

// CacheEntryMeta summarizes a single cache entry returned by GitHub's `GET /actions/caches` API.
type CacheEntryMeta struct {
	ID             int64     `json:"id"`
	Ref            string    `json:"ref"` // e.g. refs/pull/142/merge or refs/heads/main
	Key            string    `json:"key"`
	SizeInBytes    int64     `json:"size_in_bytes"`
	CreatedAt      time.Time `json:"created_at"`
	LastAccessedAt time.Time `json:"last_accessed_at"`
}

// CacheSnapshot records repository-wide cache storage pressure relative to the 10 GB eviction cliff.
type CacheSnapshot struct {
	RepoID          int64            `json:"repo_id"`
	ActiveCount     int              `json:"active_count"`
	ActiveSizeBytes int64            `json:"active_size_bytes"`
	Entries         []CacheEntryMeta `json:"entries,omitempty"`
	CapturedAt      time.Time        `json:"captured_at"`
}

// NearTenGBCliff reports whether cache storage exceeds 8.0 GB (danger zone for LRU eviction thrash).
func (s CacheSnapshot) NearTenGBCliff() bool {
	const eightGB = 8 * 1024 * 1024 * 1024
	return s.ActiveSizeBytes >= eightGB
}

// AboveSixGBHeadroomThreshold reports whether cache exceeds 6.0 GB (switch PRs to read-only restore).
func (s CacheSnapshot) AboveSixGBHeadroomThreshold() bool {
	const sixGB = 6 * 1024 * 1024 * 1024
	return s.ActiveSizeBytes >= sixGB
}

// Evidence provides concrete historical audit proof linked directly in TrimCI PRs.
type Evidence struct {
	Replay              *ConcurrencyReplay `json:"replay,omitempty"`
	ObservationDays     int                `json:"observation_days"`
	SampledRunsCount    int                `json:"sampled_runs_count"`
	EvidenceRunIDs      []int64            `json:"evidence_run_ids"`
	CacheHitRatePct     float64            `json:"cache_hit_rate_pct,omitempty"`
	SupersededRunsCount int                `json:"superseded_runs_count,omitempty"`
	DuplicateRunsCount  int                `json:"duplicate_runs_count,omitempty"`
	DocsOnlyRunsCount   int                `json:"docs_only_runs_count,omitempty"`
	BaselineP50Seconds  int                `json:"baseline_p50_seconds,omitempty"`
	Summary             string             `json:"summary"`
}

// PatchSpec carries metadata for the deterministic YAML patcher to apply a surgical modification.
type PatchSpec struct {
	RuleID                RuleID            `json:"rule_id"`
	TargetJobID           string            `json:"target_job_id,omitempty"`
	TargetStepIndex       int               `json:"target_step_index,omitempty"`
	PackageManager        string            `json:"package_manager,omitempty"` // npm | pnpm | yarn | pip | poetry | go | cargo | gradle | maven
	LockfilePath          string            `json:"lockfile_path,omitempty"`
	UseReadOnlyPRCache    bool              `json:"use_read_only_pr_cache,omitempty"`
	UseInternalPathFilter bool              `json:"use_internal_path_filter,omitempty"`
	CurrentRunner         string            `json:"current_runner,omitempty"`
	RecommendedRunner     string            `json:"recommended_runner,omitempty"`
	RecommendedTimeoutMin int               `json:"recommended_timeout_min,omitempty"`
	RecommendedRetention  int               `json:"recommended_retention_days,omitempty"`
	MergeCandidateJobs    []string          `json:"merge_candidate_jobs,omitempty"`
	RemoveNeedsEdge       string            `json:"remove_needs_edge,omitempty"`
	ShardFramework        string            `json:"shard_framework,omitempty"`
	ShardCount            int               `json:"shard_count,omitempty"`
	Params                map[string]string `json:"params,omitempty"`
}

// Finding represents a detected, evidence-backed CI optimization opportunity.
type Finding struct {
	ID                   string          `json:"id"`
	RepoID               int64           `json:"repo_id"`
	WorkflowPath         string          `json:"workflow_path"`
	JobID                string          `json:"job_id,omitempty"`
	RuleID               RuleID          `json:"rule_id"`
	Fingerprint          string          `json:"fingerprint"`
	Status               FindingStatus   `json:"status"`
	Confidence           ConfidenceLevel `json:"confidence"`
	EstMonthlySavingsUSD float64         `json:"est_monthly_savings_usd"`
	EstMonthlyMinsSaved  int             `json:"est_monthly_mins_saved"`
	EstPRLatencySavedSec int             `json:"est_pr_latency_saved_sec"`
	Title                string          `json:"title"`
	Rationale            string          `json:"rationale"`
	Evidence             Evidence        `json:"evidence"`
	Patch                PatchSpec       `json:"patch_spec"`
	UnifiedDiffPreview   string          `json:"unified_diff_preview,omitempty"`
	PatchedYAML          []byte          `json:"-"`
	SnoozedUntil         *time.Time      `json:"snoozed_until,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

// ComputeFingerprint generates a deterministic deduplication key for (repoID, workflowPath, ruleID, jobID).
func ComputeFingerprint(repoID int64, workflowPath string, ruleID RuleID, jobID string) string {
	raw := fmt.Sprintf("%d|%s|%s|%s", repoID, workflowPath, ruleID, jobID)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16])
}

// OptimizationPR tracks a silent Draft or Ready Pull Request opened by TrimCI.
type OptimizationPR struct {
	ID                 string          `json:"id"`
	FindingID          string          `json:"finding_id"`
	RepoID             int64           `json:"repo_id"`
	WorkflowPath       string          `json:"workflow_path"`
	RuleID             RuleID          `json:"rule_id"`
	GitHubPRNumber     int             `json:"github_pr_number"`
	BranchName         string          `json:"branch_name"`
	HeadSHA            string          `json:"head_sha"`
	State              PRState         `json:"state"`
	BenchmarkStatus    BenchmarkStatus `json:"benchmark_status"`
	VerifiedDeltaPct   float64         `json:"verified_delta_pct,omitempty"`
	VerifiedMonthlyUSD float64         `json:"verified_monthly_usd,omitempty"`
	FailureReason      string          `json:"failure_reason,omitempty"`
	MergedAt           *time.Time      `json:"merged_at,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

// PRBenchmark records a live Pass-1 or Pass-2 CI measurement on TrimCI's own PR.
type PRBenchmark struct {
	ID                 string    `json:"id"`
	PRID               string    `json:"pr_id"`
	RunID              int64     `json:"run_id"`
	PassNumber         int       `json:"pass_number"`
	BaselineP50Sec     int       `json:"baseline_p50_sec"`
	MeasuredSec        int       `json:"measured_sec"`
	BaselineBilledMins int       `json:"baseline_billed_mins"`
	MeasuredBilledMins int       `json:"measured_billed_mins"`
	CacheVerified      bool      `json:"cache_verified"`
	FailedStepName     string    `json:"failed_step_name,omitempty"`
	Conclusion         string    `json:"conclusion"`
	CapturedAt         time.Time `json:"captured_at"`
}

// RealizedSavings records 14-day post-merge realized dollar savings for the CFO ROI ledger.
type RealizedSavings struct {
	ID                  string    `json:"id"`
	PRID                string    `json:"pr_id"`
	RepoID              int64     `json:"repo_id"`
	BaselineCostPerRun  float64   `json:"baseline_cost_per_run"`
	PostMergeCostPerRun float64   `json:"post_merge_cost_per_run"`
	PostMergeRunsCount  int       `json:"post_merge_runs_count"`
	RealizedMonthlyUSD  float64   `json:"realized_monthly_usd"`
	WindowStart         time.Time `json:"window_start"`
	WindowEnd           time.Time `json:"window_end"`
	ComputedAt          time.Time `json:"computed_at"`
}
