package assist

import (
	"github.com/trimci/trimci/internal/investigation/evidence"
	"testing"
	"time"
)

func TestStepContradictions(t *testing.T) {
	duration := int64(100)
	job := func(run string, step int64) evidence.JobRow {
		return evidence.JobRow{Run: run, Class: evidence.Observed, Cohort: "same", Seconds: &duration, Steps: []evidence.StepTime{{Number: 1, Seconds: step}, {Number: 2, Seconds: 100 - step}}}
	}
	rows := []evidence.JobRow{job("a", 60), job("b", 70), job("c", 40)}
	if result := stepTest(rows[0], rows); result == nil || result.Support != 2 || result.Against != 1 {
		t.Fatal(result)
	}
	if stepTest(rows[0], append(rows, job("a", 60))) != nil {
		t.Fatal("retry counted twice")
	}
	if stepTest(rows[0], append(rows, job("d", 20))) != nil {
		t.Fatal("ignored counterevidence")
	}
	rows[1].Cohort = "different runner"
	if stepTest(rows[0], rows) != nil {
		t.Fatal("combined unrelated jobs")
	}
}

func TestComparableRuns(t *testing.T) {
	now := time.Now()
	later := now.Add(time.Second)
	sec := int64(1)
	var rows []evidence.JobRow
	for _, run := range []string{"a", "b", "c"} {
		row := evidence.JobRow{Job: "first", Run: run, Class: evidence.Observed, Cohort: "key", Seconds: &sec, End: &now, Result: "success"}
		rows = append(rows, row)
		row.Job = "peer"
		row.Cohort = "other"
		row.End = &later
		rows = append(rows, row)
	}
	rows = append(rows, rows[4])
	got := compareJob(rows[0], rows)
	if got == nil || got.Matched != 2 || got.Earlier != 2 || got.Last != 0 || got.Ambiguous != 1 {
		t.Fatal(got)
	}
	if compareJob(rows[4], rows) != nil {
		t.Fatal("ambiguous target accepted")
	}
}
