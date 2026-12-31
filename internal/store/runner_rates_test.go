package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
)

func TestMemoryJobReadRefreshesLegacyRates(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	cfg := domain.DefaultRepoConfig()
	cfg.CustomRunnerRatesPerMin = map[string]float64{"free-pool": 0}
	repo := domain.Repository{ID: 5, IsPrivate: true, Config: cfg}
	if err := st.UpsertRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	jobs := []domain.WorkflowJob{
		{ID: 1, RepoID: 5, RunnerLabels: []string{"unrecognized"}, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06},
		{ID: 2, RepoID: 5, RunnerLabels: []string{"free-pool"}, BilledMinutes: 10},
		{ID: 4, RepoID: 5, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06},
		{ID: 3, RepoID: 5, RunnerLabels: []string{"ubuntu-latest"}, BilledMinutes: 10},
	}
	if err := st.RecordWorkflowJobs(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListWorkflowJobs(ctx, 5, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].RateKnown || got[0].EstimatedCostUSD != 0 || !got[1].RateKnown || got[1].EstimatedCostUSD != 0 || got[2].RateKnown || got[2].EstimatedCostUSD != 0 || !got[3].RateKnown || got[3].EstimatedCostUSD != .06 {
		t.Fatalf("jobs: %+v", got)
	}
}

func TestPostgresJobReadRefreshesLegacyRates(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := t.Context()
	db, err := NewPostgresStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := time.Now().UnixNano()
	org := fmt.Sprintf("rate-%d", id)
	if err = db.UpsertOrganization(ctx, domain.Organization{ID: org, GitHubOrgID: id, Login: org}); err != nil {
		t.Fatal(err)
	}
	defer db.Pool().Exec(ctx, "DELETE FROM organizations WHERE id=$1", org)
	if err = db.UpsertInstallation(ctx, domain.Installation{ID: id, OrgID: org}); err != nil {
		t.Fatal(err)
	}
	cfg := domain.DefaultRepoConfig()
	cfg.CustomRunnerRatesPerMin = map[string]float64{"free-pool": 0}
	if err = db.UpsertRepository(ctx, domain.Repository{ID: id, InstallationID: id, FullName: org + "/repo", Config: cfg, IsPrivate: false}); err != nil {
		t.Fatal(err)
	}
	defer db.Pool().Exec(ctx, "DELETE FROM workflow_jobs WHERE repo_id=$1", id)
	now := time.Now().UTC()
	jobs := []domain.WorkflowJob{
		{ID: id + 1, RepoID: id, StartedAt: now, CompletedAt: now, RunnerLabels: []string{"unrecognized"}, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06},
		{ID: id + 2, RepoID: id, StartedAt: now, CompletedAt: now, RunnerLabels: []string{"free-pool"}, BilledMinutes: 10},
		{ID: id + 3, RepoID: id, StartedAt: now, CompletedAt: now, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06},
		{ID: id + 4, RepoID: id, StartedAt: now, CompletedAt: now, RunnerLabels: []string{"ubuntu-latest"}, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06},
	}
	if err = db.RecordWorkflowJobs(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	got, err := db.ListWorkflowJobs(ctx, id, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]domain.WorkflowJob{}
	for _, j := range got {
		byID[j.ID] = j
	}
	if len(got) != 4 || byID[id+1].RateKnown || byID[id+1].EstimatedCostUSD != 0 || !byID[id+2].RateKnown || byID[id+2].EstimatedCostUSD != 0 || byID[id+3].RateKnown || byID[id+3].EstimatedCostUSD != 0 || !byID[id+4].RateKnown || byID[id+4].EstimatedCostUSD != 0 {
		t.Fatalf("jobs: %+v", got)
	}
}

func TestStoredMissingLabelsDoNotTrustLegacyRate(t *testing.T) {
	ctx := t.Context()
	st := NewMemoryStore()
	if err := st.UpsertRepository(ctx, domain.Repository{ID: 17, IsPrivate: true}); err != nil {
		t.Fatal(err)
	}
	j := domain.WorkflowJob{ID: 1, RepoID: 17, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06}
	if err := st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{j}); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListWorkflowJobs(ctx, 17, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RateKnown || got[0].RatePerMinUSD != 0 || got[0].EstimatedCostUSD != 0 {
		t.Fatalf("missing labels: %+v", got)
	}
}
