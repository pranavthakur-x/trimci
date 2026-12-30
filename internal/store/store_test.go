package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/store"
)

func TestMemoryStore_ConcurrencyWebhookIdempotencyAndSnoozePreservation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := store.NewMemoryStore()

	// 1. Concurrent webhook delivery race test: 50 goroutines claiming the exact same X-GitHub-Delivery UUID!
	// Exactly ONE goroutine must win `firstTime == true`!
	var wg sync.WaitGroup
	var winners int64
	var mu sync.Mutex
	for g := 0; g < 50; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			first, err := st.ClaimWebhookDelivery(ctx, "deliv-uuid-999", "workflow_run")
			if err != nil {
				t.Errorf("unexpected claim error: %v", err)
				return
			}
			if first {
				mu.Lock()
				winners++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if winners != 1 {
		t.Fatalf("IDEMPOTENCY RACE BUG: expected exactly 1 winner, got %d", winners)
	}

	// 2. Snoozed / Ignored finding state must NEVER be clobbered by subsequent re-audit upserts!
	f1, err := st.UpsertFinding(ctx, domain.Finding{
		RepoID:               42,
		WorkflowPath:         ".github/workflows/ci.yml",
		JobID:                "test",
		RuleID:               domain.RuleMissingDepCache,
		Confidence:           domain.ConfidenceHigh,
		EstMonthlySavingsUSD: 120.0,
		Title:                "Enable npm cache",
	})
	if err != nil {
		t.Fatalf("upsert finding failed: %v", err)
	}

	snoozeUntil := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := st.UpdateFindingStatus(ctx, f1.ID, domain.FindingSnoozed, &snoozeUntil); err != nil {
		t.Fatalf("snooze update failed: %v", err)
	}

	// Re-audit upserts the same (RepoID, WorkflowPath, RuleID, JobID) with status="open":
	f2, err := st.UpsertFinding(ctx, domain.Finding{
		RepoID:               42,
		WorkflowPath:         ".github/workflows/ci.yml",
		JobID:                "test",
		RuleID:               domain.RuleMissingDepCache,
		Status:               domain.FindingOpen,
		Confidence:           domain.ConfidenceHigh,
		EstMonthlySavingsUSD: 135.0,
		Title:                "Enable npm cache",
	})
	if err != nil {
		t.Fatalf("second upsert failed: %v", err)
	}
	if f2.ID != f1.ID || f2.Status != domain.FindingSnoozed {
		t.Fatalf("SNOOZE CLOBBER BUG: expected finding %s to stay snoozed, got %+v", f1.ID, f2)
	}
}
