package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
)

func (s *Server) handleBillingCheckout(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleBillingCheckout", "cross-origin POST rejected"))
		return
	}
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(s.cfg.StripeSecretKey) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleBillingCheckout", "billing is not configured"))
		return
	}
	var req struct {
		Plan  string `json:"plan"`
		Login string `json:"login"`
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 8*1024))
	_ = json.Unmarshal(raw, &req)
	plan := domain.PlanTier(strings.ToLower(strings.TrimSpace(req.Plan)))
	if plan != domain.PlanPro && plan != domain.PlanTeam {
		plan = domain.PlanPro
	}
	price := s.cfg.StripePricePro
	if plan == domain.PlanTeam {
		price = s.cfg.StripePriceTeam
	}
	if strings.TrimSpace(price) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleBillingCheckout", "billing price is not configured"))
		return
	}
	login := strings.TrimSpace(req.Login)
	if login == "" {
		login = user.Login
	}
	if s.oauthEnabled() && !s.canSeeOwner(user, login+"/x") {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleBillingCheckout", "you cannot bill that organization"))
		return
	}
	base := strings.TrimRight(s.cfg.PublicBaseURL, "/")
	if base == "" {
		base = "http://" + r.Host
	}
	form := url.Values{}
	form.Set("mode", "subscription")
	form.Set("success_url", base+"/?billing=success")
	form.Set("cancel_url", base+"/?billing=cancel")
	form.Set("line_items[0][price]", price)
	form.Set("line_items[0][quantity]", "1")
	form.Set("metadata[github_org_login]", login)
	form.Set("metadata[plan_tier]", string(plan))
	form.Set("subscription_data[metadata][github_org_login]", login)
	form.Set("subscription_data[metadata][plan_tier]", string(plan))

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if err != nil {
		writeAppError(w, err)
		return
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.cfg.StripeSecretKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		writeAppError(w, apperr.New(apperr.CodeInternal, "web.handleBillingCheckout", "stripe checkout failed"))
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		URL string `json:"url"`
	}
	if resp.StatusCode >= 300 || json.Unmarshal(body, &out) != nil || out.URL == "" {
		writeAppError(w, apperr.New(apperr.CodeInternal, "web.handleBillingCheckout", "stripe checkout failed"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": out.URL})
}

func (s *Server) privateRepoLimitReached(r *http.Request, owner string, addingPrivate bool) bool {
	if !addingPrivate {
		return false
	}
	st := s.activeStore()
	org, err := st.GetOrganizationByLogin(r.Context(), owner)
	plan := domain.PlanFree
	if err == nil && org.Plan.IsValid() {
		plan = org.Plan
	}
	limit := plan.MaxPrivateRepos()
	if limit < 0 {
		return false
	}
	repos, _ := st.ListRepositories(r.Context())
	count := 0
	for _, repo := range repos {
		if !repo.IsPrivate || !repo.IsEnabled {
			continue
		}
		if parts := strings.SplitN(repo.FullName, "/", 2); len(parts) == 2 && strings.EqualFold(parts[0], owner) {
			count++
		}
	}
	return count >= limit
}
