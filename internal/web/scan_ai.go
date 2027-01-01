package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/experiment"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/teams"
)

func scanKeyForAI(id string, index int, goal evidence.Goal) string {
	return "scan-ai:" + id + ":" + strconv.Itoa(index) + ":" + string(goal)
}

func (s *Server) scanAI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, err := s.teamIdentity(r)
	if r.Method == http.MethodPost {
		var ok bool
		if actor, ok = s.teamPost(w, r); !ok {
			return
		}
	} else if err != nil {
		teamError(w, err)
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
	goal := evidence.Goal(r.PathValue("goal"))
	index, err := strconv.Atoi(r.PathValue("workflow"))
	if err != nil || index < 0 || index >= len(scan.Workflows) || !goal.IsValid() || scan.State != scans.Partial && scan.State != scans.Complete {
		teamError(w, teams.ErrInvalid)
		return
	}
	if !freshScan(scan, 5*time.Minute) {
		writeJSON(w, 409, map[string]string{"message": "Refresh the scan and verify public access."})
		return
	}
	workflow := scan.Workflows[index]
	key := scanKeyForAI(scan.ID, index, goal)
	input := assist.NewCase(workflow, goal)
	client := s.assistClient()
	result := map[string]any{"status": "not_requested"}
	switch {
	case len(input.Options) == 0:
		result["reason"] = "Insufficient trusted job timings for this goal."
	case !client.Enabled():
		result["reason"] = "AI is not configured on this server."
	case a.Role != "owner" && a.Role != "admin":
		result["reason"] = "Only an owner or administrator can start this analysis."
	case a.Credits < 1:
		result["reason"] = "One credit is required."
	}
	saved, err := s.teams.Decision(r.Context(), a.ID, actor.ID, key)
	if err != nil {
		teamError(w, err)
		return
	}
	if r.Method == http.MethodPost && saved.Status == "" {
		if result["reason"] != nil {
			writeJSON(w, 409, map[string]any{"message": result["reason"]})
			return
		}
		release, allowed := s.beginInvestigation(a.ID)
		if !allowed {
			writeJSON(w, 429, map[string]string{"message": "Investigation busy. Check status shortly."})
			return
		}
		defer release()
		if !freshScan(scan, time.Minute) && !s.verifyScanAccess(w, r, scan) {
			return
		}
		err = s.executeDecision(r.Context(), scan, actor.ID, key, input)
		if errors.Is(err, teams.ErrInsufficientCredits) {
			writeJSON(w, 402, map[string]string{"message": "No credits available."})
			return
		}
		if err != nil {
			teamError(w, err)
			return
		}
		saved, err = s.teams.Decision(r.Context(), a.ID, actor.ID, key)
		if err != nil {
			teamError(w, err)
			return
		}
	}
	if saved.Status != "" {
		result = map[string]any{"status": saved.Status}
		if saved.Status == "completed" {
			name, number, _ := strings.Cut(saved.Probe, "/")
			sample, err := strconv.Atoi(number)
			probe, valid := input.Options[name]
			if err != nil || !valid || sample < 1 || sample > len(input.Samples) {
				teamError(w, teams.ErrConflict)
				return
			}
			if plan, ok := experiment.Design(name); ok {
				result["protocol"] = plan
			}
			result["turns"] = saved.Turns
			result["probe"] = probe
			result["sample"] = input.Samples[sample-1]
			result["assessment"] = input.Samples[sample-1].Assessment(name)
		}
	}
	writeJSON(w, 200, result)
}
