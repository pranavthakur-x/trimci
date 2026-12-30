package ghapp

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"log/slog"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
)

// EnsureOrgAndInstallation creates the organization and installation rows that
// repositories reference. Existing paid plans are left unchanged.
func EnsureOrgAndInstallation(ctx context.Context, st store.Store, installationID, accountID int64, login string, mode domain.PermissionMode) (err error) {
	ctx = obs.WithInstallationID(ctx, installationID)
	ctx, span := obs.StartSpan(ctx, "ghapp.EnsureOrgAndInstallation", slog.Int64("installation_id", installationID))
	defer span.End(&err)

	if st == nil {
		return nil
	}
	login = strings.TrimSpace(login)
	if login == "" {
		return apperr.New(apperr.CodeInvalidInput, "ghapp.EnsureOrgAndInstallation", "missing account login")
	}
	if !mode.IsValid() {
		mode = domain.ModeReadOnly
	}

	org, gErr := st.GetOrganizationByLogin(ctx, login)
	if gErr != nil {
		if accountID <= 0 {
			accountID = syntheticGitHubOrgID(login)
		}
		org = domain.Organization{
			GitHubOrgID:      accountID,
			Login:            login,
			Plan:             domain.PlanFree,
			DefaultObjective: domain.ObjectiveCostFirst,
			CreatedAt:        time.Now().UTC(),
		}
		if uErr := st.UpsertOrganization(ctx, org); uErr != nil {
			return uErr
		}
		org, gErr = st.GetOrganizationByLogin(ctx, login)
		if gErr != nil {
			return gErr
		}
	}

	return st.UpsertInstallation(ctx, domain.Installation{
		ID:               installationID,
		OrgID:            org.ID,
		Mode:             mode,
		RateLimitRem:     5000,
		RateLimitResetAt: time.Now().UTC(),
		CreatedAt:        time.Now().UTC(),
	})
}

func syntheticGitHubOrgID(login string) int64 {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(login))))
	id := int64(binary.BigEndian.Uint64(sum[:8]) >> 1)
	if id == 0 {
		return 1
	}
	return id
}

func ownerLogin(fullName, fallback string) string {
	if parts := strings.SplitN(fullName, "/", 2); len(parts) == 2 && parts[0] != "" {
		return parts[0]
	}
	return strings.TrimSpace(fallback)
}
