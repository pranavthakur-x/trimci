package ghapp

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
)

// Intervals use inclusive UTC seconds, matching the Actions created filter.
type historySpan struct {
	First, Last int64
	Page        int
}
type historyRun struct {
	Run, Workflow int64
	Attempt       int
}
type historyCursor struct {
	Scope   evidence.Scope
	Until   time.Time
	Windows []historySpan
	Pending []historyRun
	Misses  int
}

func (c *AttemptCollector) historyScope(ctx context.Context, repo domain.Repository) (evidence.Scope, error) {
	workspace, grant, err := c.Grants.RepositoryGrant(ctx, repo.ID)
	if err != nil || !c.Workspaces[workspace] {
		return evidence.Scope{}, err
	}
	epoch, err := c.Store.EvidenceEpoch(ctx, repo.ID, repo.InstallationID)
	return evidence.Scope{Workspace: workspace, RepoID: repo.ID, InstallationID: repo.InstallationID, GrantEpoch: grant, RepoEpoch: epoch}, err
}

func (c *AttemptCollector) startHistory(ctx context.Context, repo domain.Repository) error {
	scope, err := c.historyScope(ctx, repo)
	if err != nil || !scope.Valid() {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	cursor := historyCursor{Scope: scope, Until: now, Windows: []historySpan{{now.AddDate(0, 0, -evidence.MaxDays).Unix(), now.Unix() - 1, 1}}}
	_, err = c.Queue.Enqueue(ctx, queue.JobEvidenceHistory, repo.InstallationID, cursor, time.Second)
	return err
}

func (b *collection) discoverPage(ctx context.Context, c *historyCursor) error {
	n := len(c.Windows) - 1
	span := c.Windows[n]
	start, end := time.Unix(span.First, 0).UTC(), time.Unix(span.Last, 0).UTC()
	opts := historyOptions(start, end, 100)
	opts.Page = span.Page
	if err := b.allow(ctx); err != nil {
		return err
	}
	list, resp, err := b.gh.Actions.ListRepositoryWorkflowRuns(ctx, b.owner, b.name, opts)
	b.rate(resp)
	if err != nil || list == nil || list.TotalCount == nil || resp == nil || len(list.WorkflowRuns) > 100 || list.GetTotalCount() < len(list.WorkflowRuns) {
		return upstream("history inventory unavailable")
	}
	if list.GetTotalCount() >= 1000 && span.First < span.Last {
		mid := span.First + (span.Last-span.First)/2
		c.Windows = append(c.Windows[:n], historySpan{span.First, mid, 1}, historySpan{mid + 1, span.Last, 1})
		return nil
	}
	if resp.NextPage != 0 {
		if resp.NextPage != span.Page+1 || len(list.WorkflowRuns) == 0 || span.Page >= 10 {
			return upstream("unverifiable history pagination")
		}
		c.Windows[n].Page++
	} else {
		if list.GetTotalCount() > (span.Page-1)*100+len(list.WorkflowRuns) {
			return upstream("incomplete history inventory")
		}
		c.Windows = c.Windows[:n]
	}
	for _, r := range list.WorkflowRuns {
		if r == nil || r.GetRepository().GetID() != b.repo.ID || r.GetID() <= 0 || r.GetWorkflowID() <= 0 || r.GetRunAttempt() <= 0 || r.GetCreatedAt().Unix() < span.First || r.GetCreatedAt().Unix() > span.Last || IsTrimCIBotBranch(r.GetHeadBranch()) {
			continue
		}
		c.Pending = append(c.Pending, historyRun{r.GetID(), r.GetWorkflowID(), r.GetRunAttempt()})
	}
	return nil
}

func (c *AttemptCollector) HistoryHandler(g *LiveGitHubGateway, st store.Store) queue.HandlerFunc {
	return func(ctx context.Context, j *queue.Job) error {
		var q historyCursor
		if err := json.Unmarshal(j.Payload, &q); err != nil {
			return err
		}
		if c == nil || !q.Scope.Valid() || j.InstallationID != q.Scope.InstallationID || time.Since(q.Until) > evidence.MaxDays*24*time.Hour {
			return nil
		}
		repo, err := st.GetRepository(ctx, q.Scope.RepoID)
		if err != nil {
			return err
		}
		if repo.InstallationID != j.InstallationID || !repo.IsEnabled {
			return nil
		}
		valid := func() bool { scope, e := c.historyScope(ctx, repo); return e == nil && scope == q.Scope }
		if !valid() {
			return nil
		}
		owner, name, ok := strings.Cut(repo.FullName, "/")
		if !ok {
			return nil
		}
		gh, _, err := g.clientWithTransport(j.InstallationID, limitEvidenceResponses)
		if err != nil {
			return err
		}
		b := collection{g: g, gh: gh, owner: owner, name: name, repo: repo}
		pause := func() time.Duration {
			if tracker := g.snapshotConfig().RateLimiter; tracker != nil {
				_, delay := tracker.AllowBackgroundWork(j.InstallationID, time.Now())
				return delay
			}
			return 0
		}
		if d := pause(); d > 0 {
			return queue.Continue(q, d+time.Second)
		}
		bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		if len(q.Pending) == 0 && len(q.Windows) > 0 {
			if err := b.discoverPage(bounded, &q); err != nil {
				if d := pause(); d > 0 {
					return queue.Continue(q, d+time.Second)
				}
				return err
			}
		}
		for len(q.Pending) > 0 && b.requests < 30 && bounded.Err() == nil {
			if !valid() {
				return nil
			}
			r := &q.Pending[0]
			window := evidence.Window{WorkflowID: r.Workflow, Start: q.Until.AddDate(0, 0, -evidence.MaxDays), End: q.Until}
			key := evidence.Key{Run: r.Run, Number: r.Attempt}
			b.resume, err = c.Store.AttemptCheckpoint(ctx, q.Scope, r.Workflow, key)
			if err != nil {
				return err
			}
			if b.resume == nil || b.resume.Collection == evidence.Partial {
				a, fetchErr := b.attempt(bounded, key, r.Workflow)
				if !valid() {
					return nil
				}
				if a.Run != 0 && !a.Created.Before(window.Start) && a.Created.Before(window.End) {
					if err := c.Store.PublishAttempt(ctx, q.Scope, a); err != nil {
						return err
					}
				}
				if d := pause(); d > 0 {
					return queue.Continue(q, d+time.Second)
				}
				if fetchErr != nil {
					if (apperr.IsCode(fetchErr, apperr.CodeRateLimited) || bounded.Err() != nil) && (b.resume == nil && len(a.Pages) > 0 || b.resume != nil && len(a.Pages) > len(b.resume.Pages)) {
						return queue.Continue(q, time.Second)
					}
					q.Misses++
					if q.Misses < 3 {
						return queue.Continue(q, time.Minute)
					}
					obs.Logger(ctx).Warn("historical attempt unavailable", slog.Int64("repo_id", repo.ID), slog.Int64("run_id", r.Run), slog.Int("attempt", r.Attempt))
				}
			}
			q.Misses = 0
			r.Attempt--
			if r.Attempt == 0 {
				q.Pending = q.Pending[1:]
			}
		}
		if len(q.Pending)+len(q.Windows) > 0 {
			return queue.Continue(q, time.Second)
		}
		return nil
	}
}
