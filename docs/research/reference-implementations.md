# What other CI tools actually do

[Product decision](production-architecture.md) · [Replay](measurement-study.md) · [Implementation](implementation.md)

Evidence collected 31 December 2026 UTC. Product documentation describes advertised behavior and integration requirements. The recommendations in the right column are my conclusions. I did not inspect proprietary services, verify vendor ROI figures or benchmark these products against TrimCI.

## The alternatives a buyer already has

| Buyer’s route | Documented mechanism | Decision for TrimCI |
|---|---|---|
| [GitHub Copilot continuous CI agent](https://docs.github.com/en/copilot/tutorials/automate-workflows/speed-up-ci) | GitHub presents a tutorial that saves a median push-to-required-green baseline, files one bottleneck issue, delegates a fix, compares results and asks for review or closes the change. | Treat this as the closest substitute. A comparison with a basic agent following that recipe should be a product evaluation. Its cross-repository success rate is unknown. |
| [Blacksmith CI optimizations](https://docs.blacksmith.sh/blacksmith-runners/ci-optimizations) | Its opt-in agent uses seven days of Blacksmith job history to open weekly optimization PRs including caching, redundant work, parallelism and runner choices. | The claim that runner providers only change the VM is outdated. Target mixed fleets and organizations where changing runners is costly. |
| [Pipetrics MCP](https://pipetrics.com/docs/github-actions-optimization-mcp) | Serves workflow telemetry to a coding agent that can use a local checkout. The service describes a source-free telemetry path. | Offer read-only, scoped evidence tools for teams that already have an agent. Start with the same internal API used by the web UI. |
| [Trunk Dynamic CI](https://docs.trunk.io/dynamic-ci/getting-started/github-actions) | A planning step feeds job conditions. The integration documents how to run work if planning fails. [Job guidance](https://docs.trunk.io/dynamic-ci/guides/job-archetypes) distinguishes artifact producers and [false-skip analysis](https://docs.trunk.io/dynamic-ci/guides/reduce-false-skips) describes comparing skips with later failures. | Learn explicit producer and consumer contracts and measure errors in shadow mode. Avoid introducing an inline test gate in the first product. |
| [Datadog CI Visibility](https://docs.datadoghq.com/cicd/explorer/search_and_manage/) and [Test Impact Analysis](https://docs.datadoghq.com/getting_started/test_impact_analysis/) | Trace-based critical path visualization and code coverage informing test selection. | A timeline alone is commodity functionality. Request test-level evidence before a test-level conclusion. |
| [CloudBees Smart Tests](https://docs.cloudbees.com/docs/cloudbees-smart-tests/latest/explanation/how-we-select-tests) | Extracts features from application and test code and ranks tests by semantic similarity to the change under test. | This is a separate data product. Workflow descriptions alone are insufficient training data. |
| [CircleCI](https://circleci.com/docs/guides/optimize/parallelism-faster-jobs/) and [Buildkite](https://buildkite.com/docs/pipelines/configure/tests/test-splitting) | Split tests across workers using timing information. More workers can add per-worker overhead. | Simulate setup, tail and capacity separately. Require structured test results and a full-suite fallback before suggesting a new partition. |
| [Depot](https://depot.dev/docs/container-builds/overview) and [RunsOn](https://runs-on.com/docs/flex-vs-fleet/) | Provide optimized remote container builders or runner capacity with different provisioning models. | Distinguish slow execution, waiting to start and cache transfer. Sometimes the correct owner is infrastructure. |
| [GitHub Agentic Workflows](https://github.github.com/gh-aw/reference/safe-outputs-pull-requests/) | Mediates PR creation through declared outputs and policies for changes to protected paths. | Preserve the target repository’s file policy. An agent request for a workflow edit can end with a local review report. |

**What remains to prove.** The specific opportunity is an owner-level answer across several repositories. Which version of a shared workflow is costing time, which consumers depend on its behavior, and which experiment improved their outcomes? These sources establish overlapping features. They do not establish exclusivity, willingness to pay or the quality of our recommendations.

## Twenty-one source checkouts

I used shallow local Git clones, with sparse checkouts where appropriate, to inspect the files linked below. Seventeen are implementation references and four supply real workflows. 16 of the 21 had at least 1,000 stars in the public GitHub API snapshots. Smaller projects appear for very specific implementation details. Stars measure attention only. Links pin exact file revisions. No external project was executed or vendored.

### Workflow parsing and impact analysis

| Project at the inspected commit | Stars | What the source does | What TrimCI should take from it |
|---|---:|---|---|
| [renovatebot/renovate](https://github.com/renovatebot/renovate/blob/11cc7e46057e8f55bfcd8088864f6505c0a2fa2c/lib/modules/manager/github-actions/extract.ts#L78) · `11cc7e46` | 23,696 | Extracts versioned references, distinguishing workflow jobs from action dependencies. | Store declared reference, dependency kind, lock resolution and observed commit separately. Group changes by owner and dependency revision. |
| [nrwl/nx](https://github.com/nrwl/nx/blob/930e4e5bc0c4138bd95d61b042ff635ae72a9cbf/packages/nx/src/project-graph/affected/affected-project-graph.ts#L52) · `930e4e5b` | 29,533 | Traverses reversed dependency edges with visited sets to find affected projects. | For a reusable workflow change, expand reverse callers once, keep distinct invocation paths and flag unresolved edges. Use existing workspace graphs when available. |
| [zizmorcore/zizmor](https://github.com/zizmorcore/zizmor/blob/f5ced1a65273421fd535a4d5ff03e963f16b0747/crates/zizmor/src/finding.rs#L56) · `f5ced1a6` | 7,412 | Represents findings with independently meaningful severity, confidence and locations. | Report evidence strength separately from impact and permission to change. Keep supply-chain work in a separate queue. |
| [rhysd/actionlint](https://github.com/rhysd/actionlint/blob/011a6d15e749bb3f2d771eed9c7aa0e7e3e10ee7/linter.go#L513) · `011a6d15` | 4,522 | Runs multiple rule visitors over a parsed workflow and coordinates optional external checkers. | Keep the existing Go parser. Compare diagnostics on both revisions, including local callees. Passing lint cannot establish runtime equivalence. |
| [dorny/paths-filter](https://github.com/dorny/paths-filter/blob/f3360c560367c9daf72b88c0e6164162034c5721/src/main.ts#L90) · `f3360c56` | 3,430 | Chooses different change sources for pull requests, merge groups and other events. | Record the base and head for each event. Ambiguous comparisons should preserve the whole suite. |

### Experiments, cost and performance

| Project at the inspected commit | Stars | What the source does | What TrimCI should take from it |
|---|---:|---|---|
| [infracost/infracost](https://github.com/infracost/infracost/blob/b9f2148d4d75852bd28ceb8d78f35ce46acd2d07/internal/output/diff.go#L220) · `b9f2148d` | 12,664 | Computes structured before and after differences down to cost components. | Break down runner type, volume and rounding changes. Keep unsupported pricing unknown and include cost increases. |
| [bencherdev/bencher](https://github.com/bencherdev/bencher/blob/725e919a142cf08532b3ac4916caa532b7079060/lib/bencher_schema/src/model/project/report/results/detector/threshold.rs#L118) · `725e919a` | 952 | Selects historical measurements with variant and sample constraints before threshold evaluation. | Give experiments explicit cohort keys, a minimum sample and an expiry when the runner image changes. |
| [moby/buildkit](https://github.com/moby/buildkit/blob/7cbc3e4490e7c2af6ec2d98ed549790687fa11fa/solver/edge.go#L199) · `7cbc3e44` | 10,511 | Uses graph dependencies while probing cache keys and resolving work. | A cache directive is weak evidence. Prefer layer hit, transfer and rebuild timing from an opted-in backend. |
| [linnea-bakshi/gha-doctor](https://github.com/linnea-bakshi/gha-doctor/blob/5c268f143cbf695c4f0451c0c248b07c90ce8898/internal/api/rundeep.go#L11) · `5c268f14` | 3 | Builds a bounded historical comparison using prior successes and a minimum sample. | Show the executions behind a median and say when the reference set is thin. Its sample sizes are design choices. |
| [vertti/ci-snitch](https://github.com/vertti/ci-snitch/blob/ed2e666a708a6fe97f816048bd719eed73b7b6a6/internal/analyze/changepoint.go#L169) · `ed2e666a` | 7 | Uses rolling medians and minimum segment lengths to flag timing shifts. | Suggest the first slow revision for inspection. Confirm changes in runner, inputs and work before assigning a cause. |
| [buildkite/test-engine-client](https://github.com/buildkite/test-engine-client/blob/ecbc7b0ced45d1ff11966cc49dc45e19e5192eca/internal/plan/fallback.go#L11) · `ecbc7b0c` | 31 | Sorts tests for a deterministic round-robin fallback plan. | Any future split planner must assign all tests on failure, with a reproducible mapping and explicit exclusions. |
| [trunk-io/analytics-cli](https://github.com/trunk-io/analytics-cli/blob/8f503815c8813b78b5181b4b698c830e58a7b8d1/context/src/junit/parser.rs#L198) · `8f503815` | 9 | Parses structured JUnit data and captures parsing problems. | Record test identity and unreadable files. A missing result is unknown. This client does not reveal Trunk’s production selection model. |

### Agent control and durable execution

| Project at the inspected commit | Stars | What the source does | What TrimCI should take from it |
|---|---:|---|---|
| [github/gh-aw](https://github.com/github/gh-aw/blob/e68eb75e5d197aeba0c6c8d5057115a273087835/pkg/workflow/compiler_safe_outputs_job.go#L84) · `e68eb75e` | 5,923 | Compiles a separate job to handle mediated outputs with its own permissions. | A model may request an experiment. An independently authorized worker decides whether any write is allowed. |
| [githubnext/agentics](https://github.com/githubnext/agentics/blob/139fa09ef17cde4135e696ff8e7af09bc5ddfa6e/workflows/ci-coach.md#L10) · `139fa09e` | 1,116 | Limits open scheduled PRs, constrains output lifetime and handles protected files. | Use a per-owner open change limit, expire recommendations and provide an in-app explanation when the target is protected. |
| [langchain-ai/langgraph](https://github.com/langchain-ai/langgraph/blob/72319860b86fce92239489bb278d7f775cb6d9af/libs/langgraph/langgraph/types.py#L976) · `72319860` | 47,068 | Supports interruption and restart of a node when a workflow resumes. | Persist the decision, approval and effect key outside model history. Resuming the same step twice must be harmless. |
| [riverqueue/river](https://github.com/riverqueue/river/blob/522cd10dba79a4e41723c7c83a89b5c30812d83d/internal/maintenance/job_rescuer.go#L338) · `522cd10d` | 6,067 | Rescues stuck jobs using retry and discard decisions. | Keep Postgres and repair ownership checks before considering a queue replacement. Reconcile external writes independently. |
| [actions/actions-runner-controller](https://github.com/actions/actions-runner-controller/blob/55e7030358c43b580418fb6a6d27863c0ef75f1d/controllers/actions.github.com/autoscalingrunnerset_controller.go#L53) · `55e70303` | 6,732 | Reconciles the observed state of a runner scale set with the desired state. | Check actual resources before retrying a write. Diagnose runner demand separately from YAML. |

### Public workloads

| Project at the inspected commit | Stars | What the source does | What TrimCI should take from it |
|---|---:|---|---|
| [fastapi/fastapi](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L322) · `f36b866a` | 105,998 | Combines matrix coverage, publishes reports and enforces a threshold before an aggregate job. | A case study for tracing the last dependency and preserving artifact and failure behavior. |
| [vllm-project/vllm-omni](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/build_wheel.yml#L38) · `5fc612b9` | 8,762 | Builds two Python variants and checks wheel contents from distinct inputs. | A negative control for indiscriminate duplicate-build removal. |
| [vllm-project/vllm](https://github.com/vllm-project/vllm/blob/3a5cc38a7b0b9ef7c17dc670ca186c3c651c1373/.github/workflows/recipes.yml#L24) · `3a5cc38a` | 99,967 | Uses a pinned workflow for recipe validation. | Inspect the callee’s dependencies separately from its caller ref. |
| [vllm-project/recipes](https://github.com/vllm-project/recipes/blob/138419850811ed1a8d12a45220c14e020e48f0ab/.github/workflows/validate-recipes.yml#L28) · `13841985` | 1,144 | Checks out its renderer using a separate input with a moving default. | Capture the runtime input revision and caller-specific source policy. |

See the [three-repository comparison](cross-repository-study.md) for the actual output of TrimCI’s Go reference comparison.

## Three patterns worth implementing together

1. **Resolve the dependency first.** Take typed extraction from Renovate and reverse traversal from Nx. If five callers use a branch, two a fixed commit and one a local fork, those are three different rollout problems. Mark mutable references as unresolved for historical runs until execution evidence identifies the commit. [GitHub’s lockfile reference](https://docs.github.com/en/actions/concepts/security/workflow-dependency-lockfiles) distinguishes actions from reusable workflows.
2. **Keep the decision separate from execution.** GitHub’s safe outputs and the [CI coach example](https://github.com/githubnext/agentics/blob/139fa09ef17cde4135e696ff8e7af09bc5ddfa6e/workflows/ci-coach.md#L26) show a practical permissions boundary and a noise budget. LangGraph’s resume semantics and River’s retry logic address different failure modes. An interrupted worker may repeat. Store the authorization, correlate the external result and check the live target before retrying.
3. **Give the agent measured work.** [Meta’s efficiency engineering report](https://engineering.fb.com/2026/04/16/developer-tools/capacity-efficiency-at-meta-how-unified-ai-agents-optimize-performance-at-hyperscale/) describes agents with access to profiling, targeted experiments and validation. [Google’s Tricorder paper](https://research.google/pubs/tricorder-building-a-program-analysis-ecosystem/) describes fitting analysis into developer review and using feedback. For TrimCI, separately track whether the diagnosis was right, whether a maintainer wanted the change, whether checks were preserved and whether the measured result improved. A merge answers only one of those questions.

## Build, reuse or defer

- **Build** the mapping from runs to immutable source and consumers, the record of required behavior, experiment design, effect reconciliation and an outcome history that includes regressions and rejected recommendations.
- **Reuse** the existing actionlint integration. Consider a pinned offline zizmor adapter after evaluating license, configuration, data access and latency. Consume results from test reporters, build systems and runner backends the customer already uses.
- **Defer** replacing the Go queue with River or the orchestrator with LangGraph, provisioning runners, a vector database, a new test scheduler and model training. Revisit a component only when a measured requirement justifies migration.

To repeat a source inspection, copy the full commit from its link, fetch that commit into a temporary checkout and inspect the named file at that revision. The original author’s license governs any later code reuse. These design notes borrow concepts only.
