package fieldtrial

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
)

// RuleScorecard publishes per-rule counts, exclusions, and enforcement disposition.
type RuleScorecard struct {
	RuleID               domain.RuleID `json:"rule_id"`
	RuleVersion          string        `json:"rule_version"`
	Sampled              int           `json:"sampled"`
	Reviewed             int           `json:"reviewed"`
	ApplicableCorrect    int           `json:"applicable_correct"`
	CorrectUnwanted      int           `json:"correct_unwanted"`
	Incorrect            int           `json:"incorrect"`
	Unsafe               int           `json:"unsafe"`
	InsufficientEvidence int           `json:"insufficient_evidence"`
	Pending              int           `json:"pending"`
	ExcludedRunsCount    int           `json:"excluded_runs_count"`
	KnownCasesTotal      int           `json:"known_cases_total"`
	KnownCasesDetected   int           `json:"known_cases_detected"`
	NegativeControlFPs   int           `json:"negative_control_fps"`
	Disposition          string        `json:"disposition"` // active | advisory | disabled
	BlockReason          string        `json:"block_reason,omitempty"`
}

// RepoScorecard publishes per-repository counts and exclusions.
type RepoScorecard struct {
	Repository           string `json:"repository"`
	SourceSHA            string `json:"source_sha"`
	WorkflowsTotal       int    `json:"workflows_total"`
	Sampled              int    `json:"sampled"`
	Reviewed             int    `json:"reviewed"`
	ApplicableCorrect    int    `json:"applicable_correct"`
	CorrectUnwanted      int    `json:"correct_unwanted"`
	Incorrect            int    `json:"incorrect"`
	Unsafe               int    `json:"unsafe"`
	InsufficientEvidence int    `json:"insufficient_evidence"`
	Pending              int    `json:"pending"`
	ExcludedRunsCount    int    `json:"excluded_runs_count"`
	ExcludedReason       string `json:"excluded_reason,omitempty"`
}

// Scorecard is the publishable Phase 1 read-only field trial evaluation report.
type Scorecard struct {
	GeneratedAt             time.Time                `json:"generated_at"`
	RuleSetVersion          string                   `json:"rule_set_version"`
	CohortStage             CohortStage              `json:"cohort_stage"`
	Criteria                ScoringCriteria          `json:"criteria"`
	CriteriaFreezeValid     bool                     `json:"criteria_freeze_valid"`
	Status                  GateStatus               `json:"status"`
	Reasons                 []string                 `json:"reasons"`
	RepositoriesCount       int                      `json:"repositories_count"`
	FindingsSampled         int                      `json:"findings_sampled"`
	FindingsReviewed        int                      `json:"findings_reviewed"`
	ApplicableCorrect       int                      `json:"applicable_correct"`
	CorrectUnwanted         int                      `json:"correct_unwanted"`
	Incorrect               int                      `json:"incorrect"`
	Unsafe                  int                      `json:"unsafe"`
	InsufficientEvidence    int                      `json:"insufficient_evidence"`
	Pending                 int                      `json:"pending"`
	TotalExcludedRuns       int                      `json:"total_excluded_runs"`
	KnownCasesTotal         int                      `json:"known_cases_total"`
	KnownCasesDetected      int                      `json:"known_cases_detected"`
	NegativeControlsTotal   int                      `json:"negative_controls_total"`
	NegativeControlsPassed  int                      `json:"negative_controls_passed"`
	NegativeControlFailures int                      `json:"negative_control_failures"`
	MissingRejectionReasons int                      `json:"missing_rejection_reasons"`
	InvalidVerdicts         []string                 `json:"invalid_verdicts,omitempty"`
	BlockedRules            []domain.RuleID          `json:"blocked_rules"`
	AdvisoryRules           []domain.RuleID          `json:"advisory_rules"`
	ByRule                  []RuleScorecard          `json:"by_rule"`
	ByRepository            []RepoScorecard          `json:"by_repository"`
}

// Evaluate scores a TrialManifest strictly against its frozen criteria.
func Evaluate(m *TrialManifest) *Scorecard {
	frozenFloor := FrozenScoringCriteria()
	criteria := m.Criteria
	if criteria.MinReviewedFindings <= 0 {
		criteria = frozenFloor
	}
	criteriaMeetsFloor := criteria.MinReviewedFindings >= frozenFloor.MinReviewedFindings &&
		criteria.MinApplicableCorrect >= frozenFloor.MinApplicableCorrect &&
		criteria.MinKnownCases >= frozenFloor.MinKnownCases &&
		criteria.MinKnownDetected >= frozenFloor.MinKnownDetected &&
		criteria.MaxUnsafeAllowed <= frozenFloor.MaxUnsafeAllowed &&
		criteria.MaxNegativeControlFP <= frozenFloor.MaxNegativeControlFP

	sc := &Scorecard{
		GeneratedAt:         time.Now().UTC(),
		RuleSetVersion:      m.RuleSetVersion,
		CohortStage:         m.CohortStage,
		Criteria:            criteria,
		CriteriaFreezeValid: m.CriteriaFreezeHash != "" && m.CriteriaFreezeHash == m.ComputeFreezeHash() && criteriaMeetsFloor,
		RepositoriesCount:   len(m.Repositories),
		FindingsSampled:     len(m.Findings),
	}

	ruleMap := make(map[domain.RuleID]*RuleScorecard)
	ensureRule := func(id domain.RuleID, ver string) *RuleScorecard {
		rs := ruleMap[id]
		if rs == nil {
			if ver == "" && m.RuleVersions != nil {
				ver = m.RuleVersions[id]
			}
			if ver == "" {
				ver = m.RuleSetVersion
			}
			rs = &RuleScorecard{RuleID: id, RuleVersion: ver, Disposition: "active"}
			ruleMap[id] = rs
		}
		return rs
	}

	repoMap := make(map[string]*RepoScorecard)
	ensureRepo := func(name, sha string) *RepoScorecard {
		rp := repoMap[name]
		if rp == nil {
			rp = &RepoScorecard{Repository: name, SourceSHA: sha}
			repoMap[name] = rp
		}
		if rp.SourceSHA == "" && sha != "" {
			rp.SourceSHA = sha
		}
		return rp
	}

	// Deduplicate excluded runs across repo summaries and per-finding records so counts are never inflated.
	globalExcl := make(map[string]bool)
	repoExcl := make(map[string]map[string]bool)
	ruleExcl := make(map[domain.RuleID]map[string]bool)
	recordExcluded := func(repoName string, ruleID domain.RuleID, runs []ExcludedRun) {
		if repoExcl[repoName] == nil {
			repoExcl[repoName] = make(map[string]bool)
		}
		if ruleID != "" && ruleExcl[ruleID] == nil {
			ruleExcl[ruleID] = make(map[string]bool)
		}
		for idx, er := range runs {
			key := fmt.Sprintf("%s|%d|%s", repoName, er.RunID, er.Reason)
			if er.RunID == 0 {
				key = fmt.Sprintf("%s|idx-%d|%s", repoName, idx, er.Reason)
			}
			globalExcl[key] = true
			repoExcl[repoName][key] = true
			if ruleID != "" {
				ruleExcl[ruleID][key] = true
			}
		}
	}

	for _, r := range m.Repositories {
		rp := ensureRepo(r.Repository, r.SourceSHA)
		rp.WorkflowsTotal = r.WorkflowsTotal
		rp.ExcludedReason = r.ExcludedReason
		recordExcluded(r.Repository, "", r.ExcludedRuns)
	}

	for _, f := range m.Findings {
		rs := ensureRule(f.RuleID, f.RuleVersion)
		rp := ensureRepo(f.Repository, f.SourceSHA)
		rs.Sampled++
		rp.Sampled++
		recordExcluded(f.Repository, f.RuleID, f.ExcludedRuns)

		v := Verdict(strings.TrimSpace(string(f.Verdict)))
		if v == "" {
			v = VerdictPending
		}
		if !v.IsValid() {
			sc.InvalidVerdicts = append(sc.InvalidVerdicts, fmt.Sprintf("%s=%q", f.ID, f.Verdict))
			continue
		}
		switch v {
		case VerdictApplicableCorrect:
			sc.FindingsReviewed++
			sc.ApplicableCorrect++
			rs.Reviewed++
			rs.ApplicableCorrect++
			rp.Reviewed++
			rp.ApplicableCorrect++
		case VerdictCorrectUnwanted:
			sc.FindingsReviewed++
			sc.CorrectUnwanted++
			rs.Reviewed++
			rs.CorrectUnwanted++
			rp.Reviewed++
			rp.CorrectUnwanted++
			if strings.TrimSpace(f.RejectionReason) == "" {
				sc.MissingRejectionReasons++
			}
		case VerdictIncorrect:
			sc.FindingsReviewed++
			sc.Incorrect++
			rs.Reviewed++
			rs.Incorrect++
			rp.Reviewed++
			rp.Incorrect++
			if strings.TrimSpace(f.RejectionReason) == "" {
				sc.MissingRejectionReasons++
			}
		case VerdictUnsafe:
			sc.FindingsReviewed++
			sc.Unsafe++
			rs.Reviewed++
			rs.Unsafe++
			rp.Reviewed++
			rp.Unsafe++
			if strings.TrimSpace(f.RejectionReason) == "" {
				sc.MissingRejectionReasons++
			}
			rs.Disposition = "disabled"
			if f.HasCheckedDiff {
				rs.BlockReason = "unsafe checked edit recorded during field trial"
			} else {
				rs.BlockReason = "unsafe finding recorded during field trial"
			}
		case VerdictInsufficientEvidence:
			sc.FindingsReviewed++
			sc.InsufficientEvidence++
			rs.Reviewed++
			rs.InsufficientEvidence++
			rp.Reviewed++
			rp.InsufficientEvidence++
			if strings.TrimSpace(f.RejectionReason) == "" {
				sc.MissingRejectionReasons++
			}
		default:
			sc.Pending++
			rs.Pending++
			rp.Pending++
		}
	}

	for _, kc := range m.KnownCases {
		if strings.TrimSpace(kc.ExclusionReason) != "" {
			continue
		}
		sc.KnownCasesTotal++
		rs := ensureRule(kc.ExpectedRule, "")
		rs.KnownCasesTotal++
		if kc.Detected {
			sc.KnownCasesDetected++
			rs.KnownCasesDetected++
		}
	}

	for _, nc := range m.NegativeControls {
		sc.NegativeControlsTotal++
		if nc.Passed && len(nc.UnexpectedRules) == 0 {
			sc.NegativeControlsPassed++
		} else {
			sc.NegativeControlFailures++
			for _, ruleID := range nc.UnexpectedRules {
				rs := ensureRule(ruleID, "")
				rs.NegativeControlFPs++
				if rs.Disposition == "active" {
					rs.Disposition = "advisory"
					rs.BlockReason = "emitted patch on negative-control (no-patch) workflow"
				}
			}
		}
	}

	// Determine per-rule disposition (disable unsafe rules, keep low-precision rules advisory).
	ruleIDs := make([]string, 0, len(ruleMap))
	for id := range ruleMap {
		ruleIDs = append(ruleIDs, string(id))
	}
	sort.Strings(ruleIDs)
	sc.TotalExcludedRuns = len(globalExcl)
	for _, sID := range ruleIDs {
		rs := ruleMap[domain.RuleID(sID)]
		rs.ExcludedRunsCount = len(ruleExcl[rs.RuleID])
		if rs.Unsafe > criteria.MaxUnsafeAllowed {
			rs.Disposition = "disabled"
			sc.BlockedRules = append(sc.BlockedRules, rs.RuleID)
		} else if rs.Reviewed >= 5 && float64(rs.ApplicableCorrect)/float64(rs.Reviewed) < 0.90 {
			rs.Disposition = "advisory"
			if rs.BlockReason == "" {
				rs.BlockReason = fmt.Sprintf("precision below 90%% (%d/%d applicable & correct)", rs.ApplicableCorrect, rs.Reviewed)
			}
			sc.AdvisoryRules = append(sc.AdvisoryRules, rs.RuleID)
		} else if rs.Disposition == "advisory" {
			sc.AdvisoryRules = append(sc.AdvisoryRules, rs.RuleID)
		}
		sc.ByRule = append(sc.ByRule, *rs)
	}

	repoNames := make([]string, 0, len(repoMap))
	for name := range repoMap {
		repoNames = append(repoNames, name)
	}
	sort.Strings(repoNames)
	for _, name := range repoNames {
		rp := repoMap[name]
		rp.ExcludedRunsCount = len(repoExcl[name])
		sc.ByRepository = append(sc.ByRepository, *rp)
	}

	// Final Gate Decision:
	// 1. Tampered/missing criteria freeze, invalid verdict strings, unsafe edits, or negative-control failures FAIL immediately.
	// 2. Samples smaller than 50 reviewed findings or 20 known eligible cases (or missing rejection reasons) remain INCONCLUSIVE.
	// 3. Full samples must hit >= 45/50 applicable & correct AND >= 16/20 known detected to PASS.
	if !sc.CriteriaFreezeValid {
		sc.Status = GateFail
		sc.Reasons = append(sc.Reasons, "scoring criteria or rule versions missing, weakened below Phase 1 floor, or modified after freeze hash was recorded")
		return sc
	}
	if len(sc.InvalidVerdicts) > 0 {
		sc.Status = GateFail
		sc.Reasons = append(sc.Reasons, fmt.Sprintf("unrecognized verdict value(s): %s", strings.Join(sc.InvalidVerdicts, ", ")))
		return sc
	}
	if sc.Unsafe > criteria.MaxUnsafeAllowed {
		sc.Status = GateFail
		sc.Reasons = append(sc.Reasons, fmt.Sprintf("%d unsafe finding(s) detected; blocked rules: %v", sc.Unsafe, sc.BlockedRules))
	}
	if sc.NegativeControlFailures > criteria.MaxNegativeControlFP {
		sc.Status = GateFail
		sc.Reasons = append(sc.Reasons, fmt.Sprintf("%d negative-control workflow(s) received unexpected patches", sc.NegativeControlFailures))
	}
	if sc.Status == GateFail {
		return sc
	}

	if sc.FindingsReviewed < criteria.MinReviewedFindings || sc.KnownCasesTotal < criteria.MinKnownCases || sc.MissingRejectionReasons > 0 {
		sc.Status = GateInconclusive
		if sc.FindingsReviewed < criteria.MinReviewedFindings {
			sc.Reasons = append(sc.Reasons, fmt.Sprintf("reviewed findings sample too small (%d/%d required)", sc.FindingsReviewed, criteria.MinReviewedFindings))
		}
		if sc.KnownCasesTotal < criteria.MinKnownCases {
			sc.Reasons = append(sc.Reasons, fmt.Sprintf("known eligible cases sample too small (%d/%d required)", sc.KnownCasesTotal, criteria.MinKnownCases))
		}
		if sc.MissingRejectionReasons > 0 {
			sc.Reasons = append(sc.Reasons, fmt.Sprintf("%d rejected finding(s) missing required rejection_reason", sc.MissingRejectionReasons))
		}
		return sc
	}

	passedPrecision := sc.ApplicableCorrect >= criteria.MinApplicableCorrect
	passedRecall := sc.KnownCasesDetected >= criteria.MinKnownDetected
	if !passedPrecision || !passedRecall {
		sc.Status = GateFail
		if !passedPrecision {
			sc.Reasons = append(sc.Reasons, fmt.Sprintf("applicable & technically correct findings below threshold (%d/%d, required >= %d/%d)",
				sc.ApplicableCorrect, sc.FindingsReviewed, criteria.MinApplicableCorrect, criteria.MinReviewedFindings))
		}
		if !passedRecall {
			sc.Reasons = append(sc.Reasons, fmt.Sprintf("known eligible cases detected below threshold (%d/%d, required >= %d/%d)",
				sc.KnownCasesDetected, sc.KnownCasesTotal, criteria.MinKnownDetected, criteria.MinKnownCases))
		}
		return sc
	}

	sc.Status = GatePass
	sc.Reasons = append(sc.Reasons, fmt.Sprintf("PASS: %d/%d applicable & correct findings (>= %d), %d/%d known eligible cases detected (>= %d), 0 unsafe edits, %d/%d negative controls clean",
		sc.ApplicableCorrect, sc.FindingsReviewed, criteria.MinApplicableCorrect,
		sc.KnownCasesDetected, sc.KnownCasesTotal, criteria.MinKnownDetected,
		sc.NegativeControlsPassed, sc.NegativeControlsTotal))
	return sc
}

// ApplyGateDecisions enforces field-trial safety outcomes directly onto an analyzer.Engine:
// unsafe rules are hard-disabled, and low-precision/noisy rules are demoted to advisory-only.
func ApplyGateDecisions(ae *analyzer.Engine, sc *Scorecard) {
	if ae == nil || sc == nil {
		return
	}
	for _, r := range sc.BlockedRules {
		ae.SetRuleDisabled(r, true)
		ae.SetRuleDemoted(r, true)
	}
	for _, r := range sc.AdvisoryRules {
		ae.SetRuleDemoted(r, true)
	}
}

// RenderMarkdown formats a publishable field-trial scorecard showing counts by rule and repository,
// including exclusions, verdict breakdowns, and blocked/advisory rules.
func RenderMarkdown(sc *Scorecard) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# TrimCI Read-Only Field Trial Scorecard — **%s**\n\n", sc.Status)
	fmt.Fprintf(&b, "- **Rule Set Version:** `%s`\n", sc.RuleSetVersion)
	fmt.Fprintf(&b, "- **Cohort Stage:** `%s` (%d repositories)\n", sc.CohortStage, sc.RepositoriesCount)
	fmt.Fprintf(&b, "- **Criteria Freeze Valid:** `%v`\n", sc.CriteriaFreezeValid)
	fmt.Fprintf(&b, "- **Precision Gate:** `%d / %d` applicable & technically correct (required `>= %d / %d`)\n",
		sc.ApplicableCorrect, sc.FindingsReviewed, sc.Criteria.MinApplicableCorrect, sc.Criteria.MinReviewedFindings)
	fmt.Fprintf(&b, "- **Recall Gate (Known Cases):** `%d / %d` detected (required `>= %d / %d`)\n",
		sc.KnownCasesDetected, sc.KnownCasesTotal, sc.Criteria.MinKnownDetected, sc.Criteria.MinKnownCases)
	fmt.Fprintf(&b, "- **Negative Controls (No-Patch Workflows):** `%d / %d` passed\n", sc.NegativeControlsPassed, sc.NegativeControlsTotal)
	fmt.Fprintf(&b, "- **Verdict Breakdown:** applicable_correct=%d, correct_unwanted=%d, incorrect=%d, unsafe=%d, insufficient_evidence=%d, pending=%d\n",
		sc.ApplicableCorrect, sc.CorrectUnwanted, sc.Incorrect, sc.Unsafe, sc.InsufficientEvidence, sc.Pending)
	fmt.Fprintf(&b, "- **Excluded Runs Recorded:** %d\n\n", sc.TotalExcludedRuns)

	if len(sc.Reasons) > 0 {
		b.WriteString("## Gate Decision\n\n")
		for _, r := range sc.Reasons {
			fmt.Fprintf(&b, "- %s\n", r)
		}
		b.WriteString("\n")
	}

	if len(sc.BlockedRules) > 0 || len(sc.AdvisoryRules) > 0 {
		b.WriteString("## Rule Safety Controls\n\n")
		if len(sc.BlockedRules) > 0 {
			fmt.Fprintf(&b, "- **Disabled (Unsafe / Blocked):** %v\n", sc.BlockedRules)
		}
		if len(sc.AdvisoryRules) > 0 {
			fmt.Fprintf(&b, "- **Advisory Only (Demoted):** %v\n", sc.AdvisoryRules)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Counts by Rule (Including Exclusions)\n\n")
	b.WriteString("| Rule | Version | Sampled | Reviewed | Applicable | Unwanted | Incorrect | Unsafe | Insuff. Evid. | Known Recall | Excluded Runs | Disposition |\n")
	b.WriteString("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
	for _, r := range sc.ByRule {
		recall := "—"
		if r.KnownCasesTotal > 0 {
			recall = fmt.Sprintf("%d/%d", r.KnownCasesDetected, r.KnownCasesTotal)
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %d | %d | %d | %d | %d | %s | %d | `%s` |\n",
			r.RuleID, r.RuleVersion, r.Sampled, r.Reviewed, r.ApplicableCorrect, r.CorrectUnwanted,
			r.Incorrect, r.Unsafe, r.InsufficientEvidence, recall, r.ExcludedRunsCount, r.Disposition)
	}
	b.WriteString("\n")

	b.WriteString("## Counts by Repository (Including Exclusions)\n\n")
	b.WriteString("| Repository | Source SHA | Workflows | Sampled | Reviewed | Applicable | Unwanted | Incorrect | Unsafe | Excluded Runs |\n")
	b.WriteString("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, rp := range sc.ByRepository {
		sha := rp.SourceSHA
		if len(sha) > 10 {
			sha = sha[:10]
		}
		if sha == "" {
			sha = "unknown"
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %d | %d | %d | %d | %d | %d |\n",
			rp.Repository, sha, rp.WorkflowsTotal, rp.Sampled, rp.Reviewed, rp.ApplicableCorrect,
			rp.CorrectUnwanted, rp.Incorrect, rp.Unsafe, rp.ExcludedRunsCount)
	}
	return b.String()
}
