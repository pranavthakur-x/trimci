package evidence

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAccountingPartitionsEveryIdentity(t *testing.T) {
	start := sampleWindow().Start
	job := func(id int64, result string, from, to int) Job {
		return Job{ID: id, Result: result, Status: "completed", Start: start.Add(time.Duration(from) * time.Second), End: start.Add(time.Duration(to) * time.Second)}
	}
	original := job(1, "success", 1, 10)
	running := job(5, "", 1, 4)
	running.Status = "in_progress"
	s := Snapshot{Window: sampleWindow(), Attempts: []Attempt{
		{Key: Key{1, 1}, WorkflowID: 7, Jobs: []Job{original, original, job(2, "success", 10, 0), job(3, "skipped", 2, 1), job(4, "neutral", 1, 2), running, job(6, "success", 4, 6), job(6, "failure", 4, 7), job(7, "success", 7, 7)}},
		{Key: Key{1, 2}, WorkflowID: 7, Boundary: start.Add(11 * time.Second), Jobs: []Job{original, job(2, "success", 1, 10), job(3, "success", 10, 12), job(4, "success", 11, 12), job(5, "cancelled", 12, 14)}},
		{Key: Key{2, 3}, WorkflowID: 7, Jobs: []Job{original}},
	}}
	_, c, err := account(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	want := map[Class]int{Observed: 2, Conflict: 1, Invalid: 2, InProgress: 1, Skipped: 1, Ambiguous: 3, Earlier: 1, UnknownBoundary: 1, Cancelled: 1}
	for class, n := range want {
		if c.Classes[class].Count != n {
			t.Fatalf("%s %+v", class, c)
		}
	}
	if c.JobRows != 13 || c.Duplicates != 1 || c.MissingAttempts != 2 || c.Classes[Observed].Seconds != 10 {
		t.Fatal(c)
	}
}

func TestLiteralMatrixAndCollisions(t *testing.T) {
	raw := `on: push
jobs:
  tests:
    name: Test ${{ matrix.os }} / ${{ matrix.version }}
    strategy:
      matrix:
        os: [linux, mac]
        version: [1, 2]
        exclude: [{os: mac, version: 1}]
        include: [{os: linux, extra: abc}, {os: windows, version: 3}]
    runs-on: ubuntu-latest
    steps: [{run: echo ok}]
`
	def, err := ParseDefinition(t.Context(), []byte(raw), "commit", "blob")
	if err != nil {
		t.Fatal(err)
	}
	names := def.Families[0].Names
	if len(names) != 4 || !slices.Contains(names, Digest("Test windows / 3")) || slices.Contains(names, Digest("Test mac / 1")) {
		t.Fatal(names)
	}
	dynamic := strings.Replace(raw, "[linux, mac]", "${{ inputs.os }}", 1)
	def, err = ParseDefinition(t.Context(), []byte(dynamic), "commit", "blob")
	if err == nil && len(def.Families[0].Names) > 0 {
		t.Fatal("dynamic matrix resolved")
	}
	a := accounted{Attempt: Attempt{Definition: &Definition{Families: []Family{{ID: "a", Names: []string{"same"}}, {ID: "b", Names: []string{"same"}}}}}, rows: []observation{{Job: Job{NameKey: "same"}}}, valid: true}
	resolve(&a)
	if a.valid || a.rows[0].role != "" {
		t.Fatal("ambiguous display name resolved")
	}
}

func TestJoinSwitchBaselineAndInvalidPaths(t *testing.T) {
	start := sampleWindow().Start
	leg := func(id int64, role string, offset, seconds int64) observation {
		from := start.Add(time.Duration(offset) * time.Second)
		return observation{Job: Job{ID: id, Start: from, End: from.Add(time.Duration(seconds) * time.Second), Result: "success"}, role: role, Seconds: seconds, Class: Observed}
	}
	def := &Definition{Families: []Family{{ID: "one"}, {ID: "two"}, {ID: "join", Needs: []string{"one", "two"}}}}
	a := accounted{valid: true, Attempt: Attempt{Result: "success", Origin: Same, Definition: def}, rows: []observation{leg(1, "one", 0, 300), leg(2, "two", 0, 295), leg(3, "join", 309, 15)}}
	tr := trace(a)
	if tr == nil {
		t.Fatal("baseline rejected")
	}
	if delta, ok := tr.replay(1, 60); !ok || delta != 5 {
		t.Fatal(delta, ok)
	}
	if _, ok := tr.replay(1, 301); ok {
		t.Fatal("probe exceeds duration")
	}
	def.Families[0].Needs = []string{"join"}
	if trace(a) != nil {
		t.Fatal("cycle accepted")
	}
	def.Families[0].Needs = []string{"missing"}
	if trace(a) != nil {
		t.Fatal("missing parent accepted")
	}
	def.Families[0].Needs = nil
	a.rows[2] = leg(3, "join", 299, 15)
	if trace(a) != nil {
		t.Fatal("impossible dependency accepted")
	}
}

func TestFirstFailureByDistinctChange(t *testing.T) {
	s := Snapshot{Window: sampleWindow()}
	start := s.Window.Start
	n := 2
	for i, change := range []string{"same", "same", "other"} {
		s.Attempts = append(s.Attempts, Attempt{Key: Key{int64(i + 1), 1}, WorkflowID: 7, Created: start, Status: "completed", Result: "failure", Origin: Same, Collection: Complete, Change: change, Expected: &n,
			Definition: &Definition{Commit: change, Blob: "stable", Families: []Family{{ID: "late", Names: []string{"late"}}, {ID: "early", Names: []string{"early"}}}},
			Jobs: []Job{
				{ID: 1, Status: "completed", Result: "failure", Start: start, End: start.Add(time.Minute), NameKey: "late"},
				{ID: 2, Status: "completed", Result: "failure", Start: start, End: start.Add(time.Second), NameKey: "early"},
			}})
	}
	r, err := Evaluate(t.Context(), s, Failure)
	if err != nil || r.Candidate == nil || r.Candidate.Target != "early" || r.Candidate.Samples != 2 || r.Candidate.FirstFailure != nil {
		t.Fatal(r, err)
	}
}
