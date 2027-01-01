package ghapp

import (
	"context"
	"errors"

	"github.com/google/go-github/v88/github"
)

// Reconcile only the exact signed commit generated in this delivery. Even a
// matching branch and marker are insufficient when the remote head differs.
func matchesReceipt(pr *github.PullRequest, repoID int64, branch, head, base, body string) bool {
	return pr != nil && pr.GetNumber() > 0 && pr.GetDraft() && pr.GetState() == "open" && pr.GetHead().GetRepo().GetID() == repoID && pr.GetBase().GetRepo().GetID() == repoID && pr.GetHead().GetRef() == branch && pr.GetHead().GetSHA() == head && pr.GetBase().GetSHA() == base && pr.GetUser().GetType() == "Bot" && bodyDigest(pr.GetBody()) == body
}

func reconcileReceipt(ctx context.Context, gh *github.Client, owner, name string, repoID int64, branch, head, base, body string) (*github.PullRequest, error) {
	prs, resp, err := gh.PullRequests.List(ctx, owner, name, &github.PullRequestListOptions{State: "all", Head: owner + ":" + branch, ListOptions: github.ListOptions{PerPage: 100}})
	if err != nil || resp == nil || resp.NextPage != 0 || len(prs) != 1 || !matchesReceipt(prs[0], repoID, branch, head, base, body) {
		return nil, errors.New("ambiguous draft delivery, reservation retained")
	}
	commit, _, err := gh.Repositories.GetCommit(ctx, owner, name, head, nil)
	if err != nil || commit.GetSHA() != head || commit.GetAuthor().GetID() <= 0 || commit.GetAuthor().GetID() != prs[0].GetUser().GetID() || !commit.GetCommit().GetVerification().GetVerified() || len(commit.Parents) != 1 || commit.Parents[0].GetSHA() != base {
		return nil, errors.New("unverified draft commit or actor")
	}
	return prs[0], nil
}
