package ghapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
)

func TestPublicReader(t *testing.T) {
	for _, tc := range []string{"public", "private", "replaced", "malformed", "empty"} {
		t.Run(tc, func(t *testing.T) {
			var checks, runs atomic.Int32
			end := time.Now().UTC().Truncate(time.Second)
			created := end.Add(-time.Hour)
			const path = ".github/workflows/test.yml"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected authenticated or mutating request")
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/repos/fastapi/fastapi"):
					id := 1
					if checks.Add(1) > 1 && tc == "replaced" {
						id = 9
					}
					fmt.Fprintf(w, `{"id":%d,"full_name":"FastAPI/FastAPI","private":%t}`, id, tc == "private")
				case strings.HasSuffix(r.URL.Path, "/actions/workflows"):
					if tc == "private" {
						t.Error("read private workflows")
					}
					if tc == "empty" {
						fmt.Fprint(w, `{"total_count":0,"workflows":[]}`)
						return
					}
					if tc == "malformed" {
						fmt.Fprint(w, `{"workflows":[]}`)
						return
					}
					fmt.Fprint(w, `{"total_count":1,"workflows":[{"id":7,"path":".github/workflows/test.yml","state":"active"}]}`)
				case strings.HasSuffix(r.URL.Path, "/workflows/7/runs"):
					runs.Add(1)
					fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"id":5,"workflow_id":7,"run_attempt":1}]}`)
				case strings.HasSuffix(r.URL.Path, "/runs/5/attempts/1"):
					json.NewEncoder(w).Encode(map[string]any{"id": 5, "workflow_id": 7, "run_attempt": 1, "head_sha": strings.Repeat("a", 40), "path": path, "repository": map[string]int{"id": 1}, "head_repository": map[string]int{"id": 1}, "status": "completed", "conclusion": "success", "event": "pull_request", "created_at": created, "run_started_at": created.Add(time.Minute)})
				case strings.HasSuffix(r.URL.Path, "/attempts/1/jobs"):
					fmt.Fprintf(w, `{"total_count":1,"jobs":[{"id":21,"name":"test","status":"completed","conclusion":"success","run_id":5,"run_attempt":1,"started_at":%q,"completed_at":%q}]}`, created.Add(2*time.Minute).Format(time.RFC3339), created.Add(3*time.Minute).Format(time.RFC3339))
				case strings.HasSuffix(r.URL.Path, "/contents/"+path):
					w.WriteHeader(404)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			reader := NewPublicReader(server.URL)
			scan := scans.Scan{Repository: "fastapi/fastapi", Created: end}
			got, err := reader.Collect(t.Context(), scan, func(p scans.Progress) error { scan.Progress = p; return nil })
			switch tc {
			case "private", "replaced":
				if !errors.Is(err, scans.ErrUnavailable) || len(got.Workflows) > 0 {
					t.Fatal("did not discard inaccessible evidence", err)
				}
			case "malformed":
				if !errors.Is(err, scans.ErrUpstream) {
					t.Fatal(err)
				}
			case "empty":
				if err != nil || got.Discovered != 0 || got.Stage != "finished" {
					t.Fatal(err, got)
				}
			default:
				if err != nil || got.Attempts != 1 || len(got.Workflows) != 1 || len(got.Workflows[0].Jobs) != 1 || got.Workflows[0].Jobs[0].Class != evidence.Observed || len(got.Workflows[0].Reports) != 3 {
					t.Fatal(err, got)
				}
				resumed, err := reader.Collect(t.Context(), scan, func(scans.Progress) error { return nil })
				if err != nil || len(resumed.Workflows) != 1 || resumed.Attempts != 1 || runs.Load() != 1 {
					t.Fatal("replayed completed workflow", err)
				}

			}
		})
	}
}
