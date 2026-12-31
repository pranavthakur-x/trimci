package ghapp

import (
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
)

const actionLockPath = ".github/workflows/actions.lock"

// AttachActionLocks records resolutions for the workflows explicitly listed by gh actions-lock.
// GitHub verifies repository identities and reachability at run time.
func AttachActionLocks(files []domain.WorkflowFile, raw []byte) {
	var lock struct {
		Version      string              `yaml:"version"`
		Workflows    map[string][]string `yaml:"workflows"`
		Dependencies map[string]struct {
			Ref    string `yaml:"ref"`
			Commit string `yaml:"commit"`
			Owner  int64  `yaml:"owner_id"`
			Repo   int64  `yaml:"repo_id"`
		} `yaml:"dependencies"`
	}
	if len(raw) == 0 || len(raw) > 1<<20 || yaml.Unmarshal(raw, &lock) != nil || lock.Version != "v0.0.3" {
		return
	}
	for i, f := range files {
		for _, key := range lock.Workflows[f.Path] {
			d, ok := lock.Dependencies[key]
			if !ok || d.Owner <= 0 || d.Repo <= 0 || !strings.HasPrefix(d.Commit, "sha1-") {
				continue
			}
			name, ref, _ := astutil.RemoteReference(key)
			sha := strings.TrimPrefix(d.Commit, "sha1-")
			if name == "" || ref == "" || d.Ref != ref || !astutil.IsCommitSHA(sha) {
				continue
			}
			if files[i].ActionLocks == nil {
				files[i].ActionLocks = make(map[string]string)
			}
			files[i].ActionLocks[key] = strings.ToLower(sha)
		}
	}
}
