package ghapp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v88/github"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/ratelimit"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/validation"
)

// PublicReader has no installation, personal token, or write methods.
type PublicReader struct{ gateway *LiveGitHubGateway }

func NewPublicReader(base string) *PublicReader {
	return &PublicReader{NewLiveGitHubGateway(LiveGatewayConfig{BaseAPIURL: base, RateLimiter: ratelimit.NewTracker(8)})}
}

func (p *PublicReader) verifiedCollection(ctx context.Context, scan scans.Scan) (*collection, error) {
	slug := scan.Repository
	owner, name, ok := strings.Cut(slug, "/")
	if !ok {
		return nil, scans.ErrUnavailable
	}
	g := p.gateway
	gh, _, err := g.clientWithTransport(0, limitEvidenceResponses)
	if err != nil {
		return nil, err
	}
	b := &collection{g: g, gh: gh, owner: owner, name: name, requestLimit: 42, repo: domain.Repository{ID: scan.RepositoryID}}
	if err = b.allow(ctx); err != nil {
		return nil, scans.ErrUpstream
	}
	return b, b.verifyPublic(ctx, slug)
}

func (p *PublicReader) Verify(ctx context.Context, scan scans.Scan) error {
	if scan.RepositoryID <= 0 {
		return scans.ErrUnavailable
	}
	_, err := p.verifiedCollection(ctx, scan)
	return err
}

func (p *PublicReader) collect(ctx context.Context, scan scans.Scan, publish func(scans.Progress) error) (scans.Progress, error) {
	progress := scan.Progress
	b, err := p.verifiedCollection(ctx, scan)
	if err != nil {
		return scans.Progress{}, err
	}
	progress.RepositoryID = b.repo.ID
	b.resume = progress.Resume
	var saveErr error
	b.checkpoint = func(a evidence.Attempt) error {
		progress.Resume = &a
		saveErr = publish(progress)
		return saveErr
	}
	progress.Verified = time.Now().UTC()
	if err = b.allow(ctx); err != nil {
		return scans.Progress{}, scans.ErrUpstream
	}

	progress.Stage = "discovering"
	if err = publish(progress); err != nil {
		return progress, err
	}
	inventory, resp, err := b.gh.Actions.ListWorkflows(ctx, b.owner, b.name, &github.ListOptions{PerPage: 100})
	b.rate(resp)
	if err != nil || inventory == nil || inventory.TotalCount == nil || inventory.GetTotalCount() < len(inventory.Workflows) || len(inventory.Workflows) > 100 {
		return progress, scans.ErrUpstream
	}
	progress.Discovered = inventory.GetTotalCount()
	// Prioritize CI/test workflows without assuming that their names prove behavior.
	slices.SortStableFunc(inventory.Workflows, func(a, b *github.Workflow) int {
		return priority(a) - priority(b)
	})
	progress.Stage = "collecting"
	if err = publish(progress); err != nil {
		return progress, err
	}
	// Resume only completed workflow checkpoints under the same repository identity.
	seen := map[int64]bool{}
	for _, wf := range progress.Workflows {
		seen[wf.ID] = true
	}
	for _, wf := range inventory.Workflows {
		if wf == nil || seen[wf.GetID()] || wf.GetID() <= 0 || !workflowPath.MatchString(wf.GetPath()) {
			continue
		}
		if b.requests >= 42 || progress.Attempts >= 16 || len(progress.Workflows) >= 12 {
			break
		}
		if err = b.allow(ctx); err != nil {
			if p.cooldown() > 0 {
				return progress, scans.ErrUpstream
			}
			break
		}
		result, count, err := b.readWorkflow(ctx, wf, scan.Created, 16-progress.Attempts)
		if saveErr != nil {
			return progress, saveErr
		}
		if p.cooldown() > 0 {
			return progress, scans.ErrUpstream
		}
		if err != nil {
			if ctx.Err() != nil {
				return progress, ctx.Err()
			}
			progress.Message = "GitHub returned incomplete workflow data. Try again after the API quota resets."
			break
		}
		progress.Resume = nil
		seen[wf.GetID()] = true
		progress.Workflows = append(progress.Workflows, result)
		progress.Attempts += count
		if err = publish(progress); err != nil {
			return progress, err
		}
	}
	if len(progress.Workflows) == 0 && progress.Discovered > 0 {
		return progress, scans.ErrUpstream
	}
	if err = b.verifyPublic(ctx, scan.Repository); err != nil {
		return scans.Progress{}, err
	}
	progress.Verified = time.Now().UTC()
	progress.Resume = nil
	progress.Stage = "finished"
	if progress.Discovered > 0 && progress.Message == "" {
		progress.Message = "Recent sample only. GitHub API limits and unresolved workflow revisions can restrict coverage."
	}
	return progress, nil
}

func priority(w *github.Workflow) int {
	if w == nil {
		return 3
	}
	switch strings.ToLower(strings.TrimPrefix(w.GetPath(), ".github/workflows/")) {
	case "test.yml", "test.yaml", "tests.yml", "tests.yaml", "ci.yml", "ci.yaml":
		return 0
	}
	if w.GetState() == "active" {
		return 1
	}
	return 2
}

func (b *collection) verifyPublic(ctx context.Context, slug string) error {
	repo, resp, err := b.gh.Repositories.Get(ctx, b.owner, b.name)
	b.rate(resp)
	if err != nil {
		var limited *github.RateLimitError
		if errors.As(err, &limited) || resp == nil || resp.StatusCode != 404 {
			return scans.ErrUpstream
		}
		return scans.ErrUnavailable
	}
	if repo == nil || repo.Private == nil || repo.GetPrivate() || repo.GetID() <= 0 || !strings.EqualFold(repo.GetFullName(), slug) ||
		(repo.GetVisibility() != "" && repo.GetVisibility() != "public") || (b.repo.ID != 0 && repo.GetID() != b.repo.ID) {
		return scans.ErrUnavailable
	}
	b.repo = domain.Repository{ID: repo.GetID(), FullName: slug}
	return nil
}

func (b *collection) readWorkflow(ctx context.Context, w *github.Workflow, end time.Time, remaining int) (scans.Workflow, int, error) {
	result := scans.Workflow{ID: w.GetID(), Path: w.GetPath(), Reports: map[evidence.Goal]evidence.Report{}}
	start := end.AddDate(0, 0, -evidence.MaxDays)
	snap := evidence.Snapshot{Window: evidence.Window{Start: start, End: end, WorkflowID: w.GetID()}, Truncated: true}
	runs, resp, err := b.gh.Actions.ListWorkflowRunsByID(ctx, b.owner, b.name, w.GetID(), historyOptions(start, end, 10))
	b.rate(resp)
	if err != nil || runs == nil || runs.TotalCount == nil {
		return result, 0, scans.ErrUpstream
	}
	seen := map[int64]bool{}
	for _, run := range runs.WorkflowRuns {
		if run == nil || run.GetID() <= 0 || seen[run.GetID()] || run.GetWorkflowID() != w.GetID() || run.GetRunAttempt() < 1 {
			continue
		}
		seen[run.GetID()] = true
		for n := run.GetRunAttempt(); n > 0 && len(snap.Attempts) < min(remaining, 8) && b.requests < 42; n-- {
			attempt, err := b.attempt(ctx, evidence.Key{Run: run.GetID(), Number: n}, w.GetID())
			if errors.Is(err, scans.ErrLease) {
				return result, 0, err
			}
			if err != nil && attempt.Run == 0 {
				if len(snap.Attempts) > 0 {
					break
				}
				return result, 0, scans.ErrUpstream
			}
			if !attempt.Created.Before(start) && attempt.Created.Before(end) {
				snap.Attempts = append(snap.Attempts, attempt)
			}
			if err != nil {
				break
			}
		}
	}
	page, err := evidence.Jobs(ctx, snap, "", "")
	if err != nil {
		return result, 0, err
	}
	result.Jobs = page.Rows
	b.publicChecks(ctx, &result)
	for _, goal := range []evidence.Goal{evidence.Feedback, evidence.Compute, evidence.Failure} {
		report, err := evidence.Evaluate(ctx, snap, goal)
		if err != nil {
			return result, 0, err
		}
		result.Reports[goal] = report
	}
	return result, len(snap.Attempts), nil
}

// Check the current default-branch file separately from historical run evidence.
// Persist titles only. File contents and arbitrary script text stay local.
func (b *collection) publicChecks(ctx context.Context, result *scans.Workflow) {
	path := result.Path
	if b.allow(ctx) != nil {
		return
	}
	f, _, resp, err := b.gh.Repositories.GetContents(ctx, b.owner, b.name, path, nil)
	b.rate(resp)
	if err != nil || f == nil || f.GetPath() != path || f.GetType() != "file" || f.GetSize() > evidence.MaxSourceBytes {
		return
	}
	data, err := f.GetContent()
	if err != nil || len(data) > evidence.MaxSourceBytes {
		return
	}
	report := validation.Repository(ctx, b.repo, []domain.WorkflowFile{{Path: path, RawYAML: []byte(data)}})
	calls := 0
	for _, ref := range report.References {
		if !ref.Workflow {
			continue
		}
		calls++
		if len(result.Dependencies) < 50 {
			result.Dependencies = append(result.Dependencies, scans.Dependency{Name: ref.Name, Ref: ref.Ref, Pinned: ref.Pinned, Inherits: ref.Inherits})
		}
	}
	result.ReusableCalls = &calls
	var checks []string
	for _, check := range report.Checks {
		if check.Status != "pass" {
			checks = append(checks, check.Title)
		}
	}
	result.Checks = checks
}
