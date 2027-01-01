package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
)

func TestPublicAdmission(t *testing.T) {
	s, cookies, a := signedFixture(t)
	start := func(input string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://example.com/api/v2/scans", strings.NewReader(input))
		r.Header.Set("Idempotency-Key", "public-fastapi-case")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := start(`{"repo":"fastapi/fastapi"}`)
	if w.Code != 202 || w.Header().Get("Location") == "" {
		t.Fatal(w.Code, w.Body)
	}
	retry := start(`{"repo":"https://github.com/FastAPI/FastAPI"}`)
	if w.Header().Get("Location") != retry.Header().Get("Location") {
		t.Fatal("replay")
	}
	for _, invalid := range []string{`{"repo":"a/b","repo":"fastapi/fastapi"}`, `{"repo":"a/b"}{}`, `{"repo":null}`, `{"repo":"a/."}`, `{"repo":"fastapi/fastapi","source":null}`} {
		if start(invalid).Code != 400 {
			t.Fatal("accepted malformed request", invalid)
		}
	}
	if start(`{"repo":"cli/cli"}`).Code != 409 {
		t.Fatal("conflicting key")
	}
	if start(`{"repo":"owner/repo","workspace":"oops"}`).Code != 400 {
		t.Fatal("unexpected field")
	}
	if err := s.teams.Bind(t.Context(), a.ID, 42); err != nil {
		t.Fatal(err)
	}
	if w := callFixture(s, cookies, "POST", w.Header().Get("Location")+"/cancel", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "cancelled") {
		t.Fatal(w.Code, w.Body)
	}
	if balance, _ := s.teams.Balance(t.Context(), a.ID); balance != 30 {
		t.Fatal("scan charged")
	}
}

func TestScanAI(t *testing.T) {
	for _, answer := range []string{`{"probe":"context","sample":1}`, `{"probe":"steps","sample":1}`, `{"probe":"context","sample":2}`, `{"probe":"context","sample":1,"sample":1}`, `{"probe":"context","sample":1,"patch":"test"}`} {
		t.Run(answer, func(t *testing.T) {
			s, cookies, a := signedFixture(t)
			ctx := t.Context()
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				data, _ := io.ReadAll(r.Body)
				if strings.Contains(string(data), "canary") {
					t.Error("leaked source")
				}
				out, _ := json.Marshal(answer)
				fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, out)
			}))
			defer provider.Close()
			s.cfg.OpenAIAPIKey = "fixture"
			s.cfg.OpenAIBaseURL = provider.URL
			_, err := s.scans.Admit(ctx, scans.New(a.ID, 7, "canary/example"), "key")
			if err != nil {
				t.Fatal(err)
			}
			scan, err := s.scans.Claim(ctx)
			if err != nil {
				t.Fatal(err)
			}
			seconds := int64(23)
			scan.Workflows = []scans.Workflow{{Path: "canary", Reports: map[evidence.Goal]evidence.Report{evidence.Compute: {}}, Jobs: []evidence.JobRow{{Role: "canary", Seconds: &seconds, Class: evidence.Observed}}}}
			scan.Verified = time.Now()
			scan.RepositoryID = 42
			scan.State = scans.Partial
			if err = s.scans.Save(ctx, scan); err != nil {
				t.Fatal(err)
			}
			url := "/api/v2/scans/" + scan.ID + "/workflows/0/compute/ai"
			callFixture(s, cookies, "GET", url, "")
			if calls.Load() != 0 {
				t.Fatal("GET invoked model")
			}
			want, status := int64(30), "failed"
			if answer == `{"probe":"context","sample":1}` {
				want, status = 29, "completed"
			}
			for range 2 {
				w := callFixture(s, cookies, "POST", url, "")
				if w.Code != 200 || !strings.Contains(w.Body.String(), status) {
					t.Fatal(w.Code, w.Body)
				}
			}
			balance, _ := s.teams.Balance(ctx, a.ID)
			if balance != want || calls.Load() != 1 {
				t.Fatal("unexpected billing or duplicate request", balance, calls.Load())
			}
		})
	}
}
