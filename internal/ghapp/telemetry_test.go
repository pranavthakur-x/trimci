package ghapp

import (
	"github.com/trimci/trimci/internal/domain"
	"testing"
)

func TestWorkflowTelemetrySeparatesIdenticallyNamedJobs(t *testing.T) {
	wf := domain.WorkflowFile{Path: ".github/workflows/ci.yml", GitHubWorkflowID: 44}
	runs, jobs, events := workflowTelemetry(
		[]domain.WorkflowRun{
			{ID: 1, WorkflowPath: wf.Path},
			{ID: 2, WorkflowPath: ".github/workflows/release.yml", WorkflowID: 44},
			{ID: 3, WorkflowID: 44},
			{ID: 4},
		},
		[]domain.WorkflowJob{
			{ID: 10, RunID: 1, Name: "build"}, {ID: 20, RunID: 2, Name: "build"}, {ID: 30, RunID: 3, Name: "build"}, {ID: 40, RunID: 4, Name: "build"},
		},
		[]domain.CacheEvent{{JobID: 20}, {JobID: 30}}, wf)
	if len(runs) != 2 || len(jobs) != 2 || jobs[0].ID != 10 || jobs[1].ID != 30 || len(events) != 1 || events[0].JobID != 30 {
		t.Fatalf("incorrectly attributed telemetry: %v %v %v", runs, jobs, events)
	}
}
