package ghapp_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/store"
)

type failingCancellationGateway struct {
	*fakeGitHubGateway
	failSnapshot, failTelemetry bool
}

func (g *failingCancellationGateway) FetchRepositorySnapshot(ctx context.Context, id int64, owner, name string) (domain.Repository, []domain.WorkflowFile, error) {
	if g.failSnapshot {
		return domain.Repository{}, nil, errors.New("snapshot failed")
	}
	return g.fakeGitHubGateway.FetchRepositorySnapshot(ctx, id, owner, name)
}
func (g *failingCancellationGateway) FetchRecentTelemetry(ctx context.Context, id int64, repo domain.Repository, limit int) ([]domain.WorkflowRun, []domain.WorkflowJob, []domain.CacheEvent, domain.CacheSnapshot, map[string]bool, error) {
	if g.failTelemetry {
		return nil, nil, nil, domain.CacheSnapshot{}, nil, errors.New("telemetry failed")
	}
	return g.fakeGitHubGateway.FetchRecentTelemetry(ctx, id, repo, limit)
}

func TestCancellationReconciledOnAudit(t *testing.T) {
	ctx := t.Context()
	raw := "name: Test\non: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n"
	path := ".github/workflows/ci.yml"
	old := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	base := &fakeGitHubGateway{repo: domain.Repository{ID: 55, InstallationID: 8, FullName: "sample/project", IsEnabled: true, DefaultBranch: "main", Config: domain.DefaultRepoConfig()}, workflows: []domain.WorkflowFile{{RepoID: 55, GitHubWorkflowID: 45, ID: "test", Path: path, RawYAML: []byte(raw)}}}
	for i, sha := range []string{"old", "new"} {
		start := old.Add(time.Duration(i) * 2 * time.Minute)
		base.runs = append(base.runs, domain.WorkflowRun{ID: int64(101 + i), RepoID: 55, WorkflowID: 45, WorkflowPath: path, PRNumber: 73, HeadSHA: sha, CreatedAt: start, StartedAt: start, CompletedAt: start.Add(10 * time.Minute), Event: "pull_request", RunAttempt: 1, Status: "completed", Conclusion: "success"})
	}
	base.jobs = []domain.WorkflowJob{{ID: 601, RepoID: 55, WorkflowID: 45, RunID: 101, RunAttempt: 1, Name: "test", StartedAt: old, CompletedAt: old.Add(10 * time.Minute), Status: "completed", Conclusion: "success", RunnerLabels: []string{"ubuntu-latest"}}}
	gw := &failingCancellationGateway{fakeGitHubGateway: base}
	st := store.NewMemoryStore()
	orch := ghapp.NewOrchestrator(st, gw, nil, nil, nil)
	audit := func(wantErr bool) {
		t.Helper()
		_, err := orch.SyncAndAuditRepository(ctx, 8, "sample", "project", true)
		if (err != nil) != wantErr {
			t.Fatalf("audit error = %v", err)
		}
	}
	cancellation := func() []domain.Finding {
		t.Helper()
		rows, err := st.ListAllFindings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []domain.Finding
		for _, f := range rows {
			if f.RuleID == domain.RuleConcurrencyCancel {
				out = append(out, f)
			}
		}
		return out
	}
	audit(false)
	if f := cancellation(); len(f) != 1 || f[0].UnifiedDiffPreview == "" {
		t.Fatalf("baseline = %+v", f)
	}
	gw.failSnapshot = true
	audit(true)
	gw.failSnapshot = false
	gw.failTelemetry = true
	audit(true)
	gw.failTelemetry = false
	if f := cancellation(); len(f) != 1 || f[0].UnifiedDiffPreview == "" {
		t.Fatalf("failed fetch changed finding: %+v", f)
	}
	base.runs[1].JobsIncomplete = true
	audit(false)
	if f := cancellation(); len(f) != 1 || f[0].UnifiedDiffPreview != "" || f[0].Evidence.Replay == nil || f[0].Evidence.Replay.ReviewReason == "" || f[0].Evidence.Replay.RoundedMinutes != nil {
		t.Fatalf("incomplete jobs retained checked preview: %+v", f)
	}
	base.runs[1].CreatedAt = old.Add(11 * time.Minute)
	audit(false)
	if f := cancellation(); len(f) != 0 {
		t.Fatalf("incomplete history retained stale preview: %+v", f)
	}
	base.runs[1].CreatedAt = old.Add(2 * time.Minute)
	base.runs[1].JobsIncomplete = false
	audit(false)
	if f := cancellation(); len(f) != 1 || f[0].UnifiedDiffPreview == "" {
		t.Fatalf("complete scan did not restore preview: %+v", f)
	}
	base.workflows[0].RawYAML = []byte(strings.Replace(raw, "on: pull_request", "on: [pull_request, push]", 1))
	audit(false)
	if f := cancellation(); len(f) != 1 || f[0].UnifiedDiffPreview != "" || f[0].Evidence.Replay == nil || f[0].Evidence.Replay.ReviewReason == "" {
		t.Fatalf("manual review did not replace preview: %+v", f)
	}
	base.workflows[0].RawYAML = []byte(raw)
	base.runs[1].CreatedAt = old.Add(11 * time.Minute)
	audit(false)
	if f := cancellation(); len(f) != 0 {
		t.Fatalf("no overlap retained findings: %+v", f)
	}
	base.runs[1].CreatedAt = old.Add(2 * time.Minute)
	audit(false)
	if f := cancellation(); len(f) != 1 || f[0].UnifiedDiffPreview == "" {
		t.Fatalf("overlap did not return: %+v", f)
	}
	base.runs = nil
	audit(false)
	if f := cancellation(); len(f) != 0 {
		t.Fatalf("empty history retained finding: %+v", f)
	}
	base.runs = []domain.WorkflowRun{{ID: 101, RepoID: 55, WorkflowID: 45, WorkflowPath: path, PRNumber: 73, HeadSHA: "old", CreatedAt: old, StartedAt: old, CompletedAt: old.Add(10 * time.Minute), Event: "pull_request", RunAttempt: 1, Status: "completed", Conclusion: "success"}, {ID: 102, RepoID: 55, WorkflowID: 45, WorkflowPath: path, PRNumber: 73, HeadSHA: "new", CreatedAt: old.Add(2 * time.Minute), StartedAt: old.Add(2 * time.Minute), CompletedAt: old.Add(12 * time.Minute), Event: "pull_request", RunAttempt: 1, Status: "completed", Conclusion: "success"}}
	audit(false)
	base.workflows[0].RawYAML = []byte("invalid: [yaml")
	audit(false)
	if f := cancellation(); len(f) != 0 {
		t.Fatalf("invalid workflow retained finding: %+v", f)
	}
	base.workflows[0].RawYAML = []byte(raw)
	audit(false)
	base.workflows = nil
	audit(false)
	if f := cancellation(); len(f) != 0 {
		t.Fatalf("deleted workflow retained finding: %+v", f)
	}
}

func TestPartialJobsDoNotBlockOtherWorkflows(t *testing.T) {
	ctx := t.Context()
	raw := []byte("name: Test\non: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n")
	old := time.Now().UTC().Add(-time.Hour)
	g := &fakeGitHubGateway{repo: domain.Repository{ID: 66, InstallationID: 8, FullName: "sample/project", IsEnabled: true, DefaultBranch: "main", Config: domain.DefaultRepoConfig()}}
	for i, path := range []string{".github/workflows/a.yml", ".github/workflows/b.yml"} {
		workflowID := int64(50 + i)
		first := int64(100 + i*2)
		g.workflows = append(g.workflows, domain.WorkflowFile{RepoID: 66, GitHubWorkflowID: workflowID, Path: path, RawYAML: raw})
		for j, sha := range []string{"old", "new"} {
			start := old.Add(time.Duration(j) * 2 * time.Minute)
			g.runs = append(g.runs, domain.WorkflowRun{ID: first + int64(j), RepoID: 66, WorkflowID: workflowID, WorkflowPath: path, PRNumber: 73, HeadSHA: sha, CreatedAt: start, StartedAt: start, CompletedAt: start.Add(10 * time.Minute), Event: "pull_request", RunAttempt: 1, Status: "completed", Conclusion: "success", JobsIncomplete: i == 0 && j == 1})
		}
		g.jobs = append(g.jobs, domain.WorkflowJob{ID: first, RepoID: 66, WorkflowID: workflowID, RunID: first, RunAttempt: 1, Name: "test", StartedAt: old, CompletedAt: old.Add(10 * time.Minute), Status: "completed", Conclusion: "success", RunnerLabels: []string{"ubuntu-latest"}})
	}
	result, err := ghapp.NewOrchestrator(store.NewMemoryStore(), g, nil, nil, nil).SyncAndAuditRepository(ctx, 8, "sample", "project", true)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]domain.Finding{}
	for _, f := range result.Findings {
		if f.RuleID == domain.RuleConcurrencyCancel {
			found[f.WorkflowPath] = f
		}
	}
	if len(found) != 2 || found[g.workflows[0].Path].UnifiedDiffPreview != "" || found[g.workflows[1].Path].UnifiedDiffPreview == "" {
		t.Fatalf("partial affected another workflow: %+v", found)
	}
}
