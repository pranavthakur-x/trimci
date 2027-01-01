package scans

import (
	"context"
	"time"
)

// A scan grants one goal on its first workflow. The generation also fences the
// automatic worker. A reclaimed task consults the original decision receipt.
func (p Postgres) ClaimAI(ctx context.Context) (Scan, error) {
	return read(p.Pool.QueryRow(ctx, `UPDATE public_scans SET auto_state='running',auto_lease=clock_timestamp()+interval '90 seconds',generation=generation+1
 WHERE id=(SELECT id FROM public_scans WHERE auto_goal<>'' AND state IN ('partial','complete')
 AND created_at>now()-interval '24 hours' AND (auto_state='' OR (auto_state='running' AND auto_lease<=clock_timestamp()))
 ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING `+fields))
}

func (p Postgres) FinishAI(ctx context.Context, scan Scan, status string) error {
	tag, err := p.Pool.Exec(ctx, `UPDATE public_scans SET auto_state=$1 WHERE id=$2 AND workspace=$3 AND generation=$4 AND auto_state='running' AND auto_lease>clock_timestamp()`, status, scan.ID, scan.Workspace, scan.Generation)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrLease
	}
	return err
}

func (m *Memory) ClaimAI(_ context.Context) (Scan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var next entry
	now := time.Now()
	for _, r := range m.rows {
		if !r.AutoGoal.IsValid() || r.State != Complete && r.State != Partial || now.Sub(r.Created) >= 24*time.Hour {
			continue
		}
		if r.AutoState != "" && !(r.AutoState == "running" && !now.Before(r.lease)) {
			continue
		}
		if next.ID == "" || r.Created.Before(next.Created) {
			next = r
		}
	}
	if next.ID == "" {
		return Scan{}, ErrMissing
	}
	next.Generation++
	next.AutoState = "running"
	next.lease = now.Add(90 * time.Second)
	m.rows[next.ID] = next
	return next.Scan, nil
}

func (m *Memory) FinishAI(_ context.Context, s Scan, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[s.ID]
	if r.Workspace != s.Workspace || r.Generation != s.Generation || r.AutoState != "running" || !time.Now().Before(r.lease) {
		return ErrLease
	}
	r.AutoState = status
	m.rows[s.ID] = r
	return nil
}
