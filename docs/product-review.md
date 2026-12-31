# TrimCI product review

## Decision

**6.5/10 for the original product, 7.5/10 with this revision.** This is an engineering assessment of the code and test fixtures. Customer retention, willingness to pay and production accuracy remain unmeasured.

I would pilot TrimCI with a team maintaining several Actions repositories. Its strongest feature is the ability to connect a workflow change to a real job, explain why it matters, show a diff, then check whether the result improved. A small team with one low-volume public repository gets less recurring value unless the review prevents a reliability or security mistake.

| Area, each worth two points | Original | Revised | Basis |
| --- | ---: | ---: | --- |
| Actionable changes | 1.5 | 1.5 | Checked diffs and local review are useful. Some advice still requires manual editing. |
| Evidence and accuracy | 1.0 | 1.5 | Static signals now have narrower claims, explicit scope and separate remedies. Scripts and GitHub settings still limit coverage. |
| Cost and speed | 1.5 | 1.5 | Run samples and post-merge comparisons support decisions. Cost projections can overlap and actual bills depend on allowances. |
| Workflow safety | 1.5 | 1.5 | Bounded tools, redaction, validation and workspace access checks help. Real-world model accuracy needs evaluation. |
| Value across teams | 1.0 | 1.5 | Shared dependencies, direct callers and repeated issues now augment workspace totals. Nested calls and ownership are next. |
| **Total** | **6.5** | **7.5** | |

## What the sample shows

Run `./bin/trimci audit-dir ./testdata/corpus/bloated-monorepo --json` after `make build`. The bundled fixture yielded **eight patch candidates and five checks to review**. Its lint command was detected. It contains no execution history.

- The two job timeouts, concurrency cancellation, push duplication, dependency cache, Docker cache, retention and runner change are separate proposals. Review each diff against the original workflow. Applying multiple edits can change their combined effect.
- The five review items concern token permissions, checkout credentials, dependency pins, security scanning and tests. A missing test signal means a recognized command was absent from the parsed workflows. A wrapper or external CI service could still run tests.
- For this fixture I would check runner compatibility and required status checks first. Then compare two installs using the same lockfile. Report the time difference and sample count. Do not put a dollar figure on a static paste.

## What to look for and what to say

These are TrimCI checks informed by external guidance. TrimCI does not execute Scorecard or zizmor, certify SLSA compliance, or validate all GitHub settings. Exact assistant instructions live in [prompts](../prompts/README.md). Local titles and verification steps live in [validation.go](../internal/validation/validation.go) and [quality.go](../internal/validation/quality.go).

| Product wording | Evidence and decision | Guidance |
| --- | --- | --- |
| **Narrow broad token permissions** | Flag workflow-wide writes and job-level `write-all`. Distinguish unspecified defaults. Explicit job writes may be needed. Check each capability before reducing it. | [OpenSSF token permissions](https://github.com/ossf/scorecard/blob/main/docs/checks.md#token-permissions) |
| **Review checkout credentials** | Check the actual checkout input. Disable persistence when later Git operations can work without the token. The credential storage location varies by checkout version. | [checkout](https://github.com/actions/checkout), [zizmor audits](https://docs.zizmor.sh/audits/#artipacked) |
| **Keep untrusted text out of shell source** | Flag selected event expressions in `run`. Move the value to a step environment variable and quote its use for the actual shell. | [GitHub secure use](https://docs.github.com/en/actions/reference/security/secure-use) |
| **Separate PR code from privileged automation** | Flag checkout of a PR head in `pull_request_target`. Keep privileged automation on trusted code and test fork contributions with limited permissions. | [GitHub trigger guidance](https://docs.github.com/en/actions/reference/security/securely-using-pull_request_target) |
| **Check action and workflow pins** | Match each remote action to a full SHA or its own workflow’s lock entry. For a reusable workflow, check the call itself. Verify commit ownership and keep GitHub Actions dependencies updated. | [Workflow dependency lockfiles](https://docs.github.com/en/actions/concepts/security/workflow-dependency-lockfiles), [Dependabot](https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/secure-your-dependencies/auto-update-actions) |
| **Limit secrets passed to reusable workflows** | Highlight remote calls using `secrets: inherit`. Inspect the called revision and pass only required secrets. A call alone cannot establish that any secret leaked. | [Reuse workflows](https://docs.github.com/en/actions/how-tos/reuse-automations/reuse-workflows) |
| **Verify release approval rules** | Look for an environment on the publishing job. Confirm required reviewers, bypass and branch restrictions in settings. | [GitHub environments](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments) |
| **Verify provenance for published artifacts** | Look for a GitHub provenance action and token permissions on the publishing job. A separate build job or external signer needs manual review. Installing Cosign alone provides no artifact evidence. Check the actual distributed artifact. | [Artifact attestations](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations), [SLSA build requirements](https://slsa.dev/spec/v1.2/build-requirements) |
| **Use npm ci for locked installs** | For a project install, confirm a lockfile in the working directory and matching install flags. Skip global tool installs and explicit package additions. A pasted workflow alone cannot prove the lockfile exists. | [npm ci](https://docs.npmjs.com/cli/v11/commands/npm-ci/) |
| **Consider a Go race test** | Check parsed `go test` invocations and flags. Consider a separate supported runner with cgo enabled. Measure runtime and memory overhead. Verify that `govulncheck` is installed before using it. | [Go race detector](https://go.dev/doc/articles/race_detector), [Go vulnerability management](https://go.dev/doc/security/vuln/) |
| **Cache configuration found** | An enabled cache is only a signal. Compare cold and warm runs and check key invalidation. Respect explicit opt-outs. Go setup v4 enabled caching by default. Current Node setup can enable npm caching from package metadata. | [setup-go v4 release](https://github.com/actions/setup-go/releases/tag/v4.0.0), [setup-node](https://github.com/actions/setup-node) |

## Cost and speed decisions

- Preserve required checks. Skipping a whole workflow with path filters can leave a required check pending. Test a documentation-only PR, a code change and the merge queue where applicable. [Workflow syntax](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax)
- Measure superseded PR runs before estimating cancellation savings. Keep deploy and release work outside cancellation groups. [Concurrency controls](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency)
- Keep runner minutes, elapsed PR time and actual spend separate. Public standard runner compute is free. Larger runners and private allowances change the calculation. Compare like-for-like samples and reconcile against usage data. [GitHub Actions billing](https://docs.github.com/en/billing/concepts/product-billing/github-actions)
- Before sharding, measure the slowest required path and job setup overhead. More parallel work may cut wall time while increasing runner minutes. [GitHub Engineering case study](https://github.blog/engineering/infrastructure/making-github-ci-workflow-3x-faster/)

## Across repositories

The overview compares enabled repositories in the active workspace and excludes repositories currently scanning. This adds no model calls or credits. The panel appears only when it has a comparison to show.

**Dependencies** groups direct remote `uses` references by owner, repository and subpath across at least two repos. It shows reusable workflows, unconfirmed pins and different references. For example, two repositories can both declare `@v4` yet lock different commits. Review their inputs and runner compatibility before aligning them. A ref difference is a reason to investigate. It does not prove an outdated or unsafe dependency.

**Repeated issues** groups warning-level checks and open patches by rule and counts each affected repository once. Start with a common cause in a shared workflow, if one exists. Re-run each caller after a central change. Avoid multiplying estimated savings by the number of callers.

**Coverage limits** include the first 50 dependency groups and up to 50 calls per group. Each individual check shows up to five locations. The scanner recognizes matching entries from `.github/workflows/actions.lock` version `v0.0.3` up to 1 MiB. A missing, unreadable or newer lockfile leaves coverage unconfirmed. It does not fetch dependency code, verify upstream commits, follow nested calls or inspect transitive actions. Source links point to the current default branch on GitHub.com, which may have changed since sync. Previously stored repos gain lock metadata on their next full sync.

## Highest-value next work

1. **Show one decision per pull request.** Rank newly introduced risks first, then changes supported by history. Show exact location, baseline, estimate, confidence, verification and rollback. Track accepted, rejected and reverted recommendations by rule. Review false positives on diverse real workflows before expanding automation.
2. **Trace shared workflows to observed runs.** Resolve nested callers only at their referenced revisions and within authorized scope. Add ownership, cycle detection and inaccessible states. For eligible enterprise installations, compare the static inventory with [GitHub’s reusable workflow audit events](https://docs.github.com/en/enterprise-cloud@latest/actions/how-tos/reuse-automations/reuse-workflows#monitoring-which-workflows-are-being-used). Never assume the default branch matches an older pinned revision.
3. **Prove the benefit after merge.** Match comparable job, event, runner, matrix and cache conditions. Show sample sizes, median and p95 elapsed time, failure rate, runner minutes and any billable change. Mark insufficient evidence and overlapping estimates explicitly. Track regressions alongside savings.
4. **Make review worth repeating.** Start each return visit with new regressions, resolved findings and verification still due. Measure time to first useful fix and the fraction of suggested fixes that survive follow-up runs. Test pricing against those outcomes with pilot teams.
