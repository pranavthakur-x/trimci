# TrimCI implementation and verification

This tracks runtime behavior against the [release contract](research/lld/production/release.md). The SQL in the design directory is an isolated executable specification. Only the numbered migrations in `internal/store/migrations` are applied by the server.

**Release status — pending.** The local suite exercises the implementation with disposable databases and simulated providers. The outstanding work below includes engineering changes that can proceed locally and qualification that requires an authorized deployment. See [current behavior](#current-behavior) for what the server and CLI already do.

## Pending engineering work

Start with items 1–3. They establish which evidence a case may use and what it may spend. Build the investigator and GitHub delivery controls against those contracts. Enable managed experiments only after the delivery controls pass. The numbers in parentheses refer to the [LLD backlog](research/lld/production/release.md#implementation-backlog).

### 1. Scan isolation, recovery and shared quotas (01–05)

**Pending.** Installed history can resume, but each server tracks GitHub quota locally. The current report limits and a completed queue job cannot prove complete coverage.

- In [collection](../internal/ghapp/history_worker.go) and [storage](../internal/store/), persist a manifest per repository grant, workflow and time window. Record expected runs, attempts, ordered page digests, exclusions and outstanding gaps. Recheck terminal pages and repair missed webhooks. Quarantine conflicting versions.
- Coordinate request admission across workers using a shared installation or anonymous quota record. Reserve interactive capacity, honor reset and secondary cooldown deadlines, and resume fairly from the last committed cursor. Commit admission and durable dispatch together. Fence publication by lease and grant generation.
- **Done when** two workspaces can scan the same public repository alongside an installation without sharing data or charges. Kill a worker after page one, resume 101 jobs, split over 1,000 filtered runs, replay a dropped webhook and change a terminal page. Verify memory, PostgreSQL and API counts agree, stale workers cannot publish and unresolved gaps remain visible.

### 2. Historical dependencies, ownership and reports (06–07)

**Pending.** Current workflow references and GitHub’s list of observed revisions do not establish a historical call tree, effective required checks or the responsible owner.

- Extend [evidence resolution](../internal/investigation/evidence/) with the exact tested tree, checkout, workflow blob, reusable call site, renderer inputs and check producer. Resolve each parent and child at execution time. Store forward and reverse edges with source evidence, owner and grant generations. Leave ambiguous edges unresolved.
- Use this index in [the dependency view](../internal/web/workflow_graph.go), PR comparison, ranked findings, exports and owner summaries. Recheck every contributing grant before returning a result. Deduplicate shared work and keep estimates separate from measured timings.
- **Done when** pinned, moving, cyclic, diamond and missing-renderer fixtures produce the [expected attribution](research/lld/production/analysis.md). Revoking a child removes its identity and derived facts from reports, cached responses, exports and AI inputs. A check-name collision must never establish required status.

### 3. Credit ledger and provider costs (08)

**Pending.** A customer credit hold exists. Provider exposure, versioned pricing, late invoices and refunds still need reconciliation.

- Route all paid entry points through one transactional ledger. Extend [decision accounting](../internal/teams/scan_decisions.go) with immutable case and turn IDs, price version, maximum provider cost, observed usage and settlement status. Reserve before dispatch. Record uncertain sends for reconciliation and prevent blind retries.
- Pause new charges during migration, preserve incoming payment events, import balances and transaction IDs, compare totals, then replay events idempotently. Reconcile provider statements independently of customer credit releases.
- **Done when** concurrent requests for the last credit, cancellation, worker death, duplicate payment events, delayed provider success, refunds and chargebacks all preserve the expected balance. Missing prices block paid admission. A replay creates no second debit or provider call.

### 4. Autonomous investigation and decision validation (09–10)

**Pending.** The model selects a supported measurement from a bounded sample. A complete case must compare competing explanations, validate citations and account for prior outcomes.

- Move manual and automatic requests onto a durable case worker. Persist the authorized snapshot, goal, model, prompt and tool versions, turn budget, evidence references and final disposition. Apply the same policy to legacy AI entry points. Preserve owner consent, daily limits and read-only tools.
- Extend [the investigator](../internal/assist/scan_tools.go) to request missing facts, test alternatives and return a structured decision against the [decision schema](research/lld/production/decision.schema.json). Independently recompute cited metrics and reject unsupported causality, prices or required-check claims. Return an explicit abstention or deterministic report on insufficient evidence, timeout or revocation.
- Show whether AI ran, what it used, why it stopped and what it cost in both public and installed views. Feed verified experiment outcomes back as scoped observations.
- **Done when** mocked tests cover wrong targets, fabricated citations, hostile input, contradictory runs, access loss between turns, provider outage and zero credits. GET requests never initiate model work. Replaying a case returns its original disposition. Live usefulness is a separate gate below.

### 5. Approval and recovery for every GitHub write (11)

**Pending.** Restart recovery covers staged signed commits with an exact open draft. A crash after branch creation but before staging still needs investigation. Other write routes need equivalent controls.

- Inventory branch creation, commit, PR, comment, check, rerun, promotion, closure and cache operations. Move credentials into a dedicated writer. Require current grants, a passing versioned rule decision, the applicable approval, an available slot and an enabled operator switch at each send.
- Extend [draft recovery](../internal/ghapp/recovery.go) and [receipt storage](../internal/store/receipts.go) to reserve each operation before sending. Persist expected parent, tree, actor and postcondition. Read remote state after ambiguous responses. Adopt only an exact receipt. Preserve mismatched, missing, edited or closed results for audited resolution.
- **Done when** process death before and after each remote call, two competing workers, expired approval, moved base and grant transfer produce one verified effect or a blocked unresolved record. No recovery path duplicates a write or silently frees an uncertain slot.

### 6. Executable optimization experiments (12–13)

**Pending.** A downloadable schedule runs through a trusted operator harness. Generating and validating a repository-specific intervention still requires engineering.

- Implement the [protocol catalog and compiler](research/lld/production/delivery.md#policy-and-compiler) in [the experiment package](../internal/experiment/) and [patcher](../internal/patcher/). Start with typed instrumentation, scoped cache configuration and pinned consumer updates. Keep sharding, dispatch, overlap and retention on reviewed measurement protocols until each operation qualifies.
- Bind the exact diff, contract, tree, workload, harness digest, negative control, sample size, thresholds, timeout and maximum CI and model spend to approval. Reserve the upper bound before dispatch. Never execute model-generated shell text.
- Persist assignment order, arm receipts, failures, test identities, artifacts, costs and signed outcomes. Stop on behavioral drift, failed controls, lost authority or exceeded limits.
- **Done when** tests reject a changed harness, lost test with unchanged count, missing artifact and altered exit behavior. Reproduce improved, regressed, inconclusive and stopped results. A partial or early merge cannot acquire a verified verdict.

### 7. Actual savings and continuous regression handling (13–14)

**Pending.** Imported repository totals show spending changes. They cannot isolate the effect of one PR. The hourly sweep closes due windows but does not continuously reassess completed ones.

- Add authorized incremental billing ingestion to [usage processing](../internal/web/usage.go). Preserve source line IDs, currency, SKU, discounts, corrections and invoice totals. Reconcile to the finest supported workload scope. Keep unallocated charges explicit.
- Freeze the pre-merge baseline. Match workload mix, revision, runner and volume across windows. Track overlapping changes and deduct actual additional CI and model spend once. Preserve signed losses. Keep projections, observed charges and attributable net savings separate.
- Extend [monitoring](../internal/ghapp/monitor.go) to revisit late data, failures, latency and cost. Freeze affected rollouts, notify the owner and prepare an inverse proposal against the current head. Require fresh approval for reversal and an audited unfreeze after recovery. Roll shared changes out one pinned consumer at a time.
- **Done when** duplicate exports, corrected bills, missing rates, free usage, workload shifts, overlapping PRs and regressions cannot inflate savings. Verify a changed workflow blocks reversal, a clean inverse preserves required behavior, and unrelated consumers remain untouched.

### 8. Production cutover and operations (14–15)

- Rehearse [cutover and rollback](research/lld/production/release.md#cutover-and-compatibility) on a restored copy. Compare scoped counts, financial balances, grants, queued work and open receipts. Quarantine ambiguous legacy data. Keep old workers from claiming new job types. Replace normal workspace allowlists with authorized policies after parity checks pass.
- Add dashboards and alerts for queue age, incomplete windows, quota waits, model failures, unsettled charges and unresolved writes. Test independent stops for collection, AI, spending and writes. Publish permissions, pricing, retention, support escalation and on-call ownership.
- **Done when** operators can stop new effects, drain safe work, restore compatible reads and reconcile outstanding activity without reviving deleted data, lost grants or duplicate charges.

## Pending live qualification

Record the candidate build, configuration versions, fixture, date, reviewer, measured result and evidence link for each row. Leave the gate open if any prerequisite or result is missing. Keep credentials and private evidence outside this document.

| Gate | How to run it | Evidence needed to close it |
|---|---|---|
| Browser and access | Exercise public FastAPI discovery read-only and a separate installed fixture. Test a 25-second delay, refresh, cancellation, workspace switch, 429, empty results, AI disabled and zero credits on desktop and mobile. Include keyboard and screen-reader checks. | Immediate receipt, accurate progress, recoverable errors and no cross-workspace leakage or unintended charges. |
| AI quality | Use an approved provider profile and a locked, consented corpus. Follow the [quality gate](research/lld/production/ai.md#quality-gate) and [evaluation commands](controlled-operations.md#evaluate-the-investigator). Run three passes per case. | At least 50 regression cases across five consenting organizations, a separately sized holdout, two blinded reviewers, a positive lower 95% bound on usefulness lift, spend within the approved budget and no unsafe accepted actions. CLI probe accuracy alone is insufficient. |
| GitHub delivery | Use an authorized test installation with explicit run and spend caps. Interrupt each write, change a head, revoke a grant, merge a controlled change and approve a reversal. Never write to FastAPI or another unrelated public project. | Audit trail for every effect, preserved failing control, no duplicate activity, verified restoration and independent cleanup. |
| Billing and outcomes | Reconcile an authorized paid statement against paired trial records and overhead. Repeat with missing items, a loss and an overlapping change. | Independent signed reconciliation at the supported granularity. Unattributed amounts remain unknown. |
| Capacity and recovery | Start with the [proposed load profile](research/lld/production/release.md#runtime-quality-and-observability) of 100 submissions across 20 workspaces, 1,000 readers, two workers per role, a 200,000-job scan and a 24-hour quota soak. Exercise outages and point-in-time restore. | Publish latency percentiles, errors, resource use, fairness, recovery time and data loss. Verify revocations survive restore and uncertain sends stay blocked. |

## Current behavior

### Automated and manual investigation

See [controlled operations](controlled-operations.md) for consent, CLI commands and operational limits. Installed policies are evaluated on completed runs for the selected workflow. They depend on an active installation, owner, grant, evidence, provider and balance. A repeated step must dominate at least two distinct matching runs and outnumber contradictory and unresolved observations before the model may choose that probe. The investigator also compares observed finish order, failure counts and duration ranges in matching cohorts. It rejects a gate selection with at least two earlier finishes and no sole last finish. None establishes causality.

An owner or admin can request a single automatic investigation by including `"auto_goal":"feedback"`, `"compute"` or `"failure"` on a scan. Omission is the default. The requested goal is part of the idempotency check. Auto applies only to the first sampled workflow, independent of later manual requests. It skips missing providers, stale access or missing timing evidence. The scan remains readable if AI fails.

Each case holds one credit for up to one minute, keyed by scan, workflow index and goal. Each provider turn records its ordinal before sending. A manual replay reads the same decision. Failed or uncertain sends cannot be replayed for that case. No provider response text is saved. The server validates the selected option and observation before settlement. An expired hold releases available balance. Provider invoices, price versioning and refund reconciliation are separate unfinished work.

The model receives the authorized job slice up front. It can ask for more context using six read operations. These return the same job slice, matching-run comparisons, an observed join simulation, workflow resolution and matrix counts, current reusable call counts, or retry recovery observations. The latter two cannot establish downstream coverage or an intervention outcome. The client caps a case at three model turns, two rounds with up to three tool calls each, 64 KiB of outbound JSON, 12 KiB per response and 45 seconds. It disables redirect following. A protocol is generated from the selected probe for human review. No model call can write a workflow, open a PR or run an experiment.

Recent history joins same-ID, same-path workflow observations and independently verified public callers in the last ten workspace scans. It does not sum overlapping snapshots. Installed backfills sample up to 16 workflow lists and interleave their runs with existing hints. A durable follow-up job enumerates completed runs across the 14-day window. It splits crowded time ranges, checkpoints its remaining work and reuses per-attempt job pages. Unavailable attempts, API ceilings and report limits can still omit evidence. Public scans checkpoint completed job pages, verify attempt identity and page digests before resuming, and store quota retry deadlines. PostgreSQL preserves these across restarts. Installed investigations show referenced workflow versions reported by GitHub when the target is still visible in the same workspace. The investigation also traverses literal upstream and downstream calls in accessible current definitions, including cycles. It does not reconstruct historical parentage from the flat runtime set. Historical ownership and global quota coordination across server replicas remain open.

### Draft changes and regression handling

In draft-pr mode, owners review an exact diff and base before approving delivery. Auto-pr mode grants standing automation permission. The installed-repository draft path regenerates the patch, reserves a unique branch and counts outstanding reservations against the repository cap. It compares the original workflow blob to the file at the resolved base before creating the branch. It stops on an existing branch, unexpected commit, moved base or inconsistent PR receipt. An unmatched reservation stays blocked. Inspect the exact remote branch, marker, base, tree and PR before any operator intervention. Never assume a timeout means no remote effect occurred.

The signed monthly amount is the change in median gross run cost projected at observed post-merge volume. Workload composition and unrelated changes can affect the result. A recorded per-run increase blocks further draft reservations for the affected workflow. Previous projections that had already been clamped to zero have not been recomputed. The worker revisits unmeasured windows at startup and hourly. After an ambiguous PR creation, the writer searches for a unique exact signed receipt during the same call. After restart, a worker checks staged receipts against a unique open draft with matching signed commit, parent, author, branch and body digest. It stores the PR and finding transition atomically. Branch-only failures before staging, missing or edited remote PRs, approvals for other GitHub effects and unfreezing still require intervention. An eligible merged change can be reversed from Savings using an owner-reviewed signed draft. TrimCI does not merge it.

Use `go run ./cmd/trimci rollback-diff known-good.yml applied.yml ci.yml` to inspect a local inverse proposal. Supply the current workflow as the third file. The command rejects drift and leaves files and the remote repository unchanged. The operator must verify the provenance of all three files and review the proposed change.

### Controlled measurement

Use `go run ./cmd/trimci measure testdata/paired-trial.json` to evaluate a synthetic trial. Set the sample count, lower-is-better endpoint, material margin, tolerable loss and budget before collecting the real observations. A block identifies an independent change. Repeats within the same block count once after taking the median paired difference. Preserve failed and incomplete arms. Use `passed` only after independently checking parity and secondary constraints. Use `failed` for a parity violation and `regressed` for a proven secondary regression. Missing evidence keeps a result inconclusive.

The exact median interval requires at least six independent blocks. A strict lower bound above the margin supports improvement. An upper bound below the negative loss tolerance supports regression. Net cents are computed only when supplied with both spend and a separately reconciled signed gross difference. The separate run-trial and reconcile commands support trusted local execution and isolated itemized billing exports. Operators must certify harness behavior, source completeness, allocation and invoice provenance. Savings accepts GitHub usage JSON and displays repository-level net charges across complete 14-day windows around each merge. Missing dates suppress comparison. Automatic invoice retrieval, causal attribution and ongoing verification across every repository remain open.

## Local checks and release blockers

Run `uv run scripts/verify-local.py` with Go, Node 22, npm, uv and installed web dependencies. The database is disposable. The script checks vet, race tests, PostgreSQL, a two-cluster backup and restore drill, corrupt archive rejection, design fixtures and mutations, lint and the production build. Live GitHub and provider calls are mocked in the relevant tests.

Production qualification additionally requires live provider evaluation on locked holdouts, a controlled installation with approved effects, failure and restoration drills, operational load evidence, independent billing reconciliation and measured rollout and reversion. The local checks alone do not authorize release.
