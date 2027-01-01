# 2 · Data, collection and recovery

[Production LLD](README.md) · [HTTP contract](experience.md) · [Analysis](analysis.md) · [Database model checks](contracts.sql)

## Identity is the first migration

The current [teams service](../../../../internal/teams/service.go) has `Repos[repoID] = workspace`. [001](../../../../internal/store/migrations/001_init.sql) keys repositories by GitHub ID. The public handler sets installation zero and upserts that row. [Scope.Valid](../../../../internal/investigation/evidence/types.go) requires a positive installation. Removing that check alone would neither isolate two public imports nor protect installed configuration.

Introduce an immutable binding generation `B = (workspace_id, binding_id, epoch)`. A stable binding is unique by workspace, GitHub host, numeric repository ID and mode. One generation names one verified identity and authorization interval. Resolve `B` inside the service, never from request parameters alone. Rotate on unlink/relink, visibility, transfer, slug or installation change, suspension, selection removal or policy narrowing. Membership changes also bump a workspace access version, invalidating affected projections, tasks and cursors. A new grant cannot reactivate old content.

- **Public** has a null installation. Its gateway can only read verified public metadata, Actions data and bounded public files. Use unauthenticated access or a separately configured public-only credential with no private access, never a session token with wider privileges. Revalidate host, numeric repository, visibility and canonical slug before publication and external processing. A disappearing or private repository fails closed. No token or approval is inherited on conversion.
- **Installed** requires a positive active installation and selected repository verified against GitHub. Keep one active controlling workspace per installed repo under the existing ownership policy. Reject conflicting control without identifying the other workspace. A public binding for the same repository has independent configuration, findings and grants.
- **Access freshness** uses event invalidation plus background verification. Proposed maximum age 5 minutes for served data, 60 seconds for model admission, direct fresh verification immediately before a GitHub effect. An expired grant denies content, showing revalidation pending to authorized workspace managers. No GitHub fetch inside a report GET. A member with an expired but still selected binding can request a rate-limited verification through `POST /bindings/{id}/revalidate`. This does not start a paid scan. Keep the revocation-delay window explicit. Stop revalidation for idle public bindings and require explicit revalidation after expiry. Count revalidation against quota. A confirmed loss revokes immediately. A transient outage suspends access until verified.

## Persistence contracts

Use [ordered migrations](../../../../internal/store/migrate.go), `pgx` transactions and FK constraints. The proposed additive tables leave 001 and 002 intact. Every key with `B` includes all three columns with a composite foreign key. Every identifier in a child reference includes its parent scope. Global GitHub identifiers alone cannot select customer records. Use UTC `timestamptz`, positive `bigint` provider IDs, typed states with CHECK constraints, bounded JSONB for versioned payloads and integer micros for money.

| Migration group and relation | Key, data and invariant |
|---|---|
| 003 · `repo_binding`, `binding_epoch` | Stable binding key and unique tuple above. One open generation per binding, `mode=public ⇔ installation_id IS NULL`, verified metadata, policy version, observed visibility, verified_at, revoked_at. Partial unique control index for live installed bindings. |
| 003 · `request_receipt`, `scan`, `scan_stage` | Unique request tuple from [HTTP](experience.md). Scan keyed by workspace and prefixed ID, creator, canonical input digest, requested time range, state, version, deadlines and optional `B` until validation. Stage key scan, workflow or inventory, stage. Store counts, cursors, retry time and error code. |
| 003 · `delivery_intent`, `job_queue` extensions | Delivery key host, App, delivery ID. Store type, payload digest and minimal typed IDs. Unique job intent, lease epoch, worker ID, lease deadline, retry class. Index available kind/run time and running deadline separately. |
| 004 · `workflow_version`, `finding_version`, `cache_observation`, `pr_projection` | `B` and immutable repo-local identity plus capture version. Unique workflow path within a tree, scoped finding fingerprint, dated cache quota source and PR head. Public scans can never replace the installed files, cache or finding rows keyed by bare repo in 001. |
| 004 · `discovery_window`, `discovered_run` | `B`, scan, workflow, UTC bounds, split lineage, page, expected count, terminal cursor and completeness reason. Unique run per scan/workflow with max observed attempt and state. |
| 004 · `attempt_build`, `collection_page` | `B`, workflow, run, attempt, fetch generation and page ordinal. Record expected count, next ordinal, digest, ETag, capture time, completeness, parser version. Each page and its normalized job rows commit together. |
| 004 · `attempt_version`, `job_fact`, `step_fact` | `B` and immutable attempt version, unique workflow/run/attempt/content digest. Child keys job ID then step ordinal. Status, outcome, timestamps, origin, assignment, runner image/class, boundary provenance, derived roles and anomalies. Count a physical execution once per version. |
| 004 · `snapshot`, `snapshot_member` | `B` and snapshot ID. Window, as-of, watermarks, algorithm, policy, source and pricing versions, sorted manifest digest, publication state, expiry. One exact attempt version per workflow/run/attempt. Index scope/workflow/as-of descending. |
| 005 · `source_fact`, `invocation`, `gate_snapshot` | `B` and revision/path/parser, call instance, or observed governance ID. Store provenance and contracts from [analysis](analysis.md). Reverse index on visible callee binding/revision/path. Cross-binding edges require a same-workspace grant on **each** endpoint. |
| 005 · `report`, `report_input`, `citation`, `disposition` | Root `B`, report ID and immutable version. One input row per participating binding and snapshot, same workspace. Publish within the transaction that verifies the root and complete list of dependencies against a sorted manifest digest. A missing input row invalidates the report. Audience digest and access version, goal, ranking version. Citations reference exact fact and projection. Disposition includes actor, target, reason, expiry and material digest. |
| 006 · `workspace_policy`, `ai_case`, `model_call`, `decision` | Workspace policy version and model profile. Root `B`, report, candidate, question, cache digest, request actor, auth version, state, deadlines. Call ordinal, provider ID, usage, outcome. Unique accepted decision per case. |
| 006 · `credit_account`, `credit_event`, `reservation` | Workspace account row, balance and held amounts. Unique external event or semantic transaction key, immutable deltas, original ledger reference. One reservation per chargeable operation. Separate provider spend and customer credit units. |
| 007 · `rule_gate`, `experiment`, `approval` | Rule/operation/version, verdict, scope, evidence digest, signer and expiry. `B` and plan revision, exact inputs, baseline, metric and caps. Approval key includes actor, digest, operation and expiry. |
| 007 · `effect_intent`, `effect_step`, `effect_receipt`, `open_draft` | Stable intent and step ordinal, conditional leases, request digest, reconciliation marker, remote IDs and expected postconditions. Independent active and open guards across generations. See [delivery](delivery.md). |
| 008 · `trial_arm`, `contract_result`, `outcome`, `price_version`, `billing_line` | `B`, experiment revision, pair, arm and execution. Distinct attestation IDs, failure states, signed metrics, units, uncertainty and confounders. Dated SKU provenance and scoped statement revision. |
| 008 · `audit_event`, `purge_task` | Workspace, opaque operation reference and sequence. Actor reference, timestamp, transition and reason code. No source content. Durable deletion checkpoint including caches and backups. |

The [SQL exercise](contracts.sql) isolates the highest-risk relationships and transitions. The table list above is the full implementation boundary. Test all migrations on an empty database, a copy of both existing schemas, interrupted migration and repeated startup.

## Service interfaces and transaction rules

```go
type BindingKey struct { Workspace, Binding string; Epoch int64 }
type Lease struct { JobID, WorkerID string; Epoch int64; Until time.Time }

type UnitOfWork interface {
    Within(ctx context.Context, fn func(context.Context, Tx) error) error
}
type CollectionStore interface {
    CommitPage(ctx context.Context, lease Lease, page ValidatedPage) error
    Publish(ctx context.Context, lease Lease, input ManifestInput) (SnapshotID, error)
}
type Access interface {
    Authorize(ctx context.Context, actor Actor, action Action, refs []BindingKey) (GrantSet, error)
}
```

For every read, pass the complete authorized binding keys to scoped queries inside one read transaction. A missing contributing input invalidates the projection. Pin snapshot membership until expiry. Return only the new opaque ID if a narrower authorized projection exists. A changed policy must not leak data via old digests, denial messages, export sizes or the cache.

`Tx` exposes typed ports for grants, receipt, ledger, queue and business mutations on **one** `pgx.Tx`. A calling service that opens a second transaction breaks atomicity. Lock in stable order by workspace, accounts, binding IDs, aggregate, intent, job. Use unique constraints for races. Retry deadlocks/serialization failures at most three times with jitter around local transactions only. Never perform remote I/O holding database locks. Use the same clock and transition rules under one memory mutex with copy-on-write rollback for tests.

### Acceptance and dispatch

1. **Public scan** validates syntax, permissions and rate limits, then inserts receipt, unbound scan and validation job atomically. No charge. The worker resolves identity and attaches a verified binding using a unique insert or re-read. It never calls the current global `teams.Bind` for a public repo. Coalesce collection by verified binding, effective window, goal and policy. Cancel only that requester's subscription unless no authorized subscribers remain. Keep AI consent and billing specific to each request. Preserve every authorized receipt.
2. **Installed scan** takes a binding, checks access, reserves the quoted scan price once, creates scan and job in the same transaction. Scheduled repair and webhook observation have no second user charge. See [billing rules](ai.md).
3. **Webhook** verifies body bound, signature and allowed event/action before decoding. Insert receipt and all derived job intents in one transaction. A matching duplicate returns 2xx, a mismatched digest alerts and quarantines. Database failure returns 503. Acknowledge after commit, target under 2 seconds. Fan out via current installed bindings only. A delivery is a hint, never authority.
4. **Worker** claims a due row with `FOR UPDATE SKIP LOCKED`, increments epoch, marks running and sets a 60 s lease. Renew every 15 s. Compare job ID, worker, epoch, running state and unexpired database time on heartbeat, page commit, publication, fail and complete. Zero rows means lost ownership. Roll back related writes and cancel the context. A delayed worker may observe a late response but cannot publish it.
5. **Expiry** requeues safe reads. For model or GitHub sends use the separate sending record. Expired sending becomes unknown and enters reconciliation only. Paused quota work resumes at reset without consuming the transient retry count. Retry transport/5xx read errors up to five attempts, full jitter with exponential cap 60 s, then record a gap or dead letter. Do not retry malformed requests, revoked access or unsupported inputs.

## Enumeration and recovery algorithm

1. Resolve identity with a minimal repository lookup. Fetch paginated workflow inventory, including historical workflow IDs referenced in the window. Reconcile repository-level runs with the inventory for deleted/renamed workflows. Preserve IDs and old paths separately. Prioritize the requested workflow, then active PR workflows, then round-robin remaining ones per principal.
2. Freeze `[created_from, created_to)` in UTC. Default 14 days, maximum 30. Encode GitHub's inclusive filters at second precision, overlap boundaries and deduplicate before applying the exact local interval. Split any saturated filtered interval at the midpoint until unsaturated. At a one-second saturated bucket mark `discovery_truncated`. A terminal empty response is different from unavailable data.
3. Enumerate every run and attempts `1..run_attempt`. Fetch `GET /repos/{owner}/{repo}/actions/runs/{id}/attempts/{n}` and `…/attempts/{n}/jobs?per_page=100&page=k`. Verify identity, status, run boundary, count, next cursor, unique job IDs and job attempt. Treat absent status or count as unknown. Never replace a missing attempt with latest jobs.
4. Commit every sanitized page, receipt and cursor with its lease. Same page and digest is a no-op. On changed totals, duplicate IDs across pages, broken links, scope drift or conflicting terminal facts, quarantine that build and restart at page one under a new fetch generation. On resume verify attempt identity and prior page version. Do not mix generations. Re-read terminal metadata before sealing.
5. Finalize each reconciled build as an immutable version. Keep terminal facts monotone. Out-of-order queued events cannot erase completion. A contradictory terminal event freezes that attempt until fresh reconciliation. Redacted fork/unknown counts remain separate. Publish a partial snapshot with explicit missing pages when bounded work ends. Never union legacy and new rows for the same attempt.
6. In repeatable read, freeze enumeration and select immutable versions and applicable source, gate and price IDs. Validate membership counts, independent timing issues and authorization. Commit manifest, report work and publication pointer together. Use stable ordering by creation time, run, attempt, job and step. Subsequent events produce new manifests sharing unchanged versions. A stale worker cannot advance a pointer past a newer high-water mark.
7. Run a repair scheduler for installed bindings every 15 minutes with a 2-hour overlap, plus a daily rotating sweep of the full retained window and known nonterminal runs. Reruns may update old runs outside a creation-time overlap. Revisit known IDs, consume events and reconcile failed delivery history where authorized. Reconcile missing page ordinals first. Public collection is demand-driven, with bounded retries for accepted scans. No permanent subscription from pasting a slug.

**Limits and disclosure.** Start at 200 attempts per workflow and 20,000 job observations per materialized analysis batch. Continue by keyset across batches, preserving totals and exact medians over the entire eligible set before claiming full coverage. Cap per interactive scan at 2,000 attempts, 200,000 jobs, 30 minutes elapsed or the lower principal quota. On exhaustion publish partial, preserve cursor and offer continuation. A larger collection is a sequence of explicitly bounded jobs with the original window. A report is scoped to its captured window and watermarks. It cannot prove the absence of upstream deletions.

Serialize GitHub calls per credential bucket, coordinate reservations across workers and leave 20% of known remaining capacity for fresh events and access checks. Enforce separate workspace and public-IP budgets. Respect `Retry-After`, primary reset and secondary cooldown. On missing headers use conservative limits and backoff. A request rejected for permission cannot be treated as zero workflows. Persist cooldowns across restarts. Conditional GET reuse requires identical authorization and resource version.

## Lifecycle

Default raw log retention zero. Parse bounded allowlisted signals in memory, scrub before persistence and discard bodies. Retain sanitized facts, decisions and manifests 30 days by default. Pin approved evidence until the declared comparison deadline only within tenant policy. Longer experiments need explicit retention approval first. Keep minimal content-free audit and financial records under the applicable retention schedule.

On revocation atomically close the generation, deny further reads/exports, cancel pending work, revoke approvals and detach from current pointers. Invalidate all dependent cross-repository reports and model cache entries, including reverse edges. Purge derived material and references before parents within 24 hours as a proposed operational target. Preserve only opaque unresolved receipt guards and necessary financial records in a separate access-controlled ledger. No content-bearing FK may delay revocation. Reconcile in-flight sends only through permitted channels. Restore procedures replay deletion tombstones before reopening access.
