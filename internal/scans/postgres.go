package scans

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/trimci/trimci/internal/investigation/evidence"
)

type Postgres struct{ Pool *pgxpool.Pool }

const fields = "id,workspace,actor,repository,state,created_at,generation,progress,auto_goal,auto_state"

type persistedProgress struct {
	Progress
	Checkpoint *evidence.Attempt `json:"checkpoint,omitempty"`
}

func read(row pgx.Row) (s Scan, err error) {
	var progress persistedProgress
	err = row.Scan(&s.ID, &s.Workspace, &s.Actor, &s.Repository, &s.State, &s.Created, &s.Generation, &progress, &s.AutoGoal, &s.AutoState)
	s.Progress = progress.Progress
	s.Resume = progress.Checkpoint
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrMissing
	}
	return
}

func (p Postgres) Admit(ctx context.Context, s Scan, key string) (Scan, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return Scan{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", s.Workspace); err != nil {
		return Scan{}, err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM public_scans WHERE workspace=$1 AND created_at<=now()-interval '24 hours'", s.Workspace); err != nil {
		return Scan{}, err
	}
	prior, err := read(tx.QueryRow(ctx, "SELECT "+fields+" FROM public_scans WHERE workspace=$1 AND actor=$2 AND request_key=$3", s.Workspace, s.Actor, key))
	if err == nil {
		if prior.Repository != s.Repository || prior.AutoGoal != s.AutoGoal {
			return Scan{}, ErrConflict
		}
		return prior, nil
	}
	if !errors.Is(err, ErrMissing) {
		return Scan{}, err
	}
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM public_scans WHERE workspace=$1 AND state IN ('running','queued')", s.Workspace).Scan(&count); err != nil {
		return Scan{}, err
	}
	if count >= 3 {
		return Scan{}, ErrBusy
	}
	_, err = tx.Exec(ctx, "INSERT INTO public_scans(id,workspace,actor,repository,request_key,state,created_at,auto_goal) VALUES($1,$2,$3,$4,$5,'queued',$6,$7)", s.ID, s.Workspace, s.Actor, s.Repository, key, s.Created, s.AutoGoal)
	if err != nil {
		return Scan{}, err
	}
	return s, tx.Commit(ctx)
}

func (p Postgres) Claim(ctx context.Context) (Scan, error) {
	return read(p.Pool.QueryRow(ctx, `UPDATE public_scans SET generation=generation+1,state='running',lease_until=clock_timestamp()+interval '3 minutes'
 WHERE id=(SELECT id FROM public_scans WHERE created_at>now()-interval '24 hours' AND ((state='queued' AND (lease_until IS NULL OR lease_until<=clock_timestamp())) OR (state='running' AND lease_until<=clock_timestamp()))
 ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING `+fields))
}

func (p Postgres) Save(ctx context.Context, s Scan) error {
	tag, err := p.Pool.Exec(ctx, `UPDATE public_scans SET state=$1,progress=$2,lease_until=CASE WHEN $1='queued' THEN $6 ELSE lease_until END WHERE workspace=$3 AND id=$4 AND generation=$5 AND state='running' AND lease_until>clock_timestamp()`, s.State, persistedProgress{s.Progress, s.Resume}, s.Workspace, s.ID, s.Generation, s.RetryAt)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLease
	}
	return err
}

func (p Postgres) Get(ctx context.Context, w, id string) (Scan, error) {
	return read(p.Pool.QueryRow(ctx, "SELECT "+fields+" FROM public_scans WHERE workspace=$1 AND id=$2 AND created_at>now()-interval '24 hours'", w, id))
}

func (p Postgres) List(ctx context.Context, w string) ([]Scan, error) {
	rows, err := p.Pool.Query(ctx, "SELECT id,repository,state,created_at FROM public_scans WHERE workspace=$1 AND created_at>now()-interval '24 hours' ORDER BY created_at DESC LIMIT 10", w)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Scan{}
	for rows.Next() {
		var s Scan
		if err := rows.Scan(&s.ID, &s.Repository, &s.State, &s.Created); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

func (p Postgres) Cancel(ctx context.Context, w, id string) error {
	_, err := p.Pool.Exec(ctx, "UPDATE public_scans SET state='cancelled',progress='{}' WHERE workspace=$1 AND id=$2 AND state IN ('queued','running')", w, id)
	return err
}

// Verify uses the previous check time as a compare-and-swap guard. A delayed
// response must never overwrite a newer verification or resurrect revoked data.
func (p Postgres) Verify(ctx context.Context, s Scan, verified time.Time) error {
	before := s.Verified
	s.Verified = verified
	if verified.IsZero() {
		s.State = Failed
		s.Progress = Progress{Message: "Public repository access was lost."}
	}
	tag, err := p.Pool.Exec(ctx, `UPDATE public_scans SET state=$1,progress=$2
 WHERE workspace=$3 AND id=$4 AND state IN ('partial','complete')
 AND (progress->>'verified_at')::timestamptz=$5 AND created_at>now()-interval '24 hours'`, s.State, s.Progress, s.Workspace, s.ID, before)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrMissing
	}
	return err
}
