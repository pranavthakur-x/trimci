package web

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

type installedJob struct {
	PolicyID                  string
	RepoID, WorkflowID, RunID int64
	Attempt                   int
}

func (s *Server) ScheduleInstalledAI(ctx context.Context, run domain.WorkflowRun) error {
	if s.cfg.Queue == nil || run.ID <= 0 || run.RunAttempt <= 0 || run.IsForkPR || run.Status != "completed" {
		return nil
	}
	p, err := s.teams.InstalledPolicy(ctx, run.RepoID)
	if err != nil || p.ID == "" || p.Workflow != run.WorkflowID || !s.cfg.EvidenceWorkspaces[p.Scope.Workspace] {
		return err
	}
	_, err = s.cfg.Queue.Enqueue(ctx, queue.JobInstalledAI, p.Scope.InstallationID, installedJob{p.ID, run.RepoID, run.WorkflowID, run.ID, run.RunAttempt}, 0)
	return err
}

func installedKey(p teams.InstalledPolicy, snap evidence.Snapshot) (string, error) {
	id, err := evidence.SnapshotID(p.Scope, snap, 0)
	return "installed:" + string(p.Goal) + ":" + id, err
}

func (s *Server) RunInstalledAI(ctx context.Context, job *queue.Job) error {
	var payload installedJob
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		return err
	}
	p, err := s.teams.InstalledPolicy(ctx, payload.RepoID)
	if err != nil || p.ID == "" || p.ID != payload.PolicyID || p.Scope.InstallationID != job.InstallationID || p.Workflow != payload.WorkflowID || !s.cfg.EvidenceWorkspaces[p.Scope.Workspace] {
		return err
	}
	st, ok := s.activeStore().(store.EvidenceStore)
	if !ok || !s.assistClient().Enabled() {
		return nil
	}
	end := time.Now().UTC()
	window := evidence.Window{WorkflowID: p.Workflow, Start: end.AddDate(0, 0, -evidence.MaxDays), End: end}
	snapshot, err := st.ReadEvidence(ctx, p.Scope, window)
	if err != nil {
		return err
	}
	var trusted bool
	for _, a := range snapshot.Attempts {
		if a.Run == payload.RunID && a.Number == payload.Attempt && a.Origin == evidence.Same && a.Collection == evidence.Complete && a.Status == "completed" {
			trusted = true
			break
		}
	}
	if !trusted {
		return nil
	}
	key, err := installedKey(p, snapshot)
	if err != nil {
		return err
	}
	input, err := installedInput(ctx, snapshot, p.Goal)
	if err != nil || len(input.Options) == 0 {
		return err
	}
	prior, err := s.teams.StartInstalled(ctx, p, key)
	if errors.Is(err, teams.ErrInsufficientCredits) || errors.Is(err, teams.ErrConflict) || errors.Is(err, teams.ErrForbidden) {
		return nil
	}
	if err != nil || prior.Status != "" {
		return err
	}
	authorized := func(ctx context.Context) bool {
		latest, err := s.teams.InstalledPolicy(ctx, p.Scope.RepoID)
		if err != nil || latest != p {
			return false
		}
		current, err := st.ReadEvidence(ctx, p.Scope, window)
		if err != nil {
			return false
		}
		currentKey, err := installedKey(p, current)
		return err == nil && currentKey == key
	}
	return s.settleAI(ctx, p.Scope.Workspace, p.Actor, key, input, authorized)
}

func installedInput(ctx context.Context, snap evidence.Snapshot, goal evidence.Goal) (assist.Case, error) {
	report, err := evidence.Evaluate(ctx, snap, goal)
	if err != nil {
		return assist.Case{}, err
	}
	page, err := evidence.Jobs(ctx, snap, "", "")
	if err != nil {
		return assist.Case{}, err
	}
	return assist.NewCase(scans.Workflow{Reports: map[evidence.Goal]evidence.Report{goal: report}, Jobs: page.Rows}, goal), nil
}
