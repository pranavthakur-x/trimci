package ghapp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v88/github"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
)

// Limit decoded response bodies before the GitHub SDK unmarshals JSON.
type evidenceTransport struct{ base http.RoundTripper }

func limitEvidenceResponses(base http.RoundTripper) http.RoundTripper { return evidenceTransport{base} }
func (t evidenceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	limit := int64(8 << 20)
	if strings.Contains(r.URL.Path, "/contents/") {
		limit = 512 << 10
	}
	resp.Body = http.MaxBytesReader(nil, resp.Body, limit)
	return resp, nil
}

type GrantReader interface {
	RepositoryGrant(context.Context, int64) (string, int64, error)
}

// AttemptCollector runs only in the existing scan and completed-run workers.
// Hints constrain discovery. They never supply the attempt start or job list.
type AttemptCollector struct {
	Queue      queue.Queue
	Workspaces map[string]bool
	Grants     GrantReader
	Store      store.EvidenceStore
}

type collection struct {
	resume                       *evidence.Attempt
	checkpoint                   func(evidence.Attempt) error
	g                            *LiveGitHubGateway
	gh                           *github.Client
	repo                         domain.Repository
	owner, name                  string
	requests, files, bytes, jobs int
	requestLimit                 int
}

// ObserveHistory discovers per-workflow windows for a full backfill only.
func (c *AttemptCollector) ObserveHistory(ctx context.Context, gateway GitHubGateway, repo domain.Repository, hints []domain.WorkflowRun) {
	c.observe(ctx, gateway, repo, hints, true)
	if c != nil && c.Queue != nil {
		if err := c.startHistory(ctx, repo); err != nil {
			obs.Logger(ctx).Warn("history scheduling failed", slog.Int64("repo_id", repo.ID))
		}
	}
}

func (c *AttemptCollector) Observe(ctx context.Context, gateway GitHubGateway, repo domain.Repository, hints []domain.WorkflowRun) {
	c.observe(ctx, gateway, repo, hints, false)
}

func (c *AttemptCollector) observe(ctx context.Context, gateway GitHubGateway, repo domain.Repository, hints []domain.WorkflowRun, discover bool) {
	if c == nil {
		return
	}
	defer func() {
		if recover() != nil {
			obs.Logger(ctx).Error("evidence collection aborted", slog.String("err_code", string(apperr.CodeInternal)))
		}
	}()
	if err := c.collect(ctx, gateway, repo, hints, discover); err != nil {
		obs.Logger(ctx).Warn("evidence collection incomplete", slog.String("err_code", string(apperr.CodeOf(err))))
	}
}

func (c *AttemptCollector) collect(ctx context.Context, gateway GitHubGateway, repo domain.Repository, hints []domain.WorkflowRun, discover bool) (err error) {
	g, ok := gateway.(*LiveGitHubGateway)
	if c == nil || !ok || repo.InstallationID <= 0 || !discover && len(hints) == 0 {
		return nil
	}
	ctx, span := obs.StartSpan(ctx, "ghapp.AttemptCollector.Collect")
	defer span.End(&err)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	workspace, epoch, err := c.Grants.RepositoryGrant(ctx, repo.ID)
	if err != nil {
		return apperr.Wrap(apperr.CodeForbidden, "ghapp.Collect", "repository grant unavailable", err)
	}
	if !c.Workspaces[workspace] {
		return nil
	}
	repoEpoch, err := c.Store.EvidenceEpoch(ctx, repo.ID, repo.InstallationID)
	if err != nil {
		return err
	}
	sc := evidence.Scope{Workspace: workspace, RepoID: repo.ID, InstallationID: repo.InstallationID, GrantEpoch: epoch, RepoEpoch: repoEpoch}
	owner, name, ok := strings.Cut(repo.FullName, "/")
	if !ok || owner == "" || name == "" {
		return apperr.New(apperr.CodeInvalidInput, "ghapp.Collect", "invalid repository")
	}
	gh, _, err := g.clientWithTransport(repo.InstallationID, limitEvidenceResponses)
	if err != nil {
		return err
	}
	b := collection{g: g, gh: gh, repo: repo, owner: owner, name: name}
	seen := map[evidence.Key]bool{}
	since := time.Now().UTC().AddDate(0, 0, -evidence.MaxDays)
	if discover {
		hints = b.history(ctx, hints, since, time.Now().UTC())
	}
	failed, partial := 0, 0
	defer func() {
		span.AddAttr(slog.Int("requests", b.requests), slog.Int("failed_attempts", failed), slog.Int("partial_attempts", partial), slog.Int("jobs", b.jobs))
	}()
	for _, hint := range hints {
		if hint.RepoID != sc.RepoID || hint.ID <= 0 || hint.WorkflowID <= 0 || hint.CreatedAt.Before(since) {
			continue
		}
		for n := hint.RunAttempt; n >= 1; n-- {
			key := evidence.Key{Run: hint.ID, Number: n}
			if seen[key] {
				continue
			}
			if len(seen) >= evidence.MaxAttempts || b.jobs >= evidence.MaxJobs {
				return apperr.New(apperr.CodeStreamLimitExceeded, "ghapp.Collect", "evidence limit reached")
			}
			seen[key] = true
			a, fetchErr := b.attempt(ctx, key, hint.WorkflowID)
			if fetchErr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if apperr.IsCode(fetchErr, apperr.CodeRateLimited) && a.Run == 0 {
					return fetchErr
				}
				failed++
			}
			if a.Run == 0 || a.Created.Before(since) {
				continue
			}
			if a.Collection != evidence.Complete {
				partial++
			}
			current, grant, e := c.Grants.RepositoryGrant(ctx, repo.ID)
			if e != nil || current != workspace || grant != epoch {
				return apperr.New(apperr.CodeForbidden, "ghapp.Collect", "grant changed during collection")
			}
			if err := c.Store.PublishAttempt(ctx, sc, a); err != nil {
				return err
			}
			if apperr.IsCode(fetchErr, apperr.CodeRateLimited) {
				return fetchErr
			}
		}
	}
	if failed > 0 {
		return apperr.New(apperr.CodeUpstreamGitHub, "ghapp.Collect", "some attempts could not be collected")
	}
	return nil
}

func (b *collection) allow(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.requests >= 120 || b.requestLimit > 0 && b.requests >= b.requestLimit {
		return apperr.New(apperr.CodeRateLimited, "ghapp.Collect", "request budget reached")
	}
	if tracker := b.g.snapshotConfig().RateLimiter; tracker != nil {
		if ok, _ := tracker.AllowBackgroundWork(b.repo.InstallationID, time.Now()); !ok {
			return apperr.New(apperr.CodeRateLimited, "ghapp.Collect", "background quota paused")
		}
	}
	b.requests++
	return nil
}
func (b *collection) rate(resp *github.Response) {
	b.g.recordRate(b.repo.InstallationID, resp)
	if resp == nil || resp.Response == nil {
		return
	}
	if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && resp.Header.Get("Retry-After") != "") {
		if tracker := b.g.snapshotConfig().RateLimiter; tracker != nil {
			seconds, _ := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 32)
			tracker.RecordSecondaryAbuseCooldown(b.repo.InstallationID, time.Duration(seconds)*time.Second, time.Now())
		}
	}
}

func upstream(msg string) error { return apperr.New(apperr.CodeUpstreamGitHub, "ghapp.attempt", msg) }

func (b *collection) attempt(ctx context.Context, key evidence.Key, workflow int64) (a evidence.Attempt, err error) {
	ctx, span := obs.StartSpan(ctx, "ghapp.attempt")
	defer span.End(&err)
	if err := b.allow(ctx); err != nil {
		return a, err
	}
	wr, resp, err := b.gh.Actions.GetWorkflowRunAttempt(ctx, b.owner, b.name, key.Run, key.Number, nil)
	b.rate(resp)
	if err != nil || wr == nil || wr.GetID() != key.Run || wr.GetRunAttempt() != key.Number || wr.GetWorkflowID() != workflow ||
		wr.GetRepository().GetID() != b.repo.ID || wr.GetCreatedAt().Time.IsZero() || IsTrimCIBotBranch(wr.GetHeadBranch()) {
		return a, upstream("missing or mismatched attempt")
	}
	a = evidence.Attempt{Key: key, WorkflowID: workflow, Created: wr.GetCreatedAt().Time.UTC(), Boundary: wr.GetRunStartedAt().Time.UTC(), Origin: evidence.Unknown, Status: wr.GetStatus(), Result: wr.GetConclusion(), Collection: evidence.Partial}
	switch wr.GetEvent() {
	case "push", "pull_request", "merge_group", "workflow_dispatch", "schedule":
		a.Event = wr.GetEvent()
		if head := wr.GetHeadRepository().GetID(); head == b.repo.ID {
			a.Origin = evidence.Same
			a.References = runtimeCalls(wr.ReferencedWorkflows)
			if gitObject.MatchString(wr.GetHeadSHA()) {
				a.Change = wr.GetHeadSHA()
			}
		} else if head > 0 {
			a.Origin = evidence.External
		}
	default:
		a.Event = "other"
	}
	ids := map[int64]bool{}
	for page := b.resumePages(&a, ids); page != 0; {
		if err := b.allow(ctx); err != nil {
			return a, err
		}
		list, resp, err := b.gh.Actions.ListWorkflowJobsAttempt(ctx, b.owner, b.name, key.Run, int64(key.Number), &github.ListOptions{Page: page, PerPage: 100})
		b.rate(resp)
		if err != nil || list == nil || resp == nil || list.TotalCount == nil || len(list.Jobs) > 100 {
			return a, upstream("job page unavailable")
		}
		total := int(list.GetTotalCount())
		if total < 0 || (a.Expected != nil && *a.Expected != total) || (resp.NextPage != 0 && (resp.NextPage != page+1 || len(list.Jobs) == 0)) {
			return a, upstream("inconsistent job pagination")
		}
		a.Expected = &total
		var jobs []evidence.Job
		for _, j := range list.Jobs {
			if j == nil || j.GetID() <= 0 || j.GetRunID() != key.Run ||
				int(j.GetRunAttempt()) != key.Number || ids[j.GetID()] ||
				(j.GetHeadSHA() != "" && j.GetHeadSHA() != wr.GetHeadSHA()) ||
				(a.Status == "completed" && j.GetStatus() != "completed") {
				return a, upstream("mismatched or duplicate job")
			}
			ids[j.GetID()] = true
			jobs = append(jobs, jobFact(j, a.Origin))
		}
		if b.jobs+len(jobs) > evidence.MaxJobs || len(a.Jobs)+len(jobs) > total {
			return a, upstream("job count exceeded")
		}
		raw, err := json.Marshal(jobs)
		if err != nil {
			return a, apperr.Wrap(apperr.CodeInternal, "ghapp.attempt", "encode job page", err)
		}
		a.Pages = append(a.Pages, evidence.Page{Number: page, Next: resp.NextPage, Count: len(jobs), Digest: evidence.Digest(string(raw))})
		a.Jobs = append(a.Jobs, jobs...)
		b.jobs += len(jobs)
		page = resp.NextPage
		if page != 0 && b.checkpoint != nil && a.Status == "completed" && len(a.Jobs) <= 1000 {
			if err := b.checkpoint(a); err != nil {
				return a, err
			}
		}
	}
	if len(a.Jobs) != *a.Expected {
		return a, upstream("incomplete job pages")
	}
	if a.Status == "completed" {
		a.Collection = evidence.Complete
	}
	// A PR head alone does not identify the workflow used on the merge ref.
	if a.Origin == evidence.Same && a.Change != "" && (a.Event == "push" || a.Event == "workflow_dispatch") {
		a.Definition = b.source(ctx, wr.GetPath(), a.Change)
	}
	return a, nil
}

var gitObject = regexp.MustCompile(`^[0-9a-f]{40}$`)
var workflowPath = regexp.MustCompile(`^\.github/workflows/[A-Za-z0-9_ .-]{1,128}\.ya?ml$`)

func (b *collection) source(ctx context.Context, path, commit string) *evidence.Definition {
	if !workflowPath.MatchString(path) || b.files >= 20 || b.bytes >= 1<<20 || b.allow(ctx) != nil {
		return nil
	}
	b.files++
	f, _, resp, err := b.gh.Repositories.GetContents(ctx, b.owner, b.name, path, &github.RepositoryContentGetOptions{Ref: commit})
	b.rate(resp)
	if err != nil || f == nil || f.GetPath() != path || f.GetType() != "file" || !gitObject.MatchString(f.GetSHA()) || f.GetSize() > evidence.MaxSourceBytes {
		return nil
	}
	raw, err := f.GetContent()
	if err != nil || len(raw) > evidence.MaxSourceBytes || b.bytes+len(raw) > 1<<20 {
		return nil
	}
	b.bytes += len(raw)
	def, err := evidence.ParseDefinition(ctx, []byte(raw), commit, f.GetSHA())
	if err != nil {
		return nil
	}
	return def
}

func jobFact(j *github.WorkflowJob, origin evidence.Origin) evidence.Job {
	fact := evidence.Job{ID: j.GetID(), Status: j.GetStatus(), Result: j.GetConclusion(), Start: j.GetStartedAt().Time.UTC(), End: j.GetCompletedAt().Time.UTC(), Created: j.GetCreatedAt().Time.UTC(), Assigned: j.GetRunnerID() > 0}
	if origin != evidence.Same {
		return fact
	}
	fact.NameKey = evidence.Digest(j.GetName())
	labels := slices.Clone(j.Labels)
	slices.Sort(labels)
	if len(labels) > 0 {
		fact.Runner = evidence.Digest(strings.Join(labels, "\x00"))
	}
	for _, s := range j.Steps {
		if s == nil || s.GetNumber() <= 0 || len(fact.Steps) >= 128 {
			continue
		}
		role := "other"
		if strings.Contains(strings.ToLower(s.GetName()), "report") {
			role = "report"
		}
		var seconds int64
		if start, end := s.GetStartedAt().Time, s.GetCompletedAt().Time; !start.IsZero() && !start.Before(fact.Start) && !end.After(fact.End) && end.After(start) {
			seconds = int64(end.Sub(start) / time.Second)
		}
		fact.Steps = append(fact.Steps, evidence.Step{Number: int(s.GetNumber()), Role: role, Result: s.GetConclusion(), Seconds: seconds})
	}
	return fact
}
