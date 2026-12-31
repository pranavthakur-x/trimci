package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/queue"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRepositorySelectionRequiresFreshGitHubAccess(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/repos" {
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": 42, "full_name": "alice/allowed", "default_branch": "main"}})
			return
		}
		http.NotFound(w, r)
	}))
	defer github.Close()
	s, cookies, _ := signedFixture(t)
	s.cfg.GitHubAPIBaseURL = github.URL
	w := callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", `{"selected":[{"id":99,"full_name":"alice/forged"}]}`)
	if w.Code != 403 {
		t.Fatalf("forged repo: %d %s", w.Code, w.Body.String())
	}
	w = callFixture(s, cookies, "GET", "/api/v1/github/repositories", "")
	if w.Code != 200 {
		t.Fatalf("picker: %d %s", w.Code, w.Body.String())
	}
}

func TestOAuthStoresStableIdentityAndVerifiedEmails(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			_, _ = w.Write([]byte(`{"access_token":"token"}`))
		case "/user":
			_, _ = w.Write([]byte(`{"id":123,"login":"alice"}`))
		case "/user/installations":
			_, _ = w.Write([]byte(`{"installations":[]}`))
		case "/user/memberships/orgs":
			_, _ = w.Write([]byte(`[]`))
		case "/user/emails":
			_, _ = w.Write([]byte(`[{"email":"good@example.com","verified":true},{"email":"bad@example.com","verified":false}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer github.Close()
	s, e := NewServer(ServerConfig{GitHubClientID: "id", GitHubClientSecret: "secret", SessionSecret: "session", GitHubWebBaseURL: github.URL, GitHubAPIBaseURL: github.URL})
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "http://example.com/auth/github/callback?state=state&code=code", nil)
	r.AddCookie(&http.Cookie{Name: oauthStateCookie, Value: "state"})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 302 {
		t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	if location := w.Header().Get("Location"); location != "/app" {
		t.Fatalf("ordinary callback redirected to %q", location)
	}
	var c *http.Cookie
	for _, item := range w.Result().Cookies() {
		if item.Name == sessionCookie {
			c = item
		}
	}
	if c == nil {
		t.Fatal("no session cookie")
	}
	next := httptest.NewRequest("GET", "http://example.com/", nil)
	next.AddCookie(c)
	user, ok := s.currentUser(next)
	if !ok || user.GitHubID != 123 || len(user.Emails) != 1 || user.Emails[0] != "good@example.com" {
		t.Fatalf("identity: %+v %v", user, ok)
	}
}

func TestRepositorySelectionQueuesOnce(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			_, _ = w.Write([]byte(`{"installations":[{"id":88,"account":{"id":10,"login":"alice"}}]}`))
		case "/app/installations/88/access_tokens":
			_, _ = w.Write([]byte(`{"token":"installation-test-token","expires_at":"2099-01-01T00:00:00Z"}`))
		case "/user/installations/88/repositories":
			_, _ = w.Write([]byte(`{"total_count":1,"repositories":[{"id":42,"full_name":"alice/allowed","default_branch":"main"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer github.Close()
	s, cookies, a := signedFixture(t)
	s.cfg.GitHubAPIBaseURL = github.URL
	s.authState.clientID = "Iv-fixture"
	s.cfg.GitHub = ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{AppID: 88, PrivateKeyPEM: testSigningKey(t), BaseAPIURL: github.URL})
	q := queue.NewMemoryQueue()
	s.cfg.Queue = q
	body := `{"selected":[{"id":42,"full_name":"alice/allowed"}]}`
	w := callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", body)
	if w.Code != 200 {
		t.Fatalf("select: %d %s", w.Code, w.Body.String())
	}
	before, e := s.teams.Balance(context.Background(), a.ID)
	if e != nil || before != 29 {
		t.Fatalf("balance %d %v", before, e)
	}
	job, ok, e := q.ClaimNext(context.Background(), time.Now())
	if e != nil || !ok {
		t.Fatalf("claim: %v %v", ok, e)
	}
	var payload BackfillJobPayload
	if json.Unmarshal(job.Payload, &payload) != nil || payload.WorkspaceID != a.ID || payload.RepoID != 42 || payload.ChargeKey == "" {
		t.Fatalf("payload: %+v", payload)
	}
	w = callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", body)
	if w.Code != 200 {
		t.Fatalf("repeat: %d %s", w.Code, w.Body.String())
	}
	after, _ := s.teams.Balance(context.Background(), a.ID)
	if after != before {
		t.Fatalf("repeat charged: %d -> %d", before, after)
	}
}

func testSigningKey(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func TestAppLoginBrowsesWithoutSigningKeyAndBlocksScan(t *testing.T) {
	calls := map[string]int{}
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		if r.Header.Get("Authorization") != "Bearer oauth-token" {
			t.Errorf("missing user token")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/user/installations":
			fmt.Fprint(w, `{"installations":[{"id":88,"account":{"id":10,"login":"alice"}}]}`)
		case "/user/installations/88/repositories":
			fmt.Fprint(w, `{"total_count":1,"repositories":[{"id":42,"full_name":"alice/allowed","default_branch":"main"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer github.Close()
	s, cookies, a := signedFixture(t)
	s.cfg.GitHubAPIBaseURL = github.URL
	s.authState.clientID = "Iv-fixture"
	s.authState.appID = 88
	s.cfg.GitHub = ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{AppID: 88, PrivateKeyPEM: []byte("invalid"), BaseAPIURL: github.URL})
	w := callFixture(s, cookies, "GET", "/api/v1/session", "")
	var state map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state["github_app_login"] != true || state["github_app_configured"] != false || state["github_install_url"] != "" {
		t.Fatalf("session: %d %s", w.Code, w.Body.String())
	}
	w = callFixture(s, cookies, "GET", "/api/v1/github/repositories", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "alice/allowed") || calls["/user/repos"] != 0 || strings.Contains(w.Body.String(), "oauth-token") {
		t.Fatalf("browse: %d %s", w.Code, w.Body.String())
	}
	before, _ := s.teams.Balance(context.Background(), a.ID)
	w = callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", `{"selected":[{"id":42,"full_name":"alice/allowed"}]}`)
	after, _ := s.teams.Balance(context.Background(), a.ID)
	if w.Code != 503 || before != after || !strings.Contains(w.Body.String(), "signing") {
		t.Fatalf("scan should be gated: %d %s %d %d", w.Code, w.Body.String(), before, after)
	}
	if owner, _ := s.teams.WorkspaceForRepo(context.Background(), 42); owner != "" {
		t.Fatal("repository bound before signing check")
	}
	w = callFixture(s, cookies, "GET", "/auth/github/install", "")
	if w.Code != 503 {
		t.Fatalf("unresolved slug should not redirect: %d", w.Code)
	}
}

func TestAppSigningReloadPreservesRunningIdentity(t *testing.T) {
	s, cookies, _ := signedFixture(t)
	s.authState.clientID = "Iv-running"
	s.authState.clientSecret = "running-secret"
	path := filepath.Join(t.TempDir(), "app.json")
	s.cfg.AppConfigPath = path
	gw := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{})
	s.cfg.GitHub = gw
	key := testSigningKey(t)
	write := func(client string, id int64, pemKey []byte) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"client_id": client, "client_secret": "different-secret", "session_secret": "different-session", "app_id": id, "slug": "fixture-app", "private_key_pem": string(pemKey)})
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	get := func() map[string]any {
		t.Helper()
		w := callFixture(s, cookies, "GET", "/api/v1/session", "")
		var data map[string]any
		if json.Unmarshal(w.Body.Bytes(), &data) != nil || w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		if strings.Contains(w.Body.String(), "PRIVATE KEY") || strings.Contains(w.Body.String(), "running-secret") {
			t.Fatal("session leaked credentials")
		}
		return data
	}
	write("Iv-other", 88, key)
	state := get()
	if gw.AppConfigured() || state["signed_in"] != true {
		t.Fatalf("mismatched OAuth config loaded: %+v", state)
	}
	write("Iv-running", 88, key)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = callFixture(s, cookies, "GET", "/api/v1/session", "") }()
	}
	wg.Wait()
	state = get()
	if !gw.AppConfigured() || state["github_app_configured"] != true || state["signed_in"] != true || gw.ActiveAppID() != 88 {
		t.Fatalf("matching config not loaded: %+v", state)
	}
	if s.authState.clientID != "Iv-running" || s.authState.clientSecret != "running-secret" || s.userTokenForSession(sessionUser{SID: "test", Login: "alice"}) != "oauth-token" {
		t.Fatal("OAuth or session credentials were replaced")
	}
	write("Iv-running", 99, testSigningKey(t))
	state = get()
	if gw.ActiveAppID() != 88 || state["github_app_slug"] != "fixture-app" {
		t.Fatalf("configured App changed: %+v", state)
	}
}

func TestAppVerificationFailureDoesNotDebit(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			fmt.Fprint(w, `{"installations":[{"id":88,"account":{"login":"alice"}}]}`)
		case "/user/installations/88/repositories":
			fmt.Fprint(w, `{"total_count":1,"repositories":[{"id":42,"full_name":"alice/allowed"}]}`)
		default:
			w.WriteHeader(401)
		}
	}))
	defer github.Close()
	s, cookies, a := signedFixture(t)
	s.cfg.GitHubAPIBaseURL = github.URL
	s.authState.clientID = "Iv-fixture"
	s.cfg.GitHub = ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{AppID: 88, PrivateKeyPEM: testSigningKey(t), BaseAPIURL: github.URL})
	before, _ := s.teams.Balance(context.Background(), a.ID)
	w := callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", `{"selected":[{"id":42,"full_name":"alice/allowed"}]}`)
	after, _ := s.teams.Balance(context.Background(), a.ID)
	if w.Code != 503 || before != after {
		t.Fatalf("unverified installation: %d %s", w.Code, w.Body.String())
	}
}

func TestStartupPreservesConfiguredAppAndIgnoresMismatchedLocalApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.json")
	localKey := testSigningKey(t)
	raw, _ := json.Marshal(map[string]any{"client_id": "Iv-running", "client_secret": "local-secret", "session_secret": "local-session", "app_id": 99, "slug": "different-app", "private_key_pem": string(localKey)})
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	envKey := testSigningKey(t)
	gw := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{AppID: 88, PrivateKeyPEM: envKey})
	s, err := NewServer(ServerConfig{AppConfigPath: path, GitHubClientID: "Iv-running", GitHubClientSecret: "running-secret", SessionSecret: "running-session", GitHubAppSlug: "running-app", GitHub: gw})
	if err != nil {
		t.Fatal(err)
	}
	if !gw.AppConfigured() || gw.ActiveAppID() != 88 || s.authState.clientSecret != "running-secret" || s.authState.sessionSecret != "running-session" || s.authState.appSlug != "running-app" {
		t.Fatal("local file replaced configured credentials")
	}
}

type injectedGitHubGateway struct{ ghapp.GitHubGateway }

func TestInjectedGatewayIsConsideredConfigured(t *testing.T) {
	s, err := NewServer(ServerConfig{GitHub: injectedGitHubGateway{}})
	if err != nil || !s.githubAppConfigured() {
		t.Fatalf("fake gateway not retained: %v", err)
	}
}

func TestClassicOAuthCannotScanEvenWithSigningCredentials(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/repos" {
			fmt.Fprint(w, `[{"id":42,"full_name":"alice/allowed"}]`)
			return
		}
		http.NotFound(w, r)
	}))
	defer github.Close()
	s, cookies, a := signedFixture(t)
	s.authState.clientID = "Ov-classic"
	s.cfg.GitHubAPIBaseURL = github.URL
	s.cfg.GitHub = ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{AppID: 88, PrivateKeyPEM: testSigningKey(t), BaseAPIURL: github.URL})
	before, _ := s.teams.Balance(context.Background(), a.ID)
	w := callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", `{"selected":[{"id":42,"full_name":"alice/allowed"}]}`)
	after, _ := s.teams.Balance(context.Background(), a.ID)
	if w.Code == 200 || before != after || s.githubAppLogin() {
		t.Fatalf("classic OAuth scan allowed: %d %s", w.Code, w.Body.String())
	}
}

func TestInsufficientCreditsSkipsInstallationTokenPreflight(t *testing.T) {
	tokenCalls := 0
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/installations":
			fmt.Fprint(w, `{"installations":[{"id":88,"account":{"login":"alice"}}]}`)
		case "/user/installations/88/repositories":
			fmt.Fprint(w, `{"total_count":1,"repositories":[{"id":42,"full_name":"alice/allowed"}]}`)
		case "/app/installations/88/access_tokens":
			tokenCalls++
			w.WriteHeader(500)
		default:
			http.NotFound(w, r)
		}
	}))
	defer github.Close()
	s, cookies, a := signedFixture(t)
	s.cfg.GitHubAPIBaseURL = github.URL
	s.authState.clientID = "Iv-fixture"
	s.cfg.GitHub = ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{AppID: 88, PrivateKeyPEM: testSigningKey(t), BaseAPIURL: github.URL})
	if err := s.teams.Debit(context.Background(), a.ID, 30, "drain"); err != nil {
		t.Fatal(err)
	}
	w := callFixture(s, cookies, "POST", "/api/v1/github/repositories/selection", `{"selected":[{"id":42,"full_name":"alice/allowed"}]}`)
	if w.Code != http.StatusPaymentRequired || tokenCalls != 0 {
		t.Fatalf("unexpected preflight: %d %s token requests %d", w.Code, w.Body.String(), tokenCalls)
	}
	if owner, _ := s.teams.WorkspaceForRepo(context.Background(), 42); owner != "" {
		t.Fatal("repository bound without credits")
	}
}
