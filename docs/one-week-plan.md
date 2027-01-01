# TrimCI · One-week implementation plan

> **Historical schedule.** The [production LLD](research/lld/production/README.md) supersedes this plan. See the [full backlog and release criteria](research/lld/production/release.md).

**Goal** · A developer can open a repository, see which steps consumed the most runner time, inspect two overlapping pull-request runs and review a specific YAML change. They can tell which numbers came from GitHub and which came from a simulation.

**Scope** · One engineer, five build days and two days for validation and fixes within seven calendar days. Local, read-only pilot using existing data. This is the execution plan for the next week of work. The [longer roadmap](implementation-plan.md) still covers the cost guardrail, npm benchmarking, measured outcomes and shared workflows.

## What the user will see

Illustrative data for a workflow called `CI` on standard hosted Linux.

> **Where time went**
>
> `test → npm ci` took a median 42 seconds over 12 matching runs. The step used 8 minutes 24 seconds in total, 35% of the sampled job time.
>
> **Review overlapping PR runs**
>
> On PR #73, a new revision arrived two minutes into a ten-minute job. The older job kept running for eight minutes. Immediate cancellation could have avoided up to eight rounded runner minutes in this example. Actual cancellation takes time.
>
> **View both runs** · **Preview YAML change** · **How to verify**

These are independent observations. A slow install does not establish a cache problem. An overlap does not establish that cancelling the older run would have made the newer one finish earlier. If there are no eligible overlaps, keep the profiler and show the sample coverage.

## Why this slice first

- [gha-doctor](https://github.com/linnea-bakshi/gha-doctor) compares an individual run's step timings with historical medians. [ci-snitch](https://github.com/vertti/ci-snitch) ranks steps by time and their share of a job. Borrow the drill-down from a ranked step to the individual executions.
- [Blacksmith](https://docs.blacksmith.sh/blacksmith-runners/ci-optimizations) uses recent job history to propose reviewable optimizations, including reducing redundant CI. Start with one change the user can verify against recorded timestamps.
- [GitHub's jobs API](https://docs.github.com/en/rest/actions/workflow-jobs) supplies job and step timings by attempt. TrimCI [already collects them](../internal/ghapp/gateway.go) and [stores step data](../internal/store/postgres.go). The first release needs no new agent, runner integration, AI call or model prompt.
- The [existing replay](../internal/pricing/pricing.go) and [suggested patch](../internal/patcher/patcher.go) disagree about eligible events. Fixing this improves the accuracy of a real recommendation immediately.

**Baseline reproduced locally** · A temporary Go test called `SimulateConcurrencyCancellation` with separate synthetic pairs of ten-minute runs starting two minutes apart. In each case the first run had a single ten-minute job. The function counted one superseded run for each of `push` on a feature branch, `workflow_dispatch` and `pull_request`. With 14 observation days it projected 17 monthly minutes in each case. The proposed patch enables in-progress cancellation only for PR events. This test exercised the pricing function in isolation using synthetic data.

## Seven-day execution order

| Day | Work | Deliverable and pass condition |
| --- | --- | --- |
| 1 | Make the reproduction a regression test in [pricing tests](../internal/pricing/pricing_test.go). Trace [workflow filtering](../internal/ghapp/orchestrator.go), [rule selection](../internal/analyzer/rules_wave1.go) and the generated diff. Correct event and attempt matching. | Two feature pushes and two manual runs contribute zero. The PR pair contributes one overlap. Mixed-trigger and rerun fixtures cannot inflate it. |
| 2 | Extend replay with old/new run IDs, PR number, timestamps, affected jobs and raw seconds. Compute rounded minutes per job and explain exclusions. Test existing concurrency groups and generated YAML against [GitHub concurrency behavior](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency). | The ten-minute example gives 480 seconds of observed overlap and an eight-minute simulated ceiling. A shorter overlap that crosses no rounding boundary still appears with zero rounded minutes. |
| 3 | Build a read-only step profiler in [investigation](../internal/investigation/investigation.go). Add comparable samples, medians, accumulated seconds, share of job time and run links. | A known set of 12 runs gives the exact expected results. Skipped steps, reruns, unknown timestamps and ambiguous jobs do not distort the median. |
| 4 | Add optional data to the authorized [investigation response](../internal/web/investigation_api.go) and [finding evidence](../internal/domain/models.go). Keep the model input unchanged. Check memory and PostgreSQL reads. | Older records render without new fields. A different workspace cannot read sample IDs or aggregates. The read path makes no GitHub writes, model calls or credit charges. |
| 5 | Add **Where time went** to the [investigation page](../web/app/%28app%29/repos/%5Bowner%5D/%5Brepo%5D/investigate/page.tsx). Add **Why cancel this run?** to [finding details](../web/app/%28app%29/repos/%5Bowner%5D/%5Brepo%5D/issues/%5Bid%5D/page.tsx). Reuse the checked diff and existing run links. | A maintainer can identify the highest time consumer, inspect both runs and preview the proposed edit. A repository with no usable history gets a clear explanation. |
| 6 | Validate using recorded fixtures and any already-authorized local repository history. Reconcile ten sample rows and every displayed replay pair against source timestamps. Test desktop and mobile, missing data, read-only mode, public runners and a revoked repository. | All checked numbers reconcile. Record which checks used fixtures. If live history is unavailable, label the result fixture-validated. |
| 7 | Fix discrepancies, rerun the release checks below and record a walkthrough with the exact fixtures and commands. | Provide a reviewable local build, tests and a short report of matches, exclusions and remaining limitations. Keep any failing part disabled. |

## Calculation and safety rules

### Step profile

1. Use the existing authorized repository history for the most recent 14 days. The [initial audit](../internal/ghapp/orchestrator.go) requests 35 recent runs across the repository, so show actual sample counts and dates. Do not promise full coverage.
2. Join by repository, workflow, run ID and attempt. Keep successful first attempts from non-fork runs. Group by event, runner class, unique job identity, step number and name. Split changed step sequences. Skip unresolved matrices and duplicate job names. State that a matching label can still hide changed script contents.
3. Rank by summed observed seconds. Compute share as `sum(step seconds) / sum(job seconds for the same executions)`. Display a median at five valid samples, a pilot display rule. Below five show individual measurements and a small-sample label. Show the top five steps with up to five source links each. Keep failed steps in the existing failure view.
4. Suppress raw command text and sensitive identifiers in step labels using existing scrubbing. Use a step number when a safe name is unavailable. A step's duration alone cannot establish a billable cost or developer wait time.

### PR replay and recommended edit

- Pair only ordered first attempts for the same repository, workflow and identified PR, with distinct run IDs and distinct known revisions. Use `pull_request` only. Exclude forks, absent PR identity, retries, ambiguous ordering and already cancelled older runs. Count each older job once. Never fall back to branch name.
- For each older job, compute the time after the newer run was created. Model immediate cancellation by shortening the older job to the time it had already run, bounded between zero and its full duration. For each job subtract the rounded shortened duration from the rounded original duration. Sum these differences across jobs. [GitHub rounds each job separately](https://docs.github.com/en/billing/reference/actions-runner-pricing).
- Treat the newer creation time as an optimistic cutoff. [GitHub cancellation](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation) can take time and cleanup jobs can continue. Distinguish raw overlap from simulated avoidance. Exclude uncertain cleanup work from the estimate. Never add replay totals to duplicate-trigger savings.
- Start with sample totals. Suppress unsupported monthly or dollar projections for this rule across the card, summary and ranking. Keep read-only observations available separately from automatic PR eligibility. Preserve existing noise floors and opt-in settings. [Public standard runners are free](https://docs.github.com/en/billing/concepts/product-billing/github-actions), while unknown rates stay unknown.
- Offer a checked diff only for simple, stateless PR test workflows. Existing or ambiguous concurrency policies, deployment, publishing, cleanup-sensitive jobs and mixed triggers get manual review. Verify group isolation across workflows. Guard against GitHub replacing a pending non-PR run even when in-progress cancellation is conditional. Keep the pilot read-only.
- The verification note should ask the maintainer to confirm on a subsequent PR update that the older run stops, the current run finishes, and required checks report on the latest revision. Post-merge impact remains unverified until comparable history exists.

## Release checklist

- Run `go test -count=1 ./internal/pricing ./internal/analyzer ./internal/patcher ./internal/investigation ./internal/web`. The existing five suites passed before implementation. Add tests for the new behavior first.
- Run `make test`, `make vet`, `npm --prefix web run lint` and `make web-build`. Exercise the browser with fixtures and record PostgreSQL test availability separately.
- Verify the 12-run fixture using 12 installs of 42 seconds in 12 jobs of 120 seconds. The expected total is 504 seconds and the share is 35%. For a 119-second job superseded after 90 seconds, the final 29 seconds overlap but both billed durations round to two minutes.
- No fabricated time or price figures, duplicated jobs, unauthorized evidence, changes to credit policy or writes to customer repositories. Disable the new UI independently if needed. Retain the replay correctness fix.

**If the week gets tight** · Preserve the replay correction, paired evidence, tested diff and a simple top-five step table. Drop extra visualizations first. Defer cache effectiveness, script traversal, general simulation, cross-repository rollouts and automatic benchmarking. [setup-node can already enable caching](https://github.com/actions/setup-node) and [cache matches can be partial](https://github.com/actions/cache), so the next cache study needs attributable restore, install and save measurements.

## Fixture validation walkthrough

Run from the repository root. The focused tests cover existing concurrency policies and cleanup-sensitive history, stale finding reconciliation, unknown runner rates, replay and the step profiler. In `TestRunEvidenceWalkthrough`, inspect the `/api/v1/dashboard` fixture response and compare its five latest pairs with their source run timestamps. Its replay total covers all six pairs.

```sh
export PATH="$HOME/go/bin:$PATH"
go test -count=1 ./internal/analyzer ./internal/patcher ./internal/pricing ./internal/investigation ./internal/ghapp ./internal/store ./internal/web
```

For PostgreSQL coverage, point `TEST_DATABASE_URL` at a disposable database and run the conditional tests. They skip when the variable is absent.

```sh
export TEST_DATABASE_URL='<disposable PostgreSQL connection string>'
go test -count=1 ./internal/store -run 'TestWorkflowSnapshotPostgres|TestPostgresJobReadRefreshesLegacyRates'
go test -count=1 ./internal/web -run 'TestInvestigationPostgresPersistence'
```

The synthetic simple test workflow fixture gives 480 seconds of overlap and eight simulated rounded minutes. The rounding fixture gives 29 seconds of overlap and zero rounded minutes. Twelve 42-second installs total 504 seconds, or 35% of 1,440 job seconds. The API walkthrough and Chromium checks at 1440 and 390 pixels used fixtures. The browser checks covered simple, manual-only and older unverified replay, known, unknown and mixed costs, empty and legacy API responses, revoked access, and both disabled and default UI builds. The read-only viewer was exercised with zero credits and no writes.

Older saved results need a fresh scan. Unsafe or unverified evidence and incomplete job history require manual review. Unknown runner rates remain unknown. Live customer data and realized savings remain unverified.

On 1 January 2027, the original four regression cases, `make test` with race detection, four setup tests, `make vet`, `make build`, web lint and the production web build passed with disposable PostgreSQL. The pilot is fixture-validated.

```sh
make test
make vet
make build
npm --prefix web run lint
make web-build
```

Set `NEXT_PUBLIC_TRIMCI_RUN_EVIDENCE=0` at build time to hide the run evidence UI. Rebuild without it to restore the default.
