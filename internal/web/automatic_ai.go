package web

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/teams"
)

func (s *Server) runAutomaticAI(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scan, err := s.scans.ClaimAI(ctx)
			if errors.Is(err, scans.ErrMissing) {
				continue
			}
			if err == nil {
				status := s.automaticAI(ctx, scan)
				err = s.scans.FinishAI(ctx, scan, status)
			}
			if err != nil && ctx.Err() == nil {
				obs.Logger(ctx).Error("automatic analysis storage failure", slog.String("scan_id", scan.ID))
			}
		}
	}
}

func (s *Server) automaticAI(ctx context.Context, scan scans.Scan) (status string) {
	defer func() {
		if recover() != nil {
			status = "failed"
			obs.Logger(ctx).Error("automatic analysis interrupted", slog.String("scan_id", scan.ID))
		}
	}()
	if len(scan.Workflows) == 0 || !scan.AutoGoal.IsValid() || !s.assistClient().Enabled() || !freshScan(scan, time.Minute) {
		return "skipped"
	}
	input := assist.NewCase(scan.Workflows[0], scan.AutoGoal)
	if len(input.Options) == 0 {
		return "skipped"
	}
	key := scanKeyForAI(scan.ID, 0, scan.AutoGoal)
	if err := s.executeDecision(ctx, scan, scan.Actor, key, input); err != nil {
		return "failed"
	}
	saved, err := s.teams.Decision(ctx, scan.Workspace, scan.Actor, key)
	if err == nil && saved.Status == "completed" {
		return "completed"
	}
	return "failed"
}

func (s *Server) executeDecision(ctx context.Context, scan scans.Scan, actor int64, key string, input assist.Case) error {
	prior, err := s.teams.StartDecision(ctx, scan.Workspace, actor, key, scan.Created.Add(24*time.Hour))
	if err != nil || prior.Status != "" {
		return err
	}
	authorized := func(ctx context.Context) bool {
		a, err := s.teams.Access(ctx, scan.Workspace, teams.Identity{ID: actor})
		if err != nil || a.Role != "owner" && a.Role != "admin" {
			return false
		}
		current, err := s.scans.Get(ctx, scan.Workspace, scan.ID)
		return err == nil && (current.State == scans.Partial || current.State == scans.Complete) && current.RepositoryID == scan.RepositoryID && freshScan(current, time.Minute)
	}
	return s.settleAI(ctx, scan.Workspace, actor, key, input, authorized)
}

func (s *Server) settleAI(ctx context.Context, workspace string, actor int64, key string, input assist.Case, authorized func(context.Context) bool) error {
	input.BeforeSend = func(ctx context.Context, ordinal int) error {
		return s.teams.RecordTurn(ctx, workspace, actor, key, ordinal)
	}
	probe, callErr := s.assistClient().SelectProbe(ctx, input, authorized)
	if callErr != nil || ctx.Err() != nil || !authorized(ctx) {
		probe = ""
		obs.Logger(ctx).Warn("analysis withheld", slog.String("workspace", workspace), slog.String("goal", string(input.Goal)))
	}
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.teams.FinishDecision(settle, workspace, actor, key, probe)
}
