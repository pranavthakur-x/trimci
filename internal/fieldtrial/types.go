package fieldtrial

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/trimci/trimci/internal/domain"
)

// DefaultRuleSetVersion identifies the frozen detector & patcher ruleset evaluated during Phase 1.
const DefaultRuleSetVersion = "2027.01-phase1-v1"

// CohortStage models the progressive read-only field trial rollout: 1 -> 3 -> 10-20 repositories.
type CohortStage string

const (
	StageSingle CohortStage = "stage1_single"
	StageThree  CohortStage = "stage2_three"
	StageBroad  CohortStage = "stage3_broad_10_20"
)

// Verdict captures the independent maintainer classification for each sampled suggestion.
type Verdict string

const (
	VerdictPending              Verdict = "pending"
	VerdictApplicableCorrect    Verdict = "applicable_correct"
	VerdictCorrectUnwanted      Verdict = "correct_unwanted"
	VerdictIncorrect            Verdict = "incorrect"
	VerdictUnsafe               Verdict = "unsafe"
	VerdictInsufficientEvidence Verdict = "insufficient_evidence"
)

// IsReviewed reports whether a maintainer has recorded a final verdict.
func (v Verdict) IsReviewed() bool {
	switch v {
	case VerdictApplicableCorrect, VerdictCorrectUnwanted, VerdictIncorrect, VerdictUnsafe, VerdictInsufficientEvidence:
		return true
	default:
		return false
	}
}

// IsValid reports whether v is a recognized verdict value.
func (v Verdict) IsValid() bool {
	return v == VerdictPending || v.IsReviewed()
}

// RiskLevel communicates the expected blast radius of applying a suggested patch.
type RiskLevel string

const (
	RiskLow    RiskLevel = "low"
	RiskMedium RiskLevel = "medium"
	RiskHigh   RiskLevel = "high"
)

// GateStatus represents the final pass/fail/inconclusive field-trial gate outcome.
type GateStatus string

const (
	GatePass         GateStatus = "PASS"
	GateInconclusive GateStatus = "INCONCLUSIVE"
	GateFail         GateStatus = "FAIL"
)

// ScoringCriteria defines the frozen pass/fail thresholds locked before reviewing any findings.
type ScoringCriteria struct {
	MinReviewedFindings  int `json:"min_reviewed_findings"`
	MinApplicableCorrect int `json:"min_applicable_correct"`
	MinKnownCases        int `json:"min_known_cases"`
	MinKnownDetected     int `json:"min_known_detected"`
	MaxUnsafeAllowed     int `json:"max_unsafe_allowed"`
	MaxNegativeControlFP int `json:"max_negative_control_fp"`
}

// FrozenScoringCriteria returns the Phase 1 release-gate thresholds (45/50 precision, 16/20 recall, 0 unsafe).
func FrozenScoringCriteria() ScoringCriteria {
	return ScoringCriteria{
		MinReviewedFindings:  50,
		MinApplicableCorrect: 45,
		MinKnownCases:        20,
		MinKnownDetected:     16,
		MaxUnsafeAllowed:     0,
		MaxNegativeControlFP: 0,
	}
}

// FrozenRuleVersions pins every analyzer rule version before the review begins.
func FrozenRuleVersions() map[domain.RuleID]string {
	rules := []domain.RuleID{
		domain.RuleConcurrencyCancel,
		domain.RuleDuplicatePushPRTrigger,
		domain.RuleMissingPathFilters,
		domain.RuleMissingDepCache,
		domain.RuleBrokenOrThrashingCache,
		domain.RuleMissingDockerGHACache,
		domain.RuleMissingJobTimeout,
		domain.RuleArtifactRetentionBloat,
		domain.RuleMicroJobRoundingTax,
		domain.RuleMacOSWindowsOverkill,
		domain.RuleARM64RunnerArbitrage,
		domain.RuleOversizedRunnerRightsize,
		domain.RuleShallowCheckoutOpt,
		domain.RuleCriticalPathParallelShard,
	}
	out := make(map[domain.RuleID]string, len(rules))
	for _, r := range rules {
		out[r] = DefaultRuleSetVersion
	}
	return out
}

// ExcludedRun documents why a historical workflow run was excluded from evidence or simulation.
type ExcludedRun struct {
	RunID  int64  `json:"run_id"`
	Event  string `json:"event,omitempty"`
	Reason string `json:"reason"`
	URL    string `json:"url,omitempty"`
}

// FindingRecord captures all audit, evidence, risk, and maintainer-review metadata for one sampled finding.
type FindingRecord struct {
	ID                    string        `json:"id"`
	RankInRepo            int           `json:"rank_in_repo"`
	Repository            string        `json:"repository"`
	SourceSHA             string        `json:"source_sha"`
	WorkflowPath          string        `json:"workflow_path"`
	JobID                 string        `json:"job_id,omitempty"`
	RuleID                domain.RuleID `json:"rule_id"`
	RuleVersion           string        `json:"rule_version"`
	Title                 string        `json:"title"`
	EstMonthlySavingsUSD  float64       `json:"est_monthly_savings_usd,omitempty"`
	EstMonthlyMinsSaved   int           `json:"est_monthly_mins_saved,omitempty"`
	HasCheckedDiff        bool          `json:"has_checked_diff"`
	UnifiedDiff           string        `json:"unified_diff,omitempty"`
	EvidenceLinks         []string      `json:"evidence_links,omitempty"`
	ExcludedRuns          []ExcludedRun `json:"excluded_runs,omitempty"`
	ExpectedRisk          RiskLevel     `json:"expected_risk"`
	Verdict               Verdict       `json:"verdict"`
	RejectionReason       string        `json:"rejection_reason,omitempty"`
	Reviewer              string        `json:"reviewer,omitempty"`
	ReviewedAt            *time.Time    `json:"reviewed_at,omitempty"`
	RecheckedFreshExample string        `json:"rechecked_fresh_example,omitempty"`
	RecheckPassed         *bool         `json:"recheck_passed,omitempty"`
}

// KnownCase represents a separately maintained ground-truth issue used to measure missed detections (recall).
type KnownCase struct {
	ID                string        `json:"id"`
	Repository        string        `json:"repository"`
	SourceSHA         string        `json:"source_sha,omitempty"`
	WorkflowPath      string        `json:"workflow_path"`
	JobID             string        `json:"job_id,omitempty"`
	ExpectedRule      domain.RuleID `json:"expected_rule"`
	Description       string        `json:"description"`
	Detected          bool          `json:"detected"`
	DetectedFindingID string        `json:"detected_finding_id,omitempty"`
	HasCheckedDiff    bool          `json:"has_checked_diff"`
	ExclusionReason   string        `json:"exclusion_reason,omitempty"`
}

// NegativeControl represents a workflow that must receive zero automated patches.
type NegativeControl struct {
	ID                 string          `json:"id"`
	Repository         string          `json:"repository"`
	WorkflowPath       string          `json:"workflow_path"`
	ReasonNoPatch      string          `json:"reason_no_patch"`
	UnexpectedRules    []domain.RuleID `json:"unexpected_rules,omitempty"`
	Passed             bool            `json:"passed"`
}

// RepoSample summarizes read-only sampling coverage and exclusions for one repository.
type RepoSample struct {
	Repository      string        `json:"repository"`
	SourceSHA       string        `json:"source_sha"`
	WorkflowsTotal  int           `json:"workflows_total"`
	FindingsTotal   int           `json:"findings_total"`
	FindingsSampled int           `json:"findings_sampled"`
	ExcludedRuns    []ExcludedRun `json:"excluded_runs,omitempty"`
	ExcludedReason  string        `json:"excluded_reason,omitempty"`
}

// TrialManifest is the frozen JSON artifact produced by `trimci field-trial run` and scored by `trimci field-trial score`.
type TrialManifest struct {
	RuleSetVersion   string                   `json:"rule_set_version"`
	RuleVersions     map[domain.RuleID]string `json:"rule_versions"`
	Criteria         ScoringCriteria          `json:"criteria"`
	CriteriaFreezeHash string                 `json:"criteria_freeze_hash"`
	CohortStage      CohortStage              `json:"cohort_stage"`
	ReadOnly         bool                     `json:"read_only"`
	CreatedAt        time.Time                `json:"created_at"`
	Repositories     []RepoSample             `json:"repositories"`
	Findings         []FindingRecord          `json:"findings"`
	KnownCases       []KnownCase              `json:"known_cases"`
	NegativeControls []NegativeControl        `json:"negative_controls"`
}

// ComputeFreezeHash deterministically hashes the frozen rule versions and scoring criteria.
func (m *TrialManifest) ComputeFreezeHash() string {
	payload := struct {
		RuleSetVersion string                   `json:"rule_set_version"`
		RuleVersions   map[domain.RuleID]string `json:"rule_versions"`
		Criteria       ScoringCriteria          `json:"criteria"`
	}{
		RuleSetVersion: m.RuleSetVersion,
		RuleVersions:   m.RuleVersions,
		Criteria:       m.Criteria,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
