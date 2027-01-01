package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/trimci/trimci/internal/investigation/evidence"
)

// Read a single durable publication, including attempts outside the latest
// report page. Never substitute legacy runs for a page checkpoint.
func (m *MemoryStore) AttemptCheckpoint(ctx context.Context, scope evidence.Scope, workflow int64, key evidence.Key) (*evidence.Attempt, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.allowed(scope) {
		return nil, denied()
	}
	p, ok := m.evidenceData.attempts[attemptID{scope, workflow, key}]
	if !ok {
		return nil, nil
	}
	return decodeCheckpoint(p)
}

func (p *PostgresStore) AttemptCheckpoint(ctx context.Context, scope evidence.Scope, workflow int64, key evidence.Key) (*evidence.Attempt, error) {
	var item publication
	err := p.scoped(ctx, scope, false, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT facts,collection FROM evidence_attempts WHERE `+scopeWhere+`
  AND workflow_id=$6 AND run_id=$7 AND attempt=$8 ORDER BY version DESC LIMIT 1`, append(scopeArgs(scope), workflow, key.Run, key.Number)...).Scan(&item.raw, &item.state)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || item.raw == nil {
		return nil, err
	}
	return decodeCheckpoint(item)
}

func decodeCheckpoint(p publication) (*evidence.Attempt, error) {
	var s evidence.Snapshot
	remaining := evidence.MaxJobs
	if err := appendPublication(&s, p, &remaining); err != nil {
		return nil, err
	}
	return &s.Attempts[0], nil
}
