package ghapp

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ledger"
	"github.com/trimci/trimci/internal/obs"
)

func measurementDue(pr domain.OptimizationPR, now time.Time) bool {
	return pr.State == domain.PRStateMerged && pr.MergedAt != nil && pr.WorkflowPath != "" && !strings.HasPrefix(pr.BranchName, TrimCIBranchPrefix+"rollback-") && !now.Before(pr.MergedAt.AddDate(0, 0, ledger.DefaultObservationWindowDays))
}

// RecoverMeasurements closes due windows even when no new webhook arrives.
// Only local observations are used. Replays must not resend notifications.
func (o *Orchestrator) RecoverMeasurements(ctx context.Context, now time.Time) error {
	prs, err := o.store.ListAllOptimizationPRs(ctx)
	if err != nil {
		return err
	}
	rows, err := o.store.ListRealizedSavings(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		seen[row.PRID] = true
	}
	byRepo := map[int64][]domain.OptimizationPR{}
	for _, pr := range prs {
		if !seen[pr.ID] && measurementDue(pr, now) {
			byRepo[pr.RepoID] = append(byRepo[pr.RepoID], pr)
		}
	}
	var failures error
	for id, pending := range byRepo {
		if err := ctx.Err(); err != nil {
			return err
		}
		repo, err := o.store.GetRepository(ctx, id)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if !repo.IsEnabled || repo.InstallationID <= 0 {
			continue
		}
		install, err := o.store.GetInstallation(ctx, repo.InstallationID)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if install.SuspendedAt != nil {
			continue
		}
		if err := o.measureWindow(ctx, id, pending, seen, false); err != nil {
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

func (o *Orchestrator) MonitorRegressions(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		sweep, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := o.RecoverMeasurements(sweep, time.Now().UTC()); err != nil && ctx.Err() == nil {
			obs.Logger(ctx).Warn("post-merge measurement sweep incomplete")
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
