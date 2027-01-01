package web

import (
	"net/http"
	"strconv"
	"time"

	"github.com/trimci/trimci/internal/scans"
)

type observation struct {
	ScanID   string    `json:"scan_id"`
	Created  time.Time `json:"created_at"`
	Attempts int       `json:"attempts"`
	Trusted  int       `json:"trusted"`
	Jobs     int       `json:"jobs"`
}
type consumer struct {
	Repository string           `json:"repository"`
	Path       string           `json:"path"`
	Dependency scans.Dependency `json:"dependency"`
}

// Build a reverse index from independently verified snapshots within this
// workspace. Snapshots can overlap, so their counts are never added together.
func (s *Server) scanHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	a, err := s.teamAccess(r)
	if err != nil {
		teamError(w, err)
		return
	}
	ctx := r.Context()
	current, err := s.scans.Get(ctx, a.ID, r.PathValue("id"))
	if err != nil {
		scanError(w, err)
		return
	}
	index, err := strconv.Atoi(r.PathValue("workflow"))
	if err != nil || index < 0 || index >= len(current.Workflows) || !freshScan(current, 5*time.Minute) {
		scanError(w, scans.ErrMissing)
		return
	}
	target := current.Workflows[index]
	recent, err := s.scans.List(ctx, a.ID)
	if err != nil {
		scanError(w, err)
		return
	}
	history := []observation{}
	consumers := []consumer{}
	seen := map[int64]bool{}
	for _, row := range recent {
		if row.ID == current.ID || row.State != scans.Complete && row.State != scans.Partial {
			continue
		}
		scan, err := s.scans.Get(ctx, a.ID, row.ID)
		if err != nil || !freshScan(scan, 5*time.Minute) {
			continue
		}
		if scan.RepositoryID != current.RepositoryID {
			if seen[scan.RepositoryID] {
				continue
			}
			seen[scan.RepositoryID] = true
		}
		for _, wf := range scan.Workflows {
			if scan.RepositoryID == current.RepositoryID {
				if scan.Created.Before(current.Created) && wf.ID == target.ID && wf.Path == target.Path {
					coverage := wf.Reports["feedback"].Coverage
					history = append(history, observation{scan.ID, scan.Created, coverage.Attempts, coverage.Trusted, coverage.JobRows})
				}
				continue
			}
			for _, dep := range wf.Dependencies {
				if dep.Name == current.Repository+"/"+target.Path && len(consumers) < 100 {
					consumers = append(consumers, consumer{scan.Repository, wf.Path, dep})
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"history": history, "consumers": consumers})
}
