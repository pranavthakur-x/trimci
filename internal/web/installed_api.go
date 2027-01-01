package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/trimci/trimci/internal/experiment"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/strictjson"
	"github.com/trimci/trimci/internal/teams"
)

func (s *Server) installedAIView(r *http.Request, a evidenceAccess, q evidenceQuery, snap evidence.Snapshot) (any, error) {
	ctx := r.Context()
	target := teams.InstalledPolicy{Scope: a.Scope, Workflow: q.window.WorkflowID, Goal: q.goal, Actor: a.actor}
	configured := s.assistClient().Enabled() && s.cfg.Queue != nil && s.cfg.EvidenceCollector != nil && s.cfg.EvidenceCollector.Workspaces[a.Workspace]
	if r.Method == http.MethodPost {
		if a.role != "owner" || !guard.VerifySameOriginBrowserPOST(r) {
			return nil, hidden()
		}
		var enable *bool
		if !strictjson.Object(http.MaxBytesReader(nil, r.Body, 256), map[string]any{"enable": &enable}) || enable == nil || *enable && !configured {
			return nil, invalidQuery()
		}
		if err := s.teams.SetInstalledPolicy(ctx, target, *enable); err != nil {
			return nil, accessError(err)
		}
	}
	policy, err := s.teams.InstalledPolicy(ctx, q.repo)
	if err != nil {
		return nil, unavailable()
	}
	enabled := policy.ID != "" && policy.Scope == a.Scope
	view := map[string]any{"owner": a.role == "owner", "configured": configured, "enabled": enabled, "selected": enabled && policy.Goal == q.goal && policy.Workflow == target.Workflow}
	key, err := installedKey(target, snap)
	if err != nil {
		return nil, unavailable()
	}
	saved, err := s.teams.Decision(ctx, a.Workspace, a.actor, key)
	if err != nil {
		return nil, accessError(err)
	}
	view["status"] = saved.Status
	if saved.Status == "completed" {
		input, err := installedInput(ctx, snap, q.goal)
		if err != nil {
			return nil, unavailable()
		}
		name, n, _ := strings.Cut(saved.Probe, "/")
		sample, err := strconv.Atoi(n)
		probe, ok := input.Options[name]
		if !ok || err != nil || sample < 1 || sample > len(input.Samples) {
			return nil, stale()
		}
		view["probe"] = probe
		view["sample"] = input.Samples[sample-1]
		view["assessment"] = input.Samples[sample-1].Assessment(name)
		view["protocol"], _ = experiment.Design(name)
	}
	return view, nil
}
