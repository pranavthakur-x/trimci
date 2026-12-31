package web

import (
	"context"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/validation"
)

type validationCheck = validation.Check

func evaluateRepoValidationChecks(ctx context.Context, repo domain.Repository, files []domain.WorkflowFile) ([]string, []validationCheck) {
	report := validation.Repository(ctx, repo, files)
	return report.Stacks, report.Checks
}
