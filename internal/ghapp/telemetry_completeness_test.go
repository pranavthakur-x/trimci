package ghapp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/store"
)

func TestTelemetryDistinguishesUnavailableAndPartialJobHistory(t *testing.T) {
	for _, tc := range []struct {
		name                string
		listStatus          int
		jobResponse         string
		jobStatus           int
		wantErr, incomplete bool
	}{
		{name: "missing run listing", listStatus: 404, wantErr: true},
		{name: "job fetch fails", jobStatus: 500, incomplete: true},
		{name: "jobs truncated", jobResponse: `{"total_count":101,"jobs":[]}`, incomplete: true},
		{name: "mismatched jobs", jobResponse: `{"total_count":1,"jobs":[{"id":5,"run_id":99,"run_attempt":1,"status":"completed"}]}`, incomplete: true},
		{name: "complete jobs", jobResponse: `{"total_count":0,"jobs":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/actions/runs"):
					if tc.listStatus != 0 {
						w.WriteHeader(tc.listStatus)
						fmt.Fprint(w, `{"message":"unavailable"}`)
						return
					}
					fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"id":1,"workflow_id":2,"path":".github/workflows/ci.yml","run_attempt":1,"status":"completed"}]}`)
				case strings.HasSuffix(r.URL.Path, "/jobs"):
					if tc.jobStatus != 0 {
						w.WriteHeader(tc.jobStatus)
						fmt.Fprint(w, `{"message":"failed"}`)
						return
					}
					fmt.Fprint(w, tc.jobResponse)
				default:
					fmt.Fprint(w, `{}`)
				}
			}))
			defer server.Close()
			gw := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{BaseAPIURL: server.URL})
			runs, _, _, _, _, err := gw.FetchRecentTelemetry(context.Background(), 0, domain.Repository{ID: 1, FullName: "owner/repo"}, 35)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error: %v", err)
			}
			if tc.wantErr {
				return
			}
			if len(runs) != 1 || runs[0].JobsIncomplete != tc.incomplete {
				t.Fatalf("runs: %+v", runs)
			}
			encoded, err := json.Marshal(runs[0])
			if err != nil || strings.Contains(strings.ToLower(string(encoded)), "incomplete") {
				t.Fatalf("transient flag exposed: %s, %v", encoded, err)
			}
		})
	}
}

type liveTelemetryGateway struct {
	*fakeGitHubGateway
	live *ghapp.LiveGitHubGateway
}

func (g *liveTelemetryGateway) FetchRecentTelemetry(ctx context.Context, id int64, repo domain.Repository, max int) ([]domain.WorkflowRun, []domain.WorkflowJob, []domain.CacheEvent, domain.CacheSnapshot, map[string]bool, error) {
	return g.live.FetchRecentTelemetry(ctx, id, repo, max)
}

func TestUnavailableActionsOnlyAcceptsEmptyWorkflowSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"unavailable"}`)
	}))
	defer server.Close()
	for _, hasWorkflow := range []bool{true, false} {
		t.Run(fmt.Sprint(hasWorkflow), func(t *testing.T) {
			ctx := t.Context()
			st := store.NewMemoryStore()
			base := &fakeGitHubGateway{repo: domain.Repository{ID: 55, InstallationID: 8, FullName: "sample/project", DefaultBranch: "main", Config: domain.DefaultRepoConfig()}}
			if hasWorkflow {
				base.workflows = []domain.WorkflowFile{{Path: ".github/workflows/ci.yml", RawYAML: []byte("name: CI\non: pull_request\njobs: {}\n")}}
			}
			f, err := st.UpsertFinding(ctx, domain.Finding{RepoID: 55, WorkflowPath: ".github/workflows/ci.yml", RuleID: domain.RuleConcurrencyCancel, UnifiedDiffPreview: "prior"})
			if err != nil {
				t.Fatal(err)
			}
			gateway := &liveTelemetryGateway{fakeGitHubGateway: base, live: ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{BaseAPIURL: server.URL})}
			_, err = ghapp.NewOrchestrator(st, gateway, nil, nil, nil).SyncAndAuditRepository(ctx, 8, "sample", "project", true)
			if (err != nil) != hasWorkflow {
				t.Fatalf("audit error = %v", err)
			}
			saved, err := st.GetFinding(ctx, f.ID)
			if hasWorkflow && (err != nil || saved.UnifiedDiffPreview != "prior") {
				t.Fatalf("unavailable actions changed finding: %+v %v", saved, err)
			}
			if !hasWorkflow && err == nil {
				t.Fatal("deleted workflow observation survived")
			}
		})
	}
}
