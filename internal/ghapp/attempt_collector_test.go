package ghapp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
)

func TestAttemptCollectorPagination(t *testing.T) {
	for _, tc := range []struct {
		name     string
		want     int
		complete bool
	}{
		{"complete", 101, true}, {"fork", 101, true}, {"missing", 100, false}, {"count", 100, false}, {"duplicate", 100, false}, {"wrong-attempt", 100, false}, {"not-terminal", 100, false}, {"wrong-repo", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const path = ".github/workflows/ci.yml"
			sha := strings.Repeat("a", 40)
			created := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
			var sourceCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				encode := json.NewEncoder(w).Encode
				switch {
				case strings.HasSuffix(r.URL.Path, "/attempts/2"):
					repo, head := 1, 1
					if tc.name == "fork" {
						head = 9
					}
					if tc.name == "wrong-repo" {
						repo = 8
					}
					encode(map[string]any{"id": 5, "run_attempt": 2, "event": "push", "head_sha": sha, "repository": map[string]int{"id": repo}, "head_repository": map[string]int{"id": head}, "status": "completed", "conclusion": "success", "path": path, "workflow_id": 7, "created_at": created, "run_started_at": created.Add(time.Minute)})
				case strings.HasSuffix(r.URL.Path, "/attempts/2/jobs"):
					if r.URL.Query().Get("per_page") != "100" {
						t.Error("unexpected page size")
					}
					start, end, total := 1, 100, 101
					if r.URL.Query().Get("page") == "2" {
						start, end = 101, 101
						if tc.name == "duplicate" {
							start, end = 1, 1
						}
						if tc.name == "count" {
							total++
						}
					} else if tc.name != "missing" {
						w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=2>; rel="next"`, r.Host, r.URL.Path))
					}
					var jobs []map[string]any
					for i := start; i <= end; i++ {
						attempt, status := 2, "completed"
						if i == 101 && tc.name == "wrong-attempt" {
							attempt = 1
						}
						if i == 101 && tc.name == "not-terminal" {
							status = "queued"
						}
						jobs = append(jobs, map[string]any{"id": i, "name": "build", "status": status, "conclusion": "success", "run_id": 5, "run_attempt": attempt, "started_at": created.Add(2 * time.Minute), "completed_at": created.Add(3 * time.Minute), "steps": []map[string]any{{"name": "report private text", "number": 1}}})
					}
					encode(map[string]any{"total_count": total, "jobs": jobs})
				case strings.HasSuffix(r.URL.Path, "/contents/"+path):
					sourceCalls.Add(1)
					if r.URL.Query().Get("ref") != sha {
						t.Error("mutable source ref")
					}
					raw := "on: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps: [{run: echo ok}]\n"
					encode(map[string]any{"path": path, "type": "file", "sha": sha, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(raw))})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			g := NewLiveGitHubGateway(LiveGatewayConfig{BaseAPIURL: server.URL})
			gh, _, err := g.clientWithTransport(1, limitEvidenceResponses)
			if err != nil {
				t.Fatal(err)
			}
			b := collection{g: g, gh: gh, repo: domain.Repository{ID: 1, InstallationID: 1}, owner: "owner", name: "repo"}
			a, err := b.attempt(t.Context(), evidence.Key{Run: 5, Number: 2}, 7)
			if (err == nil) != tc.complete || len(a.Jobs) != tc.want || (a.Collection == evidence.Complete) != tc.complete {
				t.Fatalf("got %d %s %v", len(a.Jobs), a.Collection, err)
			}
			if tc.name == "complete" && (a.Definition == nil || a.Definition.Commit != sha || len(a.Pages) != 2 || !a.Boundary.Equal(created.Add(time.Minute))) {
				t.Fatal("missing provenance")
			}
			if tc.name == "fork" && (sourceCalls.Load() != 0 || a.Origin != evidence.External || a.Jobs[0].NameKey != "" || len(a.Jobs[0].Steps) != 0) {
				t.Fatal("untrusted source inspection or details")
			}
		})
	}
}
