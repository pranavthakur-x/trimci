package ledger

import (
	"github.com/trimci/trimci/internal/domain"
	"testing"
)

func TestAggregateRunCostsExcludesIncompleteRuns(t *testing.T) {
	jobs := []domain.WorkflowJob{
		{RunID: 1, Conclusion: "success", DurationSeconds: 60, RateKnown: true, EstimatedCostUSD: 1},
		{RunID: 1, Conclusion: "success", DurationSeconds: 60},
		{RunID: 2, Conclusion: "success", DurationSeconds: 60, RateKnown: true, EstimatedCostUSD: .5},
	}
	costs := aggregateValidRunCosts(jobs)
	if len(costs) != 1 || costs[0] != .5 {
		t.Fatalf("incomplete run used: %v", costs)
	}
}
