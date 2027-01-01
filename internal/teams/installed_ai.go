package teams

import (
	"context"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
)

// InstalledPolicy is bound to the permission epochs at the time of consent.
// Reinstalling or rebinding a repository requires new consent.
type InstalledPolicy struct {
	Scope    evidence.Scope
	Workflow int64
	Goal     evidence.Goal
	Actor    int64
	ID       string
}

func (s *Service) SetInstalledPolicy(ctx context.Context, p InstalledPolicy, enable bool) error {
	if !p.Scope.Valid() || !p.Goal.IsValid() || p.Workflow <= 0 {
		return ErrInvalid
	}
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[p.Scope.Workspace]
		a, err := access(w, p.Actor)
		id := p.Scope.RepoID
		if err != nil || a.Role != "owner" || d.Repos[id] != p.Scope.Workspace || max(1, d.GrantEpochs[id]) != p.Scope.GrantEpoch {
			return ErrForbidden
		}
		if !enable {
			delete(w.InstalledPolicies, id)
			return nil
		}
		if w.InstalledPolicies == nil {
			w.InstalledPolicies = map[int64]InstalledPolicy{}
		}
		p.ID = obs.NewID("policy")
		w.InstalledPolicies[id] = p
		return nil
	})
}

func (s *Service) InstalledPolicy(ctx context.Context, repo int64) (InstalledPolicy, error) {
	var policy InstalledPolicy
	err := s.read(ctx, func(d *state) error {
		w := d.Workspaces[d.Repos[repo]]
		if w == nil {
			return nil
		}
		p := w.InstalledPolicies[repo]
		if p.ID != "" && w.Members[p.Actor].Role == "owner" && p.Scope.GrantEpoch == max(1, d.GrantEpochs[repo]) && p.Scope.Workspace == w.ID {
			policy = p
		}
		return nil
	})
	return policy, err
}

// Reserve one automatic send per UTC day and repository. Count uncertain
// provider calls against the limit even when no customer credit is charged.
func (s *Service) StartInstalled(ctx context.Context, p InstalledPolicy, key string) (ScanDecision, error) {
	return s.startDecision(ctx, p.Scope.Workspace, p.Actor, key, time.Now().UTC().Add(14*24*time.Hour), &p)
}

func validPolicy(d *state, w *workspace, p InstalledPolicy) bool {
	id := p.Scope.RepoID
	return p.ID != "" && w.InstalledPolicies[id] == p && d.Repos[id] == w.ID && max(1, d.GrantEpochs[id]) == p.Scope.GrantEpoch && w.Members[p.Actor].Role == "owner"
}
