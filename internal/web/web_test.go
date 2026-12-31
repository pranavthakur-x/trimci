package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/queue"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

func signedFixture(t *testing.T) (*Server, []*http.Cookie, teams.Access) {
	t.Helper()
	s, e := NewServer(ServerConfig{GitHubClientID: "id", GitHubClientSecret: "secret", SessionSecret: "secret", Store: store.NewMemoryStore(), PublicBurst: 100})
	if e != nil {
		t.Fatal(e)
	}
	user := sessionUser{SID: "test", GitHubID: 7, Login: "alice", Emails: []string{"alice@example.com"}}
	s.saveUserToken(user.SID, user.Login, "oauth-token")
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://example.com/", nil)
	s.writeSession(w, r, user)
	a, e := s.teams.Create(context.Background(), teams.Identity{ID: 7, Login: "alice", Emails: user.Emails}, "Test")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.teams.Grant(context.Background(), a.ID, 30, "fixture"); e != nil {
		t.Fatal(e)
	}
	cookies := w.Result().Cookies()
	cookies = append(cookies, &http.Cookie{Name: teamCookie, Value: a.ID})
	return s, cookies, a
}
func callFixture(s *Server, cookies []*http.Cookie, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://example.com"+path, strings.NewReader(body))
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}
func TestWorkspaceIsolationAndCredits(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	other, e := s.teams.Create(ctx, teams.Identity{ID: 8, Login: "bob"}, "Other")
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range []struct {
		id   int64
		team string
	}{{1, a.ID}, {2, other.ID}} {
		if e = s.teams.Bind(ctx, item.team, item.id); e != nil {
			t.Fatal(e)
		}
		if e = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: item.id, FullName: fmt.Sprintf("x/r%d", item.id), IsEnabled: true}); e != nil {
			t.Fatal(e)
		}
	}
	w := callFixture(s, cookies, "GET", "/api/v1/dashboard", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "x/r1") || strings.Contains(w.Body.String(), "x/r2") {
		t.Fatalf("dashboard: %d %s", w.Code, w.Body.String())
	}
	w = callFixture(s, nil, "GET", "/api/v1/dashboard", "")
	if w.Code < 400 {
		t.Fatal("anonymous dashboard accepted")
	}
	before, _ := s.teams.Balance(ctx, a.ID)
	w = callFixture(s, cookies, "POST", "/api/v1/analyze-yaml", `{"yaml":"invalid"}`)
	after, _ := s.teams.Balance(ctx, a.ID)
	if w.Code < 400 || before != after {
		t.Fatal("invalid review was charged")
	}
}
func TestStripeGrantIsSignedAndIdempotent(t *testing.T) {
	s, _, a := signedFixture(t)
	s.cfg.StripeWebhookSecret = "webhook"
	s.cfg.StripePriceCredits = "price"
	body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_123","mode":"payment","payment_status":"paid","metadata":{"workspace_id":%q,"credits":"12","signature":%q}}}}`, a.ID, s.creditMetadata(a.ID, 12))
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest("POST", "/webhooks/stripe", strings.NewReader(body))
		r.Header.Set("Stripe-Signature", ComputeStripeSignature("webhook", []byte(body), time.Now()))
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("webhook %d %s", w.Code, w.Body.String())
		}
	}
	balance, _ := s.teams.Balance(context.Background(), a.ID)
	if balance != 42 {
		t.Fatal(balance)
	}
	r := httptest.NewRequest("POST", "/webhooks/stripe", strings.NewReader(body))
	r.Header.Set("Stripe-Signature", "invalid")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code < 400 {
		t.Fatal("unsigned webhook accepted")
	}
}
func TestNoGuestOrBootstrap(t *testing.T) {
	s, _, _ := signedFixture(t)
	for _, p := range []string{"/auth/dev-login", "/api/v1/github/manifest", "/api/v1/demo/seed"} {
		if w := callFixture(s, nil, "POST", p, "{}"); w.Code < 400 {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
	w := callFixture(s, nil, "GET", "/api/v1/session", "")
	var session map[string]any
	if json.Unmarshal(w.Body.Bytes(), &session) != nil || session["signed_in"] != false {
		t.Fatal(w.Body.String())
	}
}

func TestRevokedSessionAndCrossOrigin(t *testing.T) {
	s, cookies, _ := signedFixture(t)
	r := httptest.NewRequest("POST", "http://example.com/api/v1/teams/create", strings.NewReader(`{"name":"x"}`))
	for _, c := range cookies {
		r.AddCookie(c)
	}
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross origin status: %d", w.Code)
	}
	s.deleteUserToken("test")
	if w = callFixture(s, cookies, "GET", "/api/v1/dashboard", ""); w.Code < 400 {
		t.Fatal("logged-out session remained valid")
	}
}
func TestGitHubWebhookRequiresValidSignature(t *testing.T) {
	s, _, _ := signedFixture(t)
	s.authState.webhookSecret = "secret"
	r := httptest.NewRequest("POST", "/webhooks/github", strings.NewReader(`{}`))
	r.Header.Set("X-Hub-Signature-256", "sha256=bad")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code < 400 {
		t.Fatal("invalid GitHub signature accepted")
	}
}

func TestLogoutRequiresSameOriginPost(t *testing.T) {
	s, cookies, _ := signedFixture(t)
	w := callFixture(s, cookies, "GET", "/auth/logout", "")
	if w.Code < 400 {
		t.Fatalf("GET logout: %d", w.Code)
	}
	if w = callFixture(s, cookies, "GET", "/api/v1/dashboard", ""); w.Code != 200 {
		t.Fatalf("GET revoked session: %d", w.Code)
	}
	req := httptest.NewRequest("POST", "http://example.com/auth/logout", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("cross-site logout: %d", w.Code)
	}
	w = callFixture(s, cookies, "POST", "/auth/logout", "")
	if w.Code != 303 || w.Header().Get("Location") != "/login" {
		t.Fatalf("logout: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w = callFixture(s, cookies, "GET", "/api/v1/dashboard", ""); w.Code < 400 {
		t.Fatal("revoked session accepted")
	}
}

func TestAIRequestsChargeOnlySuccessfulResponses(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	if e := s.teams.Bind(ctx, a.ID, 50); e != nil {
		t.Fatal(e)
	}
	if e := s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 50, FullName: "alice/project", IsEnabled: true}); e != nil {
		t.Fatal(e)
	}
	finding, e := s.activeStore().UpsertFinding(ctx, domain.Finding{ID: "find-ai", RepoID: 50, Title: "Slow job"})
	if e != nil {
		t.Fatal(e)
	}
	body := fmt.Sprintf(`{"finding_id":%q,"question":"Why?"}`, finding.ID)
	balance := func() int64 {
		n, e := s.teams.Balance(ctx, a.ID)
		if e != nil {
			t.Fatal(e)
		}
		return n
	}
	initial := balance()
	w := callFixture(s, cookies, "POST", "/api/v1/chat", body)
	if w.Code != 503 || balance() != initial {
		t.Fatalf("unconfigured: %d, credits %d", w.Code, balance())
	}
	status := http.StatusServiceUnavailable
	response := `{}`
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status); _, _ = w.Write([]byte(response)) }))
	defer provider.Close()
	s.cfg.OpenAIAPIKey = "test"
	s.cfg.OpenAIBaseURL = provider.URL
	w = callFixture(s, cookies, "POST", "/api/v1/chat", body)
	if w.Code != 502 || balance() != initial {
		t.Fatalf("failure: %d, credits %d", w.Code, balance())
	}
	status = 200
	response = `{"choices":[{"message":{"content":" "}}]}`
	w = callFixture(s, cookies, "POST", "/api/v1/chat", body)
	if w.Code != 502 || balance() != initial {
		t.Fatalf("empty: %d, credits %d", w.Code, balance())
	}
	response = `{"choices":[{"message":{"content":"A useful answer"}}]}`
	w = callFixture(s, cookies, "POST", "/api/v1/chat", body)
	if w.Code != 200 || balance() != initial-1 || !strings.Contains(w.Body.String(), "A useful answer") {
		t.Fatalf("success: %d, credits %d %s", w.Code, balance(), w.Body.String())
	}
	status = http.StatusBadGateway
	w = callFixture(s, cookies, "POST", "/api/v1/findings/explain", body)
	if w.Code != 502 || balance() != initial-1 {
		t.Fatalf("explanation failure: %d, credits %d", w.Code, balance())
	}
}

type failingEnqueue struct {
	queue.Queue
	fail bool
}

func (f *failingEnqueue) Enqueue(ctx context.Context, k queue.JobKind, installation int64, payload any, delay time.Duration) (string, error) {
	if f.fail {
		return "", errors.New("queue unavailable")
	}
	return f.Queue.Enqueue(ctx, k, installation, payload, delay)
}
func TestGitHubDeliveryCanRetryAfterEnqueueFailure(t *testing.T) {
	s, _, a := signedFixture(t)
	ctx := context.Background()
	if e := s.teams.Bind(ctx, a.ID, 55); e != nil {
		t.Fatal(e)
	}
	cfg := domain.DefaultRepoConfig()
	cfg.Mode = domain.ModeDraftPR
	cfg.EnablePRCostGuardrail = true
	if e := s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 55, InstallationID: 4, FullName: "a/b", IsEnabled: true, Config: cfg}); e != nil {
		t.Fatal(e)
	}
	q := &failingEnqueue{Queue: queue.NewMemoryQueue(), fail: true}
	s.cfg.Queue = q
	s.authState.webhookSecret = "secret"
	body := `{"action":"opened","installation":{"id":4},"repository":{"id":55},"pull_request":{"number":7,"base":{"ref":"main"},"head":{"sha":"abc","ref":"feature"}}}`
	send := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/webhooks/github", strings.NewReader(body))
		r.Header.Set("X-Hub-Signature-256", ghapp.ComputeWebhookSignature([]byte("secret"), []byte(body)))
		r.Header.Set("X-GitHub-Delivery", "retry-one")
		r.Header.Set("X-GitHub-Event", "pull_request")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := send(); w.Code < 500 {
		t.Fatalf("enqueue failure %d", w.Code)
	}
	q.fail = false
	if w := send(); w.Code != 202 {
		t.Fatalf("retry: %d %s", w.Code, w.Body.String())
	}
	if _, ok, e := q.ClaimNext(ctx, time.Now()); e != nil || !ok {
		t.Fatalf("job missing: %v %v", ok, e)
	}
	if w := send(); w.Code != 200 || !strings.Contains(w.Body.String(), "duplicate") {
		t.Fatalf("duplicate %d %s", w.Code, w.Body.String())
	}
}
