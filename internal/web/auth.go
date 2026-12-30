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
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
)

var (
	reValidGitHubHandle = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	reValidHostPort     = regexp.MustCompile(`^[A-Za-z0-9.-]+(?::[0-9]{1,5})?$`)
)

const (
	sessionCookie       = "trimci_session"
	oauthStateCookie    = "trimci_oauth_state"
	oauthIntentCookie   = "trimci_oauth_intent"
	manifestStateCookie = "trimci_manifest_state"
	sessionTTL          = 8 * time.Hour
)

type sessionUser struct {
	SID       string   `json:"sid,omitempty"`
	Login     string   `json:"login"`
	AvatarURL string   `json:"avatar_url,omitempty"`
	Orgs      []string `json:"managed_orgs"`
	Exp       int64    `json:"exp"`
}

type storedUserToken struct {
	Token     string
	Login     string
	ExpiresAt time.Time
}

type dynamicAuthConfig struct {
	clientID      string
	clientSecret  string
	webhookSecret string
	sessionSecret string
	appID         int64
	appSlug       string
	appHTMLURL    string
	selectedRepos []SelectedRepoEntry
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) githubWebBase() string {
	if b := strings.TrimRight(strings.TrimSpace(s.cfg.GitHubWebBaseURL), "/"); b != "" {
		return b
	}
	return "https://github.com"
}

func (s *Server) githubAPIBase() string {
	if b := strings.TrimRight(strings.TrimSpace(s.cfg.GitHubAPIBaseURL), "/"); b != "" {
		return b
	}
	return "https://api.github.com"
}

func (s *Server) billingConfigured() bool {
	return strings.TrimSpace(s.cfg.StripeSecretKey) != "" &&
		(strings.TrimSpace(s.cfg.StripePricePro) != "" || strings.TrimSpace(s.cfg.StripePriceTeam) != "")
}

func (s *Server) oauthEnabled() bool {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	return s.authState.clientID != "" && s.authState.clientSecret != ""
}

func (s *Server) githubAppConfigured() bool {
	s.authMu.RLock()
	appID := s.authState.appID
	s.authMu.RUnlock()
	if appID > 0 {
		return true
	}
	if liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && liveGW != nil {
		return liveGW.AppConfigured()
	}
	return false
}

func (s *Server) webhookSecret() string {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	return s.authState.webhookSecret
}

func (s *Server) sessionSecret() []byte {
	s.authMu.RLock()
	secret := s.authState.sessionSecret
	oauth := s.authState.clientID != "" && s.authState.clientSecret != ""
	s.authMu.RUnlock()
	if secret != "" {
		return []byte(secret)
	}
	if !oauth {
		return []byte("trimci-local-dev-session")
	}
	return nil
}

func (s *Server) externalBaseURL(r *http.Request) string {
	if pub := strings.TrimRight(strings.TrimSpace(s.cfg.PublicBaseURL), "/"); pub != "" {
		return pub
	}
	host := ""
	if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
		first := strings.TrimSpace(strings.Split(xfh, ",")[0])
		if reValidHostPort.MatchString(first) {
			host = first
		}
	}
	if host == "" {
		if candidate := strings.TrimSpace(r.Host); reValidHostPort.MatchString(candidate) {
			host = candidate
		}
	}
	if host == "" {
		host = "localhost:3000"
	}
	proto := "http"
	if xfp := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); xfp == "https" {
		proto = "https"
	} else if r.TLS != nil {
		proto = "https"
	}
	return proto + "://" + host
}

func (s *Server) isSecureCookie(r *http.Request) bool {
	return strings.HasPrefix(s.externalBaseURL(r), "https://")
}

func (s *Server) saveUserToken(sid, login, token string) {
	if sid == "" || token == "" {
		return
	}
	now := time.Now().UTC()
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	for k, v := range s.userTokens {
		if now.After(v.ExpiresAt) {
			delete(s.userTokens, k)
		}
	}
	s.userTokens[sid] = storedUserToken{
		Token:     token,
		Login:     login,
		ExpiresAt: now.Add(sessionTTL),
	}
}

func (s *Server) deleteUserToken(sid string) {
	if sid == "" {
		return
	}
	s.tokenMu.Lock()
	delete(s.userTokens, sid)
	s.tokenMu.Unlock()
}

func (s *Server) userTokenForSession(user sessionUser) string {
	if user.SID == "" {
		return ""
	}
	now := time.Now().UTC()
	s.tokenMu.RLock()
	entry, ok := s.userTokens[user.SID]
	s.tokenMu.RUnlock()
	if !ok || now.After(entry.ExpiresAt) || !strings.EqualFold(entry.Login, user.Login) {
		return ""
	}
	return entry.Token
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

func (s *Server) writeSession(w http.ResponseWriter, r *http.Request, user sessionUser) {
	user.Exp = time.Now().Add(sessionTTL).Unix()
	raw, _ := json.Marshal(user)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.sessionSecret())
	_, _ = mac.Write([]byte(payload))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    payload + "." + hex.EncodeToString(mac.Sum(nil)),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isSecureCookie(r),
		MaxAge:   int(sessionTTL.Seconds()),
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
		if strings.TrimSpace(s.cfg.AppConfigPath) != "" {
			http.Redirect(w, r, "/login?connect=1", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/login?mode=local", http.StatusFound)
		return
	}

	s.authMu.RLock()
	clientID := s.authState.clientID
	appID := s.authState.appID
	s.authMu.RUnlock()

	state := randomHex(16)
	secure := s.isSecureCookie(r)
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookie,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   600,
	})
	if intent := strings.TrimSpace(r.URL.Query().Get("intent")); intent == "install" || intent == "select" {
		http.SetCookie(w, &http.Cookie{
			Name:     oauthIntentCookie,
			Value:    intent,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   secure,
			MaxAge:   600,
		})
	}

	q := url.Values{}
	q.Set("client_id", clientID)
	// GitHub Apps (AppID > 0 or Iv* client ID) use fine-grained App permissions without OAuth scopes.
	if appID == 0 && !strings.HasPrefix(clientID, "Iv") {
		q.Set("scope", "read:org,repo")
	}
	q.Set("redirect_uri", s.externalBaseURL(r)+"/auth/github/callback")
	q.Set("state", state)
	http.Redirect(w, r, s.githubWebBase()+"/login/oauth/authorize?"+q.Encode(), http.StatusFound)
}

func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if !s.oauthEnabled() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	queryState := strings.TrimSpace(r.URL.Query().Get("state"))
	setupAction := strings.TrimSpace(r.URL.Query().Get("setup_action"))
	if queryState == "" && setupAction != "" {
		// User clicked "Configure" / "Install" directly on github.com without an active TrimCI OAuth state.
		if _, signedIn := s.currentUser(r); signedIn {
			http.Redirect(w, r, "/app?select_repos=1", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/auth/github?intent=select", http.StatusFound)
		return
	}

	stateCookie, err := r.Cookie(oauthStateCookie)
	if err != nil || stateCookie.Value == "" || stateCookie.Value != queryState {
		writeAppError(w, apperr.New(apperr.CodeUnauthorized, "web.handleAuthCallback", "invalid sign-in state"))
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		if _, signedIn := s.currentUser(r); signedIn && setupAction != "" {
			http.Redirect(w, r, "/app?select_repos=1", http.StatusFound)
			return
		}
		writeAppError(w, apperr.New(apperr.CodeUnauthorized, "web.handleAuthCallback", "missing sign-in code"))
		return
	}

	s.authMu.RLock()
	clientID := s.authState.clientID
	clientSecret := s.authState.clientSecret
	s.authMu.RUnlock()

	token, err := exchangeGitHubCode(r, s.githubWebBase(), clientID, clientSecret, code)
	if err != nil {
		writeAppError(w, err)
		return
	}
	login, avatarURL, orgs, installations, err := fetchGitHubIdentity(r, s.githubAPIBase(), token)
	if err != nil {
		writeAppError(w, err)
		return
	}

	st := s.activeStore()
	for _, inst := range installations {
		_ = ghapp.EnsureOrgAndInstallation(r.Context(), st, inst.ID, inst.AccountID, inst.AccountLogin, domain.ModeReadOnly)
		if !s.billingConfigured() {
			_ = st.UpdateOrganizationPlan(r.Context(), "", inst.AccountLogin, domain.PlanTeam)
		}
	}

	intent := ""
	if ic, iErr := r.Cookie(oauthIntentCookie); iErr == nil {
		intent = ic.Value
	}
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookie, Path: "/", HttpOnly: true, MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: oauthIntentCookie, Path: "/", HttpOnly: true, MaxAge: -1})

	sid := randomHex(16)
	s.saveUserToken(sid, login, token)
	user := sessionUser{SID: sid, Login: login, AvatarURL: avatarURL, Orgs: orgs}
	s.writeSession(w, r, user)

	slug := s.resolveGitHubAppSlug(r.Context())
	if setupAction == "" && slug != "" && len(installations) == 0 {
		installState := randomHex(16)
		http.SetCookie(w, &http.Cookie{
			Name:     oauthStateCookie,
			Value:    installState,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   s.isSecureCookie(r),
			MaxAge:   600,
		})
		http.Redirect(w, r, s.githubWebBase()+"/apps/"+url.PathEscape(slug)+"/installations/new?state="+url.QueryEscape(installState), http.StatusFound)
		return
	}

	if setupAction != "" || intent == "install" || intent == "select" || !s.userHasEnabledRepos(r.Context(), user) {
		http.Redirect(w, r, "/app?select_repos=1", http.StatusFound)
		return
	}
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
	s.writeSession(w, r, user)
	writeJSON(w, http.StatusOK, s.sessionPayload(r, user, true))
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if user, ok := s.currentUser(r); ok {
		s.deleteUserToken(user.SID)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (s *Server) sessionPayload(r *http.Request, user sessionUser, signedIn bool) map[string]any {
	slug := s.resolveGitHubAppSlug(r.Context())
	installURL := ""
	if slug != "" || s.githubAppConfigured() {
		installURL = "/auth/github/install"
	}
	return map[string]any{
		"oauth_required":        s.oauthEnabled(),
		"github_app_configured": s.githubAppConfigured(),
		"github_app_slug":       slug,
		"github_install_url":    installURL,
		"manifest_flow_enabled": !s.oauthEnabled(),
		"dev_login_enabled":     !s.oauthEnabled(),
		"ai_configured":         s.assistClient().Enabled(),
		"signed_in":             signedIn,
		"login":                 user.Login,
		"avatar_url":            user.AvatarURL,
		"orgs":                  user.Orgs,
		"billing_configured":    s.billingConfigured(),
	}
}

func (s *Server) handleAPISession(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentUser(r)
	writeJSON(w, http.StatusOK, s.sessionPayload(r, user, ok))
}

func exchangeGitHubCode(r *http.Request, webBase, clientID, clientSecret, code string) (string, error) {
	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("code", code)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, webBase+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeUnauthorized, "web.exchangeGitHubCode", "failed building token request", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")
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

func fetchGitHubIdentity(r *http.Request, apiBase, token string) (string, string, []string, []ghapp.AppInstallationInfo, error) {
	userObj, err := githubAPIObject(r, token, apiBase+"/user")
	if err != nil {
		return "", "", nil, nil, err
	}
	login, _ := userObj["login"].(string)
	if login == "" {
		return "", "", nil, nil, apperr.New(apperr.CodeUnauthorized, "web.fetchGitHubIdentity", "GitHub user login missing")
	}
	avatarURL, _ := userObj["avatar_url"].(string)

	seen := map[string]bool{strings.ToLower(login): true}
	orgs := []string{login}
	addOrg := func(candidate string) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			return
		}
		key := strings.ToLower(candidate)
		if !seen[key] {
			seen[key] = true
			orgs = append(orgs, candidate)
		}
	}

	// 1. Discover installations accessible to this user via GitHub App user token (`GET /user/installations`).
	installations, _ := fetchUserInstallations(r.Context(), apiBase, token)
	for _, inst := range installations {
		addOrg(inst.AccountLogin)
	}

	// 2. Also query active admin org memberships (`GET /user/memberships/orgs`) for classic OAuth Apps.
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, apiBase+"/user/memberships/orgs?state=active&per_page=100", nil)
	if err == nil {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")
		if resp, doErr := http.DefaultClient.Do(req); doErr == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				for _, m := range managedOrganizations(raw) {
					addOrg(m)
				}
			}
		}
	}
	return login, avatarURL, orgs, installations, nil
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

func githubAPIObject(r *http.Request, token, endpoint string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeUnauthorized, "web.githubAPIObject", "GitHub user lookup failed", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, apperr.New(apperr.CodeUnauthorized, "web.githubAPIObject", "GitHub user lookup failed")
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return nil, apperr.New(apperr.CodeUnauthorized, "web.githubAPIObject", "GitHub user lookup failed")
	}
	return obj, nil
}
