package evidence

import (
	"encoding/csv"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

func fixture(t *testing.T, file string) []map[string]string {
	t.Helper()
	f, err := os.Open("../../../docs/research/" + file + ".csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var result []map[string]string
	for _, row := range rows[1:] {
		values := map[string]string{}
		for i, key := range rows[0] {
			values[key] = row[i]
		}
		result = append(result, values)
	}
	return result
}
func num(s string) int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		panic(err)
	}
	return v
}
func ts(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}
func sampleWindow() Window { return Window{7, ts("2026-12-20T00:00:00Z"), ts("2027-01-01T00:00:00Z")} }

// RetryFixture is shared with the external persistence contract test.
func RetryFixture(t *testing.T) Snapshot {
	attempts := map[Key]*Attempt{}
	for _, row := range fixture(t, "lld/attempts") {
		k := Key{num(row["run_id"]), int(num(row["attempt"]))}
		if attempts[k] == nil {
			a := &Attempt{Key: k, WorkflowID: 7, Result: row["latest_run_result"], Status: "completed", Origin: External}
			if row["same_repo"] == "1" {
				a.Origin = Same
			}
			if row["latest_attempt"] == row["attempt"] {
				a.Boundary = ts(row["latest_attempt_start"])
			}
			attempts[k] = a
		}
		a := attempts[k]
		a.Jobs = append(a.Jobs, Job{ID: num(row["job_id"]), Status: "completed", Result: row["job_result"], Start: ts(row["started"]), End: ts(row["ended"]), Created: ts(row["job_created"]), Assigned: row["runner_id_present"] == "1"})
	}
	s := Snapshot{Window: sampleWindow()}
	for _, a := range attempts {
		// The CSV does not contain run creation or page metadata. Pin the
		// membership time and synthesize one receipt for this offline import.
		a.Created = s.Window.Start
		count := len(a.Jobs)
		a.Expected = &count
		a.Collection = Complete
		a.Pages = []Page{{Number: 1, Count: count, Digest: "fixture"}}
		s.Attempts = append(s.Attempts, *a)
	}
	return s
}

func TestRetryAccounting(t *testing.T) {
	entries, c, err := account(t.Context(), RetryFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.Attempts != 7 || c.JobRows != 140 || c.Classes[Earlier] != (Bucket{44, 7185}) || c.Classes[Cancelled] != (Bucket{2, 5736}) || c.Classes[Skipped].Count != 2 || c.Diagnostics["created_after_end"] != 44 || c.Diagnostics["unassigned_cancellation"] != 2 {
		t.Fatalf("coverage %+v", c)
	}
	var retries, first, failed Bucket
	for _, a := range entries {
		for _, j := range a.rows {
			if j.Class != Observed {
				continue
			}
			bucket := &first
			if a.Number > 1 {
				bucket = &retries
			} else if a.Result == "failure" {
				bucket = &failed
			}
			bucket.Count++
			bucket.Seconds += j.Seconds
		}
	}
	if retries != (Bucket{2, 558}) || first != (Bucket{46, 7744}) || failed != (Bucket{44, 6775}) {
		t.Fatal(retries, first, failed)
	}
}

// The CSV anonymizes matrix values. Assign deterministic synthetic leg names
// and use only the verified needs edges from the offline experiment.
const graph = `name: CI
on: push
jobs:
  changes: &simple
    runs-on: ubuntu-latest
    steps: [{run: echo ok}]
  regression-test: *simple
  benchmark: *simple
  benchmark-walltime: *simple
  test:
    strategy:
      matrix:
        leg: [1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17]
    runs-on: ubuntu-latest
    steps: [{run: echo ok}]
  coverage-combine:
    needs: test
    runs-on: ubuntu-latest
    steps: [{run: echo ok}]
  test-alls-green:
    needs: [benchmark, regression-test, test, coverage-combine]
    runs-on: ubuntu-latest
    steps: [{run: echo ok}]
`

func TestTimingReplay(t *testing.T) {
	ctx := t.Context()
	s := Snapshot{Window: sampleWindow()}
	all := fixture(t, "job-sample")
	expected := map[int64]int64{}
	for _, run := range fixture(t, "run-sample") {
		id := num(run["run_id"])
		expected[id] = num(run["runner_s"])
		a := Attempt{Key: Key{id, 1}, Created: ts(run["created"]), WorkflowID: 7, Origin: External, Status: "completed", Result: "success", Collection: Complete, Event: "push"}
		if run["same_repo"] == "1" {
			a.Origin = Same
		}
		if run["repository"] == "fastapi/fastapi" && run["matrix_jobs"] == "17" {
			var err error
			a.Definition, err = ParseDefinition(ctx, []byte(graph), run["head_sha"], "test-workflow")
			if err != nil {
				t.Fatal(err)
			}
		}
		leg := 0
		for _, row := range all {
			if row["run_id"] != run["run_id"] {
				continue
			}
			name := row["role"]
			if name == "test" {
				leg++
				name = fmt.Sprintf("test (%d)", leg)
			}
			j := Job{ID: num(row["job_id"]), NameKey: Digest(name), Status: "completed", Result: "success", Start: ts(row["started"]), End: ts(row["ended"]), Runner: "linux"}
			if row["report_s"] != "" {
				j.Steps = []Step{{Number: 3, Role: "report", Result: "success", Seconds: num(row["report_s"])}}
			}
			a.Jobs = append(a.Jobs, j)
		}
		n := len(a.Jobs)
		a.Expected = &n
		s.Attempts = append(s.Attempts, a)
	}
	entries, c, err := account(ctx, s)
	if err != nil || c.JobRows != 229 || c.Matrix != 136 || c.Attempts != 20 {
		t.Fatalf("%v %+v", err, c)
	}
	for _, a := range entries {
		if execution(a).Observed != expected[a.Run] {
			t.Fatal(a.Run)
		}
	}
	report, err := Evaluate(ctx, s, Feedback)
	if err != nil || report.Candidate == nil {
		t.Fatalf("report %v %+v", err, report)
	}
	best := report.Candidate
	if best.Target != "coverage-combine / report" || best.LastInput != 8 || best.Samples != 8 || best.Scenario.Median != 30 || best.Endpoint != "test-alls-green" {
		t.Fatalf("best %+v", best)
	}
	seen := map[string]bool{}
	for _, alt := range report.Alternatives {
		seen[alt.Target] = true
		if alt.Target == "test" && (alt.Scenario.Median != 17.5 || alt.Scenario.Zeros != 3) {
			t.Fatal(alt)
		}
		if alt.Target == "benchmark-walltime" && (alt.Scenario.Median != 0 || alt.Scenario.Zeros != 8) {
			t.Fatal(alt)
		}
	}
	if !seen["test"] || !seen["benchmark-walltime"] {
		t.Fatal(seen)
	}
	usage, err := Evaluate(ctx, s, Compute)
	if err != nil || usage.Candidate == nil || usage.Candidate.Target != "test" || len(usage.Candidate.Evidence) != 136 {
		t.Fatal(usage.Candidate, err)
	}
}
