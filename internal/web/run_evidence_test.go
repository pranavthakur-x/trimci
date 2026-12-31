package web

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation"
	"github.com/trimci/trimci/internal/patcher"
)

// Exercise the same API responses used by both repository pages without live
// GitHub access, a model, or any customer observations.
func TestRunEvidenceWalkthrough(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := t.Context()
	st := s.activeStore()
	repo := domain.Repository{ID: 42, FullName: "sample/web-app", DefaultBranch: "main", IsEnabled: true, BackfillStatus: "completed", Config: domain.DefaultRepoConfig()}
	if err := s.teams.Bind(ctx, a.ID, repo.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	wf := domain.WorkflowFile{RepoID: repo.ID, GitHubWorkflowID: 42, ID: "ci", Path: ".github/workflows/ci.yml", RawYAML: []byte(`name: Test
on: pull_request
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install packages
        run: npm ci
      - name: Unit tests
        run: npm test
      - name: Type checking
        run: npm run typecheck
      - name: Lint
        run: npm run lint
`)}
	if err := st.UpsertWorkflowFile(ctx, wf); err != nil {
		t.Fatal(err)
	}
	var runs []domain.WorkflowRun
	var jobs []domain.WorkflowJob
	now := time.Now().UTC().Truncate(time.Hour)
	var expected [5]int
	for i := range 12 {
		start := now.Add(time.Duration(i/2-6) * 24 * time.Hour).Add(time.Duration(i%2) * 30 * time.Second)
		id := int64(870001 + i)
		end := start.Add(120 * time.Second)
		r := domain.WorkflowRun{ID: id, RepoID: 42, WorkflowID: 42, WorkflowPath: wf.Path, Event: "pull_request", HeadBranch: "feature", HeadSHA: fmt.Sprintf("sha-%d", i), RunAttempt: 1, Status: "completed", Conclusion: "success", CreatedAt: start, StartedAt: start, CompletedAt: end, PRNumber: 73 + i/2}
		j := domain.WorkflowJob{ID: id + 100, RunID: id, RunAttempt: 1, RepoID: 42, WorkflowID: 42, Name: "test", RunnerLabels: []string{"ubuntu-latest"}, Status: "completed", Conclusion: "success", DurationSeconds: 120, StartedAt: start, CompletedAt: end}
		for idx, seconds := range []int{6, 42, 32 + i%3, 19, 13} {
			expected[idx] += seconds
			j.Steps = append(j.Steps, domain.JobStep{Number: idx + 2, Name: []string{"Run actions/checkout@v4", "Install packages", "Unit tests", "Type checking", "Lint"}[idx], Conclusion: "success", DurationSeconds: seconds})
		}
		runs = append(runs, r)
		jobs = append(jobs, j)
	}
	if err := st.RecordWorkflowRuns(ctx, runs); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWorkflowJobs(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	engine := analyzer.NewDefaultEngine()
	list, err := engine.Analyze(ctx, &analyzer.AnalysisInput{Repo: repo, Workflow: wf, Runs: runs, Jobs: jobs, ObservationDays: 6, IncludeBelowFloor: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		if f.RuleID != domain.RuleConcurrencyCancel {
			continue
		}
		result, err := patcher.NewEngine(engine).PatchAndVerify(ctx, repo, wf, f)
		if err != nil {
			t.Fatal(err)
		}
		f.UnifiedDiffPreview = result.UnifiedDiff
		if _, err = st.UpsertFinding(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string, v any) {
		t.Helper()
		w := callFixture(s, cookies, "GET", "/api/v1/"+path, "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), v) != nil {
			t.Fatalf("%s: %s", path, w.Body.String())
		}
	}
	var page struct{ Report investigation.Report }
	get("investigation?repo_id=42", &page)
	p := page.Report.Profile
	if p == nil || len(p.Steps) != 5 || p.Runs != 12 {
		t.Fatalf("missing sample coverage %+v", p)
	}
	for _, row := range p.Steps {
		i := row.Number - 2
		if row.TotalSeconds != expected[i] || row.Count != 12 || row.JobSeconds != 1440 || len(row.Samples) != 5 {
			t.Fatalf("row mismatch %+v", row)
		}
		for _, m := range row.Samples {
			original := jobs[m.RunID-870001]
			if original.ID != m.JobID || !original.StartedAt.Equal(m.At) || m.Seconds != original.Steps[i].DurationSeconds || m.JobSeconds != original.DurationSeconds {
				t.Errorf("source mismatch %+v", m)
			}
		}
	}
	var dash dashboardResponse
	get("dashboard", &dash)
	if len(dash.Findings) != 1 || dash.PendingMonthlyUSD != 0 || dash.PendingMinsSaved != 0 || dash.Findings[0].UnifiedDiffPreview == "" {
		t.Fatal("missing preview or unexpected projection")
	}
	replay := dash.Findings[0].Evidence.Replay
	if replay == nil || !replay.HistoryChecked || replay.Overlaps != 6 || len(replay.Pairs) != 5 || replay.Seconds != 540 || replay.RoundedMinutes == nil || *replay.RoundedMinutes != 6 {
		t.Fatalf("replay %+v", replay)
	}
	for _, pair := range replay.Pairs {
		old, next := runs[pair.OlderID-870001], runs[pair.NewerID-870001]
		if old.PRNumber != next.PRNumber || pair.PR != old.PRNumber || !pair.ReplacedAt.Equal(next.CreatedAt) || pair.Seconds != int(old.CompletedAt.Sub(next.CreatedAt).Seconds()) || len(pair.Examples) != 1 || pair.Examples[0].ID != old.ID+100 {
			t.Errorf("overlap mismatch %+v", pair)
		}
	}
}

func TestLegacyCancellationRequiresNewEvidence(t *testing.T) {
	f := domain.Finding{RuleID: domain.RuleConcurrencyCancel, EstMonthlySavingsUSD: 9, EstMonthlyMinsSaved: 800, EstPRLatencySavedSec: 41, UnifiedDiffPreview: "old edit", Evidence: domain.Evidence{Summary: "wrong triggers"}}
	got := reviewFinding(f)
	if got.EstMonthlySavingsUSD != 0 || got.EstMonthlyMinsSaved != 0 || got.EstPRLatencySavedSec != 0 || got.UnifiedDiffPreview != "" || got.Evidence.Summary == f.Evidence.Summary {
		t.Fatalf("old evidence still visible %+v", got)
	}
	f.RuleID = domain.RuleMissingDepCache
	if got := reviewFinding(f); got.EstMonthlySavingsUSD != 9 {
		t.Fatal("unrelated rule changed")
	}
}

func TestReviewFindingMasksUnverifiedAndManualReplay(t *testing.T) {
	minutes := 8
	for _, tc := range []struct {
		name       string
		checked    bool
		reason     string
		wantReview bool
	}{
		{"legacy positive", false, "", true},
		{"checked manual with stale fields", true, "Recorded cleanup needs review.", true},
		{"legacy manual", false, "Recorded cleanup needs review.", true},
		{"checked safe", true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replay := &domain.ConcurrencyReplay{HistoryChecked: tc.checked, Overlaps: 1, Seconds: 480, RoundedMinutes: &minutes, ReviewReason: tc.reason}
			original := domain.Finding{RuleID: domain.RuleConcurrencyCancel, UnifiedDiffPreview: "diff", Evidence: domain.Evidence{Replay: replay}}
			got := reviewFinding(original)
			if got.Evidence.Replay.Seconds != 480 || got.Evidence.Replay.Overlaps != 1 {
				t.Fatal("raw observation was lost")
			}
			if tc.wantReview {
				if got.UnifiedDiffPreview != "" || got.Evidence.Replay.RoundedMinutes != nil || got.Evidence.Replay.ReviewReason == "" {
					t.Fatalf("unsafe replay exposed: %+v", got)
				}
				if original.Evidence.Replay.RoundedMinutes == nil || original.Evidence.Replay.ReviewReason != tc.reason {
					t.Fatal("stored replay mutated")
				}
			} else if got.UnifiedDiffPreview == "" || got.Evidence.Replay.RoundedMinutes == nil {
				t.Fatal("checked replay suppressed")
			}
		})
	}
}

func TestReviewFindingMasksRepositoryReplayWithoutOverlap(t *testing.T) {
	minutes := 8
	f := domain.Finding{RepoID: 1, RuleID: domain.RuleConcurrencyCancel, UnifiedDiffPreview: "stale diff", Evidence: domain.Evidence{Replay: &domain.ConcurrencyReplay{RoundedMinutes: &minutes}}}
	got := reviewFinding(f)
	if got.UnifiedDiffPreview != "" || got.Evidence.Replay.RoundedMinutes != nil {
		t.Fatalf("unobserved overlap exposed a patch: %+v", got)
	}
	if f.Evidence.Replay.RoundedMinutes == nil {
		t.Fatal("original replay mutated")
	}
	f.RepoID = 0
	if got := reviewFinding(f); got.UnifiedDiffPreview == "" {
		t.Fatal("static preview was suppressed")
	}
}
