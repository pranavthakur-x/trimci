package store

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
)

type attemptID struct {
	evidence.Scope
	Workflow int64
	evidence.Key
}
type pilotData struct {
	epochs   map[int64]int64
	attempts map[attemptID]publication
	feedback map[Disposition]string
}

func (d *pilotData) rotate(repo int64) {
	if d.epochs == nil {
		d.epochs = map[int64]int64{}
	}
	d.epochs[repo] = max(d.epochs[repo], 1) + 1
}
func (d *pilotData) remove(repo int64) {
	d.rotate(repo)
	for k := range d.attempts {
		if k.RepoID == repo {
			delete(d.attempts, k)
		}
	}
	for k := range d.feedback {
		if k.RepoID == repo {
			delete(d.feedback, k)
		}
	}
}
func sameSuspension(a, b *time.Time) bool { return a == b || (a != nil && b != nil && a.Equal(*b)) }
func (m *MemoryStore) rotateInstallation(id int64) {
	for _, repo := range m.repos {
		if repo.InstallationID == id {
			m.evidenceData.rotate(repo.ID)
		}
	}
}

func (m *MemoryStore) epoch(repo, install int64) int64 {
	r := m.repos[repo]
	inst, ok := m.installs[install]
	if !ok || !r.IsEnabled || r.InstallationID != install || inst.SuspendedAt != nil {
		return 0
	}
	return max(m.evidenceData.epochs[repo], 1)
}
func (m *MemoryStore) allowed(sc evidence.Scope) bool {
	return sc.Valid() && sc.RepoEpoch == m.epoch(sc.RepoID, sc.InstallationID)
}

func (m *MemoryStore) EvidenceEpoch(ctx context.Context, repo, install int64) (epoch int64, err error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.EvidenceEpoch")
	defer span.End(&err)
	m.mu.RLock()
	defer m.mu.RUnlock()
	epoch = m.epoch(repo, install)
	if epoch == 0 {
		return 0, denied()
	}
	return epoch, ctx.Err()
}

func (m *MemoryStore) PublishAttempt(ctx context.Context, sc evidence.Scope, a evidence.Attempt) (err error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.PublishAttempt")
	defer span.End(&err)
	p, err := prepare(a)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.allowed(sc) {
		return denied()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d := &m.evidenceData
	if d.attempts == nil {
		d.attempts = map[attemptID]publication{}
	}
	id := attemptID{sc, a.WorkflowID, a.Key}
	if p.supersedes(d.attempts[id]) {
		d.attempts[id] = p
	}
	return nil
}

func (m *MemoryStore) EvidenceWorkflows(ctx context.Context, sc evidence.Scope, since time.Time) (out []evidence.Workflow, err error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.EvidenceWorkflows")
	defer span.End(&err)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.allowed(sc) {
		return nil, denied()
	}
	ids := map[int64]string{}
	for id, p := range m.evidenceData.attempts {
		if id.Scope == sc && !p.created.Before(since) {
			ids[id.Workflow] = ""
		}
	}
	if legacyAllowed(sc) {
		for _, r := range m.runs[sc.RepoID] {
			if r.CreatedAt.Before(since) {
				continue
			}
			ids[r.WorkflowID] = ""
			if _, ok := m.workflows[int64Key(sc.RepoID)+"|"+r.WorkflowPath]; ok {
				ids[r.WorkflowID] = r.WorkflowPath
			}
		}
	}
	for _, f := range m.workflows {
		if f.RepoID == sc.RepoID && f.GitHubWorkflowID > 0 {
			ids[f.GitHubWorkflowID] = f.Path
		}
	}
	return workflowList(ids), ctx.Err()
}

func (m *MemoryStore) ReadEvidence(ctx context.Context, sc evidence.Scope, w evidence.Window) (s evidence.Snapshot, err error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ReadEvidence")
	defer span.End(&err)
	if !w.Valid() {
		return s, badEvidence()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.allowed(sc) {
		return s, denied()
	}
	s.Window = w
	var ids []attemptID
	for id, p := range m.evidenceData.attempts {
		if id.Scope == sc && id.Workflow == w.WorkflowID && !p.created.Before(w.Start) && p.created.Before(w.End) {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b attemptID) int {
		return cmp.Or(m.evidenceData.attempts[b].created.Compare(m.evidenceData.attempts[a].created), cmp.Compare(b.Run, a.Run), cmp.Compare(b.Number, a.Number))
	})
	remaining := evidence.MaxJobs
	for _, id := range ids {
		if len(s.Attempts) == evidence.MaxAttempts || remaining == 0 {
			s.Truncated = true
			break
		}
		if err := ctx.Err(); err != nil {
			return s, err
		}
		if err := appendPublication(&s, m.evidenceData.attempts[id], &remaining); err != nil {
			return s, err
		}
	}
	paths := map[string]bool{}
	if legacyAllowed(sc) {
		for _, r := range m.runs[sc.RepoID] {
			if r.WorkflowID != w.WorkflowID || r.CreatedAt.Before(w.Start) || !r.CreatedAt.Before(w.End) {
				continue
			}
			paths[r.WorkflowPath] = true
			if len(ids) == 0 && r.RunAttempt > 0 {
				s.Attempts = append(s.Attempts, newLegacy(r))
			}
		}
	}
	for _, f := range m.workflows {
		if f.RepoID == sc.RepoID && (f.GitHubWorkflowID == w.WorkflowID || paths[f.Path]) {
			s.CurrentBlob = max(s.CurrentBlob, f.ContentSHA)
		}
	}
	if len(ids) == 0 {
		slices.SortFunc(s.Attempts, newest)
		if len(s.Attempts) > evidence.MaxAttempts {
			s.Truncated = true
			s.Attempts = s.Attempts[:evidence.MaxAttempts]
		}
		byKey := map[evidence.Key]*evidence.Attempt{}
		for i := range s.Attempts {
			a := &s.Attempts[i]
			byKey[a.Key] = a
		}
		var jobs []domain.WorkflowJob
		for _, j := range m.jobs[sc.RepoID] {
			if j.WorkflowID == w.WorkflowID && byKey[evidence.Key{Run: j.RunID, Number: j.RunAttempt}] != nil {
				jobs = append(jobs, j)
			}
		}
		slices.SortFunc(jobs, func(a, b domain.WorkflowJob) int {
			return cmp.Or(cmp.Compare(b.RunID, a.RunID), cmp.Compare(b.RunAttempt, a.RunAttempt), cmp.Compare(a.ID, b.ID), a.StartedAt.Compare(b.StartedAt))
		})
		for _, j := range jobs {
			if remaining == 0 {
				s.Truncated = true
				break
			}
			a := byKey[evidence.Key{Run: j.RunID, Number: j.RunAttempt}]
			a.Jobs = append(a.Jobs, legacyJob(j))
			remaining--
		}
	}
	return s, ctx.Err()
}

func (m *MemoryStore) Feedback(ctx context.Context, d Disposition) (reason string, err error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.Feedback")
	defer span.End(&err)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.allowed(d.Scope) {
		return "", denied()
	}
	return m.evidenceData.feedback[d], ctx.Err()
}
func (m *MemoryStore) SaveFeedback(ctx context.Context, d Disposition, reason string) (err error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.SaveFeedback")
	defer span.End(&err)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.allowed(d.Scope) {
		return denied()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.evidenceData.feedback == nil {
		m.evidenceData.feedback = map[Disposition]string{}
	}
	if prior := m.evidenceData.feedback[d]; prior != "" {
		return apperr.New(apperr.CodeConflict, "store.SaveFeedback", "decision already recorded")
	}
	m.evidenceData.feedback[d] = reason
	return nil
}
