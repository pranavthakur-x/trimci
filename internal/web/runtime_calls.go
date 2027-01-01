package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/store"
)

type observedCall struct {
	Target   string `json:"target"`
	Commit   string `json:"commit"`
	Attempts int    `json:"attempts"`
	Run      string `json:"run_id"`
	Attempt  int    `json:"attempt"`
}

// GitHub's referenced_workflows is a set, not an ordered call tree. Count
// each version once per attempt and never allocate parent runtime to it.
func (s *Server) observedCalls(r *http.Request, st store.EvidenceStore, access evidenceAccess, snapshot evidence.Snapshot) ([]observedCall, *dependencyGraph) {
	found := map[evidence.RuntimeCall]observedCall{}
	for _, a := range snapshot.Attempts {
		if a.Origin != evidence.Same || a.Collection != evidence.Complete {
			continue
		}
		seen := map[evidence.RuntimeCall]bool{}
		for _, call := range a.References {
			if seen[call] {
				continue
			}
			seen[call] = true
			row := found[call]
			row.Attempts++
			row.Run = strconv.FormatInt(a.Run, 10)
			row.Attempt = a.Number
			row.Commit = call.Commit
			found[call] = row
		}
	}
	var root string
	inventory := map[string][]byte{}
	ctx := r.Context()
	repos, err := s.activeStore().ListRepositories(ctx)
	if err != nil {
		return nil, nil
	}
	visible := map[string]string{}
	grants := map[int64]evidenceAccess{}
	for _, repo := range repos {
		if !repo.IsEnabled || repo.InstallationID <= 0 || repo.BackfillStatus == "scanning" {
			continue
		}
		grant, err := s.evidenceAccess(r, st, repo.ID)
		if err != nil || grant.Workspace != access.Workspace {
			continue
		}
		files, err := s.activeStore().ListWorkflowFiles(ctx, repo.ID)
		if err != nil {
			continue
		}
		for _, wf := range files {
			name := strings.ToLower(repo.FullName) + "/" + wf.Path
			visible[evidence.Digest(name)] = name
			inventory[name] = wf.RawYAML
			if repo.ID == access.RepoID && wf.GitHubWorkflowID == snapshot.Window.WorkflowID {
				root = name
			}
		}
		grants[repo.ID] = grant
	}
	var result []observedCall
	for call, row := range found {
		if name := visible[call.Target]; name != "" {
			row.Target = name
			result = append(result, row)
		}
	}
	graph := traceInventory(root, inventory)
	for repo, grant := range grants {
		current, err := s.evidenceAccess(r, st, repo)
		if err != nil || current != grant {
			return nil, nil
		}
	}
	slices.SortFunc(result, func(a, b observedCall) int { return strings.Compare(a.Target+a.Commit, b.Target+b.Commit) })
	return result[:min(len(result), 100)], graph
}
