package janitor

import (
	"context"
	"log/slog"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
)

const (
	// DefaultStuckJobTimeout is the lease threshold after which a `running` worker job is reaped.
	DefaultStuckJobTimeout = 10 * time.Minute
	// DefaultMaxDraftPRAge prevents zombie Draft PRs (whose repo disabled CI) from blocking `MaxOpenPRs` forever.
	DefaultMaxDraftPRAge = 7 * 24 * time.Hour
)

// SweepReport summarizes self-healing lifecycle actions taken during a maintenance pass.
type SweepReport struct {
	WokenSnoozedFindings   int `json:"woken_snoozed_findings"`
	ExpiredZombieDraftPRs  int `json:"expired_zombie_draft_prs"`
	ReapedStuckQueueJobs   int `json:"reaped_stuck_queue_jobs"`
}

// WakeExpiredSnoozedFindings transitions snoozed findings whose `SnoozedUntil <= now` back to `FindingOpen`
// so 30-day snooze checkboxes automatically resurface without manual intervention.
func WakeExpiredSnoozedFindings(ctx context.Context, st store.Store, now time.Time) (woken int, err error) {
	ctx, span := obs.StartSpan(ctx, "janitor.WakeExpiredSnoozedFindings")
	defer span.End(&err)

	if st == nil {
		return 0, nil
	}
	findings, lErr := st.ListAllFindings(ctx)
	if lErr != nil {
		return 0, lErr
	}
	for _, f := range findings {
		if f.Status == domain.FindingSnoozed && f.SnoozedUntil != nil && !f.SnoozedUntil.After(now) {
			if uErr := st.UpdateFindingStatus(ctx, f.ID, domain.FindingOpen, nil); uErr != nil {
				return woken, uErr
			}
			woken++
		}
	}
	span.AddAttr(slog.Int("woken_count", woken))
	return woken, nil
}

// ExpireAbandonedDraftPRs retires silent `draft` PRs that never received a CI completion webhook within `maxAge`
// (e.g., workflows disabled, runner pool offline, or branch deleted externally), freeing the repo's `MaxOpenPRs` slot.
func ExpireAbandonedDraftPRs(ctx context.Context, st store.Store, now time.Time, maxAge time.Duration) (expired int, err error) {
	ctx, span := obs.StartSpan(ctx, "janitor.ExpireAbandonedDraftPRs")
	defer span.End(&err)

	if st == nil {
		return 0, nil
	}
	if maxAge <= 0 {
		maxAge = DefaultMaxDraftPRAge
	}
	cutoff := now.Add(-maxAge)

	prs, lErr := st.ListAllOptimizationPRs(ctx)
	if lErr != nil {
		return 0, lErr
	}
	for _, pr := range prs {
		if pr.State != domain.PRStateDraft {
			continue
		}
		lastTouch := pr.UpdatedAt
		if lastTouch.IsZero() {
			lastTouch = pr.CreatedAt
		}
		if !lastTouch.IsZero() && lastTouch.Before(cutoff) {
			pr.State = domain.PRStateClosedRegressed
			pr.BenchmarkStatus = domain.BenchFailedCI
			pr.FailureReason = "draft benchmark TTL expired without CI completion"
			if uErr := st.UpsertOptimizationPR(ctx, pr); uErr != nil {
				return expired, uErr
			}
			if pr.FindingID != "" {
				_ = st.UpdateFindingStatus(ctx, pr.FindingID, domain.FindingOpen, nil)
			}
			expired++
		}
	}
	span.AddAttr(slog.Int("expired_draft_prs", expired))
	return expired, nil
}

// RunMaintenanceSweep executes all periodic TTL & self-healing checks in one traced operation.
func RunMaintenanceSweep(ctx context.Context, st store.Store, q queue.Queue, now time.Time) (rep SweepReport, err error) {
	ctx, _ = obs.EnsureRequestID(ctx)
	ctx, span := obs.StartSpan(ctx, "janitor.RunMaintenanceSweep")
	defer span.End(&err)

	woken, wErr := WakeExpiredSnoozedFindings(ctx, st, now)
	rep.WokenSnoozedFindings = woken
	if wErr != nil {
		return rep, wErr
	}

	expired, eErr := ExpireAbandonedDraftPRs(ctx, st, now, DefaultMaxDraftPRAge)
	rep.ExpiredZombieDraftPRs = expired
	if eErr != nil {
		return rep, eErr
	}

	if q != nil {
		reaped, rErr := q.ReapStuckJobs(ctx, now.Add(-DefaultStuckJobTimeout))
		rep.ReapedStuckQueueJobs = reaped
		if rErr != nil {
			return rep, rErr
		}
	}
	return rep, nil
}
