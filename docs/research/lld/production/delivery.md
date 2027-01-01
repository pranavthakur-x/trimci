# 5 · Experiments, GitHub effects and outcomes

[Production LLD](README.md) · [Evidence](analysis.md) · [Investigator](ai.md) · [Release](release.md)

## Three distinct records

A **decision** identifies a target, alternative explanation and the next measurement. An **experiment** specifies the exact intervention, who may authorize it, how to evaluate it and when to stop. An **effect** is one externally observable operation with an independent delivery receipt. A deterministic decision can enter the same process as a validated AI decision. Neither confers permission.

```text
protocol → compiled → awaiting_approval → authorized → collecting → evaluating
                     ↘ blocked / expired        ↘ stopped / reconciliation_required
evaluating → improved | regressed | inconclusive | unsafe
improved → review_requested → merged (observed) → monitoring → confirmed | regressed | inconclusive
any open proposal → withdrawn (local) or closed (observed)
```

Preserve separate PR state. Humans can close, edit or merge a draft at any time. Observe the actual event even when the experiment has no verdict. An unverified merge records `merged_unverified` and starts observation without an improvement claim. Any unapproved head change invalidates the prior experiment. A reversal is a new reviewed change linked to the original, preserving history.

### Plan record and preconditions

A plan revision stores root binding and all contributing grant epochs, report/decision IDs, exact repository and base branch, base commit, tested tree, expected preimage blobs, operation and compiler versions, canonical diff digest, affected contract digest, policy and rule decision versions, required owners, planned remote steps and expected postconditions. Include workload and harness revisions, random assignment seed, metric/unit, minimum material gain, secondary limits, expected negative controls, fixed sample size, deadline, maximum extra jobs/runs, gross CI and provider caps, rollback preimage and owner.

Compute the approval digest over the canonical ordered fields with explicit schema version, normalized timestamps and integer units. Changing any authorized input produces a new revision. Display the full diff and limits. Never use a title or checkbox alone as authorization.

| Protocol | Admitted measurement or operation | Stop conditions beyond the common safety checks |
|---|---|---|
| `time_subcommands` | On an owner-provided matched fixture, time previously identified commands separately. Compare a typed instrumentation candidate only when shell and exit handling can be preserved. | Threshold, final status, working directory, stdout contract, summary, uploaded report or failure signal changes |
| `trace_dispatch` | Observe ready, queued, approval, start, dispatch and runner assignment times | Missing assignment or incomparable capacity keeps cause unknown |
| `compare_cache` | Compare warm and cold installs against a pinned, scoped cache configuration. Record key, hit, restore, save, install and eviction behavior. | Secret path, fork cache trust, built-in duplication, changed install semantics, unknown effective quota or increased total cost beyond cap |
| `compare_overlap` | Replay real superseding PR updates and observe actual cancellation under a separately reviewed configuration | Any privileged, publishing, deployment, cross-PR, required or cleanup behavior at risk. Preserve the [current patcher refusal](../../../../internal/patcher/patcher.go) for automated cancellation. |
| `compare_shards` | Use a maintained benchmark harness with a fixed test multiset and runner pool. Compare last shard and total demand. | Changed tests, isolation, services, variants or capacity contamination. No automatic test selection. |
| `trace_runtime_input` | Record effective checked-out revision at a known shared invocation. Compare a pinned consumer version in isolation. | Unknown renderer, call path, owner, input, publishing contract or visible consumer obligation |
| `compare_retention` | Compare artifact lifetimes, download demand and net storage over a full expiry cycle with owner-approved retention | Any compliance, recovery, downstream download or release conflict |

The shipped catalog includes read-only protocols for every row. The initial production compiler supports explicit, proven instrumentation, cache configuration and pinned consumer update operations. Extend the typed [patcher](../../../../internal/patcher/) with separate operations and tests. Other protocols use manual plans or a pre-approved measurement harness unless separately certified. Unknown script transformations, timeout reductions, shallow checkout, job deletion, check suppression, runner swaps and release changes cannot silently inherit a nearby rule's approval. Existing previews can remain visible with the reason a managed draft is blocked.

## Policy and compiler

Add `internal/policy`, `internal/experiment` and `internal/effects`. Separate `ReadGateway` and `EffectGateway`. The latter is injected only into the effect worker. Adapt [benchmark](../../../../internal/benchmark/) to emit proposals and observations. No state transition directly calls GitHub.

1. Resolve current grants and GitHub capability for the principal and installation. Public, revoked, unselected, archived, suspended or read-only repositories cannot send. Use the least permissions for a given operation. Examples include Contents and Workflows write for workflow edits, Pull requests write for draft creation and Actions write for dispatch. Missing admin-level policy visibility blocks affected changes.
2. Require a persisted, unexpired, version-matching `PASS` for the detector and compiler operation. Save the complete signed scorecard digest, sample provenance, reviewer and expiry. Reuse [frozen criteria](../../../../internal/fieldtrial/types.go) and [score validation](../../../../internal/fieldtrial/score.go). Minimum 45 applicable-correct of 50 reviewed and 16 detected of 20 known, zero unsafe findings and zero unexpected negative-control edits. Missing, disabled, advisory, conflicting or stale decisions permit at most local explanation. New operations need their own evidence.
3. Parse the exact base, resolve a unique typed target and compare the expected blob. Compile from allowlisted parameters. Preserve comments and formatting outside the edit. Reparse and run actionlint, equivalent security diagnostics and analyzer comparisons on both sides. Reject ambiguous anchors, expression expansion, generated matrix changes, unknown shells, unaccounted command changes and unrelated modifications.
4. Compare triggers, path and branch matching, merge groups, job IDs and display names, app-bound checks, matrix variants, skip conditions, failure propagation, `always()` cleanup, permissions, tokens, secrets, outputs, artifacts, environment gates, services, cache scope, publish and deploy boundaries. Preserve the complete baseline contract except the explicitly named intervention. Any unresolved behavior on the affected path blocks an automated edit.
5. Compute the maximum work authorized including push-triggered workflows on **branch creation**, commit, PR creation, retries, control failures, priming and downstream fan-out. Obtain an independent cap from bounded fan-out, maximum durations and known rates. Reserve it transactionally. Unknown upper bound or missing telemetry blocks paid dispatch. A local cap cannot stop unrelated GitHub activity or already-running jobs. Use customer-side limits where a hard external ceiling is required.
6. Collect explicit approvals from active admins with matching GitHub rights and confirmed owners. Each approval binds the exact principal, operation, scope, plan digest, expiry and limits. Proposed maximum 24 hours to initiate each approved action. Long experiments require renewed authority for subsequent sends without changing the frozen analysis. Check at plan, enqueue and just before **every** send, including retries. Revoke unused authority on cancellation or policy change.

### Close every existing bypass

| Current path | Production behavior |
|---|---|
| [Sync and audit](../../../../internal/ghapp/orchestrator.go) automatic PRs, control-center issue and cache deletion | Produce typed intents. Scheduled reversible communications require an explicit scoped policy. Disable automatic repository mutation absent exact approval. Destructive cache deletion requires its own specific authorization. |
| Issue/PR checkboxes, [dashboard actions](../../../../internal/web/dashboard.go), manual and retry handlers | Treat these as requests for review. Recheck actor and operation. A checkbox edit, bot event or old v1 client cannot mint an approval. |
| Benchmark completion, warm rerun, body update, draft promotion and close | Each step gets a distinct approved transition and receipt. Read-back is required even when a prior step succeeded. No automatic promotion, closure or merge from one passing build. |
| [PR advisory comments](../../../../internal/ghapp/lifecycle.go), issue edits and outbound digests | Bind destination, authorized template and spend. Deduplicate by destination and event revision. Re-filter audience at dispatch. No private cross-repo details on public surfaces. |
| [Worker registration](../../../../cmd/trimci-server/main.go), repairs and operator replay | All paths use identical gates and a shared ledger. Restrict write credentials so a legacy handler cannot bypass these checks. Enforce import and adapter boundaries in CI. |

## Remote delivery

The existing [OpenSignedDraftPR](../../../../internal/ghapp/gateway.go) resolves current HEAD, creates a ref, commits, then creates a PR in one call. Split that method. Use `intent_id` independent of revised approvals and a unique semantic key per logical step. Reserve one active slot per host, physical repository and operation family across plan IDs, base SHAs, workspace transfers and grant epochs. Keep an open-draft guard until closure/merge is independently observed. Suppress a second send while a prior intent is unresolved.

```text
pending → claimed(epoch) → sending → observed(remote identity and digest)
    ↘ blocked / expired        ↘ unknown → reconciled | operator_hold
expired claimed → eligible for a new claim with incremented epoch
expired sending → unknown → read-only reconciliation
```

Before send, conditionally commit `sending`, request digest, epoch and preconditions in the same transaction as the reservation check. If that commit is uncertain, read it back. A new owner never replays a sending operation. Require a fresh current lease, live policy, approved SHA and unused budget. Disable automatic transport retries for mutations. Never hold a database transaction while waiting on GitHub. Predicate every result update on state and epoch. Record a late receipt as untrusted evidence for the reconciler. Process failure after commit can leave a send unknown even when nothing was sent.

| Step | Reconciliation identity |
|---|---|
| Create branch | Reserved `trimci/<intent>` ref, verified origin/actor and exact approved base. An existing name alone cannot establish ownership. |
| Commit | Expected parent via `expectedHeadOid`, exact tree diff, authorized commit marker and author. Never reset or force-push a diverged branch. |
| Open draft | Search open and closed PRs for head, base, actor, marker and diff. Retain remote number, head and actual base. Zero results after timeout does not prove absence. |
| Dispatch or rerun | Use a reviewed workflow with an approved immutable target behind a controlled ref and correlation input. Store returned run ID when available. Validate event, workflow, attempt, SHA and unique marker. A timestamp match alone is insufficient. |
| Update, comment, promote, close or delete | Match destination, previous state, marker and intended result. Do not infer responsibility for another actor's equivalent change. |

If the provider conclusively rejected before creating an effect, permit only a newly authorized retry of the same intent. On ambiguity pause, reconcile via read-back and webhook, then require an operator disposition if identity cannot be established. No blind replay, including after restore. A remote service cannot make GitHub writes atomic with PostgreSQL. A base may move between final verification and acceptance. Re-read immediately afterwards, record drift, stop dependent steps and require fresh review. Never silently clean up another actor's branch.

## Measurement and verdict

**Before enrollment** choose a primary endpoint and natural unit, material margin `M > 0`, tolerated primary loss `R ≥ 0`, secondary cost/reliability limits, fixed number of independent workload blocks, required equivalence evidence, end date and cap. Estimate dispersion on separate historical data and simulate power for a practically useful alternative. Choose the smallest predeclared sample meeting the agreed power and budget. No adaptive sampling until a desired result appears. If infeasible, deliver a descriptive result with an inconclusive verdict.

For comparable interventions randomize baseline/candidate order within blocks defined by workload, source, toolchain, event, platform, image, runner capacity and cache temperature. Change only the declared intervention. Isolate caches, reset state, track interference and keep the control harness independent of changed code. Use the same application tree with separate workflow revisions. Include priming, retries and failures in cost and reliability. Preserve unsuccessful observations and missed arms. No treating correlated matrix legs as independent runs.

**Parity first.** Require exact test identities and multiplicities, variants, coverage threshold/precision, expected negative failures, exit propagation, matched checks and artifacts including format, path and required semantic content. Use deterministic digests or an approved comparator for nondeterministic metadata. A lost negative failure, changed output or altered safety condition stops the experiment as unsafe. Unknown parity, insufficient independent blocks, missing arms, interference, unsupported allocation or instrumentation drift is inconclusive. Keep the original workflow.

**Fixed comparison for lower-is-better metrics** · Aggregate repeat pairs within one independent change into one median paired delta `d = baseline − candidate`. For applications with exchangeable independent block deltas use a distribution-free two-sided 95% interval on the median. Sort `n` deltas ascending. Choose the largest one-based `k` with `2 × P(Binomial(n, 0.5) ≤ k−1) ≤ 0.05`. Bounds are `d[k]` and `d[n+1−k]`. If no k exists, report insufficient evidence. Handle tied data conservatively. This method targets the median for this workload population. Shared infrastructure effects or few independent clusters require a prespecified design appropriate to that dependence or no causal verdict.

| Decision, in priority order | Required evidence |
|---|---|
| Unsafe / stopped | Behavioral violation, kill switch, lost authority or breached hard cap. Stop immediately, preserve reasons. |
| Inconclusive | Incomplete sample, parity or attribution. Report observed harm even when causal evidence is weak. |
| Regressed | Upper bound below `−R` or a predeclared secondary regression established. |
| Improved | Lower bound exceeds `M` and every secondary guard passes with its declared evidence. |
| Inconclusive | Interval touches the materiality margin, negligible effect or mixed evidence. Show the next useful measurement. |

Use paired intervals for secondary duration and compute limits, a prespecified paired failure comparison or a hard zero-new-failures constraint for reliability. If evaluating multiple success claims, predeclare multiplicity control. For cancellation use actual PR update sequences, for storage use full expiry observations. Label uncontrolled outcomes observational. No causal claim from one warm rerun, a historical median or a simulation.

**After merge** freeze baseline, observe a matched 14-day window by default, account for volume, version shifts, selection effects and concurrent changes. Show signed wait, compute and gross cost deltas, actual extra CI/model spend and independently reconciled net bills. Extend [ledger](../../../../internal/ledger/ledger.go) with a signed outcome model. Never coerce a loss to zero or mix projected monthly numbers into confirmed value. Freeze affected rollouts on a regression. Offer an exact inverse proposal against the current head with the previous known good revision. Revalidate and approve it independently. Staged shared changes use one explicit pinned consumer at a time, with separate outcomes and rollback by restoring its prior pin.
