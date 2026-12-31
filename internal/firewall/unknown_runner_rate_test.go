package firewall

import (
	"context"
	"testing"

	"github.com/trimci/trimci/internal/domain"
)

func TestRunnerChangeDoesNotPriceUnknownTarget(t *testing.T) {
	p := Projection{Jobs: []JobCost{{Job: "test", Runner: "macos-latest", Copies: 1, Rate: .062}}}
	f := domain.Finding{JobID: "test"}
	f.Patch.CurrentRunner = "macos-latest"
	f.Patch.RecommendedRunner = "unknown-runner"
	if got := p.PriceRunnerChange(context.Background(), Scenario{MonthlyRuns: 100, MinutesPerJob: 5}, f); got != 0 {
		t.Fatalf("unknown target produced savings: %v", got)
	}
}
