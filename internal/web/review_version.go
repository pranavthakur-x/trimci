package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/trimci/trimci/internal/investigation"
	"github.com/trimci/trimci/internal/store"
)

// Existing reviews span multiple workflows. Bind them to the actual inputs of
// the review, independently of the narrower evidence goal and time window.
// Only digests are persisted. Retrieval order and sync timestamps are immaterial.
func (s *Server) reviewVersion(r *http.Request, workspace string, in investigation.Input) (string, error) {
	if !s.cfg.EvidenceWorkspaces[workspace] || in.Repo.InstallationID <= 0 {
		return "", nil
	}
	st, ok := s.activeStore().(store.EvidenceStore)
	if !ok {
		return "", unavailable()
	}
	access, err := s.evidenceAccess(r, st, in.Repo.ID)
	if err != nil {
		return "", err
	}
	if access.Workspace != workspace {
		return "", hidden()
	}
	facts := make([]string, 0, len(in.Files)+len(in.Runs)+len(in.Jobs)+len(in.Findings)+1)
	add := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return unavailable()
		}
		hash := sha256.Sum256(b)
		facts = append(facts, hex.EncodeToString(hash[:]))
		return nil
	}
	if err := add([]any{access.Scope, access.actor, in.Repo.DefaultBranch, in.Repo.IsPrivate}); err != nil {
		return "", err
	}
	for _, f := range in.Files {
		if err := add([]any{f.Path, f.ContentSHA, sha256.Sum256(f.RawYAML)}); err != nil {
			return "", err
		}
	}
	for _, run := range in.Runs {
		if err := add(run); err != nil {
			return "", err
		}
	}
	for _, job := range in.Jobs {
		if err := add(job); err != nil {
			return "", err
		}
	}
	for _, finding := range in.Findings {
		if err := add(finding); err != nil {
			return "", err
		}
	}
	slices.Sort(facts)
	h := sha256.New()
	for _, f := range facts {
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
