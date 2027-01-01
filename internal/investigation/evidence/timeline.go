package evidence

import (
	"context"
	"strconv"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

// JobPage exposes trusted timings even if no workflow revision is known.
// The last scoped job key identifies the continuation. Recompute accounting
// over the full snapshot before slicing so earlier retry matches are retained.
type JobPage struct {
	Rows []JobRow `json:"rows"`
	Next string   `json:"next_cursor,omitempty"`
}
type JobRow struct {
	Cohort  string     `json:"cohort,omitempty"`
	Run     string     `json:"run_id"`
	Attempt int        `json:"attempt"`
	Job     string     `json:"job_id"`
	Role    string     `json:"role,omitempty"`
	Class   Class      `json:"time_class"`
	Result  string     `json:"result"`
	Start   *time.Time `json:"start,omitempty"`
	End     *time.Time `json:"end,omitempty"`
	Seconds *int64     `json:"seconds,omitempty"`
	Steps   []StepTime `json:"steps,omitempty"`
}
type StepTime struct {
	Number  int    `json:"number"`
	Seconds int64  `json:"seconds"`
	Result  string `json:"result"`
}

func (r JobRow) cursor(snapshot string) string {
	return Digest(snapshot + "/" + r.Run + "/" + strconv.Itoa(r.Attempt) + "/" + r.Job)
}

func Jobs(ctx context.Context, s Snapshot, id, cursor string) (page JobPage, err error) {
	ctx, span := obs.StartSpan(ctx, "evidence.Jobs")
	defer span.End(&err)
	if err := validate(s); err != nil {
		return page, err
	}
	entries, _, err := account(ctx, s)
	if err != nil {
		return page, err
	}
	page.Rows = []JobRow{}
	const limit = 50
	for _, a := range entries {
		if a.Origin != Same {
			continue
		}
		for _, j := range a.rows {
			row := JobRow{Run: decimal(a.Run), Attempt: a.Number, Job: decimal(j.ID), Class: j.Class, Role: j.role, Result: outcome(j.Result)}
			if cursor != "" {
				if cursor == row.cursor(id) {
					cursor = ""
				}
				continue
			}
			if len(page.Rows) == limit {
				page.Next = page.Rows[limit-1].cursor(id)
				return page, nil
			}
			switch j.Class {
			case Observed, Earlier, Cancelled:
				row.Start = &j.Start
				row.End = &j.End
				row.Seconds = &j.Seconds
			}
			if j.Class == Observed {
				if a.valid && a.Definition != nil && a.Definition.Blob != "" && a.Change != "" && a.Change == a.Definition.Commit && j.NameKey != "" && j.Runner != "" && j.role != "" {
					row.Cohort = Digest(a.Definition.Blob + "/" + a.Event + "/" + j.NameKey + "/" + j.Runner)
				}
				for _, step := range j.Steps {
					if step.Number > 0 && step.Seconds > 0 && step.Seconds <= j.Seconds {
						row.Steps = append(row.Steps, StepTime{step.Number, step.Seconds, outcome(step.Result)})
					}
				}
			}
			page.Rows = append(page.Rows, row)
		}
	}
	if cursor != "" {
		return JobPage{}, apperr.New(apperr.CodeConflict, "evidence.Jobs", "unknown continuation")
	}
	return page, nil
}
