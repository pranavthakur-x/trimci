package ratelimit_test

import (
	"sync"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/ratelimit"
)

func TestTracker_ConcurrentUpdatesAndExpiredWindowReset(t *testing.T) {
	t.Parallel()

	tr := ratelimit.NewTracker(400)
	now := time.Now().UTC()

	// Concurrent updates across 40 goroutines must be 100% data-race free.
	var wg sync.WaitGroup
	for g := 0; g < 40; g++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tr.UpdateFromGitHubHeaders(int64(i%3), 100+i, now.Add(10*time.Minute))
			_, _ = tr.AllowBackgroundWork(int64(i%3), now)
			_, _ = tr.AllowCriticalWork(int64(i%3), now)
		}(g)
	}
	wg.Wait()

	// Edge case: Once `now` passes `resetAt`, low `remaining` from the previous hour must automatically unblock!
	pastReset := now.Add(-1 * time.Minute)
	tr.UpdateFromGitHubHeaders(999, 0, pastReset)
	if ok, wait := tr.AllowBackgroundWork(999, now); !ok || wait != 0 {
		t.Fatalf("expected expired rate-limit window to automatically unblock, got ok=%v wait=%v", ok, wait)
	}
}
