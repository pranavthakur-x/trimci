package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/store"
)

func TestJobTimelinePagination(t *testing.T) {
	s, cookies, sc := pilotFixture(t)
	ctx := t.Context()
	start := time.Now().UTC().Add(-time.Hour)
	n := 101
	a := evidence.Attempt{Key: evidence.Key{Run: 9, Number: 1}, WorkflowID: 9007199254740993, Created: start, Origin: evidence.Same, Status: "completed", Result: "success", Collection: evidence.Complete, Expected: &n,
		Pages: []evidence.Page{{Number: 1, Count: 100, Next: 2, Digest: "first"}, {Number: 2, Count: 1, Digest: "last"}}}
	for i := 1; i <= n; i++ {
		a.Jobs = append(a.Jobs, evidence.Job{ID: int64(i), Status: "completed", Result: "success", Start: start, End: start.Add(time.Minute), Steps: []evidence.Step{{Number: 1, Role: "canary", Seconds: 13, Result: "success"}}})
	}
	if err := s.activeStore().(store.EvidenceStore).PublishAttempt(ctx, sc, a); err != nil {
		t.Fatal(err)
	}
	var report evidenceResponse
	w := callFixture(s, cookies, "GET", evidenceURL+pilotQuery, "")
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.Coverage.JobRows != 101 || report.Candidate != nil {
		t.Fatal(err, w.Body)
	}
	base := evidenceURL + "/jobs" + pilotQuery + "&snapshot_id=" + report.SnapshotID
	next := base
	seen := 0
	for i := 0; i < 3; i++ {
		w := callFixture(s, cookies, "GET", next, "")
		var page evidence.JobPage
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || strings.Contains(w.Body.String(), "canary") {
			t.Fatal(w.Code, w.Body)
		}
		for _, row := range page.Rows {
			seen++
			if row.Job != fmt.Sprint(seen) || len(row.Steps) != 1 || row.Steps[0].Seconds != 13 {
				t.Fatal(row)
			}
		}
		if page.Next == "" {
			break
		}
		next = base + "&cursor=" + page.Next
	}
	if seen != 101 {
		t.Fatal(seen)
	}
	if w := callFixture(s, cookies, "GET", base+"&cursor="+strings.Repeat("1", 64), ""); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestHistoricalNoteIsNotAppliedToCurrentRevision(t *testing.T) {
	s, cookies, sc := pilotFixture(t)
	ctx := t.Context()
	f := domain.WorkflowFile{RepoID: 99, ID: "wf", Path: ".github/workflows/ci.yml", ContentSHA: "changed", RawYAML: []byte("on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps: [{run: echo ok}]")}
	if err := s.activeStore().UpsertWorkflowFile(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.reviewUpdate(ctx, sc.Workspace, 99, func(rec *reviewRecord) error {
		rec.ID = "review"
		rec.InputVersion = "previous"
		rec.Report.Notes = []investigation.Note{{Title: "stale canary"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := callFixture(s, cookies, "GET", "/api/v1/investigation?repo_id=99", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "canary") || !strings.Contains(w.Body.String(), `"notes_historical":true`) {
		t.Fatal(w.Code, w.Body)
	}
	w = callFixture(s, cookies, "POST", "/api/v1/investigation/decision", `{"repo_id":99,"review_id":"review","note":0,"decision":"accept"}`)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestRuntimeCallVisibility(t *testing.T) {
	s, cookies, sc := pilotFixture(t)
	ctx := t.Context()
	if err := s.teams.Bind(ctx, sc.Workspace, 100); err != nil {
		t.Fatal(err)
	}
	if err := s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 100, InstallationID: 4, IsEnabled: true, FullName: "acme/shared"}); err != nil {
		t.Fatal(err)
	}
	path := ".github/workflows/shared.yml"
	if err := s.activeStore().UpsertWorkflowFile(ctx, domain.WorkflowFile{RepoID: 100, ID: "shared", Path: path}); err != nil {
		t.Fatal(err)
	}
	ref := evidence.RuntimeCall{Target: evidence.Digest("acme/shared/" + path), Commit: strings.Repeat("a", 40)}
	n := 0
	a := evidence.Attempt{Key: evidence.Key{Run: 41, Number: 1}, WorkflowID: 9007199254740993, Created: time.Now().UTC().Add(-time.Hour), Origin: evidence.Same, Status: "completed", Result: "success", Collection: evidence.Complete, Expected: &n, Pages: []evidence.Page{{Number: 1, Digest: "page"}}, References: []evidence.RuntimeCall{ref, ref}}
	if err := s.activeStore().(store.EvidenceStore).PublishAttempt(ctx, sc, a); err != nil {
		t.Fatal(err)
	}
	read := func() []observedCall {
		w := callFixture(s, cookies, "GET", evidenceURL+pilotQuery, "")
		var report evidenceResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return report.Calls
	}
	if got := read(); len(got) != 1 || got[0].Attempts != 1 || got[0].Commit != ref.Commit {
		t.Fatal(got)
	}
	if err := s.teams.Unbind(ctx, sc.Workspace, 100); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 0 {
		t.Fatal("revoked target disclosed", got)
	}
}
