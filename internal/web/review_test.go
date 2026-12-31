package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
)

const example = "name: CI\non: [push, pull_request]\njobs:\n  build:\n    runs-on: macos-latest\n    steps:\n      - run: npm ci\n"

func TestReviewAndRecheck(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer provider.Close()
	server, cookies, _ := signedFixture(t)
	server.cfg.OpenAIAPIKey = "test"
	server.cfg.OpenAIBaseURL = provider.URL
	var err error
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
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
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
	if _, err := NewServer(ServerConfig{GitHubClientID: "id", GitHubClientSecret: "secret"}); err == nil {
		t.Fatal("OAuth should require a session signing secret")
	}
	server, err := NewServer(ServerConfig{GitHubClientID: "id", GitHubClientSecret: "secret", SessionSecret: "test-secret", OpenAIAPIKey: "test"})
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

func TestDynamicAISettingsPersistenceAndMasking(t *testing.T) {
	server, cookies, _ := signedFixture(t)
	cfgPath := filepath.Join(t.TempDir(), ".trimci-app.json")
	server.cfg.AppConfigPath = cfgPath
	// Operator configures provider/key server-side; users only select the model.
	rawSecret := "fixture-dynamic-secret-key-987654"
	server.cfg.OpenAIAPIKey = rawSecret
	server.cfg.OpenAIBaseURL = "https://octopusx.ai/v1/chat/completions"
	server.cfg.OpenAIModel = "deepseek-v4.1-flash-1017"
	server.cfg.OpenAIMaxTokens = 5120
	server.cfg.OpenAIReasoningEffort = "low"

	var notifiedModel string
	server.cfg.OnAIConfigChange = func(c assist.Client) {
		notifiedModel = c.EffectiveModel()
	}

	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. GET returns only model selection state — never provider, base_url, or API key.
	getRec := call("GET", "/api/v1/settings/ai", "")
	if getRec.Code != http.StatusOK || strings.Contains(getRec.Body.String(), rawSecret) || strings.Contains(getRec.Body.String(), "octopusx") {
		t.Fatalf("GET leaked provider/secret or failed: %d %s", getRec.Code, getRec.Body.String())
	}
	var got aiModelSettingsResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil || !got.Configured || got.Model != "deepseek-v4.1-flash-1017" || got.ReasoningEffort != "low" {
		t.Fatalf("unexpected GET payload: %+v err=%v", got, err)
	}

	// 2. POST updates model dynamically using the operator's server-side provider & key.
	rotateRec := call("POST", "/api/v1/settings/ai", `{"model":"gpt-6-astra","reasoning_effort":"medium"}`)
	if rotateRec.Code != http.StatusOK || server.AssistClient().EffectiveModel() != "gpt-6-astra" || notifiedModel != "gpt-6-astra" {
		t.Fatalf("model rotation failed %d: %s", rotateRec.Code, rotateRec.Body.String())
	}
	if strings.Contains(rotateRec.Body.String(), rawSecret) || strings.Contains(rotateRec.Body.String(), "octopusx") {
		t.Fatalf("POST leaked provider/secret: %s", rotateRec.Body.String())
	}

	// 3. Persisted file reloads into a fresh server instance with normalized base_url and updated model.
	rawDisk, err := os.ReadFile(cfgPath)
	if err != nil || len(rawDisk) == 0 {
		t.Fatalf("expected persisted config file: %v", err)
	}
	reloaded, err := NewServer(ServerConfig{AppConfigPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.AssistClient().Enabled() || reloaded.AssistClient().EffectiveModel() != "gpt-6-astra" || reloaded.AssistClient().BaseURL != "https://octopusx.ai/v1" {
		t.Fatalf("reloaded server did not load dynamic AI config: %+v", reloaded.AssistClient())
	}
}

func TestRepoValidationChecksIndustryStandards(t *testing.T) {
	repo := domain.Repository{
		ID:            1,
		FullName:      "acme/app",
		DefaultBranch: "main",
		RootLockfiles: []string{"go.sum"},
	}
	files := []domain.WorkflowFile{{
		Path: ".github/workflows/ci.yml",
		RawYAML: []byte(`name: CI
on:
  pull_request:
    branches: [main]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: '1.24'
          cache: true
      - run: go test ./...
`),
	}}
	stacks, checks := evaluateRepoValidationChecks(t.Context(), repo, files)
	if len(stacks) != 1 || stacks[0] != "Go" {
		t.Fatalf("expected Go stack, got %v", stacks)
	}
	byID := map[string]validationCheck{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	if byID["automated_tests"].Status != "pass" || byID["dependency_cache"].Status != "pass" {
		t.Fatalf("expected tests & cache to pass: %+v", byID)
	}
	if byID["least_privilege_permissions"].Status != "missing" || byID["checkout_persist_credentials"].Status != "missing" || byID["sha_pinned_actions"].Status != "missing" || byID["go_race_detector"].Status != "missing" || byID["static_lint_vet"].Status != "missing" || byID["security_scanning"].Status != "missing" {
		t.Fatalf("expected missing industry checks to be reported: %+v", byID)
	}
}
