package ghapp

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

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/ratelimit"
	"github.com/trimci/trimci/internal/store"
)

type historyGrant int64

func (h historyGrant) RepositoryGrant(context.Context, int64) (string, int64, error) {
	return "ws", int64(h), nil
}

func TestInstalledHistoryCursor(t *testing.T) {
	ctx := t.Context()
	st := store.NewMemoryStore()
	repo := domain.Repository{ID: 7, FullName: "owner/repo", InstallationID: 3, IsEnabled: true}
	if err := st.UpsertInstallation(ctx, domain.Installation{ID: 3}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	c := AttemptCollector{Workspaces: map[string]bool{"ws": true}, Store: st, Grants: historyGrant(1), Queue: queue.NewMemoryQueue()}
	if err := c.startHistory(ctx, repo); err != nil {
		t.Fatal(err)
	}
	job, ok, err := c.Queue.ClaimNext(ctx, time.Now().Add(time.Minute))
	if err != nil || !ok {
		t.Fatal(err)
	}
	var cursor historyCursor
	if err := json.Unmarshal(job.Payload, &cursor); err != nil {
		t.Fatal(err)
	}
	created := cursor.Until.Add(-time.Hour).Format(time.RFC3339)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/actions/runs"):
			fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":22,"workflow_id":9,"repository":{"id":7},"created_at":%q,"run_attempt":1}]}`, created)
		case strings.HasSuffix(r.URL.Path, "/attempts/1"):
			fmt.Fprintf(w, `{"id":22,"workflow_id":9,"repository":{"id":7},"head_repository":{"id":7},"created_at":%q,"run_attempt":1,"status":"completed","event":"push","conclusion":"success"}`, created)
		case strings.HasSuffix(r.URL.Path, "/jobs"):
			fmt.Fprint(w, `{"total_count":0,"jobs":[]}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	tracker := ratelimit.NewTracker(8)
	g := NewLiveGitHubGateway(LiveGatewayConfig{BaseAPIURL: srv.URL, RateLimiter: tracker})
	handle := c.HistoryHandler(g, st)
	tracker.UpdateFromGitHubHeaders(3, 2, time.Now().Add(time.Hour))
	if err := handle(ctx, job); err == nil || calls.Load() != 0 {
		t.Fatal("quota ignored", err)
	}
	tracker.UpdateFromGitHubHeaders(3, 100, time.Now().Add(time.Hour))
	if err := handle(ctx, job); err != nil {
		t.Fatal(err)
	}
	snap, err := st.ReadEvidence(ctx, cursor.Scope, evidence.Window{Start: cursor.Until.Add(-24 * time.Hour), End: cursor.Until, WorkflowID: 9})
	if err != nil || len(snap.Attempts) != 1 || snap.Attempts[0].Collection != evidence.Complete {
		t.Fatal(snap, err)
	}
	if err := handle(ctx, job); err != nil || calls.Load() != 4 {
		t.Fatal("repeated job fetch", calls.Load(), err)
	}
	c.Grants = historyGrant(2)
	if err := handle(ctx, job); err != nil || calls.Load() != 4 {
		t.Fatal("read after revocation")
	}
}
