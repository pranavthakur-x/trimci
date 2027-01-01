# TrimCI low-level design · Find the job worth changing

> **Current implementation plan** — Start with the [production LLD](production/README.md), [AI investigator](production/ai.md) and [release checklist](production/release.md). This document records the original evidence design and its limited first release.

**Decision record, 1 January 2027 IST.** [Research and two new experiments](evidence.md) · [Critiques, fixes and remaining risks](critique.md) · [PostgreSQL prototype](contracts.sql) · [SQL tests](verify.sql) · [Timing replay](replay.py) · [Prior proposal](../implementation.md)

The original design and local experiments below are preserved for reference. The production LLD supersedes this execution order.

## 1. Product contract

Start with one read-only workflow investigation. A maintainer selects **get feedback sooner**, **reduce runner usage** or **understand failures**. They see the most important observed result for that goal, the executions behind it, what remains unknown and one next measurement. If a validated baseline is unavailable, say exactly which data is missing. An absent opportunity can be a useful result.

**Why this order.** [Two real reruns](evidence.md#experiment-1-a-retry-can-look-almost-fourteen-times-larger-than-it-is) yielded 7,743 nominal job seconds but just 558 seconds in fresh intervals. [Eight same-repository runs](evidence.md#experiment-2-keep-the-optimization-size-fixed-and-change-only-its-location) demonstrated different feedback effects for equal amounts of compute. Fixing either with a more capable prompt is unlikely. The first engineering milestone is correct accounting that survives persistence and reload.

**First screen, using the FastAPI fixture**

> **Investigate coverage reporting first.** Coverage was the last input to `test-alls-green` in 8 of 8 comparable same-repository runs. If its report step took 30 seconds less, the aggregate check would have finished 30 seconds sooner in all eight replays, holding other delays fixed. The actual required checks are unknown.
>
> **Next measurement** · Record separate timings for HTML generation and the summary calculation. Preserve the threshold, published artifacts and allowed skips.
>
> **Actions** · Inspect executions · See assumptions · Mark intentional

The UI must distinguish **Observed**, **Simulated**, **Measured in an experiment** and **Reconciled with billing**. These are separate evidence types. No verified dollar amount appears on this example.

### Operating modes

| Available evidence | Useful result | Forbidden inference or action |
|---|---|---|
| No runs or only setup files | Explain known workflow structure, unresolved dependencies, first missing signal | Savings, performance ranking or change request |
| Historical data with unknown completeness | Known counts, observed spans, coverage gaps and a repair action | Universal coverage or exact spending |
| Fork or unknown origin only | Isolated numerical totals if policy allows and an explicit zero trusted sample count | Model input from that cohort, live code inspection, benchmarks or edits |
| Trusted timings with unresolved workflow revision | Run-specific timeline and step durations | Attribution to the current file or a specific historical graph |
| Complete trusted runs with resolved graph | Observed joins, contributing steps and clearly scoped scenarios | A merge-latency claim without effective required checks |
| Matched failures | First visible failure, blocked dependents and distinct attempts | Flaky-test diagnosis from green retries alone |
| Paid evidence or self-hosted resource data | Distinguish list cost, net invoice and released capacity | Converting spare capacity directly to cash |
| Authorized shared sources | Versioned consumer impact, input differences and owner proposal | Counts, names, metrics or inferred existence of inaccessible repos |

## 2. Code boundaries

Use the existing Go, Postgres and Next.js stack. No new hosted service, agent framework or graph database is needed. The package names below are proposed. Keep the existing analyzer, model DTOs and patcher separate.

```text
webhook or bounded backfill
    -> ghapp.AttemptCollector -> store.EvidenceWriter -> immutable snapshot
web.investigationAccess -> store.EvidenceReader -> investigation.Account
    -> ResolveJobs -> Trace -> Rank -> web.EvidenceDTO -> existing investigate page
                                                      |
                                    optional later investigator
                                                      |
                          validated proposal -> policy -> human approval
                                                      |
                            effect worker -> reconcile -> outcome
```

| Existing file | Proposed change | Invariant |
|---|---|---|
| [domain/models.go](../../../internal/domain/models.go#L84) | Add separate attempt evidence types. Preserve `JobsIncomplete` as an input to collection. | A missing flag on a legacy record cannot prove completeness. |
| [ghapp/gateway.go](../../../internal/ghapp/gateway.go#L712) and [orchestrator.go](../../../internal/ghapp/orchestrator.go#L114) | Fetch one named attempt at a time. Save page state and counts, then finalize atomically. | No joining an older attempt to the latest job list. |
| [store/store.go](../../../internal/store/store.go#L11) and [postgres.go](../../../internal/store/postgres.go#L37) | Add a separate evidence interface and ordered migration runner. Add a memory implementation with the same keys. | The current server embeds and executes only `001_init.sql`. Adding a numbered file alone changes nothing. |
| [investigation/investigation.go](../../../internal/investigation/investigation.go#L121) and [profile.go](../../../internal/investigation/profile.go#L96) | Compute accounting before manifest and prompt truncation. Leave the trusted step profiler intact. | The current 40-file and 64-job presentation limits cannot become the denominator for demand. |
| [web/investigation_api.go](../../../internal/web/investigation_api.go#L205) | Add a separate read endpoint sharing the same access checks. Bind any saved note to its exact snapshot. | No model calls, credit mutation, remote write or live collection on GET. |
| [Investigation UI](../../../web/app/%28app%29/repos/%5Bowner%5D/%5Brepo%5D/investigate/page.tsx) | Use a feature flag and independent request state for evidence. | A failed evidence query cannot blank existing investigations. |
| [validation/shared.go](../../../internal/validation/shared.go#L77) | Keep the reference inventory. Add resolved calls, runtime inputs and version cohorts after the local graph works. | References, file definitions and runtime revisions are distinct identities. |

### Go interface sketch

```go
type Scope struct {
    Workspace string
    InstallationID, RepoID, GrantEpoch int64
}
type AttemptKey struct {
    RunID int64
    Attempt int32
}
type JobKey struct {
    AttemptKey
    JobID int64
}
type EvidenceReader interface {
    Read(ctx context.Context, scope Scope, query Window) (Snapshot, error)
}
type EvidenceWriter interface {
    Begin(ctx context.Context, scope Scope, spec Collection) (SnapshotID, error)
    PutPage(ctx context.Context, scope Scope, id SnapshotID, page AttemptPage) error
    Finalize(ctx context.Context, scope Scope, id SnapshotID) (Manifest, error)
}
type Study interface {
    Evaluate(ctx context.Context, input Snapshot, goal Goal) (Report, error)
}
```

`Scope` is issued by server-side authorization, never deserialized from a client. An attempt key is local to one scope and snapshot. `Window` contains UTC start inclusive, end exclusive, workflow ID and bounded limit. `Snapshot` carries job summaries, attempt evidence, source facts, governance state, collection watermarks and version IDs. `Evaluate` is pure with a supplied as-of clock. It cannot fetch from GitHub. Sorting ties must end with a stable run, job and step key.

## 3. Storage, migration and collection

### Evidence identity and storage

The executable [contracts.sql](contracts.sql) models four tables and one integrity view. They live in an isolated prototype schema. Their foreign keys check relationships. The production implementation must enforce per-request workspace access independently.

| Data | Key within authorized scope | Meaning |
|---|---|---|
| Snapshot | snapshot ID and grant epoch | Workspace, repo, installation, time window, as-of, expiration, version and publication state |
| Attempt | snapshot, run ID, attempt number | Event, workflow ID, boundary, origin, expected job count, source binding and collection state |
| Job observation | attempt and job ID | A returned record with conclusion, timestamps and attribution class. May refer to earlier work. |
| Integrity view | attempt | A page-count reconciliation precondition. A separate timing issue counter catches false assignments to a retry. A matching count alone cannot prove source or timing validity. |
| Future effect | effect ID plus unique intent tuple | One proposed remote operation. The prototype exercises lease transitions only. |

The production migration should additionally store the following. They are design specifications outside the executed schema.

| Later record | Unique key and payload | Lifecycle |
|---|---|---|
| `evidence_grant` | workspace, installation, repo, grant epoch · active binding and last verified time | Tie epoch rotation to binding changes. Prior snapshots are unreadable after rotation. |
| `collection_page` | snapshot, attempt, page ordinal · expected count, response version, next cursor, fetch timestamp | Same page and same digest is a no-op. Differing terminal page contents create a conflict and refetch. |
| `source_version` | repo, workflow commit, path, parser version · blob ID and immutable parsed facts | Preserve source, tested tree and merge SHA independently. Keep raw text out of model and evidence exports. |
| `job_detail` | observation and ordinal · sanitized step role, duration, conclusion, known runner class, assignment evidence and rate provenance | Only for authorized, trusted observations. Never use a step display name as a primary key. |
| `decision` | scope, snapshot, goal, target, algorithm version · citations, competing explanation, ownership, disposition, rejection expiry | Each revision immutable. Acknowledge separately from experimental success. |
| `invocation` | caller revision, call-site ID, instance path and input digest · declared ref, resolved revision, edge type, confidence, contract digest | Track fan-out and runtime checkout dependencies. Use a reverse index on scope, callee repository, path and resolved revision. |
| `experiment` and `pair` | decision, version, trial pair and arm · comparator, predeclared target, workload digest, approval, spend cap and raw outcome | Preserve samples including priming, failures and inconclusive trials. |

Every later key includes the scope. Require an enumerated, nonempty set of attempts, reconciled row counts, terminal states and zero timing issues to seal a timing snapshot. An empty enumeration gets an explicit empty result. Inherited intervals remain excluded from fresh seconds even in a sealed snapshot. Publishing partial data never authorizes a complete-window claim. Reject direct SQL joins by bare repo, workflow, ref or run across scopes. A production design may share immutable observations by digest inside one grant epoch and use a snapshot membership table. Do not copy a full month of jobs on each webhook. Index snapshot selection by scope, workflow and descending as-of, and index jobs by the scoped attempt key.

**Migration sequence**

1. Keep the existing initial migration unchanged. Add an ordered embedded migration list, schema version table, single migration lock and per-version transaction. Prove empty install, upgrade from a copy of the current schema, repeat invocation and interrupted execution. Use bounded lock timeouts and retry outside request handling.
2. Start with an adapter over current facts, returning `coverage=unknown` for legacy rows. A missing upstream attempt must remain missing. In [Postgres](../../../internal/store/migrations/001_init.sql#L56) timestamps participate in partition keys, whereas [memory](../../../internal/store/memory.go#L393) replaces a job by ID within a repo. Normalize conflicts explicitly before accounting.
3. Enable new writes in shadow. Avoid mixing two reads taken while the legacy run and job batches are being updated. Publish only a finalized immutable manifest. Where there is no manifest, show legacy provisional coverage.
4. Compare memory and PostgreSQL reports for the same inputs. Switch reads per workspace only after reconciliation. Roll back by disabling new reads and producers while retaining old tables. No destructive migration is needed for rollback.

### Collection algorithm

1. Verify webhook authenticity, decode only the permitted event envelope and durably record the delivery and collection intent in one transaction. The [current handler](../../../internal/web/server.go#L376) claims a delivery before later queue operations. A process crash can bypass deferred cleanup. [GitHub does not automatically redeliver failures](https://docs.github.com/en/webhooks/testing-and-troubleshooting-webhooks/redelivering-webhooks). Sweep missing time windows independently.
2. Treat event payloads as hints. Use the [workflow runs API](https://docs.github.com/en/rest/actions/workflow-runs) with per-workflow, bounded time windows. Split saturated filtered windows and detect irreducible truncation. Inspect every attempt of a rerun using [attempt-specific jobs](https://docs.github.com/en/rest/actions/workflow-jobs). Never borrow the latest run start as the earlier attempt’s boundary.
3. Collect pages of up to 100. Check repo, run, attempt, unique IDs, status, count consistency and pagination completion. Persist cursor and page in one transaction. No terminal-to-queued regression from reordered deliveries. A conflicting terminal fact forces re-read. A truncated attempt remains partial even if the partial page contains a healthy-looking longest job.
4. Publish a snapshot with separate discovery coverage, job-page coverage, trusted origin, mapping confidence, rate coverage and known check coverage. Completeness is not transitive. An entire month cannot be inferred from 35 repository-wide runs. The [current GET path](../../../internal/web/investigation_api.go#L161) reading up to 90 days cannot restore history that was never collected.
5. Budget calls per installation. A planning example of 30 workflows times 20 one-page attempts needs at least 600 job requests before listings, sources and retries. Start with active PR workflows, use fair round-robin cursors and reserve quota for events. Respect [reported limits and retry headers](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api), pause on throttling and show progress. No fixed plan-wide requests-per-hour assumption.

Initial operating limits proposed for the pilot are 14 days, 200 attempts per requested workflow and 20,000 observations per read, with stable keyset pagination. Report any truncation. Cap source inspection at 20 allowlisted files, 256 KiB per file, 1 MiB total and four invocation levels per case. Tune from observed cost. Do not report a whole-organization result when limits were reached.

## 4. Deterministic algorithms

### A. Account for observations before estimating work

Deduplicate redeliveries by scoped attempt and job ID. Equal duplicates increment a transport counter. Conflicting terminal data is quarantined for refetch. Distinct IDs with equal timestamps in the same attempt can both be legitimate jobs.

| Ordered test | Time class | Treatment |
|---|---|---|
| Conflicting terminal records | conflict | Exclude from exact totals, request reconciliation |
| Skipped conclusion | skipped | Count outcome even with missing or inverted times |
| Nonterminal | in_progress | Count separately, no completed duration |
| Missing, reversed or zero interval | invalid | Track missing, skew and sub-resolution separately in diagnostics |
| Retry with no trustworthy attempt boundary | unknown_boundary | Keep outside incremental retry totals |
| Retry starts before boundary and ends by boundary with matching prior interval | earlier_interval | Flag as possibly inherited. Never count as new work. |
| Other retry interval crossing or preceding boundary | ambiguous | No new-work or invoice inference |
| Cancelled valid span | cancelled_span | Report elapsed exposure separately. Require assignment evidence before resource attribution. |
| Observed success, failure or timeout within valid interval | observed | Include in appropriate origin and outcome bucket. Require independent eligibility for baseline and money. |

Treat runner assignment as supporting evidence only. In the repeat sample all 44 earlier intervals had runner IDs. A creation timestamp after completion is an anomaly to retain alongside the attempt boundary and prior-job match. A cancelled span without runner or step evidence cannot contribute to compute or dollars.

Other conclusions such as neutral, action required, startup failure and unknown statuses get explicit counters and no inferred runtime until supported. The SQL prototype stores their original status in the attempt or job result and uses ambiguous for unsupported positive job intervals. The offline replay covers a smaller observed conclusion set. Preserve all classes for diagnosis.

`unique observations = sum of mutually exclusive time-class counts`. Report separate counts for transport duplicates, missing pages and unresolved identity. Sum seconds by time class and by origin. A result returns numerator, denominator, unit, as-of and missing reason. Render zero only for an observed zero. For jobs with steps, attribute durations to a single job and avoid summing nested step time into the job total.

### B. Resolve source and graph

Use the immutable workflow revision and call-site path. An observed job name is evidence about a job, never authority to change it. Expand literal [matrix combinations and include/exclude rules](https://docs.github.com/en/actions/how-tos/write-workflows/choose-what-workflows-do/run-job-variations) deterministically. Compare explicit display names and variants with trusted job metadata. A collision stays family-only or unresolved. Dynamic matrices, unknown expressions, unsupported local actions and inaccessible callees keep their times and lose exact-edit eligibility.

Represent nodes by run, attempt, invocation path, job ID and variant. Distinguish explicit `needs`, artifact or output consumers, independent checkout inputs, inferred dependencies and asynchronous dispatches. Only proven synchronous edges affect timing. Compress a matrix fan-in using a join node instead of connecting every pair of legs. Topologically traverse in O(vertices + edges) after construction. Detect cycles, missing edges, impossible ordering, unsupported skipped branches and incomplete paths. Suppress timing scenarios for an affected component.

For required-check claims, load classic protection, [active inherited rules](https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch), required workflows, producer app IDs, branch and exact SHA. Distinguish PR head, test merge and [merge-group events](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#merge_group). External statuses may finish later. Unknown or conflicting evidence yields an observed aggregator only. [Workflow-level filtering can leave a check pending](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/collaborating-on-repositories-with-code-quality-features/troubleshooting-required-status-checks). A skipped job may still satisfy a check, so measure performed work separately.

### C. Trace and rank

For an executed node v with known dependencies, compute observed wait `lag(v) = start(v) − max(end(parent))`. Preserve root release times. Keep residual lag unexplained unless telemetry identifies a queue, approval or capacity wait. If ordering contradicts timestamps, flag the path.

```text
for v in topological_order:
    release = observed_start[v] if root else max(sim_end[p] for p in parents[v]) + lag[v]
    sim_end[v] = release + duration[v] - intervention[v]
effect = observed_terminal_end - simulated_terminal_end
```

Check `0 ≤ intervention ≤ duration` and exact reproduction of the baseline before every simulation. Recompute the maximum at each join. For an affected workflow without cross-run capacity telemetry hold measured lag fixed and label assumptions. A faster branch can change resource contention. Do not add separate scenario estimates.

- **Feedback.** Use PR update to last required green for a verified check set and matching SHA. Otherwise report the named observed join or first-to-last span. Rank comparable groups by median terminal effect under an explicitly identical sensitivity probe, then frequency of participation, then stable ID. Include all eligible runs, counting zero effects. Report groups with insufficient samples separately. No claim that the probe is attainable.
- **Compute.** Rank observed seconds by trusted group and outcome. A known paid-rate view uses gross cost and lists unsupported seconds separately. [GitHub rounds per job](https://docs.github.com/en/billing/reference/actions-runner-pricing). A 61→59 second change can cross a minute boundary while 59→44 does not. Reconcile [billing reports](https://docs.github.com/en/billing/reference/billing-reports) at supported workflow and SKU granularity. The [current store](../../../internal/store/postgres.go#L499) resolves rates at read time. Historical prices and visibility need dated provenance.
- **Failure.** Rank first actionable failures per distinct change and recurring signature. Separate earliest observed failure from underlying cause. Use an exact test identifier, tree and environment before suggesting possible flakiness. Track first failure latency and recovery separately. Keep superseded, failed and censored changes out of the successful terminal median and visible in its denominator.

Group by immutable definition, event, workload shape, runner/image class and trust. Report sparse or unknown dimensions. A default of five observations may unlock a descriptive median in the pilot. It confers no right to automate. Keep one visible investigation per causal source, offer alternatives on demand, and expire dismissals on material source change.

## 5. HTTP, authorization and interface states

Proposed route `GET /api/v1/investigation/evidence?repo_id=42&workflow_id=7&goal=feedback&days=14`. The evidence endpoint is additive. IDs returned to JavaScript are decimal strings to avoid precision loss. Use bounded parsing, `Cache-Control: private, no-store` and the existing authenticated team and repository binding checks. Check current installation, epoch and source permissions again before returning. A scope cursor is server-owned, opaque and expires with its snapshot.

This example uses the controlled replay. The endpoint is proposed.

```json
{
  "schema": "ci-evidence-v1",
  "snapshot_id": "sample-fastapi-8",
  "goal": "feedback",
  "state": "observed_only",
  "coverage": {
    "selected_runs": 8, "job_rows": 184, "matrix_rows": 136,
    "window_complete": false, "governance": "unknown"
  },
  "endpoint": {"kind": "observed_join", "label": "test-alls-green"},
  "candidate": {
    "target": "coverage-combine", "last_input_runs": 8,
    "scenario": {"kind": "sensitivity", "input_seconds": 30, "median_effect_seconds": 30},
    "evidence_ids": ["fixture:fastapi:matrix:8"],
    "next_measurement": "time_report_subcommands"
  },
  "net_savings_usd": null, "write_eligible": false
}
```

Use `200` with explicit empty, partial, observed_only or comparable state for an authorized read. Use `400` for invalid parameters, `401` for missing session, uniform `404` for inaccessible resources, `409` for stale snapshot or decision version, `429` for caller throttling and `503` for unavailable storage. No silent fallback to another tenant or a fresh model answer. Keep page rendering independent from collection.

The initial UI has one goal selector, one conclusion, coverage breakdown, evidence rows and a next action. Mark notes historical if the active revision or evidence changed. Redact fork identifiers and free-form step text from privileged paths. Display sanitized derived aggregates only where allowed. A user who cannot access a caller must receive the same visible result whether that caller exists or not. Authorize **before** traversal and aggregation. Invalidate cached reports, outstanding authorizations and pending model calls on access change.

## 6. Beyond the first slice

### Shared workflow resolver

Use the [three-repository fixture](../cross-repository-study.md). Track caller commit, declared ref, effective callee commit, file blob, tested tree and renderer checkout independently. The same workflow bytes can load different runtime inputs. [Reusable workflow reruns](https://docs.github.com/en/actions/reference/workflows-and-actions/reusing-workflow-configurations) and [lockfile scope](https://docs.github.com/en/actions/concepts/security/workflow-dependency-lockfiles) make these separate lookups necessary. If an old mutable ref cannot be resolved, retain unknown. Never substitute today’s branch head.

Expand reverse edges once per revision, retaining separate invocation paths and grouping observations once per actual execution. Include direct and transitive authorized consumers, protecting against diamond double counts and scope leaks. Keep dispatch separate from blocking calls. Report one owner proposal and a per-consumer validation plan. An owner must confirm unknown contracts, hidden automation and rollback before any change.

### Bounded agent

Start from [existing prompts](../../../prompts/README.md). All tools take scoped server-issued IDs. Expose `get_slice`, `trace_gate`, `inspect_build`, `get_consumers` and `get_outcomes`. Forbid arbitrary paths, shell, network, repository writes and raw fork strings. Inspect bounded static manifest and script facts only. Keep one ceiling per case for total input bytes, credits, time and calls. Use a transactional reservation shared across workers and settle it once per completed request. Unknown provider outcome requires reconciliation before billing or retry.

The model selects `measure`, `explain` or `no_change`, target, evidence IDs, alternative hypothesis, permitted probe ID and preserve-list. The server rejects unsupported operations, invented citations, ungrounded numeric claims and stale references. The renderer supplies all numbers. Keep the [proposed prompt](../implementation.md) as a draft until evaluations pass. If disabled or unsupported, return the deterministic report. Cost per additional useful investigation determines whether to keep this component.

### Later writes and outcome tracking

No new effect in the first slice. A future approval binds an authorized principal, workspace, exact revision, plan and diff digests, operation, rule version, cap and expiry. Require a typed patch, independently evaluated permissions, effective required identities, matrix and test parity, negative controls, artifact behavior, failure propagation, cache trust and no change to publish/deploy or privileged events. Re-evaluate policy at enqueue and immediately before send. Integrate persisted [field-trial decisions](../../../internal/fieldtrial/score.go#L371) across automatic, manual, queued and retry paths.

```text
pending -> claimed(epoch) -> sending -> observed(remote_id)
       ↘ blocked / expired      ↘ unknown -> reconcile or manual disposition
expired claimed -> reclaim with a new epoch
expired sending -> unknown, never automatic send
```

An effect may have several remote steps such as branch creation, commit and PR. Give each its own stable key and receipt. The prototype shows one operation, so split these before enabling a real adapter. Unique intent must survive retries and policy refresh. The prototype allows one active intent per workspace, repository and operation, even across base changes or regenerated plans. Keep a separate open-PR guard after a remote receipt is observed. A reconciled open draft still blocks a second draft until the owner decides. Mutations compare state, lease epoch and database time, with zero updated rows treated as loss of ownership. A lost response is ambiguous. Check expected branch, base, diff and remote marker. If identity cannot be established, pause for the owner. [AWS’s retry design](https://aws.amazon.com/builders-library/making-retries-safe-with-idempotent-APIs/) motivates stable client intent. Local uniqueness cannot guarantee external exactly-once delivery.

Before deleting a revoked snapshot, cancel unstarted intents, disable active dispatch, remove linked evidence and handle in-flight receipts under the tenant deletion policy. The prototype restricts deletion while a linked effect remains. Production needs a minimal non-content tombstone or explicit terminal cleanup order. Do not allow this foreign key to block access revocation.

Pair an approved change with a baseline on the same workload, randomize arm order where possible, isolate warm/cold runs and cluster analysis by change. Predeclare primary metric, practical margin, allowed cost/reliability regression, maximum extra runs, spending cap, method and fixed stopping point. Include failures and overhead. If comparison is weak, leave it inconclusive. A lost negative control or changed artifact blocks promotion even when faster. No automatic merge. Observe signed post-merge deltas and suppress attribution when concurrent changes confound the result.

## 7. Execution order

| Day | One-engineer deliverable | Exit test |
|---|---|---|
| 1 | Import sanitized fixtures and implement pure time classification with memory/SQL contract tests | All 140 new rows reconcile. Forty-four prior intervals cannot inflate fresh retry time. |
| 2 | Add legacy adapter, collection status, attempt keys and bounded read path | Missing flag stays unknown on reload. Equal-time parallel jobs both count. |
| 3 | Implement literal matrix family resolution and unresolved buckets | Original 229 rows reconcile. Unresolved or fork jobs never become exact edit targets. |
| 4 | Compute observed joins and run the fixed-delay replay | Zero intervention exactly reproduces the eight fixtures. Three simulated medians match the reference. |
| 5 | Add gated evidence GET with scoped citations and no side effects | Membership revocation, stale snapshots, actor changes, partial history and empty history have explicit responses. |
| 6 | Build the read-only goal selector, one result and alternatives with run links | Owner can explain why the highest compute job differs from the last blocker. No paid action on read. |
| 7 | Compare deterministic results against existing findings on authorized examples, collect rejection reasons and demonstrate rollback | Local pilot behind a disabled-by-default flag. No claim of complete production ingestion or paid savings. |

**After week one, advance on evidence.** First complete migration, attempt backfill and immutable provenance. Next ship shared-owner diagnostics. Then evaluate agent assistance against a deterministic baseline. Only after contract parity, fault injection, policy enforcement and a bounded budget should one approved experiment run. The rollout gates and unanswered questions are in the [critique](critique.md).
