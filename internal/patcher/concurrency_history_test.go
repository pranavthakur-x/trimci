package patcher_test

import (
	"testing"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/patcher"
)

func TestConcurrencyPatchRejectsHistoricalReview(t *testing.T) {
	raw := []byte("on: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n")
	finding := domain.Finding{RuleID: domain.RuleConcurrencyCancel, Patch: domain.PatchSpec{RuleID: domain.RuleConcurrencyCancel}, Evidence: domain.Evidence{Replay: &domain.ConcurrencyReplay{ReviewReason: "Recorded cleanup needs review."}}}
	_, err := patcher.NewEngine(analyzer.NewDefaultEngine()).PatchAndVerify(t.Context(), domain.Repository{}, domain.WorkflowFile{Path: "ci.yml", RawYAML: raw}, finding)
	if err == nil {
		t.Fatal("manual historical evidence must prevent a checked patch")
	}
}

func TestConcurrencyPatchRejectsUnassessedPositiveReplay(t *testing.T) {
	raw := []byte("on: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n")
	finding := domain.Finding{RuleID: domain.RuleConcurrencyCancel, Patch: domain.PatchSpec{RuleID: domain.RuleConcurrencyCancel}, Evidence: domain.Evidence{Replay: &domain.ConcurrencyReplay{Overlaps: 1}}}
	_, err := patcher.NewEngine(analyzer.NewDefaultEngine()).PatchAndVerify(t.Context(), domain.Repository{}, domain.WorkflowFile{Path: "ci.yml", RawYAML: raw}, finding)
	if err == nil {
		t.Fatal("unassessed positive history must prevent a checked patch")
	}
}
