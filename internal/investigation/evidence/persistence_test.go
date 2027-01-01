package evidence_test

import (
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/store"
)

func TestRetryFixtureAfterPublication(t *testing.T) {
	ctx := t.Context()
	fixture := evidence.RetryFixture(t)
	id := time.Now().UnixNano()
	org := fmt.Sprintf("org_retry_%d", id)
	scope := evidence.Scope{Workspace: "retry-fixture", RepoID: id, InstallationID: id, GrantEpoch: 1, RepoEpoch: 1}
	roundTrip := func(t *testing.T, st interface {
		store.Store
		store.EvidenceStore
	}) evidence.Report {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(st.UpsertOrganization(ctx, domain.Organization{ID: org, GitHubOrgID: id, Login: org}))
		must(st.UpsertInstallation(ctx, domain.Installation{ID: id, OrgID: org, RateLimitResetAt: time.Now()}))
		must(st.UpsertRepository(ctx, domain.Repository{ID: id, InstallationID: id, FullName: org + "/fixture", IsEnabled: true}))
		for _, a := range fixture.Attempts {
			must(st.PublishAttempt(ctx, scope, a))
		}
		snapshot, err := st.ReadEvidence(ctx, scope, fixture.Window)
		must(err)
		report, err := evidence.Evaluate(ctx, snapshot, evidence.Compute)
		must(err)
		report.SnapshotID, err = evidence.SnapshotID(scope, snapshot, 1)
		must(err)
		if report.Coverage.JobRows != 140 || report.Coverage.Classes[evidence.Earlier] != (evidence.Bucket{Count: 44, Seconds: 7185}) || report.Coverage.Classes[evidence.Observed].Seconds != 15077 {
			t.Fatal(report.Coverage)
		}
		return report
	}
	want := roundTrip(t, store.NewMemoryStore())
	t.Run("postgres", func(t *testing.T) {
		url := os.Getenv("TEST_DATABASE_URL")
		if url == "" {
			t.Skip("TEST_DATABASE_URL not set")
		}
		pg, err := store.NewPostgresStore(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer pg.Close()
		defer func() {
			if _, err := pg.Pool().Exec(ctx, "DELETE FROM organizations WHERE id=$1", org); err != nil {
				t.Error(err)
			}
		}()
		if got := roundTrip(t, pg); !reflect.DeepEqual(got, want) {
			t.Errorf("memory and postgres differ: %+v / %+v", want, got)
		}
	})
}
