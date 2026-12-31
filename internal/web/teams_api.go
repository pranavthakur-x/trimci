package web

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"os"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/teams"
)

const teamCookie = "trimci_workspace"

func (s *Server) teamIdentity(r *http.Request) (teams.Identity, error) {
	u, ok := s.currentUser(r)
	if !ok || u.GitHubID <= 0 || s.userTokenForSession(u) == "" {
		return teams.Identity{}, teams.ErrForbidden
	}
	return teams.Identity{ID: u.GitHubID, Login: u.Login, Emails: u.Emails}, nil
}
func (s *Server) teamAccess(r *http.Request) (teams.Access, error) {
	i, e := s.teamIdentity(r)
	if e != nil {
		return teams.Access{}, e
	}
	c, e := r.Cookie(teamCookie)
	if e != nil || c.Value == "" {
		return teams.Access{}, teams.ErrNotFound
	}
	return s.teams.Access(r.Context(), c.Value, i)
}
func (s *Server) teamSession(r *http.Request) map[string]any {
	out := map[string]any{"workspaces": []teams.Access{}, "workspace": nil, "verified_email": false}
	i, e := s.teamIdentity(r)
	if e != nil {
		return out
	}
	out["verified_email"] = len(i.Emails) > 0
	if all, e := s.teams.List(r.Context(), i); e == nil {
		out["workspaces"] = all
	}
	if active, e := s.teamAccess(r); e == nil {
		out["workspace"] = active
	}
	return out
}
func (s *Server) setTeamCookie(w http.ResponseWriter, r *http.Request, id string) {
	http.SetCookie(w, &http.Cookie{Name: teamCookie, Value: id, Path: "/", HttpOnly: true, Secure: s.isSecureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: 60 * 60 * 24 * 365})
}
func teamError(w http.ResponseWriter, e error) {
	code := http.StatusInternalServerError
	message := "The request could not be completed"
	switch {
	case errors.Is(e, teams.ErrForbidden):
		code = http.StatusForbidden
		message = e.Error()
	case errors.Is(e, teams.ErrNotFound):
		code = http.StatusNotFound
		message = e.Error()
	case errors.Is(e, teams.ErrInvalid):
		code = http.StatusBadRequest
		message = e.Error()
	case errors.Is(e, teams.ErrConflict):
		code = http.StatusConflict
		message = e.Error()
	}
	writeJSON(w, code, map[string]string{"message": message})
}
func teamRead(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 16384))
	if dec.Decode(v) != nil {
		teamError(w, teams.ErrInvalid)
		return false
	}
	return true
}
func (s *Server) registerTeamRoutes() {
	s.mux.HandleFunc("POST /api/v1/teams/create", s.handleTeamCreate)
	s.mux.HandleFunc("POST /api/v1/teams/switch", s.handleTeamSwitch)
	s.mux.HandleFunc("GET /api/v1/teams/manage", s.handleTeamManage)
	s.mux.HandleFunc("POST /api/v1/teams/invite", s.handleTeamInvite)
	s.mux.HandleFunc("POST /api/v1/teams/resend", s.handleTeamResend)
	s.mux.HandleFunc("POST /api/v1/teams/revoke", s.handleTeamRevoke)
	s.mux.HandleFunc("POST /api/v1/teams/member", s.handleTeamMember)
	s.mux.HandleFunc("POST /api/v1/teams/join", s.handleTeamJoin)
}
func (s *Server) teamPost(w http.ResponseWriter, r *http.Request) (teams.Identity, bool) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		teamError(w, teams.ErrForbidden)
		return teams.Identity{}, false
	}
	i, e := s.teamIdentity(r)
	if e != nil {
		teamError(w, e)
		return i, false
	}
	return i, true
}
func (s *Server) handleTeamCreate(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	var p struct {
		Name string `json:"name"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	a, e := s.teams.Create(r.Context(), i, p.Name)
	if e != nil {
		teamError(w, e)
		return
	}
	s.setTeamCookie(w, r, a.ID)
	writeJSON(w, 200, a)
}
func (s *Server) handleTeamSwitch(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	var p struct {
		ID string `json:"id"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	a, e := s.teams.Access(r.Context(), p.ID, i)
	if e != nil {
		teamError(w, e)
		return
	}
	s.setTeamCookie(w, r, a.ID)
	writeJSON(w, 200, a)
}
func (s *Server) handleTeamManage(w http.ResponseWriter, r *http.Request) {
	i, e := s.teamIdentity(r)
	if e != nil {
		teamError(w, e)
		return
	}
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	ms, inv, e := s.teams.Manage(r.Context(), a.ID, i)
	if e != nil {
		teamError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"members": ms, "invites": inv, "email_configured": smtpConfigured()})
}
func (s *Server) handleTeamInvite(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	var p struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	token, e := s.teams.Invite(r.Context(), a.ID, i, p.Email, p.Role)
	if e != nil {
		teamError(w, e)
		return
	}
	s.teamInviteResult(w, r, p.Email, token)
}
func (s *Server) handleTeamResend(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	var p struct {
		ID string `json:"id"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	token, email, e := s.teams.Resend(r.Context(), a.ID, i, p.ID)
	if e != nil {
		teamError(w, e)
		return
	}
	s.teamInviteResult(w, r, email, token)
}
func (s *Server) handleTeamRevoke(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	var p struct {
		ID string `json:"id"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	if e = s.teams.Revoke(r.Context(), a.ID, i, p.ID); e != nil {
		teamError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) handleTeamMember(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return
	}
	var p struct {
		ID   int64  `json:"id"`
		Role string `json:"role"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	if e = s.teams.Member(r.Context(), a.ID, i, p.ID, p.Role); e != nil {
		teamError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) handleTeamJoin(w http.ResponseWriter, r *http.Request) {
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	var p struct {
		Token string `json:"token"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	user, ok := s.currentUser(r)
	if !ok {
		teamError(w, teams.ErrForbidden)
		return
	}
	i.Emails = fetchVerifiedEmails(r, s.githubAPIBase(), s.userTokenForSession(user))
	if len(i.Emails) == 0 {
		teamError(w, teams.ErrForbidden)
		return
	}
	a, e := s.teams.Join(r.Context(), i, p.Token)
	if e != nil {
		teamError(w, e)
		return
	}
	s.setTeamCookie(w, r, a.ID)
	writeJSON(w, 200, a)
}
func smtpConfigured() bool {
	return os.Getenv("TRIMCI_SMTP_HOST") != "" && os.Getenv("TRIMCI_SMTP_FROM") != ""
}
func (s *Server) teamInviteResult(w http.ResponseWriter, r *http.Request, email, token string) {
	link := s.externalBaseURL(r) + "/join#token=" + token
	sent := false
	if smtpConfigured() {
		host := os.Getenv("TRIMCI_SMTP_HOST")
		port := os.Getenv("TRIMCI_SMTP_PORT")
		if port == "" {
			port = "587"
		}
		from := os.Getenv("TRIMCI_SMTP_FROM")
		user := os.Getenv("TRIMCI_SMTP_USER")
		password := os.Getenv("TRIMCI_SMTP_PASSWORD")
		var auth smtp.Auth
		if user != "" {
			auth = smtp.PlainAuth("", user, password, host)
		}
		if !strings.ContainsAny(from, "\r\n") && !strings.ContainsAny(email, "\r\n") {
			msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: Your TrimCI invitation\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nYou have been invited to a TrimCI workspace. Open this link within 72 hours:\r\n%s\r\n", from, email, link)
			sent = sendTeamMail(host, port, auth, from, email, msg) == nil
		}
	}
	writeJSON(w, 200, map[string]any{"url": link, "emailed": sent})
}

// sendTeamMail requires TLS even when SMTP authentication is not configured.
func sendTeamMail(host, port string, auth smtp.Auth, from, to, msg string) error {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); !ok {
		return errors.New("SMTP server does not offer STARTTLS")
	}
	if err = client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
		return err
	}
	if auth != nil {
		if err = client.Auth(auth); err != nil {
			return err
		}
	}
	if err = client.Mail(from); err != nil {
		return err
	}
	if err = client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = io.WriteString(w, msg); err != nil {
		_ = w.Close()
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func (s *Server) repoInTeam(ctx context.Context, workspaceID string, repoID int64) bool {
	id, err := s.teams.WorkspaceForRepo(ctx, repoID)
	return err == nil && id == workspaceID && id != ""
}
func (s *Server) teamProcessing(w http.ResponseWriter, r *http.Request) (teams.Access, bool) {
	a, err := s.teamAccess(r)
	if err != nil {
		teamError(w, err)
		return a, false
	}
	if a.Role == "viewer" {
		teamError(w, teams.ErrForbidden)
		return a, false
	}
	return a, true
}
func (s *Server) chargeTeam(w http.ResponseWriter, r *http.Request, a teams.Access, amount int64) (func(), bool) {
	key, err := secureTeamKey()
	if err == nil {
		err = s.teams.Debit(r.Context(), a.ID, amount, key)
	}
	if errors.Is(err, teams.ErrInsufficientCredits) {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"message": "Insufficient credits"})
		return nil, false
	}
	if err != nil {
		teamError(w, err)
		return nil, false
	}
	refund := func() {
		_ = s.teams.Grant(context.WithoutCancel(r.Context()), a.ID, amount, "refund:"+key)
	}
	return refund, true
}
func secureTeamKey() (string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return "request:" + hex.EncodeToString(b), nil
}
