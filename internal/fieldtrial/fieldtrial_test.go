package fieldtrial

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
)

func makeFullManifest(applicable, unwanted, incorrect, unsafeCount, insufficient, knownTotal, knownDetected int) *TrialManifest {
	m := &TrialManifest{
		RuleSetVersion: DefaultRuleSetVersion,
		RuleVersions:   FrozenRuleVersions(),
		Criteria:       FrozenScoringCriteria(),
		CohortStage:    StageBroad,
		ReadOnly:       true,
	}
	m.CriteriaFreezeHash = m.ComputeFreezeHash()
	m.Repositories = []RepoSample{
		{
			Repository:      "acme/repo-a",
			SourceSHA:       "abc1234567890",
			WorkflowsTotal:  2,
			FindingsTotal:   applicable + unwanted + incorrect + unsafeCount + insufficient,
			FindingsSampled: applicable + unwanted + incorrect + unsafeCount + insufficient,
			ExcludedRuns:    []ExcludedRun{{RunID: 9001, Event: "pull_request", Reason: "fork pull request excluded"}},
		},
	}

	addFinding := func(idx int, rule domain.RuleID, v Verdict, reason string, checkedDiff bool) {
		m.Findings = append(m.Findings, FindingRecord{
			ID:              "find_" + string(rune('a'+(idx%26))),
			RankInRepo:      idx + 1,
			Repository:      "acme/repo-a",
			SourceSHA:       "abc1234567890",
			WorkflowPath:    ".github/workflows/ci.yml",
			JobID:           "test",
			RuleID:          rule,
			RuleVersion:     DefaultRuleSetVersion,
			HasCheckedDiff:  checkedDiff,
			EvidenceLinks:   []string{"https://github.com/acme/repo-a/blob/abc1234567890/.github/workflows/ci.yml"},
			ExpectedRisk:    ExpectedRiskForRule(rule),
			Verdict:         v,
			RejectionReason: reason,
		})
	}

	idx := 0
	for i := 0; i < applicable; i++ {
		addFinding(idx, domain.RuleMissingDepCache, VerdictApplicableCorrect, "", true)
		idx++
	}
	for i := 0; i < unwanted; i++ {
		addFinding(idx, domain.RuleArtifactRetentionBloat, VerdictCorrectUnwanted, "team keeps 90d artifacts for QA", true)
		idx++
	}
	for i := 0; i < incorrect; i++ {
		addFinding(idx, domain.RuleMissingPathFilters, VerdictIncorrect, "docs build runs inside CI", true)
		idx++
	}
	for i := 0; i < unsafeCount; i++ {
		addFinding(idx, domain.RuleShallowCheckoutOpt, VerdictUnsafe, "shallow clone broke git describe", true)
		idx++
	}
	for i := 0; i < insufficient; i++ {
		addFinding(idx, domain.RuleOversizedRunnerRightsize, VerdictInsufficientEvidence, "missing CPU probe data", true)
		idx++
	}

	for i := 0; i < knownTotal; i++ {
		m.KnownCases = append(m.KnownCases, KnownCase{
			ID:           "KC",
			Repository:   "acme/repo-a",
			WorkflowPath: ".github/workflows/ci.yml",
			ExpectedRule: domain.RuleMissingDepCache,
			Detected:     i < knownDetected,
		})
	}
	m.NegativeControls = []NegativeControl{
		{ID: "NC-1", Repository: "acme/terraform", WorkflowPath: ".github/workflows/deploy.yml", ReasonNoPatch: "stateful deploy", Passed: true},
	}
	return m
}

func TestEvaluateThresholdsAndInconclusiveSmallSample(t *testing.T) {
	// 49/49 reviewed (< 50 required) MUST remain INCONCLUSIVE.
	small := makeFullManifest(49, 0, 0, 0, 0, 20, 20)
	scSmall := Evaluate(small)
	if scSmall.Status != GateInconclusive {
		t.Fatalf("49 reviewed findings status = %s, want INCONCLUSIVE", scSmall.Status)
	}

	// 50/50 reviewed but only 19 known cases (< 20 required) MUST remain INCONCLUSIVE.
	smallKnown := makeFullManifest(50, 0, 0, 0, 0, 19, 19)
	if sc := Evaluate(smallKnown); sc.Status != GateInconclusive {
		t.Fatalf("19 known cases status = %s, want INCONCLUSIVE", sc.Status)
	}

	// Exact boundary: 45/50 applicable & correct + 16/20 known detected -> PASS!
	passM := makeFullManifest(45, 2, 2, 0, 1, 20, 16)
	scPass := Evaluate(passM)
	if scPass.Status != GatePass {
		t.Fatalf("45/50 + 16/20 status = %s (reasons=%v), want PASS", scPass.Status, scPass.Reasons)
	}
	if scPass.CorrectUnwanted != 2 || scPass.Incorrect != 2 || scPass.InsufficientEvidence != 1 {
		t.Fatalf("verdicts not separated properly: %+v", scPass)
	}

	// 44/50 applicable & correct -> FAIL!
	failPrec := makeFullManifest(44, 3, 2, 0, 1, 20, 18)
	if sc := Evaluate(failPrec); sc.Status != GateFail {
		t.Fatalf("44/50 status = %s, want FAIL", sc.Status)
	}

	// 15/20 known detected -> FAIL!
	failRec := makeFullManifest(48, 2, 0, 0, 0, 20, 15)
	if sc := Evaluate(failRec); sc.Status != GateFail {
		t.Fatalf("15/20 recall status = %s, want FAIL", sc.Status)
	}
}

func TestUnsafeCheckedEditBlocksRuleAndDisablesInEngine(t *testing.T) {
	// Even with 49/50 applicable & 20/20 recall, 1 unsafe checked edit MUST FAIL and block that rule.
	m := makeFullManifest(49, 0, 0, 1, 0, 20, 20)
	sc := Evaluate(m)
	if sc.Status != GateFail {
		t.Fatalf("unsafe finding status = %s, want FAIL", sc.Status)
	}
	if len(sc.BlockedRules) != 1 || sc.BlockedRules[0] != domain.RuleShallowCheckoutOpt {
		t.Fatalf("BlockedRules = %v, want [SHALLOW_CHECKOUT_OPTIMIZATION]", sc.BlockedRules)
	}

	ae := analyzer.NewDefaultEngine()
	ApplyGateDecisions(ae, sc)
	if !ae.IsRuleDisabled(domain.RuleShallowCheckoutOpt) || !ae.IsRuleDemoted(domain.RuleShallowCheckoutOpt) {
		t.Fatalf("expected ApplyGateDecisions to disable and demote unsafe rule")
	}

	// Tampering with frozen criteria after freeze hash must FAIL.
	tampered := makeFullManifest(50, 0, 0, 0, 0, 20, 20)
	tampered.Criteria.MinApplicableCorrect = 10
	scTampered := Evaluate(tampered)
	if scTampered.Status != GateFail || scTampered.CriteriaFreezeValid {
		t.Fatalf("expected tampered criteria to fail freeze check, status=%s valid=%v", scTampered.Status, scTampered.CriteriaFreezeValid)
	}

	// Stripping CriteriaFreezeHash or weakening criteria WITH recomputed hash below Phase 1 floor must also FAIL.
	weakened := makeFullManifest(50, 0, 0, 0, 0, 20, 20)
	weakened.Criteria.MinApplicableCorrect = 10
	weakened.CriteriaFreezeHash = weakened.ComputeFreezeHash()
	if scWeak := Evaluate(weakened); scWeak.Status != GateFail || scWeak.CriteriaFreezeValid {
		t.Fatalf("expected weakened criteria below Phase 1 floor to fail, status=%s", scWeak.Status)
	}

	// Typo in maintainer verdict must FAIL explicitly rather than silently counting as pending.
	typoM := makeFullManifest(49, 0, 0, 0, 0, 20, 20)
	typoM.Findings = append(typoM.Findings, FindingRecord{
		ID:         "find_typo",
		Repository: "acme/repo-a",
		RuleID:     domain.RuleMissingDepCache,
		Verdict:    Verdict("aplicable_correct"),
	})
	if scTypo := Evaluate(typoM); scTypo.Status != GateFail || len(scTypo.InvalidVerdicts) != 1 {
		t.Fatalf("expected typo verdict to fail, got status=%s invalid=%v", scTypo.Status, scTypo.InvalidVerdicts)
	}

	// Rejected finding without rejection_reason must remain INCONCLUSIVE (never PASS).
	missingReasonM := makeFullManifest(46, 0, 0, 0, 0, 20, 20)
	for i := 0; i < 4; i++ {
		missingReasonM.Findings = append(missingReasonM.Findings, FindingRecord{
			ID:              "find_noreason",
			Repository:      "acme/repo-a",
			RuleID:          domain.RuleArtifactRetentionBloat,
			Verdict:         VerdictCorrectUnwanted,
			RejectionReason: "",
		})
	}
	if scNoReason := Evaluate(missingReasonM); scNoReason.Status != GateInconclusive || scNoReason.MissingRejectionReasons != 4 {
		t.Fatalf("expected missing rejection reason to be INCONCLUSIVE, got status=%s missing=%d", scNoReason.Status, scNoReason.MissingRejectionReasons)
	}
}

func TestRunLocalCorpusProgressiveStagesAndScorecard(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "testdata", "fieldtrial")
	ctx := context.Background()

	// Stage 1: single repository
	m1, err := RunLocalCorpus(ctx, corpusDir, RunOptions{Stage: StageSingle, MaxRepos: 1, TopPerRepo: 5})
	if err != nil {
		t.Fatalf("Stage 1 RunLocalCorpus: %v", err)
	}
	if len(m1.Repositories) != 1 || m1.CohortStage != StageSingle || !m1.ReadOnly {
		t.Fatalf("unexpected Stage 1 manifest: repos=%d stage=%s readOnly=%v", len(m1.Repositories), m1.CohortStage, m1.ReadOnly)
	}

	// Stage 2: three repositories
	m3, err := RunLocalCorpus(ctx, corpusDir, RunOptions{Stage: StageThree, MaxRepos: 3, TopPerRepo: 5})
	if err != nil {
		t.Fatalf("Stage 2 RunLocalCorpus: %v", err)
	}
	if len(m3.Repositories) != 3 || m3.CohortStage != StageThree {
		t.Fatalf("unexpected Stage 2 manifest: repos=%d stage=%s", len(m3.Repositories), m3.CohortStage)
	}

	// Stage 3: full 27-repository corpus (20 known cases + 7 negative controls)
	mAll, err := RunLocalCorpus(ctx, corpusDir, RunOptions{Stage: StageBroad, TopPerRepo: 10})
	if err != nil {
		t.Fatalf("Stage 3 RunLocalCorpus: %v", err)
	}
	if len(mAll.Repositories) < 20 {
		t.Fatalf("expected >= 20 repositories in full corpus, got %d", len(mAll.Repositories))
	}
	sc := Evaluate(mAll)
	if !sc.CriteriaFreezeValid {
		t.Fatalf("expected valid criteria freeze hash")
	}
	if sc.KnownCasesTotal != 20 || sc.KnownCasesDetected < 16 {
		t.Fatalf("expected >= 16/20 known eligible cases detected, got %d/%d", sc.KnownCasesDetected, sc.KnownCasesTotal)
	}
	if sc.NegativeControlsTotal != 7 || sc.NegativeControlFailures != 0 {
		t.Fatalf("expected 7/7 negative controls clean, got failures=%d/%d", sc.NegativeControlFailures, sc.NegativeControlsTotal)
	}
	// Because maintainer verdicts are still pending, full corpus score MUST be INCONCLUSIVE (never auto-pass without human review).
	if sc.Status != GateInconclusive {
		t.Fatalf("unreviewed manifest status = %s, want INCONCLUSIVE", sc.Status)
	}
	if sc.TotalExcludedRuns != 2 {
		t.Fatalf("expected exactly 2 deduplicated excluded runs (fork PR + rerun attempt), got %d", sc.TotalExcludedRuns)
	}

	md := RenderMarkdown(sc)
	for _, want := range []string{"Counts by Rule (Including Exclusions)", "Counts by Repository (Including Exclusions)", "INCONCLUSIVE", "acme/payments-core"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown scorecard missing %q", want)
		}
	}
}
