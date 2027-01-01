package evidence

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

const minimumSamples = 5

// Only stable, allowlisted results cross the HTTP boundary.
func outcome(s string) string {
	switch s {
	case "success", "failure", "timed_out", "cancelled", "skipped", "neutral", "action_required", "startup_failure":
		return s
	default:
		return "unknown"
	}
}

func execution(a accounted) Execution {
	x := Execution{RunID: decimal(a.Run), Attempt: a.Number, Result: outcome(a.Result), Jobs: len(a.rows), Collection: a.Collection}
	var start, end time.Time
	for _, row := range a.rows {
		if row.Class != Observed {
			continue
		}
		x.Observed += row.Seconds
		if start.IsZero() || row.Start.Before(start) {
			start = row.Start
		}
		if row.End.After(end) {
			end = row.End
		}
	}
	if !start.IsZero() {
		seconds := int64(end.Sub(start) / time.Second)
		x.Span = &seconds
	}
	return x
}

type groupKey struct {
	target, event, blob, shape, endpoint, result string
	step                                         int
}
type group struct {
	Candidate
	values  []int64
	runs    map[int64]bool
	changes map[string]bool
}
type ranking map[groupKey]*group

func (r ranking) record(a accounted, key groupKey, j observation, step int, effect *int64, last bool) {
	g := r[key]
	if g == nil {
		g = &group{Candidate: Candidate{Target: key.target, Event: key.event, Revision: key.blob, Endpoint: key.endpoint, Outcome: key.result}, runs: map[int64]bool{}, changes: map[string]bool{}}
		r[key] = g
	}
	if effect != nil {
		if g.runs[a.Run] {
			return
		}
		g.values = append(g.values, *effect)
		if last {
			g.LastInput++
		}
	}
	if key.result == "first_failure" {
		if g.changes[a.Change] {
			return
		}
		g.changes[a.Change] = true
		if !a.Created.IsZero() && !j.End.Before(a.Created) {
			g.values = append(g.values, int64(j.End.Sub(a.Created)/time.Second))
		}
	}
	g.runs[a.Run] = true
	g.Samples = len(g.runs)
	g.Observed += j.Seconds
	citation := Citation{RunID: decimal(a.Run), Attempt: a.Number, JobID: decimal(j.ID), Step: step, Seconds: j.Seconds, Effect: effect}
	if step > 0 {
		for _, s := range j.Steps {
			if s.Number == step {
				citation.StepSeconds = &s.Seconds
				break
			}
		}
	}
	g.Evidence = append(g.Evidence, citation)
}

func (r ranking) include(a accounted, goal Goal) {
	if a.Origin != Same || a.Definition == nil || a.Definition.Blob == "" || a.Definition.Commit == "" {
		return
	}
	shape := make([]string, 0, len(a.rows))
	for _, j := range a.rows {
		shape = append(shape, j.role+"="+j.Runner)
	}
	slices.Sort(shape)
	key := groupKey{event: a.Event, blob: a.Definition.Blob, shape: Digest(strings.Join(shape, "/"))}
	switch goal {
	case Compute:
		for _, j := range a.rows {
			if j.role == "" || j.Class != Observed {
				continue
			}
			key.target = j.role
			key.result = j.Result
			r.record(a, key, j, 0, nil, false)
		}
	case Failure:
		if !a.valid || a.Change == "" || (a.Result != "failure" && a.Result != "timed_out") {
			return
		}
		var first *observation
		for i := range a.rows {
			j := &a.rows[i]
			if j.Class != Observed || (j.Result != "failure" && j.Result != "timed_out") {
				continue
			}
			if first == nil || j.End.Before(first.End) {
				first = j
			}
		}
		if first == nil || first.role == "" {
			return
		}
		key.target = first.role
		key.result = "first_failure"
		step := 0
		for _, s := range first.Steps {
			if s.Result == "failure" || s.Result == "timed_out" {
				step = s.Number
				break
			}
		}
		if step > 0 {
			key.target += " / step " + decimal(int64(step))
		}
		r.record(a, key, *first, step, nil, false)
	case Feedback:
		t := trace(a)
		if t == nil {
			return
		}
		gate := t.nodes[t.endpoint]
		key.endpoint = gate.id
		for i, n := range t.nodes {
			if i == t.endpoint {
				continue
			}
			j := n.longest()
			if j.Seconds < probeSeconds {
				continue
			}
			effect, ok := t.replay(j.ID, probeSeconds)
			if !ok {
				continue
			}
			key.target = n.id
			step := 0
			// A role-specific probe is applicable only to a measured step.
			for _, s := range j.Steps {
				if s.Number > 0 && s.Role == "report" && s.Result == "success" && s.Seconds >= probeSeconds && s.Seconds <= j.Seconds {
					step = s.Number
					key.target += " / report"
					break
				}
			}
			key.step = step
			last := slices.Contains(gate.parents, i) && n.end == gate.release
			r.record(a, key, j, step, &effect, last)
		}
	}
}

func median(v []int64) float64 {
	slices.Sort(v)
	return (float64(v[(len(v)-1)/2]) + float64(v[len(v)/2])) / 2
}

func (r ranking) ranked(goal Goal) []Candidate {
	var list []Candidate
	for _, g := range r {
		if goal == Feedback && g.Samples >= minimumSamples {
			g.Scenario = &Scenario{Kind: "sensitivity", Input: probeSeconds, Median: median(g.values)}
			for _, v := range g.values {
				if v == 0 {
					g.Scenario.Zeros++
				}
			}
		}
		if goal == Failure && len(g.values) >= minimumSamples {
			v := median(g.values)
			g.FirstFailure = &v
		}
		list = append(list, g.Candidate)
	}
	slices.SortFunc(list, func(a, b Candidate) int {
		var rank int
		switch goal {
		case Compute:
			rank = cmp.Compare(b.Observed, a.Observed)
		case Feedback:
			if a.Scenario == nil && b.Scenario != nil {
				return 1
			}
			if b.Scenario == nil && a.Scenario != nil {
				return -1
			}
			if a.Scenario != nil {
				rank = cmp.Or(cmp.Compare(b.Scenario.Median, a.Scenario.Median), cmp.Compare(b.LastInput, a.LastInput))
			}
		}
		first, second := a.Evidence[0], b.Evidence[0]
		return cmp.Or(rank,
			cmp.Compare(b.Samples, a.Samples),
			cmp.Compare(a.Target, b.Target), cmp.Compare(a.Endpoint, b.Endpoint),
			cmp.Compare(a.Revision, b.Revision), cmp.Compare(a.Event, b.Event),
			cmp.Compare(a.Outcome, b.Outcome), cmp.Compare(first.RunID, second.RunID),
			cmp.Compare(first.Attempt, second.Attempt), cmp.Compare(first.JobID, second.JobID),
			cmp.Compare(first.Step, second.Step),
		)
	})
	return list
}

func validate(s Snapshot) error {
	if !s.Window.Valid() || len(s.Attempts) > MaxAttempts {
		return apperr.New(apperr.CodeInvalidInput, "evidence.validate", "invalid window")
	}
	count := 0
	for _, a := range s.Attempts {
		count += len(a.Jobs)
		if count > MaxJobs || a.Created.Before(s.Window.Start) || !a.Created.Before(s.Window.End) {
			return apperr.New(apperr.CodeInvalidInput, "evidence.validate", "observations outside requested bounds")
		}
	}
	return nil
}

func Evaluate(ctx context.Context, s Snapshot, goal Goal) (report Report, err error) {
	ctx, span := obs.StartSpan(ctx, "evidence.Evaluate", slog.String("goal", string(goal)))
	defer span.End(&err)
	if !goal.IsValid() {
		return Report{}, apperr.New(apperr.CodeInvalidInput, "evidence.Evaluate", "invalid goal")
	}
	if err := validate(s); err != nil {
		return Report{}, err
	}
	entries, c, err := account(ctx, s)
	if err != nil {
		return Report{}, err
	}
	report = Report{Schema: Version, Goal: goal, State: "observed_only", AsOf: s.Window.End, Start: s.Window.Start, WorkflowID: decimal(s.Window.WorkflowID), Coverage: c, Executions: []Execution{}}
	groups := ranking{}
	// Only a later successful attempt of the very same run and change
	// establishes observed recovery. It does not establish flakiness.
	type recovery struct {
		change  string
		attempt int
	}
	recovered := map[string]recovery{}
	for _, a := range entries {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		if a.Origin != Same {
			continue
		}
		report.Executions = append(report.Executions, execution(a))
		groups.include(a, goal)
		if goal == Failure && a.valid && a.Result == "success" && a.Change != "" {
			recovered[decimal(a.Run)] = recovery{a.Change, a.Number}
		}
	}
	if goal == Failure {
		for _, g := range groups {
			for _, citation := range g.Evidence {
				later := recovered[citation.RunID]
				if later.attempt > citation.Attempt && g.changes[later.change] {
					g.Recovered++
				}
			}
		}
	}
	slices.Reverse(report.Executions)
	ranked := groups.ranked(goal)
	report.Next = "Collect a complete attempt with a verified workflow revision."
	switch {
	case c.Attempts == 0:
		report.State = "empty"
		report.Reason = "No runs were recorded in this window."
	case c.Trusted == 0:
		report.Reason = "No verified same-repository attempts are available."
		report.Next = "Collect a run with a verified repository of origin."
	case c.JobRows == 0:
		report.Reason = "No jobs were recorded for these attempts."
	case c.Resolved == 0:
		report.Reason = "The workflow revision used by these runs is unknown."
	case len(ranked) == 0 && goal == Failure:
		report.Reason = "No first failure could be attributed to a job in a complete attempt."
		report.Next = "Check the first failing execution against its exact change and test environment."
	case len(ranked) == 0:
		report.Reason = "No eligible jobs with a resolved identity and consistent timings were found."
	case goal == Feedback && ranked[0].Scenario == nil:
		report.Reason = "Fewer than five comparable runs support this timing probe."
		report.Next = "Collect more successful runs of the same definition and workload."
	default:
		best := ranked[0]
		report.Candidate = &best
		ranked = ranked[1:]
		if best.Samples >= minimumSamples {
			report.State = "comparable"
		}
		switch goal {
		case Feedback:
			report.Endpoint = &Endpoint{Kind: "observed_join", Label: best.Endpoint}
			report.Next = "Time the slowest contributing step separately and confirm which checks are required."
			if strings.HasSuffix(best.Target, " / report") {
				report.Next = "Time report generation and summary calculation separately. Preserve thresholds, published artifacts and allowed skips."
			}
			if best.Scenario.Median == 0 {
				report.Next = "Check competing inputs before changing this job. The median simulated effect was zero."
			}
		case Compute:
			report.Next = "Measure setup and execution separately on the same runner class."
		case Failure:
			report.Next = "Compare the first failing step on the same change and runner image before diagnosing a flaky test."
		}
	}
	if report.Candidate == nil && len(report.Executions) > 0 {
		report.Endpoint = &Endpoint{Kind: "observed_span", Label: "First start to last finish"}
	}
	report.Alternatives = ranked[:min(5, len(ranked))]
	if c.Truncated || c.MissingAttempts+c.MissingPages+c.TimingIssues+c.UnknownPages > 0 {
		report.State = "partial"
	}
	span.AddAttr(slog.Int("attempts", c.Attempts), slog.Int("jobs", c.JobRows), slog.Int("unresolved", c.Unresolved), slog.Int("timing_issues", c.TimingIssues), slog.String("state", report.State))
	return report, nil
}

// SnapshotID is a content version, not an authorization token. A rolling
// window with unchanged membership keeps its ID until a fact changes.
func SnapshotID(scope Scope, s Snapshot, actor int64) (string, error) {
	input := struct {
		Version         string
		Scope           Scope
		Actor, Workflow int64
		Duration        time.Duration
		Current         string
		Truncated       bool
		Attempts        []Attempt
	}{Version, scope, actor, s.Window.WorkflowID, s.Window.End.Sub(s.Window.Start), s.CurrentBlob, s.Truncated, s.Attempts}
	b, err := json.Marshal(input)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInternal, "evidence.SnapshotID", "encode snapshot", err)
	}
	return Digest(string(b)), nil
}
