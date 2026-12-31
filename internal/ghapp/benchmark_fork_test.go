package ghapp

import (
	"github.com/google/go-github/v88/github"
	"github.com/trimci/trimci/internal/domain"
	"testing"
)

func TestPullRequestWithMissingRepositoryMetadataIsUntrusted(t *testing.T) {
	repo := domain.Repository{ID: 1}
	wr := &github.WorkflowRun{Event: github.String("pull_request"), Repository: &github.Repository{ID: github.Int64(1)}}
	if !runFromGitHub(repo, wr).IsForkPR {
		t.Fatal("missing head repo accepted")
	}
	wr.HeadRepository = &github.Repository{ID: github.Int64(1)}
	if runFromGitHub(repo, wr).IsForkPR {
		t.Fatal("same repo marked fork")
	}
	wr.Repository = nil
	if !runFromGitHub(repo, wr).IsForkPR {
		t.Fatal("missing base repo accepted")
	}
	wr.Event = github.String("push")
	if runFromGitHub(repo, wr).IsForkPR {
		t.Fatal("non PR event unexpectedly rejected")
	}
}

func TestPriorAttemptRequiresCompletedMatchingIdentity(t *testing.T) {
	repo := domain.Repository{ID: 1}
	current := domain.WorkflowRun{ID: 99, RunAttempt: 2, HeadSHA: "abc", HeadBranch: "branch", Event: "pull_request", WorkflowID: 7}
	prior := &github.WorkflowRun{ID: github.Int64(99), RunAttempt: github.Int(1), HeadSHA: github.String("abc"), HeadBranch: github.String("branch"), Event: github.String("pull_request"), WorkflowID: github.Int64(7), Status: github.String("completed"), Repository: &github.Repository{ID: github.Int64(1)}, HeadRepository: &github.Repository{ID: github.Int64(1)}}
	if !compatiblePriorAttempt(repo, current, prior) {
		t.Fatal("matching attempt rejected")
	}
	prior.Status = github.String("in_progress")
	if compatiblePriorAttempt(repo, current, prior) {
		t.Fatal("incomplete attempt accepted")
	}
	prior.Status = github.String("completed")
	prior.HeadRepository = nil
	if compatiblePriorAttempt(repo, current, prior) {
		t.Fatal("ambiguous head accepted")
	}
	prior.HeadRepository = &github.Repository{ID: github.Int64(1)}
	prior.HeadSHA = github.String("other")
	if compatiblePriorAttempt(repo, current, prior) {
		t.Fatal("different head accepted")
	}
}
