package queue_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/ratelimit"
)

func TestQueueAndRateLimiter_RequestIDPropagationRetryAndDeadLetter(t *testing.T) {
	t.Parallel()

	// 1. Rate-limit safety reserve & 429 Retry-After test
	rl := ratelimit.NewTracker(400)
	now := time.Now().UTC()
	rl.UpdateFromGitHubHeaders(77, 250, now.Add(20*time.Minute))
	if ok, wait := rl.AllowBackgroundWork(77, now); ok || wait <= 0 {
		t.Fatalf("expected background work paused when remaining=250 < 400 reserve")
	}
	if ok, _ := rl.AllowCriticalWork(77, now); !ok {
		t.Fatalf("expected critical live PR work STILL allowed when remaining=250!")
	}
	rl.RecordSecondaryAbuseCooldown(77, 45*time.Second, now)
	if ok, _ := rl.AllowCriticalWork(77, now); ok {
		t.Fatalf("expected secondary 429 cooldown to pause all work for 45s")
	}

	// 2. Async RequestID trace continuity & retry/dead-letter behavior
	mq := queue.NewMemoryQueue()
	wp := queue.NewWorkerPool(mq, 10*time.Millisecond)

	origCtx := obs.WithRequestID(context.Background(), "req_webhook_origin_999")
	var capturedReqID string
	var attempts atomic.Int32

	wp.Register(queue.JobRepoBackfillAndAudit, func(ctx context.Context, job *queue.Job) error {
		capturedReqID = obs.RequestID(ctx)
		n := attempts.Add(1)
		if n == 1 {
			// Non-retryable error must dead-letter immediately without 5 retries!
			return apperr.New(apperr.CodeInvalidInput, "worker.test", "permanent bad payload")
		}
		return nil
	})

	if _, err := mq.Enqueue(origCtx, queue.JobRepoBackfillAndAudit, 77, map[string]int{"repo_id": 1}, 0); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	processed, _ := wp.ProcessOne(context.Background())
	if !processed || capturedReqID != "req_webhook_origin_999" {
		t.Fatalf("REQUEST ID LOST ACROSS QUEUE: expected req_webhook_origin_999, got %q", capturedReqID)
	}

	// Non-retryable error must have dead-lettered the job on attempt 1!
	if processedAgain, _ := wp.ProcessOne(context.Background()); processedAgain {
		t.Fatalf("expected non-retryable CodeInvalidInput job to dead-letter immediately")
	}
}

func TestWorkerPool_PanicRecoveryShieldAndStuckJobReaper(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mq := queue.NewMemoryQueue()
	wp := queue.NewWorkerPool(mq, 10*time.Millisecond)

	// 1. Register a handler that panics violently; WorkerPool MUST recover without crashing the process!
	wp.Register(queue.JobBenchmarkEval, func(_ context.Context, _ *queue.Job) error {
		panic("simulated nil pointer dereference inside benchmark handler")
	})

	panicJobID, err := mq.Enqueue(ctx, queue.JobBenchmarkEval, 12, map[string]int{"pr": 5}, 0)
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	processed, execErr := wp.ProcessOne(ctx)
	if !processed || !apperr.IsCode(execErr, apperr.CodeInternal) {
		t.Fatalf("expected panic to be recovered as apperr.CodeInternal, got processed=%v err=%v", processed, execErr)
	}
	snap, ok := mq.InspectJob(panicJobID)
	if !ok || snap.State != "available" || snap.Attempt != 1 {
		t.Fatalf("expected panicked retryable job scheduled for backoff retry on attempt 1, got %+v", snap)
	}

	// 2. Simulate an orphaned `running` job whose worker hung/crashed past the 10-minute lease and reap it!
	stuckID, _ := mq.Enqueue(ctx, queue.JobCheckboxAction, 12, map[string]int{"issue": 7}, 0)
	claimTime := time.Now().UTC().Add(time.Second)
	if _, claimed, _ := mq.ClaimNext(ctx, claimTime); !claimed {
		t.Fatalf("expected stuck job to be claimed")
	}
	reaped, rErr := mq.ReapStuckJobs(ctx, claimTime.Add(20*time.Minute))
	if rErr != nil || reaped != 1 {
		t.Fatalf("expected 1 stuck running job reaped, got reaped=%d err=%v", reaped, rErr)
	}
	afterReap, _ := mq.InspectJob(stuckID)
	if afterReap.State != "available" {
		t.Fatalf("expected reaped job state reset to available, got %s", afterReap.State)
	}
}

func TestStaleClaimCannotCompleteOrFailReplacement(t *testing.T) {
	ctx := t.Context()
	q := queue.NewMemoryQueue()
	id, err := q.Enqueue(ctx, queue.JobBenchmarkEval, 1, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	first, ok, err := q.ClaimNext(ctx, time.Now())
	if err != nil || !ok {
		t.Fatal("first claim", err)
	}
	if count, err := q.ReapStuckJobs(ctx, time.Now().Add(time.Minute)); err != nil || count != 1 {
		t.Fatal("reclaim", err)
	}
	next, ok, err := q.ClaimNext(ctx, time.Now())
	if err != nil || !ok {
		t.Fatal("replacement", err)
	}
	if q.Complete(ctx, id, first.Attempt) != queue.ErrClaimLost || q.Fail(ctx, id, first.Attempt, nil, -1) != queue.ErrClaimLost {
		t.Fatal("stale worker changed job")
	}
	if err := q.Complete(ctx, id, next.Attempt); err != nil {
		t.Fatal(err)
	}
}

func TestCheckpointLease(t *testing.T) {
	q := queue.NewMemoryQueue()
	ctx := t.Context()
	id, err := q.Enqueue(ctx, queue.JobEvidenceHistory, 3, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	wp := queue.NewWorkerPool(q, time.Second)
	wp.Register(queue.JobEvidenceHistory, func(ctx context.Context, j *queue.Job) error { return queue.Continue(2, time.Hour) })
	if ok, err := wp.ProcessOne(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, ok, _ := q.ClaimNext(ctx, time.Now()); ok {
		t.Fatal("early retry")
	}
	next, ok, err := q.ClaimNext(ctx, time.Now().Add(2*time.Hour))
	if err != nil || !ok || next.ID != id || next.Attempt != 2 || string(next.Payload) != "2" {
		t.Fatal(next, err)
	}
	if err := q.Advance(ctx, id, 1, []byte("3"), time.Second); err == nil {
		t.Fatal("stale worker advanced cursor")
	}
}
