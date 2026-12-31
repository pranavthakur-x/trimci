package store_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/store"
)

func TestWorkflowSnapshotMemory(t *testing.T) { checkSnapshot(t, store.NewMemoryStore(), 1) }

func TestWorkflowSnapshotPostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := t.Context()
	db, err := store.NewPostgresStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := time.Now().UnixNano()
	org := fmt.Sprintf("snapshot-%d", id)
	if err := db.UpsertOrganization(ctx, domain.Organization{ID: org, GitHubOrgID: id, Login: org}); err != nil {
		t.Fatal(err)
	}
	defer db.Pool().Exec(ctx, "DELETE FROM organizations WHERE id=$1", org)
	if err := db.UpsertInstallation(ctx, domain.Installation{OrgID: org, ID: id}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertRepository(ctx, domain.Repository{ID: id, InstallationID: id, FullName: org + "/app"}); err != nil {
		t.Fatal(err)
	}
	defer db.Pool().Exec(ctx, "DELETE FROM workflow_jobs WHERE repo_id=$1", id)
	checkSnapshot(t, db, id)
}

func checkSnapshot(t *testing.T, st store.Store, id int64) {
	checkCancellationReconciliation(t, st, id)
	checkProfilePersistence(t, st, id)
	t.Helper()
	ctx := t.Context()
	files := []domain.WorkflowFile{{Path: "ci.yml", RawYAML: []byte("old"), ActionLocks: map[string]string{"action": "old"}}, {Path: "remove.yml", RawYAML: []byte("old")}}
	if err := st.ReplaceWorkflowFiles(ctx, id, files); err != nil {
		t.Fatal(err)
	}
	files[0].ActionLocks["action"] = "updated"
	stored, err := st.ListWorkflowFiles(ctx, id)
	if err != nil || len(stored) != 2 || stored[0].ActionLocks["action"] != "old" {
		t.Fatalf("expected isolated snapshot %v %v", stored, err)
	}
	if err := st.ReplaceWorkflowFiles(ctx, id, files[:1]); err != nil {
		t.Fatal(err)
	}
	stored, err = st.ListWorkflowFiles(ctx, id)
	if err != nil || len(stored) != 1 || stored[0].ActionLocks["action"] != "updated" {
		t.Fatalf("replacement failed %v %v", stored, err)
	}
	if err := st.ReplaceWorkflowFiles(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	stored, err = st.ListWorkflowFiles(ctx, id)
	if err != nil || len(stored) != 0 {
		t.Fatalf("stale workflows %v %v", stored, err)
	}
}

func checkProfilePersistence(t *testing.T, st store.Store, repoID int64) {
	t.Helper()
	ctx := t.Context()
	start := time.Now().UTC().Add(-time.Hour)
	j := domain.WorkflowJob{ID: repoID, RepoID: repoID, RunID: repoID, RunAttempt: 1, WorkflowID: 9, StartedAt: start, CompletedAt: start.Add(time.Minute)}
	for _, steps := range [][]domain.JobStep{nil, {{Number: 2, Name: "Install", DurationSeconds: 42, Conclusion: "success"}}, nil} {
		j.Steps = steps
		if err := st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{j}); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := st.ListWorkflowJobs(ctx, repoID, time.Time{})
	if err != nil || len(jobs) != 1 || len(jobs[0].Steps) != 1 || jobs[0].Steps[0].DurationSeconds != 42 {
		t.Fatalf("step refresh/preservation failed: %v %v", jobs, err)
	}
	zero := 0
	f, err := st.UpsertFinding(ctx, domain.Finding{RepoID: repoID, WorkflowPath: "ci.yml", RuleID: domain.RuleConcurrencyCancel, Status: domain.FindingOpen, Evidence: domain.Evidence{Replay: &domain.ConcurrencyReplay{RoundedMinutes: &zero, Pairs: []domain.Overlap{{OlderID: 100, NewerID: 101}}}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.GetFinding(ctx, f.ID)
	if err != nil || r.Evidence.Replay == nil || r.Evidence.Replay.RoundedMinutes == nil || *r.Evidence.Replay.RoundedMinutes != 0 || len(r.Evidence.Replay.Pairs) != 1 || r.Evidence.Replay.Pairs[0].NewerID != 101 {
		t.Fatalf("replay persistence: %+v %v", r.Evidence, err)
	}
}
