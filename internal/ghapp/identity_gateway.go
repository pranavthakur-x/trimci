package ghapp

import (
	"context"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
)

// WithRepositoryIdentity rejects a renamed or replaced GitHub repository during a queued scan.
func WithRepositoryIdentity(g GitHubGateway, expectedID int64) GitHubGateway {
	return &identityGateway{GitHubGateway: g, expectedID: expectedID}
}

type identityGateway struct {
	GitHubGateway
	expectedID int64
}

func (g *identityGateway) FetchRepositorySnapshot(ctx context.Context, installationID int64, owner, repo string) (domain.Repository, []domain.WorkflowFile, error) {
	r, workflows, err := g.GitHubGateway.FetchRepositorySnapshot(ctx, installationID, owner, repo)
	if err != nil {
		return r, nil, err
	}
	if g.expectedID <= 0 || r.ID != g.expectedID {
		return domain.Repository{}, nil, apperr.New(apperr.CodeForbidden, "ghapp.identityGateway", "GitHub repository identity changed")
	}
	return r, workflows, nil
}
