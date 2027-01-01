package web

import (
	"slices"
	"strings"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/investigation/evidence"
)

type dependencyEdge struct {
	Caller  string `json:"caller"`
	Target  string `json:"target"`
	Binding string `json:"binding"`
}
type dependencyGraph struct {
	Root    string           `json:"root"`
	Edges   []dependencyEdge `json:"edges"`
	Partial bool             `json:"partial"`
}

// Resolve only literal workflow targets in the currently authorized inventory.
// The default-branch inventory cannot prove which historical revision ran.
func workflowTarget(repo, uses string) (target, binding string) {
	if strings.Contains(uses, "${{") {
		return "", ""
	}
	if strings.HasPrefix(uses, "./.github/workflows/") {
		return repo + "/" + uses[2:], "same revision"
	}
	name, ref, ok := strings.Cut(uses, "@")
	parts := strings.SplitN(name, "/", 3)
	if !ok || ref == "" || len(parts) != 3 || !strings.HasPrefix(parts[2], ".github/workflows/") {
		return "", ""
	}
	binding = "moving ref"
	if len(ref) == 40 && strings.Trim(ref, "abcdef0123456789ABCDEF") == "" {
		binding = "pinned " + ref
	}
	return strings.ToLower(parts[0]+"/"+parts[1]) + "/" + parts[2], binding
}

func traceInventory(root string, files map[string][]byte) *dependencyGraph {
	if root == "" {
		return nil
	}
	graph := &dependencyGraph{Root: root}
	outgoing := map[string][]dependencyEdge{}
	incoming := map[string][]dependencyEdge{}
	unknown := map[string]bool{}
	budget := 16 << 20
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		raw := files[name]
		if len(raw) == 0 || len(raw) > evidence.MaxSourceBytes || len(raw) > budget {
			graph.Partial = true
			continue
		}
		budget -= len(raw)
		wf, issues := actionlint.Parse(raw)
		if wf == nil || len(issues) > 0 || len(wf.Jobs) > 256 {
			graph.Partial = true
			continue
		}
		path := strings.SplitN(name, "/", 3)
		if len(path) != 3 {
			continue
		}
		for _, job := range wf.Jobs {
			if job.WorkflowCall == nil || job.WorkflowCall.Uses == nil {
				continue
			}
			target, binding := workflowTarget(path[0]+"/"+path[1], job.WorkflowCall.Uses.Value)
			if _, ok := files[target]; !ok {
				unknown[name] = true
				continue
			}
			edge := dependencyEdge{name, target, binding}
			outgoing[name] = append(outgoing[name], edge)
			incoming[target] = append(incoming[target], edge)
		}
	}
	// Traverse both directions separately. Sibling dependencies of an upstream
	// consumer are not necessarily dependencies of the selected workflow.
	seen := map[dependencyEdge]bool{}
	for _, reverse := range []bool{false, true} {
		visited := map[string]bool{root: true}
		todo := []string{root}
		for len(todo) > 0 {
			here := todo[0]
			todo = todo[1:]
			graph.Partial = graph.Partial || unknown[here]
			edges := outgoing[here]
			if reverse {
				edges = incoming[here]
			}
			for _, e := range edges {
				if !seen[e] {
					seen[e] = true
					graph.Edges = append(graph.Edges, e)
				}
				next := e.Target
				if reverse {
					next = e.Caller
				}
				if !visited[next] {
					visited[next] = true
					todo = append(todo, next)
				}
			}
		}
	}
	slices.SortFunc(graph.Edges, func(a, b dependencyEdge) int {
		return strings.Compare(a.Caller+"\x00"+a.Target+"\x00"+a.Binding, b.Caller+"\x00"+b.Target+"\x00"+b.Binding)
	})
	if len(graph.Edges) > 200 {
		graph.Partial = true
		graph.Edges = graph.Edges[:200]
	}
	return graph
}
