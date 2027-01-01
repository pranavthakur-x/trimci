package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/testdb"
)

func TestEvidenceUpgradeAndInterruptedMigration(t *testing.T) {
	ctx := t.Context()
	p := testdb.Isolated(t)
	if _, err := p.Exec(ctx, InitialMigrationSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `INSERT INTO workflow_runs(id,repo_id,workflow_id,event,head_sha,status,created_at,started_at,completed_at)
   VALUES(9,1,2,'push','abc','completed',now(),now(),now())`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := p.QueryRow(ctx, "SELECT count(*) FROM workflow_runs WHERE jobs_incomplete IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
	if err := applyMigration(ctx, p, "test.sql", "CREATE TABLE retry_me(id int); SELECT 1/0"); err == nil {
		t.Fatal("expected failed migration")
	}
	if err := applyMigration(ctx, p, "test.sql", "CREATE TABLE retry_me(id int)"); err != nil {
		t.Fatal(err)
	}
	files, err := schema.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, "SELECT count(*) FROM trimci_schema_versions").Scan(&count); err != nil || count != len(files)+1 {
		t.Fatal(err, count)
	}
}

type pilotStore interface {
	Store
	EvidenceStore
}

func exerciseStore(t *testing.T, st pilotStore) []evidence.Report {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	must(st.UpsertOrganization(ctx, domain.Organization{ID: "org_test", Login: "owner", GitHubOrgID: 15}))
	must(st.UpsertInstallation(ctx, domain.Installation{ID: 2, OrgID: "org_test", RateLimitResetAt: now}))
	repo := domain.Repository{ID: 3, InstallationID: 2, IsEnabled: true, FullName: "owner/repo"}
	must(st.UpsertRepository(ctx, repo))
	sc := evidence.Scope{Workspace: "team", InstallationID: 2, RepoID: 3, GrantEpoch: 1, RepoEpoch: 1}
	w := evidence.Window{WorkflowID: 4, Start: now.Add(-time.Hour), End: now}
	for i := 1; i <= 45; i++ {
		must(st.UpsertWorkflowFile(ctx, domain.WorkflowFile{RepoID: 3, ID: fmt.Sprint(i), Path: fmt.Sprintf("wf%d", i), GitHubWorkflowID: int64(100 + i), ContentSHA: "file", RawYAML: []byte("on: push")}))
	}
	run := domain.WorkflowRun{ID: 5, WorkflowID: 4, RepoID: 3, RunAttempt: 1, Status: "completed", Conclusion: "success", CreatedAt: w.Start, StartedAt: w.Start, CompletedAt: now, WorkflowPath: "wf45"}
	atEnd := run
	atEnd.ID = 6
	atEnd.CreatedAt = now
	must(st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{run, atEnd}))
	job := domain.WorkflowJob{ID: 9, RunID: 5, RunAttempt: 1, RepoID: 3, WorkflowID: 4, StartedAt: w.Start, CompletedAt: w.Start.Add(time.Minute), Status: "completed", Conclusion: "success"}
	parallel := job
	parallel.ID++
	must(st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{job, parallel}))
	workflows, err := st.EvidenceWorkflows(ctx, sc, w.Start)
	must(err)
	if len(workflows) != 46 {
		t.Fatalf("wrong workflow count %d", len(workflows))
	}
	read := func() evidence.Report {
		s, err := st.ReadEvidence(ctx, sc, w)
		must(err)
		report, err := evidence.Evaluate(ctx, s, evidence.Compute)
		must(err)
		report.SnapshotID, err = evidence.SnapshotID(sc, s, 7)
		must(err)
		return report
	}
	legacy := read()
	if legacy.Coverage.UnknownPages != 1 || legacy.Coverage.Trusted != 0 || legacy.Coverage.Classes[evidence.Observed].Seconds != 120 {
		t.Fatalf("legacy %+v", legacy)
	}
	run.JobsIncomplete = true
	must(st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{run}))
	if read().Coverage.MissingPages != 1 {
		t.Fatal("lost partial flag")
	}
	n := 1
	a := evidence.Attempt{Key: evidence.Key{Run: 5, Number: 1}, WorkflowID: 4, Created: w.Start, Origin: evidence.Same, Status: "completed", Result: "success", Collection: evidence.Complete, Expected: &n,
		Pages: []evidence.Page{{Number: 1, Digest: "page", Count: 1}}, Jobs: []evidence.Job{{ID: 9, NameKey: "leg", Status: "completed", Result: "success", Start: w.Start, End: w.Start.Add(time.Minute)}},
		Definition: &evidence.Definition{Commit: "commit", Blob: "blob", Families: []evidence.Family{{ID: "test", Names: []string{"leg"}}}}}
	n = 2
	if err := st.PublishAttempt(ctx, sc, a); err == nil {
		t.Fatal("accepted count mismatch")
	}
	n = 1
	must(st.PublishAttempt(ctx, sc, a))
	must(st.PublishAttempt(ctx, sc, a))
	checkpoint, err := st.AttemptCheckpoint(ctx, sc, 4, a.Key)
	must(err)
	if checkpoint == nil || checkpoint.Collection != evidence.Complete || checkpoint.Jobs[0].ID != 9 {
		t.Fatal(checkpoint)
	}
	observed := read()
	if observed.Candidate == nil || observed.Candidate.Observed != 60 {
		t.Fatalf("%+v", observed)
	}
	d := Disposition{Scope: sc, Snapshot: observed.SnapshotID, Actor: 7, Goal: evidence.Compute}
	must(st.SaveFeedback(ctx, d, "intentional"))
	reason, err := st.Feedback(ctx, d)
	must(err)
	if reason != "intentional" {
		t.Fatal(reason)
	}
	d.Actor++
	reason, err = st.Feedback(ctx, d)
	must(err)
	if reason != "" {
		t.Fatal("feedback crossed actors")
	}
	a.Jobs[0].End = w.Start.Add(2 * time.Minute)
	if read().Candidate.Observed != 60 {
		t.Fatal("published facts mutated")
	}
	must(st.PublishAttempt(ctx, sc, a))
	if r := read(); r.Candidate != nil || r.Coverage.MissingPages != 1 {
		t.Fatal("conflict not quarantined")
	}
	must(st.PublishAttempt(ctx, sc, a))
	recovered := read()
	if recovered.Candidate.Observed != 120 {
		t.Fatal("refetch did not recover")
	}
	sc.GrantEpoch++
	if read().State != "empty" {
		t.Fatal("old grant data leaked")
	}
	repo.IsPrivate = true
	must(st.UpsertRepository(ctx, repo))
	if _, err := st.ReadEvidence(ctx, sc, w); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatal("visibility change ignored", err)
	}
	return []evidence.Report{legacy, observed, recovered}
}

func TestEvidenceMemory(t *testing.T) { exerciseStore(t, NewMemoryStore()) }
func TestEvidencePostgresParity(t *testing.T) {
	pool := testdb.Isolated(t)
	if err := migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	want := exerciseStore(t, NewMemoryStore())
	got := exerciseStore(t, &PostgresStore{pool: pool})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reports differ\n%+v\n%+v", got, want)
	}
}
