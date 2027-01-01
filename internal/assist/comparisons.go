package assist

import (
	"fmt"

	"github.com/trimci/trimci/internal/investigation/evidence"
)

// These comparisons operate on distinct runs and never promote an observed
// completion order to a required check or a correlation to a causal claim.
type Comparison struct {
	Matched   int   `json:"matched_runs"`
	Ambiguous int   `json:"ambiguous_runs"`
	Failed    int   `json:"failed_runs"`
	Last      int   `json:"last_to_finish"`
	Earlier   int   `json:"finished_earlier"`
	Minimum   int64 `json:"min_seconds"`
	Maximum   int64 `json:"max_seconds"`
}

func compareJob(target evidence.JobRow, rows []evidence.JobRow) *Comparison {
	if target.Cohort == "" || target.Run == "" {
		return nil
	}
	matches := map[string][]evidence.JobRow{}
	for _, r := range rows {
		if r.Run != "" && r.Cohort == target.Cohort && r.Class == evidence.Observed && r.Seconds != nil {
			matches[r.Run] = append(matches[r.Run], r)
		}
	}
	if len(matches[target.Run]) != 1 {
		return nil
	}
	var c Comparison
	hasDuration := false
	for _, group := range matches {
		if len(group) != 1 {
			c.Ambiguous++
			continue
		}
		r := group[0]
		c.Matched++
		if r.Result == "failure" || r.Result == "timed_out" {
			c.Failed++
		}
		if r.Result != target.Result {
			continue
		}
		if !hasDuration || *r.Seconds < c.Minimum {
			hasDuration = true
			c.Minimum = *r.Seconds
		}
		c.Maximum = max(c.Maximum, *r.Seconds)
		if r.End == nil {
			continue
		}
		competitor, later, tie := false, false, false
		for _, peer := range rows {
			if peer.Run != r.Run || peer.Attempt != r.Attempt || peer.Job == r.Job || peer.Class != evidence.Observed || peer.End == nil {
				continue
			}
			competitor = true
			later = later || peer.End.After(*r.End)
			tie = tie || peer.End.Equal(*r.End)
		}
		if later {
			c.Earlier++
		} else if competitor && !tie {
			c.Last++
		}
	}
	return &c
}

func (s Sample) Assessment(probe string) string {
	if probe == "steps" && s.Test != nil {
		return fmt.Sprintf("Step %d dominated %d runs, with %d counterexamples and %d unresolved runs.", s.Test.Number, s.Test.Support, s.Test.Against, s.Test.Unknown)
	}
	c := s.Comparison
	if c == nil || c.Matched < 2 {
		return "Insufficient comparable runs to test this hypothesis."
	}
	switch probe {
	case "gate":
		return fmt.Sprintf("In the observed sample this job finished last %d times and earlier than another job %d times. Required checks remain unknown.", c.Last, c.Earlier)
	case "failure":
		return fmt.Sprintf("%d of %d matching runs failed or timed out. A common failure cause has not been established.", c.Failed, c.Matched)
	case "context":
		return fmt.Sprintf("Matching jobs with this outcome ranged from %d to %d seconds. The sample includes %d distinct matching runs across outcomes.", c.Minimum, c.Maximum, c.Matched)
	}
	return "No supported comparison."
}
