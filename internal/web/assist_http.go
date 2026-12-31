package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/ledger"
	"github.com/trimci/trimci/internal/teams"
)

var aiModelIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,119}$`)

// AssistClient returns the active operator-configured AI client with the selected dynamic model.
func (s *Server) AssistClient() assist.Client {
	return s.assistClient()
}

func (s *Server) assistClient() assist.Client {
	s.aiMu.RLock()
	dyn := s.aiDynamicSet
	state := s.aiState
	s.aiMu.RUnlock()
	if dyn {
		return assist.Client{
			Provider:        state.Provider,
			APIKey:          state.APIKey,
			BaseURL:         state.BaseURL,
			Model:           state.Model,
			MaxTokens:       state.MaxTokens,
			ReasoningEffort: state.ReasoningEffort,
		}
	}
	maxTokens := s.cfg.OpenAIMaxTokens
	if maxTokens == 0 {
		if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("OPENAI_MAX_TOKENS"))); err == nil && v > 0 {
			maxTokens = v
		}
	}
	effort := strings.TrimSpace(s.cfg.OpenAIReasoningEffort)
	if effort == "" {
		effort = strings.TrimSpace(os.Getenv("OPENAI_REASONING_EFFORT"))
	}
	return assist.Client{
		APIKey:          s.cfg.OpenAIAPIKey,
		BaseURL:         s.cfg.OpenAIBaseURL,
		Model:           s.cfg.OpenAIModel,
		MaxTokens:       maxTokens,
		ReasoningEffort: effort,
	}
}

type aiModelSettingsRequest struct {
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
}

type aiModelSettingsResponse struct {
	Configured      bool   `json:"configured"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
}

type aiModelTestResponse struct {
	OK              bool     `json:"ok"`
	Model           string   `json:"model"`
	Reply           string   `json:"reply,omitempty"`
	LatencyMS       int64    `json:"latency_ms"`
	AvailableModels []string `json:"available_models,omitempty"`
	Error           string   `json:"error,omitempty"`
}

func buildAIModelSettingsResponse(c assist.Client) aiModelSettingsResponse {
	if !c.Enabled() {
		return aiModelSettingsResponse{
			Configured: false,
		}
	}
	return aiModelSettingsResponse{
		Configured:      true,
		Model:           c.EffectiveModel(),
		ReasoningEffort: strings.TrimSpace(c.ReasoningEffort),
	}
}

func (s *Server) requireTeamManager(w http.ResponseWriter, r *http.Request) (sessionUser, bool) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return sessionUser{}, false
	}
	active, err := s.teamAccess(r)
	if err != nil {
		teamError(w, err)
		return sessionUser{}, false
	}
	if active.Role != "owner" && active.Role != "admin" {
		teamError(w, teams.ErrForbidden)
		return sessionUser{}, false
	}
	return user, true
}

func validateModelSelection(req aiModelSettingsRequest) (string, string, error) {
	model := strings.TrimSpace(req.Model)
	if !aiModelIDRE.MatchString(model) {
		return "", "", apperr.New(apperr.CodeInvalidInput, "web.aiSettings", "Enter a valid model identifier.")
	}
	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	switch effort {
	case "", "low", "medium", "high":
	default:
		return "", "", apperr.New(apperr.CodeInvalidInput, "web.aiSettings", "Reasoning effort must be empty, low, medium, or high.")
	}
	return model, effort, nil
}

func (s *Server) handleGetAISettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireTeamManager(w, r); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, buildAIModelSettingsResponse(s.assistClient()))
}

func (s *Server) handleSaveAISettings(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleSaveAISettings", "cross-origin POST rejected"))
		return
	}
	if _, ok := s.requireTeamManager(w, r); !ok {
		return
	}
	existing := s.assistClient()
	if !existing.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "AI is not configured on this server."})
		return
	}
	var req aiModelSettingsRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleSaveAISettings", "invalid model settings payload"))
		return
	}
	model, effort, vErr := validateModelSelection(req)
	if vErr != nil {
		writeAppError(w, vErr)
		return
	}
	updated := persistedAIConfig{
		Provider:        existing.Provider,
		BaseURL:         assist.NormalizeBaseURL(existing.BaseURL),
		Model:           model,
		APIKey:          existing.APIKey,
		MaxTokens:       existing.MaxTokens,
		ReasoningEffort: effort,
	}
	if updated.MaxTokens <= 0 {
		updated.MaxTokens = 5120
	}

	s.aiMu.Lock()
	s.aiState = updated
	s.aiDynamicSet = true
	s.aiMu.Unlock()
	if saveErr := s.savePersistedGitHubAppConfig(func(c *persistedGitHubAppConfig) {
		copyCfg := updated
		c.AI = &copyCfg
	}); saveErr != nil {
		writeAppError(w, saveErr)
		return
	}
	if s.cfg.OnAIConfigChange != nil {
		s.cfg.OnAIConfigChange(s.assistClient())
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, buildAIModelSettingsResponse(s.assistClient()))
}

func (s *Server) handleTestAISettings(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleTestAISettings", "cross-origin POST rejected"))
		return
	}
	user, ok := s.requireTeamManager(w, r)
	if !ok {
		return
	}
	existing := s.assistClient()
	if !existing.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "AI is not configured on this server."})
		return
	}
	if !s.aiLimiter.Allow("aitest:"+user.Login, time.Now()) {
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleTestAISettings", "Too many test requests. Try again in a moment."))
		return
	}
	var req aiModelSettingsRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleTestAISettings", "invalid AI test payload"))
		return
	}
	model, effort, vErr := validateModelSelection(req)
	if vErr != nil {
		writeAppError(w, vErr)
		return
	}
	client := existing
	client.Model = model
	client.ReasoningEffort = effort

	res, _ := client.TestConnection(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, aiModelTestResponse{
		OK:              res.OK,
		Model:           res.Model,
		Reply:           res.Reply,
		LatencyMS:       res.LatencyMS,
		AvailableModels: res.AvailableModels,
		Error:           res.Error,
	})
}

func (s *Server) handleListAIModels(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleListAIModels", "cross-origin POST rejected"))
		return
	}
	user, ok := s.requireTeamManager(w, r)
	if !ok {
		return
	}
	existing := s.assistClient()
	if !existing.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "AI is not configured on this server."})
		return
	}
	if !s.aiLimiter.Allow("aimodels:"+user.Login, time.Now()) {
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleListAIModels", "Too many model requests. Try again in a moment."))
		return
	}
	models, mErr := existing.ListModels(r.Context())
	if mErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"message": guard.ScrubSecrets(mErr.Error())})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleGetAIModels(w http.ResponseWriter, r *http.Request) {
	if _, err := s.teamAccess(r); err != nil {
		teamError(w, err)
		return
	}
	client := s.assistClient()
	w.Header().Set("Cache-Control", "no-store")
	if !client.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":    false,
			"default_model": "",
			"models":        []string{},
		})
		return
	}
	base := assist.NormalizeBaseURL(client.BaseURL)
	defaultModel := client.EffectiveModel()

	s.aiModelsMu.Lock()
	cached := s.aiModelsCache
	fresh := s.aiModelsBaseURL == base && time.Since(s.aiModelsCachedAt) < 2*time.Minute && len(cached) > 0
	s.aiModelsMu.Unlock()

	models := cached
	if !fresh {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		fetched, err := client.ListModels(ctx)
		cancel()
		if err == nil && len(fetched) > 0 {
			models = fetched
			s.aiModelsMu.Lock()
			s.aiModelsCache = fetched
			s.aiModelsBaseURL = base
			s.aiModelsCachedAt = time.Now()
			s.aiModelsMu.Unlock()
		}
	}

	out := make([]string, 0, len(models)+1)
	seen := make(map[string]bool, len(models)+1)
	if defaultModel != "" {
		out = append(out, defaultModel)
		seen[defaultModel] = true
	}
	for _, m := range models {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configured":    true,
		"default_model": defaultModel,
		"models":        out,
	})
}

func (s *Server) handleAPIExplain(w http.ResponseWriter, r *http.Request) {
	s.handleFindingQuestion(w, r, false)
}

func (s *Server) handleAPIChat(w http.ResponseWriter, r *http.Request) {
	s.handleFindingQuestion(w, r, true)
}

func (s *Server) handleFindingQuestion(w http.ResponseWriter, r *http.Request, chat bool) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleFindingQuestion", "cross-origin POST rejected"))
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		FindingID string `json:"finding_id"`
		Question  string `json:"question"`
		Model     string `json:"model"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.FindingID) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleFindingQuestion", "invalid request"))
		return
	}
	finding, fErr := s.activeStore().GetFinding(r.Context(), req.FindingID)
	finding = reviewFinding(finding)
	if fErr != nil {
		writeAppError(w, fErr)
		return
	}
	active, ok := s.teamProcessing(w, r)
	if !ok {
		return
	}
	repo, rErr := s.activeStore().GetRepository(r.Context(), finding.RepoID)
	if rErr != nil || !repo.IsEnabled || !s.repoInTeam(r.Context(), active.ID, repo.ID) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleFindingQuestion", "you cannot view that repository"))
		return
	}
	if chat && strings.TrimSpace(req.Question) == "" {
		teamError(w, teams.ErrInvalid)
		return
	}
	client := s.assistClient()
	if !client.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "AI is not configured"})
		return
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		if !aiModelIDRE.MatchString(m) {
			writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleFindingQuestion", "invalid model identifier"))
			return
		}
		client.Model = m
	}
	if !s.aiLimiter.Allow(user.Login, time.Now()) {
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleFindingQuestion", "AI request limit reached. Try again in a minute."))
		return
	}
	key, keyErr := secureTeamKey()
	if keyErr != nil {
		teamError(w, keyErr)
		return
	}
	if e := s.teams.Debit(r.Context(), active.ID, 1, key); e != nil {
		if errors.Is(e, teams.ErrInsufficientCredits) {
			writeJSON(w, http.StatusPaymentRequired, map[string]string{"message": "Insufficient credits"})
		} else {
			teamError(w, e)
		}
		return
	}
	repoCtx := &assist.RepoContext{
		FullName: repo.FullName, IsPrivate: repo.IsPrivate,
		RequiredChecks: repo.Governance.RequiredStatusChecks,
		MergeQueue:     repo.Governance.MergeQueueEnabled,
	}
	if files, e := s.activeStore().ListWorkflowFiles(r.Context(), repo.ID); e == nil {
		stacks, checks := evaluateRepoValidationChecks(r.Context(), repo, files)
		repoCtx.Stacks = stacks
		for _, chk := range checks {
			if chk.Status == "pass" {
				continue
			}
			repoCtx.Recommendations = append(repoCtx.Recommendations, chk.Title+". "+chk.Detail)
		}
	}

	var answer string
	if chat {
		answer, err = client.ChatWithContext(r.Context(), finding, repoCtx, req.Question)
	} else {
		answer, err = client.ExplainWithContext(r.Context(), finding, repoCtx)
	}
	if err != nil {
		if refundErr := s.teams.Grant(context.WithoutCancel(r.Context()), active.ID, 1, "refund:"+key); refundErr != nil {
			teamError(w, refundErr)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"message": "AI is unavailable. Please try again."})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"answer": answer,
		"model":  client.EffectiveModel(),
	})
}

func (s *Server) handleAPISlackSettings(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPISlackSettings", "cross-origin POST rejected"))
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Login      string `json:"login"`
		WebhookURL string `json:"webhook_url"`
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 8*1024))
	if json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.WebhookURL) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPISlackSettings", "webhook URL is required"))
		return
	}
	login := strings.TrimSpace(req.Login)
	if login == "" {
		login = user.Login
	}
	if s.oauthEnabled() && !s.canSeeOwner(user, login+"/x") {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPISlackSettings", "you cannot change that organization"))
		return
	}
	if _, err := guard.ValidateExternalHTTPSURL(req.WebhookURL, []string{"hooks.slack.com", "hooks.slack-gov.com"}); err != nil {
		writeAppError(w, err)
		return
	}
	if err := s.activeStore().UpdateOrganizationSlackWebhook(r.Context(), login, req.WebhookURL); err != nil {
		_ = s.activeStore().UpsertOrganization(r.Context(), domain.Organization{
			Login:            login,
			GitHubOrgID:      stripeOrgID(login),
			Plan:             domain.PlanFree,
			DefaultObjective: domain.ObjectiveCostFirst,
		})
		if err = s.activeStore().UpdateOrganizationSlackWebhook(r.Context(), login, req.WebhookURL); err != nil {
			writeAppError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (s *Server) SendOrgSlackDigest(r *http.Request, login string) {
	org, err := s.activeStore().GetOrganizationByLogin(r.Context(), login)
	if err != nil || strings.TrimSpace(org.SlackWebhookURL) == "" {
		return
	}
	savings, _ := ledger.OrganizationSavings(r.Context(), s.activeStore(), login)
	msg := ledger.RenderSlackMonthlyDigest(login, org.Plan, 0, savings, 0, 0)
	_ = ledger.SendSlackDigest(r.Context(), org.SlackWebhookURL, msg, nil)
}
