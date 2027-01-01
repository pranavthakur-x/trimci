package store

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/testdb"
)

func TestDraftReservation(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseDraftCap(t, NewMemoryStore()) })
	t.Run("postgres", func(t *testing.T) {
		pool := testdb.Isolated(t)
		if err := migrate(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		exerciseDraftCap(t, &PostgresStore{pool: pool})
	})
}

func exerciseDraftCap(t *testing.T, st Store) {
	ctx := t.Context()
	if err := st.UpsertOrganization(ctx, domain.Organization{ID: "org", Login: "owner", GitHubOrgID: 5}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertInstallation(ctx, domain.Installation{ID: 2, OrgID: "org", RateLimitResetAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertRepository(ctx, domain.Repository{ID: 3, InstallationID: 2, IsEnabled: true, FullName: "owner/repo"}); err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			ok, err := st.ReserveDraft(ctx, DraftIntent{RepoID: 3, Branch: fmt.Sprint("trimci/opt-", i), Limit: 1, Path: "ci.yml"})
			if err != nil {
				t.Error(err)
			}
			if ok {
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("draft cap violated", successes.Load())
	}
}

func TestRollbackAdmission(t *testing.T) {
	st := NewMemoryStore()
	ctx := t.Context()
	if err := st.UpsertRepository(ctx, domain.Repository{ID: 3, InstallationID: 2, IsEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertOptimizationPR(ctx, domain.OptimizationPR{ID: "prior", RepoID: 3, WorkflowPath: "ci.yml", State: domain.PRStateMerged}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordRealizedSavings(ctx, domain.RealizedSavings{RepoID: 3, PRID: "prior", BaselineCostPerRun: 1, PostMergeCostPerRun: 2}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "other", "prior"} {
		ok, err := st.ReserveDraft(ctx, DraftIntent{RepoID: 3, Branch: "reversal", Path: "ci.yml", Limit: 1, RollbackOf: id})
		if err != nil || ok != (id == "prior") {
			t.Fatal(id, ok, err)
		}
	}
}

func TestReceiptRecovery(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseReceipt(t, NewMemoryStore()) })
	t.Run("postgres", func(t *testing.T) {
		pool := testdb.Isolated(t)
		if err := migrate(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		exerciseReceipt(t, &PostgresStore{pool: pool})
	})
}

func exerciseReceipt(t *testing.T, st Store) {
	ctx := t.Context()
	exerciseDraftCap(t, st)
	f, err := st.UpsertFinding(ctx, domain.Finding{RepoID: 3, WorkflowPath: "ci.yml", RuleID: domain.RuleConcurrencyCancel, Status: domain.FindingOpen})
	if err != nil {
		t.Fatal(err)
	}
	pr := domain.OptimizationPR{ID: "review", RepoID: 3, FindingID: f.ID, WorkflowPath: f.WorkflowPath, RuleID: f.RuleID, BranchName: "trimci/opt-review", HeadSHA: "head", State: domain.PRStateDraft, BenchmarkStatus: domain.BenchBenchmarking}
	ok, err := st.ReserveDraft(ctx, DraftIntent{RepoID: 3, Branch: pr.BranchName, Limit: 2, Path: f.WorkflowPath})
	if err != nil || !ok {
		t.Fatal(err)
	}
	target := ReceiptTarget{PR: pr, Installation: 2, Epoch: 1, Base: "base", BodyDigest: "expected"}
	if err := st.StageReceipt(ctx, target); err != nil {
		t.Fatal(err)
	}
	if db, ok := st.(*PostgresStore); ok {
		st = &PostgresStore{pool: db.pool}
	}
	when := time.Now().Add(3 * time.Minute)
	due, err := st.ClaimReceipts(ctx, when)
	if err != nil || len(due) != 1 || due[0] != target {
		t.Fatal(due, err)
	}
	if duplicate, err := st.ClaimReceipts(ctx, when); err != nil || len(duplicate) != 0 {
		t.Fatal(duplicate, err)
	}
	wrong := target
	wrong.PR.HeadSHA = "moved"
	if st.FinishReceipt(ctx, wrong, 7) == nil {
		t.Fatal("changed head accepted")
	}
	if err := st.FinishReceipt(ctx, target, 7); err != nil {
		t.Fatal(err)
	}
	if st.FinishReceipt(ctx, target, 8) == nil {
		t.Fatal("duplicate completion")
	}
	if got, err := st.GetFinding(ctx, f.ID); err != nil || got.Status != domain.FindingPRCreated {
		t.Fatal(got.Status, err)
	}
	if again, err := st.ClaimReceipts(ctx, when.Add(time.Hour)); err != nil || len(again) != 0 {
		t.Fatal(again, err)
	}
}

func TestPostgresHistoryContinuation(t *testing.T) {
	ctx := t.Context()
	p := testdb.Isolated(t)
	if err := migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	q := queue.NewPostgresQueue(p)
	id, err := q.Enqueue(ctx, queue.JobEvidenceHistory, 1, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	j, ok, err := q.ClaimNext(ctx, time.Now().Add(time.Second))
	if err != nil || !ok {
		t.Fatal(err)
	}
	if err = q.Advance(ctx, id, j.Attempt, []byte("2"), time.Hour); err != nil {
		t.Fatal(err)
	}
	next, ok, err := q.ClaimNext(ctx, time.Now().Add(2*time.Hour))
	if err != nil || !ok || next.ID != id || next.Attempt != 2 || string(next.Payload) != "2" {
		t.Fatal(next, err)
	}
	if err := q.Advance(ctx, id, j.Attempt, []byte("3"), time.Second); err == nil {
		t.Fatal("lease lost")
	}
}
