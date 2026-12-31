package analyzer_test

import (
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
)

func TestConcurrencyHistoricalSafety(t *testing.T) {
	raw := "name: Test\non: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n      - run: npm test\n"
	start := time.Now().UTC().Add(-time.Hour)
	runs := []domain.WorkflowRun{{ID: 1, RepoID: 1, WorkflowID: 2, PRNumber: 3, HeadSHA: "a", CreatedAt: start, CompletedAt: start.Add(10 * time.Minute), Event: "pull_request", RunAttempt: 1}, {ID: 2, RepoID: 1, WorkflowID: 2, PRNumber: 3, HeadSHA: "b", CreatedAt: start.Add(2 * time.Minute), CompletedAt: start.Add(12 * time.Minute), Event: "pull_request", RunAttempt: 1}}
	job := domain.WorkflowJob{ID: 10, RunID: 1, RepoID: 1, WorkflowID: 2, RunAttempt: 1, Name: "test", StartedAt: start, CompletedAt: start.Add(10 * time.Minute)}
	for _, tc := range []struct {
		name, yaml, jobName, step string
		manual                    bool
	}{
		{"baseline", raw, "test", "Post actions/checkout", false},
		{"display name", strings.Replace(raw, "  test:\n", "  test:\n    name: Unit tests\n", 1), "Unit tests", "Run tests", false},
		{"old job ID after rename", strings.Replace(raw, "  test:\n", "  test:\n    name: Unit tests\n", 1), "test", "Run tests", true},
		{"cleanup", raw, "cleanup", "Cleanup temporary environment", true},
		{"unknown job", raw, "old job", "Run tests", true},
		{"hazard step", raw, "test", "Teardown temporary resources", true},
		{"existing policy", strings.Replace(raw, "jobs:", "concurrency:\n  group: ci-${{ github.run_id }}\n  cancel-in-progress: true\njobs:", 1), "test", "Run tests", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := job
			j.Name = tc.jobName
			j.Steps = []domain.JobStep{{Number: 1, Name: tc.step}}
			fs, err := analyzer.NewDefaultEngine().Analyze(t.Context(), &analyzer.AnalysisInput{Repo: domain.Repository{ID: 1}, Workflow: domain.WorkflowFile{Path: "ci.yml", RawYAML: []byte(tc.yaml)}, Runs: runs, Jobs: []domain.WorkflowJob{j}, IncludeBelowFloor: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range fs {
				if f.RuleID == domain.RuleConcurrencyCancel {
					r := f.Evidence.Replay
					if r == nil || r.Seconds != 480 || (r.ReviewReason != "") != tc.manual || (r.RoundedMinutes == nil) != tc.manual {
						t.Fatalf("unexpected replay: %+v", r)
					}
					return
				}
			}
			t.Fatal("missing overlap")
		})
	}
}

func TestConcurrencyNoRepositoryHistory(t *testing.T) {
	raw := []byte("on: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n")
	fs, err := analyzer.NewDefaultEngine().Analyze(t.Context(), &analyzer.AnalysisInput{Repo: domain.Repository{ID: 1}, Workflow: domain.WorkflowFile{RepoID: 1, Path: "ci.yml", RawYAML: raw}, IncludeBelowFloor: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.RuleID == domain.RuleConcurrencyCancel {
			t.Fatal("unsupported repository recommendation")
		}
	}
}

func TestConcurrencyReviewIncludesAllOverlappingJobs(t *testing.T) {
	raw := []byte("on: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n")
	start := time.Now().UTC().Add(-time.Hour)
	runs := []domain.WorkflowRun{{ID: 1, RepoID: 1, WorkflowID: 2, PRNumber: 3, HeadSHA: "a", CreatedAt: start, CompletedAt: start.Add(10 * time.Minute), Event: "pull_request", RunAttempt: 1}, {ID: 2, RepoID: 1, WorkflowID: 2, PRNumber: 3, HeadSHA: "b", CreatedAt: start.Add(2 * time.Minute), CompletedAt: start.Add(12 * time.Minute), Event: "pull_request", RunAttempt: 1}}
	var jobs []domain.WorkflowJob
	for i := 0; i < 6; i++ {
		name := "test"
		if i == 5 {
			name = "cleanup"
		}
		jobs = append(jobs, domain.WorkflowJob{ID: int64(i + 1), RunID: 1, RepoID: 1, WorkflowID: 2, RunAttempt: 1, Name: name, StartedAt: start, CompletedAt: start.Add(time.Duration(10-i) * time.Minute)})
	}
	fs, err := analyzer.NewDefaultEngine().Analyze(t.Context(), &analyzer.AnalysisInput{Repo: domain.Repository{ID: 1}, Workflow: domain.WorkflowFile{Path: "ci.yml", RawYAML: raw}, Runs: runs, Jobs: jobs, IncludeBelowFloor: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.RuleID == domain.RuleConcurrencyCancel {
			r := f.Evidence.Replay
			if r.ReviewReason == "" || r.RoundedMinutes != nil || len(r.Pairs[0].Examples) != 5 {
				t.Fatalf("unsafe job outside examples was overlooked: %+v", r)
			}
			return
		}
	}
	t.Fatal("missing overlap")
}
