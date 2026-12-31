package validation

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/guard"
)

type Reference struct {
	Name     string
	Ref      string
	Workflow bool
	Pinned   bool
	Inherits bool
	Location Location
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)
var safeRef = regexp.MustCompile(`^[A-Za-z0-9_./+-]{1,100}$`)

func (s *scan) recordRef(uses string, loc Location, workflow, inherits bool, lockedSHA string) {
	name, ref, pinned := astutil.RemoteReference(uses)
	if name == "" {
		return
	}
	if !workflow && astutil.IsCommitSHA(lockedSHA) {
		ref, pinned = lockedSHA, true
	}
	if !pinned {
		s.unpinned = append(s.unpinned, loc)
		switch strings.ToLower(ref) {
		case "main", "master", "head", "latest":
			s.branchRef = true
		}
	}
	if inherits {
		s.inherited = append(s.inherited, loc)
	}
	if len(name) > 256 || !safeName.MatchString(name) || guard.ScrubSecretsAndPII(name) != name || !safeRef.MatchString(ref) || guard.ScrubSecretsAndPII(ref) != ref {
		return
	}
	parts := strings.SplitN(name, "/", 3)
	name = strings.ToLower(parts[0] + "/" + parts[1])
	if len(parts) == 3 {
		name += "/" + parts[2]
	}
	if pinned {
		ref = strings.ToLower(ref)
	}
	s.References = append(s.References, Reference{name, ref, workflow, pinned, inherits, loc})
}

type Caller struct {
	RepoID   int64  `json:"repo_id"`
	Ref      string `json:"ref"`
	Pinned   bool   `json:"pinned"`
	Inherits bool   `json:"inherits,omitempty"`
	Location
}
type Shared struct {
	Name       string   `json:"name"`
	Workflow   bool     `json:"workflow"`
	Repos      int      `json:"repos"`
	Versions   int      `json:"versions"`
	Unpinned   int      `json:"unpinned_repos"`
	Inheriting int      `json:"inheriting_repos"`
	Callers    []Caller `json:"callers"`
	Total      int      `json:"total"`
}

// Compare uses only caller snapshots already scoped to the active workspace.
// Ref diversity is a review signal. Versions need not be interchangeable.
func Compare(visible map[int64][]Reference) []Shared {
	type key struct {
		name     string
		workflow bool
	}
	groups := map[key][]Caller{}
	for repo, refs := range visible {
		for _, r := range refs {
			k := key{r.Name, r.Workflow}
			groups[k] = append(groups[k], Caller{repo, r.Ref, r.Pinned, r.Inherits, r.Location})
		}
	}
	var out []Shared
	for k, calls := range groups {
		repos, unpin, inherit := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
		refs := map[string]bool{}
		for _, c := range calls {
			repos[c.RepoID] = true
			refs[c.Ref] = true
			if !c.Pinned {
				unpin[c.RepoID] = true
			}
			if c.Inherits {
				inherit[c.RepoID] = true
			}
		}
		if len(repos) < 2 || (!k.workflow && len(refs) == 1 && len(unpin) == 0) {
			continue
		}
		slices.SortFunc(calls, func(a, b Caller) int {
			if a.Inherits != b.Inherits {
				if a.Inherits {
					return -1
				}
				return 1
			}
			if a.Pinned != b.Pinned {
				if a.Pinned {
					return 1
				}
				return -1
			}
			return cmp.Or(cmp.Compare(a.RepoID, b.RepoID), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Job, b.Job))
		})
		out = append(out, Shared{k.name, k.workflow, len(repos), len(refs), len(unpin), len(inherit), calls[:min(50, len(calls))], len(calls)})
	}
	slices.SortFunc(out, func(a, b Shared) int {
		return cmp.Or(cmp.Compare(b.Inheriting, a.Inheriting), cmp.Compare(b.Unpinned, a.Unpinned), cmp.Compare(b.Repos, a.Repos), cmp.Compare(b.Versions, a.Versions), cmp.Compare(a.Name, b.Name))
	})
	return out[:min(50, len(out))]
}
