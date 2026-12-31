# How experienced CI teams decide what to change

1 January 2027 IST · [Low-level design](README.md) · [Decision log](critique.md) · [Original 21 source checkouts](../reference-implementations.md)

## Start with two decisions a platform engineer makes every week

**Which job should I work on to get feedback sooner?** The answer depends on what finishes last on the path to a check developers actually need. A timing leaderboard answers a different question.

**Can I change a shared workflow without losing a validation step in a caller?** This requires a revision history, job identity, consumers, inputs and a record of what actually ran. A passing check alone is weak evidence.

My recommendation is to sell the ability to answer these two questions with links to the underlying executions. Begin with a read-only report. An experiment is the next step when a maintainer can influence a bottleneck. Some repositories should receive no change suggestion.

The strongest evidence below is the new timestamp analysis. The first-party engineering reports describe what worked for their authors under their own constraints. Product documentation establishes advertised behavior. None of those establish what TrimCI customers would pay.

## Experiment 1 A retry can look almost fourteen times larger than it is

I went back to the **original, unfiltered 30 completed PR runs per workflow** behind the [first study](../measurement-study.md). The earlier successful first-attempt sample deliberately excluded retries, failures, cancellations and approval states. I kept that study intact and added a separate sample.

| Listing | First-attempt success | Final failure | Success on attempt 2 | Cancelled | Action required |
|---|---:|---:|---:|---:|---:|
| FastAPI test | 26 | 2 | 2 | 0 | 0 |
| vLLM-Omni wheel | 19 | 0 | 0 | 1 | 10 |

From these listings I requested jobs for both attempts of each rerun, the two failed runs and the cancelled run. Seven attempt responses across five runs produced **140 job records**. I checked unique IDs within each response, returned job counts, attempt numbers and run IDs. The [sanitized attempt CSV](attempts.csv) includes the run links, latest attempt start from the listing and job timestamps. It does not contain logs, author names or commands.

| Run | Second-attempt row sum | Rows with exactly matching earlier start and end | Interval inside the new attempt |
|---|---:|---:|---:|
| [52979097655](https://github.com/fastapi/fastapi/actions/runs/52979097655/attempts/2) | 3,731 s | 22 of 23 | 282 s |
| [52750021517](https://github.com/fastapi/fastapi/actions/runs/52750021517/attempts/2) | 4,012 s | 22 of 23 | 276 s |
| Total | **7,743 s** | **44 of 46** | **558 s** |

**Correction to the initial interpretation.** The API returned successful rows with entirely different job IDs in the second attempts. Forty-four intervals finished before those attempts began, exactly matching earlier intervals within their own runs. They account for 7,185 seconds. Treating every row as newly executed would yield **13.88 times** the duration inside the new attempt windows. The timestamps establish a contradiction in that accounting. They do not establish a billing discrepancy or an exact invoice amount.

**Independent field check on the same API responses.** I fetched those four attempts again and checked 92 records by ID. For each of the 44 older intervals, the job name also matched the earlier interval, the returned creation timestamp was later than the reported finish and a runner ID was present. A runner ID alone therefore cannot establish fresh work. The only fresh job in both retries was `benchmark-walltime`. That is also the benchmark outside the aggregate check in the second experiment. Repeating it could serve a deliberate benchmarking need. The reason is unknown.

[GitHub documents partial reruns](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs) and how unaffected jobs can supply prior outputs. [An independent community report](https://github.com/orgs/community/discussions/161557) describes similar timestamp inconsistencies in webhooks. Neither is a general guarantee that a repeated timestamp identifies a particular execution. The conservative classification is “earlier interval, execution unconfirmed.” Avoid global deduplication on equal timestamps. Two parallel matrix jobs can legitimately have identical timestamps.

Other controls from the same sample matter just as much.

- The [two](https://github.com/fastapi/fastapi/actions/runs/52992806779) [failed runs](https://github.com/fastapi/fastapi/actions/runs/52992623088) contributed **6,775 s** across 44 positive job intervals. Successful jobs accounted for 6,439 s of that. Excluding failed runs hides demand. Including them in successful-path baselines would distort comparisons.
- Two additional rows were skipped. At least one skipped row ends before its recorded start. Treat skipped as a state before interpreting its timestamps.
- The [cancelled wheel run](https://github.com/vllm-project/vllm-omni/actions/runs/52996416419) returned two coincident 2,868-second intervals. Their sum exceeds the entire 1,126-second successful wheel sample. On a second fetch, both returned no nonzero runner ID and zero steps. There is no evidence here for counting either span as paid execution. Keep those 5,736 seconds in a separate cancellation diagnostic.
- Ten entries had `action_required` in the vLLM-Omni listing. Record that blocking state. Do not count them as zero-duration successes or infer why approval was needed.

The follow-up added creation time, a runner-ID-present flag, step count, a matching-name-and-interval flag and the confirmed fresh role to the CSV. Blank fields are unknown or inapplicable. The two failed runs were outside the second fetch. No raw runner IDs were retained.

The [reference replay](replay.py) distinguishes a missing boundary, a prior interval, an overlapping or unmatched interval, and new timing. It uses a multiset of intervals for this test. Production must also check the trusted attempt source and execution identity. The original ten plus the four new FastAPI runs are fourteen distinct runs. The vLLM-Omni samples cover eleven distinct runs. **Together the two timing studies cover 25 distinct runs, 27 attempts and 369 job records**, with different inclusion criteria. Do not pool them into a monthly estimate.

## Experiment 2 Keep the optimization size fixed and change only its location

I restricted the FastAPI sample to the eight same-repository test runs with all selected roles. I reconstructed the observed join into `coverage-combine` and then `test-alls-green`. The replay keeps observed delays after those dependencies constant and confirms that zero intervention reproduces all eight finishes.

In each scenario I subtract exactly **30 seconds from one job per run**. This controls for compute reduction. The experiment asks which intervention could move the aggregator, assuming it could be implemented at all.

| Hypothetical intervention | Total reduction in job durations | Median earlier aggregator finish | Runs with no improvement | Total earlier finishes |
|---|---:|---:|---:|---:|
| Walltime benchmark outside the aggregator’s dependencies | 240 s | 0 s | 8/8 | 0 s |
| Longest-duration test leg in each run | 240 s | 17.5 s | 3/8 | 125 s |
| Report step inside coverage-combine | 240 s | 30 s | 0/8 | 240 s |

The longest test can start early enough that another test ends later. A benchmark can consume substantial compute while another job determines the final wait. The report step is the most interesting of these three locations for **measurement**. Choosing the longest test separately in every run also gives that option information a deployable policy may lack.

These are sensitivity calculations on the [inspected workflow](../measurement-study.md#fastapi). Actual required checks, contention, pricing, obtainable speedups and code equivalence are unverified. The report should say “a 30 s improvement here would have reached this check in 8/8 sampled runs” and keep “30 s saved” out of the ledger.

## What independent research changes

| Evidence and method | Finding in its original setting | Consequence for TrimCI |
|---|---|---|
| [ICSE 2024 study of GitHub Actions](https://software-lab.org/publications/icse2024_workflows.pdf) | The authors studied 1.3 million runs from 952 public repositories. Builds and tests consumed 91.2% of the resources they attributed. They investigated changes to caching, cancellation, filters, fail-fast, skipping and timeouts. | Prioritize measured build and test behavior. Opportunity estimates need repository-specific evidence. Include push and scheduled work in compute accounting. |
| [Huang et al. on workflow and job reruns](https://binlin.info/downloads/Huang2026a.pdf) | An empirical study of 3,320 open-source Java repositories investigates reruns, failure outcomes and causes of inconsistent results. | Keep original and later attempts. Compare their inputs and failure signals before calling a retry waste or a test flaky. Language and project selection limit generalization. |
| [GitHub Actions caching study, preprint](https://arxiv.org/abs/2604.13129) | The authors examined 952 repositories and 17,185 configuration changes. Caching varied across job types and required repeated maintenance. | Identify what was cached, the key inputs, restore cost and change history. The sample size overlaps the ICSE study’s size. Do not add the populations or assume independent replication. |
| [Meta predictive test selection paper](https://arxiv.org/abs/1810.05286) and [engineering account](https://engineering.fb.com/2018/11/21/developer-tools/predictive-test-selection/) | The deployed system reported roughly half the testing infrastructure cost while surfacing over 95% of individual test failures and over 99.9% of faulty changes. It learned from large-scale historical execution data. | Track failure-level and change-level recall separately. A detected broken change can still conceal missed tests. TrimCI lacks comparable labeled history. Keep selection out of the initial write path. |
| [Google’s evaluation of five selection approaches](https://research.google/pubs/assessing-transition-based-test-selection-algorithms-at-google/) | A simulation using real transitions found recent-history heuristics less effective than prior work suggested. Trigger counts and contributor diversity were useful in that setting. | Use simple baselines, chronological holdouts and repository holdouts. Do not assume a recent-failures or LLM ranking beats a deterministic baseline. |
| [Cloud performance variability study, preprint](https://arxiv.org/abs/2504.11826) and [Meta MobileLab](https://engineering.fb.com/2018/10/19/android/mobilelab/) | The cloud study repeated 2,366 benchmarks on AWS over months. MobileLab explicitly monitored variance between control and treatment. Neither tests this product on GitHub-hosted CI. | Use paired comparisons, a variance pilot and a fixed decision point. A universal three-run threshold lacks empirical support. |

## How teams made it work and where copying would fail

| Team | Mechanism and evidence | Product change |
|---|---|---|
| [Uber Go monorepo](https://www.uber.com/us/en/blog/how-we-halved-go-monorepo-ci-build-time/) | Computes changed targets from before/after inputs including indirect dependencies. The analysis itself once took about five minutes. Uber also optimized the queue and reused warmed state. | Measure the cost of planning. Read an existing build graph or a [Bazel build event stream](https://bazel.build/remote/bep) if supplied. Do not reconstruct dependency reach from changed path names alone. |
| [Shopify test selection](https://shopify.engineering/spark-joy-by-running-fewer-tests) | Reported five missed failing tests across 8,360 merged commits in two months. The article describes its recall measure as approximate. | Keep a full-check comparison stream and review every miss. Do not transfer its percentage into a TrimCI safety guarantee. |
| [Shopify test budget](https://shopify.engineering/test-budget-time-constrained-ci-feedback) | Compares how soon different prioritization policies surface failures as the budget grows. | Measure time to the first actionable failure separately from time to a successful gate. Front-loading feedback can help without skipping any test. |
| [Slack’s CI pipeline redesign](https://slack.engineering/balancing-safety-and-velocity-in-ci-cd-at-slack/) | Reported p95 test turnaround falling by over 40% with tiered pipelines, contextual alerting and changes in engineering practice. | Pipeline obligations depend on organizational policy and response ownership. An agent cannot move a required check after merge just because it is slow. |
| [Slack’s agent experiment](https://slack.engineering/agentic-testing-where-agents-fit-in-the-e2e-testing-stack/) | Across over 200 E2E runs, reliability and duration varied by task and execution tool. The task was browser testing. | Test the exact tool contract under multiple trials. A single convincing response does not establish agent reliability. |
| [Buildkite splitting design](https://buildkite.com/resources/blog/beyond-basic-test-splitting-buildkite-s-approach-to-test-suite-parallelization/) and [test distribution docs](https://buildkite.com/docs/pipelines/configure/tests/test-splitting) | Plans test work from historical timings. Per-worker overhead limits achievable speedups. | Evaluate multiple worker counts with setup, download, setup contention and a slowest-shard objective. Require the same test multiset and include total runner cost. |

## Competitors and useful design boundaries

- **Native GitHub and runner platforms.** [GitHub Actions metrics](https://docs.github.com/en/actions/how-tos/administering-github-actions/viewing-github-actions-metrics) exclude skipped runs and runs consuming zero minutes in those views. [WarpBuild](https://www.warpbuild.com/solutions/github-actions-observability) advertises job latency, queue time, CPU, memory and cost on its runners. [Blacksmith](https://docs.blacksmith.sh/blacksmith-runners/ci-optimizations) proposes optimizations based on job history. Offer an explanation when TrimCI’s denominator differs and identify the provider-specific observations required to recommend a runner change.
- **Coding assistants.** [GitHub’s continuous agent recipe](https://docs.github.com/en/copilot/tutorials/automate-workflows/speed-up-ci) already covers finding, changing and comparing CI. [Datadog’s delivery tools for agents](https://docs.datadoghq.com/getting_started/software_delivery_mcp_tools/) include failure investigation and duration trends. [Pipetrics](https://pipetrics.com/docs/github-actions-optimization-mcp) separates telemetry from local source inspection. A chat interface and an MCP endpoint are distribution options. The durable product is a correct, replayable decision record.
- **Test selection.** [Datadog](https://docs.datadoghq.com/cicd/features/test_impact_analysis/) combines coverage data and changed files and permits explicit always-run tests. [Develocity](https://docs.gradle.com/downloads/gradle-plugin-javadoc/4.4.3/com/gradle/develocity/agent/gradle/test/PredictiveTestSelectionMode.html) distinguishes predicted relevant tests from remaining tests for a given input. [Trunk](https://docs.trunk.io/dynamic-ci/guides/reduce-false-skips) checks subsequently observed failures and excludes certain confounded cases. Track covered, uncovered, subsequently tested and unresolved work. Never call absence of a reported miss success.
- **Flakiness.** [BuildPulse](https://buildpulse.io/docs/flaky-tests) reads JUnit results and identifies tests using suite, class, name and file, including a signal for pass/fail on the same tree. A job turning green could also reflect an input change or infrastructure recovery. Ask for structured test evidence before naming a test.
- **Accounting.** [DiffCI’s cost model](https://diffci.com/github-actions-cost-optimization) separates test time, full job runtime, latency and billing and includes setup and fallback. Add agent, instrumentation and experiment overhead to the adoption decision. For self-hosted runners released capacity can be useful even when the bill does not change.

## Three more public source trees inspected

These bring the source review to 24 repositories across both rounds. I inspected pinned source without running third-party code or importing an external agent’s instructions.

| Pinned source | Useful implementation | Where to draw the line |
|---|---|---|
| [GitHub awesome-copilot efficiency guidance](https://github.com/github/awesome-copilot/blob/a76e5d427864407dd014a49602153da65083da3e/skills/github-actions-efficiency/SKILL.md#L40) | Separates live and local evidence and distinguishes elapsed time from runner time. It also contemplates reducing matrix legs without documented commitments. | An undocumented combination can still protect a downstream consumer. Preserve the combination until an owner confirms the contract and controls validate it. |
| [fkirc skip-duplicate-actions](https://github.com/fkirc/skip-duplicate-actions/blob/68d9818f695f5790eaca026a4c1531c4985ccc4b/src/main.ts#L226) | Matches successful prior trees and [includes both sides of renames](https://github.com/fkirc/skip-duplicate-actions/blob/68d9818f695f5790eaca026a4c1531c4985ccc4b/src/main.ts#L318). A [historical issue](https://github.com/fkirc/skip-duplicate-actions/issues/90) reports a chain of skips. | Add a fixture where a prior green result came from a skip. Require original executed evidence. The historical report does not establish a current bug. |
| [Bazel target-determinator](https://github.com/bazel-contrib/target-determinator/blob/d1b674ef82a08553cde3bd48ee423ffe1eb3f11a/pkg/hash_cache.go#L270) | Explains differences in configuration, rule type, implementation, attributes and inputs. | Store reasoned dependency edges. A changed path is one piece of evidence. Use authorized exports from the customer’s build tooling. |

## What would change the recommendation?

1. If platform teams act on the deterministic report as often as on the agent-assisted one, keep the model optional and invest in telemetry.
2. If owners care more about the first failure than passing duration, prioritize failing-path diagnosis and failure-order experiments. Preserve all checks.
3. If many users cannot authorize shared-source access, provide a local export with version IDs and timings, keeping tenant-specific source on their side.
4. If overhead or data gaps dominate attainable improvement, ship a coverage report or no recommendation. Measure whether that report lets a user resolve the gap.
5. Validate the market hypothesis separately. Interview platform owners using their last incident and an actual PR. Ask them to choose an action, show the evidence they would require to approve it, and return with the outcome. Competitor documentation cannot substitute for that test.

### Repeat the numerical checks

Run `python3 docs/research/lld/replay.py` from the checkout. It reads only local CSVs, verifies per-run totals, checks the retry buckets, reproduces the observed aggregator before perturbation and prints all three comparisons. For independent verification use [attempt-specific job responses](https://docs.github.com/en/rest/actions/workflow-jobs) for the IDs in the CSV. The original GitHub listings move as new runs arrive. There was no access to billing exports, branch protection settings or agent benchmark results for these repositories.
