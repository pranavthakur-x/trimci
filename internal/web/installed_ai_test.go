package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
)

func TestInstalledPolicyAndDelivery(t *testing.T) {
	s, cookies, scope := pilotFixture(t)
	ctx := t.Context()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"probe\":\"context\",\"sample\":1}"}}]}`)
	}))
	defer provider.Close()
	s.cfg.Queue = queue.NewMemoryQueue()
	s.cfg.OpenAIAPIKey = "test"
	s.cfg.OpenAIBaseURL = provider.URL
	s.cfg.EvidenceCollector = &ghapp.AttemptCollector{Workspaces: s.cfg.EvidenceWorkspaces}
	now := time.Now().UTC().Add(-time.Hour)
	count := 1
	run := domain.WorkflowRun{RepoID: 99, WorkflowID: 9007199254740993, RunAttempt: 1, Status: "completed"}
	publish := func(id int64) string {
		run.ID = id
		a := evidence.Attempt{Key: evidence.Key{Run: id, Number: 1}, WorkflowID: run.WorkflowID, Created: now, Origin: evidence.Same, Event: "push", Status: "completed", Result: "success", Collection: evidence.Complete, Expected: &count, Pages: []evidence.Page{{Number: 1, Count: 1, Digest: "ok"}}, Jobs: []evidence.Job{{ID: id + 100, Status: "completed", Result: "success", Start: now, End: now.Add(time.Minute)}}}
		if err := s.activeStore().(store.EvidenceStore).PublishAttempt(ctx, scope, a); err != nil {
			t.Fatal(err)
		}
		w := callFixture(s, cookies, "GET", evidenceURL+pilotQuery, "")
		var report evidenceResponse
		if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.SnapshotID == "" {
			t.Fatal(err, w.Body)
		}
		return evidenceURL + "/ai" + pilotQuery + "&snapshot_id=" + report.SnapshotID
	}
	trigger := func() *queue.Job {
		if err := s.ScheduleInstalledAI(ctx, run); err != nil {
			t.Fatal(err)
		}
		job, ok, err := s.cfg.Queue.ClaimNext(ctx, time.Now().Add(time.Second))
		if err != nil || !ok {
			t.Fatal(err)
		}
		return job
	}
	path := publish(1)
	if err := s.ScheduleInstalledAI(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.cfg.Queue.ClaimNext(ctx, time.Now()); ok {
		t.Fatal("scheduled without consent")
	}
	if w := callFixture(s, cookies, "POST", path, `{"enable":true}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"selected":true`) {
		t.Fatal(w.Code, w.Body)
	}
	for range 2 {
		if err := s.RunInstalledAI(ctx, trigger()); err != nil {
			t.Fatal(err)
		}
	}
	if w := callFixture(s, cookies, "GET", path, ""); !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatal(w.Body)
	}
	path = publish(2)
	if err := s.RunInstalledAI(ctx, trigger()); err != nil {
		t.Fatal(err)
	}
	old := trigger()
	if w := callFixture(s, cookies, "POST", path, `{"enable":false}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if err := s.RunInstalledAI(ctx, old); err != nil {
		t.Fatal(err)
	}
	if balance, err := s.teams.Balance(ctx, scope.Workspace); err != nil || balance != 29 || calls.Load() != 1 {
		t.Fatal(balance, err, calls.Load())
	}
}
