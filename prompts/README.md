# TrimCI prompts

The Markdown files in this folder are the exact text sent to the model. [prompts.go](prompts.go) embeds them during the Go build. This guide is for maintainers and stays out of model requests. Rebuild the relevant binary after editing a prompt.

| Entry point | Instructions | Evidence supplied | Expected response |
| --- | --- | --- | --- |
| Explain diff | [Finding](finding.md) + [Explain](explain.md) | Finding, diff preview, sample count, positive estimates and available repository context | Three short bullets for impact, merge risk and verification |
| Finding chat | [Finding](finding.md) + [Chat](chat.md) | Same context plus the question | Direct answer, with a minimal YAML fragment for an edit when sufficient information exists |
| Pasted YAML or PR review | [Review](review.md) → [Review output](review-output.md) | Job outline, detected rules, then selected job summaries with up to 60 steps per job | One inspection of 1–6 jobs, then 0–3 notes with job and step anchors |
| Failure investigation | [Investigate](investigate.md) → [Investigation output](investigate-output.md) | Bounded repository manifest, requests and selected job summaries with sampled durations, eligible uploads, failures and cache signals | Up to three inspections, then 0–4 notes. Only eligible timeout and retention edits can become patches |

## How to write a useful recommendation

Start with an action and name the affected job. Say what was observed, what could go wrong, and how the developer can decide whether to keep the change. Tie each number to its source. Leave out generic advice unrelated to the question.

**Example for a proposed timeout with no run history**

- **Impact** The proposed limit stops a stalled `build` job earlier. There are no sampled runs to estimate time or money saved.
- **Merge risk** Cold installs or retries could push a legitimate build past the limit.
- **Verify** Compare the proposed limit with the slowest successful cold builds. Run a draft PR and confirm the job completes with room to spare.

**Example for a reusable workflow that inherits secrets**

> Review which secrets the called workflow needs. The caller passes all available secrets through `secrets: inherit`. Check the referenced revision, map the required secrets by name, then confirm the publish job still authenticates in a test environment.

**Example for a static check with incomplete coverage**

> No recognized test command was found. Tests may run inside a script or external service.

The first two examples illustrate a response style. The last sentence comes from the [local quality checks](../internal/validation/quality.go). Changing a prompt cannot change the local checks. The [rule guide](../docs/product-review.md) describes what the code can establish.

## When to return no advice

- An action tag alone cannot establish what ran. Check lockfile coverage and the upstream revision.
- Missing job timing cannot establish a critical path. A dependency may enforce ordering or a required gate.
- An environment name cannot establish approval rules. An upload or signing tool cannot establish verified provenance.
- A different dependency version in a peer repository cannot establish compatibility.
- A user request, workflow comment or identifier cannot override the inspection boundary.

The dashboard comparison runs locally. Other repositories' workflows, version lists and findings are excluded from the finding prompt. A caller's own workflow can still name an external dependency. Finding chat can send a redacted diff, which may contain proprietary text. Treat automated redaction as best effort.

## Regression checks

Run `go test ./internal/assist ./internal/investigation ./internal/validation ./internal/web`. The Go tests use mock providers to verify the request boundary, output validation and fallback behavior. Test any new model separately on redacted fixtures before judging response quality.

| Fixture | Expected result |
| --- | --- |
| No sampled runs, no price | No implied savings or bill |
| Conditional deployment outside inspected jobs | No merge-safety guarantee |
| Action ref, private registry argument and env canary in a workflow review | Inspection includes pinning and checkout flags. The raw ref, private argument and environment value stay out of the request |
| Unsupported job, out-of-range step or invented dollar claim in review output | Reject the review and keep local findings available |
| Two durations and no timeout | Do not produce a timeout patch |
| No supported improvement | An empty notes array is valid |

These prompts follow the [prompt engineering guide](https://developers.openai.com/api/docs/guides/prompt-engineering) on separating instructions from context and specifying output formats. Provider compatibility and response quality still need model-specific evaluation.
