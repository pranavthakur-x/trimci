package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/ratelimit"
	"github.com/trimci/trimci/internal/teams"
)

// SelectedRepoEntry persists a checked repository across in-memory local server restarts.
type SelectedRepoEntry struct {
	ID             int64  `json:"id,omitempty"`
	InstallationID int64  `json:"installation_id"`
	FullName       string `json:"full_name"`
	DefaultBranch  string `json:"default_branch,omitempty"`
	IsPrivate      bool   `json:"is_private,omitempty"`
}

type persistedAIConfig struct {
	Provider        string `json:"provider,omitempty"`
	BaseURL         string `json:"base_url,omitempty"`
	Model           string `json:"model,omitempty"`
	APIKey          string `json:"api_key,omitempty"`
	MaxTokens       int    `json:"max_tokens,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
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
	AI            *persistedAIConfig  `json:"ai,omitempty"`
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

	liveMatches := true
	if gw, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && gw != nil && gw.ActiveAppID() > 0 && gw.ActiveAppID() != saved.AppID {
		liveMatches = false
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
	matchesClient := liveMatches && s.authState.clientID != "" && s.authState.clientID == strings.TrimSpace(saved.ClientID)
	if matchesClient && s.authState.appID == 0 && saved.AppID > 0 {
		s.authState.appID = saved.AppID
	}
	if matchesClient && s.authState.appSlug == "" && saved.Slug != "" {
		s.authState.appSlug = strings.TrimSpace(saved.Slug)
	}
	if matchesClient && s.authState.appHTMLURL == "" && saved.HTMLURL != "" {
		s.authState.appHTMLURL = strings.TrimSpace(saved.HTMLURL)
	}
	if len(saved.SelectedRepos) > 0 {
		s.authState.selectedRepos = append([]SelectedRepoEntry(nil), saved.SelectedRepos...)
	}
	s.authMu.Unlock()

	if saved.AI != nil && strings.TrimSpace(s.cfg.OpenAIAPIKey) == "" {
		s.aiMu.Lock()
		s.aiState = *saved.AI
		s.aiDynamicSet = true
		s.aiMu.Unlock()
	}

	if liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && liveGW != nil && matchesClient && saved.AppID > 0 && strings.TrimSpace(saved.PrivateKeyPEM) != "" {
		liveGW.ConfigureAppIfUnset(saved.AppID, []byte(saved.PrivateKeyPEM))
	}
}

// reloadLocalAppIfMissing only fills an empty live gateway for the active OAuth client.
// A file fingerprint avoids reparsing an unchanged config on every refresh.
func (s *Server) reloadLocalAppIfMissing() {
	gw, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway)
	if !ok || gw == nil || gw.AppConfigured() {
		return
	}
	path := strings.TrimSpace(s.cfg.AppConfigPath)
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 || info.Size() > 64*1024 || !info.Mode().IsRegular() {
		return
	}
	stamp := fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	s.authMu.Lock()
	if s.authState.appReloadStamp == stamp {
		s.authMu.Unlock()
		return
	}
	s.authState.appReloadStamp = stamp
	s.authMu.Unlock()
	file, err := os.Open(path)
	if err != nil {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	_ = file.Close()
	if err != nil || len(raw) > 64*1024 {
		return
	}
	var saved persistedGitHubAppConfig
	if json.Unmarshal(raw, &saved) != nil || saved.AppID <= 0 || strings.TrimSpace(saved.ClientID) == "" || strings.TrimSpace(saved.PrivateKeyPEM) == "" {
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.authState.clientID != strings.TrimSpace(saved.ClientID) || (s.authState.appID > 0 && s.authState.appID != saved.AppID) {
		return
	}
	if !gw.ConfigureAppIfUnset(saved.AppID, []byte(saved.PrivateKeyPEM)) {
		return
	}
	s.authState.appID = saved.AppID
	if s.authState.appSlug == "" {
		s.authState.appSlug = strings.TrimSpace(saved.Slug)
	}
	if s.authState.appHTMLURL == "" {
		s.authState.appHTMLURL = strings.TrimSpace(saved.HTMLURL)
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

var githubAppSlugPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,98}[A-Za-z0-9])?$`)

func (s *Server) resolveGitHubAppSlug(ctx context.Context) string {
	s.authMu.RLock()
	slug := s.authState.appSlug
	s.authMu.RUnlock()
	if githubAppSlugPattern.MatchString(slug) {
		return slug
	}
	liveGW, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway)
	if !ok || liveGW == nil || !liveGW.AppConfigured() {
		return ""
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	fetchedSlug, htmlURL, err := liveGW.FetchAppSlug(lookupCtx)
	if err != nil || !githubAppSlugPattern.MatchString(fetchedSlug) {
		return ""
	}
	s.authMu.Lock()
	if !githubAppSlugPattern.MatchString(s.authState.appSlug) {
		s.authState.appSlug = fetchedSlug
	}
	if s.authState.appHTMLURL == "" && htmlURL != "" {
		s.authState.appHTMLURL = htmlURL
	}
	slug = s.authState.appSlug
	s.authMu.Unlock()
	return slug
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

func (s *Server) handleAuthGitHubInstall(w http.ResponseWriter, r *http.Request) {
	if !s.oauthEnabled() {
		http.Redirect(w, r, "/login?connect=1", http.StatusFound)
		return
	}
	slug := s.resolveGitHubAppSlug(r.Context())
	if slug == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "GitHub App installation is unavailable until its App slug is configured."})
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
func (s *Server) accessibleGitHubRepos(ctx context.Context, user sessionUser) ([]ghapp.RemoteRepositoryInfo, error) {
	token := s.userTokenForSession(user)
	if token == "" {
		return nil, apperr.New(apperr.CodeUnauthorized, "web.repositories", "Sign in again to access GitHub repositories")
	}
	if !s.githubAppLogin() {
		return fetchClassicOAuthUserRepos(ctx, s.githubAPIBase(), token)
	}
	insts, err := fetchUserInstallations(ctx, s.githubAPIBase(), token)
	if err != nil {
		return nil, err
	}
	var result []ghapp.RemoteRepositoryInfo
	for _, inst := range insts {
		repos, e := fetchUserInstallationRepos(ctx, s.githubAPIBase(), token, inst.ID)
		if e != nil {
			return nil, e
		}
		result = append(result, repos...)
	}
	return result, nil
}
func (s *Server) handleAPIGitHubRepositories(w http.ResponseWriter, r *http.Request) {
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	repos, e := s.accessibleGitHubRepos(r.Context(), user)
	if e != nil {
		writeAppError(w, e)
		return
	}
	stored, _ := s.activeStore().ListRepositories(r.Context())
	byID := map[int64]domain.Repository{}
	for _, repo := range stored {
		byID[repo.ID] = repo
	}
	views := []selectableRepoView{}
	for _, rp := range repos {
		owner, e := s.teams.WorkspaceForRepo(r.Context(), rp.ID)
		if e != nil {
			teamError(w, e)
			return
		}
		if owner != "" && owner != a.ID {
			continue
		}
		sr := byID[rp.ID]
		views = append(views, selectableRepoView{ID: rp.ID, InstallationID: rp.InstallationID, FullName: rp.FullName, Owner: rp.Owner, Name: rp.Name, DefaultBranch: rp.DefaultBranch, IsPrivate: rp.IsPrivate, Checked: owner == a.ID && sr.IsEnabled, BackfillStatus: sr.BackfillStatus})
	}
	sort.Slice(views, func(i, j int) bool { return strings.ToLower(views[i].FullName) < strings.ToLower(views[j].FullName) })
	slug := s.resolveGitHubAppSlug(r.Context())
	installURL := ""
	if slug != "" {
		installURL = "/auth/github/install"
	}
	writeJSON(w, 200, map[string]any{"connected": true, "app_configured": s.githubAppConfigured(), "app_slug": slug, "install_url": installURL, "installations": []any{}, "repositories": views})
}
func (s *Server) handleAPIGitHubRepositorySelection(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		teamError(w, teams.ErrForbidden)
		return
	}
	a, ok := s.teamProcessing(w, r)
	if !ok {
		return
	}
	if a.Role != "owner" && a.Role != "admin" {
		teamError(w, teams.ErrForbidden)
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
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	if err := decoder.Decode(&req); err != nil || req.Selected == nil {
		teamError(w, teams.ErrInvalid)
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		teamError(w, teams.ErrInvalid)
		return
	}
	if len(req.Selected) > 200 {
		teamError(w, teams.ErrInvalid)
		return
	}
	available, e := s.accessibleGitHubRepos(r.Context(), user)
	if e != nil {
		writeAppError(w, e)
		return
	}
	allowed := map[int64]ghapp.RemoteRepositoryInfo{}
	for _, rp := range available {
		if rp.ID > 0 {
			allowed[rp.ID] = rp
		}
	}
	picked := map[int64]ghapp.RemoteRepositoryInfo{}
	for _, item := range req.Selected {
		rp, exists := allowed[item.ID]
		if !exists || !strings.EqualFold(item.FullName, rp.FullName) {
			teamError(w, teams.ErrForbidden)
			return
		}
		if rp.InstallationID <= 0 {
			writeJSON(w, 400, map[string]string{"message": "Install the GitHub App for this repository before scanning"})
			return
		}
		picked[item.ID] = rp
	}
	ctx := r.Context()
	st := s.activeStore()
	stored, e := st.ListRepositories(ctx)
	if e != nil {
		teamError(w, e)
		return
	}
	byID := map[int64]domain.Repository{}
	for _, rp := range stored {
		byID[rp.ID] = rp
	}
	var scans []ghapp.RemoteRepositoryInfo
	var newly []int64
	for id, rp := range picked {
		owner, e := s.teams.WorkspaceForRepo(ctx, id)
		if e != nil {
			teamError(w, e)
			return
		}
		if owner != "" && owner != a.ID {
			teamError(w, teams.ErrConflict)
			return
		}
		if owner == "" {
			newly = append(newly, id)
		}
		old, exists := byID[id]
		if old.BackfillStatus != "scanning" && (req.Rescan || !exists || old.BackfillStatus != "completed") {
			scans = append(scans, rp)
		}
	}
	if len(scans) > 0 && (!s.githubAppLogin() || !s.githubAppConfigured()) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "GitHub App signing credentials are required before scanning repositories. Contact your administrator to finish setup."})
		return
	}
	// This fast check avoids minting installation tokens for work the workspace cannot afford.
	// BindAndDebit below remains the authoritative atomic check.
	if int64(len(scans)) > a.Credits {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"message": "Insufficient credits"})
		return
	}
	if len(scans) > 0 {
		if live, ok := s.cfg.GitHub.(*ghapp.LiveGitHubGateway); ok && live != nil {
			verifyCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			seenInstallations := map[int64]bool{}
			for _, rp := range scans {
				if !seenInstallations[rp.InstallationID] {
					if err := live.VerifyInstallationAccess(verifyCtx, rp.InstallationID); err != nil {
						writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "GitHub App installation authentication failed. Check the App signing credentials and installation."})
						return
					}
					seenInstallations[rp.InstallationID] = true
				}
			}
		}
	}
	key, e := secureTeamKey()
	if e != nil {
		teamError(w, e)
		return
	}
	scanIDs := make([]int64, 0, len(scans))
	for _, rp := range scans {
		scanIDs = append(scanIDs, rp.ID)
	}
	e = s.teams.BindAndDebit(ctx, a.ID, newly, scanIDs, int64(len(scans)), key)
	if errors.Is(e, teams.ErrInsufficientCredits) {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"message": "Insufficient credits"})
		return
	}
	if e != nil {
		teamError(w, e)
		return
	}

	for _, old := range stored {
		if s.repoInTeam(ctx, a.ID, old.ID) {
			if _, visible := allowed[old.ID]; visible {
				if _, keep := picked[old.ID]; !keep && old.IsEnabled {
					old.IsEnabled = false
					_ = st.UpsertRepository(ctx, old)
				}
			}
		}
	}
	scanning := map[int64]bool{}
	for _, rp := range scans {
		scanning[rp.ID] = true
	}
	for id, rp := range picked {
		if e = ghapp.EnsureOrgAndInstallation(ctx, st, rp.InstallationID, 0, rp.Owner, domain.ModeReadOnly); e != nil {
			if len(scans) > 0 {
				for _, scan := range scans {
					_ = s.teams.FinishScan(context.WithoutCancel(ctx), a.ID, scan.ID, key, true)
				}
			}
			teamError(w, e)
			return
		}
		old, exists := byID[id]
		if !exists {
			old = domain.Repository{ID: id, Config: domain.DefaultRepoConfig(), CreatedAt: time.Now().UTC()}
		}
		old.FullName = rp.FullName
		old.InstallationID = rp.InstallationID
		old.DefaultBranch = rp.DefaultBranch
		old.IsPrivate = rp.IsPrivate
		old.IsEnabled = true
		if scanning[id] {
			old.BackfillStatus = "scanning"
		}
		if e = st.UpsertRepository(ctx, old); e != nil {
			if len(scans) > 0 {
				for _, scan := range scans {
					_ = s.teams.FinishScan(context.WithoutCancel(ctx), a.ID, scan.ID, key, true)
				}
			}
			teamError(w, e)
			return
		}
	}
	if s.cfg.Queue != nil {
		for _, rp := range scans {
			payload := BackfillJobPayload{WorkspaceID: a.ID, RepoID: rp.ID, ChargeKey: key, InstallationID: rp.InstallationID, Owner: rp.Owner, Repo: rp.Name}
			if _, enqueueErr := s.cfg.Queue.Enqueue(ctx, queue.JobRepoBackfillAndAudit, rp.InstallationID, payload, 0); enqueueErr != nil {
				if record, getErr := st.GetRepository(context.WithoutCancel(ctx), rp.ID); getErr == nil {
					record.BackfillStatus = "failed"
					_ = st.UpsertRepository(context.WithoutCancel(ctx), record)
				}
				_ = s.teams.FinishScan(context.WithoutCancel(ctx), a.ID, rp.ID, key, true)
			}
		}
		writeJSON(w, 200, s.buildDashboardSnapshot(r))
		return
	}
	for index, rp := range scans {
		gw := s.gatewayForRepoSync(rp.InstallationID, s.userTokenForSession(user))
		orch := ghapp.NewOrchestrator(st, ghapp.WithRepositoryIdentity(gw, rp.ID), s.cfg.Analyzer, s.cfg.Patcher, nil)
		if _, e = orch.SyncAndAuditRepository(ctx, rp.InstallationID, rp.Owner, rp.Name, true); e != nil {
			for _, failed := range scans[index:] {
				if record, getErr := st.GetRepository(ctx, failed.ID); getErr == nil {
					record.BackfillStatus = "failed"
					_ = st.UpsertRepository(ctx, record)
				}
			}
			for _, scan := range scans[index:] {
				_ = s.teams.FinishScan(context.WithoutCancel(ctx), a.ID, scan.ID, key, true)
			}
			writeAppError(w, e)
			return
		}
		_ = s.teams.FinishScan(context.WithoutCancel(ctx), a.ID, rp.ID, key, false)
	}
	writeJSON(w, 200, s.buildDashboardSnapshot(r))
}

func parsePublicRepoSlug(raw string) (string, string, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://github.com/")
	s = strings.TrimPrefix(s, "http://github.com/")
	s = strings.TrimPrefix(s, "github.com/")
	s = strings.Trim(s, "/")
	s = strings.TrimSuffix(s, ".git")
	parts := strings.Split(s, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	owner, name := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if !reValidGitHubHandle.MatchString(owner) || name == "" || len(name) > 100 || strings.Contains(name, "..") {
		return "", "", false
	}
	for _, ch := range name {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.') {
			return "", "", false
		}
	}
	return owner, name, true
}

// handleAPIAddPublicRepository adds any public GitHub repository (owner/repo or URL) to the active
// workspace in strictly read-only mode so users can test TrimCI on real public CI history immediately.
func (s *Server) handleAPIAddPublicRepository(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		teamError(w, teams.ErrForbidden)
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	if a.Role != "owner" && a.Role != "admin" {
		teamError(w, teams.ErrForbidden)
		return
	}
	var req struct {
		Repo string `json:"repo"`
	}
	if !teamRead(w, r, &req) {
		return
	}
	owner, name, valid := parsePublicRepoSlug(req.Repo)
	if !valid {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Enter a public GitHub repository like owner/repo or https://github.com/owner/repo."})
		return
	}

	ctx := r.Context()
	st := s.activeStore()
	gw := s.gatewayForRepoSync(0, s.userTokenForSession(user))

	probeCtx, cancelProbe := context.WithTimeout(ctx, 12*time.Second)
	repo, _, fErr := gw.FetchRepositorySnapshot(probeCtx, 0, owner, name)
	cancelProbe()
	if fErr != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Could not fetch public repository " + owner + "/" + name + " from GitHub."})
		return
	}
	if repo.IsPrivate {
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "Only public repositories can be added here. Use Select repositories to connect private repositories via the GitHub App."})
		return
	}
	if err := s.teams.Bind(ctx, a.ID, repo.ID); err != nil {
		teamError(w, err)
		return
	}
	if err := ghapp.EnsureOrgAndInstallation(ctx, st, 0, repo.OwnerGitHubID, owner, domain.ModeReadOnly); err != nil {
		teamError(w, err)
		return
	}
	repo.InstallationID = 0
	repo.IsEnabled = true
	repo.BackfillStatus = "scanning"
	repo.Config = domain.DefaultRepoConfig()
	repo.Config.Mode = domain.ModeReadOnly
	if err := st.UpsertRepository(ctx, repo); err != nil {
		teamError(w, err)
		return
	}

	done := make(chan error, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				done <- apperr.New(apperr.CodeInternal, "web.publicRepoScan", "public repository scan panicked")
			}
		}()
		scanCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		orch := ghapp.NewOrchestrator(st, ghapp.WithRepositoryIdentity(gw, repo.ID), s.cfg.Analyzer, s.cfg.Patcher, nil)
		_, sErr := orch.SyncAndAuditRepository(scanCtx, 0, owner, name, true)
		if sErr != nil {
			if cur, gErr := st.GetRepository(context.Background(), repo.ID); gErr == nil {
				cur.BackfillStatus = "failed"
				_ = st.UpsertRepository(context.Background(), cur)
			}
		}
		done <- sErr
	}()

	status := "scanning"
	select {
	case scanErr := <-done:
		if scanErr != nil {
			writeAppError(w, scanErr)
			return
		}
		status = "completed"
	case <-time.After(12 * time.Second):
		status = "scanning"
	case <-ctx.Done():
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"repository": repo.FullName,
		"repo_id":    repo.ID,
		"status":     status,
		"dashboard":  s.buildDashboardSnapshot(r),
	})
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
			ID          int64 `json:"id"`
			SuspendedAt *any  `json:"suspended_at"`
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
