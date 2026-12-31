package validation

import (
	"regexp"
	"slices"
	"strings"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/astutil"
)

// Avoid treating cache: false, unknown action defaults and arbitrary inputs as cache hits.
var defaultGoCache = regexp.MustCompile(`^v[456](\.[0-9]+){0,2}$`)

func (s *scan) action(name, ref string, a *actionlint.ExecAction, at Location) {
	cache := astutil.ActionInput(a, "cache")
	cached := false
	switch name {
	case "actions/checkout":
		s.checkouts = append(s.checkouts, at)
		if astutil.ActionInput(a, "persist-credentials") != "false" {
			s.persisted = append(s.persisted, at)
		}
	case "actions/setup-node":
		s.stacks["Node.js"] = true
		cached = cache == "npm" || cache == "pnpm" || cache == "yarn"
	case "actions/setup-go":
		s.stacks["Go"] = true
		cached = cache == "true" || (cache == "" && defaultGoCache.MatchString(ref))
	case "actions/setup-python":
		s.stacks["Python"] = true
		cached = cache == "pip" || cache == "pipenv" || cache == "poetry"
	case "astral-sh/setup-uv":
		s.stacks["Python"] = true
		cached = astutil.ActionInput(a, "enable-cache") == "true"
	case "dtolnay/rust-toolchain", "actions-rs/toolchain":
		s.stacks["Rust"] = true
	case "swatinem/rust-cache":
		s.stacks["Rust"] = true
		cached = true
	case "docker/build-push-action":
		s.stacks["Docker"] = true
		cached = astutil.ActionInput(a, "cache-from") != ""
	case "actions/cache", "actions/cache/restore":
		cached = astutil.ActionInput(a, "key") != "" && astutil.ActionInput(a, "path") != ""
	case "github/codeql-action/analyze", "actions/dependency-review-action", "gitleaks/gitleaks-action", "aquasecurity/trivy-action", "golang/govulncheck-action", "zizmorcore/zizmor-action", "google/osv-scanner-action/osv-scanner-action":
		s.security = append(s.security, at)
	case "golangci/golangci-lint-action":
		s.stacks["Go"] = true
		s.lint = append(s.lint, at)
	case "pre-commit/action", "pre-commit-ci/lite-action", "astral-sh/ruff-action":
		s.lint = append(s.lint, at)
	}
	if cached {
		s.caches = append(s.caches, at)
	}
}

// command matches parsed invocations, not comments, step labels or strings passed to echo.
// Its return value indicates an explicit publishing operation.
func (s *scan) command(cmd astutil.ShellCommand, at Location) bool {
	name, args := cmd.Name, cmd.Args
	// Unwrap runner prefixes (uv run --no-sync ..., poetry run ..., npx ..., pnpm exec ...)
	// skipping any runner flags before the target command.
	if len(args) > 0 && (name == "npx" ||
		((name == "uv" || name == "poetry" || name == "pdm" || name == "hatch" || name == "pipenv") && args[0] == "run") ||
		((name == "pnpm" || name == "yarn" || name == "bundle") && args[0] == "exec")) {
		if name != "npx" {
			args = args[1:]
		}
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			flag := args[0]
			args = args[1:]
			// Skip value argument for common two-token runner flags like --group tests, --python 3.12, --extra all.
			if !strings.Contains(flag, "=") && len(args) > 1 && isValueRunnerFlag(flag) {
				args = args[1:]
			}
		}
		if len(args) > 0 {
			name, args = args[0], args[1:]
		}
	}
	if (name == "python" || name == "python3") && len(args) > 1 && args[0] == "-m" {
		name, args = args[1], args[2:]
	}
	var op, sub string
	if len(args) > 0 {
		op = args[0]
	}
	if len(args) > 1 {
		sub = args[1]
	}
	test, lint, security, publish := false, false, false, false
	switch name {
	case "go":
		s.stacks["Go"] = true
		test, lint = op == "test", op == "vet"
		if test {
			s.goTests = append(s.goTests, at)
			if slices.Contains(args, "-race") || slices.Contains(args, "-race=true") {
				s.race = append(s.race, at)
			}
		}
	case "npm", "pnpm", "yarn", "bun":
		s.stacks["Node.js"] = true
		if name == "npm" && (op == "install" || op == "i") && (len(args) == 1 || simpleInstallFlags(args[1:])) {
			s.npmInstalls = append(s.npmInstalls, at)
		}
		publish = op == "publish"
		security = op == "audit"
		if op == "run" {
			op = sub
		}
		test = op == "test" || strings.HasPrefix(op, "test:")
		lint = op == "lint" || op == "typecheck"
	case "jest", "vitest", "playwright":
		s.stacks["Node.js"] = true
		test = name != "playwright" || op == "test"
	case "eslint", "tsc", "biome":
		s.stacks["Node.js"] = true
		lint = true
	case "pytest", "unittest", "tox", "nox":
		s.stacks["Python"] = true
		test = true
	case "ruff", "mypy", "flake8", "pyright", "basedpyright":
		s.stacks["Python"] = true
		lint = name != "ruff" || op == "check"
	case "pre-commit", "prek":
		lint = true
	case "bash", "sh":
		if strings.Contains(strings.ToLower(op), "test") {
			test = true
		}
		if strings.Contains(strings.ToLower(op), "lint") || strings.Contains(strings.ToLower(op), "format") {
			lint = true
		}
	case "pip", "pip3", "poetry":
		s.stacks["Python"] = true
		publish = op == "publish"
	case "cargo":
		s.stacks["Rust"] = true
		test, lint, security, publish = op == "test", op == "clippy", op == "audit", op == "publish"
	case "docker":
		s.stacks["Docker"] = true
		publish = op == "push"
	case "make":
		test = op == "test"
		lint = op == "vet" || op == "lint"
	case "golangci-lint", "staticcheck":
		s.stacks["Go"] = true
		lint = true
	case "govulncheck", "gitleaks", "trivy", "gosec", "bandit", "zizmor", "osv-scanner":
		security = true
	case "gh":
		publish = op == "release" && (sub == "create" || sub == "upload")
	case "goreleaser":
		publish = op == "release" && !slices.Contains(args, "--snapshot") && !slices.Contains(args, "--skip=publish")
	}
	if test {
		s.tests = append(s.tests, at)
	}
	if lint {
		s.lint = append(s.lint, at)
	}
	if security {
		s.security = append(s.security, at)
	}
	return publish && !slices.Contains(args, "--dry-run")
}

func isValueRunnerFlag(flag string) bool {
	switch flag {
	case "--group", "--extra", "--python", "--with", "--with-editable", "--directory", "--project", "--env-file", "-p", "-e", "-C":
		return true
	default:
		return false
	}
}

func simpleInstallFlags(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--no-audit", "--no-fund", "--ignore-scripts", "--silent", "--legacy-peer-deps", "--prefer-offline":
		default:
			return false
		}
	}
	return true
}

func (s *scan) qualityChecks(reportAbsences bool) {
	if len(s.goTests) > 0 {
		if len(s.race) > 0 {
			s.add(Check{ID: "go_race_detector", Category: "quality", Standard: "Go", Title: "Go race test found", Status: "pass", Detail: "At least one go test command includes the race detector."}, s.race)
		} else {
			s.add(Check{ID: "go_race_detector", Category: "quality", Standard: "Go", Title: "Consider a Go race test", Status: "missing", Detail: "The detected go test commands omit -race. It can catch races on executed paths at extra runtime and memory cost.", Verify: "Try a separate job on a supported runner with cgo enabled. Compare duration and inspect any race reports.", YAMLSnippet: "- run: go test -race ./..."}, s.goTests)
		}
	}
	if len(s.npmInstalls) > 0 {
		c := Check{ID: "node_frozen_lockfile", Category: "quality", Standard: "npm", Title: "Check for an npm lockfile", Status: "review", Detail: "A project install uses npm install. Check for a committed package-lock.json or npm-shrinkwrap.json in the working directory before switching to npm ci.", Verify: "Run npm ci on a clean checkout using the same dependency resolution flags. Confirm tests pass without changing the lockfile."}
		if slices.Contains(s.repo.RootLockfiles, "package-lock.json") || slices.Contains(s.repo.RootLockfiles, "npm-shrinkwrap.json") {
			c.Status, c.Title, c.YAMLSnippet = "missing", "Use npm ci for locked installs", "- run: npm ci"
			c.Detail = "A root npm lockfile exists. For installs using that lockfile, npm ci fails on dependency drift instead of updating it."
		}
		s.add(c, s.npmInstalls)
	}
	// One tool match establishes presence only. Avoid claims about PR coverage or execution.
	signal := func(id, cat, standard, title, missing, detail, verify, snippet string, locs []Location) {
		if len(locs) > 0 {
			s.add(Check{ID: id, Category: cat, Standard: standard, Title: title, Status: "pass", Detail: "Found in at least one parsed job. Execution and coverage are unverified."}, locs)
		} else if reportAbsences {
			s.add(Check{ID: id, Category: cat, Standard: standard, Title: missing, Status: "missing", Detail: detail, Verify: verify, YAMLSnippet: snippet}, nil)
		}
	}
	test, lint, scan := "", "", ""
	switch {
	case s.stacks["Go"]:
		test, lint, scan = "- run: go test ./...", "- run: go vet ./...", "- run: govulncheck ./..."
	case s.stacks["Python"]:
		test, lint = "- run: python -m pytest", "- run: ruff check ."
	case s.stacks["Rust"]:
		test, lint = "- run: cargo test", "- run: cargo clippy -- -D warnings"
	case slices.Contains(s.repo.RootLockfiles, "package-lock.json"):
		test, lint, scan = "- run: npm test", "- run: npm run lint", "- run: npm audit --audit-level=high"
	case slices.Contains(s.repo.RootLockfiles, "pnpm-lock.yaml"):
		test, lint = "- run: pnpm test", "- run: pnpm run lint"
	case slices.Contains(s.repo.RootLockfiles, "yarn.lock"):
		test, lint = "- run: yarn test", "- run: yarn lint"
	}
	signal("security_scanning", "security", "CI security", "Security scan found", "Check security scan coverage", "No recognized scan step was found. Check for external scanners before adding a dependency or source scan.", "Confirm the tool is installed and inspect its report on a test PR.", scan, s.security)
	signal("automated_tests", "quality", "Test coverage", "Test command found", "Check automated test coverage", "No recognized test command was found. Tests may run inside a script or external service.", "Check the project test command and confirm a failing test blocks a test PR.", test, s.tests)
	signal("static_lint_vet", "quality", "Code quality", "Static check found", "Check lint or type checks", "No recognized static check was found in the parsed jobs.", "Confirm the project tool or script exists and reports a known issue on a test PR.", lint, s.lint)
	if len(s.caches) > 0 {
		s.add(Check{ID: "dependency_cache", Category: "speed", Standard: "GitHub Actions", Title: "Cache configuration found", Status: "pass", Detail: "A cache action, setup default or cache input was found. Compare warm and cold runs to confirm reuse."}, s.caches)
	}
}
