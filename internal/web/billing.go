package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/trimci/trimci/internal/teams"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/trimci/trimci/internal/guard"
)

func creditPackSize() int64 {
	n, e := strconv.ParseInt(os.Getenv("TRIMCI_CREDIT_PACK_SIZE"), 10, 64)
	if e != nil || n <= 0 {
		return 100
	}
	return n
}
func (s *Server) creditMetadata(workspace string, amount int64) string {
	h := hmac.New(sha256.New, []byte(s.cfg.StripeWebhookSecret))
	fmt.Fprintf(h, "%s:%d", workspace, amount)
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Server) handleBillingCheckout(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		teamError(w, teams.ErrForbidden)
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
	if !s.billingConfigured() {
		teamError(w, teams.ErrInvalid)
		return
	}
	var req struct {
		Plan string `json:"plan"`
	}
	if !teamRead(w, r, &req) {
		return
	}
	if req.Plan != "credits" {
		teamError(w, teams.ErrInvalid)
		return
	}
	base := strings.TrimRight(s.cfg.PublicBaseURL, "/")
	if base == "" {
		base = s.externalBaseURL(r)
	}
	amount := creditPackSize()
	form := url.Values{"mode": {"payment"}, "success_url": {base + "/settings?billing=success"}, "cancel_url": {base + "/settings?billing=cancel"}, "line_items[0][price]": {s.cfg.StripePriceCredits}, "line_items[0][quantity]": {"1"}, "metadata[workspace_id]": {a.ID}, "metadata[credits]": {strconv.FormatInt(amount, 10)}, "metadata[signature]": {s.creditMetadata(a.ID, amount)}}
	httpReq, e := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if e != nil {
		teamError(w, e)
		return
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.cfg.StripeSecretKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, e := http.DefaultClient.Do(httpReq)
	if e != nil {
		teamError(w, e)
		return
	}
	defer resp.Body.Close()
	var out struct {
		URL string `json:"url"`
	}
	if resp.StatusCode >= 300 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil || out.URL == "" {
		teamError(w, errors.New("stripe checkout failed"))
		return
	}
	writeJSON(w, 200, map[string]string{"url": out.URL})
}
