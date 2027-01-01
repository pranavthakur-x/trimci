package web

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/teams"
)

type usageKey struct {
	Date, SKU                             string
	Quantity, Price, Gross, Discount, Net float64
}

type billingWindow struct {
	Number   int      `json:"number"`
	MergeDay string   `json:"merge_day"`
	Matched  int      `json:"matched_days"`
	Before   *float64 `json:"before,omitempty"`
	After    *float64 `json:"after,omitempty"`
}

// Repository usage is not attributable to an individual workflow. Exclude
// merge day, incomplete UTC days and partial pairs. Do not fill gaps with zero.
func billedWindows(prs []domain.OptimizationPR, net map[string]float64, now time.Time) []billingWindow {
	var windows []billingWindow
	today := now.UTC().Truncate(24 * time.Hour)
	for _, pr := range prs {
		if pr.State != domain.PRStateMerged || pr.MergedAt == nil || pr.GitHubPRNumber <= 0 {
			continue
		}
		merge := pr.MergedAt.UTC().Truncate(24 * time.Hour)
		row := billingWindow{Number: pr.GitHubPRNumber, MergeDay: merge.Format(time.DateOnly)}
		var before, after float64
		for offset := -14; offset <= 14; offset++ {
			day := merge.AddDate(0, 0, offset)
			amount, ok := net[day.Format(time.DateOnly)]
			if offset == 0 || !ok || !day.Before(today) {
				continue
			}
			row.Matched++
			if offset < 0 {
				before += amount
			} else {
				after += amount
			}
		}
		if row.Matched == 28 {
			row.Before = &before
			row.After = &after
		}
		if row.Matched > 0 {
			windows = append(windows, row)
		}
	}
	return windows
}

func (s *Server) readBilling(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := positive(r.URL.Query().Get("repo_id"))
	a, ok := s.investigationAccess(w, r, id, false)
	if !ok {
		return
	}
	rec, err := s.reviewRead(r.Context(), a.ID, id)
	if err != nil {
		teamError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"billing": rec.Billing})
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
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024))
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
	net := map[string]float64{}
	seen := map[usageKey]bool{}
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
		key := usageKey{v.Date, strings.ToLower(strings.TrimSpace(v.SKU)), *v.Quantity, *v.PricePerUnit, *v.Gross, *v.Discount, *v.Net}
		if seen[key] || *v.Quantity > 1e12 || *v.Gross > 1e12 || *v.Net > 1e12 {
			teamError(w, teams.ErrInvalid)
			return
		}
		seen[key] = true
		imported[v.Date] = true
		if _, ok := days[v.Date]; !ok {
			continue
		}
		net[v.Date] += *v.Net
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
	prs, e := s.activeStore().ListOptimizationPRs(r.Context(), id)
	if e != nil {
		teamError(w, e)
		return
	}
	b.Windows = billedWindows(prs, net, time.Now().UTC())
	if current, ok := s.investigationAccess(w, r, id, true); !ok {
		return
	} else if current.ID != a.ID || current.Role != "owner" && current.Role != "admin" {
		teamError(w, teams.ErrForbidden)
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
