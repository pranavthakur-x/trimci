package evidence

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

type Class string

const (
	Conflict        Class = "conflict"
	Skipped         Class = "skipped"
	InProgress      Class = "in_progress"
	Invalid         Class = "invalid"
	UnknownBoundary Class = "unknown_boundary"
	Earlier         Class = "earlier_interval"
	Ambiguous       Class = "ambiguous"
	Cancelled       Class = "cancelled_span"
	Observed        Class = "observed"
)

type interval struct{ start, end int64 }
type observation struct {
	Job
	Class   Class
	Seconds int64
	role    string
	matrix  bool
}
type accounted struct {
	Attempt
	rows  []observation
	valid bool
}

func classify(a Attempt, j Job, prior map[interval]int, diagnostics map[string]int) Class {
	if j.Result == "skipped" {
		return Skipped
	}
	if j.Status != "completed" {
		return InProgress
	}
	switch {
	case j.Start.IsZero() || j.End.IsZero():
		diagnostics["missing_time"]++
		return Invalid
	case j.End.Before(j.Start):
		diagnostics["clock_skew"]++
		return Invalid
	case j.End.Sub(j.Start) < time.Second:
		diagnostics["sub_resolution"]++
		return Invalid
	}
	if j.Created.After(j.End) {
		diagnostics["created_after_end"]++
	}
	if a.Number > 1 {
		if a.Boundary.IsZero() || a.Boundary.Before(a.Created) {
			return UnknownBoundary
		}
		if j.Start.Before(a.Boundary) {
			k := interval{j.Start.UnixNano(), j.End.UnixNano()}
			if !j.End.After(a.Boundary) && prior[k] > 0 {
				prior[k]--
				return Earlier
			}
			return Ambiguous
		}
	}
	switch j.Result {
	case "cancelled":
		if !j.Assigned && len(j.Steps) == 0 {
			diagnostics["unassigned_cancellation"]++
		}
		return Cancelled
	case "success", "failure", "timed_out":
		return Observed
	default:
		diagnostics["unsupported_result"]++
		return Ambiguous
	}
}

func add(m map[Class]Bucket, row observation) {
	b := m[row.Class]
	b.Count++
	b.Seconds += row.Seconds
	m[row.Class] = b
}

// A repeat may consume a prior interval only once. Job IDs remain distinct even
// when several matrix legs start and finish in the same second.
func account(ctx context.Context, s Snapshot) (out []accounted, c Coverage, err error) {
	ctx, span := obs.StartSpan(ctx, "evidence.Account")
	defer span.End(&err)
	c = Coverage{Truncated: s.Truncated, Governance: "unknown", Rates: "unknown", Classes: map[Class]Bucket{}, Origins: map[Origin]map[Class]Bucket{}, Diagnostics: map[string]int{}}
	attempts := slices.Clone(s.Attempts)
	slices.SortFunc(attempts, func(x, y Attempt) int { return cmp.Or(cmp.Compare(x.Run, y.Run), cmp.Compare(x.Number, y.Number)) })
	var last Key
	var previous map[interval]int
	for _, a := range attempts {
		if err := ctx.Err(); err != nil {
			return nil, c, err
		}
		if a.Run <= 0 || a.Number <= 0 || a.Number > 1<<31-1 || a.WorkflowID != s.Window.WorkflowID || a.Key == last {
			return nil, c, apperr.New(apperr.CodeInvalidInput, "evidence.Account", "invalid or repeated attempt key")
		}
		if a.Origin != Same && a.Origin != External {
			a.Origin = Unknown
		}
		if a.Run != last.Run {
			c.Runs++
			last = Key{Run: a.Run}
		}
		if a.Number != last.Number+1 {
			c.MissingAttempts += a.Number - last.Number - 1
			previous = nil
		}
		if a.Number == 1 {
			previous = nil
		}
		last = a.Key
		c.Attempts++
		if a.Origin == Same {
			c.Trusted++
		}
		if c.Origins[a.Origin] == nil {
			c.Origins[a.Origin] = map[Class]Bucket{}
		}
		jobs := slices.Clone(a.Jobs)
		slices.SortFunc(jobs, func(x, y Job) int { return cmp.Compare(x.ID, y.ID) })
		current := map[interval]int{}
		entry := accounted{Attempt: a, valid: a.Status == "completed" && a.Collection == Complete}
		for i := 0; i < len(jobs); {
			j := jobs[i]
			if j.ID <= 0 {
				return nil, c, apperr.New(apperr.CodeInvalidInput, "evidence.Account", "missing job identity")
			}
			conflict := false
			i++
			for i < len(jobs) && jobs[i].ID == j.ID {
				other := jobs[i]
				switch {
				case reflect.DeepEqual(j, other):
					c.Duplicates++
				case j.Status == "completed" && other.Status == "completed":
					conflict = true
				case j.Status != "completed":
					j = other
				}
				i++
			}
			row := observation{Job: j}
			if conflict {
				row.Class = Conflict
				entry.Collection = Conflicting
				row.Job = Job{ID: j.ID}
			} else {
				row.Class = classify(a, j, previous, c.Diagnostics)
			}
			switch row.Class {
			case Observed, Cancelled, Earlier:
				row.Seconds = int64(j.End.Sub(j.Start) / time.Second)
				current[interval{j.Start.UnixNano(), j.End.UnixNano()}]++
			case Skipped:
			default:
				c.TimingIssues++
				entry.valid = false
			}
			add(c.Classes, row)
			add(c.Origins[a.Origin], row)
			c.JobRows++
			entry.rows = append(entry.rows, row)
		}
		previous = current
		if entry.Collection == Complete && (a.Expected == nil || *a.Expected != len(entry.rows) || a.Status != "completed") {
			entry.Collection = Partial
		}
		switch entry.Collection {
		case Complete:
		case Legacy:
			c.UnknownPages++
			entry.valid = false
		default:
			c.MissingPages++
			entry.valid = false
		}
		if a.Origin == Same && a.Definition != nil && a.Definition.Blob != "" && a.Definition.Commit != "" && (a.Change == "" || a.Definition.Commit == a.Change) {
			resolve(&entry)
			c.Resolved++
		}
		for _, j := range entry.rows {
			if a.Origin == Same && j.Runner == "" {
				c.UnknownRunner++
			}
			if j.role == "" {
				c.Unresolved++
			}
			if j.matrix {
				c.Matrix++
			}
		}
		out = append(out, entry)
	}
	return out, c, nil
}
