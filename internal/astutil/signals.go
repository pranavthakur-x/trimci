package astutil

import (
	"regexp"
	"strings"

	"github.com/rhysd/actionlint"
)

var fullCommitRef = regexp.MustCompile("^[0-9a-fA-F]{40}$")

func IsCommitSHA(ref string) bool { return fullCommitRef.MatchString(ref) }

// RemoteReference classifies GitHub uses references without resolving tags or fetching code.
func RemoteReference(uses string) (name, ref string, pinned bool) {
	name, ref, ok := strings.Cut(strings.TrimSpace(uses), "@")
	if !ok || !strings.Contains(name, "/") || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "docker://") {
		return "", "", false
	}
	return name, ref, fullCommitRef.MatchString(ref)
}

// PermissionLevel describes explicit YAML only. Effective access also depends on GitHub settings.
func PermissionLevel(p *actionlint.Permissions) string {
	if p == nil {
		return "unspecified"
	}
	if p.All != nil {
		return strings.ToLower(p.All.Value)
	}
	for _, scope := range p.Scopes {
		if scope != nil && scope.Value != nil && strings.EqualFold(scope.Value.Value, "write") {
			return "scoped-write"
		}
	}
	return "read-or-none"
}

func ActionInput(a *actionlint.ExecAction, key string) string {
	if input := a.Inputs[key]; input != nil && input.Value != nil {
		return strings.ToLower(strings.TrimSpace(input.Value.Value))
	}
	return ""
}
