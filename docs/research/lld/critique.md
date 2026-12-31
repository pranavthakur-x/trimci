# Design review · What failed and what changed

[Updated low-level design](README.md) · [Evidence and experiments](evidence.md) · [Earlier proposal](../implementation.md)

**Recommendation after review** · Build the read-only evidence path. Hold automatic edits, test suppression and verified-savings claims. The strongest remaining risk is a believable recommendation based on incomplete or misattributed work.

The entries below distinguish local reproductions, source inspection, external reports and proposed acceptance tests. The changes apply to the design and its prototypes. The running application still has its prior behavior.

## Pass 1 · Challenge the product

| Assumption | Counterexample | Revised decision |
|---|---|---|
| An assistant that suggests faster workflows is enough | [GitHub](https://docs.github.com/en/copilot/tutorials/automate-workflows/speed-up-ci), [Blacksmith](https://docs.blacksmith.sh/blacksmith-runners/ci-optimizations) and [Datadog](https://docs.datadoghq.com/getting_started/software_delivery_mcp_tools/) cover much of discovery and proposal. | Lead with a ranked, evidence-linked decision about one shared source and its consumers. Compare it with an existing coding assistant using the same evidence. |
| Every repo needs a patch | The [wheel build](../measurement-study.md#vllm-omni) checks a distinct validation path. A quiet bot can have little performance value. | Permit “intentional work”, “collect one missing signal” and “no material change found”. Do not charge for model work when the deterministic report suffices. |
| The most expensive step should be fixed first | In the controlled replay, changing the walltime benchmark had zero modeled effect on the selected aggregator in eight runs. | Ask which goal matters. Show the runner-time and terminal-time rankings separately. A user who values cost can still investigate the benchmark. |
| Higher acceptance means a better product | A cosmetic change is easy to approve. A rejected proposal may correctly reveal that a shared dependency is fragile. | Separate useful diagnosis, attempted experiment, preserved behavior, outcome and willingness to repeat. |
| Bigger organizations are automatically the right customers | Cross-repo joins require access, platform ownership and compatible evidence. These are unverified market assumptions. | Pilot with a single-repo maintainer, a multi-repo platform owner and an access-restricted team. Record unmet decisions and time spent per diagnosis. |

**Remaining risk.** Even an accurate report may not be worth a subscription. A maintainer acting on the finding and returning with another question is stronger evidence than starring a repo, clicking an explanation or merging a low-risk cleanup.

## Pass 2 · Break the data model

| Failure | Evidence | Design correction and acceptance condition |
|---|---|---|
| A response row is assumed to be an execution | [Timing replay](replay.py) found 44 second-attempt rows entirely before the new attempt. IDs had changed, names matched and runner IDs were present. Runner assignment alone also fails as a counting rule. | Preserve raw observations and separate fresh intervals, prior intervals and unknowns. The new intervals total 558 seconds, independently of the raw 7,743-second sum. |
| All equal timestamps are deduplicated | Parallel jobs can have identical intervals in one attempt. | Preserve both physical jobs. [SQL fixture](verify.sql) counts 120 seconds for two simultaneous 60-second jobs. |
| A green workflow establishes that all tests ran | A [historical skip report](https://github.com/fkirc/skip-duplicate-actions/issues/90) describes a chain of suppressed validation. [GitHub’s required-check rules](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/collaborating-on-repositories-with-code-quality-features/troubleshooting-required-status-checks) distinguish skipped jobs from missing runs. | Require an executed-work record, positive and negative controls and test identities. Preserve the original suite when identity is unresolved. |
| Unknown collection state vanishes at reload | [JobsIncomplete](../../../internal/domain/models.go#L84) is transient. [Postgres persistence](../../../internal/store/postgres.go#L372) lacks a durable completeness field. The live collector can [drop an incomplete page](../../../internal/ghapp/gateway.go#L758). | Persist status, expected counts and completion reason. Legacy status is unknown. Make a 101-job fixture return 100, then 101. The first view is partial and the second eligible for reconciliation. |
| Successful histories explain all CI work | Two failures contributed 6,775 seconds. The cancelled sample contains 5,736 seconds of ambiguous exposure. | Split demand, wait, outcomes and exclusions. An incomplete cancellation cannot establish billed usage or attainable savings. |
| Files on the default branch explain earlier runs | [Three repositories](../cross-repository-study.md) show one shared definition with an independently moving renderer. | Bind to the actual revision at each dependency. Distinguish a workflow definition, a call, a checkout and an asynchronous event. No reconstructed history from current branch tips. |
| Old analysis remains current | [GET investigation](../../../internal/web/investigation_api.go#L205) rebuilds a report and can attach previously saved notes. | Bind notes to immutable evidence and revision. A changed scope removes access. A changed workflow makes existing notes historical. |

**Second challenge to the fix.** Distinct IDs and correct counts can coexist with impossible timing. I inserted a pre-boundary retry labeled as fresh into an otherwise complete SQL fixture. A count-only check accepts it. The revised [integrity view](contracts.sql) reports timing issues independently. Deliberately removing the boundary comparison made the regression test fail. Production must additionally verify that the supplied boundary belongs to the attempt. If that provenance is missing, the correct result remains unknown.

## Pass 3 · Break the recommendation

1. **A path can change as it gets faster.** A branch ending at 300 seconds with a 295-second sibling can improve the join by five seconds even if shortened by a minute. Recompute each join. Check the unmodified baseline first. Preserve uncertainty about dispatch and resources.
2. **The observed join may be irrelevant to merge.** Check the producing app, rules, check suite and active SHA. If a downstream check runs in another CI provider, label the observed endpoint and list the missing gate. Avoid “developer time saved” based on summed minutes.
3. **Cache hits can make jobs slower.** Compare download, restore, save and install costs by warm and cold cohort. Detect built-in caching and read the configured quota. A quota threshold or a single warm cache run is weak evidence.
4. **More workers can increase cost and slow other work.** Model setup per shard, scarce runner classes, simultaneous capacity and duplicated service initialization. Validate the test multiset, longest shard and total compute. Offer instrumentation if actual capacity is unknown.
5. **Cancellation can change behavior.** [Concurrency semantics](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency) include queue settings, case-insensitive names and incompatible combinations. [Cancellation](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation) re-evaluates conditions such as `always()`. Group by actual workflow, event, PR and evaluated group. Preserve publishing, environment, required and side-effecting work. Reject an unknown or shared cancellation scope. Overlap is only an upper bound.
6. **A required matrix combination can lack documentation.** Treat variants, architecture and feature combinations as obligations until the owner explicitly decides otherwise. Preserve hidden code generation, repository history, implicit services, adapters, release steps and path renames.
7. **Dollar savings can disappear or reverse.** Use effective price history, changed volumes, allowances, non-compute charges, model costs and probe overhead. Keep net increases and uncertainty. A [positive-only monthly projection](../../../internal/ledger/ledger.go#L45) should never stand in for a bill comparison.

**Second challenge to the fix.** A fixed 30-second probe favors sufficiently long jobs and assumes equal feasibility. Make it a diagnostic sensitivity control, never a forecast or an intervention for a shorter step. Show zero-effect runs, support and alternative explanations. Compare same-sized probes across applicable runs, and only attach expected savings to an independently supported intervention.

## Pass 4 · Break the agent and delivery path

| Fault injected or considered | Recovery rule |
|---|---|
| Untrusted script instructions, arbitrary tool targets, stale source or fabricated evidence IDs | Retrieve bounded structured facts by server-issued IDs. Validate output against evidence and current scope. No model-provided shell, credentials, numeric totals or authorization. |
| Worker dies after webhook claim and before durable enqueue | A [separate delivery claim](../../../internal/web/server.go#L376) plus a deferred release does not survive process death. Store intent with receipt in one transaction. Repair missed events using a bounded periodic sweep. |
| Worker A loses its lease and completes worker B’s job | [Complete and Fail](../../../internal/queue/queue.go#L427) update by job ID. A synthetic PostgreSQL second claim accepted the legacy completion predicate. Change both queue backends and worker signatures to carry claim epoch. Verify affected-row count at completion, failure, heartbeat and send. |
| GitHub accepted a draft but the response was lost | Treat expired sending as unknown. Reconcile branch, base, diff, marker and owner before retry. Remain blocked if ambiguous. A local database transaction cannot atomically commit a GitHub effect. |
| Regenerated approval or base SHA bypasses the intent key | Unique active slot per workspace, repo and operation in the prototype. Preserve an open-PR guard after receipt. Require independent authorization for a new amendment. |
| Grant removed after an agent started | Invalidate scope epoch, deny all future reads/writes, discard late results and revoke reservations. A call already accepted by a provider may complete. Keep a reconciliation path and disclose the outcome to an authorized owner. |
| Global rule gate changes while a request is queued | Evaluate the same persisted rule-version decision at enqueue and send. A disabled rule blocks all effects, including human-triggered retries. Human acceptance and trial safety remain separate. |

**Second challenge to the fix.** The first uniqueness constraint included the plan version and base. A changed plan could send another request while the old one was unresolved. I added a second constraint on active work and tested changed plan, approval and base together. Removing just the active guard made the test fail. The revised SQL passes. This still needs a multi-process test exercising real worker code, transaction isolation, clock expiry and a simulated ambiguous HTTP response.

## Pass 5 · Challenge the claim that we are ready

### What was exercised

- [Offline Python replay](replay.py) checks two fixed CSV sources plus the expanded attempt sample, validates counts and timestamp sums, and verifies the three simulated path outcomes. It does not call the running app.
- [SQL contract](contracts.sql) and [tests](verify.sql) passed against PostgreSQL 16.16 on an isolated local instance after loading TrimCI’s existing `001_init.sql`. Tests use one rollback transaction, including a copy of the legacy completion predicate. There is no production migration.
- Two negative checks deliberately removed the boundary comparison and active-effect guard from temporary copies. Each test failed for the expected reason. Restoring both passed. No GitHub write, model call or customer experiment was performed.

To repeat, run the Python file from any directory. For SQL, point `psql` only at a disposable PostgreSQL 16 database you control. The existing initial migration creates tables in that database. The prototype rolls its own transaction back.

```sh
python3 docs/research/lld/replay.py
psql "$DISPOSABLE_DATABASE_URL" -X -v ON_ERROR_STOP=1 -f internal/store/migrations/001_init.sql
psql "$DISPOSABLE_DATABASE_URL" -X -v ON_ERROR_STOP=1 -f docs/research/lld/verify.sql
```

### What is still unproved

| Proposed gate | Required evidence before widening access |
|---|---|
| Read-only internal pilot | Implement the Go path and compare memory, database and API output. Include a 101-job page, more than 40 files, duplicate job names, mixed attempt status, stale notes, changed visibility and a revoked grant. No external effects or hidden data. |
| Platform-team pilot | Verify two authorized tenants with overlapping repo names, a fan-out diamond, a moved tag, one inaccessible source, one pinned dependency and an independently loaded runtime input. Show no inaccessible counters. |
| Model assistance | Blind comparison of A current rules, B deterministic report and C report with agent. Start with 50 case bundles across multiple opt-in teams, split by repo and time. Preserve a holdout for changes to the prompt. Repeat C at least three times per case and report instability. |
| Controlled draft | Preserve required app identities, triggers, merge groups, checks, negative failures, artifact contracts and budget under fault injection. Ensure one remote result or explicit unresolved state. No model decides safety. |
| Wider rollout | Demonstrate a measured material improvement on a comparable workload, observe a negative control and one regressed example, and verify rollback. For a dollar claim reconcile actual billable data with known prices and volume. |

For the model comparison, score each blind case on evidence correctness, usefulness of the first action, unsafe advice, justified abstention and minutes to a decision. Use independent maintainer reviewers and adjudicate disagreements. Retain the cost of failed and repeated trials. Compare C against B on paired cases clustered by repository, including uncertainty. [Agent evaluation guidance](https://www.anthropic.com/engineering/demystifying-evals-for-ai-agents) supports repeated trials and outcome-based grading. Keep the simpler approach when lift is unproven.

**Why zero observed failures is insufficient.** Under an idealized independent, constant-risk model, zero unsafe outcomes in 50 trials gives a one-sided 95% upper bound of `1 − 0.05^(1/50) ≈ 5.82%`. It takes 299 independent zero-failure observations for that bound to fall below 1%. Correlated repositories and repeated trials make those assumptions optimistic. This explains why the existing [field-trial criteria](../../../internal/fieldtrial/types.go#L79) remain useful checks but cannot independently justify unattended changes.

### Observability and stop conditions

Track per-stage coverage, missing-attempt age, unknown origin, graph-resolution rate by workload class, conflicts, blocked sends, expired approvals, duplicate receipts, API quota pauses, verdict disagreement and incremental cost per useful outcome. Avoid tenant names or job text in global metrics. Keep protected, scoped drill-down separate.

Disable the affected capability on any unauthorized exposure, lost required behavior, duplicate remote effect or unexplained charge. On model outage, return the deterministic report. On ingestion gaps, present partial counts and the next recovery step. On unsupported builds, preserve the current workflow. A reliable product needs an honest outcome for those cases as much as it needs a good patch for the easy ones.
