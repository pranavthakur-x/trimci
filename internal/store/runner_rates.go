package store

import (
	"context"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

// Orphaned telemetry has no repository settings with which to verify labels.
func invalidateUnverifiedRates(ctx context.Context, jobs []domain.WorkflowJob) {
	for i := range jobs {
		if len(jobs[i].RunnerLabels) > 0 {
			jobs[i].RateKnown = false
			jobs[i].RatePerMinUSD, jobs[i].EstimatedCostUSD = 0, 0
		} else {
			pricing.ResolveJobRates(ctx, domain.Repository{}, jobs[i:i+1])
		}
	}
}
