package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/teams"
)

func TestScanReceiptPrecedesGitHubAndIsolatesWorkspaces(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.teams.Bind(ctx, a.ID, 42); err != nil {
		t.Fatal(err)
	}
	other, err := s.teams.Create(ctx, teams.Identity{ID: 7, Login: "alice"}, "Other")
	if err != nil {
		t.Fatal(err)
	}
	blocked := make(chan struct{})
	var once sync.Once
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(blocked) })
		<-r.Context().Done()
	}))
	defer upstream.Close()
	s.publicReader = ghapp.NewPublicReader(upstream.URL)
	var workers sync.WaitGroup
	workers.Go(func() { s.RunPublicScans(ctx) })
	defer func() { cancel(); workers.Wait() }()
	start := func(team string) string {
		r := httptest.NewRequest("POST", "http://example.com/api/v2/scans", strings.NewReader(`{"repo":"fastapi/fastapi"}`)).WithContext(ctx)
		for _, c := range cookies {
			if c.Name != teamCookie {
				r.AddCookie(c)
			}
		}
		r.AddCookie(&http.Cookie{Name: teamCookie, Value: team})
		r.Header.Set("Idempotency-Key", "shared-request-key")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 202 || ctx.Err() != nil {
			t.Fatal(w.Code, w.Body)
		}
		return w.Header().Get("Location")
	}
	first := start(a.ID)
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("worker never contacted GitHub")
	}
	second := start(other.ID)
	if first == second || callFixture(s, cookies, "GET", second, "").Code != 404 {
		t.Fatal("cross-workspace receipt")
	}
	status := callFixture(s, cookies, "GET", first, "")
	if status.Code != 200 || !strings.Contains(status.Body.String(), "validating") {
		t.Fatal(status.Code, status.Body)
	}
	if balance, err := s.teams.Balance(ctx, a.ID); err != nil || balance != 30 {
		t.Fatal(balance, err)
	}
}

func TestExpiredScanRequiresExplicitRevalidation(t *testing.T) {
	s, cookies, a := signedFixture(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"id":9,"private":false,"full_name":"a/b"}`)
	}))
	defer upstream.Close()
	s.publicReader = ghapp.NewPublicReader(upstream.URL)
	ctx := t.Context()
	if _, err := s.scans.Admit(ctx, scans.New(a.ID, 7, "a/b"), "request"); err != nil {
		t.Fatal(err)
	}
	scan, err := s.scans.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scan.State = scans.Partial
	scan.Workflows = []scans.Workflow{{Path: "private-canary"}}
	scan.RepositoryID = 8
	scan.Verified = time.Now().Add(-10 * time.Minute)
	if err := s.scans.Save(ctx, scan); err != nil {
		t.Fatal(err)
	}
	path := "/api/v2/scans/" + scan.ID
	status := callFixture(s, cookies, "GET", path, "")
	if calls.Load() != 0 || !strings.Contains(status.Body.String(), "verification_required") || strings.Contains(status.Body.String(), "private-canary") {
		t.Fatal(status.Body)
	}
	if result := callFixture(s, cookies, "POST", path+"/revalidate", ""); result.Code != 404 || calls.Load() != 1 {
		t.Fatal(result.Code, result.Body)
	}
	stored, err := s.scans.Get(ctx, a.ID, scan.ID)
	if err != nil || stored.State != scans.Failed || len(stored.Workflows) != 0 {
		t.Fatal("stale data retained", err)
	}
}
