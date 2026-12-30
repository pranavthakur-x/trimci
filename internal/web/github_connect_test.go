package web_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/web"
)

type multiRepoFakeGateway struct {
	repos map[string]domain.Repository
	wfs   map[string][]domain.WorkflowFile
}

func (m *multiRepoFakeGateway) FetchRepositorySnapshot(_ context.Context, instID int64, owner, repo string) (domain.Repository, []domain.WorkflowFile, error) {
	key := strings.ToLower(owner + "/" + repo)
	rp, ok := m.repos[key]
	if !ok {
		rp = domain.Repository{
			ID:             999,
			InstallationID: instID,
			FullName:       owner + "/" + repo,
			DefaultBranch:  "main",
			IsPrivate:      true,
			IsEnabled:      true,
			Config:         domain.DefaultRepoConfig(),
		}
	}
	rp.InstallationID = instID
	return rp, m.wfs[key], nil
}

func (m *multiRepoFakeGateway) FetchRecentTelemetry(_ context.Context, _ int64, repo domain.Repository, _ int) ([]domain.WorkflowRun, []domain.WorkflowJob, []domain.CacheEvent, domain.CacheSnapshot, map[string]bool, error) {
	return nil, nil, nil, domain.CacheSnapshot{RepoID: repo.ID}, map[string]bool{}, nil
}

func (m *multiRepoFakeGateway) OpenSignedDraftPR(_ context.Context, _ int64, _ domain.Repository, _, _ string, _ []byte, _, _, _ string) (ghapp.CreatedPR, error) {
	return ghapp.CreatedPR{}, nil
}
func (m *multiRepoFakeGateway) UpdatePRBody(_ context.Context, _ int64, _, _ string, _ int, _ string) error {
	return nil
}
func (m *multiRepoFakeGateway) PromoteDraftPRReady(_ context.Context, _ int64, _, _ string, _ int) error {
	return nil
}
func (m *multiRepoFakeGateway) ClosePRWithComment(_ context.Context, _ int64, _, _ string, _ int, _ string) error {
	return nil
}
func (m *multiRepoFakeGateway) RerunSingleWorkflow(_ context.Context, _ int64, _, _ string, _ int64) error {
	return nil
}
func (m *multiRepoFakeGateway) UpsertControlCenterIssue(_ context.Context, _ int64, _, _ string, _ int, _, _ string) (int, error) {
	return 1, nil
}
func (m *multiRepoFakeGateway) DeleteCacheEntry(_ context.Context, _ int64, _, _ string, _ int64) error {
	return nil
}
func (m *multiRepoFakeGateway) CreatePRComment(_ context.Context, _ int64, _, _ string, _ int, _ string) error {
	return nil
}
func (m *multiRepoFakeGateway) ListPullRequestFiles(_ context.Context, _ int64, _, _ string, _ int) ([]string, error) {
	return nil, nil
}
func (m *multiRepoFakeGateway) FetchFileAtRef(_ context.Context, _ int64, _, _, _, _ string) ([]byte, error) {
	return nil, nil
}

func generateTestRSAPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	block := &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}
	return string(pem.EncodeToMemory(block))
}

func cookieByName(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestZeroSecretManifestInstallOAuthAndRepositoryChecklistFlow(t *testing.T) {
	t.Parallel()

	testPEM := generateTestRSAPEM(t)

	// Fake GitHub Web + REST API server covering manifest conversion, OAuth exchange, user identity, and installation repos.
	fakeGitHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/app-manifests/temp_manifest_code/conversions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":             4242,
				"slug":           "trimci-local",
				"name":           "TrimCI-local",
				"html_url":       "https://github.com/apps/trimci-local",
				"client_id":      "Iv23litestclient",
				"client_secret":  "ghs_manifest_client_secret",
				"webhook_secret": "whsec_manifest_secret",
				"pem":            testPEM,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/login/oauth/access_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "ghu_user_oauth_token_123",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			if r.Header.Get("Authorization") != "Bearer ghu_user_oauth_token_123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"login":      "pranav",
				"avatar_url": "https://avatars.githubusercontent.com/u/1?v=4",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/user/installations":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 2,
				"installations": []map[string]any{
					{
						"id":      701,
						"account": map[string]any{"id": 11, "login": "pranav", "type": "User"},
					},
					{
						"id":      702,
						"account": map[string]any{"id": 22, "login": "pranav-labs", "type": "Organization"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/user/installations/701/repositories":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 2,
				"repositories": []map[string]any{
					{"id": 8001, "full_name": "pranav/api-core", "default_branch": "main", "private": true},
					{"id": 8002, "full_name": "pranav/docs-site", "default_branch": "main", "private": false},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/user/installations/702/repositories":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 1,
				"repositories": []map[string]any{
					{"id": 8003, "full_name": "pranav-labs/ml-worker", "default_branch": "main", "private": true},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/user/memberships/orgs":
			// GitHub App user tokens without org members permission return 403; must be handled gracefully!
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeGitHub.Close()

	fakeGW := &multiRepoFakeGateway{
		repos: map[string]domain.Repository{
			"pranav/api-core": {
				ID: 8001, FullName: "pranav/api-core", DefaultBranch: "main", IsPrivate: true, IsEnabled: true,
				Config: domain.DefaultRepoConfig(),
			},
			"pranav-labs/ml-worker": {
				ID: 8003, FullName: "pranav-labs/ml-worker", DefaultBranch: "main", IsPrivate: true, IsEnabled: true,
				Config: domain.DefaultRepoConfig(),
			},
		},
		wfs: map[string][]domain.WorkflowFile{
			"pranav/api-core": {{
				ID:   "wf_api",
				Path: ".github/workflows/ci.yml",
				RawYAML: []byte(`name: API CI
on: [push, pull_request]
jobs:
  build:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - run: go test ./...
`),
			}},
			"pranav-labs/ml-worker": {{
				ID:   "wf_ml",
				Path: ".github/workflows/train.yml",
				RawYAML: []byte(`name: Worker CI
on: [push, pull_request]
jobs:
  test:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - run: pytest
`),
			}},
		},
	}

	tmpDir := t.TempDir()
	appCfgFile := filepath.Join(tmpDir, ".trimci-app.json")
	st := store.NewMemoryStore()
	mq := queue.NewMemoryQueue()

	srv, err := web.NewServer(web.ServerConfig{
		AppConfigPath:    appCfgFile,
		GitHubAPIBaseURL: fakeGitHub.URL,
		GitHubWebBaseURL: fakeGitHub.URL,
		Store:            st,
		Queue:            mq,
		GitHub:           fakeGW,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	// 1. Hostile CSRF check on POST /api/v1/github/manifest
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/v1/github/manifest", nil)
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-site manifest POST, got %d", csrfRec.Code)
	}

	// 2. Request 1-click GitHub App manifest via Next.js proxy headers (X-Forwarded-Host: localhost:3000)
	manReq := httptest.NewRequest(http.MethodPost, "/api/v1/github/manifest", strings.NewReader(`{}`))
	manReq.Header.Set("X-Forwarded-Host", "localhost:3000")
	manReq.Header.Set("X-Forwarded-Proto", "http")
	manRec := httptest.NewRecorder()
	h.ServeHTTP(manRec, manReq)
	if manRec.Code != http.StatusOK {
		t.Fatalf("expected 200 manifest response, got %d: %s", manRec.Code, manRec.Body.String())
	}
	manifestStateCookie := cookieByName(manRec.Result().Cookies(), "trimci_manifest_state")
	if manifestStateCookie == nil || manifestStateCookie.Value == "" {
		t.Fatalf("expected trimci_manifest_state cookie set")
	}

	var manResp struct {
		AlreadyConfigured bool   `json:"already_configured"`
		ActionURL         string `json:"action_url"`
		Manifest          string `json:"manifest"`
	}
	if err := json.Unmarshal(manRec.Body.Bytes(), &manResp); err != nil {
		t.Fatalf("unmarshal manifest response: %v", err)
	}
	if manResp.AlreadyConfigured || !strings.Contains(manResp.ActionURL, "/settings/apps/new?state="+manifestStateCookie.Value) {
		t.Fatalf("unexpected manifest action URL: %+v", manResp)
	}

	var parsedManifest map[string]any
	if err := json.Unmarshal([]byte(manResp.Manifest), &parsedManifest); err != nil {
		t.Fatalf("unmarshal inner manifest JSON: %v", err)
	}
	if parsedManifest["redirect_url"] != "http://localhost:3000/auth/github/manifest-callback" {
		t.Fatalf("expected proxy-aware localhost:3000 redirect_url, got %v", parsedManifest["redirect_url"])
	}
	if _, hasSetupURL := parsedManifest["setup_url"]; hasSetupURL {
		t.Fatalf("setup_url must be omitted when request_oauth_on_install is true")
	}
	hooks, _ := parsedManifest["hook_attributes"].(map[string]any)
	if hooks["active"] != false || strings.Contains(hooks["url"].(string), "localhost") {
		t.Fatalf("localhost manifest must disable active webhook and avoid localhost webhook URL: %+v", hooks)
	}

	// 3. Forged state on manifest callback must be rejected without writing .trimci-app.json
	forgedCb := httptest.NewRequest(http.MethodGet, "/auth/github/manifest-callback?code=temp_manifest_code&state=wrong", nil)
	forgedCb.AddCookie(manifestStateCookie)
	forgedRec := httptest.NewRecorder()
	h.ServeHTTP(forgedRec, forgedCb)
	if _, statErr := os.Stat(appCfgFile); !os.IsNotExist(statErr) {
		t.Fatalf("forged manifest callback must not write app config file")
	}

	// 4. Valid manifest callback saves .trimci-app.json (0600), hot-enables OAuth, and redirects to GitHub App install!
	validCb := httptest.NewRequest(http.MethodGet, "/auth/github/manifest-callback?code=temp_manifest_code&state="+url.QueryEscape(manifestStateCookie.Value), nil)
	validCb.AddCookie(manifestStateCookie)
	validRec := httptest.NewRecorder()
	h.ServeHTTP(validRec, validCb)
	if validRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect to GitHub App installation, got %d", validRec.Code)
	}
	installLoc := validRec.Header().Get("Location")
	oauthCookie := cookieByName(validRec.Result().Cookies(), "trimci_oauth_state")
	if oauthCookie == nil || !strings.Contains(installLoc, "/apps/trimci-local/installations/new?state="+oauthCookie.Value) {
		t.Fatalf("expected redirect to /apps/trimci-local/installations/new with state, got %s", installLoc)
	}
	info, statErr := os.Stat(appCfgFile)
	if statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected .trimci-app.json saved with 0600 permissions, err=%v mode=%v", statErr, info)
	}

	// 5. GitHub redirects back from install+OAuth (`request_oauth_on_install: true`) -> creates session & opens repo picker!
	oauthCb := httptest.NewRequest(http.MethodGet, "/auth/github/callback?code=oauth_code_1&installation_id=701&setup_action=install&state="+url.QueryEscape(oauthCookie.Value), nil)
	oauthCb.AddCookie(oauthCookie)
	for _, c := range validRec.Result().Cookies() {
		if c.Name == "trimci_oauth_intent" {
			oauthCb.AddCookie(c)
		}
	}
	oauthRec := httptest.NewRecorder()
	h.ServeHTTP(oauthRec, oauthCb)
	if oauthRec.Code != http.StatusFound || oauthRec.Header().Get("Location") != "/app?select_repos=1" {
		t.Fatalf("expected redirect to /app?select_repos=1, got %d loc=%s body=%s", oauthRec.Code, oauthRec.Header().Get("Location"), oauthRec.Body.String())
	}
	sessCookie := cookieByName(oauthRec.Result().Cookies(), "trimci_session")
	if sessCookie == nil || sessCookie.Value == "" {
		t.Fatalf("expected signed trimci_session cookie")
	}

	// 6. List available GitHub repositories across BOTH personal (pranav) and org (pranav-labs) installations!
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/github/repositories", nil)
	listReq.AddCookie(sessCookie)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/v1/github/repositories, got %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Connected    bool `json:"connected"`
		Repositories []struct {
			ID             int64  `json:"id"`
			InstallationID int64  `json:"installation_id"`
			FullName       string `json:"full_name"`
			Checked        bool   `json:"checked"`
		} `json:"repositories"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal repositories list: %v", err)
	}
	if !listResp.Connected || len(listResp.Repositories) != 3 {
		t.Fatalf("expected 3 repositories across personal + org installations, got %+v", listResp)
	}

	// 7. Hostile ownership check: user cannot select a repository in an org they don't manage!
	forbidBody, _ := json.Marshal(map[string]any{
		"selected": []map[string]any{
			{"id": 9999, "installation_id": 701, "full_name": "foreign-org/secret-repo", "is_private": true},
		},
	})
	forbidReq := httptest.NewRequest(http.MethodPost, "/api/v1/github/repositories/selection", bytes.NewReader(forbidBody))
	forbidReq.AddCookie(sessCookie)
	forbidRec := httptest.NewRecorder()
	h.ServeHTTP(forbidRec, forbidReq)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 selecting foreign org repository, got %d: %s", forbidRec.Code, forbidRec.Body.String())
	}

	// 8. Check TWO PRIVATE repositories (`pranav/api-core` and `pranav-labs/ml-worker`) -> audited immediately!
	selBody, _ := json.Marshal(map[string]any{
		"selected": []map[string]any{
			{"id": 8001, "installation_id": 701, "full_name": "pranav/api-core", "default_branch": "main", "is_private": true},
			{"id": 8003, "installation_id": 702, "full_name": "pranav-labs/ml-worker", "default_branch": "main", "is_private": true},
		},
	})
	selReq := httptest.NewRequest(http.MethodPost, "/api/v1/github/repositories/selection", bytes.NewReader(selBody))
	selReq.AddCookie(sessCookie)
	selRec := httptest.NewRecorder()
	h.ServeHTTP(selRec, selReq)
	if selRec.Code != http.StatusOK {
		t.Fatalf("expected 200 selecting 2 private repos, got %d: %s", selRec.Code, selRec.Body.String())
	}
	var dashAfterSelect struct {
		RepoCount int              `json:"repo_count"`
		Findings  []domain.Finding `json:"findings"`
	}
	_ = json.Unmarshal(selRec.Body.Bytes(), &dashAfterSelect)
	if dashAfterSelect.RepoCount != 2 || len(dashAfterSelect.Findings) < 2 {
		t.Fatalf("expected 2 checked private repos with audited findings, got repos=%d findings=%d", dashAfterSelect.RepoCount, len(dashAfterSelect.Findings))
	}

	// 9. Uncheck `pranav-labs/ml-worker` -> only `pranav/api-core` remains active in workspace!
	unselBody, _ := json.Marshal(map[string]any{
		"selected": []map[string]any{
			{"id": 8001, "installation_id": 701, "full_name": "pranav/api-core", "default_branch": "main", "is_private": true},
		},
	})
	unselReq := httptest.NewRequest(http.MethodPost, "/api/v1/github/repositories/selection", bytes.NewReader(unselBody))
	unselReq.AddCookie(sessCookie)
	unselRec := httptest.NewRecorder()
	h.ServeHTTP(unselRec, unselReq)
	if unselRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating repo selection, got %d", unselRec.Code)
	}
	var dashAfterUnselect struct {
		RepoCount int `json:"repo_count"`
	}
	_ = json.Unmarshal(unselRec.Body.Bytes(), &dashAfterUnselect)
	if dashAfterUnselect.RepoCount != 1 {
		t.Fatalf("expected 1 active repo after unchecking second repo, got %d", dashAfterUnselect.RepoCount)
	}

	// 10. Server restart simulation: new Server instance loads `.trimci-app.json`, accepts existing session cookie, and restores checked repos!
	restartedStore := store.NewMemoryStore()
	restartedQueue := queue.NewMemoryQueue()
	srvRestarted, rErr := web.NewServer(web.ServerConfig{
		AppConfigPath:    appCfgFile,
		GitHubAPIBaseURL: fakeGitHub.URL,
		GitHubWebBaseURL: fakeGitHub.URL,
		Store:            restartedStore,
		Queue:            restartedQueue,
		GitHub:           fakeGW,
	})
	if rErr != nil {
		t.Fatalf("NewServer after restart: %v", rErr)
	}
	srvRestarted.RestoreSelectedRepositories(context.Background())

	sessCheckReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	sessCheckReq.AddCookie(sessCookie)
	sessCheckRec := httptest.NewRecorder()
	srvRestarted.Handler().ServeHTTP(sessCheckRec, sessCheckReq)
	var sessPayload struct {
		OAuthRequired bool   `json:"oauth_required"`
		SignedIn      bool   `json:"signed_in"`
		Login         string `json:"login"`
	}
	_ = json.Unmarshal(sessCheckRec.Body.Bytes(), &sessPayload)
	if !sessPayload.OAuthRequired || !sessPayload.SignedIn || sessPayload.Login != "pranav" {
		t.Fatalf("expected persisted session & OAuth state across server restart, got %+v", sessPayload)
	}

	dashRestartReq := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil)
	dashRestartReq.AddCookie(sessCookie)
	dashRestartRec := httptest.NewRecorder()
	srvRestarted.Handler().ServeHTTP(dashRestartRec, dashRestartReq)
	var dashRestart struct {
		RepoCount int `json:"repo_count"`
	}
	_ = json.Unmarshal(dashRestartRec.Body.Bytes(), &dashRestart)
	if dashRestart.RepoCount != 1 {
		t.Fatalf("expected checked repo restored on startup, got %d", dashRestart.RepoCount)
	}
}
