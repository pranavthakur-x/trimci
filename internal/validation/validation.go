// Package validation reports static signals from the workflows in a snapshot.
// It does not run third-party scanners or infer how a workflow executed.
package validation

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
)

type Location struct {
	Path string `json:"path"`
	Job  string `json:"job,omitempty"`
	Line int    `json:"line,omitempty"`
}

type Check struct {
	ID          string     `json:"id"`
	Category    string     `json:"category"`
	Standard    string     `json:"standard"`
	Title       string     `json:"title"`
	Status      string     `json:"status"` // warn, missing, review, pass
	Detail      string     `json:"detail"`
	Verify      string     `json:"verify,omitempty"`
	YAMLSnippet string     `json:"yaml_snippet,omitempty"`
	Locations   []Location `json:"locations,omitempty"`
	Count       int        `json:"count,omitempty"`
}

type Result struct {
	Stacks     []string
	Checks     []Check
	References []Reference
}

type scan struct {
	Result
	repo                                                                            domain.Repository
	stacks                                                                          map[string]bool
	inspected                                                                       int
	delegated                                                                       bool
	invalid, missingPermissions, broadPermissions, injection, privileged, inherited []Location
	checkouts, persisted, unpinned                                                  []Location
	branchRef                                                                       bool
	releases, noEnv, noAttest, incompleteAttest                                     []Location
	tests, lint, security, race, goTests, npmInstalls, caches                       []Location
}

func newScan(repo domain.Repository) *scan {
	s := &scan{repo: repo, stacks: map[string]bool{}}
	for _, file := range repo.RootLockfiles {
		switch strings.ToLower(file) {
		case "go.sum":
			s.stacks["Go"] = true
		case "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb":
			s.stacks["Node.js"] = true
		case "requirements.txt", "poetry.lock", "uv.lock":
			s.stacks["Python"] = true
		case "cargo.lock":
			s.stacks["Rust"] = true
		}
	}
	return s
}

func Repository(ctx context.Context, repo domain.Repository, files []domain.WorkflowFile) Result {
	s := newScan(repo)
	for _, f := range files {
		if repo.Config.IsWorkflowIgnored(f.Path) {
			continue
		}
		if ctx.Err() != nil {
			return Result{}
		}
		pw := astutil.ParseSignals(f.Path, f.RawYAML)
		if pw == nil {
			s.invalid = append(s.invalid, Location{Path: guard.ScrubSecretsAndPII(f.Path)})
			continue
		}
		s.inspect(pw, f.ActionLocks)
	}
	return s.finish(true)
}

// Workflow reuses the existing parsed YAML. Absences across a repository cannot be inferred here.
func Workflow(pw *astutil.ParsedWorkflow, repo domain.Repository) Result {
	s := newScan(repo)
	s.inspect(pw, nil)
	return s.finish(false)
}

func (s *scan) inspect(pw *astutil.ParsedWorkflow, locks map[string]string) {
	s.inspected++
	file := guard.ScrubSecretsAndPII(pw.Path)
	wf := pw.Workflow
	level := astutil.PermissionLevel(wf.Permissions)
	if level == "write-all" || level == "scoped-write" {
		s.broadPermissions = append(s.broadPermissions, Location{Path: file, Line: wf.Permissions.Pos.Line})
	}
	for _, h := range astutil.ScanSecurityFindings(pw) {
		loc := Location{Path: file, Job: guard.ScrubSecretsAndPII(h.JobID), Line: h.Line}
		switch h.Rule {
		case "SEC_TEMPLATE_INJECTION":
			s.injection = append(s.injection, loc)
		case "SEC_PRT_UNTRUSTED_CHECKOUT":
			s.privileged = append(s.privileged, loc)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		job := wf.Jobs[id]
		if job == nil {
			continue
		}
		loc := Location{Path: file, Job: guard.ScrubSecretsAndPII(id), Line: job.Pos.Line}
		perms := job.Permissions
		if perms == nil {
			perms = wf.Permissions
		}
		if perms == nil {
			s.missingPermissions = append(s.missingPermissions, loc)
		}
		if astutil.PermissionLevel(job.Permissions) == "write-all" {
			s.broadPermissions = append(s.broadPermissions, loc)
		}
		if call := job.WorkflowCall; call != nil && call.Uses != nil {
			s.delegated = true
			if call.Uses.Pos != nil {
				loc.Line = call.Uses.Pos.Line
			}
			s.recordRef(call.Uses.Value, loc, true, call.InheritSecrets, "")
			continue
		}
		publish, attest, ready := false, false, false
		for i, step := range job.Steps {
			if step == nil {
				continue
			}
			at := loc
			if step.Pos != nil {
				at.Line = step.Pos.Line
			}
			if a, ok := step.Exec.(*actionlint.ExecAction); ok && a.Uses != nil {
				uses := a.Uses.Value
				name, ref, _ := strings.Cut(strings.ToLower(uses), "@")
				s.recordRef(uses, at, false, false, locks[uses])
				s.action(name, ref, a, at)
				switch name {
				case "actions/attest", "actions/attest-build-provenance":
					if a.Inputs["sbom-path"] == nil && a.Inputs["predicate-type"] == nil {
						attest = true
						ready = ready || (writes(perms, "id-token") && writes(perms, "attestations"))
					}
				case "softprops/action-gh-release", "ncipollo/release-action", "pypa/gh-action-pypi-publish":
					publish = true
				case "goreleaser/goreleaser-action":
					args := astutil.ActionInput(a, "args")
					publish = publish || ((args == "release" || strings.HasPrefix(args, "release ")) && !strings.Contains(args, "--snapshot") && !strings.Contains(args, "--skip"))
				case "docker/build-push-action":
					publish = publish || astutil.ActionInput(a, "push") == "true"
				}
			}
			for _, cmd := range pw.JobShellCommands[id][i] {
				if s.command(cmd, at) {
					publish = true
				}
			}
		}
		if publish {
			s.stacks["Releases"] = true
			s.releases = append(s.releases, loc)
			if job.Environment == nil {
				s.noEnv = append(s.noEnv, loc)
			}
			if !attest {
				s.noAttest = append(s.noAttest, loc)
			} else if !ready {
				s.incompleteAttest = append(s.incompleteAttest, loc)
			}
		}
	}
}

func writes(p *actionlint.Permissions, scope string) bool {
	if p == nil {
		return false
	}
	v := p.Scopes[scope]
	return astutil.PermissionLevel(p) == "write-all" || (v != nil && v.Value != nil && v.Value.Value == "write")
}

func (s *scan) add(c Check, locations []Location) {
	c.Count = len(locations)
	c.Locations = locations[:min(5, len(locations))]
	s.Checks = append(s.Checks, c)
}

func (s *scan) finish(wholeRepo bool) Result {
	for _, name := range []string{"Go", "Node.js", "Python", "Rust", "Docker", "Releases"} {
		if s.stacks[name] {
			s.Stacks = append(s.Stacks, name)
		}
	}
	if len(s.invalid) > 0 {
		s.add(Check{ID: "workflow_coverage", Category: "quality", Standard: "Workflow syntax", Status: "warn", Title: "Review skipped workflows", Detail: "TrimCI could not parse all workflow files. Other results cover only parsed files.", Verify: "Check the workflow syntax and rerun the scan."}, s.invalid)
	}
	if s.inspected == 0 {
		return s.Result
	}
	if len(s.privileged) > 0 {
		s.add(Check{ID: "privileged_checkout", Category: "security", Standard: "GitHub Actions", Status: "warn", Title: "Separate PR code from privileged automation", Detail: "A pull_request_target checkout requests the PR head. Running that code can expose base repository access.", Verify: "Run PR code under pull_request with read-only access. Keep privileged jobs on trusted code and confirm fork PR tests still report."}, s.privileged)
	}
	if len(s.injection) > 0 {
		s.add(Check{ID: "script_injection_guard", Category: "security", Standard: "zizmor", Status: "warn", Title: "Keep untrusted text out of shell source", Detail: "A run step inserts event data directly into a script. Pass it through a step environment variable instead.", Verify: "Adapt this Bash example to the actual input. Confirm a title containing quotes is printed literally.", YAMLSnippet: "env:\n  PR_TITLE: ${{ github.event.pull_request.title }}\nrun: printf '%s\\n' \"$PR_TITLE\""}, s.injection)
	}
	if len(s.inherited) > 0 {
		s.add(Check{ID: "inherited_secrets", Category: "security", Standard: "GitHub Actions", Status: "warn", Title: "Limit secrets passed to reusable workflows", Detail: "A remote workflow call uses secrets: inherit. The called workflow can access all secrets available to that caller.", Verify: "Review the called revision and pass only the named secrets it needs. Test the call with the smaller set."}, s.inherited)
	}
	const token = "least_privilege_permissions"
	if len(s.broadPermissions)+len(s.missingPermissions) > 0 {
		status, title := "missing", "Set explicit token permissions"
		detail := "One or more jobs rely on repository or organization defaults."
		if len(s.broadPermissions) > 0 {
			status, title = "warn", "Narrow broad token permissions"
			detail = "Workflow-level writes or job-level write-all grant broad access."
			if len(s.missingPermissions) > 0 {
				detail += " Other jobs inherit defaults."
			}
		}
		s.add(Check{ID: token, Category: "security", Standard: "OpenSSF Scorecard", Title: title, Status: status, Detail: detail, Verify: "Start with read access. Grant writes only to jobs that need them and test checkout, publishing and status updates.", YAMLSnippet: "permissions:\n  contents: read"}, append(s.broadPermissions, s.missingPermissions...))
	} else if len(s.invalid) == 0 {
		s.add(Check{ID: token, Category: "security", Standard: "OpenSSF Scorecard", Title: "Explicit token permissions", Status: "pass", Detail: "Parsed jobs declare or inherit explicit permissions. Review individual job writes separately."}, nil)
	}
	if len(s.persisted) > 0 {
		s.add(Check{ID: "checkout_persist_credentials", Category: "security", Standard: "zizmor", Title: "Review checkout credentials", Status: "missing", Detail: "Checkout does not explicitly disable credential persistence. Later steps may be able to authenticate with Git.", Verify: "Merge this input into the existing checkout step if later Git operations need no credentials. Test pushes and private submodules.", YAMLSnippet: "with:\n  persist-credentials: false"}, s.persisted)
	} else if len(s.checkouts) > 0 && len(s.invalid) == 0 {
		s.add(Check{ID: "checkout_persist_credentials", Category: "security", Standard: "zizmor", Title: "Checkout persistence disabled", Status: "pass", Detail: "Each detected checkout explicitly disables credential persistence."}, s.checkouts)
	}
	if len(s.unpinned) > 0 {
		status := "missing"
		if s.branchRef {
			status = "warn"
		}
		s.add(Check{ID: "sha_pinned_actions", Category: "security", Standard: "GitHub Actions", Title: "Check action and workflow pins", Status: status, Detail: "TrimCI found remote references without a visible SHA or matching action lock. A moving ref can change what runs.", Verify: "Check actions.lock coverage or verify a 40-character SHA upstream. Reusable workflow calls need a direct SHA. Enable Dependabot updates for github-actions."}, s.unpinned)
	} else if len(s.References) > 0 && len(s.invalid) == 0 {
		s.add(Check{ID: "sha_pinned_actions", Category: "security", Standard: "GitHub Actions", Title: "Dependency pins found", Status: "pass", Detail: "Direct references use full commit SHAs or matching action lock entries. Upstream ownership was not verified."}, nil)
	}
	if len(s.releases) > 0 {
		s.releaseChecks()
	}
	s.qualityChecks(wholeRepo && !s.delegated && len(s.invalid) == 0)
	rank := map[string]int{"warn": 0, "missing": 1, "review": 2, "pass": 3}
	slices.SortStableFunc(s.Checks, func(a, b Check) int { return rank[a.Status] - rank[b.Status] })
	return s.Result
}

func (s *scan) releaseChecks() {
	env := Check{ID: "release_environment", Category: "release", Standard: "GitHub Environments", Status: "review", Title: "Verify release approval rules", Detail: "Publishing jobs name an environment. Required reviewers and deployment rules live in GitHub settings.", Verify: "Confirm the intended reviewers and branch or tag restrictions in Settings → Environments. Check that a test deployment waits for approval."}
	if len(s.noEnv) > 0 {
		env.Status = "missing"
		env.Title = "Review the publishing gate"
		env.Detail = "A publishing job has no environment reference. If approval is required, attach a configured environment to that job."
		s.add(env, s.noEnv)
	} else {
		s.add(env, s.releases)
	}
	att := Check{ID: "release_attestations", Category: "release", Standard: "Build provenance", Status: "pass", Title: "Provenance step configured", Detail: "Publishing jobs reference GitHub attestations with the two write scopes. Verify the released artifact separately."}
	switch {
	case len(s.noAttest)+len(s.incompleteAttest) > 0:
		att.Status = "review"
		att.Title = "Verify provenance for published artifacts"
		att.Detail = "TrimCI could not confirm a GitHub provenance step and its token permissions in each publishing job. Check separate build jobs and external signers first."
		att.Verify = "If needed, use actions/attest after the build with id-token and attestations write access. Verify a downloaded artifact with gh attestation verify against this repository."
		if s.repo.IsPrivate {
			att.Verify += " Check GitHub Enterprise Cloud availability for private repositories."
		}
		s.add(att, append(s.noAttest, s.incompleteAttest...))
	default:
		s.add(att, s.releases)
	}
}
