package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/ratelimit"
)

// SelectedRepoEntry persists a checked repository across in-memory local server restarts.
type SelectedRepoEntry struct {
	ID             int64  `json:"id,omitempty"`
	InstallationID int64  `json:"installation_id"`
	FullName       string `json:"full_name"`
	DefaultBranch  string `json:"default_branch,omitempty"`
	IsPrivate      bool   `json:"is_private,omitempty"`
}

type persistedGitHubAppConfig struct {
	AppID         int64               `json:"app_id"`
	Slug          string              `json:"slug"`
	Name          string              `json:"name"`
	HTMLURL       string              `json:"html_url"`
	ClientID      string              `json:"client_id"`
	ClientSecret  string              `json:"client_secret"`
	WebhookSecret string              `json:"webhook_secret"`
	PrivateKeyPEM string              `json:"private_key_pem"`
	SessionSecret string              `json:"session_secret"`
	SelectedRepos []SelectedRepoEntry `json:"selected_repos,omitempty"`
	CreatedAt     time.Time           `json:"created_at"`
}

func (s *Server) loadPersistedGitHubAppConfig() {
	path := strings.TrimSpace(s.cfg.AppConfigPath)
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	var saved persistedGitHubAppConfig
	if json.Unmarshal(raw, &saved) != nil {
		return
	}

	s.authMu.Lock()
	if s.authState.clientID == "" && saved.ClientID != "" && saved.ClientSecret != "" {
		s.authState.clientID = strings.TrimSpace(saved.ClientID)
		s.authState.clientSecret = strings.TrimSpace(saved.ClientSecret)
	}
	if s.authState.webhookSecret == "" && saved.WebhookSecret != "" {
		s.authState.webhookSecret = strings.TrimSpace(saved.WebhookSecret)
	}
	if s.authState.sessionSecret == "" && saved.SessionSecret != "" {
		s.authState.sessionSecret = strings.TrimSpace(saved.SessionSecret)
	}
	if s.authState.sessionSecret == "" && s.authState.clientID != "" {
		s.authState.sessionSecret = randomHex(32)
	}
	if s.authState.appID == 0 && saved.AppID > 0 {
		s.authState.appID = saved.AppID
	}
	if s.authState.appSlug == "" && saved.Slug != "" {
		s.authState.appSlug = strings.TrimSpace(saved.Slug)
	}
	if s.authState.appHTMLURL == "" && saved.HTMLURL != "" {
		s.authState.appHTMLURL = strings.TrimSpace(saved.HTMLURL)
	}
	if len(saved.SelectedRepos) > 0 {
		s.authState.selectedRepos = append([]SelectedRepoEntry(nil), saved.SelectedRepos...)
	}
	s.authMu.Unlock()

	if liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && liveGW != nil && saved.AppID > 0 && strings.TrimSpace(saved.PrivateKeyPEM) != "" {
		liveGW.ConfigureApp(saved.AppID, []byte(saved.PrivateKeyPEM))
	}
}

func (s *Server) savePersistedGitHubAppConfig(mutator func(*persistedGitHubAppConfig)) error {
	path := strings.TrimSpace(s.cfg.AppConfigPath)
	if path == "" {
		return nil
	}
	var current persistedGitHubAppConfig
	if existing, err := os.ReadFile(path); err == nil && len(existing) > 0 {
		_ = json.Unmarshal(existing, &current)
	}
	mutator(&current)
	if current.CreatedAt.IsZero() {
		current.CreatedAt = time.Now().UTC()
	}
	encoded, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return apperr.Wrap(apperr.CodeInternal, "web.savePersistedGitHubAppConfig", "failed encoding app config", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return apperr.Wrap(apperr.CodeInternal, "web.savePersistedGitHubAppConfig", "failed writing app config", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return apperr.Wrap(apperr.CodeInternal, "web.savePersistedGitHubAppConfig", "failed saving app config", err)
	}
	return nil
}

// RestoreSelectedRepositories re-hydrates checked repositories on startup when running with in-memory storage.
func (s *Server) RestoreSelectedRepositories(ctx context.Context) {
	s.authMu.RLock()
	selected := append([]SelectedRepoEntry(nil), s.authState.selectedRepos...)
	s.authMu.RUnlock()
	if len(selected) == 0 || !s.githubAppConfigured() {
		return
	}
	st := s.activeStore()
	existingRepos, _ := st.ListRepositories(ctx)
	existingByName := make(map[string]domain.Repository, len(existingRepos))
	for _, r := range existingRepos {
		existingByName[strings.ToLower(r.FullName)] = r
	}

	for _, entry := range selected {
		owner, name, ok := strings.Cut(entry.FullName, "/")
		if !ok || owner == "" || name == "" {
			continue
		}
		if ex, found := existingByName[strings.ToLower(entry.FullName)]; found && ex.IsEnabled && ex.BackfillStatus == "completed" {
			continue
		}
		if entry.InstallationID > 0 {
			_ = ghapp.EnsureOrgAndInstallation(ctx, st, entry.InstallationID, 0, owner, domain.ModeReadOnly)
			if !s.billingConfigured() {
				_ = st.UpdateOrganizationPlan(ctx, "", owner, domain.PlanTeam)
			}
		}
		repoID := entry.ID
		if repoID <= 0 {
			repoID = stripeOrgID(entry.FullName)
		}
		branch := entry.DefaultBranch
		if branch == "" {
			branch = "main"
		}
		_ = st.UpsertRepository(ctx, domain.Repository{
			ID:             repoID,
			InstallationID: entry.InstallationID,
			FullName:       entry.FullName,
			DefaultBranch:  branch,
			IsPrivate:      entry.IsPrivate,
			IsEnabled:      true,
			BackfillStatus: "scanning",
			Config:         domain.DefaultRepoConfig(),
			CreatedAt:      time.Now().UTC(),
		})
		if s.cfg.Queue != nil && entry.InstallationID > 0 {
			_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobRepoBackfillAndAudit, entry.InstallationID, BackfillJobPayload{
				InstallationID: entry.InstallationID,
				Owner:          owner,
				Repo:           name,
			}, 0)
		}
	}
}

func (s *Server) resolveGitHubAppSlug(ctx context.Context) string {
	s.authMu.RLock()
	slug := s.authState.appSlug
	s.authMu.RUnlock()
	if slug != "" {
		return slug
	}
	liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway)
	if !ok || liveGW == nil || !liveGW.AppConfigured() {
		return ""
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	fetchedSlug, htmlURL, err := liveGW.FetchAppSlug(lookupCtx)
	if err != nil || fetchedSlug == "" {
		return ""
	}
	s.authMu.Lock()
	if s.authState.appSlug == "" {
		s.authState.appSlug = fetchedSlug
	}
	if s.authState.appHTMLURL == "" && htmlURL != "" {
		s.authState.appHTMLURL = htmlURL
	}
	slug = s.authState.appSlug
	s.authMu.Unlock()
	return slug
}

func (s *Server) userHasEnabledRepos(ctx context.Context, user sessionUser) bool {
	repos, err := s.activeStore().ListRepositories(ctx)
	if err != nil {
		return false
	}
	for _, repo := range repos {
		if !repo.IsEnabled || isSampleRepository(repo) {
			continue
		}
		if !s.oauthEnabled() || s.canSeeOwner(user, repo.FullName) {
			return true
		}
	}
	return false
}

func isPublicHTTPSURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".local") {
		return false
	}
	return true
}

// handleAPIGitHubManifest prepares a 1-click GitHub App Manifest registration payload so users
// never have to create apps manually or copy-paste client secrets, private keys, or webhook secrets.
func (s *Server) handleAPIGitHubManifest(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIGitHubManifest", "cross-origin POST rejected"))
		return
	}
	if s.oauthEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{
			"already_configured": true,
			"redirect_url":       "/auth/github?intent=install",
		})
		return
	}

	var req struct {
		Org string `json:"org"`
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 8*1024))
	if len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &req)
	}
	org := strings.TrimSpace(strings.TrimPrefix(req.Org, "@"))
	if org != "" && !reValidGitHubHandle.MatchString(org) {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIGitHubManifest", "invalid GitHub organization handle"))
		return
	}

	baseURL := s.externalBaseURL(r)
	state := randomHex(16)
	http.SetCookie(w, &http.Cookie{
		Name:     manifestStateCookie,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isSecureCookie(r),
		MaxAge:   900,
	})

	hookAttrs := map[string]any{
		"url":    "https://example.com/webhooks/github",
		"active": false,
	}
	if isPublicHTTPSURL(baseURL) {
		hookAttrs = map[string]any{
			"url":    baseURL + "/webhooks/github",
			"active": true,
		}
	}

	manifest := map[string]any{
		"name":                     "TrimCI-" + randomHex(2),
		"url":                      baseURL,
		"hook_attributes":          hookAttrs,
		"redirect_url":             baseURL + "/auth/github/manifest-callback",
		"callback_urls":            []string{baseURL + "/auth/github/callback"},
		"request_oauth_on_install": true,
		"public":                   true,
		"default_permissions": map[string]string{
			"metadata":      "read",
			"actions":       "write",
			"contents":      "write",
			"workflows":     "write",
			"pull_requests": "write",
			"issues":        "write",
		},
		"default_events": []string{
			"workflow_run",
			"pull_request",
			"issues",
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		writeAppError(w, apperr.Wrap(apperr.CodeInternal, "web.handleAPIGitHubManifest", "failed building GitHub App manifest", err))
		return
	}

	actionURL := s.githubWebBase() + "/settings/apps/new?state=" + url.QueryEscape(state)
	if org != "" {
		actionURL = s.githubWebBase() + "/organizations/" + url.PathEscape(org) + "/settings/apps/new?state=" + url.QueryEscape(state)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"already_configured": false,
		"action_url":         actionURL,
		"manifest":           string(manifestBytes),
	})
}

// handleAuthManifestCallback exchanges GitHub's temporary manifest `code` for permanent GitHub App
// credentials, persists them automatically, hot-reloads the server, and forwards straight to App installation.
func (s *Server) handleAuthManifestCallback(w http.ResponseWriter, r *http.Request) {
	ctx, span := obs.StartSpan(r.Context(), "web.handleAuthManifestCallback")
	var err error
	defer span.End(&err)

	stateCookie, cErr := r.Cookie(manifestStateCookie)
	queryState := strings.TrimSpace(r.URL.Query().Get("state"))
	if cErr != nil || stateCookie.Value == "" || stateCookie.Value != queryState {
		err = apperr.New(apperr.CodeUnauthorized, "web.handleAuthManifestCallback", "invalid manifest state")
		http.Redirect(w, r, "/login?error=state_expired", http.StatusFound)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: manifestStateCookie, Path: "/", HttpOnly: true, MaxAge: -1})

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		err = apperr.New(apperr.CodeInvalidInput, "web.handleAuthManifestCallback", "missing manifest code")
		http.Redirect(w, r, "/login?error=missing_code", http.StatusFound)
		return
	}

	convURL := s.githubAPIBase() + "/app-manifests/" + url.PathEscape(code) + "/conversions"
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, convURL, nil)
	if reqErr != nil {
		err = apperr.Wrap(apperr.CodeInternal, "web.handleAuthManifestCallback", "failed creating conversion request", reqErr)
		http.Redirect(w, r, "/login?error=manifest_exchange_failed", http.StatusFound)
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")

	resp, doErr := http.DefaultClient.Do(req)
	if doErr != nil {
		err = apperr.Wrap(apperr.CodeUpstreamGitHub, "web.handleAuthManifestCallback", "manifest conversion HTTP failed", doErr)
		http.Redirect(w, r, "/login?error=manifest_exchange_failed", http.StatusFound)
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		err = apperr.New(apperr.CodeUpstreamGitHub, "web.handleAuthManifestCallback", fmt.Sprintf("GitHub manifest conversion returned HTTP %d", resp.StatusCode))
		http.Redirect(w, r, "/login?error=manifest_exchange_failed", http.StatusFound)
		return
	}

	var converted struct {
		ID            int64  `json:"id"`
		Slug          string `json:"slug"`
		Name          string `json:"name"`
		HTMLURL       string `json:"html_url"`
		ClientID      string `json:"client_id"`
		ClientSecret  string `json:"client_secret"`
		WebhookSecret string `json:"webhook_secret"`
		PEM           string `json:"pem"`
	}
	if jErr := json.Unmarshal(raw, &converted); jErr != nil || converted.ID == 0 || converted.ClientID == "" || converted.ClientSecret == "" || converted.PEM == "" {
		err = apperr.New(apperr.CodeUpstreamGitHub, "web.handleAuthManifestCallback", "incomplete credentials returned by GitHub manifest conversion")
		http.Redirect(w, r, "/login?error=manifest_exchange_failed", http.StatusFound)
		return
	}

	sessionSec := strings.TrimSpace(s.cfg.SessionSecret)
	if sessionSec == "" {
		sessionSec = randomHex(32)
	}

	s.authMu.Lock()
	s.authState.appID = converted.ID
	s.authState.appSlug = strings.TrimSpace(converted.Slug)
	s.authState.appHTMLURL = strings.TrimSpace(converted.HTMLURL)
	s.authState.clientID = strings.TrimSpace(converted.ClientID)
	s.authState.clientSecret = strings.TrimSpace(converted.ClientSecret)
	s.authState.webhookSecret = strings.TrimSpace(converted.WebhookSecret)
	if s.authState.sessionSecret == "" {
		s.authState.sessionSecret = sessionSec
	} else {
		sessionSec = s.authState.sessionSecret
	}
	s.authMu.Unlock()

	if liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && liveGW != nil {
		liveGW.ConfigureApp(converted.ID, []byte(converted.PEM))
	}

	_ = s.savePersistedGitHubAppConfig(func(cfg *persistedGitHubAppConfig) {
		cfg.AppID = converted.ID
		cfg.Slug = converted.Slug
		cfg.Name = converted.Name
		cfg.HTMLURL = converted.HTMLURL
		cfg.ClientID = converted.ClientID
		cfg.ClientSecret = converted.ClientSecret
		cfg.WebhookSecret = converted.WebhookSecret
		cfg.PrivateKeyPEM = converted.PEM
		cfg.SessionSecret = sessionSec
	})

	oauthState := randomHex(16)
	secure := s.isSecureCookie(r)
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookie,
		Value:    oauthState,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   600,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     oauthIntentCookie,
		Value:    "install",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   600,
	})

	if converted.Slug != "" {
		http.Redirect(w, r, s.githubWebBase()+"/apps/"+url.PathEscape(converted.Slug)+"/installations/new?state="+url.QueryEscape(oauthState), http.StatusFound)
		return
	}
	http.Redirect(w, r, "/auth/github?intent=install", http.StatusFound)
}

func (s *Server) handleAuthGitHubInstall(w http.ResponseWriter, r *http.Request) {
	if !s.oauthEnabled() {
		http.Redirect(w, r, "/login?connect=1", http.StatusFound)
		return
	}
	slug := s.resolveGitHubAppSlug(r.Context())
	if slug == "" {
		http.Redirect(w, r, "/auth/github?intent=install", http.StatusFound)
		return
	}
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
	http.SetCookie(w, &http.Cookie{
		Name:     oauthIntentCookie,
		Value:    "install",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   600,
	})
	http.Redirect(w, r, s.githubWebBase()+"/apps/"+url.PathEscape(slug)+"/installations/new?state="+url.QueryEscape(state), http.StatusFound)
}

func (s *Server) handleAuthGitHubSetup(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.URL.Query().Get("code")) != "" {
		s.handleAuthCallback(w, r)
		return
	}
	http.Redirect(w, r, "/app?select_repos=1", http.StatusFound)
}

type selectableRepoView struct {
	ID             int64  `json:"id"`
	InstallationID int64  `json:"installation_id"`
	FullName       string `json:"full_name"`
	Owner          string `json:"owner"`
	Name           string `json:"name"`
	DefaultBranch  string `json:"default_branch"`
	IsPrivate      bool   `json:"is_private"`
	Checked        bool   `json:"checked"`
	BackfillStatus string `json:"backfill_status,omitempty"`
}

// handleAPIGitHubRepositories lists all GitHub repositories across the user's connected GitHub App installations
// so they can simply check the repositories where TrimCI should run.
func (s *Server) handleAPIGitHubRepositories(w http.ResponseWriter, r *http.Request) {
	ctx, span := obs.StartSpan(r.Context(), "web.handleAPIGitHubRepositories")
	var err error
	defer span.End(&err)

	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	_, signedIn := s.currentUser(r)
	userToken := s.userTokenForSession(user)
	apiBase := s.githubAPIBase()
	st := s.activeStore()

	instByID := make(map[int64]ghapp.AppInstallationInfo)
	repoByKey := make(map[string]ghapp.RemoteRepositoryInfo)

	// 1. Primary discovery via user OAuth token (`GET /user/installations` + `/user/installations/{id}/repositories`).
	if userToken != "" {
		if userInsts, uErr := fetchUserInstallations(ctx, apiBase, userToken); uErr == nil {
			orgSet := make(map[string]bool, len(user.Orgs)+len(userInsts))
			if user.Login != "" {
				orgSet[strings.ToLower(user.Login)] = true
			}
			for _, o := range user.Orgs {
				orgSet[strings.ToLower(o)] = true
			}
			orgsUpdated := false

			for _, inst := range userInsts {
				instByID[inst.ID] = inst
				_ = ghapp.EnsureOrgAndInstallation(ctx, st, inst.ID, inst.AccountID, inst.AccountLogin, domain.ModeReadOnly)
				if !s.billingConfigured() {
					_ = st.UpdateOrganizationPlan(ctx, "", inst.AccountLogin, domain.PlanTeam)
				}
				if inst.AccountLogin != "" && !orgSet[strings.ToLower(inst.AccountLogin)] {
					orgSet[strings.ToLower(inst.AccountLogin)] = true
					user.Orgs = append(user.Orgs, inst.AccountLogin)
					orgsUpdated = true
				}
				if repos, rErr := fetchUserInstallationRepos(ctx, apiBase, userToken, inst.ID); rErr == nil {
					for _, rp := range repos {
						repoByKey[strings.ToLower(rp.FullName)] = rp
					}
				}
			}
			if orgsUpdated && signedIn {
				s.writeSession(w, r, user)
			}
		}
	}

	// 2. Fallback / complement via GitHub App JWT + Installation tokens (works even after server restarts!).
	if liveGW, isLive := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); isLive && liveGW != nil && liveGW.AppConfigured() {
		if appInsts, aErr := liveGW.ListAppInstallations(ctx); aErr == nil {
			for _, inst := range appInsts {
				if s.oauthEnabled() && !s.canSeeOwner(user, inst.AccountLogin) {
					continue
				}
				if _, exists := instByID[inst.ID]; !exists {
					instByID[inst.ID] = inst
				}
				_ = ghapp.EnsureOrgAndInstallation(ctx, st, inst.ID, inst.AccountID, inst.AccountLogin, domain.ModeReadOnly)
				if !s.billingConfigured() {
					_ = st.UpdateOrganizationPlan(ctx, "", inst.AccountLogin, domain.PlanTeam)
				}
				if repos, rErr := liveGW.ListInstallationRepositories(ctx, inst.ID); rErr == nil {
					for _, rp := range repos {
						key := strings.ToLower(rp.FullName)
						if _, exists := repoByKey[key]; !exists {
							repoByKey[key] = rp
						}
					}
				}
			}
		}
	}

	// 3. Classic OAuth App fallback (when no GitHub App is configured, only GITHUB_CLIENT_ID/SECRET).
	if len(repoByKey) == 0 && userToken != "" && !s.githubAppConfigured() {
		if oauthRepos, oErr := fetchClassicOAuthUserRepos(ctx, apiBase, userToken); oErr == nil {
			for _, rp := range oauthRepos {
				if !s.oauthEnabled() || s.canSeeOwner(user, rp.FullName) {
					repoByKey[strings.ToLower(rp.FullName)] = rp
				}
			}
		}
	}

	// 4. Cross-reference with Store to set `checked` and `backfill_status` (and include any already-tracked repos).
	storedRepos, _ := st.ListRepositories(ctx)
	storedByKey := make(map[string]domain.Repository, len(storedRepos))
	for _, sr := range storedRepos {
		if isSampleRepository(sr) {
			continue
		}
		if s.oauthEnabled() && !s.canSeeOwner(user, sr.FullName) {
			continue
		}
		key := strings.ToLower(sr.FullName)
		storedByKey[key] = sr
		if _, exists := repoByKey[key]; !exists && sr.IsEnabled {
			owner, name, _ := strings.Cut(sr.FullName, "/")
			repoByKey[key] = ghapp.RemoteRepositoryInfo{
				ID:             sr.ID,
				InstallationID: sr.InstallationID,
				FullName:       sr.FullName,
				Owner:          owner,
				Name:           name,
				DefaultBranch:  sr.DefaultBranch,
				IsPrivate:      sr.IsPrivate,
			}
		}
	}

	views := make([]selectableRepoView, 0, len(repoByKey))
	for key, rp := range repoByKey {
		sr, hasStored := storedByKey[key]
		branch := rp.DefaultBranch
		if branch == "" && hasStored && sr.DefaultBranch != "" {
			branch = sr.DefaultBranch
		}
		if branch == "" {
			branch = "main"
		}
		views = append(views, selectableRepoView{
			ID:             rp.ID,
			InstallationID: rp.InstallationID,
			FullName:       rp.FullName,
			Owner:          rp.Owner,
			Name:           rp.Name,
			DefaultBranch:  branch,
			IsPrivate:      rp.IsPrivate,
			Checked:        hasStored && sr.IsEnabled,
			BackfillStatus: sr.BackfillStatus,
		})
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].Checked != views[j].Checked {
			return views[i].Checked
		}
		return strings.ToLower(views[i].FullName) < strings.ToLower(views[j].FullName)
	})

	installations := make([]ghapp.AppInstallationInfo, 0, len(instByID))
	for _, inst := range instByID {
		installations = append(installations, inst)
	}
	sort.Slice(installations, func(i, j int) bool {
		return strings.ToLower(installations[i].AccountLogin) < strings.ToLower(installations[j].AccountLogin)
	})

	slug := s.resolveGitHubAppSlug(ctx)
	installURL := ""
	if slug != "" || s.oauthEnabled() {
		installURL = "/auth/github/install"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"connected":      s.oauthEnabled() && signedIn,
		"app_configured": s.githubAppConfigured(),
		"app_slug":       slug,
		"install_url":    installURL,
		"installations":  installations,
		"repositories":   views,
	})
}

// handleAPIGitHubRepositorySelection saves the user's checked repositories, disables unchecked ones,
// and immediately runs TrimCI's workflow & telemetry audit across the selected repositories.
func (s *Server) handleAPIGitHubRepositorySelection(w http.ResponseWriter, r *http.Request) {
	ctx, span := obs.StartSpan(r.Context(), "web.handleAPIGitHubRepositorySelection")
	var err error
	defer span.End(&err)

	if !guard.VerifySameOriginBrowserPOST(r) {
		err = apperr.New(apperr.CodeForbidden, "web.handleAPIGitHubRepositorySelection", "cross-origin POST rejected")
		writeAppError(w, err)
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}

	var req struct {
		Selected []SelectedRepoEntry `json:"selected"`
		Rescan   bool                `json:"rescan"`
	}
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if readErr != nil || json.Unmarshal(raw, &req) != nil {
		err = apperr.New(apperr.CodeInvalidInput, "web.handleAPIGitHubRepositorySelection", "invalid selection JSON")
		writeAppError(w, err)
		return
	}
	if len(req.Selected) > 200 {
		err = apperr.New(apperr.CodeInvalidInput, "web.handleAPIGitHubRepositorySelection", "select up to 200 repositories at a time")
		writeAppError(w, err)
		return
	}

	selectedMap := make(map[string]SelectedRepoEntry, len(req.Selected))
	normalizedSelected := make([]SelectedRepoEntry, 0, len(req.Selected))
	for _, item := range req.Selected {
		slug := strings.Trim(strings.TrimSpace(item.FullName), "/")
		if !reValidOwnerRepo.MatchString(slug) || strings.Contains(slug, "..") {
			err = apperr.New(apperr.CodeInvalidInput, "web.handleAPIGitHubRepositorySelection", "invalid repository name: "+slug)
			writeAppError(w, err)
			return
		}
		if s.oauthEnabled() && !s.canSeeOwner(user, slug) {
			err = apperr.New(apperr.CodeForbidden, "web.handleAPIGitHubRepositorySelection", "you do not have access to "+slug)
			writeAppError(w, err)
			return
		}
		key := strings.ToLower(slug)
		if _, dup := selectedMap[key]; dup {
			continue
		}
		item.FullName = slug
		if item.DefaultBranch == "" {
			item.DefaultBranch = "main"
		}
		selectedMap[key] = item
		normalizedSelected = append(normalizedSelected, item)
	}

	st := s.activeStore()
	existingRepos, _ := st.ListRepositories(ctx)
	existingByKey := make(map[string]domain.Repository, len(existingRepos))
	for _, repo := range existingRepos {
		if isSampleRepository(repo) {
			continue
		}
		existingByKey[strings.ToLower(repo.FullName)] = repo
		if s.oauthEnabled() && !s.canSeeOwner(user, repo.FullName) {
			continue
		}
		if _, keep := selectedMap[strings.ToLower(repo.FullName)]; !keep && repo.IsEnabled {
			repo.IsEnabled = false
			_ = st.UpsertRepository(ctx, repo)
		}
	}

	var toSync []SelectedRepoEntry
	for _, item := range normalizedSelected {
		owner, _, _ := strings.Cut(item.FullName, "/")
		if item.InstallationID > 0 {
			_ = ghapp.EnsureOrgAndInstallation(ctx, st, item.InstallationID, 0, owner, domain.ModeReadOnly)
		}
		if !s.billingConfigured() {
			if _, gErr := st.GetOrganizationByLogin(ctx, owner); gErr != nil {
				_ = st.UpsertOrganization(ctx, domain.Organization{
					GitHubOrgID:      stripeOrgID(owner),
					Login:            owner,
					Plan:             domain.PlanTeam,
					DefaultObjective: domain.ObjectiveCostFirst,
					CreatedAt:        time.Now().UTC(),
				})
			} else {
				_ = st.UpdateOrganizationPlan(ctx, "", owner, domain.PlanTeam)
			}
		}

		key := strings.ToLower(item.FullName)
		if existing, found := existingByKey[key]; found && existing.BackfillStatus == "completed" && !req.Rescan {
			if !existing.IsEnabled || (item.InstallationID > 0 && existing.InstallationID != item.InstallationID) {
				existing.IsEnabled = true
				if item.InstallationID > 0 {
					existing.InstallationID = item.InstallationID
				}
				_ = st.UpsertRepository(ctx, existing)
			}
			continue
		}

		repoID := item.ID
		if existing, found := existingByKey[key]; found && existing.ID > 0 {
			repoID = existing.ID
		}
		if repoID <= 0 {
			repoID = stripeOrgID(item.FullName)
		}
		_ = st.UpsertRepository(ctx, domain.Repository{
			ID:             repoID,
			InstallationID: item.InstallationID,
			FullName:       item.FullName,
			DefaultBranch:  item.DefaultBranch,
			IsPrivate:      item.IsPrivate,
			IsEnabled:      true,
			BackfillStatus: "scanning",
			Config:         domain.DefaultRepoConfig(),
			CreatedAt:      time.Now().UTC(),
		})
		item.ID = repoID
		toSync = append(toSync, item)
	}

	// Persist checked repositories for this workspace.
	s.authMu.Lock()
	s.authState.selectedRepos = append([]SelectedRepoEntry(nil), normalizedSelected...)
	s.authMu.Unlock()
	_ = s.savePersistedGitHubAppConfig(func(cfg *persistedGitHubAppConfig) {
		cfg.SelectedRepos = normalizedSelected
	})

	userToken := s.userTokenForSession(user)
	const maxImmediateSync = 3
	immediate := toSync
	var deferred []SelectedRepoEntry
	if len(toSync) > maxImmediateSync {
		immediate = toSync[:maxImmediateSync]
		deferred = toSync[maxImmediateSync:]
	}

	if len(immediate) > 0 {
		var wg sync.WaitGroup
		errCh := make(chan error, len(immediate))
		for _, target := range immediate {
			wg.Add(1)
			go func(entry SelectedRepoEntry) {
				defer wg.Done()
				owner, name, _ := strings.Cut(entry.FullName, "/")
				syncCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				gw := s.gatewayForRepoSync(entry.InstallationID, userToken)
				orch := ghapp.NewOrchestrator(st, gw, s.cfg.Analyzer, s.cfg.Patcher, nil)
				if _, sErr := orch.SyncAndAuditRepository(syncCtx, entry.InstallationID, owner, name, true); sErr != nil {
					slog.Warn("immediate repository sync failed", slog.String("repo", entry.FullName), slog.String("error", sErr.Error()))
					errCh <- sErr
				}
			}(target)
		}
		wg.Wait()
		close(errCh)
		if len(toSync) == 1 && len(errCh) == 1 {
			syncErr := <-errCh
			err = syncErr
			writeAppError(w, syncErr)
			return
		}
	}

	for _, entry := range deferred {
		owner, name, _ := strings.Cut(entry.FullName, "/")
		if s.cfg.Queue != nil && entry.InstallationID > 0 {
			_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobRepoBackfillAndAudit, entry.InstallationID, BackfillJobPayload{
				InstallationID: entry.InstallationID,
				Owner:          owner,
				Repo:           name,
			}, 0)
		} else {
			go func(item SelectedRepoEntry, tok string) {
				bgCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				o, n, _ := strings.Cut(item.FullName, "/")
				gw := s.gatewayForRepoSync(item.InstallationID, tok)
				orch := ghapp.NewOrchestrator(st, gw, s.cfg.Analyzer, s.cfg.Patcher, nil)
				_, _ = orch.SyncAndAuditRepository(bgCtx, item.InstallationID, o, n, true)
			}(entry, userToken)
		}
	}

	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

func (s *Server) gatewayForRepoSync(installationID int64, userToken string) ghapp.GitHubGateway {
	if s.cfg.GitHub != nil {
		if liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && liveGW != nil {
			if installationID > 0 && liveGW.AppConfigured() {
				return liveGW
			}
			if userToken != "" {
				return liveGW.WithPersonalToken(userToken)
			}
			return liveGW
		}
		// Custom / fake test gateway injected into ServerConfig.GitHub
		return s.cfg.GitHub
	}
	return ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{
		RateLimiter:   ratelimit.NewTracker(8),
		PersonalToken: strings.TrimSpace(userToken),
	})
}

func (s *Server) resolveInstallationForOwner(ctx context.Context, owner, userToken string) int64 {
	st := s.activeStore()
	if repos, err := st.ListRepositories(ctx); err == nil {
		for _, r := range repos {
			if r.InstallationID > 0 && strings.EqualFold(strings.SplitN(r.FullName, "/", 2)[0], owner) {
				return r.InstallationID
			}
		}
	}
	if userToken != "" {
		if insts, err := fetchUserInstallations(ctx, s.githubAPIBase(), userToken); err == nil {
			for _, inst := range insts {
				if strings.EqualFold(inst.AccountLogin, owner) {
					return inst.ID
				}
			}
		}
	}
	if liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && liveGW != nil && liveGW.AppConfigured() {
		if insts, err := liveGW.ListAppInstallations(ctx); err == nil {
			for _, inst := range insts {
				if strings.EqualFold(inst.AccountLogin, owner) {
					return inst.ID
				}
			}
		}
	}
	return 0
}

func fetchUserInstallations(ctx context.Context, apiBase, userToken string) ([]ghapp.AppInstallationInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/user/installations?per_page=100", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.New(apperr.CodeUpstreamGitHub, "web.fetchUserInstallations", "GitHub installations lookup failed")
	}
	var payload struct {
		Installations []struct {
			ID          int64  `json:"id"`
			SuspendedAt *any   `json:"suspended_at"`
			Account     struct {
				ID        int64  `json:"id"`
				Login     string `json:"login"`
				Type      string `json:"type"`
				AvatarURL string `json:"avatar_url"`
			} `json:"account"`
		} `json:"installations"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil, apperr.New(apperr.CodeUpstreamGitHub, "web.fetchUserInstallations", "invalid GitHub installations JSON")
	}
	var out []ghapp.AppInstallationInfo
	for _, inst := range payload.Installations {
		if inst.ID <= 0 || inst.Account.Login == "" || inst.SuspendedAt != nil {
			continue
		}
		out = append(out, ghapp.AppInstallationInfo{
			ID:           inst.ID,
			AccountID:    inst.Account.ID,
			AccountLogin: inst.Account.Login,
			AccountType:  inst.Account.Type,
			AvatarURL:    inst.Account.AvatarURL,
		})
	}
	return out, nil
}

func fetchUserInstallationRepos(ctx context.Context, apiBase, userToken string, installationID int64) ([]ghapp.RemoteRepositoryInfo, error) {
	var out []ghapp.RemoteRepositoryInfo
	for page := 1; page <= 3; page++ {
		endpoint := fmt.Sprintf("%s/user/installations/%d/repositories?per_page=100&page=%d", apiBase, installationID, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+userToken)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, apperr.New(apperr.CodeUpstreamGitHub, "web.fetchUserInstallationRepos", "failed listing installation repositories")
		}
		var payload struct {
			TotalCount   int `json:"total_count"`
			Repositories []struct {
				ID            int64  `json:"id"`
				FullName      string `json:"full_name"`
				DefaultBranch string `json:"default_branch"`
				Private       bool   `json:"private"`
			} `json:"repositories"`
		}
		if json.Unmarshal(raw, &payload) != nil {
			return nil, apperr.New(apperr.CodeUpstreamGitHub, "web.fetchUserInstallationRepos", "invalid installation repositories JSON")
		}
		for _, rp := range payload.Repositories {
			if rp.FullName == "" {
				continue
			}
			owner, name, _ := strings.Cut(rp.FullName, "/")
			branch := rp.DefaultBranch
			if branch == "" {
				branch = "main"
			}
			out = append(out, ghapp.RemoteRepositoryInfo{
				ID:             rp.ID,
				InstallationID: installationID,
				FullName:       rp.FullName,
				Owner:          owner,
				Name:           name,
				DefaultBranch:  branch,
				IsPrivate:      rp.Private,
			})
		}
		if len(payload.Repositories) < 100 || len(out) >= payload.TotalCount {
			break
		}
	}
	return out, nil
}

func fetchClassicOAuthUserRepos(ctx context.Context, apiBase, userToken string) ([]ghapp.RemoteRepositoryInfo, error) {
	endpoint := apiBase + "/user/repos?per_page=100&sort=updated&affiliation=owner,organization_member"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "TrimCI-Autopilot/1.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.New(apperr.CodeUpstreamGitHub, "web.fetchClassicOAuthUserRepos", "failed listing user repositories")
	}
	var payload []struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil, apperr.New(apperr.CodeUpstreamGitHub, "web.fetchClassicOAuthUserRepos", "invalid user repositories JSON")
	}
	out := make([]ghapp.RemoteRepositoryInfo, 0, len(payload))
	for _, rp := range payload {
		if rp.FullName == "" {
			continue
		}
		owner, name, _ := strings.Cut(rp.FullName, "/")
		branch := rp.DefaultBranch
		if branch == "" {
			branch = "main"
		}
		out = append(out, ghapp.RemoteRepositoryInfo{
			ID:            rp.ID,
			FullName:      rp.FullName,
			Owner:         owner,
			Name:          name,
			DefaultBranch: branch,
			IsPrivate:     rp.Private,
		})
	}
	return out, nil
}
