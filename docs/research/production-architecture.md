# TrimCI · What would make it worth installing?

**Product and architecture decision · 1 January 2027 IST**

[Interactive case study](replay.html) · [Measurements and method](measurement-study.md) · [Competitive research and 21 source checkouts](reference-implementations.md) · [Three-repo example](cross-repository-study.md) · [Engineering plan](implementation.md)

## The decision

Build a **CI performance investigator for platform teams that maintain shared GitHub Actions workflows**. A team should be able to ask “Which change will get our pull requests green sooner, what could it break across our repos, and did it work?” Deliver one defensible experiment, the responsible owner and a way to verify the result. When the evidence cannot support an edit, show the missing measurement.

**My assessment today is 5/10 for that job.** The score reflects my source review and a small replay. Customer validation is still open. I would pilot the read-only investigation with maintainers now. I would withhold unattended changes and verified-savings claims until the proof is stronger.

| Capability | Score | Why |
|---|---:|---|
| Getting from a supported finding to a reviewable edit | 1.5 / 2 | Existing structured patches, previews, reanalysis and benchmark states are worth keeping. |
| Seeing the work a team actually waits for | 0.5 / 2 | Useful PR overlap replay, but the profile accounted for only 48 of 229 timed jobs in the two chosen workflows. |
| Explaining repository-specific behavior | 1 / 2 | Job inspections and stack hints help. The build scripts, matrix and artifact contracts that explain the examples are missing from the decision. |
| Proving results without hiding regressions | 1 / 2 | A green build is already insufficient for several rules. Other paths can decide on a single measurement, and projections hide negative deltas. |
| Making a decision across repositories | 1 / 2 | Direct reference comparison exists. Historical callee identities, transitive consumers and staged rollout need work. |

### The strongest evidence

In [FastAPI](measurement-study.md#fastapi), 83.2% of observed runner seconds were in a test matrix. Even after excluding non-same-repository PRs, the matrix accounted for 82.6%. The biggest displayed step was a benchmark. The last predecessor of the workflow’s aggregate check was coverage in **9 of 9** matrix-active runs. Those are three different things. A maintainer trying to reduce wait time should first measure the commands inside the coverage report step.

In [vLLM-Omni](measurement-study.md#vllm-omni), the profiler returned zero jobs. Public metadata showed two wheel builds starting a median **70 seconds apart**. A second build inside each job tests archive packaging. Removing it would destroy part of the test. The right response is to preserve it and find out why the two jobs start so far apart.

In a [separate three-repository replay](cross-repository-study.md), TrimCI correctly found two callers of a shared validator. Two different refs resolved to the same workflow bytes at the sampled revisions. Both callers still loaded a moving renderer. An agent that follows that second checkout could explain a change in behavior even with no change to a caller’s YAML.

The only checked preview family in this focused replay concerned artifact retention. That can be useful for storage policy. It does little to answer the two maintainers’ immediate performance questions. **The first product gap is how work is represented before a prompt ever runs.**

## Who would choose it

Start with a platform engineer responsible for a common workflow and the service owners who rely on it. They can change the source, have several consumers to validate and repeatedly face the same decision. Small single-repo projects should still get a useful read-only report. Avoid inventing customer spending thresholds or assuming public-repo time converts to a bill.

[GitHub already publishes a Copilot loop](https://docs.github.com/en/copilot/tutorials/automate-workflows/speed-up-ci) for finding a delay, proposing a fix and comparing it with a baseline. [Blacksmith offers weekly optimization PRs](https://docs.blacksmith.sh/blacksmith-runners/ci-optimizations). [Pipetrics exposes telemetry to coding agents](https://pipetrics.com/docs/github-actions-optimization-mcp). [Trunk documents job selection and its failure paths](https://docs.trunk.io/dynamic-ci/getting-started/github-actions). This makes “AI that proposes faster CI YAML” a weak reason to buy TrimCI.

**A testable reason to choose TrimCI** is the ability to trace a slow shared workflow version to its affected consumers, preserve their distinct checks, run a limited comparison and report who improved and who regressed, on the runners the customer already uses. Whether teams value this enough to pay remains open. The [research comparison](reference-implementations.md) distinguishes documented mechanisms from design inferences.

### What the user actually does

1. **Connect read-only.** Choose a goal such as PR wait time or paid compute and select repositories. The first page identifies the covered workflows, missing attempts, mapped job seconds, permission gaps and any excluded fork data. Give a first answer without requiring model access.
2. **Open a single investigation.** See which check finished last, how often, which source revision and scripts it used and what alternative explanation remains plausible. Toggle to compute to see a different ranking. Show cost only when supported.
3. **Review an experiment.** See the exact consumers and contracts, one proposed measurement, expected failure signals, extra CI cost ceiling, rollback and why common shortcuts were ruled out. Choose to collect data, dismiss with a reason or request a draft if eligible.
4. **Inspect the outcome.** Compare matched runs and required checks side by side. A slower result is visible. An inconclusive result stays open with the next measurement. The maintainer owns merge and rollback decisions.
5. **Roll out deliberately.** If a shared version wins in one consumer, present the next compatible cohort and the incompatible callers. Never fan out automatically on the strength of a single case.

The normal home screen should surface one investigation per owner, an outcome feed and coverage. Move general standards and hardening to a separate tab. Put an assistant beside the evidence so that questions like “why this job?” open the relevant executions.

## What the existing product gives us

I reviewed the active Go and Next.js working tree based on `3d9c2eeb`, including uncommitted changes. A GitHub App syncs workflow files and timings. The analyzer emits typed findings. A patcher previews supported edits. The app already has a scenario calculator, investigation tools, draft checks, a ledger, a shared-reference view and a field-trial scorecard. This is enough infrastructure to change the core product without a platform rewrite.

| Priority | Source evidence | Consequence and action |
|---|---|---|
| P0 | [Sync](../../internal/ghapp/orchestrator.go#L93) requests 35 recent completed runs repository-wide, then bounds history to 14 days. [Job collection](../../internal/ghapp/gateway.go#L712) asks for the latest jobs, one page of 100, and can mark incomplete data. | A busy workflow can crowd out others. An incomplete page cannot establish that work vanished. Add per-workflow, per-attempt cursors, backfill caps and explicit coverage. |
| P0 | [Current profile](../../internal/investigation/profile.go#L103) filters on trust, attempts, identity and job shape before aggregation. | Separate accounting for all permitted timing metadata from a trusted, comparable baseline and from eligibility to change a file. Publish exclusion reasons. |
| P0 | [Snapshot](../../internal/ghapp/gateway.go#L415) reads files against the default branch. [File contents](../../internal/ghapp/gateway.go#L523) return the file SHA. [Live field-trial records](../../internal/fieldtrial/runner.go#L404) use it as a source revision [in links](../../internal/fieldtrial/runner.go#L571). | The file blob ID identifies contents. Evidence links need a commit that contains the path. Keep both, use commit-based links and mark missing provenance. Distinguish PR head, tested merge and workflow source. [GitHub Contents API](https://docs.github.com/en/rest/repos/contents#get-repository-content). |
| P0 | [Protection lookup](../../internal/ghapp/gateway.go#L504) is best effort and records check contexts. A failed read can leave an empty list. | Record known, partial, unavailable or stale separately. Resolve [active inherited rules](https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch), legacy protection, app-bound checks, required workflows and merge queue behavior. A missing answer cannot authorize changing check behavior. |
| P0 | [Score decisions](../../internal/fieldtrial/score.go#L371) have no production caller I could find. [Analyzer](../../internal/analyzer/analyzer.go#L188) honors disabled state if set. [Auto-PR selection](../../internal/ghapp/orchestrator.go#L246) uses a separate confidence tracker. | Promising safety tests can pass without controlling production writes. Persist a versioned decision and check it at every external effect, including retries and user-triggered paths. |
| P0 | [Queue](../../internal/queue/queue.go#L427) completes or fails by ID. A reaper can reassign a running job. | A delayed worker could complete a newer claim. Use a lease generation and conditional completion. Reconcile ambiguous GitHub writes before replay. I identified this risk in the code and have no evidence of an incident. |
| P1 | [14 detectors](../../internal/analyzer/analyzer.go#L100) and [a narrow lint dependency heuristic](../../internal/analyzer/rules_wave2.go#L688) provide a starting point. [Investigation instructions](../../prompts/investigate.md) allow three job inspections. [Structured edit types](../../prompts/README.md) are deliberately narrow. | Preserve tested edits. Add hypothesis discovery based on the measured execution graph and source facts. A missing artifact edge cannot prove ordering is optional. |
| P1 | [Guardrail](../../internal/ghapp/lifecycle.go#L207) passes 150 runs and [scenario defaults](../../internal/firewall/scenario.go#L24) supply four billed minutes per job. Its output labels assumptions. | Keep this as a what-if tool. For a live change default to measured frequency, billable categories and uncertainty. Never blend scenarios into realized value. |
| P1 | [Benchmark evaluation](../../internal/benchmark/benchmark.go#L154) has useful rule-specific checks but can evaluate one measured pass. [Ledger](../../internal/ledger/ledger.go#L45) accepts nonempty samples and projects only positive savings. | Add replicated, matched comparisons with lower and upper bounds, explicit spend increases and net experiment cost. Retain insufficient evidence as a first-class outcome. |
| P1 | [Shared comparison](../../internal/validation/shared.go#L77) groups visible references and callers. | Extend it with versioned invocation edges, ownership, check dependencies, outputs and reverse traversal. |

## Which parts of the agent proposal survive review?

| Option | Where it helps | Main failure | Decision |
|---|---|---|---|
| More handwritten detectors | Common, well-understood mistakes | Misses scripts and interactions unless each is enumerated | Keep as facts, low-cost suggestions and permitted edits. |
| Coding agent with a checkout and direct writes | Broad repository understanding | A plausible diff can silently change coverage, required behavior or cost. Repeated writes and unknown source access are hard to contain. | Support a local evidence API for teams using their own coding agent. No direct model credentials. |
| Planner, coder, critic and verifier agents | Independent investigations on large inputs | More calls can repeat the same unsupported premise. A second model cannot validate elapsed time or coverage. | Defer until an offline comparison shows a measurable advantage. |
| **One bounded investigator with deterministic verification** | Finds explanations and missing measurements outside the rule catalog | Needs reliable execution data and carefully scoped tools | **Build this.** Keep calculation, policy and delivery in Go. |

The durable unit of work is an investigation with evidence IDs, a hypothesis, an experiment, an owner and an outcome. The model can inspect why a script rebuilt a wheel or which input invalidated a cache. It cannot assign money, attest that coverage was preserved, decide that two checks are equivalent or merge a PR. If a new pattern repeatedly works, add a tested operation for it. This permits open-ended discovery without trusting arbitrary edits.

### Corrections to the brief

- **“Only show work above 5% or 30 minutes a month.”** A small final dependency can delay every PR. A large background benchmark may delay none. Rank by the user’s goal first. Show small contributors in drill-down, suppress low-value interruptions and record denominators.
- **“A 15-second gain is enough.”** A job moving from 59 to 44 seconds can change no billed minutes. A 61-to-59-second move can cross a billing boundary. [GitHub rounds per job](https://docs.github.com/en/billing/reference/actions-runner-pricing). Public standard hosted compute is free and [larger runners are billed separately](https://docs.github.com/en/billing/concepts/product-billing/github-actions). Reconcile known discounts and allowances with [usage reports](https://docs.github.com/en/billing/reference/billing-reports).
- **“A cache above 7.5 GB is a cliff.”** [The default quota is configurable](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching). Measure eviction, hit rate, transfer time, restore overhead and effective quota. A warm hit may be slower than downloading a small dependency.
- **“Search and replace plus seven checks proves safety.”** Exact text anchors help preserve comments. They cannot prove semantic parity through generated matrices, scripts, hidden side effects or called workflows. Give the model a proposal schema, compile supported operations and keep new behaviors in manual experiments.
- **“Three successful runs prove the fix.”** Three can justify another look. The decision depends on spread, effect size, comparable workload and unchanged negative tests. Preserve failed trials in the denominator.
- **“Access errors mean no required checks.”** Unknown means keep existing work and request the smallest missing piece of evidence. See [merge group requirements](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#merge_group). No release, permission, trust or test-selection change belongs in the initial automated scope.

## The bet to test before expanding

Run a blind comparison on the same authorized workflows with three approaches. A gets today’s findings. B gets measured ranking plus deterministic source facts. C adds the bounded investigator. Rotate order and hide method names. Ask maintainers to identify the first useful action, whether it is safe, what they would try and what was actually measured. Include repositories with no worthwhile change. Compare the best alternatives using the same evidence access and time limit.

**Keep the model only if it finds more correct, actionable investigations than B at an acceptable per-resolution cost.** Track issues such as false rationale, irrelevant advice, missing safety facts and confident advice when evidence is insufficient. The primary product result is the number of verified improvements with preserved behavior per active organization. Report wait reduction, compute reduction, added spend, regressions and abstentions separately. A pile of opened PRs is a poor proxy.

The [implementation plan](implementation.md) defines a one-week read-only slice, the conditions for later changes, the cross-repository data model and a proposed investigator prompt.
