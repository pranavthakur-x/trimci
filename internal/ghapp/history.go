package ghapp

import (
	"context"
	"slices"
	"time"

	"github.com/google/go-github/v88/github"
	"github.com/trimci/trimci/internal/domain"
)

// A repository-wide run list can be dominated by one noisy workflow. Collect
// one bounded page per workflow, then interleave them before fetching jobs.
// Keep hints on discovery failure and never infer complete coverage from them.
func (b *collection) history(ctx context.Context, hints []domain.WorkflowRun, start, end time.Time) []domain.WorkflowRun {
	if b.allow(ctx) != nil {
		return hints
	}
	inventory, resp, err := b.gh.Actions.ListWorkflows(ctx, b.owner, b.name, &github.ListOptions{PerPage: 100})
	b.rate(resp)
	if err != nil || inventory == nil || len(inventory.Workflows) > 100 {
		return hints
	}
	slices.SortStableFunc(inventory.Workflows, func(a, b *github.Workflow) int { return priority(a) - priority(b) })
	groups := map[int64][]domain.WorkflowRun{}
	var order []int64
	seen := map[int64]bool{}
	add := func(r domain.WorkflowRun) {
		if r.RepoID != b.repo.ID || r.ID <= 0 || r.WorkflowID <= 0 || r.RunAttempt <= 0 || seen[r.ID] || r.CreatedAt.Before(start) || !r.CreatedAt.Before(end) {
			return
		}
		seen[r.ID] = true
		if len(groups[r.WorkflowID]) == 0 {
			order = append(order, r.WorkflowID)
		}
		groups[r.WorkflowID] = append(groups[r.WorkflowID], r)
	}
	for _, wf := range inventory.Workflows {
		if wf == nil || wf.GetID() <= 0 || !workflowPath.MatchString(wf.GetPath()) {
			continue
		}
		if b.requests >= 17 || b.allow(ctx) != nil {
			break
		}
		runs, resp, err := b.gh.Actions.ListWorkflowRunsByID(ctx, b.owner, b.name, wf.GetID(), historyOptions(start, end, 25))
		b.rate(resp)
		if err != nil || runs == nil || len(runs.WorkflowRuns) > 25 {
			continue
		}
		for _, run := range runs.WorkflowRuns {
			if run == nil || run.GetWorkflowID() != wf.GetID() || run.GetRepository().GetID() != b.repo.ID {
				continue
			}
			add(domain.WorkflowRun{RepoID: b.repo.ID, ID: run.GetID(), WorkflowID: wf.GetID(), RunAttempt: run.GetRunAttempt(), CreatedAt: run.GetCreatedAt().Time})
		}
	}
	for _, r := range hints {
		add(r)
	}
	out := make([]domain.WorkflowRun, 0, len(seen))
	for i := 0; len(out) < len(seen); i++ {
		for _, id := range order {
			if i < len(groups[id]) {
				out = append(out, groups[id][i])
			}
		}
	}
	return out
}

func historyOptions(start, end time.Time, size int) *github.ListWorkflowRunsOptions {
	return &github.ListWorkflowRunsOptions{ListOptions: github.ListOptions{PerPage: size}, Created: start.Format(time.RFC3339) + ".." + end.Format(time.RFC3339), Status: "completed"}
}
