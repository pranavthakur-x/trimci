package ghapp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
)

func TestWorkflowHistoryInterleavesAndFilters(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	created := now.Add(-time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/actions/workflows"):
			fmt.Fprint(w, `{"total_count":2,"workflows":[{"id":3,"path":".github/workflows/ci.yml"},{"id":4,"path":".github/workflows/coverage.yml"}]}`)
		case strings.HasSuffix(r.URL.Path, "/workflows/3/runs"):
			fmt.Fprintf(w, `{"workflow_runs":[{"id":1,"workflow_id":3,"run_attempt":2,"repository":{"id":7},"created_at":%q},{"id":2,"workflow_id":3,"run_attempt":1,"repository":{"id":7},"created_at":%q}]}`, created.Format(time.RFC3339), created.Format(time.RFC3339))
		case strings.HasSuffix(r.URL.Path, "/workflows/4/runs"):
			fmt.Fprintf(w, `{"workflow_runs":[{"id":3,"workflow_id":4,"run_attempt":1,"repository":{"id":7},"created_at":%q},{"id":4,"workflow_id":4,"run_attempt":1,"repository":{"id":72},"created_at":%q}]}`, created.Format(time.RFC3339), created.Format(time.RFC3339))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	g := NewLiveGitHubGateway(LiveGatewayConfig{BaseAPIURL: server.URL})
	gh, _, err := g.clientWithTransport(1, limitEvidenceResponses)
	if err != nil {
		t.Fatal(err)
	}
	b := collection{g: g, gh: gh, repo: domain.Repository{ID: 7, InstallationID: 1}, owner: "test", name: "repo"}
	got := b.history(t.Context(), []domain.WorkflowRun{{RepoID: 7, WorkflowID: 3, ID: 1, RunAttempt: 1, CreatedAt: created}}, now.Add(-24*time.Hour), now)
	if len(got) != 3 || got[0].RunAttempt != 2 || got[1].ID != 3 || got[2].ID != 2 {
		t.Fatal(got)
	}
}
