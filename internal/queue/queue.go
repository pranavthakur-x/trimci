package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

// JobKind enumerates typed background tasks processed by TrimCI workers.
type JobKind string

const (
	JobEvidenceHistory      JobKind = "evidence_history"
	JobInstalledAI          JobKind = "installed_ai"
	JobRepoBackfillAndAudit JobKind = "repo_backfill_and_audit"
	JobBenchmarkEval        JobKind = "pr_benchmark_eval"
	JobCheckboxAction       JobKind = "checkbox_action"
	JobCacheGarbageCollect  JobKind = "cache_garbage_collect"
	JobSavingsRecompute     JobKind = "savings_recompute"
	JobPRCostCheck          JobKind = "pr_cost_check"
)

// Job represents a durable unit of asynchronous work with preserved RequestID trace continuity.
type Job struct {
	ID             string          `json:"id"`
	Kind           JobKind         `json:"kind"`
	RequestID      string          `json:"request_id"`
	InstallationID int64           `json:"installation_id"`
	Payload        json.RawMessage `json:"payload"`
	State          string          `json:"state"` // available | running | completed | dead
	Attempt        int             `json:"attempt"`
	MaxAttempts    int             `json:"max_attempts"`
	LastError      string          `json:"last_error,omitempty"`
	RunAt          time.Time       `json:"run_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// Every claim increments attempt under the queue lock. It is also the ownership
// generation, including when a worker restarts with the same process identity.
var ErrClaimLost = apperr.New(apperr.CodeConflict, "queue.claim", "queue ownership changed")

// Queue is the durable background task queue port (eliminating Redis via Postgres SKIP LOCKED).
type Queue interface {
	Advance(context.Context, string, int, json.RawMessage, time.Duration) error
	Enqueue(ctx context.Context, kind JobKind, installationID int64, payload any, delay time.Duration) (string, error)
	ClaimNext(ctx context.Context, now time.Time) (*Job, bool, error)
	Complete(ctx context.Context, jobID string, attempt int) error
	Fail(ctx context.Context, jobID string, attempt int, cause error, customDelay time.Duration) error
	ReapStuckJobs(ctx context.Context, stuckBefore time.Time) (int, error)
}

// HandlerFunc executes a claimed background job with the originating RequestID restored in ctx.
type HandlerFunc func(ctx context.Context, job *Job) error

// QueueStats summarizes current job states for health checks, metrics, and dead-letter alerting.
type QueueStats struct {
	Available int64 `json:"available"`
	Running   int64 `json:"running"`
	Completed int64 `json:"completed"`
	Dead      int64 `json:"dead"`
}

// StatsProvider is optionally implemented by Queue backends to report queue depth and dead jobs.
type StatsProvider interface {
	Stats(ctx context.Context) (QueueStats, error)
}

// WorkerPool polls a Queue concurrently and dispatches jobs to registered typed handlers.
type WorkerPool struct {
	q        Queue
	handlers map[JobKind]HandlerFunc
	pollIntv time.Duration
	metrics  *obs.Metrics
	alerts   *obs.AlertNotifier
}

// NewWorkerPool builds a multi-goroutine background job processor.
func NewWorkerPool(q Queue, pollInterval time.Duration) *WorkerPool {
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	return &WorkerPool{
		q:        q,
		handlers: make(map[JobKind]HandlerFunc),
		pollIntv: pollInterval,
		metrics:  obs.DefaultMetrics(),
	}
}

// SetAlertNotifier configures an operational alert sink for dead-lettered background jobs.
func (wp *WorkerPool) SetAlertNotifier(a *obs.AlertNotifier) {
	wp.alerts = a
}

// Register binds a JobKind to its HandlerFunc.
func (wp *WorkerPool) Register(kind JobKind, fn HandlerFunc) {
	wp.handlers[kind] = fn
}

// ProcessOne claims and executes a single available job (returning processed=false if queue is idle).
func (wp *WorkerPool) ProcessOne(ctx context.Context) (processed bool, err error) {
	job, ok, cErr := wp.q.ClaimNext(ctx, time.Now().UTC())
	if cErr != nil || !ok || job == nil {
		return false, cErr
	}

	// Restore originating webhook/CLI RequestID across the async queue boundary!
	jobCtx := obs.WithRequestID(ctx, job.RequestID)
	if job.InstallationID != 0 {
		jobCtx = obs.WithInstallationID(jobCtx, job.InstallationID)
	}
	jobCtx, span := obs.StartSpan(jobCtx, "queue.WorkerPool.Execute",
		slog.String("job_id", job.ID),
		slog.String("job_kind", string(job.Kind)),
		slog.Int("attempt", job.Attempt),
	)

	var execErr error
	defer func() {
		span.End(&execErr)
	}()

	h, exists := wp.handlers[job.Kind]
	if !exists {
		execErr = apperr.New(apperr.CodeInvalidInput, "queue.WorkerPool.Execute", "unregistered job kind: "+string(job.Kind))
		execErr = errors.Join(execErr, wp.q.Fail(jobCtx, job.ID, job.Attempt, execErr, -1))
		return true, execErr
	}

	execErr = invokeHandlerSafely(jobCtx, h, job)
	if next, ok := execErr.(*continuation); ok {
		execErr = wp.q.Advance(jobCtx, job.ID, job.Attempt, next.raw, next.delay)
		return true, execErr
	}
	if execErr == nil {
		if execErr = wp.q.Complete(jobCtx, job.ID, job.Attempt); execErr != nil {
			return true, execErr
		}
		if wp.metrics != nil {
			wp.metrics.RecordQueueJob(string(job.Kind), "completed")
		}
		return true, nil
	}

	var retryDelay time.Duration
	isDead := job.Attempt >= job.MaxAttempts
	if !apperr.CodeOf(execErr).IsRetryable() {
		// Non-retryable validation errors fast-track to dead state.
		retryDelay = -1
		isDead = true
	}
	if err := wp.q.Fail(jobCtx, job.ID, job.Attempt, execErr, retryDelay); err != nil {
		execErr = errors.Join(execErr, err)
		return true, execErr
	}
	if wp.metrics != nil {
		if isDead {
			wp.metrics.RecordQueueJob(string(job.Kind), "dead")
		} else {
			wp.metrics.RecordQueueJob(string(job.Kind), "failed")
		}
	}
	if isDead && wp.alerts != nil {
		wp.alerts.Notify(jobCtx, obs.AlertWarning, "queue_job_dead", "dead:"+string(job.Kind),
			"Background job dead-lettered ("+string(job.Kind)+")",
			fmt.Sprintf("job=%s attempt=%d/%d err=%s", job.ID, job.Attempt, job.MaxAttempts, execErr.Error()))
	}
	return true, execErr
}

// invokeHandlerSafely shields the worker pool from crashing the single-binary server if a job handler panics.
func invokeHandlerSafely(ctx context.Context, h HandlerFunc, job *Job) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			stack := string(debug.Stack())
			if len(stack) > 512 {
				stack = stack[:512]
			}
			err = apperr.New(apperr.CodeInternal, "queue.WorkerPool.panicRecovery",
				fmt.Sprintf("recovered worker panic: %v", rec)).WithMeta("stack_head", stack)
		}
	}()
	return h(ctx, job)
}

// Run starts `concurrency` worker goroutines until ctx is cancelled.
func (wp *WorkerPool) Run(ctx context.Context, concurrency int) {
	if concurrency <= 0 {
		concurrency = 2
	}
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(wp.pollIntv)
			defer ticker.Stop()
			for {
				if ctx.Err() != nil {
					return
				}
				processed, _ := wp.ProcessOne(ctx)
				if processed {
					continue // Drain immediately without waiting on ticker when work is hot!
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
	wg.Wait()
}

// ============================================================================
// Adapter 1: MemoryQueue (Thread-Safe In-Memory Queue)
// ============================================================================

type MemoryQueue struct {
	mu   sync.Mutex
	jobs []*Job
}

func NewMemoryQueue() *MemoryQueue {
	return &MemoryQueue{}
}

func (mq *MemoryQueue) Enqueue(ctx context.Context, kind JobKind, installationID int64, payload any, delay time.Duration) (string, error) {
	ctx, reqID := obs.EnsureRequestID(ctx)
	_, span := obs.StartSpan(ctx, "queue.MemoryQueue.Enqueue", slog.String("kind", string(kind)))
	defer span.End(nil)

	raw, err := json.Marshal(payload)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidInput, "queue.Enqueue", "failed marshaling payload", err)
	}
	now := time.Now().UTC()
	id := obs.NewID(obs.PrefixQueueJob)
	j := &Job{
		ID:             id,
		Kind:           kind,
		RequestID:      reqID,
		InstallationID: installationID,
		Payload:        raw,
		State:          "available",
		MaxAttempts:    5,
		RunAt:          now.Add(max(0, delay)),
		UpdatedAt:      now,
	}
	mq.mu.Lock()
	mq.jobs = append(mq.jobs, j)
	mq.mu.Unlock()
	return id, nil
}

func (mq *MemoryQueue) ClaimNext(_ context.Context, now time.Time) (*Job, bool, error) {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	for _, j := range mq.jobs {
		if j.State == "available" && !j.RunAt.After(now) {
			j.State = "running"
			j.Attempt++
			j.UpdatedAt = now
			cp := *j
			cp.Payload = append(json.RawMessage(nil), j.Payload...)
			return &cp, true, nil
		}
	}
	return nil, false, nil
}

func (mq *MemoryQueue) Complete(_ context.Context, jobID string, attempt int) error {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	for _, j := range mq.jobs {
		if j.ID == jobID && j.State == "running" && j.Attempt == attempt {
			j.State = "completed"
			j.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return ErrClaimLost
}

func (mq *MemoryQueue) Fail(_ context.Context, jobID string, attempt int, cause error, customDelay time.Duration) error {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	now := time.Now().UTC()
	for _, j := range mq.jobs {
		if j.ID == jobID && j.State == "running" && j.Attempt == attempt {
			if cause != nil {
				j.LastError = cause.Error()
			}
			j.UpdatedAt = now
			if customDelay < 0 || j.Attempt >= j.MaxAttempts {
				j.State = "dead"
				return nil
			}
			backoff := customDelay
			if backoff == 0 {
				backoff = computeExponentialBackoff(j.Attempt)
			}
			j.State = "available"
			j.RunAt = now.Add(backoff)
			return nil
		}
	}
	return ErrClaimLost
}

// ReapStuckJobs recovers orphaned `running` jobs whose worker crashed or hung past `stuckBefore`.
func (mq *MemoryQueue) ReapStuckJobs(ctx context.Context, stuckBefore time.Time) (int, error) {
	_, span := obs.StartSpan(ctx, "queue.MemoryQueue.ReapStuckJobs")
	defer span.End(nil)

	mq.mu.Lock()
	defer mq.mu.Unlock()
	reaped := 0
	now := time.Now().UTC()
	for _, j := range mq.jobs {
		if j.State == "running" && j.UpdatedAt.Before(stuckBefore) {
			j.LastError = "worker lease expired (reaped)"
			j.UpdatedAt = now
			if j.Attempt >= j.MaxAttempts {
				j.State = "dead"
			} else {
				j.State = "available"
				j.RunAt = now
			}
			reaped++
		}
	}
	return reaped, nil
}

// InspectJob returns a snapshot copy of a queued job (helpful for tests & diagnostics).
func (mq *MemoryQueue) InspectJob(jobID string) (Job, bool) {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	for _, j := range mq.jobs {
		if j.ID == jobID {
			cp := *j
			cp.Payload = append(json.RawMessage(nil), j.Payload...)
			return cp, true
		}
	}
	return Job{}, false
}

// Stats returns counts of jobs by state.
func (mq *MemoryQueue) Stats(_ context.Context) (QueueStats, error) {
	mq.mu.Lock()
	defer mq.mu.Unlock()
	var s QueueStats
	for _, j := range mq.jobs {
		switch j.State {
		case "available":
			s.Available++
		case "running":
			s.Running++
		case "completed":
			s.Completed++
		case "dead":
			s.Dead++
		}
	}
	return s, nil
}

// ============================================================================
// Adapter 2: PostgresQueue (`FOR UPDATE SKIP LOCKED` Transactional Queue)
// ============================================================================

type PostgresQueue struct {
	pool *pgxpool.Pool
}

func NewPostgresQueue(pool *pgxpool.Pool) *PostgresQueue {
	return &PostgresQueue{pool: pool}
}

func (pq *PostgresQueue) Enqueue(ctx context.Context, kind JobKind, installationID int64, payload any, delay time.Duration) (id string, err error) {
	ctx, reqID := obs.EnsureRequestID(ctx)
	ctx, span := obs.StartSpan(ctx, "queue.PostgresQueue.Enqueue", slog.String("kind", string(kind)))
	defer span.End(&err)

	raw, mErr := json.Marshal(payload)
	if mErr != nil {
		return "", apperr.Wrap(apperr.CodeInvalidInput, "queue.PostgresQueue.Enqueue", "marshal payload failed", mErr)
	}
	id = obs.NewID(obs.PrefixQueueJob)
	runAt := time.Now().UTC().Add(max(0, delay))

	_, qErr := pq.pool.Exec(ctx, `
		INSERT INTO job_queue (id, kind, request_id, installation_id, payload_json, state, run_at)
		VALUES ($1, $2, $3, $4, $5, 'available', $6)
	`, id, string(kind), reqID, installationID, raw, runAt)
	if qErr != nil {
		return "", apperr.Wrap(apperr.CodeInternal, "queue.PostgresQueue.Enqueue", "insert failed", qErr)
	}
	return id, nil
}

func (pq *PostgresQueue) ClaimNext(ctx context.Context, now time.Time) (*Job, bool, error) {
	var j Job
	var kindStr string
	qErr := pq.pool.QueryRow(ctx, `
		UPDATE job_queue
		SET state = 'running', attempt = attempt + 1, updated_at = now()
		WHERE id = (
			SELECT id FROM job_queue
			WHERE state = 'available' AND run_at <= $1
			ORDER BY run_at ASC
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING id, kind, request_id, installation_id, payload_json, state, attempt, max_attempts, last_error, run_at
	`, now).Scan(&j.ID, &kindStr, &j.RequestID, &j.InstallationID, &j.Payload, &j.State, &j.Attempt, &j.MaxAttempts, &j.LastError, &j.RunAt)
	if qErr != nil {
		if errors.Is(qErr, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, apperr.Wrap(apperr.CodeInternal, "queue.PostgresQueue.ClaimNext", "claim query failed", qErr)
	}
	j.Kind = JobKind(kindStr)
	return &j, true, nil
}

func (pq *PostgresQueue) Complete(ctx context.Context, jobID string, attempt int) error {
	tag, err := pq.pool.Exec(ctx, `UPDATE job_queue SET state='completed',updated_at=now()
 WHERE id=$1 AND state='running' AND attempt=$2`, jobID, attempt)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrClaimLost
	}
	return err
}

func (pq *PostgresQueue) Fail(ctx context.Context, jobID string, attempt int, cause error, customDelay time.Duration) error {
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	if customDelay == 0 {
		customDelay = computeExponentialBackoff(attempt)
	}
	tag, err := pq.pool.Exec(ctx, `UPDATE job_queue
 SET state=CASE WHEN attempt>=max_attempts OR $5 THEN 'dead' ELSE 'available' END,
 last_error=$3,run_at=now()+($4 * interval '1 millisecond'),updated_at=now()
 WHERE id=$1 AND state='running' AND attempt=$2`, jobID, attempt, message, customDelay.Milliseconds(), customDelay < 0)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrClaimLost
	}
	return err
}

// ReapStuckJobs recovers orphaned `running` Postgres jobs whose worker died mid-flight past `stuckBefore`.
func (pq *PostgresQueue) ReapStuckJobs(ctx context.Context, stuckBefore time.Time) (reaped int, err error) {
	ctx, span := obs.StartSpan(ctx, "queue.PostgresQueue.ReapStuckJobs")
	defer span.End(&err)

	tag, qErr := pq.pool.Exec(ctx, `
		UPDATE job_queue
		SET state = CASE WHEN attempt >= max_attempts THEN 'dead' ELSE 'available' END,
		    last_error = 'worker lease expired (reaped)',
		    run_at = now(),
		    updated_at = now()
		WHERE state = 'running' AND updated_at < $1
	`, stuckBefore)
	if qErr != nil {
		return 0, apperr.Wrap(apperr.CodeInternal, "queue.PostgresQueue.ReapStuckJobs", "reap query failed", qErr)
	}
	return int(tag.RowsAffected()), nil
}

// Stats returns counts of Postgres queue jobs grouped by state.
func (pq *PostgresQueue) Stats(ctx context.Context) (QueueStats, error) {
	var s QueueStats
	rows, err := pq.pool.Query(ctx, `SELECT state, COUNT(*) FROM job_queue GROUP BY state`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int64
		if scanErr := rows.Scan(&st, &cnt); scanErr != nil {
			return s, scanErr
		}
		switch st {
		case "available":
			s.Available = cnt
		case "running":
			s.Running = cnt
		case "completed":
			s.Completed = cnt
		case "dead":
			s.Dead = cnt
		}
	}
	return s, rows.Err()
}

func computeExponentialBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		attempt = 1
	}
	sec := math.Min(3600, math.Pow(2, float64(attempt)))
	return time.Duration(sec) * time.Second
}
