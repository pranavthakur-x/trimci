package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/investigation"
	"github.com/trimci/trimci/internal/teams"
)

type reviewState struct {
	mu       sync.Mutex
	data     map[string]reviewRecord
	calls    map[string][]time.Time
	inFlight map[string]bool
}
type reviewRecord struct {
	ID          string               `json:"id"`
	FindingID   string               `json:"finding_id,omitempty"`
	Revision    uint64               `json:"revision,omitempty"`
	Report      investigation.Report `json:"report"`
	Patches     []*domain.Finding    `json:"patches"`
	Decisions   map[int]string       `json:"decisions"`
	Preferences map[string]int       `json:"preferences"`
	Requests    []string             `json:"requests"`
	Billing     *billingSummary      `json:"billing,omitempty"`
}
type billingSummary struct {
	From         string  `json:"from"`
	To           string  `json:"to"`
	Actual       float64 `json:"actual"`
	Gross        float64 `json:"gross"`
	Discount     float64 `json:"discount"`
	Estimated    float64 `json:"estimated"`
	Minutes      float64 `json:"minutes"`
	MatchedDays  int     `json:"matched_days"`
	ImportedDays int     `json:"imported_days"`
	ImportedAt   string  `json:"imported_at"`
}
type reviewFeedback struct {
	Note     int    `json:"note"`
	Decision string `json:"decision"`
}

func reviewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}
func (s *Server) reviewUpdate(ctx context.Context, workspace string, repo int64, fn func(*reviewRecord) error) error {
	key := workspace + ":" + strconv.FormatInt(repo, 10)
	if provider, ok := s.activeStore().(interface{ Pool() *pgxpool.Pool }); ok {
		pool := provider.Pool()

		tx, e := pool.Begin(ctx)
		if e != nil {
			return e
		}
		defer tx.Rollback(ctx)
		if _, e = tx.Exec(ctx, `INSERT INTO trimci_investigations(workspace,repo_id,data) VALUES($1,$2,'{}'::jsonb) ON CONFLICT DO NOTHING`, workspace, repo); e != nil {
			return e
		}
		var raw []byte
		if e = tx.QueryRow(ctx, `SELECT data FROM trimci_investigations WHERE workspace=$1 AND repo_id=$2 FOR UPDATE`, workspace, repo).Scan(&raw); e != nil {
			return e
		}
		var rec reviewRecord
		if e = json.Unmarshal(raw, &rec); e != nil {
			return e
		}
		if e = fn(&rec); e != nil {
			return e
		}
		raw, e = json.Marshal(rec)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, `UPDATE trimci_investigations SET data=$3 WHERE workspace=$1 AND repo_id=$2`, workspace, repo, raw); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	s.reviews.mu.Lock()
	defer s.reviews.mu.Unlock()
	if s.reviews.data == nil {
		s.reviews.data = map[string]reviewRecord{}
	}
	rec := cloneReview(s.reviews.data[key])
	if e := fn(&rec); e != nil {
		return e
	}
	s.reviews.data[key] = cloneReview(rec)
	return nil
}
func cloneReview(r reviewRecord) reviewRecord {
	b, _ := json.Marshal(r)
	var result reviewRecord
	_ = json.Unmarshal(b, &result)
	return result
}
func (s *Server) reviewRead(ctx context.Context, workspace string, repo int64) (reviewRecord, error) {
	if p, ok := s.activeStore().(interface{ Pool() *pgxpool.Pool }); ok {
		var raw []byte
		err := p.Pool().QueryRow(ctx, `SELECT data FROM trimci_investigations WHERE workspace=$1 AND repo_id=$2`, workspace, repo).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return reviewRecord{}, nil
		}
		if err != nil {
			return reviewRecord{}, err
		}
		var r reviewRecord
		err = json.Unmarshal(raw, &r)
		return r, err
	}
	s.reviews.mu.Lock()
	defer s.reviews.mu.Unlock()
	return cloneReview(s.reviews.data[workspace+":"+strconv.FormatInt(repo, 10)]), nil
}
func (s *Server) registerInvestigationRoutes() {
	s.mux.HandleFunc("GET /api/v1/investigation", s.getInvestigation)
	s.mux.HandleFunc("POST /api/v1/investigation", s.postInvestigation)
	s.mux.HandleFunc("POST /api/v1/investigation/decision", s.decideInvestigation)
	s.mux.HandleFunc("POST /api/v1/investigation/billing", s.importInvestigationBilling)
}
func (s *Server) investigationAccess(w http.ResponseWriter, r *http.Request, repo int64, write bool) (teams.Access, bool) {
	a, e := s.teamAccess(r)
	if e != nil {
		teamError(w, e)
		return a, false
	}
	stored, repoErr := s.activeStore().GetRepository(r.Context(), repo)
	if repo <= 0 || repoErr != nil || !stored.IsEnabled || !s.repoInTeam(r.Context(), a.ID, repo) {
		teamError(w, teams.ErrNotFound)
		return a, false
	}
	if write && (!guard.VerifySameOriginBrowserPOST(r) || a.Role == "viewer") {
		teamError(w, teams.ErrForbidden)
		return a, false
	}
	return a, true
}
func (s *Server) investigationInput(ctx context.Context, id int64) (investigation.Input, error) {
	st := s.activeStore()
	repo, e := st.GetRepository(ctx, id)
	if e != nil {
		return investigation.Input{}, e
	}
	files, e := st.ListWorkflowFiles(ctx, id)
	if e != nil {
		return investigation.Input{}, e
	}
	runs, e := st.ListWorkflowRuns(ctx, id, time.Now().UTC().Add(-90*24*time.Hour))
	if e != nil {
		return investigation.Input{}, e
	}
	jobs, e := st.ListWorkflowJobs(ctx, id, time.Now().UTC().Add(-90*24*time.Hour))
	if e != nil {
		return investigation.Input{}, e
	}
	findings, e := st.ListFindings(ctx, id)
	if e != nil {
		return investigation.Input{}, e
	}
	for i := range findings {
		findings[i] = reviewFinding(findings[i])
	}
	return investigation.Input{Repo: repo, Files: files, Runs: runs, Jobs: jobs, Findings: findings, Client: s.assistClient()}, nil
}
func respondInvestigation(w http.ResponseWriter, report investigation.Report, rec reviewRecord) {
	// Older persisted reports may contain context-bearing diffs from earlier versions.
	for i := range report.Notes {
		report.Notes[i].Diff = investigation.SafeNumericDiff(report.Notes[i].Workflow, report.Notes[i].Diff)
	}
	f := []reviewFeedback{}
	for i := 0; i < len(report.Notes); i++ {
		if d := rec.Decisions[i]; d != "" {
			f = append(f, reviewFeedback{i, d})
		}
	}
	req := rec.Requests
	if req == nil {
		req = []string{}
	}
	writeJSON(w, 200, map[string]any{"report": report, "review_id": rec.ID, "finding_id": rec.FindingID, "feedback": f, "requests": req, "billing": rec.Billing})
}
func (s *Server) getInvestigation(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("repo_id"), 10, 64)
	a, ok := s.investigationAccess(w, r, id, false)
	if !ok {
		return
	}
	in, e := s.investigationInput(r.Context(), id)
	if e != nil {
		teamError(w, e)
		return
	}
	in.ProfileAt = time.Now().UTC()
	report, e := investigation.Build(r.Context(), in)
	if e != nil {
		teamError(w, e)
		return
	}
	rec, e := s.reviewRead(r.Context(), a.ID, id)
	if e != nil {
		teamError(w, e)
		return
	}
	if rec.ID != "" {
		report.Notes = rec.Report.Notes
		report.Inspected = rec.Report.Inspected
		report.AINotice = rec.Report.AINotice
	}
	respondInvestigation(w, report, rec)
}
func (s *Server) postInvestigation(w http.ResponseWriter, r *http.Request) {
	var p struct {
		RepoID    int64   `json:"repo_id"`
		Request   string  `json:"request"`
		ReviewID  string  `json:"review_id"`
		FindingID *string `json:"finding_id"`
	}
	body, readErr := io.ReadAll(io.LimitReader(r.Body, 4097))
	if readErr != nil || len(body) > 4096 {
		teamError(w, teams.ErrInvalid)
		return
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil {
		teamError(w, teams.ErrInvalid)
		return
	}
	var trailing any
	if dec.Decode(&trailing) != io.EOF {
		teamError(w, teams.ErrInvalid)
		return
	}
	a, ok := s.investigationAccess(w, r, p.RepoID, true)
	if !ok {
		return
	}
	p.Request = strings.TrimSpace(p.Request)
	if !safeInvestigationRequest(p.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Please enter a request of up to 2,000 bytes using ordinary text. Remove credentials, pasted scripts and control characters."})
		return
	}
	if !s.cfgAIEnabled() {
		teamError(w, teams.ErrInvalid)
		return
	}
	in, e := s.investigationInput(r.Context(), p.RepoID)
	if e != nil {
		teamError(w, e)
		return
	}
	prev, e := s.reviewRead(r.Context(), a.ID, p.RepoID)
	if e == nil && p.ReviewID != prev.ID {
		e = teams.ErrConflict
	}
	if e != nil {
		teamError(w, e)
		return
	}
	selected := prev.FindingID
	if p.FindingID != nil {
		selected = strings.TrimSpace(*p.FindingID)
	}
	var target *domain.Finding
	if selected != "" {
		for i := range in.Findings {
			if in.Findings[i].ID == selected && in.Findings[i].RepoID == p.RepoID {
				target = &in.Findings[i]
				break
			}
		}
		if target == nil {
			teamError(w, teams.ErrNotFound)
			return
		}
	}
	evidence, e := investigation.Build(r.Context(), in)
	if e != nil {
		teamError(w, e)
		return
	}
	usable := false
	for _, wf := range evidence.Workflows {
		for _, job := range wf.Jobs {
			if target == nil || (wf.Path == target.WorkflowPath && job.ID == target.JobID) {
				usable = true
			}
		}
	}
	if !usable {
		writeJSON(w, 400, map[string]string{"message": "No matching workflow job evidence is available for review."})
		return
	}
	if target != nil {
		prs, err := s.activeStore().ListOptimizationPRs(r.Context(), p.RepoID)
		if err != nil {
			teamError(w, err)
			return
		}
		var matched *domain.OptimizationPR
		for i := range prs {
			if prs[i].FindingID == target.ID {
				matched = &prs[i]
				break
			}
		}
		in.Context = investigation.ContextFor(*target, matched)
		if in.Context == nil {
			teamError(w, teams.ErrInvalid)
			return
		}
	}
	sameContext := selected == prev.FindingID
	in.AI = true
	in.Request = p.Request
	if sameContext {
		in.Preferences = prev.Preferences
		for i, n := range prev.Report.Notes {
			if len(in.Previous) >= 4 {
				break
			}
			var patch *domain.Finding
			if i < len(prev.Patches) {
				patch = prev.Patches[i]
			}
			in.Previous = append(in.Previous, investigation.PreviousNote(n, prev.Decisions[i], patch))
		}
		start := max(0, len(prev.Requests)-4)
		for _, request := range prev.Requests[start:] {
			if safeInvestigationRequest(request) {
				in.PreviousRequests = append(in.PreviousRequests, request)
			}
		}
	}
	release, allowed := s.beginInvestigation(a.ID)
	if !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"message": "Too many investigations; please try again shortly."})
		return
	}
	defer release()

	id := reviewID()
	if id == "" {
		teamError(w, teams.ErrInvalid)
		return
	}
	key := "investigation:" + id
	if e = s.teams.Debit(r.Context(), a.ID, 1, key); e != nil {
		if errors.Is(e, teams.ErrInsufficientCredits) {
			writeJSON(w, 402, map[string]string{"message": e.Error()})
		} else {
			teamError(w, e)
		}
		return
	}
	refund := func() { _ = s.teams.Grant(context.WithoutCancel(r.Context()), a.ID, 1, "refund:"+id) }
	report, e := investigation.Build(r.Context(), in)
	if e != nil || report.AINotice != "" {
		refund()
		if e != nil {
			teamError(w, e)
			return
		}
		if sameContext {
			if prev.ID != "" {
				report.Notes = prev.Report.Notes
				report.Inspected = prev.Report.Inspected
			}
			respondInvestigation(w, report, prev)
			return
		}
		// A failed review in a new context must not expose or retain old notes or decisions.
		report.Notes = []investigation.Note{}
		report.Inspected = []investigation.Selection{}
		reset := reviewRecord{ID: id, FindingID: selected, Report: report, Decisions: map[int]string{}, Billing: prev.Billing}
		e = s.reviewUpdate(r.Context(), a.ID, p.RepoID, func(v *reviewRecord) error {
			if v.ID != prev.ID || v.Revision != prev.Revision {
				return teams.ErrConflict
			}
			reset.Billing = v.Billing
			*v = reset
			return nil
		})
		if e != nil {
			teamError(w, e)
			return
		}
		respondInvestigation(w, report, reset)
		return
	}
	rec := reviewRecord{ID: id, FindingID: selected, Report: report, Decisions: map[int]string{}, Billing: prev.Billing}
	if sameContext {
		rec.Preferences = prev.Preferences
		rec.Requests = append(rec.Requests, prev.Requests...)
	}
	rec.Requests = append(rec.Requests, p.Request)
	if len(rec.Requests) > 20 {
		rec.Requests = rec.Requests[len(rec.Requests)-20:]
	}
	for _, n := range report.Notes {
		rec.Patches = append(rec.Patches, n.Patch)
	}
	e = s.reviewUpdate(r.Context(), a.ID, p.RepoID, func(v *reviewRecord) error {
		if v.ID != prev.ID || v.Revision != prev.Revision {
			return teams.ErrConflict
		}
		if sameContext {
			rec.Preferences = v.Preferences
		}
		rec.Billing = v.Billing
		*v = rec
		return nil
	})
	if e != nil {
		refund()
		teamError(w, e)
		return
	}
	respondInvestigation(w, report, rec)
}
func (s *Server) cfgAIEnabled() bool { return s.assistClient().Enabled() }
func (s *Server) decideInvestigation(w http.ResponseWriter, r *http.Request) {
	var p struct {
		RepoID   int64  `json:"repo_id"`
		ReviewID string `json:"review_id"`
		Note     int    `json:"note"`
		Decision string `json:"decision"`
	}
	if !teamRead(w, r, &p) {
		return
	}
	a, ok := s.investigationAccess(w, r, p.RepoID, true)
	if !ok {
		return
	}
	if p.Decision != "accept" && p.Decision != "reject" && p.Decision != "clear" {
		teamError(w, teams.ErrInvalid)
		return
	}
	e := s.reviewUpdate(r.Context(), a.ID, p.RepoID, func(v *reviewRecord) error {
		if v.ID == "" || p.ReviewID != v.ID {
			return teams.ErrConflict
		}
		if p.Note < 0 || p.Note >= len(v.Report.Notes) {
			return teams.ErrInvalid
		}
		if v.Decisions == nil {
			v.Decisions = map[int]string{}
		}
		if v.Preferences == nil {
			v.Preferences = map[string]int{}
		}
		if p.Note < len(v.Patches) && v.Patches[p.Note] != nil {
			rule := string(v.Patches[p.Note].RuleID)
			if v.Decisions[p.Note] == "accept" {
				v.Preferences[rule]--
			} else if v.Decisions[p.Note] == "reject" {
				v.Preferences[rule]++
			}
			if p.Decision == "accept" {
				v.Preferences[rule]++
			} else if p.Decision == "reject" {
				v.Preferences[rule]--
			}
		}
		v.Revision++
		if p.Decision == "clear" {
			delete(v.Decisions, p.Note)
		} else {
			v.Decisions[p.Note] = p.Decision
		}
		return nil
	})
	if e != nil {
		teamError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type usageItem struct {
	Date         string   `json:"date"`
	Product      string   `json:"product"`
	SKU          string   `json:"sku"`
	Quantity     *float64 `json:"quantity"`
	UnitType     string   `json:"unitType"`
	PricePerUnit *float64 `json:"pricePerUnit"`
	Gross        *float64 `json:"grossAmount"`
	Discount     *float64 `json:"discountAmount"`
	Net          *float64 `json:"netAmount"`
	Organization string   `json:"organizationName"`
	Repository   string   `json:"repositoryName"`
}

func (s *Server) importInvestigationBilling(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("repo_id"), 10, 64)
	a, ok := s.investigationAccess(w, r, id, true)
	if !ok {
		return
	}
	if a.Role != "owner" && a.Role != "admin" {
		teamError(w, teams.ErrForbidden)
		return
	}
	in, e := s.investigationInput(r.Context(), id)
	if e != nil {
		teamError(w, e)
		return
	}
	var payload struct {
		Usage []usageItem `json:"usageItems"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024+1))
	if dec.Decode(&payload) != nil || len(payload.Usage) > 20000 {
		teamError(w, teams.ErrInvalid)
		return
	}
	var trailing any
	if dec.Decode(&trailing) != io.EOF {
		teamError(w, teams.ErrInvalid)
		return
	}
	days := completeBillingDays(in.Jobs)
	matched := map[string]bool{}
	imported := map[string]bool{}
	b := billingSummary{ImportedAt: time.Now().UTC().Format(time.RFC3339)}
	for _, v := range payload.Usage {
		d, err := time.Parse("2006-01-02", v.Date)
		if err != nil || v.Product != "Actions" || !strings.EqualFold(v.UnitType, "minutes") {
			continue
		}
		name := strings.TrimSpace(v.Repository)
		if !strings.Contains(name, "/") {
			name = strings.TrimSpace(v.Organization) + "/" + name
		}
		if !strings.EqualFold(name, in.Repo.FullName) {
			continue
		}
		owner, _, _ := strings.Cut(in.Repo.FullName, "/")
		if v.Organization != "" && !strings.EqualFold(strings.TrimSpace(v.Organization), owner) {
			teamError(w, teams.ErrInvalid)
			return
		}
		if v.Quantity == nil || v.Gross == nil || v.Net == nil || v.Discount == nil || v.PricePerUnit == nil || !finiteNonnegative(*v.Quantity) || !finiteNonnegative(*v.Gross) || !finiteNonnegative(*v.Discount) || !finiteNonnegative(*v.Net) || !finiteNonnegative(*v.PricePerUnit) {
			teamError(w, teams.ErrInvalid)
			return
		}
		// Individual report rows should reconcile within one cent of currency rounding.
		if math.Abs(*v.Gross-*v.Discount-*v.Net) > 0.010000001 || math.Abs(*v.Quantity**v.PricePerUnit-*v.Gross) > 0.010000001 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Usage amounts do not reconcile with the quantity, price and discount."})
			return
		}
		imported[v.Date] = true
		if _, ok := days[v.Date]; !ok {
			continue
		}
		b.Actual += *v.Net
		b.Gross += *v.Gross
		b.Discount += *v.Discount
		b.Minutes += *v.Quantity
		matched[v.Date] = true
		date := d.Format("2006-01-02")
		if b.From == "" || date < b.From {
			b.From = date
		}
		if b.To == "" || date > b.To {
			b.To = date
		}
	}
	for day := range matched {
		b.Estimated += days[day]
	}
	b.MatchedDays = len(matched)
	b.ImportedDays = len(imported)
	if b.MatchedDays == 0 {
		writeJSON(w, 400, map[string]string{"message": "No fully priced Actions usage days for this repository match recorded job days. Import a report covering the same dates and configure missing runner rates."})
		return
	}
	if e = s.reviewUpdate(r.Context(), a.ID, id, func(v *reviewRecord) error { v.Billing = &b; return nil }); e != nil {
		teamError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"billing": b})
}

// Exclude an entire day if any recorded non-fork job has an unknown rate.
func completeBillingDays(jobs []domain.WorkflowJob) map[string]float64 {
	days := map[string]float64{}
	incomplete := map[string]bool{}
	for _, j := range jobs {
		if j.IsForkPR || j.StartedAt.IsZero() {
			continue
		}
		day := j.StartedAt.UTC().Format(time.DateOnly)
		if !j.RateKnown {
			incomplete[day] = true
			continue
		}
		days[day] += j.EstimatedCostUSD
	}
	for day := range incomplete {
		delete(days, day)
	}
	return days
}
func finiteNonnegative(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

var (
	credentialAssignment = regexp.MustCompile(`(?i)\b(?:password|secret|token|api[_-]?key|access[_-]?key)\s*[:=]\s*["']?[^\s,"']{4,}`)
	scriptLine           = regexp.MustCompile(`(?im)^\s*(?:[-$>]\s*)?(?:(?:curl|wget|bash|sh|python[0-9.]*|node|powershell|rm|chmod|export|eval)\s+\S|(?:run|script|steps|jobs|env|permissions)\s*:\s*\S)`)
	shellSyntax          = regexp.MustCompile(`(?m)(?:\$\(|\$\{\{|&&|\|\||[<>]{1,2}\s*/|^#!)`)
)

func safeInvestigationRequest(v string) bool {
	if len(v) == 0 || len(v) > 2000 || !utf8.ValidString(v) || guard.ScrubSecretsAndPII(v) != v {
		return false
	}
	for _, r := range v {
		if (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t') || (unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d') {
			return false
		}
	}
	return !strings.Contains(v, "```") && !credentialAssignment.MatchString(v) && !scriptLine.MatchString(v) && !shellSyntax.MatchString(v)
}

// Bound model frequency and prohibit concurrent requests per organization.
func (s *Server) beginInvestigation(workspace string) (func(), bool) {
	s.reviews.mu.Lock()
	defer s.reviews.mu.Unlock()
	if s.reviews.calls == nil {
		s.reviews.calls = map[string][]time.Time{}
	}
	if s.reviews.inFlight == nil {
		s.reviews.inFlight = map[string]bool{}
	}
	now := time.Now()
	recent := s.reviews.calls[workspace][:0]
	for _, t := range s.reviews.calls[workspace] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	s.reviews.calls[workspace] = recent
	if s.reviews.inFlight[workspace] || len(recent) >= 12 {
		return nil, false
	}
	s.reviews.calls[workspace] = append(recent, now)
	s.reviews.inFlight[workspace] = true
	return func() { s.reviews.mu.Lock(); delete(s.reviews.inFlight, workspace); s.reviews.mu.Unlock() }, true
}
