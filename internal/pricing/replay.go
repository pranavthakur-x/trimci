package pricing

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/trimci/trimci/internal/domain"
)

// SimulateConcurrencyCancellation models only the PR group in TrimCI's diff.
// CreatedAt is an optimistic cutoff. GitHub may stop a running job later.
func SimulateConcurrencyCancellation(ctx context.Context, runs []domain.WorkflowRun, jobsByRun map[int64][]domain.WorkflowJob) domain.ConcurrencyReplay {
	type group struct {
		repo, workflow int64
		path           string
		pr             int
	}
	groups := make(map[group][]domain.WorkflowRun)
	seen := make(map[int64]bool)
	for _, r := range runs {
		if r.Event != "pull_request" || r.IsForkPR || r.PRNumber <= 0 || r.ID <= 0 || r.RepoID <= 0 ||
			(r.WorkflowID <= 0 && r.WorkflowPath == "") || r.RunAttempt != 1 || r.CreatedAt.IsZero() ||
			strings.TrimSpace(r.HeadSHA) == "" || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		k := group{r.RepoID, r.WorkflowID, r.WorkflowPath, r.PRNumber}
		groups[k] = append(groups[k], r)
	}
	out := domain.ConcurrencyReplay{}
	minutes := 0
	for _, seq := range groups {
		if ctx.Err() != nil {
			return domain.ConcurrencyReplay{}
		}
		out.EligibleRuns += len(seq)
		slices.SortFunc(seq, func(a, b domain.WorkflowRun) int { return a.CreatedAt.Compare(b.CreatedAt) })
		for i := 1; i < len(seq); i++ {
			old, next := seq[i-1], seq[i]
			// Skip both sides of tied timestamps. The API does not establish their order.
			if !old.CreatedAt.Before(next.CreatedAt) || (i > 1 && seq[i-2].CreatedAt.Equal(old.CreatedAt)) ||
				(i+1 < len(seq) && seq[i+1].CreatedAt.Equal(next.CreatedAt)) || old.HeadSHA == next.HeadSHA ||
				old.Conclusion == "cancelled" || !old.CompletedAt.After(next.CreatedAt) {
				continue
			}
			pair, delta, names, hazard := overlapJobs(old, next, jobsByRun[old.ID])
			if pair.Jobs == 0 {
				continue
			}
			out.ObservedJobNames = append(out.ObservedJobNames, names...)
			if hazard {
				out.ReviewReason = "Recorded jobs or steps include cleanup, deployment or other work that may need to finish; review the historical run before cancellation."
			}
			out.Overlaps++
			out.Seconds += pair.Seconds
			minutes += delta
			out.Pairs = append(out.Pairs, pair)
		}
	}
	if out.Overlaps > 0 && out.ReviewReason == "" {
		out.RoundedMinutes = &minutes
	}
	slices.SortFunc(out.Pairs, func(a, b domain.Overlap) int {
		if n := b.ReplacedAt.Compare(a.ReplacedAt); n != 0 {
			return n
		}
		return cmp.Compare(a.OlderID, b.OlderID)
	})
	out.Pairs = out.Pairs[:min(len(out.Pairs), 5)]
	return out
}

func overlapJobs(old, next domain.WorkflowRun, jobs []domain.WorkflowJob) (domain.Overlap, int, []string, bool) {
	pair := domain.Overlap{PR: old.PRNumber, OlderID: old.ID, NewerID: next.ID, CreatedAt: old.CreatedAt, ReplacedAt: next.CreatedAt, CompletedAt: old.CompletedAt}
	minutes := 0
	var names []string
	hazard := false
	seen := map[int64]bool{}
	for _, j := range jobs {
		if j.ID <= 0 || seen[j.ID] || j.RunID != old.ID || j.RepoID != old.RepoID || j.WorkflowID != old.WorkflowID ||
			j.IsForkPR || j.RunAttempt != 1 || j.Conclusion == "cancelled" || j.Conclusion == "skipped" ||
			j.StartedAt.Before(old.CreatedAt) || j.CompletedAt.After(old.CompletedAt) || !j.CompletedAt.After(next.CreatedAt) {
			continue
		}
		full := SafeDurationSeconds(j.StartedAt, j.CompletedAt)
		shortened := SafeDurationSeconds(j.StartedAt, next.CreatedAt)
		seconds := full - shortened
		if seconds <= 0 {
			continue
		}
		seen[j.ID] = true
		names = append(names, j.Name)
		hazard = hazard || historicalCancellationRisk(j)
		pair.Jobs++
		pair.Seconds += seconds
		minutes += BilledMinutesFromSeconds(full) - BilledMinutesFromSeconds(shortened)
		pair.Examples = append(pair.Examples, domain.OverlapJob{ID: j.ID, StartedAt: j.StartedAt, CompletedAt: j.CompletedAt, Seconds: seconds})
	}
	slices.SortFunc(pair.Examples, func(a, b domain.OverlapJob) int {
		if a.Seconds != b.Seconds {
			return b.Seconds - a.Seconds
		}
		return cmp.Compare(a.ID, b.ID)
	})
	pair.Examples = pair.Examples[:min(len(pair.Examples), 5)]
	return pair, minutes, names, hazard
}

// historicalCancellationRisk checks labels for concrete work that may need to
// finish. Normal post-action labels such as Post actions/checkout are allowed.
var historicalHazard = regexp.MustCompile(`(?i)\b(clean[ -]?up|tear[ -]?down|deploy\w*|publish\w*|release\w*|migrat\w*|terraform|kubectl)\b`)

func historicalCancellationRisk(job domain.WorkflowJob) bool {
	normalize := func(label string) string { return strings.NewReplacer("_", " ", "-", " ").Replace(label) }
	if historicalHazard.MatchString(normalize(job.Name)) {
		return true
	}
	for _, step := range job.Steps {
		if historicalHazard.MatchString(normalize(step.Name)) {
			return true
		}
	}
	return false
}
