package janitor_test

import (
	"context"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/janitor"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
)

func TestRunMaintenanceSweep_WakesSnoozesExpiresZombieDraftsAndReapsStuckJobs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)

	st := store.NewMemoryStore()
	mq := queue.NewMemoryQueue()

	// 1. Seed one expired snoozed finding and one still-active snoozed finding
	expiredSnooze := now.Add(-2 * time.Hour)
	activeSnooze := now.Add(15 * 24 * time.Hour)

	f1, _ := st.UpsertFinding(ctx, domain.Finding{
		RepoID:       10,
		WorkflowPath: ".github/workflows/ci.yml",
		RuleID:       domain.RuleConcurrencyCancel,
		Status:       domain.FindingSnoozed,
		SnoozedUntil: &expiredSnooze,
	})
	f2, _ := st.UpsertFinding(ctx, domain.Finding{
		RepoID:       10,
		WorkflowPath: ".github/workflows/ci.yml",
		RuleID:       domain.RuleMissingJobTimeout,
		JobID:        "build",
		Status:       domain.FindingSnoozed,
		SnoozedUntil: &activeSnooze,
	})

	// 2. Seed a zombie Draft PR created 10 days ago whose CI never completed
	f3, _ := st.UpsertFinding(ctx, domain.Finding{
		RepoID:       10,
		WorkflowPath: ".github/workflows/deploy.yml",
		RuleID:       domain.RuleMissingDepCache,
		JobID:        "deploy",
		Status:       domain.FindingPRCreated,
	})
	zombieCreated := now.Add(-10 * 24 * time.Hour)
	_ = st.UpsertOptimizationPR(ctx, domain.OptimizationPR{
		ID:              "pr_zombie_1",
		FindingID:       f3.ID,
		RepoID:          10,
		GitHubPRNumber:  77,
		BranchName:      "trimci/opt-missing_dep_cache-77",
		State:           domain.PRStateDraft,
		BenchmarkStatus: domain.BenchPending,
		CreatedAt:       zombieCreated,
	})
	// Note: UpsertOptimizationPR stamps UpdatedAt=time.Now(), so run sweep relative to a future `sweepTime` 8 days ahead!
	sweepTime := time.Now().UTC().Add(8 * 24 * time.Hour)

	// Re-align f2's activeSnooze to still be in the future at sweepTime
	futureSnooze := sweepTime.Add(10 * 24 * time.Hour)
	_ = st.UpdateFindingStatus(ctx, f2.ID, domain.FindingSnoozed, &futureSnooze)

	// 3. Enqueue and claim a job so it sits in `running` state past the 10-minute lease
	jobID, _ := mq.Enqueue(ctx, queue.JobRepoBackfillAndAudit, 99, map[string]string{"repo": "acme/app"}, 0)
	claimedAt := sweepTime.Add(-25 * time.Minute)
	if _, ok, _ := mq.ClaimNext(ctx, claimedAt); !ok {
		t.Fatalf("expected job to be claimed")
	}

	rep, err := janitor.RunMaintenanceSweep(ctx, st, mq, sweepTime)
	if err != nil {
		t.Fatalf("RunMaintenanceSweep failed: %v", err)
	}
	if rep.WokenSnoozedFindings != 1 {
		t.Fatalf("expected 1 expired snoozed finding woken, got %d", rep.WokenSnoozedFindings)
	}
	if rep.ExpiredZombieDraftPRs != 1 {
		t.Fatalf("expected 1 zombie draft PR expired, got %d", rep.ExpiredZombieDraftPRs)
	}
	if rep.ReapedStuckQueueJobs != 1 {
		t.Fatalf("expected 1 stuck running queue job reaped, got %d", rep.ReapedStuckQueueJobs)
	}

	gotF1, _ := st.GetFinding(ctx, f1.ID)
	if gotF1.Status != domain.FindingOpen || gotF1.SnoozedUntil != nil {
		t.Fatalf("expected f1 woken to FindingOpen with nil SnoozedUntil, got %+v", gotF1)
	}
	gotF2, _ := st.GetFinding(ctx, f2.ID)
	if gotF2.Status != domain.FindingSnoozed {
		t.Fatalf("expected f2 to remain snoozed, got %s", gotF2.Status)
	}
	gotPR, found, _ := st.GetOptimizationPRByNumber(ctx, 10, 77)
	if !found || gotPR.State != domain.PRStateClosedRegressed {
		t.Fatalf("expected zombie draft PR closed, got %+v", gotPR)
	}
	reapedJob, ok := mq.InspectJob(jobID)
	if !ok || reapedJob.State != "available" {
		t.Fatalf("expected stuck job returned to available state, got %+v", reapedJob)
	}
}
