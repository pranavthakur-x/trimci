package queue

import (
	"context"
	"encoding/json"
	"time"
)

// A continuation advances the same job. There is no enqueue/ack gap in
// which a crash could lose the cursor or spawn duplicate descendants.
type continuation struct {
	raw   json.RawMessage
	delay time.Duration
}

func (c *continuation) Error() string { return "job checkpoint" }

func Continue(cursor any, delay time.Duration) error {
	raw, err := json.Marshal(cursor)
	if err != nil {
		return err
	}
	return &continuation{raw, max(delay, time.Second)}
}

func (m *MemoryQueue) Advance(ctx context.Context, id string, attempt int, payload json.RawMessage, delay time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, j := range m.jobs {
		if j.ID == id && j.State == "running" && j.Attempt == attempt {
			j.Payload = append(json.RawMessage(nil), payload...)
			j.State = "available"
			j.UpdatedAt = time.Now().UTC()
			j.RunAt = j.UpdatedAt.Add(delay)
			j.MaxAttempts = attempt + 5
			j.LastError = ""
			return nil
		}
	}
	return ErrClaimLost
}

func (p *PostgresQueue) Advance(ctx context.Context, id string, attempt int, payload json.RawMessage, delay time.Duration) error {
	tag, err := p.pool.Exec(ctx, `UPDATE job_queue SET payload_json=$3,state='available',updated_at=now(),
 run_at=now()+($4 * interval '1 millisecond'),max_attempts=attempt+5,last_error=''
 WHERE id=$1 AND state='running' AND attempt=$2`, id, attempt, payload, delay.Milliseconds())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrClaimLost
	}
	return err
}
