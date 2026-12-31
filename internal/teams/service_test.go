package teams

import (
	"context"
	"errors"
	"fmt"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInviteLifecycleAndRoles(t *testing.T) {
	ctx := context.Background()
	s := New(nil)
	owner := Identity{ID: 1, Login: "owner"}
	admin := Identity{ID: 2, Login: "admin", Emails: []string{"admin@example.com"}}
	other := Identity{ID: 3, Login: "other", Emails: []string{"other@example.com"}}
	w, e := s.Create(ctx, owner, "Team")
	if e != nil {
		t.Fatal(e)
	}
	token, e := s.Invite(ctx, w.ID, owner, "admin@example.com", "admin")
	if e != nil {
		t.Fatal(e)
	}
	_, inv, e := s.Manage(ctx, w.ID, owner)
	if e != nil || len(inv) != 1 || inv[0].Hash != "" {
		t.Fatalf("invites: %+v %v", inv, e)
	}
	next, _, e := s.Resend(ctx, w.ID, owner, inv[0].ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Join(ctx, admin, token); !errors.Is(e, ErrNotFound) {
		t.Fatalf("old token: %v", e)
	}
	if _, e = s.Join(ctx, other, next); !errors.Is(e, ErrForbidden) {
		t.Fatalf("wrong email: %v", e)
	}
	if _, e = s.Join(ctx, admin, next); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Join(ctx, admin, next); !errors.Is(e, ErrNotFound) {
		t.Fatalf("reused token: %v", e)
	}
	if _, e = s.Invite(ctx, w.ID, admin, "other@example.com", "admin"); !errors.Is(e, ErrForbidden) {
		t.Fatalf("admin invite: %v", e)
	}
	if e = s.Member(ctx, w.ID, admin, owner.ID, "remove"); !errors.Is(e, ErrForbidden) {
		t.Fatalf("remove owner: %v", e)
	}
	expired, e := s.Invite(ctx, w.ID, owner, "other@example.com", "viewer")
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	for id, v := range s.data.Workspaces[w.ID].Invites {
		if v.Hash == tokenHash(expired) {
			v.ExpiresAt = time.Now().Add(-time.Second)
			s.data.Workspaces[w.ID].Invites[id] = v
		}
	}
	s.mu.Unlock()
	if _, e = s.Join(ctx, other, expired); !errors.Is(e, ErrNotFound) {
		t.Fatalf("expired: %v", e)
	}
}
func TestConcurrentCreditsAndRepoOwnership(t *testing.T) {
	ctx := context.Background()
	s := New(nil)
	i := Identity{ID: 1, Login: "x"}
	a, _ := s.Create(ctx, i, "a")
	b, _ := s.Create(ctx, i, "b")
	if e := s.Grant(ctx, a.ID, 50, "grant"); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for n := 0; n < 100; n++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.Debit(ctx, a.ID, 1, "same") }()
	}
	wg.Wait()
	out, e := s.Access(ctx, a.ID, i)
	if e != nil || out.Credits != 49 {
		t.Fatalf("credits %+v %v", out, e)
	}
	if e = s.Debit(ctx, a.ID, 50, "other"); !errors.Is(e, ErrInsufficientCredits) {
		t.Fatal(e)
	}
	if e = s.Bind(ctx, a.ID, 42); e != nil {
		t.Fatal(e)
	}
	if e = s.Bind(ctx, b.ID, 42); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if e = s.Unbind(ctx, b.ID, 42); !errors.Is(e, ErrForbidden) {
		t.Fatal(e)
	}
}

func TestPostgresPersistence(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := store.NewPostgresStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first := New(db)
	second := New(db)
	id := Identity{ID: 982734, Login: "persist-test", Emails: []string{"persist@example.com"}}
	w, err := first.Create(ctx, id, "persistence")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.Pool().Exec(ctx, `UPDATE trimci_teams_state SET data = jsonb_set(data, '{Workspaces}', (data->'Workspaces') - $1) WHERE id=1`, w.ID)
	}()
	if err = first.Grant(ctx, w.ID, 7, "grant:test"); err != nil {
		t.Fatal(err)
	}
	if err = second.Debit(ctx, w.ID, 3, "debit:test"); err != nil {
		t.Fatal(err)
	}
	if err = first.Debit(ctx, w.ID, 3, "debit:test"); err != nil {
		t.Fatal(err)
	}
	got, err := second.Access(ctx, w.ID, id)
	if err != nil || got.Credits != 4 {
		t.Fatalf("persisted access: %+v %v", got, err)
	}
	token, err := first.Invite(ctx, w.ID, id, "invite@example.com", "member")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = second.Join(ctx, Identity{ID: 982735, Login: "invite", Emails: []string{"invite@example.com"}}, token); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentScanAndPRClaims(t *testing.T) {
	ctx := context.Background()
	s := New(nil)
	w, e := s.Create(ctx, Identity{ID: 1, Login: "owner"}, "test")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Grant(ctx, w.ID, 3, "fund"); e != nil {
		t.Fatal(e)
	}
	if e = s.BindAndDebit(ctx, w.ID, []int64{9}, []int64{9}, 1, "scan1"); e != nil {
		t.Fatal(e)
	}
	if e = s.BindAndDebit(ctx, w.ID, nil, []int64{9}, 1, "scan2"); !errors.Is(e, ErrConflict) {
		t.Fatalf("second scan %v", e)
	}
	if e = s.FinishScan(ctx, w.ID, 9, "scan1", true); e != nil {
		t.Fatal(e)
	}
	if e = s.FinishScan(ctx, w.ID, 9, "scan1", true); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	var success atomic.Int32
	for n := 0; n < 20; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ok, e := s.ReservePR(ctx, w.ID, "repo/pr/head", fmt.Sprint(n))
			if e != nil {
				t.Error(e)
			}
			if ok {
				success.Add(1)
			}
		}(n)
	}
	wg.Wait()
	if success.Load() != 1 {
		t.Fatalf("claims %d", success.Load())
	}
	balance, e := s.Balance(ctx, w.ID)
	if e != nil || balance != 2 {
		t.Fatalf("balance %d %v", balance, e)
	}
}

func TestReplacementInvalidatesExpiredInvitation(t *testing.T) {
	ctx := context.Background()
	s := New(nil)
	owner := Identity{ID: 1, Login: "owner"}
	w, e := s.Create(ctx, owner, "team")
	if e != nil {
		t.Fatal(e)
	}
	old, e := s.Invite(ctx, w.ID, owner, "person@example.com", "member")
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	var oldID string
	for id, v := range s.data.Workspaces[w.ID].Invites {
		if v.Hash == tokenHash(old) {
			v.ExpiresAt = time.Now().Add(-time.Minute)
			s.data.Workspaces[w.ID].Invites[id] = v
			oldID = id
		}
	}
	s.mu.Unlock()
	fresh, e := s.Invite(ctx, w.ID, owner, "person@example.com", "viewer")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Resend(ctx, w.ID, owner, oldID); !errors.Is(e, ErrConflict) {
		t.Fatalf("old invitation reactivated: %v", e)
	}
	member := Identity{ID: 2, Login: "person", Emails: []string{"person@example.com"}}
	if _, e = s.Join(ctx, member, old); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e = s.Join(ctx, member, fresh); e != nil {
		t.Fatal(e)
	}
}

func TestPostgresOrphanReconciliation(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, e := store.NewPostgresStore(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s := New(db)
	w, e := s.Create(ctx, Identity{ID: 98344, Login: "reconcile"}, "reconcile")
	if e != nil {
		t.Fatal(e)
	}
	base := time.Now().UnixNano()%1000000000000 + 1000000000000
	ids := []int64{base, base + 1, base + 2, base + 3, base + 4}
	key := fmt.Sprintf("reconcile-%d", base)
	defer func() {
		_, _ = db.Pool().Exec(ctx, `DELETE FROM job_queue WHERE payload_json->>'charge_key'=$1`, key)
		_ = s.update(ctx, func(d *state) error {
			delete(d.Workspaces, w.ID)
			for _, id := range ids {
				delete(d.Repos, id)
			}
			return nil
		})
	}()
	if e = s.Grant(ctx, w.ID, 10, "seed"); e != nil {
		t.Fatal(e)
	}
	if e = s.BindAndDebit(ctx, w.ID, ids, ids, int64(len(ids)), key); e != nil {
		t.Fatal(e)
	}
	if e = s.update(ctx, func(d *state) error {
		for _, id := range ids {
			d.Workspaces[w.ID].ScanClaimedAt[id] = time.Now().Add(-time.Hour)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	q := queue.NewPostgresQueue(db.Pool())
	for index, state := range []string{"available", "running", "completed", "dead"} {
		job, e := q.Enqueue(ctx, queue.JobRepoBackfillAndAudit, 1, map[string]any{"workspace_id": w.ID, "repo_id": ids[index+1], "charge_key": key}, 0)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Pool().Exec(ctx, `UPDATE job_queue SET state=$1 WHERE id=$2`, state, job); e != nil {
			t.Fatal(e)
		}
	}
	count, e := s.ReconcileOrphanScans(ctx, time.Now().Add(-15*time.Minute))
	if e != nil || count != 1 {
		t.Fatalf("reconcile %d %v", count, e)
	}
	balance, e := s.Balance(ctx, w.ID)
	if e != nil || balance != 6 {
		t.Fatalf("refund %d %v", balance, e)
	}
	for index, id := range ids {
		claim, e := s.HasScanClaim(ctx, w.ID, id, key)
		if e != nil || claim != (index != 0) {
			t.Fatalf("claim %d = %v, %v", index, claim, e)
		}
	}
	if _, e = q.Enqueue(ctx, queue.JobRepoBackfillAndAudit, 1, map[string]any{"workspace_id": w.ID, "repo_id": ids[0], "charge_key": key}, 0); e != nil {
		t.Fatal(e)
	}
	if valid, e := s.HasScanClaim(ctx, w.ID, ids[0], key); e != nil || valid {
		t.Fatalf("late job accepted: %v %v", valid, e)
	}
	if count, e = s.ReconcileOrphanScans(ctx, time.Now().Add(-15*time.Minute)); e != nil || count != 0 {
		t.Fatalf("repeat %d %v", count, e)
	}
	balance, _ = s.Balance(ctx, w.ID)
	if balance != 6 {
		t.Fatalf("double refund %d", balance)
	}
}
