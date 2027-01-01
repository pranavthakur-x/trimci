# 3 · Investigation engine

[Production LLD](README.md) · [Collection](data.md) · [AI inputs](ai.md) · [Original arithmetic](../README.md#4-deterministic-algorithms)

## Pure analysis boundary

Keep [evidence](../../../../internal/investigation/evidence/) as the deterministic core. Add `internal/investigation/{source,governance,graph,ranking}`. Network clients return normalized facts through the store. A report is reproducible from a frozen authorized manifest, an algorithm version, a goal and an as-of instant. No GitHub, model, billing write, local checkout, shell or wall clock inside evaluation.

```go
type Engine interface {
    Evaluate(ctx context.Context, in FrozenInputs, goal Goal) (Report, error)
}
type Result[T any] struct {
    Value *T
    Unit Unit
    Eligible, Population int64
    Evidence []FactID
    Missing []Reason
}
```

Every report exposes discovery, attempts, pages, trusted origin, timing, mapping, runner, governance and price coverage **separately**. Record a primary exclusion and secondary diagnostics per observation. Preserve missing values as null with reasons. Sort deterministically, ending with immutable IDs. Distinguish `empty`, `partial`, `observed_only` and `comparable` per cohort. A partial window can contain an eligible subset, with its own denominator. No extrapolation from that subset to a complete period.

## Account before ranking

Retain [account.go](../../../../internal/investigation/evidence/account.go) and the [retry fixtures](../attempts.csv). Compute on complete scoped collections before API pagination, profile filters or AI limits. Normalize equal duplicates, quarantine conflicting terminal facts, count separate job IDs at the same time independently. Partition every unique row in the following order.

| Test | Class and action |
|---|---|
| Contradictory terminal facts | `conflict`, refetch, exclude from timing |
| Explicit skip, then unfinished state | `skipped` or `in_progress`, no inferred time |
| Missing, reversed or sub-second interval | `invalid` with missing, skew or precision reason. No negative work. |
| Retry without its own proven start | `unknown_boundary` |
| Pre-boundary interval ends by boundary and matches an unused prior interval | `earlier_interval`, decrement interval multiset once, retain ambiguity of inheritance |
| Other crossing or pre-boundary retry | `ambiguous` |
| Valid cancellation | `cancelled_span`, exposure separate from assigned compute |
| Valid success, failure or timeout | `observed` in its outcome and origin bucket |
| Any remaining conclusion | `ambiguous` with original status code mapped to safe enum |

Enforce `sum(class counts) = unique jobs` and `sum(origin × class counts) = unique jobs`. Keep duration by class, do not add steps to their parent. Expose raw observed demand, trustworthy assigned compute, retry increments, initial failures, recovery, cancellations and unresolved work independently. Preserve physical execution IDs across multiple invocation paths. Never combine the same execution in both a callee and caller total.

Fork, unknown and unsupported events may contribute isolated numeric totals only where policy permits. No job names, URLs, commands, source inspection, model inputs, change plans or experiment samples from those cohorts. A matching repo ID permits further checks. It does not make repository text trustworthy instructions.

## Resolve what ran

For each observation carry host, repo, workflow ID, path, run, attempt, event, PR number if known, PR head and base SHAs, tested tree, test merge or merge group SHA, workflow commit, file blob, immutable action and callee revisions, runner class/image, cache state and provenance of each. Store `known, inferred, unknown, conflicted` and the source event/API/fact ID. Distinguish exact, family-only and unresolved mappings.

| Context | Binding rule and downgrade |
|---|---|
| Push or manual dispatch | Verify attempt event, path, immutable commit and file from that commit. Check out-of-band source facts for conflicts. Record actual checkout refs separately. |
| Same-repo PR | Correlate event, PR and check suite with exact tested SHA. Require evidence for which workflow revision ran. PR head alone or matching YAML at today's head cannot prove the merge tree. |
| Scheduled, merge queue or reusable work | Preserve event-specific tested SHA and effective source. Merge queue is its own population. Never reassign from a branch name. |
| Mutable reusable reference | Use attempt-specific `referenced_workflows` when it uniquely identifies the call, or verified runtime identity. Multiple calls to the same workflow can remain ambiguous. Failed-job reruns and all-job reruns may resolve differently. |
| Missing historical identity | Show observed timeline and exact gap. No historical edit location, attributable graph, comparable forecast or claim about current behavior. |

**Additional measurement channel.** For installed workflows whose owners request better resolution, define a versioned, reviewed reporter for the customer's CI. It emits only workflow/repository/run/attempt identifiers, workflow SHA and ref, tested checkout commit, resolved runtime inputs, step timing roles, runner image, cache status, test identity multiset digest, control outcomes and artifact contract digests. Bind to the approved workflow and an issuer-verified run identity with audience, expiry and anti-replay nonce. Cross-check against GitHub attempt and artifact metadata. Keep secrets, paths containing values, log text and unverified uploads out. Do not request identity permissions in an unrelated optimization diff. If that integration is absent, treat the corresponding facts as unknown. A report from arbitrary PR code cannot certify its own parity.

Accept `POST /api/v2/measurements` only from the registered reporter through a dedicated workload-authenticated endpoint. Verify GitHub OIDC using a maintained verifier pinned to the expected issuer and audience. Require the expected numeric repository, event, run, attempt, immutable workflow and reporter revision claims where applicable. Consume the token ID and report digest atomically. Identical redelivery returns the prior receipt. Changed payloads under a consumed ID are rejected. Accept at most 64 KiB of strict versioned JSON, with no credential or arbitrary text fields. Map identity server-side to the installed grant. Do not use a browser cookie or a client-supplied workspace. Lost grant or unknown workflow identity blocks storage. Require independently collected control evidence before confirming behavior.

### Static source facts

Start from immutable workflow bytes, follow proven edges to local composites, scripts and manifests. Normalize paths inside the authorized tree. Reject absolute paths, parent traversal, symlinks, submodules, binary data and unknown encodings. Limit to 20 files, 256 KiB each, 1 MiB total, four invocation levels per case, bounded parse nodes and expression depth. Detect cycles and aliases. Record precisely where a cap or unsupported shell stops analysis. Persist parsed facts, revision and source location. Re-fetch an authorized preimage for a reviewed diff. Source links use commit plus path and line range, never a blob as the commit.

| Family | Facts needed before proposing a shortcut |
|---|---|
| Node, pnpm, Yarn, Nx, Turbo | Workspace graph, frozen install, lifecycle scripts, lockfile scope, implicit caching and generation |
| Python, uv, Poetry, tox, pytest | Environment groups, distribution, existing parallelism, version from VCS, coverage inputs, report outputs and failure threshold |
| Go and Rust | Workspaces, modules, features, build scripts, race/cgo, integration services, toolchains and target triples |
| Docker and BuildKit | Stages, build context, invalidated layers, cache imports/exports, target platforms, QEMU and required outputs |
| Make, shell, local actions | Static entry points, output dependencies, working directory, side effects and command roles. Unknown interpolation remains unresolved. |

Represent multi-role jobs as such. A second build can verify archive packaging. An existing cache may cost more than a cold install. Never infer redundancy from repeated names. Existing detectors remain a source of facts and candidate mechanisms, including negative findings.

## Graph, checks and owners

1. Expand literal matrix combinations, includes and excludes within GitHub's 256-job matrix bound. Resolve explicit names and supported expression substitutions against observed metadata. Ambiguous variants remain family-only. Keep sparse matrices, conditional legs, platform and feature combinations distinct.
2. Key nodes by scoped attempt, invocation path, definition job and variant. Map to the physical job ID exactly once. Model `needs`, synchronous calls and proven blocking edges separately from output/artifact use, independent checkouts, shared cache, service hints and asynchronous dispatch. Compress fan-in with a join node. Check for cycles, missing parents and impossible timestamps. Suppress scenarios on affected components.
3. Load classic branch protection, active inherited rules, required workflows, expected producer App IDs, check runs, commit statuses, merge queue and branch at the relevant SHA. Paginate and preserve observation time and unavailable versus explicitly empty. A current rule cannot certify historical enforcement. Match type, name, app, target and revision. When check and status share a required name, verify all applicable obligations. Inspect test merge vs head and `merge_group` separately. Include external checks.
4. Keep performed, allowed-skip, blocked, pending, failing and missing work distinct. A skipped job can satisfy a rule while a filtered workflow can leave a required check pending. Only a complete observed rule set and status timeline yields `required_green`. Otherwise select an explicit observed join, highest proven fan-in then stable ID, or a span. Required green time excludes human review and merge queue time outside that endpoint.
5. Build a reverse index from authorized bindings. Each invocation records caller commit, call site, declared ref, effective callee revision/blob, input shape, output/secret contract flags, runtime checkout, event, owning team and evidence. Traverse only edges with permission at both ends. Preserve distinct paths while deduplicating execution IDs. Bound to 1,000 nodes and 4,000 edges per interactive result. On truncation show a limited visible inventory. No hidden totals, paths, identifiers or conditional messages about invisible consumers.
6. Resolve ownership from explicit workspace mapping followed by authorized revision-specific CODEOWNERS and maintainer confirmation. Missing or conflicting ownership requires assignment. Group visible compatible callers by effective version, inputs, event, behavior contract and runtime. A change in a shared definition gets one owner case with separately approved consumer plans. Never assume that an owner can see every caller. Prevent remote changes to a globally shared mutable ref on the strength of a visible subset. Prefer a new pinned version and explicit consumer updates.

**Regression case.** The [Recipes study](../../cross-repository-study.md) has two declared refs, one observed workflow blob and an independently moving renderer. Preserve two call contexts. Disallow pooled comparisons until the renderer input is established. A moved branch must not rewrite prior evidence. Removing one caller's permission must produce the same visible report as a graph built without that caller.

## Trace and rank

For each trustworthy homogeneous cohort partition by definition and relevant script digests, event, workload, runner/image, input and cache shape, attempt role and origin. Unknown strata contribute descriptive observations only. Compare like with like. Show the actual cohort size and all excluded reasons. Five independent eligible changes unlock a descriptive median. No sample threshold alone authorizes a change.

```text
lag[v] = observed_start[v] − max(observed_end[p] for p in parents[v])
for v in topological_order:
    start = observed_start[v] if root else max(end[p] for p in parents[v]) + lag[v]
    end[v] = start + observed_duration[v] − intervention[v]
effect = observed_end[endpoint] − end[endpoint]
```

Require exact zero-intervention reproduction at every node. Reject negative lag or an intervention exceeding the measured job or step. Recompute maxima after each change, including alternate critical paths and external gates. Preserve observed root starts and unexplained lag. Provenance is necessary to identify a queue or approval delay. A 30 s single-target sensitivity test uses one longest leg per run with stable tie breaking. Include zeros and publish the count too short or unresolved. Never sum overlapping interventions. One replay is O(vertices + edges), so bound targets per batch and continue ranking before declaring a winner.

| Goal | Primary order and interpretation |
|---|---|
| Feedback | Compare within the same endpoint type, endpoint and applicable change set. Median simulated effect, then fraction last, then eligible support. Show PR update to last required green only with both endpoints. List failed, superseded and censored changes separately. |
| Compute | Rank observed fresh assigned seconds by family and outcome. Include retries, separate cancellations, unknown assignment and unpriced seconds. Offer a distinct gross-paid ranking only with price coverage. |
| Failure | Rank first visible failures by distinct changes, then latency to failure. Group by exact job, step and sanitized signature. Report recovery and time to green separately. A retry alone cannot diagnose flakiness. |

Use stable IDs for final ties. Compare sensitivities over the same intersection of eligible runs. When groups have disjoint populations show distinct leaders with coverage. For the owner feed select the highest supported endpoint tier, then frequency of affected changes and stable ID across otherwise incomparable cohorts. Show one case per causal source. Suppress quiet low-impact work from notifications, keep it inspectable. Display the next missing observation when there is no supported action.

### Cost and verification

Use historical visibility, runner SKU, assignment evidence, effective dates, rate source and currency. For supported hosted runners, estimate `ceil(job_seconds / 60) × dated_rate` per job with integer arithmetic. Distinguish zero-rated standard public, potentially billed public larger, self-hosted capacity, unknown SKU, storage, model and trial costs. Record 61→59 s and 59→44 s as distinct rounding tests. Never price a step in isolation.

Extend [billing import](../../../../internal/web/investigation_api.go) to recognize versioned `usageItems` JSON and detailed usage CSV. Validate authorized account/repository, date, unit, SKU, currency, quantity, gross, discount and net identity. Preserve legitimate identical lines within a statement by row ordinal. Deduplicate by document digest and provider period, support explicit superseding revisions, quarantine overlapping exports. Join to workflow only when a reliable path and period exist. Display unallocated totals separately. An aggregate monthly bill cannot establish a particular step's saving. Refuse net attribution with missing periods, discounts, workload volume or concurrent changes. [Outcome rules](delivery.md) preserve the sign of both benefits and regressions.

### Superseded-work replay

For a proposed PR-only policy use only proven `pull_request` attempts of the same repository, workflow, PR number and effective case-insensitive group. Exclude pushes, dispatches, forks, retries, unresolved group expressions and unrelated branches. Require an explicit superseding event and distinguish queued work from work already assigned. For each old job compute residual exposure `max(0, end − max(start, superseding_event))` once at the earliest valid supersession. Compare rounded job durations before and after the hypothetical cut. Preserve cleanup, dispatch and cancellation uncertainty. Unresolved existing concurrency, incomplete jobs or a shared side-effecting group suppress the recommendation. A 600 s job superseded at 120 s has a 480 s exposure ceiling. Identical push and manual samples must contribute zero to the PR-only scenario.

### Live PR guardrail

Replace the live `150` run assumption in [lifecycle](../../../../internal/ghapp/lifecycle.go) and [firewall](../../../../internal/firewall/scenario.go). Keep explicit scenarios for the calculator. Use a separate `CompareObserved` input with nullable measurements that cannot invoke scenario defaults. Compare merge base and head, track base tip separately, page changed files and classify renames/deletes. Truncated file lists, altered triggers, unknown job identity or unmatched runner types block the affected price estimate.

Match new versus existing findings by rule, file, logical job and setting, independent of line movement. Lead with new high-risk issues, then observed regressions and supported opportunities. For a pure equivalent-copy change require at least ten comparable original runs, complete UTC days, measured per-copy rounded minutes including fresh retries and a dated rate. Project `30 × original_runs / complete_days × copy_delta × mean_rounded_minutes × rate`. Mark it a volume-dependent estimate. An extra Windows leg with only Linux history shows the extra copy and a null price.

Use delivery identity workspace, binding, PR, head and review version. Resolve the active App-authored comment by verified marker and ID. Update or retire only that comment. The paid advisory key excludes review version so recomputing the same head cannot double charge. Capture on confirmed, nonempty delivery. Release on skip or definitive failure. An ambiguous send enters reconciliation.

### Investigation examples at the action boundary

- **Public FastAPI, unknown PR revision.** Offer a run-scoped time breakdown, source gap and manual AI explanation of that gap if safe same-repository facts support it. Never infer the current file was used. With only fork evidence, show isolated numbers and skip AI.
- **Installed Node repository.** To compile `compare_cache` require an exact unprivileged hosted Linux job, supported setup-node version, root lockfile, unambiguous npm clean install, at least ten comparable first attempts, no existing effective cache and no intentional opt-out. Permit only the reviewed cache input on the existing setup step. Preserve test identities, working directory, lockfile and trust boundary. Include restore and save cost and a cold control.
- **Shared consumer.** Resolve both the old and candidate pins as immutable commits. Compile only the selected call site's ref token after input/output and runtime-contract comparison. Never move a shared tag. A successful result in one caller does not authorize another.

