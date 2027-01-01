package scans

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/testdb"
)

func TestStore(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exercise(t, &Memory{}) })
	t.Run("postgres", func(t *testing.T) {
		pool := testdb.Isolated(t)
		for _, name := range []string{"003_public_scans.sql", "004_scan_ai.sql"} {
			migration, err := os.ReadFile("../store/migrations/" + name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), string(migration)); err != nil {
				t.Fatal(err)
			}
		}
		exercise(t, Postgres{pool})
	})
}

func exercise(t *testing.T, st Store) {
	exerciseCooldown(t, st)
	exerciseAutomatic(t, st)
	ctx := t.Context()
	w := obs.NewID("org")
	original, err := st.Admit(ctx, New(w, 1, "fastapi/fastapi"), "a")
	if err != nil {
		t.Fatal(err)
	}
	if other, err := st.Admit(ctx, New(w, 1, "fastapi/fastapi"), "a"); err != nil || original.ID != other.ID {
		t.Fatal("idempotency", err)
	}
	if _, err := st.Admit(ctx, New(w, 1, "cli/cli"), "a"); !errors.Is(err, ErrConflict) {
		t.Fatal("conflicting slug")
	}
	if _, err := st.Get(ctx, w+"other", original.ID); !errors.Is(err, ErrMissing) {
		t.Fatal("cross-workspace read")
	}
	claimed, err := st.Claim(ctx)
	if err != nil || claimed.ID != original.ID {
		t.Fatal("claim", err)
	}
	claimed.Stage = "collecting"
	if err := st.Save(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	if read, err := st.Get(ctx, w, original.ID); err != nil || read.Stage != "collecting" {
		t.Fatal("lost progress", err)
	}
	stale := claimed
	stale.Generation--
	if !errors.Is(st.Save(ctx, stale), ErrLease) {
		t.Fatal("accepted stale writer")
	}
	if err := st.Cancel(ctx, w, claimed.ID); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(st.Save(ctx, claimed), ErrLease) {
		t.Fatal("cancelled work published")
	}
	if rows, err := st.List(ctx, w); err != nil || len(rows) != 1 || rows[0].State != Cancelled {
		t.Fatal("list", err)
	}
	if _, err := st.Admit(ctx, New(w, 1, "a/b"), "next"); err != nil {
		t.Fatal(err)
	}
	scan, err := st.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scan.State = Partial
	scan.RepositoryID = 9
	scan.Verified = time.Now().UTC().Add(-time.Hour)
	if err := st.Save(ctx, scan); err != nil {
		t.Fatal(err)
	}
	if err := st.Verify(ctx, scan, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(st.Verify(ctx, scan, time.Time{}), ErrMissing) {
		t.Fatal("accepted stale verification")
	}
	latest, err := st.Get(ctx, w, scan.ID)
	if err != nil || latest.RepositoryID != 9 {
		t.Fatal(err)
	}
	if err := st.Verify(ctx, latest, time.Time{}); err != nil {
		t.Fatal(err)
	}
	revoked, err := st.Get(ctx, w, scan.ID)
	if err != nil || revoked.State != Failed || revoked.RepositoryID != 0 {
		t.Fatal("did not revoke", err)
	}
}

type brokenReader struct{}

func (brokenReader) Collect(context.Context, Scan, func(Progress) error) (Progress, error) {
	panic("test")
}

func TestWorkerRecovery(t *testing.T) {
	ctx := t.Context()
	m := &Memory{}
	s, err := m.Admit(ctx, New("w", 1, "a/b"), "a")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := m.Claim(ctx)
	row := m.rows[s.ID]
	row.lease = time.Now().Add(-time.Minute)
	m.rows[s.ID] = row
	next, err := m.Claim(ctx)
	if err != nil || first.Generation == next.Generation || !errors.Is(m.Save(ctx, first), ErrLease) {
		t.Fatal("reclaim failed")
	}
	worker := Worker{Store: m, Reader: brokenReader{}, Authorized: func(context.Context, Scan) bool { return true }}
	if err := worker.process(ctx, next); err == nil {
		t.Fatal("panic swallowed")
	}
	got, _ := m.Get(ctx, "w", s.ID)
	if got.State != Failed {
		t.Fatal("scan stuck after panic")
	}
}

func exerciseAutomatic(t *testing.T, st Store) {
	ctx := t.Context()
	scan := New("workspace", 3, "a/b")
	scan.AutoGoal = "compute"
	if _, err := st.Admit(ctx, scan, "key"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Admit(ctx, New("workspace", 3, "a/b"), "key"); !errors.Is(err, ErrConflict) {
		t.Fatal("changed consent on replay", err)
	}
	if _, err := st.ClaimAI(ctx); !errors.Is(err, ErrMissing) {
		t.Fatal("premature AI claim", err)
	}
	scan, err := st.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scan.State = Partial
	if err = st.Save(ctx, scan); err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimAI(ctx)
	if err != nil || claimed.ID != scan.ID || claimed.AutoGoal != "compute" {
		t.Fatal(err, claimed)
	}
	if err = st.FinishAI(ctx, scan, "completed"); !errors.Is(err, ErrLease) {
		t.Fatal("stale completion", err)
	}
	if err = st.FinishAI(ctx, claimed, "completed"); err != nil {
		t.Fatal(err)
	}
	if _, err = st.ClaimAI(ctx); !errors.Is(err, ErrMissing) {
		t.Fatal("reclaimed settled scan", err)
	}
}

func exerciseCooldown(t *testing.T, st Store) {
	ctx := t.Context()
	original, err := st.Admit(ctx, New("cooldown", 1, "a/b"), "retry")
	if err != nil {
		t.Fatal(err)
	}
	scan, err := st.Claim(ctx)
	if err != nil || scan.ID != original.ID {
		t.Fatal(err)
	}
	scan.Resume = &evidence.Attempt{Key: evidence.Key{Run: 41, Number: 1}, Change: "unpublished-checkpoint"}
	retry := time.Now().UTC().Add(time.Minute)
	scan.RetryAt = &retry
	scan.State = Queued
	if err := st.Save(ctx, scan); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Claim(ctx); !errors.Is(err, ErrMissing) {
		t.Fatal("claimed during cooldown", err)
	}
	saved, err := st.Get(ctx, scan.Workspace, scan.ID)
	if err != nil || saved.Resume == nil || saved.Resume.Run != 41 || !saved.RetryAt.Equal(retry) {
		t.Fatal("lost checkpoint", err)
	}
	raw, err := json.Marshal(saved)
	if err != nil || strings.Contains(string(raw), "unpublished-checkpoint") {
		t.Fatal("checkpoint exposed")
	}
	if err := st.Cancel(ctx, scan.Workspace, scan.ID); err != nil {
		t.Fatal(err)
	}
}
