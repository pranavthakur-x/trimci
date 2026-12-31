package ghapp_test

import (
	"context"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/store"
)

type noWorkflowGateway struct{ *fakeGitHubGateway }

func (g noWorkflowGateway) ListPullRequestFiles(context.Context, int64, string, string, int) ([]string, error) {
	return []string{"README.md"}, nil
}
func TestGuardrailChargesOnlyEligibleWorkflow(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	cfg := domain.DefaultRepoConfig()
	cfg.Mode = domain.ModeDraftPR
	cfg.EnablePRCostGuardrail = true
	repo := domain.Repository{ID: 11, InstallationID: 2, FullName: "owner/repo", IsEnabled: true, Config: cfg}
	if e := st.UpsertRepository(ctx, repo); e != nil {
		t.Fatal(e)
	}
	calls := 0
	gw := noWorkflowGateway{&fakeGitHubGateway{}}
	orch := ghapp.NewOrchestrator(st, gw, nil, nil, nil)
	produced, e := orch.HandleWorkflowCostCheckResult(ctx, 11, 1, "main", "sha", func() error { calls++; return nil })
	if e != nil || produced || calls != 0 {
		t.Fatalf("no workflow: %v %v %d", produced, e, calls)
	}
	repo.Config.Mode = domain.ModeReadOnly
	_ = st.UpsertRepository(ctx, repo)
	produced, e = orch.HandleWorkflowCostCheckResult(ctx, 11, 1, "main", "sha", func() error { calls++; return nil })
	if e != nil || produced || calls != 0 {
		t.Fatalf("read-only: %v %v %d", produced, e, calls)
	}
}
func TestRepositoryIdentityCheck(t *testing.T) {
	ctx := context.Background()
	base := &fakeGitHubGateway{repo: domain.Repository{ID: 5}}
	g := ghapp.WithRepositoryIdentity(base, 6)
	_, _, e := g.FetchRepositorySnapshot(ctx, 1, "o", "r")
	if e == nil {
		t.Fatal("changed ID accepted")
	}
	g = ghapp.WithRepositoryIdentity(base, 5)
	r, _, e := g.FetchRepositorySnapshot(ctx, 1, "o", "r")
	if e != nil || r.ID != 5 {
		t.Fatalf("valid: %+v %v", r, e)
	}
}
