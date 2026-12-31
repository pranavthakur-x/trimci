package ghapp_test

import (
	"context"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/benchmark"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/store"
)

type evidenceGateway struct {
	*fakeGitHubGateway
	branch, sha string
	run         domain.WorkflowRun
	jobs        []domain.WorkflowJob
	hit         bool
}

func (g *evidenceGateway) FetchBenchmarkEvidence(context.Context, domain.Repository, int, int64) (string, string, domain.WorkflowRun, []domain.WorkflowJob, error) {
	return g.branch, g.sha, g.run, g.jobs, nil
}
func (g *evidenceGateway) FetchBenchmarkCacheHit(context.Context, domain.Repository, domain.WorkflowJob) (bool, error) {
	return g.hit, nil
}
func TestBenchmarkDeliveryUsesMatchingEvidenceAndRejectsDuplicates(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	repo := domain.Repository{ID: 555, InstallationID: 88, FullName: "acme/app", DefaultBranch: "main", IsPrivate: true}
	_ = st.UpsertRepository(ctx, repo)
	finding, err := st.UpsertFinding(ctx, domain.Finding{RepoID: 555, WorkflowPath: ".github/workflows/ci.yml", JobID: "test", RuleID: domain.RuleMissingDepCache})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertOptimizationPR(ctx, domain.OptimizationPR{ID: "pr_cache", FindingID: finding.ID, RepoID: 555, RuleID: finding.RuleID, BranchName: "trimci/opt-cache", HeadSHA: "abc", GitHubPRNumber: 4, State: domain.PRStateDraft})
	now := time.Now().UTC()
	_ = st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{{ID: 11, RepoID: 555, WorkflowPath: finding.WorkflowPath, HeadBranch: "main", RunAttempt: 1, Status: "completed", Conclusion: "success", StartedAt: now.Add(-time.Hour), CreatedAt: now.Add(-time.Hour)}})
	_ = st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{{ID: 12, RepoID: 555, RunID: 11, RunAttempt: 1, Name: "test", Conclusion: "success", DurationSeconds: 240, BilledMinutes: 4, RatePerMinUSD: .008, StartedAt: now.Add(-time.Hour)}})
	g := &evidenceGateway{fakeGitHubGateway: &fakeGitHubGateway{}, branch: "trimci/opt-cache", sha: "abc", run: domain.WorkflowRun{ID: 44, RepoID: 555, WorkflowPath: finding.WorkflowPath, HeadBranch: "trimci/opt-cache", HeadSHA: "abc", RunAttempt: 1, Status: "completed", Conclusion: "success"}, jobs: []domain.WorkflowJob{{ID: 45, RunID: 44, RunAttempt: 1, Name: "test", Status: "completed", Conclusion: "success", DurationSeconds: 100, BilledMinutes: 2, RatePerMinUSD: .008}}}
	orch := ghapp.NewOrchestrator(st, g, nil, nil, nil)
	if act, err := orch.HandleBenchmarkDelivery(ctx, 555, g.branch, 44, 1, "wrong"); err != nil || act != benchmark.ActionWait {
		t.Fatalf("wrong head accepted: %v %v", act, err)
	}
	if act, err := orch.HandleBenchmarkDelivery(ctx, 555, g.branch, 44, 1, "abc"); err != nil || act != benchmark.ActionTriggerWarmRerun {
		t.Fatalf("first pass: %v %v", act, err)
	}
	if act, err := orch.HandleBenchmarkDelivery(ctx, 555, g.branch, 44, 1, "abc"); err != nil || act != benchmark.ActionWait || len(g.rerunIDs) != 1 {
		t.Fatalf("duplicate: %v %v reruns=%v", act, err, g.rerunIDs)
	}
	g.run.RunAttempt = 2
	g.jobs[0].RunAttempt = 2
	if act, err := orch.HandleBenchmarkDelivery(ctx, 555, g.branch, 44, 2, "abc"); err != nil || act != benchmark.ActionWait {
		t.Fatalf("missing hit: %v %v", act, err)
	}
	pr, _, _ := st.GetOptimizationPRByBranch(ctx, 555, g.branch)
	if pr.State != domain.PRStateDraft || pr.VerifiedMonthlyUSD != 0 {
		t.Fatalf("unverified promoted: %+v", pr)
	}
}

func TestBenchmarkDeliveryPromotesOnlyAfterMatchedWarmHit(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	repo := domain.Repository{ID: 77, InstallationID: 88, FullName: "acme/app", DefaultBranch: "main", IsPrivate: true}
	_ = st.UpsertRepository(ctx, repo)
	f, err := st.UpsertFinding(ctx, domain.Finding{RepoID: 77, WorkflowPath: ".github/workflows/ci.yml", JobID: "test", RuleID: domain.RuleMissingDepCache})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertOptimizationPR(ctx, domain.OptimizationPR{ID: "p", FindingID: f.ID, RepoID: 77, RuleID: f.RuleID, BranchName: "trimci/opt-x", HeadSHA: "abc", GitHubPRNumber: 4, State: domain.PRStateDraft})
	now := time.Now().UTC().Add(-time.Hour)
	_ = st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{{ID: 11, RepoID: 77, WorkflowPath: f.WorkflowPath, HeadBranch: "main", RunAttempt: 1, Status: "completed", Conclusion: "success", StartedAt: now, CreatedAt: now}})
	_ = st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{{ID: 12, RepoID: 77, RunID: 11, RunAttempt: 1, Name: "test", Conclusion: "success", DurationSeconds: 240, BilledMinutes: 4, StartedAt: now}})
	g := &evidenceGateway{fakeGitHubGateway: &fakeGitHubGateway{}, branch: "trimci/opt-x", sha: "abc", run: domain.WorkflowRun{ID: 44, RepoID: 77, WorkflowPath: f.WorkflowPath, HeadBranch: "trimci/opt-x", HeadSHA: "abc", RunAttempt: 1, Status: "completed", Conclusion: "success"}, jobs: []domain.WorkflowJob{{ID: 45, RunID: 44, RunAttempt: 1, Name: "test", Status: "completed", Conclusion: "success", DurationSeconds: 100, BilledMinutes: 2}}}
	orch := ghapp.NewOrchestrator(st, g, nil, nil, nil)
	if act, err := orch.HandleBenchmarkDelivery(ctx, 77, g.branch, 44, 1, "abc"); err != nil || act != benchmark.ActionTriggerWarmRerun {
		t.Fatalf("priming: %v %v", act, err)
	}
	g.run.RunAttempt = 2
	g.jobs[0].RunAttempt = 2
	g.hit = true
	if act, err := orch.HandleBenchmarkDelivery(ctx, 77, g.branch, 44, 2, "abc"); err != nil || act != benchmark.ActionPromoteReadyForReview {
		t.Fatalf("warm hit: %v %v", act, err)
	}
	pr, _, _ := st.GetOptimizationPRByBranch(ctx, 77, g.branch)
	if pr.State != domain.PRStateOpenReady || pr.VerifiedMonthlyUSD != 0 || len(g.promotedPRNums) != 1 {
		t.Fatalf("unexpected promotion: %+v", pr)
	}
}
