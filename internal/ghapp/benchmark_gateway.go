package ghapp

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/go-github/v88/github"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/logparser"
)

// FetchBenchmarkEvidence reads the current PR head and one completed run with all jobs.
// The caller checks every identity before consuming the result.
func (g *LiveGitHubGateway) FetchBenchmarkEvidence(ctx context.Context, repo domain.Repository, prNumber int, runID int64) (string, string, domain.WorkflowRun, []domain.WorkflowJob, error) {
	owner, name, ok := strings.Cut(repo.FullName, "/")
	if !ok {
		return "", "", domain.WorkflowRun{}, nil, fmt.Errorf("invalid repository")
	}
	gh, _, err := g.clientFor(repo.InstallationID)
	if err != nil {
		return "", "", domain.WorkflowRun{}, nil, err
	}
	pr, resp, err := gh.PullRequests.Get(ctx, owner, name, prNumber)
	g.recordRate(repo.InstallationID, resp)
	if err != nil || pr == nil || pr.Head == nil {
		return "", "", domain.WorkflowRun{}, nil, fmt.Errorf("could not read PR head: %v", err)
	}
	wr, resp, err := gh.Actions.GetWorkflowRunByID(ctx, owner, name, runID)
	g.recordRate(repo.InstallationID, resp)
	if err != nil || wr == nil {
		return "", "", domain.WorkflowRun{}, nil, fmt.Errorf("could not read run: %v", err)
	}
	run := runFromGitHub(repo, wr)
	var jobs []domain.WorkflowJob
	for page := 1; page != 0; {
		result, response, e := gh.Actions.ListWorkflowJobs(ctx, owner, name, runID, &github.ListWorkflowJobsOptions{Filter: "latest", ListOptions: github.ListOptions{PerPage: 100, Page: page}})
		g.recordRate(repo.InstallationID, response)
		if e != nil || result == nil || response == nil {
			return "", "", domain.WorkflowRun{}, nil, fmt.Errorf("could not read complete jobs: %v", e)
		}
		for _, gj := range result.Jobs {
			if gj == nil || gj.GetRunID() != runID || int(gj.GetRunAttempt()) != run.RunAttempt || gj.GetStatus() != "completed" {
				return "", "", domain.WorkflowRun{}, nil, fmt.Errorf("jobs changed during collection")
			}
			job, _ := jobFromGitHub(ctx, repo, run, gj)
			jobs = append(jobs, job)
		}
		page = response.NextPage
		if page == 0 && int(result.GetTotalCount()) != len(jobs) {
			return "", "", domain.WorkflowRun{}, nil, fmt.Errorf("incomplete job list")
		}
	}
	return pr.Head.GetRef(), pr.Head.GetSHA(), run, jobs, nil
}

func (g *LiveGitHubGateway) FetchBenchmarkCacheHit(ctx context.Context, repo domain.Repository, job domain.WorkflowJob) (bool, error) {
	owner, name, ok := strings.Cut(repo.FullName, "/")
	if !ok {
		return false, fmt.Errorf("invalid repository")
	}
	gh, _, err := g.clientFor(repo.InstallationID)
	if err != nil {
		return false, err
	}
	u, resp, err := gh.Actions.GetWorkflowJobLogs(ctx, owner, name, job.ID, 2)
	g.recordRate(repo.InstallationID, resp)
	if err != nil || u == nil {
		return false, fmt.Errorf("job log unavailable: %v", err)
	}
	parsed, ok := streamAndParseSignedLogURL(ctx, g.logHTTPClient, u.String(), logparser.LogContext{RepoID: repo.ID, WorkflowID: job.WorkflowID, JobID: job.ID, JobName: job.Name})
	if !ok {
		return false, fmt.Errorf("job log unavailable")
	}
	for _, signal := range parsed.Signals {
		if signal.CacheHit {
			return true, nil
		}
	}
	return false, nil
}
