package firewall

import "fmt"

// Report changes in the workflow definition without assuming every job runs.
func jobChanges(before, after Projection) []string {
	prior := make(map[string]JobCost, len(before.Jobs))
	for _, job := range before.Jobs {
		prior[job.Job] = job
	}
	var changes []string
	for _, job := range after.Jobs {
		old, found := prior[job.Job]
		id := inlineCode(job.Job)
		if !found {
			changes = append(changes, fmt.Sprintf("New job ID %s. Check whether this adds work or renames an existing job.", id))
			continue
		}
		if old.Runner != job.Runner {
			changes = append(changes, fmt.Sprintf("Runner selection changed for %s. Compare runner rates and measured duration.", id))
		}
		if job.Copies > old.Copies && old.Copies > 0 && job.Excluded == "" && old.Excluded == "" {
			changes = append(changes, fmt.Sprintf("Job %s expanded from %d to %d matrix combinations.", id, old.Copies, job.Copies))
		}
	}
	return changes
}
