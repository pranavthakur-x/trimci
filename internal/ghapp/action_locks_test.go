package ghapp

import (
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/validation"
)

func TestActionLockScopeAndDrift(t *testing.T) {
	const name = ".github/workflows/ci.yml"
	const ref = "actions/checkout@v4"
	const yamlSrc = `on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
  publish:
    uses: org/shared/.github/workflows/release.yml@v2
`
	const lock = `version: 'v0.0.3'
workflows:
  '.github/workflows/ci.yml':
    - 'actions/checkout@v4'
    - 'org/shared/.github/workflows/release.yml@v2'
dependencies:
  'actions/checkout@v4':
    ref: v4
    owner_id: 1
    repo_id: 2
    commit: sha1-COMMIT
  'org/shared/.github/workflows/release.yml@v2':
    ref: v2
    owner_id: 1
    repo_id: 3
    commit: sha1-COMMIT
`
	refs := map[int64][]validation.Reference{}
	for i, c := range []string{"a", "b"} {
		files := []domain.WorkflowFile{{Path: name, RawYAML: []byte(yamlSrc)}, {Path: "other.yml"}}
		sha := strings.Repeat(c, 40)
		AttachActionLocks(files, []byte(strings.ReplaceAll(lock, "COMMIT", sha)))
		if files[0].ActionLocks[ref] != sha || len(files[1].ActionLocks) != 0 {
			t.Fatalf("wrong scope %+v", files)
		}
		report := validation.Repository(t.Context(), domain.Repository{}, files[:1])
		refs[int64(i+1)] = report.References
	}
	shared := validation.Compare(refs)
	if len(shared) != 2 || !shared[0].Workflow || shared[0].Unpinned != 2 || shared[1].Versions != 2 || shared[1].Unpinned != 0 {
		t.Fatalf("wrong lock comparison %+v", shared)
	}
	for _, raw := range []string{lock, strings.ReplaceAll(lock, "COMMIT", strings.Repeat("f", 39)), "version: ["} {
		files := []domain.WorkflowFile{{Path: name}}
		AttachActionLocks(files, []byte(raw))
		if len(files[0].ActionLocks) > 0 {
			t.Fatal("malformed lock accepted")
		}
	}
}
