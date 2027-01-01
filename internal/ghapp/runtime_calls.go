package ghapp

import (
	"slices"
	"strings"

	"github.com/google/go-github/v88/github"
	"github.com/trimci/trimci/internal/investigation/evidence"
)

// Do not store a private dependency name or a moving ref in attempt facts.
// Only visible workflow paths can be joined back to this opaque identity.
func runtimeCalls(refs []*github.ReferencedWorkflow) []evidence.RuntimeCall {
	var out []evidence.RuntimeCall
	seen := map[evidence.RuntimeCall]bool{}
	for _, ref := range refs {
		if ref == nil || !gitObject.MatchString(ref.GetSHA()) {
			continue
		}
		path, _, _ := strings.Cut(ref.GetPath(), "@")
		fields := strings.SplitN(path, "/", 3)
		if len(fields) != 3 || fields[0] == "" || fields[1] == "" || !workflowPath.MatchString(fields[2]) {
			continue
		}
		call := evidence.RuntimeCall{Target: evidence.Digest(strings.ToLower(fields[0]+"/"+fields[1]) + "/" + fields[2]), Commit: ref.GetSHA()}
		if seen[call] {
			continue
		}
		seen[call] = true
		out = append(out, call)
		if len(out) == 100 {
			break
		}
	}
	slices.SortFunc(out, func(a, b evidence.RuntimeCall) int { return strings.Compare(a.Target+a.Commit, b.Target+b.Commit) })
	return out
}
