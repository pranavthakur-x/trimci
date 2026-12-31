package investigation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
)

func profileFixture(count int) Input {
	in := fixture()
	in.ProfileAt = time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	in.Files[0].RepoID = 1
	in.Files[0].RawYAML = []byte("on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - name: Install packages\n        run: npm ci\n      - run: npm test\n")
	for i := range count {
		start := in.ProfileAt.Add(-time.Duration(i+1) * time.Hour)
		id := int64(100 + i)
		in.Runs = append(in.Runs, domain.WorkflowRun{ID: id, RepoID: 1, WorkflowID: 1, WorkflowPath: in.Files[0].Path, Event: "push", RunAttempt: 1, Conclusion: "success", CreatedAt: start, CompletedAt: start.Add(2 * time.Minute)})
		in.Jobs = append(in.Jobs, domain.WorkflowJob{ID: id + 1000, RepoID: 1, RunID: id, WorkflowID: 1, RunAttempt: 1, Name: "test", RunnerLabels: []string{"ubuntu-latest"}, Conclusion: "success", StartedAt: start, CompletedAt: start.Add(2 * time.Minute), DurationSeconds: 120,
			Steps: []domain.JobStep{{Number: 2, Name: "Install packages", Conclusion: "success", DurationSeconds: 42}, {Number: 3, Name: "Run echo USER_PRIVATE_COMMAND", Conclusion: "success", DurationSeconds: 18}}})
	}
	return in
}

func profileFor(t *testing.T, in Input) *StepProfile {
	t.Helper()
	out, err := Build(context.Background(), in)
	if err != nil || out.Profile == nil {
		t.Fatalf("profile missing: %v", err)
	}
	return out.Profile
}

func TestProfileReconcilesSamples(t *testing.T) {
	in := profileFixture(12)
	in.Jobs = append(in.Jobs, in.Jobs[0])
	p := profileFor(t, in)
	if len(p.Steps) != 2 || p.Runs != 12 || p.Jobs != 12 {
		t.Fatalf("coverage %+v", p)
	}
	s := p.Steps[0]
	if s.Name != "Install packages" || s.TotalSeconds != 504 || s.JobSeconds != 1440 || s.Share != 35 || s.Median == nil || *s.Median != 42 || s.Count != 12 || len(s.Samples) != 5 || s.Samples[0].RunID != 100 {
		t.Fatalf("stats %+v", s)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "USER_PRIVATE") || p.Steps[1].Name != "Step 3" {
		t.Fatalf("raw script in labels %s", b)
	}
	in.ProfileAt = time.Time{}
	if r, _ := Build(context.Background(), in); r.Profile != nil {
		t.Fatal("profile leaked into ordinary investigation")
	}
}

func TestProfileExclusionsAndSeparation(t *testing.T) {
	in := profileFixture(16)
	in.Runs[0].IsForkPR = true
	in.Runs[1].RunAttempt = 2
	in.Runs[2].RepoID = 42
	in.Jobs[3].RunAttempt = 2
	in.Jobs[4].StartedAt = time.Time{}
	in.Jobs[5].WorkflowID = 5
	in.Jobs[6].Conclusion = "failure"
	in.Runs[7].CreatedAt = in.ProfileAt.Add(-15 * 24 * time.Hour)
	in.Runs[8].Conclusion = "failure"
	in.Jobs[9].Steps[0].Conclusion = "skipped"
	in.Jobs[10].Steps[0].DurationSeconds = 0
	in.Jobs[11].RunnerLabels = []string{"macos-14"}
	in.Runs[12].Event = "pull_request"
	in.Jobs[13].Steps[1].Name = "Another step"
	dup := in.Jobs[14]
	dup.ID += 999
	in.Jobs = append(in.Jobs, dup)
	p := profileFor(t, in)
	if p.Runs != 6 || len(p.Steps) != 5 {
		t.Fatalf("expected 6 matched jobs with 5 displayed rows %+v", p)
	}
	for _, row := range p.Steps {
		if row.Median != nil || len(row.Samples) != row.Count || row.Count > 3 {
			t.Fatalf("unexpected grouping %+v", row)
		}
		if row.Name == "Install packages" && row.Count != 1 {
			t.Fatalf("runner/event/sequence mixed: %+v", row)
		}
	}
}
func TestProfileAmbiguousNamesAndMatrix(t *testing.T) {
	for _, variant := range []string{"    strategy:\n      matrix:\n        node: [18, 20]\n", "    name: test\n  duplicate:\n    name: test\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm ci\n"} {
		in := profileFixture(6)
		in.Files[0].RawYAML = []byte(fmt.Sprintf("%s%s", in.Files[0].RawYAML, variant))
		if p := profileFor(t, in); p.Runs != 0 {
			t.Fatalf("ambiguous match %+v", p)
		}
	}
}
