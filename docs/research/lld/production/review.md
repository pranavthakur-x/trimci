# Research, adversarial review and revisions

[Production LLD](README.md) · [Release criteria](release.md) · [Prior timing study](../../measurement-study.md) · [Prior cross-repository study](../../cross-repository-study.md) · [Reference implementations](../../reference-implementations.md)

This review separates source inspection, external platform contracts, offline experiments and unverified release requirements. It is a design self-review. No independent maintainer sign-off, model evaluation, paid workload or live GitHub mutation is claimed.

## What the earlier plan left open

The [original LLD](../README.md#7-execution-order) specified a read-only first release and sketched subsequent components. Its execution table stopped before durable collection, public imports, shared ownership, AI, experiments and remote delivery. The [earlier agent proposal](../../implementation.md) described the tools but left questions of admission, credit settlement, validation and UI unresolved. The [previous implementation plan](../../../implementation-plan.md) also included live PR pricing, a concrete cache use case and an outcome digest. Those obligations are included in this design.

The working tree already includes the migration runner, scoped attempt data, a classifier, timing replay and a gated evidence read. Repeating the original seven-day implementation table would recreate existing work and still leave the public FastAPI journey disconnected.

## Research decisions

| Evidence checked | Engineering consequence |
|---|---|
| [Workflow run listing](https://docs.github.com/en/rest/actions/workflow-runs) limits filtered searches. [Attempt-specific job listing](https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run-attempt) supports public reads. | Partition by time, reconcile attempt and job pagination separately and use a public-only adapter. Never infer complete history from the most recent repository sample. |
| [Webhook guidance](https://docs.github.com/en/webhooks/using-webhooks/best-practices-for-using-webhooks) describes the acknowledgment deadline and delivery identity. [Redelivery behavior](https://docs.github.com/en/webhooks/testing-and-troubleshooting-webhooks/redelivering-webhooks) leaves failed deliveries to the recipient. | Persist delivery and intent together, acknowledge promptly and repair independently. |
| [Rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) and [REST practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api) distinguish principal capacity, retry instructions and conditional reads. | Centralize quota admission. A public scan may need to return partial coverage even for a healthy repository. |
| [Active branch rules](https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch) include applicable inherited rules. [Required check behavior](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/troubleshooting-required-status-checks) distinguishes merge, head, skips and merge queues. | Keep classic rules, effective rulesets, app and SHA identity separate. Today's rules do not reconstruct historical enforcement. |
| [Reusable workflow reruns](https://docs.github.com/en/actions/reference/workflows-and-actions/reusing-workflow-configurations), [workflow context](https://docs.github.com/en/actions/reference/workflows-and-actions/contexts) and [OIDC claims](https://docs.github.com/en/actions/reference/security/oidc) distinguish workflow revision, attempt and callee. | Use run-specific references and authenticated provenance when available. An issuer-verified identity alone cannot attest to a test outcome. Never infer renderer identity from workflow bytes. |
| [Matrix syntax](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax), [cancellation semantics](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation) and [secure use](https://docs.github.com/en/actions/reference/security/secure-use) constrain safe transformation. | Expand bounded known matrices only. Check cleanup and failure semantics. Never execute project code inside the analysis service. |
| [Workflow edits](https://docs.github.com/en/rest/repos/contents#create-or-update-file-contents) have separate permission requirements. [Dispatch with the older REST contract](https://docs.github.com/en/rest/actions/workflows?apiVersion=2022-11-28#create-a-workflow-dispatch-event) and [the newer one](https://docs.github.com/en/rest/actions/workflows?apiVersion=2026-03-10#create-a-workflow-dispatch-event) differ on run receipts. | Pin and test adapter versions. On the older contract explicitly request run details. For the newer one parse the returned run identity. Never infer the run from its approximate timestamp. |
| [Runner pricing](https://docs.github.com/en/billing/reference/actions-runner-pricing), [billing categories](https://docs.github.com/en/billing/concepts/product-billing/github-actions) and [report fields](https://docs.github.com/en/billing/reference/billing-reports) distinguish job rounding, public larger runners and optional workflow paths. | Separate time, rounded usage, list price and billed net amount. Avoid step-level invoice attribution. |
| [PostgreSQL queue locking](https://www.postgresql.org/docs/16/sql-select.html#SQL-FOR-UPDATE-SHARE) permits skipped locked rows for competing consumers. | Use that mode for dispatch only. Snapshot membership requires a coherent read. A claim still needs an ownership generation on every later mutation. |
| [OWASP agent boundaries](https://cheatsheetseries.owasp.org/cheatsheets/LLM_Prompt_Injection_Prevention_Cheat_Sheet.html) and [agent evaluation methods](https://www.anthropic.com/research/demystifying-evals-for-ai-agents) address permissions, untrusted data, repeated trials and outcome grading. | Scope tools in code, check caller permissions externally, grade supported outcomes across repeats, and compare with deterministic evidence on the same cases. |
| [NIST randomized blocks](https://www.itl.nist.gov/div898/handbook/pri/section3/pri332.htm) explains separating nuisance variation from the intervention. | Pair by workload, environment and cache state and randomize order within a block. The exact median method, thresholds and caps are engineering choices in this LLD. |

## Measurements and design checks

### 1. Why the FastAPI screen can appear stuck

[The public handler](../../../../internal/web/github_connect.go) calls `FetchRepositorySnapshot` with a 12-second deadline before starting the scan, waits for the goroutine for up to another 12 seconds, and [the orchestrator](../../../../internal/ghapp/orchestrator.go) fetches the snapshot again. [Overview](../../../../web/app/%28app%29/app/page.tsx) waits for a dashboard refresh before navigating. [WorkspaceProvider](../../../../web/components/WorkspaceProvider.tsx) polls the whole dashboard every 2.5 seconds while scanning. These waits could contribute to the delay. A trace of the specific request would be needed to apportion it. A server restart can also lose the in-process goroutine. The revised contract removes both upstream waits from admission, persists progress and polls just the scan.

### 2. Same duration cut, different decisions

Re-ran [the original replay](../replay.py) and added a [separate rounded-minute calculation](verify.py) on the same eight same-repository FastAPI runs with 184 observed jobs. Shorten the same selected job by exactly 30 seconds per run. For a hypothetical minute-priced SKU, calculate the rounded duration before and after at the **job** level. Keep the inspected graph and other start delays fixed.

| Target | Total simulated job seconds removed | Median earlier finish of `test-alls-green` | Sum of hypothetical rounded minutes removed |
|---|---:|---:|---:|
| Coverage report | 240 | 30 s | 4 |
| Longest test leg | 240 | 17.5 s | 5 |
| Independent walltime benchmark | 240 | 0 s | 0 |

The best feedback target differs from the best rounded-usage target even though the duration cuts are equal. None of this establishes a realizable change, a required merge check or a monetary saving. The manually inspected PR mapping supports the fixture. It cannot substitute for production workflow provenance.

The retry fixture still yields 140 rows across seven attempts, including 44 earlier intervals totaling 7,185 s, two fresh retry intervals totaling 558 s and 5,736 s of unassigned cancellation exposure. Counting all returned retry intervals would inflate this sample by about 13.88×.

### 3. API feasibility

Thirty workflows with 20 single-attempt runs each require at least **1,200** requests for named attempt metadata plus a single jobs page per attempt under the proposed collector. This excludes inventory, run lists, source, rules, verification and retries. At the documented unauthenticated 60 requests per hour per originating IP, those calls alone consume 20 full hourly quotas. The earlier 600-call estimate covered job pages alone. Prioritize the selected workflow, publish partial coverage, reserve capacity and provide an explicit continuation. Do not promise immediate repository-wide completeness.

The [locked Go client](../../../../go.mod) is `go-github/v88`. Its installed source defines a default `2022-11-28` REST version, supports `ReferencedWorkflows`, and exposes `ReturnRunDetails` for workflow dispatch. Verify the effective header on the wire. Explicitly handle a missing receipt, unsupported contract or transport timeout as an uncertain result. Gate adapters by [supported API version](https://docs.github.com/en/rest/about-the-rest-api/api-versions).

### 4. Database and decision contract checks

Ran the following from the repository root. The Python checks use pinned inline dependencies. The database script starts a disposable local PostgreSQL instance, loads the two existing migrations and the isolated design schema, then stops the instance. It does not use an application connection string.

```sh
python3 docs/research/lld/replay.py
uv run docs/research/lld/production/verify.py
uv run docs/research/lld/production/verify_db.py --mutations
```

- [Decision tests](verify.py) validate the example against [the schema](decision.schema.json), exercise case-specific compatibility and reject 15 modified proposals, revoked access and duplicate keys. The verifier models the FastAPI case only. The production verifier must cover every catalog entry and the entire grant lifecycle.
- The median examples reject an insufficient five-block result, cover the first finite six-block interval, verify the one-based order statistic and preserve a regression and an inconclusive mixed result. A finite interval alone cannot establish power.
- [PostgreSQL 16.2 exercise](verify_db.py) checks two public workspaces and an installation on the same GitHub ID, cross-workspace references, grant rotation, two competing last-credit holds, concurrent capture, release and late charge, expired claims, racing sends, revoked owners and an unresolved draft across workspace transfer.
- Four temporary changes each produced the expected failure. Removing the lease generation allowed a reused worker identity. Narrowing a physical-repo guard by workspace allowed a second intent after transfer. Removing the settlement condition allowed concurrent double capture. Ignoring a revoked input left a stale report visible. The unmodified contracts pass. No real provider or GitHub writes were exercised.

## Critique and corrections

| Challenge raised during review | Revision incorporated | Remaining release test |
|---|---|---|
| “Just let installation zero pass the existing check.” | Separate public binding with null installation, scoped storage, canonical identity and no writer. | Same slug in two teams and one installed repository, including rename and private transition |
| “Return 202 after the public probe.” | Move validation itself behind a durable receipt. Show the pending slug before a binding exists. | Block the gateway and prove the HTTP response completes first |
| “One source snapshot should be enough.” | Freeze all input bindings and their epochs. A lost secondary grant invalidates the whole derived response. | Revoke one caller during an in-flight model call and inspect every cache and export |
| “A valid citation means the model is grounded.” | Require inspected facts for the exact target, mechanism, probe and obligations. Render values in Go. | Valid ID from a different candidate, misleading alternative, incompatible measurement and forged tool call |
| “Refund on any error.” | Distinguish provider uncertainty, internal exposure and customer settlement. Add a second unrelated hold to test double capture even when the account remains nonnegative. | Kill workers after external acceptance, local persistence and settlement, with a simultaneous chargeback |
| “The worker ID is enough.” | Check epoch separately, including when the next claimant reuses the worker ID. | Multi-process expiry during publication and remote send |
| “A draft is harmless until merge.” | Budget branch creation, pushes, comments, dispatch and PR creation separately. Record independent receipts and keep the open guard across transfer. | Real authorized repository with push and PR triggers, moving base and ambiguous response |
| “A winning median proves success.” | Require paired blocks, bounds, parity, negative controls, secondary limits and signed post-merge tracking. | Lost failing control and a faster but more expensive candidate must fail their declared guards |
| “Passing a schema test qualifies the AI.” | Separate offline conformance from blinded usefulness, safety and cost evaluation. | Held-out evidence, adjudicated results and operating cost per additional useful action |

## What still depends on real evidence

The customer-specific provider, retention terms, spend limits, workload independence, required-check access and acceptable harm thresholds must be configured or established with data. The defaults are conservative and explicit. User demand, model lift, actual live latency, cross-repository coverage and savings cannot be certified by a design exercise. The [implementation and release plan](release.md) requires the corresponding evidence before claiming success.
