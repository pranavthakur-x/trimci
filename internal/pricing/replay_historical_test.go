package pricing_test

import (
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

func TestReplayPreservesCleanupObservationWithoutEstimate(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	runs := []domain.WorkflowRun{{ID: 1, RepoID: 1, WorkflowID: 2, PRNumber: 3, HeadSHA: "a", CreatedAt: start, CompletedAt: start.Add(10 * time.Minute), Event: "pull_request", RunAttempt: 1}, {ID: 2, RepoID: 1, WorkflowID: 2, PRNumber: 3, HeadSHA: "b", CreatedAt: start.Add(2 * time.Minute), CompletedAt: start.Add(12 * time.Minute), Event: "pull_request", RunAttempt: 1}}
	jobs := map[int64][]domain.WorkflowJob{1: {{ID: 3, RunID: 1, RepoID: 1, WorkflowID: 2, RunAttempt: 1, Name: "test", StartedAt: start, CompletedAt: start.Add(10 * time.Minute), Steps: []domain.JobStep{{Name: "Cleanup environment"}}}}}
	for _, tc := range []struct {
		name   string
		manual bool
	}{
		{"Cleanup environment", true}, {"cleanup_environment", true}, {"post_cleanup", true},
		{"tear_down", true}, {"post-cleanup", true}, {"Post actions/checkout", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs[1][0].Steps[0].Name = tc.name
			r := pricing.SimulateConcurrencyCancellation(t.Context(), runs, jobs)
			if r.Seconds != 480 || (r.RoundedMinutes == nil) != tc.manual || (r.ReviewReason != "") != tc.manual {
				t.Fatalf("unexpected replay: %+v", r)
			}
		})
	}
}
