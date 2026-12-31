package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalGitHubConfigEnablesSignIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".trimci-app.json")
	payload := []byte(`{"client_id":"fixture-client","client_secret":"fixture-secret","session_secret":"fixture-session-secret"}`)
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(ServerConfig{AppConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/v1/session", nil)
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	var session map[string]any
	if err = json.Unmarshal(w.Body.Bytes(), &session); err != nil || session["github_configured"] != true {
		t.Fatalf("session %s %v", w.Body.String(), err)
	}
	req = httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/github", nil)
	w = httptest.NewRecorder()
	server.Handler().ServeHTTP(w, req)
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil || u.Query().Get("scope") != "user:email" || u.Query().Get("redirect_uri") != "http://localhost:3000/auth/github/callback" {
		t.Fatalf("OAuth redirect %q %v", w.Header().Get("Location"), err)
	}
}

func TestLocalCredentialsReloadOnlyWhenUnconfigured(t *testing.T) {
	for _, firstPath := range []string{"/api/v1/session", "/auth/github"} {
		t.Run(firstPath, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".trimci-app.json")
			s, err := NewServer(ServerConfig{AppConfigPath: path})
			if err != nil {
				t.Fatal(err)
			}
			if s.oauthEnabled() {
				t.Fatal("unexpected configured OAuth")
			}
			write := func(id string) {
				t.Helper()
				raw, _ := json.Marshal(map[string]string{"client_id": id, "client_secret": "fixture-secret", "session_secret": "fixture-session-secret"})
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("first-client")
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost:3000"+firstPath, nil))
			if !s.oauthEnabled() {
				t.Fatal("local credentials were not loaded")
			}
			if firstPath == "/api/v1/session" {
				var session map[string]any
				if json.Unmarshal(w.Body.Bytes(), &session) != nil || session["github_configured"] != true {
					t.Fatal(w.Body.String())
				}
			} else if u, e := url.Parse(w.Header().Get("Location")); e != nil || u.Query().Get("client_id") != "first-client" {
				t.Fatalf("redirect %q", w.Header().Get("Location"))
			}
			write("rotated-client")
			w = httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost:3000/auth/github", nil))
			u, e := url.Parse(w.Header().Get("Location"))
			if e != nil || u.Query().Get("client_id") != "first-client" {
				t.Fatalf("running credentials changed: %q", w.Header().Get("Location"))
			}
		})
	}
}
