package ghapp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/ledger"
	"github.com/trimci/trimci/internal/store"
)

const ciPath = ".github/workflows/ci.yml"

type reviewGateway struct{ *fakeGitHubGateway }

func (g reviewGateway) FetchFileAtRef(_ context.Context, _ int64, _, _, _, ref string) ([]byte, error) {
	runner := "ubuntu-latest"
	if ref == "head" {
		runner = "macos-latest"
	}
	return []byte("name: Test\non: pull_request\njobs:\n  build:\n    runs-on: " + runner + "\n    steps:\n      - run: npm ci\n"), nil
}

func TestReviewOnPullRequestsRequiresOptIn(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"choices":[{"message":{"tool_calls":[{"id":"c1","type":"function","function":{"name":"inspect_jobs","arguments":"{\"jobs\":[\"build\"]}"}}]}}]}`)
		case 2:
			note := `{"notes":[{"job":"build","step":1,"title":"Verify runner compatibility","reason":"The installer moved to macOS.","check":"Inspect native dependencies."}]}`
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": note}}}})
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer provider.Close()
	st := store.NewMemoryStore()
	gh := reviewGateway{&fakeGitHubGateway{}}
	o := ghapp.NewOrchestrator(st, gh, nil, nil, nil)
	o.SetReviewer(assist.Client{BaseURL: provider.URL, APIKey: "test"})
	repo := domain.Repository{ID: 543, FullName: "owner/repo", IsEnabled: true, IsPrivate: true, Config: domain.DefaultRepoConfig()}
	for _, tc := range []struct {
		name                       string
		mode                       domain.PermissionMode
		enable, guard, comment, ai bool
		calls                      int32
	}{
		{"audit only", domain.ModeReadOnly, true, true, false, false, 0},
		{"disabled", domain.ModeDraftPR, true, false, false, false, 0},
		{"local only", domain.ModeDraftPR, false, true, true, false, 0},
		{"AI on", domain.ModeDraftPR, true, true, true, true, 2},
		{"provider failure", domain.ModeDraftPR, true, true, true, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh.issueBody = ""
			repo.Config.Mode = tc.mode
			repo.Config.EnableAIReview = tc.enable
			repo.Config.EnablePRCostGuardrail = tc.guard
			if err := st.UpsertRepository(ctx, repo); err != nil {
				t.Fatal(err)
			}
			if err := o.HandleWorkflowCostCheck(ctx, repo.ID, 45, "base", "head"); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(gh.issueBody, "Cost Guardrail") != tc.comment || strings.Contains(gh.issueBody, "line 7") != tc.ai || calls.Load() != tc.calls {
				t.Fatalf("got %d model calls, comment %q", calls.Load(), gh.issueBody)
			}
		})
	}
}

func TestRealizedSavingsObservationWindowAndOwnership(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	o := ghapp.NewOrchestrator(st, nil, nil, nil, nil)
	repo := domain.Repository{ID: 435, InstallationID: 8, IsEnabled: true, FullName: "acme/web"}
	if err := st.UpsertInstallation(ctx, domain.Installation{ID: 8}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	merged := now.AddDate(0, 0, -16)
	early := now.AddDate(0, 0, -5)
	for id, when := range map[string]time.Time{"complete": merged, "early": early} {
		pr := domain.OptimizationPR{ID: id, RepoID: repo.ID, State: domain.PRStateMerged, MergedAt: &when, WorkflowPath: ciPath}
		if err := st.UpsertOptimizationPR(ctx, pr); err != nil {
			t.Fatal(err)
		}
	}
	var runs []domain.WorkflowRun
	var jobs []domain.WorkflowJob
	for i, tc := range []struct {
		days             int
		cost             float64
		path, conclusion string
		fork             bool
	}{
		{-2, 1, ciPath, "success", false},
		{1, .25, ciPath, "success", false},
		{12, .25, ciPath, "success", false},
		{1, 100, ".github/workflows/deploy.yml", "success", false},
		{-3, 100, ciPath, "failure", false},
		{-5, 100, ciPath, "success", true},
		{-15, 100, ciPath, "success", false},
		{14, 100, ciPath, "success", false},
	} {
		id := int64(i + 1)
		at := merged.AddDate(0, 0, tc.days)
		runs = append(runs, domain.WorkflowRun{ID: id, RepoID: repo.ID, WorkflowPath: tc.path, StartedAt: at, CreatedAt: at, Conclusion: tc.conclusion, IsForkPR: tc.fork, RunAttempt: 1})
		jobs = append(jobs, domain.WorkflowJob{ID: 100 + id, RunID: id, Name: "test", RepoID: repo.ID, StartedAt: at, DurationSeconds: 100, EstimatedCostUSD: tc.cost, Conclusion: "success", RunAttempt: 1})
	}
	if err := st.RecordWorkflowRuns(ctx, runs); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWorkflowJobs(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	if err := o.RecoverMeasurements(ctx, now); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.ListRealizedSavings(ctx); err != nil || len(rows) != 1 {
		t.Fatal(err, rows)
	}
	for range 2 {
		if err := o.RecomputeRealizedSavings(ctx, repo.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, login := range []string{"acme", "other"} {
		rows, err := ledger.OrganizationSavings(ctx, st, login)
		if err != nil {
			t.Fatal(err)
		}
		if login == "other" {
			if len(rows) != 0 {
				t.Fatal("cross-organization digest")
			}
			continue
		}
		if len(rows) != 1 || rows[0].PRID != "complete" || rows[0].RealizedMonthlyUSD != 3.21 || rows[0].PostMergeRunsCount != 2 {
			t.Fatalf("invalid window or duplicate record: %+v", rows)
		}
	}
}

func TestCompletedRunIsPricedPerJob(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/jobs") {
			fmt.Fprint(w, `{"total_count":1,"jobs":[{"id":9,"run_id":17,"name":"lint","status":"completed","conclusion":"success","run_attempt":2,"labels":["macos-latest"],"started_at":"2026-01-01T10:00:00Z","completed_at":"2026-01-01T10:01:01Z"}]}`)
			return
		}
		fmt.Fprint(w, `{"id":17,"workflow_id":88,"run_attempt":2,"status":"completed","conclusion":"success","path":".github/workflows/ci.yml","head_branch":"main","event":"push"}`)
	}))
	defer mock.Close()
	g := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{BaseAPIURL: mock.URL})
	run, jobs, err := g.FetchCompletedRun(context.Background(), domain.Repository{ID: 5, FullName: "owner/test", IsPrivate: true}, 17)
	if err != nil || run.WorkflowPath != ciPath || len(jobs) != 1 || jobs[0].BilledMinutes != 2 || jobs[0].EstimatedCostUSD != .124 || jobs[0].RunAttempt != 2 {
		t.Fatalf("bad run %+v, jobs %+v, error %v", run, jobs, err)
	}
}
