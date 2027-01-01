# TrimCI production LLD · From a repository to a verified result

**Design for implementation · 1 January 2027 · revision 2.** This is the execution plan for the full product. It replaces the delivery sequence in the [original LLD](../README.md), [earlier proposal](../../implementation.md) and [one-week plan](../../../one-week-plan.md). Those documents and the [current feature guide](../../../evidence-pilot.md) remain useful as historical context. Nothing in this directory changes a running server.

**The product is complete when** a maintainer can scan a public or installed repository, understand which job matters for a chosen goal, ask an evidence-backed AI investigator why, trace the effect on shared consumers, approve a bounded change where permitted, and see whether it actually helped without losing required behavior. A conclusion of “leave this work alone” must be as easy to verify as an improvement.

## Read in implementation order

| Contract | What it specifies |
|---|---|
| [1 · User experience and API](experience.md) | FastAPI click to result, read-only and installed modes, progress, permissions, commands, responses, compatibility |
| [2 · Data and recovery](data.md) | Tenant isolation, collection, migrations, queue leases, immutable snapshots and deletion |
| [3 · Investigation engine](analysis.md) | Timing, trust, source provenance, check resolution, shared consumers, build facts, ranking and cost |
| [4 · AI investigator](ai.md) | When it runs, safe tools, prompt, decision validation, model evaluation and payments |
| [5 · Experiments and GitHub actions](delivery.md) | Policy, approved operations, fault recovery, statistical decision, outcomes and rollback |
| [6 · Build and release](release.md) | Ordered engineering work, dependencies, test cases, operating targets, incidents and completion criteria |
| [Research and design review](review.md) | Source checks, counterexamples, revisions, local results, reproducible checks and remaining uncertainty |

**Executable design material** · [Decision schema](decision.schema.json) · [Offline examples and adversarial checks](verify.py) · [Database invariants](contracts.sql) · [PostgreSQL concurrency tests](verify_db.py). These test the proposed contracts in isolation. Production migrations belong in `internal/store/migrations` after review.

## What changes for someone scanning FastAPI

1. Click **fastapi/fastapi** on Overview. The browser opens a durable scan receipt immediately after a local transaction. The first page shows stages and available evidence. Unknown counts appear as dashes. Refreshing or returning to the page resumes the same scan.
2. Open **Performance**. Choose **Faster feedback**, **Less runner usage** or **Understand failures**. See one prioritized result, what it excludes and the exact attempts behind it. Issues, Cache and Savings retain their own evidence and labels.
3. The **AI investigation** card always says whether a model ran. Run it for this case, or explicitly enable automatic investigation of the highest-ranked eligible case per scan within a workspace budget. Public imports can use the investigator with safe derived facts. A disabled model, zero credits or incomplete evidence never hides the deterministic answer.
4. A public import ends with a cited diagnosis and a measurement protocol. Connecting the GitHub App and authorizing a new installed investigation is required for a draft, dispatch or other GitHub write. The user can compare the diff, controls, affected owners and maximum authorized spend before approval.
5. For an installed repository, follow the experiment through comparison, human review, merge observation and regression monitoring. Failed, inconclusive, more expensive and reverted changes stay visible. Shared rollouts require a separate decision for each affected repository.

**Expected answer for the historical fixture, when its inspected graph is supplied**

> Coverage finished last among the inputs to `test-alls-green` in all eight comparable runs. Shortening its report step by 30 seconds moved this check 30 seconds earlier in the replay. Required checks are unknown. Measure the HTML report and the summary separately, keeping the coverage threshold and both outputs intact.

A live scan has to establish those facts itself. Without the actual workflow revision, show the measured durations and ask for that revision. Never embed fixture results in application code.

## Current code and destination

Baseline is the working tree at `3143c62` including the uncommitted evidence changes reviewed with it. “Present” means source identified, without a claim of production readiness.

| Area | Present | Work required for completion |
|---|---|---|
| Public import | [Handler](../../../../internal/web/github_connect.go) probes the workflow snapshot, binds a repo, starts a goroutine and can wait again. [Overview](../../../../web/app/%28app%29/app/page.tsx) waits for a dashboard refresh. | Transactional acceptance, separate public bindings, durable progress, resumable collection, first-class evidence and AI status |
| Data | [Migration 002](../../../../internal/store/migrations/002_evidence.sql), [collector](../../../../internal/ghapp/attempt_collector.go), [evidence read](../../../../internal/web/evidence.go) and [React panel](../../../../web/components/WorkflowEvidence.tsx) support selected installed workspaces. | Per-workflow enumeration, persisted pages, repair, multi-repo scope checks, versioned facts and reproducible reports |
| Analysis | [Accounting and replay](../../../../internal/investigation/evidence/), [rules](../../../../internal/analyzer/) and [direct references](../../../../internal/validation/shared.go) exist. | PR and reusable source attribution, runner and gate identity, build inputs, reverse graph, owner-level ranking and verifiable dollar boundaries |
| AI | [Legacy investigator](../../../../internal/assist/investigation.go) has one job inspection tool. [Existing prompts](../../../../prompts/README.md) also serve other entry points. The public scan invokes no model. | Workspace model policy, independent case worker, tools, server validation, visible status, charge reconciliation and measured added value |
| Control | [Queue](../../../../internal/queue/queue.go), [team ledger](../../../../internal/teams/service.go), [field-trial scores](../../../../internal/fieldtrial/score.go) and [webhooks](../../../../internal/web/server.go) are separate. | Transaction-scoped admission, fenced workers, durable gates, independent GitHub permissions, holds, outbox and reconciliation |
| Change and outcome | [Patcher](../../../../internal/patcher/), [GitHub orchestration](../../../../internal/ghapp/orchestrator.go), [benchmark](../../../../internal/benchmark/) and [ledger](../../../../internal/ledger/ledger.go) exist. | Move every write behind the same authority, split multi-step sends, preserve behavior, measure both arms, show signed regressions and reconcile actual usage |

## System boundary

```mermaid
flowchart TD
  UI[Next.js workspace] -->|command| API[Go authorization and admission]
  Hook[GitHub webhook] --> Intake[Signature and delivery transaction]
  API --> DB[(PostgreSQL)]
  Intake --> DB
  DB --> Queue[Leased workers and repair scheduler]
  Queue --> GH[Read-only GitHub gateway]
  GH --> Facts[Scoped observations and source facts]
  Facts --> Seal[Immutable manifest]
  Seal --> Eval[Pure accounting, graph and ranking]
  Eval --> Report[Report and citations]
  Report --> UI
  Report -->|authorized request| AI[AI investigator and read-only tools]
  AI --> Validate[Decision validator]
  Validate --> UI
  UI -->|chosen experiment| Plan[Compiler and policy]
  Plan --> Approval[Human approval of immutable plan]
  Approval --> Outbox[Effect ledger and final checks]
  Outbox --> Remote[Restricted GitHub writer]
  Remote --> Reconcile[Receipts, observations and reconciliation]
  Reconcile --> Compare[Parity, comparison and outcome]
  Compare --> UI
  Compare --> Facts
```

Keep Go, Next.js and PostgreSQL 16. Run API, collectors, analysis/model workers and the restricted effect worker as separate roles of the same deployable, with distinct credentials. The model worker has no GitHub token or route to the writer. The writer never accepts text from a model as an operation. Memory implements the domain contracts for local development and tests. Production readiness fails without durable storage.

**Decision order** · Authenticate → bind authorized sources → account for permitted observations → determine comparability → rank by goal → investigate when requested → validate a proposed measurement → compare the reviewed change → watch the outcome. Each arrow has persisted input identity, a failure state and a recovery path. A read never starts work or spends a credit.

The [release checklist](release.md) is the definition of done. Shipping collection alone, a model response alone or a green draft alone does not satisfy it.
