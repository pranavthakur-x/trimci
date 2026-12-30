package web_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/web"
)

const example = "name: CI\non: [push, pull_request]\njobs:\n  build:\n    runs-on: macos-latest\n    steps:\n      - run: npm ci\n"

func TestReviewAndRecheck(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer provider.Close()
	server, err := web.NewServer(web.ServerConfig{OpenAIAPIKey: "test", OpenAIBaseURL: provider.URL, PublicBurst: 50})
	if err != nil {
		t.Fatal(err)
	}
	type report struct {
		Projection firewall.Projection
		Patches    map[string]string
		Findings   []domain.Finding
		AINotice   string `json:"ai_notice"`
	}
	review := func(yaml string, ai, public bool) report {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"yaml": yaml, "monthly_runs": 500, "minutes_per_job": 4, "ai_review": ai, "include_patches": true, "public": public})
		req := httptest.NewRequest("POST", "/api/v1/analyze-yaml", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		var result report
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response %d: %.250s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "ghp_1234567890") {
			t.Fatal("raw token in response")
		}
		return result
	}
	initial := review(example, false, false)
	if initial.Projection.MonthlyUSD != 124 || calls.Load() != 0 {
		t.Fatalf("estimate %v, provider calls %d", initial.Projection, calls.Load())
	}
	var patch string
	for _, f := range initial.Findings {
		if f.RuleID == domain.RuleMacOSWindowsOverkill {
			if f.EstMonthlySavingsUSD != 112 {
				t.Fatalf("wrong scenario price %f", f.EstMonthlySavingsUSD)
			}
			patch = initial.Patches[f.ID]
		} else if f.EstMonthlySavingsUSD != 0 || f.EstPRLatencySavedSec != 0 || f.Evidence.SampledRunsCount != 0 {
			t.Errorf("invented evidence for %v", f.RuleID)
		}
	}
	if !strings.Contains(patch, "ubuntu-latest") {
		t.Fatal("missing verified runner patch")
	}
	if got := review(patch, false, false); got.Projection.MonthlyUSD != 12 {
		t.Fatalf("wrong revised estimate %+v", got.Projection)
	}
	if got := review(example, false, true); got.Projection.MonthlyUSD != 0 {
		t.Fatal("charged for public standard macOS runner")
	}
	secret := review(strings.Replace(example, "npm ci", "echo ghp_1234567890abcdefghijklmnopqrstuvwx", 1), true, false)
	if len(secret.Patches) > 0 || !strings.Contains(secret.AINotice, "skipped") || calls.Load() != 0 {
		t.Fatal("expected a local-only scan of a secret")
	}
	for _, f := range secret.Findings {
		if f.UnifiedDiffPreview != "" {
			t.Fatal("exposed a patch containing secrets")
		}
	}
	offline := review(example, true, false)
	if calls.Load() != 1 || len(offline.Findings) == 0 || !strings.Contains(offline.AINotice, "unavailable") {
		t.Fatal("model failure must preserve deterministic review")
	}
}

func TestRequireCredentialsForHostedReviews(t *testing.T) {
	if _, err := web.NewServer(web.ServerConfig{GitHubClientID: "id", GitHubClientSecret: "secret"}); err == nil {
		t.Fatal("OAuth should require a session signing secret")
	}
	server, err := web.NewServer(web.ServerConfig{GitHubClientID: "id", GitHubClientSecret: "secret", SessionSecret: "test-secret", OpenAIAPIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, crossSite := range []bool{false, true} {
		req := httptest.NewRequest("POST", "/api/v1/analyze-yaml", strings.NewReader(`{"ai_review":true}`))
		want := 401
		if crossSite {
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			want = 403
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("wanted %d, got %d", want, rec.Code)
		}
	}
}
