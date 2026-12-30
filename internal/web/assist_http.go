package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/ledger"
)

func (s *Server) assistClient() assist.Client {
	return assist.Client{APIKey: s.cfg.OpenAIAPIKey, BaseURL: s.cfg.OpenAIBaseURL, Model: s.cfg.OpenAIModel}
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
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.FindingID) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleFindingQuestion", "invalid request"))
		return
	}
	finding, fErr := s.activeStore().GetFinding(r.Context(), req.FindingID)
	if fErr != nil {
		writeAppError(w, fErr)
		return
	}
	repo, rErr := s.activeStore().GetRepository(r.Context(), finding.RepoID)
	if rErr != nil || !repo.IsEnabled || (s.oauthEnabled() && !s.canSeeOwner(user, repo.FullName)) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleFindingQuestion", "you cannot view that repository"))
		return
	}
	if s.assistClient().Enabled() && !s.aiLimiter.Allow(user.Login, time.Now()) {
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleFindingQuestion", "AI request limit reached. Try again in a minute."))
		return
	}
	var answer string
	if chat {
		answer, err = s.assistClient().Chat(r.Context(), finding, req.Question)
	} else {
		answer, err = s.assistClient().Explain(r.Context(), finding)
	}
	if err != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleFindingQuestion", err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"answer": answer})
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
