# Where the profiler loses sight of work

[Decision](production-architecture.md) · [Interactive replay](replay.html) · [20 runs](run-sample.csv) · [229 jobs](job-sample.csv) · [Cross-repository study](cross-repository-study.md) · [Other implementations](reference-implementations.md)

I took the two repositories from the product brief and replayed real public job metadata through the local Go investigation, analyzer and patcher packages. **The investigator covered 48 of 229 timed jobs.** Its exclusions serve a purpose. Today the excluded work disappears from the explanation. The product should account for it without expanding what can be acted on.

## What was observed

| Measurement | [FastAPI tests](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L19) | [vLLM-Omni wheels](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/build_wheel.yml#L38) |
|---|---:|---:|
| Successful first-attempt PR runs | 10 | 10 |
| Positive-duration successful jobs | 209 | 20 |
| Sum of those job durations | 34,338 s | 1,126 s |
| Jobs identified as matrix legs for this study | 153 | 20 |
| Matrix share of sampled runner time | 28,560 s · 83.2% | 1,126 s · 100% |
| Median first job start → last finish | 612.5 s | 123.5 s |
| Same-repository runs / timed jobs | 8 / 184 | 0 / 0 |
| Current Go profile output, runs / jobs / step rows | 8 / 48 / 5 | 0 / 0 / 0 |
| Time in jobs consistent with profile filters | 5,326 s · 15.5% | 0 s |

The coverage rows compare the profile to the **supplied** sample. The investigator returns selected step groups, so I reconstructed the 5,326 s from the durations of eligible jobs. Only some of their steps appear in the profile. These percentages are neither the overall accuracy of TrimCI nor a savings estimate.

### What the Go code returned

The [profiler](../../internal/investigation/profile.go#L103) excludes fork or ambiguous-origin PRs, unsuccessful or later attempts, duplicate names, matrix jobs and reusable workflow calls among other restrictions. The [gateway](../../internal/ghapp/gateway.go#L537) treats missing head repository identity conservatively. For this sample, classify by origin first to avoid double counting.

| Exclusive bucket | Jobs | Seconds |
|---|---:|---:|
| FastAPI outside confirmed same-repo cohort | 25 | 3,723 |
| FastAPI same-repo matrix | 136 | 25,289 |
| FastAPI same-repo remainder | 48 | 5,326 |
| vLLM-Omni outside confirmed same-repo cohort, all matrix | 20 | 1,126 |

Even restricting FastAPI to same-repository runs, **82.6%** of job time was matrix work. The remedy starts with read-only accounting. A label suitable for display can still be too ambiguous to edit.

The five returned FastAPI rows were walltime benchmarks (2,011 s), other benchmarks (1,379 s), generating coverage reports (869 s), memory benchmarks (189 s) and an unnamed step numbered 13 (141 s). Each row had eight samples. The analyzer and checked preview path, with the normal reporting floor bypassed, produced one accepted artifact-retention preview for `test` and one for vLLM-Omni `build`. Two FastAPI `coverage-combine` previews were refused. A preview here means the local patcher accepted a diff. No recommendation was posted or benchmarked. The replay covers these packages only.

## FastAPI

**What the maintainer should see**

> Coverage finished last among the four jobs feeding `test-alls-green` in 9 of 9 runs with tests. After the last test leg, the workflow still took a median **3 min 03 s**. Generating reports took a median **2 min**. Measure HTML generation and the total calculation separately before changing how reports run.

- In nine runs the test job expanded to 17 legs each. The [remaining run](https://github.com/fastapi/fastapi/actions/runs/52834304942) had three timed jobs and no matrix. Keep these cohorts separate. Median observed span with matrix work was 621 s.
- Successful matrix steps included 20,069 s in tests, 3,214 s installing dependencies and 1,972 s setting up Python. The workflow [already filters changes and configures a matrix](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L19), [uses uv caching](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L128) and calls [a coverage wrapper](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/scripts/test-cov.sh#L6) that runs [parallel pytest](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/scripts/test.sh#L7). A generic “enable parallel tests” card would be misleading.
- Across those nine runs [coverage-combine](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L322) finished **123–196 s** later than the next latest direct dependency of [test-alls-green](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L382). Generating reports alone took 85–140 s. In [one example](https://github.com/fastapi/fastapi/actions/runs/52984031651) the last test ended 193 s before the workflow finished and the combined report step took 126 s.
- The profiler’s largest step belongs to `benchmark-walltime`. It is absent from the aggregator’s direct `needs`. The aggregator’s comment expresses intent. Actual required checks and any external gates are unknown. A speedup in walltime benchmarks could save compute without changing this aggregator’s finish time.

**First experiment.** On maintainer-approved identical inputs, instrument the two commands inside the report step, including the time to launch the tooling. Preserve the combined data, HTML upload, summary precision, artifact links, final `--fail-under=100` behavior and allowed skips. If both commands are material and independent, compare sequential and concurrent reporting using isolated inputs and output paths, retaining both exit codes. Reject on missing artifacts, a different percentage, lost failures or higher cost outside the agreed budget. If one command dominates, investigate that command instead. No time can yet be claimed back.

## vLLM-Omni

**What the maintainer should see**

> The two Python builds started a median **70 s** apart. The observed gap ranges from **8 s to 234 s**. Collect ready, queued and started events for the next trusted runs. Keep the source-archive validation in place.

- All 20 jobs are [Python 3.11 and 3.12 matrix legs](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/build_wheel.yml#L38). The workflow already cancels superseded PR work. The [run with the largest start gap](https://github.com/vllm-project/vllm-omni/actions/runs/53045036263) lasted 295 s from first start to last finish. Start skew alone cannot distinguish dispatch, capacity, throttling, concurrency limits or approvals.
- The initial wheel builds took 476 s in total. The validation steps took 305 s. [The second build](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/build_wheel.yml#L61) uses a Git archive, installs the new wheel and compares package data across build paths. Calling this redundant would remove a distinct failure signal. The repository also has [Buildkite work](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.buildkite/cuda/test-ready.yml#L1). This study covers one GitHub Actions workflow.
- No run in this selection passed the same-repository test. Use an isolated numerical summary and clearly label the cohort. Do not feed arbitrary fork text or code to the agent, execute fork content, create a patch from this cohort or use it as a trusted baseline.

## Method and reproducibility

1. On 31 December 2026 UTC, request 30 completed `pull_request` runs for each workflow with the [workflow runs API](https://docs.github.com/en/rest/actions/workflow-runs). Take the first 10 successes with `run_attempt == 1` per response, in returned order. The listing changes over time. Use the IDs in [run-sample.csv](run-sample.csv) for a fixed sample.
2. Request [jobs for attempt 1](https://docs.github.com/en/rest/actions/workflow-jobs) with a page size of 100. Check total count against returned jobs and assert unique job IDs for each run. Keep successful jobs with valid, positive end-minus-start time. Same-repo means matching repository identity. Treat any other result as untrusted. No run logs, repository secrets, private installations, billing data, external PR writes or CI execution were used.
3. Compare the workflow bytes fetched at each reported `head_sha` with the exact study checkout, [FastAPI](https://github.com/fastapi/fastapi/blob/f36b866a78e6593d2d29ea61cf679a543ea81cb7/.github/workflows/test.yml#L1) or [vLLM-Omni](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/build_wheel.yml#L1). All 20 matched. This checks the YAML used for this comparison. It cannot establish the complete merge tree, external action revisions, effective workflow commit, runner image or equality of scripts across all attempts.
4. Map the observed `test (` and `build (` prefixes manually to the two inspected matrices for this study only. Compute runner seconds as the sum of job durations and span as the last completion minus first start. Sort the direct predecessor completion times to measure the last two. Neither span nor their difference measures time from push to required checks passing.
5. Feed normalized runs, jobs, step durations and one workflow into [investigation.Build](../../internal/investigation/investigation.go) separately per repo with synthetic repo ID 1, default config and a fixed clock at 2026-12-31 22:25 UTC. Invoke [Analyze](../../internal/analyzer/analyzer.go) with `IncludeBelowFloor=true`, `ObservationDays=4`, then [PatchAndVerify](../../internal/patcher/patcher.go) on each result. This bypasses sync, auth, stored state, UI, billing and model calls. It exercises the working tree based on `3d9c2eeb` including local edits.
6. [Run-level CSV](run-sample.csv) includes workflow name, SHA, source link, spans and computed totals. [Job-level CSV](job-sample.csv) includes links, normalized roles, timestamps and selected step durations. Empty means absent or inapplicable. The interactive page recomputes its summaries from embedded sample rows. `profile_eligible_by_filters` reconstructs the relevant filters for these fixtures only. The CSVs omit full raw step lists, so repeating the entire Go replay separately requires the public API data.

**Limits.** A convenience sample of two high-activity public workflows, biased toward successes, cannot establish monthly cost, distribution of failures, fleet capacity, customer demand, effect size or prevalence across other repos. In production retain cancelled, failed and retried work in a separate demand view. Include private paid workloads in an opt-in evaluation before marketing any savings.
