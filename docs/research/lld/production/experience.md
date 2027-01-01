# 1 · User experience and API

[Production LLD](README.md) · [Data](data.md) · [AI](ai.md) · [Delivery](delivery.md)

## Start, observe, recover

**Overview** accepts a GitHub slug or HTTPS github.com repository URL. Keep `parsePublicRepoSlug`, reject credentials, query strings, fragments, unexpected hosts and paths. Send a fresh idempotency key per intentional click, reuse it on transport retries, retain the entered slug and disable only the initiating control. The server validates locally, stores the request and enqueues validation before returning. No GitHub request, model request or dashboard build in the admission path.

```http
POST /api/v2/scans
Idempotency-Key: 3b3e5797-83b6-45fc-a8ac-7b33ef6cbf11
Content-Type: application/json

{"source":"public","repo":"fastapi/fastapi","days":14,"goal":"feedback","ai":"manual"}
```

```http
HTTP/1.1 202 Accepted
Location: /api/v2/scans/scn_example
Retry-After: 2
Cache-Control: private, no-store

{"scan_id":"scn_example","state":"queued","version":"1","binding_id":null,"repository":"fastapi/fastapi","ai":{"state":"not_requested","reason":null}}
```

**Navigation** goes directly to `/app/scans/[scanId]`, independent of dashboard refresh. Display “Checking public access” before a binding exists. Once verified, replace the route with `/repos/[owner]/[repo]/investigate?binding=…&scan=…`. Resolve from server-provided IDs in the active workspace. Preserve existing URLs. When public and installed views coexist, show an explicit badge and selector, prefer installed on a bare route and never transfer a command across bindings. An invalid or inaccessible explicit ID must never fall back to another view.

**Progress** uses one outstanding GET per active scan, 2 s initially, then 5 s after 30 s, capped at 15 s with jitter. Respect `Retry-After`, slow or suspend in hidden tabs, resume on focus. Reject responses older than the current version or from a previous workspace/request generation. Abort on unmount, sign-out or workspace change. Show elapsed time, last successful update, resumable throttle deadline and known counts per stage. After three transport errors keep the last observation marked stale and offer refresh. Terminal scans stop polling. AI and experiments have independent status requests.

```json
{
  "scan_id": "scn_example", "version": "8", "state": "running",
  "binding_id": "bnd_public", "repository": "fastapi/fastapi",
  "stage": "collecting", "updated_at": "2027-01-01T00:01:10Z",
  "workflows": {"seen": 12, "enumeration_finished": false},
  "attempts": {"discovered": 17, "complete": 8, "partial": 1},
  "report_id": "rpt_partial", "retry_at": null, "error": null,
  "ai": {"state": "not_requested", "reason": null}
}
```

| Scan state | What the user sees and can do |
|---|---|
| `queued → running` | Show stages `validating → discovering → collecting → resolving → ranking`. Parallel workflows can be in different stages. Use counts, never a fabricated percent. |
| `waiting` | Explain quota cooldown, transient upstream outage or worker retry. Persist `retry_at`. Resume the exact cursor. Permit cancel. |
| `complete` | Requested window accounted for at the declared discovery and job coverage. Display separate trust, source, rules and price coverage. Empty window is distinct from no workflow files. |
| `partial` | Show usable evidence, exact gaps and next repair. A bounded refresh creates a successor scan linked by `parent_scan_id`. Keep the original report immutable. |
| `failed` | No useful publication possible. Explain input error, unavailable access or exhausted transient attempts. Retry eligible errors or select the App for private repos. |
| `cancelled` | Stop future pages and model admission. Preserve earlier publications as dated, subject to current access. No resumption without a new command. |

Publish the first bounded report as soon as a workflow has facts. On reload display the newest accessible report for this scan, or the previous one marked with its date and scan ID. Never replace a complete historical report with an unlabeled partial. Display unknown counts as `—`, genuine observed zero as `0`. Use a polite live region, keyboard focus on the destination heading, text beside status icons, reduced motion and narrow-screen tables with readable row labels.

## Product surfaces

| Existing surface | Required behavior |
|---|---|
| Overview and sidebar | List installed and public bindings separately. Show one prioritized case per owner per selected goal, progress, evidence age and recent outcomes. Separate intentional work, dismissed findings and standards. No cross-workspace totals. |
| Repository / Performance | Workflow selector, goal tabs, conclusion, endpoint, numerator/denominator, coverage and gaps, linked executions, ranked alternatives, AI status, next measurement. No association of unsupported PR evidence to current files. |
| Issues and Workflow review | Preserve static rules, reviewed previews, explain and chat. Link to the relevant evidence when authorized. Standalone review and finding answers remain separately labeled and priced. |
| Shared dependencies | One owner, version cohorts and consumer rows, differences in inputs, obligations, tested and untested outcomes. Present only visible subgraphs. |
| Cache and Savings | Report observed hit/save/restore costs, quota provenance, scenario estimates, signed measured deltas, reconciled bills and unpriced work separately. Suppress aggregate totals combining unlike evidence. |
| Experiment | Side-by-side base and diff, approvals, extra runs and budget, controls, trial timeline, stopped reason, reconciliation and explicit rollback action. |
| Settings | Per-workspace model choice, allowed repositories, public-data consent, automatic mode, spend ceiling, retention and effect policies. Explain unavailable permissions without displaying secrets. |

An owner can acknowledge, dismiss as intentional, report a wrong target, request missing context or assign a case. Reopen on a changed material version or expiry. Acknowledge records a preference. Only a distinct approval command can authorize a remote operation. Offer a scoped, expiring, read-only JSON export of the report and cited derived facts for local tools, with the same permission check on every download. No model credentials, raw logs, hidden counts or executable commands.

## Access decisions

Every browser request uses an authenticated session and server-selected workspace. The separate [measurement endpoint](analysis.md#resolve-what-ran) uses workload identity. Resolve role and current repository grants for each referenced binding. Where access is narrower than the workspace, intersect membership, visibility, installation selection, per-actor permission and current policy. Authorize before filtering, joining, counting or constructing citations. Recheck before response. Issued references are identifiers only.

| Capability | Viewer | Member | Admin / owner | Additional constraints |
|---|---|---|---|---|
| Read reports, outcomes and export authorized facts | Yes | Yes | Yes | Current access to all contributing facts or recompute a permitted projection |
| Record feedback, propose a local experiment | No | Yes | Yes | Same-origin, current version |
| Request a paid AI case | No | If delegated | Yes | AI policy, visible price, credit and budget checks |
| Connect, import, scan, cancel, change workspace policy, import billing | No | No | Yes | Match current team management checks and applicable GitHub scope |
| Authorize effects or release a staged consumer change | No | No | Yes | Installed only, explicit repo authorization, required owner approval and current GitHub rights for the operation |
| Merge | — | — | — | Human action in GitHub only |

## Version 2 HTTP contract

Paths relative to `/api/v2`. Session cookie, same-origin checks on browser writes, strict content type, bounded JSON, reject duplicate keys, unknown fields, trailing values and invalid enums. Request limit 16 KiB except 5 MiB streaming billing imports. IDs including GitHub integers are opaque strings or positive decimal strings. Timestamps are UTC RFC 3339. Monetary values use integer micros encoded as decimal strings with currency. Durations have explicit units. Use `private, no-store` and request IDs throughout.

| Method and path | Input | Success |
|---|---|---|
| `POST /scans` | Public example above, or `source=installed` and `binding_id` instead of `repo`. `days` 1–30, `goal` feedback/compute/failure, `ai` manual/auto/off, optional workflow ID. Reject a mode exceeding policy. | 202 scan receipt |
| `GET /scans/{id}` · `POST /scans/{id}/cancel` · `POST /scans/{id}/retry` | Version on commands. Retry gaps or expired access after revalidation. | 200 status or 202 successor |
| `POST /bindings/{id}/revalidate` | Previously selected binding, normal session and version. Members including viewers may refresh verification of their own access. | 202 verification receipt, no scan or debit |
| `GET /bindings` · `GET /bindings/{id}/workflows` | Cursor, limit 1–100. Include disabled files and historical workflow IDs labeled as such. | 200 scoped page and capabilities |
| `GET /bindings/{id}/reports` | Optional scan, workflow and goal filters, cursor. | 200 authorized summaries, coverage and latest ID per selection |
| `GET /reports/{id}` · `GET /reports/{id}/{section}` | Section in `jobs, facts, consumers, export`. Opaque cursor for paged sections. | 200 immutable report or bounded records, AI availability and current-action eligibility in a separate envelope |
| `POST /reports/{id}/feedback` | Candidate, reason, optional permitted assignee, report digest. | 201 disposition with version and expiry |
| `POST /reports/{id}/investigations` | Candidate ID, question code `why_target, alternative, measure_next, consumers, prior_outcomes`, quoted price version. | 202 case, 200 current reusable decision |
| `GET /investigations/{id}` · `POST /investigations/{id}/cancel` | State, reason, decision, version, billing state and authorized citations. | 200 status or cancellation receipt |
| `POST /reports/{id}/experiments` | Candidate, optional validated decision, protocol ID, metrics and caps from [delivery](delivery.md). | 201 versioned plan or read-only manual protocol |
| `GET /experiments/{id}` · `GET /experiments/{id}/trials` | Include controls, estimates, comparison, approval state and any unresolved effect. | 200 plan or trial page |
| `POST /experiments/{id}/{command}` | `compile, approve, revoke, stop, request_review, propose_rollback`. Bind plan digest, intended operation and version. | 201 new revision/approval or 202 asynchronous receipt. Rollback always creates a new plan. |
| `POST /effects/{id}/reconcile` | Authorized operator, expected version, optional candidate remote ID for independent verification. | 202 read-back work only |
| `GET /outcomes` · `POST /bindings/{id}/billing-imports` | Scoped filters or validated usage document and provider period. | 200 page or 202 import receipt |
| `GET /settings/investigation` · `PUT /settings/investigation` | Allowlisted model profile, AI mode, scope, caps, retention and effects. | 200 policy version and effective capability reasons |

All browser mutations require `Idempotency-Key` (16–128 safe ASCII characters). Store workspace, actor, normalized operation/path, key and canonical payload digest for 30 days or the unresolved operation lifetime, whichever is longer. Include command version in payload digest. Same request returns its receipt after **fresh authorization**, even if the current version advanced. Changed payload under a reused key is a conflict. For new mutations to existing records require `If-Match` with the expected version. Compare and increment inside the transaction. Object and effect uniqueness outlive request-key expiry. Concurrent equivalent starts attach to the active matching work only when the caller can see it.

Page cursors are random server-side handles bound to actor, workspace, grant set, snapshot, filters, sort tuple and expiry, 15 minutes maximum. Use keyset pagination, 50 rows by default. Never reconstruct missing pages against “latest”.

```json
{"error":{"code":"stale_report","message":"The workflow changed. Refresh the report.","retryable":false,"request_id":"req_example"}}
```

400 malformed input, 401 expired session, 402 insufficient credits, 403 unauthorized action on a visible record, uniform 404 inaccessible or absent, 409 version/key conflict, 413 oversized input, 422 unsupported protocol, 429 local throttling with retry time, 503 unavailable admission or store. Upstream failures after acceptance become typed states on the receipt. A successful status request can describe failed work.

## Report and case envelope

```json
{
  "schema": "ci-report-v2",
  "report_id": "rpt_example", "binding_id": "bnd_public", "version": "3",
  "goal": "feedback", "state": "partial", "as_of": "2027-01-01T00:03:00Z",
  "coverage": {"window_complete": false, "eligible_runs": 8, "selected_runs": 10,
               "gate": "unknown", "pricing": "unknown"},
  "candidate": {"id": "cand_coverage", "endpoint_kind": "observed_join",
                "endpoint": "test-alls-green", "observed_last_input_runs": 8,
                "simulation": {"probe_seconds": 30, "median_effect_seconds": 30, "runs": 8},
                "citation_ids": ["cite_join", "cite_report"]},
  "net_savings_usd_micros": null,
  "actions": {"draft": {"allowed": false, "reason": "public_read_only"},
              "ai": {"state": "not_requested", "price_credits": 1,
                     "allowed": false, "reason": "insufficient_credits"}}
}
```

This example uses the controlled fixture and an illustrative zero-credit account. The server sends only permitted observations. `selected_runs` counts only the visible sample. `actions` is recomputed per viewer and excluded from the immutable report digest. Include immutable publication version and case identifiers in commands. An AI follow-up references the same report and has its own version, independent of report publication.

For weekly updates group **New regressions**, **Ready to verify**, **Adopted fixes** and **Still unresolved** since the owner's last visit. Deduplicate by source, version and cause. Require two consecutive matched observations to raise or clear routine slowdown notifications. An immediate safety stop always takes precedence. An in-app link resolves the user's current scope when opened.

## Existing clients

Keep v1 DTOs readable through the migration. Introduce v2 types in `web/lib`, replace the blocking submit in `web/app/(app)/app/page.tsx` and dashboard interval in [WorkspaceProvider](../../../../web/components/WorkspaceProvider.tsx) with scoped scan queries. Reuse [Performance](../../../../web/app/%28app%29/repos/%5Bowner%5D/%5Brepo%5D/investigate/page.tsx) and [WorkflowEvidence](../../../../web/components/WorkflowEvidence.tsx). Keep the old investigation as historical notes with input version, never as the current AI verdict. V1 mutations must use the new authorization and policy services before v2 writes go live. If a v1 request cannot supply the necessary approval, return a typed upgrade-required conflict with the review link.
