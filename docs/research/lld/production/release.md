# 6 · Build order and release contract

[Production LLD](README.md) · [Review and runnable checks](review.md) · [Existing standards](../../../../ARCHITECTURE_AND_STANDARDS.md) · [Existing operations guide](../../../OPERATIONS.md)

All items below are required to complete this design. The order is an engineering dependency order. Intermediate merges do not redefine the product. Numbers for capacity, cost and service levels are proposed targets to validate in the deployment environment.

## Implementation backlog

| ID | Depends on | Owner and deliverable | Exit evidence |
|---|---|---|---|
| 01 | — | Backend and QA freeze the three research fixtures, current v1 response tests, side-effect inventory, v2 schemas, typed errors and authorization matrix. | Failing tests demonstrate the public wait, workspace collision, unknown PR price and stale queue completion. Record current p50/p95 by stage with synthetic and authorized traces. |
| 02 | 01 | Platform adds 003, scoped binding generations, method-level grants, transaction ports and queue fencing to both stores. | Two public imports and one installation coexist. Removing any grant invalidates affected reads and sends. Stale workers cannot publish. |
| 03 | 02 | Backend adds atomic receipt/intent, webhook dispatch, public validation, independent workers and scan status API. | Kill at each transaction boundary. Durable receipt or no accepted request, no orphan permanent “scanning” state. |
| 04 | 03 | Web ships immediate navigation, scan status, cancellation, retries and separate binding selector in Overview and Performance. | Browser test with a 25 s upstream delay, reload, background tab, competing response, team switch, 429 and complete empty scan. |
| 05 | 02, 03 | Data adds 004, per-workflow windows, attempts, resume, reconciliation, immutable manifests, quota coordination and cleanup. | Recover 101 jobs, filtered saturation, old rerun, changed terminal page and dropped webhook. Match memory, SQL and API counts. |
| 06 | 05 | Analysis adds 005, provenance, effective required checks, reusable calls, build facts, reverse dependency index and owner resolution. | Exact, unresolved and revoked cases match [analysis](analysis.md). A missing renderer never becomes a historical attribution. |
| 07 | 04–06 | Product and analysis wire ranked reports, drill-down, alternatives, live PR comparison, feedback, exports and shared-owner views. | Reproduce three reference outcomes and both rounding examples. No hidden consumer, guessed price or required-green claim. |
| 08 | 02, 03, 06 | Payments and platform add 006, workspace AI policy, ledger conversion, reservation, provider exposure and billing reconciliation. | Concurrent last-credit requests, cancellation, crash, duplicate Stripe event, late provider result and refund preserve one balance. |
| 09 | 06–08 | AI and backend implement the [case worker](ai.md), five tools, versioned prompt, semantic validator, bounded transport and all legacy model adapters. | Zero network on GET. Mock requests prove bounded inputs, tenant isolation, rejection, cancellation and deterministic fallback. |
| 10 | 09 | Web and evaluation add manual and automatic modes, cost/status UI, blinded evaluation harness, locked holdout and per-profile release verdicts. | Both public and installed cases show whether AI ran. Publish the actual paired comparison, costs, safety outcomes and reproducible version bundle. |
| 11 | 06–08 | Platform adds 007, durable rule decisions, split writer, unique intent slots, receipts, reconciliation and kill switches. Convert every legacy effect route. | No direct write capability in API/model/collector. Simulated remote success followed by process death produces one identified result or blocked uncertainty. |
| 12 | 07, 11 | Compiler and product implement typed operations, protocol catalog, contract equivalence, approval, cap reservation and experiment UI. | Exact reviewed change under an installed grant. Each forbidden mutation is rejected. Unknown evidence gives a manual protocol. |
| 13 | 08, 12 | Measurement adds 008, matched workload harness, negative controls, signed outcomes, billing reconciliation and post-merge monitoring. | Improved, negative, inconclusive, stopped, lost-control and confounded examples all retain costs and denominators. |
| 14 | 10, 13 | Product completes per-consumer rollout, reversion, owner digest, outcome feedback to the investigator, accessible interaction and historical migrations. | Exercise one pinned consumer, one moving ref and a revoked caller. Verify regression freeze and an approved inverse diff without automatic fan-out. |
| 15 | 14 | Operations and QA run load, failure, recovery, access, deletion, provider and controlled GitHub integration suites. Publish operations and support procedures. | Every release gate below has recorded proof for the candidate build. Unsupported integrations expose an explicit capability reason. |

**First code change** — Add a fake gateway that blocks metadata lookup. Assert `POST /api/v2/scans` returns a durable receipt before the gateway is released. In a second workspace submit the same slug, with an existing installation for that GitHub ID. Verify neither public scan can change the installation, issue an effect, debit a credit or read the other scan. Restart the worker after the first stored page and complete the same receipt. This test forces the correct binding, queue and UX boundaries.

**Dependencies during development.** Use stubbed authorization, current fixture DTOs and a fake payment adapter for local contract tests while dependent components are in progress. Items 03–04 expose only local test routes until the scoped storage in 05 is ready. Installed paid admission requires 08. Live PR comments require 11. Model buttons require 09–10. Read-only findings and UI composition can be tested without any production side effects.

## Cutover and compatibility

1. Record counts and digests of selected repositories, credits, pending refunds, open PRs, existing queued work and evidence epochs. Back up and rehearse restore. Inhibit old automatic writes at the credential boundary before introducing new pathways. Keep existing read-only views working.
2. Apply additive migrations in order with bounded lock timeout and schema lock. Split expensive backfills into resumable batches by stable IDs. Use separate concurrent index creation outside a transaction if necessary, with validation and restart handling. Exclude mixed old/new workers from new queue kinds through explicit version capability or distinct queues.
3. Map existing installed rows only where workspace, repository and active installation agree. Public installation-zero records require fresh public verification. Conflicts and orphaned data stay quarantined. Backfill scoped workflow, finding, cache and PR projections. Legacy observations without provenance remain provisional. No fabricated epochs, successful comparisons or inferred approvals.
4. Cut over all monetary writers together. Pause new charge admission, durably spool verified inbound payment events, drain or reconcile open claims, import team balances and immutable transaction references, compare balances and unique keys, then switch the single writer and replay the spool idempotently. Route legacy APIs through it. Keep a compatibility read projection, never two independent ledgers.
5. Dual-compute reports on identical frozen fixtures and compare by scope, denominator and exclusion. Split known differences from regressions. Switch read paths only after parity on supported facts. Migrate existing feedback with verifiable origin or label it historical. Retain v1 reads during the announced compatibility window. Redirect obsolete mutations to a reviewed flow or reject them explicitly.
6. Enable the production capabilities after the associated tests pass. Remove dependency on workspace allowlists for normal authorized public and installed reads. Keep operator stops for collection, AI, charge admission and writes. Independent workspace policies control cost and external activity. A completed release includes a qualified model profile and the approved experiment lifecycle.
7. On rollback stop admissions and sends first. Let safe workers drain. Mark unresolved remote and provider calls for reconciliation. Roll back to the compatible reader/API with the new authorization, writer interlocks and ledger retained. Never restore v1 public global upserts or unguarded effects. Preserve all receipts, grants and deletion records. No destructive downgrade.

## Runtime quality and observability

Use the existing `obs.StartSpan` and `apperr.Wrap` conventions, `context.Context` first, validated Go enums and exhaustive switches. Return typed errors with retry class, safe client message and wrapped internal cause. At worker and HTTP boundaries recover panics, emit sanitized failure events, close resources and transition work through the lease-aware failure handler. Inside services return errors explicitly and cancel sibling tasks when their inputs become invalid. In React use try/catch/finally with abort-aware requests, scoped error boundaries and recoverable retry controls. Never swallow a collection, refund or authorization error.

Use prefixed request, scan, job, report, case, plan and effect IDs. Correlate by opaque IDs in restricted structured logs. Record function, parent span, stage, state transition, latency, retry number, typed failure reason, lease epoch, counts, model/profile version, bytes, usage and reconciliation result when applicable. No secrets, URLs with query strings, raw provider errors, source text, command arguments, prompt content, job names or hidden repository data. Use low-cardinality labels for global metrics. Keep object IDs out of Prometheus labels.

| Signal and proposed target | Operator response |
|---|---|
| Scan acceptance p95 ≤500 ms, p99 <2 s with a healthy local store. Status GET p95 ≤300 ms. | Investigate locks, excess dashboard work or remote calls on admission. Expose queue delay separately. |
| Webhook commit p99 <2 s. Oldest runnable item <60 s under planned capacity. | Check saturation, lease churn and commit failures. Prioritize fresh events and run repair. |
| First usable report p95 <30 s on the fixed small fixture with simulated healthy GitHub. | Measure end-to-end separately for live, throttled and partial scans. Publish actual fraction reaching useful evidence. |
| 99.9% monthly availability for authenticated status and existing report reads. | Count internal 5xx and deadlines against the objective. Track access-stale and upstream-degraded rates independently. |
| Coverage, mapping gaps, page conflicts, endpoint certainty, missed attempts, throttle pauses and reconciling age | Alert on sustained deviation from the recorded baseline. Keep affected reports partial. |
| Provider timeouts, rejected decisions, abstentions, fallback rate, hold age, spend and usefulness lift | Disable the affected profile on unauthorized output or budget drift. Reconcile unresolved calls. |
| Duplicate effect, tenant exposure, incorrect charge, lost required behavior or unexplained ledger imbalance | Immediately stop affected sends/charges, invalidate exposure, preserve minimal audit records and escalate. Reopen only with a verified fix and incident review. |

Start capacity tests at 100 simultaneous scan submissions from 20 workspaces, 1,000 concurrent status readers and two independent worker processes per active role. Exercise a 200,000-job scan alongside small tenants and a 24-hour quota/recovery soak. Assert bounded memory, no unbounded goroutine or request growth, fairness, archive cleanup and query plans using scoped indexes. Report fixture, hardware, connection pool size, request distribution, p50/p95/p99, error and throttle rates. Scale admission and concurrency from these observations. Do not advertise unmeasured targets.

Use encrypted backups, point-in-time recovery and independent retention of revocations, financial and unresolved-effect references. Proposed recovery targets are ≤15 minutes of ordinary data loss and ≤2 hours to restore read service. If the database was restored behind a remote effect, assume uncertainty across the missing interval. Reconcile before enabling sends or billing. Restore exercises must verify deleted content stays inaccessible, unresolved sends cannot repeat and previously revoked users cannot regain access.

## Mandatory acceptance suites

| Suite | Required tests |
|---|---|
| Access | Public versus installed same ID, admin versus viewer, membership and visibility rotation, actor substitution, inaccessible child, export and cache reuse, stale cursor, expired or forged authority, public-to-private during AI |
| Collection | Empty repo, no Actions permission, >40 workflows, >100 jobs, >1,000 filtered runs, reordered pages, missing attempts, inherited intervals, equal timestamps, cancelled, inverted, unknown conclusion, clock skew, 410, crash and repair |
| Analysis | Literal and dynamic matrices, duplicated labels, skipped conditional branches, alternate critical path, unresolved PR tree, external producer, check/status collision, merge queue, scripts, independent checkout, cyclic and diamond calls |
| Economics | Zero credits, last-credit race, retries, chargeback, duplicate payment, missing price, free public versus larger runner, changed SKU, 61→59 and 59→44 seconds, duplicate exports, negative signed results |
| AI | Secret canaries, hostile repository input, wrong target with valid ID, fabricated citation, wrong probe, unsupported metrics, malformed JSON, timeouts, budget exhaustion, stale policy, disabled model, cross-tenant setting, refusal, unknown outcome |
| Effects | Disabled rule at retry, changed head, expired approval, active slot after grant transfer, multiple workers, crash before/after send, conflict, duplicate marker, open and closed draft, unauthorized checkbox, safe rollback |
| Verification | Equal counts but changed test IDs, missing negative-control failure, altered threshold, missing upload, lost skip semantics, slower cache, tiny sample, censored failures, environmental drift, early manual merge |
| Browser | Desktop/mobile, keyboard and screen reader, initial public click, immediate progress, partial report, refresh, zero credits, AI success/failure, evidence drill-down, approval, outcome and rollback |
| Operations | Schema upgrade, interrupted replay, resource saturation, backup/restore, tenant purge, provider outage, upstream throttling, stale leases, degraded mode, secret rotation and revocation during in-flight work |

Run Go race and vet checks, PostgreSQL integration tests, migration/reload parity, Node 22 lint and build, browser end-to-end tests, replay contracts and local link checks in CI. Stub network and clocks for deterministic suites. Isolate authorized live integration tests in controlled repositories with explicit run/spend caps, protected fixtures and independent cleanup verification. Never use FastAPI or other third-party public projects for a write test.

## Release evidence

- [ ] Link each backlog item to merged code, passing tests and documented migration/rollback steps.
- [ ] Demonstrate public FastAPI discovery with honest unknowns, eligible AI, disabled AI and zero-credit states. Demonstrate an installed comparison independently.
- [ ] Verify exact accounting, ownership and privacy for shared workflows, including access loss and deletion.
- [ ] Attach the approved provider profile, safety fixtures and blinded evaluation results with confidence intervals, costs and holdout limitations.
- [ ] Show an approved controlled intervention, a preserved failing control, a measured benefit, a regression and an inconclusive outcome. Verify a reviewed rollback. A lack of improvement must never be reclassified as success.
- [ ] Reconcile at least one authorized paid statement at its supported granularity before enabling confirmed monetary claims.
- [ ] Exercise all effect routes, financial recovery, release stop controls and restore with no unauthorized or duplicate activity.
- [ ] Publish user-facing permissions, pricing, limits, troubleshooting, model-data policy and support escalation. Record service-level measurements and on-call ownership.

The system may operate with explicit capability restrictions for a tenant that withholds permission. A missing implementation, failed benchmark or unevaluated model profile remains open work at the product level.
