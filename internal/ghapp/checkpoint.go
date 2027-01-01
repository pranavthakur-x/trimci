package ghapp

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
)

// Keep only normalized job facts from completed pages. A resumed attempt must
// match its immutable identifiers and timing before we reuse any of its pages.
func (b *collection) resumePages(a *evidence.Attempt, ids map[int64]bool) int {
	old := b.resume
	if old == nil || old.Key != a.Key || old.WorkflowID != a.WorkflowID || a.Status != "completed" || old.Status != a.Status || old.Origin != a.Origin || old.Change != a.Change || old.Event != a.Event || old.Result != a.Result || !old.Created.Equal(a.Created) || !old.Boundary.Equal(a.Boundary) || old.Expected == nil || len(old.Pages) == 0 || b.jobs+len(old.Jobs) > evidence.MaxJobs {
		return 1
	}
	offset := 0
	for i, p := range old.Pages {
		if p.Number != i+1 || p.Next != i+2 || p.Count <= 0 || p.Count > 100 || offset+p.Count > len(old.Jobs) {
			return 1
		}
		raw, err := json.Marshal(old.Jobs[offset : offset+p.Count])
		if err != nil || evidence.Digest(string(raw)) != p.Digest {
			return 1
		}
		offset += p.Count
	}
	if offset != len(old.Jobs) || offset >= *old.Expected {
		return 1
	}
	for _, j := range old.Jobs {
		ids[j.ID] = true
	}
	a.Pages = slices.Clone(old.Pages)
	a.Jobs = slices.Clone(old.Jobs)
	a.Expected = old.Expected
	b.jobs += offset
	return len(a.Pages) + 1
}

func (p *PublicReader) cooldown() time.Duration {
	tracker := p.gateway.snapshotConfig().RateLimiter
	if tracker == nil {
		return 0
	}
	_, delay := tracker.AllowBackgroundWork(0, time.Now())
	return delay
}

func (p *PublicReader) Collect(ctx context.Context, scan scans.Scan, publish func(scans.Progress) error) (scans.Progress, error) {
	progress, err := p.collect(ctx, scan, publish)
	if err == scans.ErrUpstream {
		if delay := p.cooldown(); delay > 0 {
			if progress.RepositoryID == 0 {
				progress = scan.Progress
			}
			when := time.Now().UTC().Add(delay + time.Second)
			progress.RetryAt = &when
		}
	}
	return progress, err
}
