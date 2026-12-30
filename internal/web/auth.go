package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/guard"
)

var reValidGitHubHandle = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

const sessionCookie = "trimci_session"

type sessionUser struct {
	Login string   `json:"login"`
	Orgs  []string `json:"managed_orgs"`
	Exp   int64    `json:"exp"`
}

func (s *Server) oauthEnabled() bool {
	return strings.TrimSpace(s.cfg.GitHubClientID) != "" && strings.TrimSpace(s.cfg.GitHubClientSecret) != ""
}

func (s *Server) sessionSecret() []byte {
	if secret := strings.TrimSpace(s.cfg.SessionSecret); secret != "" {
		return []byte(secret)
	}
	if !s.oauthEnabled() {
		return []byte("trimci-local-dev-session")
	}
	return nil
}

func (s *Server) currentUser(r *http.Request) (sessionUser, bool) {
	secret := s.sessionSecret()
	if len(secret) == 0 {
		return sessionUser{}, false
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return sessionUser{}, false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 2 {
		return sessionUser{}, false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(parts[0]))
	if !hmac.Equal([]byte(parts[1]), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		return sessionUser{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return sessionUser{}, false
	}
	var user sessionUser
	if json.Unmarshal(raw, &user) != nil || user.Login == "" || time.Now().Unix() > user.Exp {
		return sessionUser{}, false
	}
	return user, true
}

func (s *Server) writeSession(w http.ResponseWriter, user sessionUser) {
	user.Exp = time.Now().Add(time.Hour).Unix()
	raw, _ := json.Marshal(user)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.sessionSecret())
	_, _ = mac.Write([]byte(payload))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    payload + "." + hex.EncodeToString(mac.Sum(nil)),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(s.cfg.PublicBaseURL, "https://"),
		MaxAge: 3600,
	})
}

func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (sessionUser, bool) {
	if !s.oauthEnabled() {
		return sessionUser{}, true
	}
	user, ok := s.currentUser(r)
	if !ok {
		writeAppError(w, apperr.New(apperr.CodeUnauthorized, "web.requireUser", "sign in with GitHub to continue"))
		return sessionUser{}, false
	}
	return user, true
}

func (s *Server) canSeeOwner(user sessionUser, fullName string) bool {
	if !s.oauthEnabled() {
		return true
	}
	owner := fullName
	if parts := strings.SplitN(fullName, "/", 2); len(parts) == 2 {
		owner = parts[0]
	}
	if strings.EqualFold(owner, user.Login) {
		return true
	}
	for _, org := range user.Orgs {
		if strings.EqualFold(org, owner) {
			return true
		}
	}
	return false
}

func (s *Server) handleAuthGitHub(w http.ResponseWriter, r *http.Request) {
	if !s.oauthEnabled() {
		http.Redirect(w, r, "/login?mode=local", http.StatusFound)
		return
	}
	stateBytes := make([]byte, 16)
	_, _ = rand.Read(stateBytes)
	state := hex.EncodeToString(stateBytes)
	http.SetCookie(w, &http.Cookie{Name: "trimci_oauth_state", Value: state, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(s.cfg.PublicBaseURL, "https://"), MaxAge: 600})
	q := url.Values{}
	q.Set("client_id", s.cfg.GitHubClientID)
	q.Set("scope", "read:org")
	q.Set("state", state)
	http.Redirect(w, r, "https://github.com/login/oauth/authorize?"+q.Encode(), http.StatusFound)
}

func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if !s.oauthEnabled() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	stateCookie, err := r.Cookie("trimci_oauth_state")
	if err != nil || stateCookie.Value == "" || stateCookie.Value != r.URL.Query().Get("state") {
		writeAppError(w, apperr.New(apperr.CodeUnauthorized, "web.handleAuthCallback", "invalid sign-in state"))
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeAppError(w, apperr.New(apperr.CodeUnauthorized, "web.handleAuthCallback", "missing sign-in code"))
		return
	}
	token, err := exchangeGitHubCode(r, s.cfg.GitHubClientID, s.cfg.GitHubClientSecret, code)
	if err != nil {
		writeAppError(w, err)
		return
	}
	login, orgs, err := fetchGitHubIdentity(r, token)
	if err != nil {
		writeAppError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "trimci_oauth_state", Path: "/", HttpOnly: true, MaxAge: -1})
	s.writeSession(w, sessionUser{Login: login, Orgs: orgs})
	http.Redirect(w, r, "/app", http.StatusFound)
}

func (s *Server) handleAuthDevLogin(w http.ResponseWriter, r *http.Request) {
	if s.oauthEnabled() {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAuthDevLogin", "local dev sign-in is disabled when GitHub OAuth is configured"))
		return
	}
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAuthDevLogin", "cross-origin POST rejected"))
		return
	}
	var req struct {
		Login string `json:"login"`
		Org   string `json:"org"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAuthDevLogin", "could not read request body"))
		return
	}
	if len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAuthDevLogin", "invalid JSON payload"))
		return
	}
	login := strings.TrimSpace(strings.TrimPrefix(req.Login, "@"))
	if login == "" {
		login = "local-dev"
	}
	if !reValidGitHubHandle.MatchString(login) {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAuthDevLogin", "enter a valid GitHub username (letters, numbers, hyphens)"))
		return
	}
	orgs := []string{login}
	if org := strings.TrimSpace(strings.TrimPrefix(req.Org, "@")); org != "" {
		if !reValidGitHubHandle.MatchString(org) {
			writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAuthDevLogin", "enter a valid GitHub organization name"))
			return
		}
		if !strings.EqualFold(org, login) {
			orgs = append(orgs, org)
		}
	} else {
		orgs = append(orgs, "acme-cloud")
	}

	user := sessionUser{Login: login, Orgs: orgs}
	s.writeSession(w, user)
	writeJSON(w, http.StatusOK, map[string]any{
		"oauth_required":     false,
		"dev_login_enabled":  true,
		"ai_configured":      s.assistClient().Enabled(),
		"signed_in":          true,
		"login":              user.Login,
		"orgs":               user.Orgs,
		"billing_configured": strings.TrimSpace(s.cfg.StripeSecretKey) != "" && (strings.TrimSpace(s.cfg.StripePricePro) != "" || strings.TrimSpace(s.cfg.StripePriceTeam) != ""),
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (s *Server) handleAPISession(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"oauth_required":     s.oauthEnabled(),
		"dev_login_enabled":  !s.oauthEnabled(),
		"ai_configured":      s.assistClient().Enabled(),
		"signed_in":          ok,
		"login":              user.Login,
		"orgs":               user.Orgs,
		"billing_configured": strings.TrimSpace(s.cfg.StripeSecretKey) != "" && (strings.TrimSpace(s.cfg.StripePricePro) != "" || strings.TrimSpace(s.cfg.StripePriceTeam) != ""),
	})
}

func exchangeGitHubCode(r *http.Request, clientID, clientSecret, code string) (string, error) {
	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("code", code)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeUnauthorized, "web.exchangeGitHubCode", "failed building token request", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeUnauthorized, "web.exchangeGitHubCode", "GitHub token exchange failed", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(raw, &out) != nil || out.AccessToken == "" {
		return "", apperr.New(apperr.CodeUnauthorized, "web.exchangeGitHubCode", "GitHub did not return an access token")
	}
	return out.AccessToken, nil
}

func fetchGitHubIdentity(r *http.Request, token string) (string, []string, error) {
	login, err := githubAPIString(r, token, "https://api.github.com/user", "login")
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://api.github.com/user/memberships/orgs?state=active&per_page=100", nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return login, []string{login}, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	// Until per-repository user access is available, membership by itself
	// cannot authorize an organization-wide dashboard, billing or Slack.
	out := []string{login}
	if resp.StatusCode == http.StatusOK {
		out = append(out, managedOrganizations(raw)...)
	}
	return login, out, nil
}

func managedOrganizations(raw []byte) []string {
	var entries []struct {
		State        string `json:"state"`
		Role         string `json:"role"`
		Organization struct {
			Login string `json:"login"`
		} `json:"organization"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var result []string
	for _, entry := range entries {
		if entry.State == "active" && entry.Role == "admin" && entry.Organization.Login != "" {
			result = append(result, entry.Organization.Login)
		}
	}
	return result
}

func githubAPIString(r *http.Request, token, endpoint, field string) (string, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeUnauthorized, "web.githubAPIString", "GitHub user lookup failed", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return "", apperr.New(apperr.CodeUnauthorized, "web.githubAPIString", "GitHub user lookup failed")
	}
	login, _ := obj[field].(string)
	if login == "" {
		return "", apperr.New(apperr.CodeUnauthorized, "web.githubAPIString", "GitHub user login missing")
	}
	return login, nil
}
