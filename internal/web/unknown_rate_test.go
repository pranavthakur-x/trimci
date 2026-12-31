package web

import (
	"context"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

func TestUsageUnknownRatesRemainPartial(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	repo := domain.Repository{IsPrivate: true, Config: domain.RepoConfig{CustomRunnerRatesPerMin: map[string]float64{"custom-free": 0}}}
	jobs := []domain.WorkflowJob{
		{RunnerLabels: []string{"ubuntu-latest"}, BilledMinutes: 10, StartedAt: now},
		{RunnerLabels: []string{"unknown"}, BilledMinutes: 5, RatePerMinUSD: .006, EstimatedCostUSD: .03, StartedAt: now},
		{RunnerLabels: []string{"custom-free"}, BilledMinutes: 3, StartedAt: now},
	}
	pricing.ResolveJobRates(context.Background(), repo, jobs)
	days := recentUsage(now, jobs)
	last := days[len(days)-1]
	if last.JobCount != 3 || last.Minutes != 18 || last.UnknownRateJobs != 1 || last.Cost != .06 {
		t.Fatalf("usage: %+v", last)
	}
	if _, ok := completeBillingDays(jobs)[now.Format(time.DateOnly)]; ok {
		t.Fatal("incomplete day was used for billing reconciliation")
	}
}

func TestCompleteBillingDaysKeepKnownFreeAndExcludeUnknown(t *testing.T) {
	day := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	jobs := []domain.WorkflowJob{{StartedAt: day, RateKnown: true, EstimatedCostUSD: 1}, {StartedAt: day, RateKnown: false}, {StartedAt: day.Add(-24 * time.Hour), RateKnown: true}}
	days := completeBillingDays(jobs)
	if _, ok := days[day.Format(time.DateOnly)]; ok {
		t.Fatal("included an incomplete day")
	}
	if value, ok := days[day.Add(-24*time.Hour).Format(time.DateOnly)]; !ok || value != 0 {
		t.Fatalf("lost known-free day: %v", days)
	}
}
