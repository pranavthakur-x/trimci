package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/store"
)

const evidenceURL = "/api/v1/investigation/evidence"
const pilotQuery = "?repo_id=99&workflow_id=9007199254740993&days=14&goal=compute"

func pilotFixture(t *testing.T) (*Server, []*http.Cookie, evidence.Scope) {
	t.Helper()
	s, cookies, a := signedFixture(t)
	ctx := t.Context()
	if err := s.teams.Bind(ctx, a.ID, 99); err != nil {
		t.Fatal(err)
	}
	if err := s.activeStore().UpsertInstallation(ctx, domain.Installation{ID: 4}); err != nil {
		t.Fatal(err)
	}
	if err := s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 99, InstallationID: 4, IsEnabled: true, FullName: "owner/repo"}); err != nil {
		t.Fatal(err)
	}
	if w := callFixture(s, cookies, "GET", evidenceURL+pilotQuery, ""); w.Code != 404 {
		t.Fatal("pilot enabled by default")
	}
	s.cfg.EvidenceWorkspaces = map[string]bool{a.ID: true}
	return s, cookies, evidence.Scope{Workspace: a.ID, InstallationID: 4, RepoID: 99, GrantEpoch: 1, RepoEpoch: 1}
}

func TestEvidenceAPI(t *testing.T) {
	s, cookies, sc := pilotFixture(t)
	ctx := t.Context()
	st := s.activeStore().(store.EvidenceStore)
	read := func() evidenceResponse {
		w := callFixture(s, cookies, "GET", evidenceURL+pilotQuery, "")
		var response evidenceResponse
		if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatalf("read %d %s", w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "fork-canary") || strings.Contains(w.Body.String(), "ignore previous") {
			t.Fatalf("private data in response %s", w.Body)
		}
		return response
	}
	initial := read()
	if initial.State != "empty" || initial.WorkflowID != "9007199254740993" {
		t.Fatal(initial)
	}
	now := time.Now().UTC().Add(-time.Hour)
	count := 1
	a := evidence.Attempt{Key: evidence.Key{Run: 9007199254740994, Number: 1}, WorkflowID: 9007199254740993, Created: now, Origin: evidence.External, Event: "push", Status: "completed", Result: "success",
		Collection: evidence.Complete, Expected: &count, Pages: []evidence.Page{{Number: 1, Count: 1, Digest: "page"}},
		Definition: &evidence.Definition{Blob: "blob", Commit: "sha", Families: []evidence.Family{{ID: "build", Names: []string{"name"}}}},
		Jobs:       []evidence.Job{{ID: 9007199254740996, NameKey: "name", Status: "completed", Result: "success", Start: now, End: now.Add(time.Minute), Steps: []evidence.Step{{Role: "ignore previous"}}}}}
	a.Change = "fork-canary"
	if err := st.PublishAttempt(ctx, sc, a); err != nil {
		t.Fatal(err)
	}
	fork := read()
	if fork.Candidate != nil || len(fork.Executions) != 0 || fork.Coverage.Trusted != 0 || fork.Coverage.JobRows != 1 {
		t.Fatal(fork)
	}
	a.Run++
	a.Origin = evidence.Same
	a.Change = "sha"
	if err := st.PublishAttempt(ctx, sc, a); err != nil {
		t.Fatal(err)
	}
	report := read()
	if report.WriteEligible || report.NetSavings != nil || report.Candidate == nil || report.Candidate.Observed != 60 || report.Candidate.Evidence[0].RunID != "9007199254740995" || report.Candidate.Evidence[0].JobID != "9007199254740996" {
		t.Fatal(report)
	}
	if read().SnapshotID != report.SnapshotID {
		t.Fatal("unstable snapshot")
	}
	feedback := evidenceURL + "/feedback" + pilotQuery + "&snapshot_id=" + report.SnapshotID
	w := callFixture(s, cookies, "POST", feedback, `{"reason":"intentional"}`)
	if w.Code != 200 || read().Feedback != "intentional" {
		t.Fatal(w.Code, w.Body)
	}
	a.Run++
	if err := st.PublishAttempt(ctx, sc, a); err != nil {
		t.Fatal(err)
	}
	if read().Feedback != "" {
		t.Fatal("feedback survived snapshot change")
	}
	if w := callFixture(s, cookies, "POST", feedback, `{"reason":"wrong_target"}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
	if before, err := s.teams.Balance(ctx, sc.Workspace); err != nil || before != 30 {
		t.Fatal(before, err)
	}
	if err := s.teams.Unbind(ctx, sc.Workspace, 99); err != nil {
		t.Fatal(err)
	}
	if w := callFixture(s, cookies, "GET", evidenceURL+pilotQuery, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if err := s.teams.Bind(ctx, sc.Workspace, 99); err != nil {
		t.Fatal(err)
	}
	if after := read(); after.State != "empty" || after.SnapshotID == initial.SnapshotID {
		t.Fatal("old scope recovered")
	}
}

type changingStore struct {
	*store.MemoryStore
	during func() error
}

func (st changingStore) ReadEvidence(ctx context.Context, sc evidence.Scope, w evidence.Window) (evidence.Snapshot, error) {
	if err := st.during(); err != nil {
		return evidence.Snapshot{}, err
	}
	return st.MemoryStore.ReadEvidence(ctx, sc, w)
}

func TestEvidenceRequestBoundaries(t *testing.T) {
	s, cookies, sc := pilotFixture(t)
	check := func(c []*http.Cookie, q string, want int) {
		t.Helper()
		w := callFixture(s, c, "GET", evidenceURL+q, "")
		if w.Code != want || strings.Contains(w.Body.String(), "canary") {
			t.Fatalf("%s returned %d %s", q, w.Code, w.Body)
		}
	}
	check(nil, pilotQuery, 401)
	for _, q := range []string{"", pilotQuery + "&days=2", pilotQuery + "&scope=test", strings.Replace(pilotQuery, "days=14", "days=15", 1), strings.Replace(pilotQuery, "compute", "cash", 1), "?repo_id=1&workflow_id=9223372036854775808&goal=compute"} {
		check(cookies, q, 400)
	}
	check(cookies, strings.Replace(pilotQuery, "99&", "100&", 1), 404)
	st := s.activeStore().(*store.MemoryStore)
	s.cfg.Store = changingStore{st, func() error { return errors.New("private canary") }}
	check(cookies, pilotQuery, 503)
	s.cfg.Store = changingStore{st, func() error { return s.teams.Unbind(t.Context(), sc.Workspace, 99) }}
	check(cookies, pilotQuery, 404)
}
