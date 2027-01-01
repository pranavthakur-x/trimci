package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/trimci/trimci/internal/scans"
)

func freshScan(scan scans.Scan, limit time.Duration) bool {
	age := time.Since(scan.Verified)
	return scan.RepositoryID > 0 && age >= 0 && age < limit
}

// Revalidation is explicit. Polling status cannot consume GitHub quota.
func (s *Server) revalidateScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, ok := s.teamPost(w, r); !ok {
		return
	}
	a, err := s.teamAccess(r)
	if err != nil {
		teamError(w, err)
		return
	}
	scan, err := s.scans.Get(r.Context(), a.ID, r.PathValue("id"))
	if err != nil {
		scanError(w, err)
		return
	}
	if scan.State != scans.Partial && scan.State != scans.Complete {
		scanError(w, scans.ErrMissing)
		return
	}
	if !freshScan(scan, time.Minute) {
		release, ok := s.beginInvestigation("verify:" + a.ID)
		if !ok {
			writeJSON(w, 429, map[string]string{"message": "Verification busy. Retry shortly."})
			return
		}
		defer release()
		if !s.verifyScanAccess(w, r, scan) {
			return
		}
	}
	writeJSON(w, 200, map[string]string{"status": "verified"})
}

func (s *Server) verifyScanAccess(w http.ResponseWriter, r *http.Request, scan scans.Scan) bool {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	err := s.publicReader.Verify(ctx, scan)
	checked := time.Now().UTC()
	if errors.Is(err, scans.ErrUnavailable) {
		checked = time.Time{}
	} else if err != nil {
		writeJSON(w, 503, map[string]string{"message": "GitHub could not verify public access. Retry after the API limit resets."})
		return false
	}
	if err := s.scans.Verify(r.Context(), scan, checked); err != nil {
		scanError(w, err)
		return false
	}
	if checked.IsZero() {
		scanError(w, scans.ErrMissing)
		return false
	}
	return true
}
