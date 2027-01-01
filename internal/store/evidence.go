package store

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
)

// EvidenceStore is separate from Store so analysis and patching cannot
// accidentally treat provisional observations as validated job telemetry.
type EvidenceStore interface {
	AttemptCheckpoint(context.Context, evidence.Scope, int64, evidence.Key) (*evidence.Attempt, error)
	EvidenceEpoch(context.Context, int64, int64) (int64, error)
	EvidenceWorkflows(context.Context, evidence.Scope, time.Time) ([]evidence.Workflow, error)
	ReadEvidence(context.Context, evidence.Scope, evidence.Window) (evidence.Snapshot, error)
	PublishAttempt(context.Context, evidence.Scope, evidence.Attempt) error
	Feedback(context.Context, Disposition) (string, error)
	SaveFeedback(context.Context, Disposition, string) error
}

type Disposition struct {
	evidence.Scope
	Snapshot string
	Actor    int64
	Goal     evidence.Goal
}

func denied() error { return apperr.New(apperr.CodeNotFound, "store.evidence", "scope unavailable") }
func badEvidence() error {
	return apperr.New(apperr.CodeInvalidInput, "store.evidence", "invalid evidence")
}
func evidenceError(err error) error {
	if err == nil || apperr.IsCode(err, apperr.CodeNotFound) || apperr.IsCode(err, apperr.CodeConflict) {
		return err
	}
	return apperr.Wrap(apperr.CodeInternal, "store.evidence", "evidence storage unavailable", err)
}

type publication struct {
	raw          []byte
	digest, blob string
	state        evidence.Collection
	created      time.Time
}

func prepare(a evidence.Attempt) (publication, error) {
	if a.Run <= 0 || a.Number <= 0 || a.Number > 1<<31-1 || a.WorkflowID <= 0 || a.Created.IsZero() || len(a.Jobs) > evidence.MaxJobs ||
		(a.Collection != evidence.Complete && a.Collection != evidence.Partial && a.Collection != evidence.Conflicting) {
		return publication{}, badEvidence()
	}
	if a.Jobs == nil {
		a.Jobs = []evidence.Job{}
	}
	if a.Origin != evidence.Same {
		a.Change = ""
		a.References = nil
		a.Definition = nil
		a.Jobs = slices.Clone(a.Jobs)
		for i := range a.Jobs {
			j := &a.Jobs[i]
			j.NameKey = ""
			j.Steps = nil
			j.Runner = ""
		}
	}
	if a.Collection == evidence.Complete {
		if a.Expected == nil || *a.Expected != len(a.Jobs) || a.Status != "completed" || len(a.Pages) == 0 {
			return publication{}, badEvidence()
		}
		count := 0
		for i, p := range a.Pages {
			next := i + 2
			if i == len(a.Pages)-1 {
				next = 0
			}
			if p.Number != i+1 || p.Next != next || p.Digest == "" || p.Count < 0 || p.Count > 100 {
				return publication{}, badEvidence()
			}
			count += p.Count
		}
		if count != len(a.Jobs) {
			return publication{}, badEvidence()
		}
		ids := map[int64]bool{}
		for _, j := range a.Jobs {
			if j.ID <= 0 || ids[j.ID] || j.Status != "completed" {
				return publication{}, badEvidence()
			}
			ids[j.ID] = true
		}
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return publication{}, evidenceError(err)
	}
	if len(raw) > 16<<20 {
		return publication{}, badEvidence()
	}
	// Source retrieval may succeed on a later read without changing job facts.
	var blob string
	if a.Definition != nil {
		blob = a.Definition.Blob
	}
	a.Definition = nil
	data, err := json.Marshal(a)
	if err != nil {
		return publication{}, evidenceError(err)
	}
	return publication{raw, evidence.Digest(string(data)), blob, a.Collection, a.Created}, nil
}

func (p *publication) supersedes(old publication) bool {
	if old.state == evidence.Complete {
		if p.state == evidence.Partial {
			return false
		}
		if p.digest != old.digest || (p.blob != "" && old.blob != "" && p.blob != old.blob) {
			p.state = evidence.Conflicting
		}
	}
	return p.state != old.state || p.digest != old.digest || (old.blob == "" && p.blob != "")
}

func appendPublication(s *evidence.Snapshot, p publication, remaining *int) error {
	var a evidence.Attempt
	if err := json.Unmarshal(p.raw, &a); err != nil {
		return evidenceError(err)
	}
	if p.state == evidence.Conflicting {
		a.Collection = p.state
		a.Jobs = nil
		a.Definition = nil
	}
	if len(a.Jobs) > *remaining {
		s.Truncated = true
		a.Jobs = a.Jobs[:*remaining]
		a.Collection = evidence.Partial
	}
	*remaining -= len(a.Jobs)
	s.Attempts = append(s.Attempts, a)
	return nil
}

func legacyAllowed(sc evidence.Scope) bool { return sc.GrantEpoch == 1 && sc.RepoEpoch == 1 }

func newLegacy(r domain.WorkflowRun) evidence.Attempt {
	// The old tables do not prove origin, exact attempt boundaries, or page
	// completeness. is_fork_pr also represented unknown PR metadata.
	a := evidence.Attempt{Key: evidence.Key{Run: r.ID, Number: r.RunAttempt}, WorkflowID: r.WorkflowID, Created: r.CreatedAt.UTC(), Collection: evidence.Legacy, Status: r.Status, Result: r.Conclusion, Origin: evidence.Unknown}
	if r.JobsIncomplete {
		a.Collection = evidence.Partial
	}
	return a
}

func legacyJob(j domain.WorkflowJob) evidence.Job {
	return evidence.Job{ID: j.ID, Status: j.Status, Result: j.Conclusion, Start: j.StartedAt.UTC(), End: j.CompletedAt.UTC()}
}

func newest(a, b evidence.Attempt) int {
	return cmp.Or(b.Created.Compare(a.Created), cmp.Compare(b.Run, a.Run), cmp.Compare(b.Number, a.Number))
}
func workflowList(ids map[int64]string) []evidence.Workflow {
	result := make([]evidence.Workflow, 0, len(ids))
	for id, path := range ids {
		if id > 0 {
			result = append(result, evidence.Workflow{ID: strconv.FormatInt(id, 10), Path: path})
		}
	}
	slices.SortFunc(result, func(a, b evidence.Workflow) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.ID, b.ID)) })
	return result
}
