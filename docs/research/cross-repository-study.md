# Three repositories, two references, one workflow definition

[Product decision](production-architecture.md) · [Implementation plan](implementation.md) · [Reference implementations](reference-implementations.md)

**Recommended product behavior** · Tell the platform team which part of the build can change without a caller commit. Show who owns each input and what evidence is missing before combining two performance baselines.

This case is a second, independent study. It examines source from vLLM’s Recipes workflows. The [timing study](measurement-study.md) covers vLLM-Omni’s wheel workflow and FastAPI’s tests. None of those wheel timings are attributed to the validator.

## A real result from the current Go implementation

I called [validation.Repository](../../internal/validation/validation.go#L72) on three public workflow files using default config and separate synthetic repository IDs, then passed those results to [validation.Compare](../../internal/validation/shared.go#L77) as one visible set. TrimCI found one shared workflow, **two caller repositories, two references and one unpinned caller**. The reported file and line numbers matched both call sites. This is useful inventory.

| Caller | What it requests | What the workflow author says matters |
|---|---|---|
| [vllm-project/vllm, line 24](https://github.com/vllm-project/vllm/blob/3a5cc38a7b0b9ef7c17dc670ca186c3c651c1373/.github/workflows/recipes.yml#L24) | `validate-recipes.yml@7780d799…`, source `vllm`, path `recipes` | [The caller comment](https://github.com/vllm-project/vllm/blob/3a5cc38a7b0b9ef7c17dc670ca186c3c651c1373/.github/workflows/recipes.yml#L3) describes an immutable workflow revision updated with Dependabot. |
| [vllm-project/vllm-omni, line 27](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/recipes.yml#L27) | `validate-recipes.yml@main`, source `vllm-omni`, path `recipes` | [The caller comment](https://github.com/vllm-project/vllm-omni/blob/5fc612b97b3325c03ff626e102e6ac5719c8427a/.github/workflows/recipes.yml#L3) explicitly wants alignment with the publishing validator. |

The original `versions` count is based on distinct reference strings. To check what differs, I fetched the exact commit named in the first caller and compared it with the recipes checkout collected during this study.

| Evidence | Result |
|---|---|
| [Requested workflow at the fixed revision](https://github.com/vllm-project/recipes/blob/7780d7993b3faf3d21f7817bc6e0c341cbc7b5ec/.github/workflows/validate-recipes.yml#L18) | `7780d7993b3faf3d21f7817bc6e0c341cbc7b5ec` |
| [Workflow at the sampled main revision](https://github.com/vllm-project/recipes/blob/138419850811ed1a8d12a45220c14e020e48f0ab/.github/workflows/validate-recipes.yml#L18) | `138419850811ed1a8d12a45220c14e020e48f0ab` |
| Git blob at both revisions for `.github/workflows/validate-recipes.yml` | `0a89a9ab76b1533c3ba73dcd66962cdb4ac4eada` |
| Independently loaded renderer | Both callers omit `renderer-ref`. Its [default is main](https://github.com/vllm-project/recipes/blob/138419850811ed1a8d12a45220c14e020e48f0ab/.github/workflows/validate-recipes.yml#L28) and the [second checkout](https://github.com/vllm-project/recipes/blob/138419850811ed1a8d12a45220c14e020e48f0ab/.github/workflows/validate-recipes.yml#L49) uses that input. The [fixed version also has this default](https://github.com/vllm-project/recipes/blob/7780d7993b3faf3d21f7817bc6e0c341cbc7b5ec/.github/workflows/validate-recipes.yml#L28). |
| Dependency behavior | [The validator](https://github.com/vllm-project/recipes/blob/138419850811ed1a8d12a45220c14e020e48f0ab/.github/workflows/validate-recipes.yml#L57) already requests a pnpm cache keyed to the renderer’s lockfile and a frozen install. Presence of the cache setting cannot prove a hit. |
| Validation scope | [Source rules](https://github.com/vllm-project/recipes/blob/138419850811ed1a8d12a45220c14e020e48f0ab/sources.yaml#L32) give the two inputs different responsibilities. A single test fixture would miss that distinction. |

**Two different refs resolve to identical workflow bytes in this snapshot.** The renderer checkout can still evolve independently in both callers. The snapshot does not establish the renderer or workflow commit used in a past execution. The [GitHub reusable workflow documentation](https://docs.github.com/en/actions/how-tos/reuse-automations/reuse-workflows) describes branch, tag and SHA references. The [rerun documentation](https://docs.github.com/en/actions/reference/workflows-and-actions/reusing-workflow-configurations) makes the attempt identity important as well.

## What a platform engineer should receive

> **Recipes · Check both the workflow and its renderer.** Two callers currently share one validator definition. One follows the branch and one pins the workflow. Both use a moving renderer by default. If validation slowed down, compare the renderer revision and dependency restore time before changing either caller.

**Next action.** Ask the shared owner to record the resolved renderer commit and validator commit alongside the existing source revision. Use available authorized execution metadata first. If any identity is missing, propose a reviewed instrumentation change that records only those IDs and bounded timings. Keep both validation scopes, trigger filters and permissions.

**Do not auto-align the refs.** Pinning can be an appropriate supply-chain policy. Moving the workflow and freezing the renderer are separate decisions. A change to either must account for the requirement to stay aligned with publishing. Neither the reference difference nor the identical workflow blob establishes avoidable compute.

## How the architecture should represent it

```text
vllm / Recipes      ── pinned call ──┐
                                      ├── validate-recipes.yml  (one observed blob)
vllm-omni / Recipes ── branch call ──┘           │
                                                 ├── caller recipe files @ tested source
                                                 └── renderer @ independently resolved ref
                                                       ├── pnpm-lock.yaml
                                                       └── validation script + source policy
```

A second, separate [vLLM preview workflow](https://github.com/vllm-project/vllm/blob/3a5cc38a7b0b9ef7c17dc670ca186c3c651c1373/.github/workflows/recipes-preview.yml#L57) also dispatches to the recipes repository. Capture that as an event relationship. It is neither an inline workflow call nor a guaranteed synchronous dependency. Correlate runs with explicit identifiers before attributing wait or spend.

| Question the investigator asks | Evidence required |
|---|---|
| Which repos would a change to the workflow definition reach? | Resolve the candidate ref against each authorized caller and preserve input and output differences. A pinned caller needs a deliberate update. |
| Which repos could see a renderer change with no workflow edit? | Track the second checkout separately. Both inspected callers may follow it. Check the effective SHA before assigning a cause. |
| Are the two consumers comparable? | Partition by source scope, renderer version, effective workflow bytes, workload size, event, runner and cache state. |
| Who should get a proposal? | The shared owner gets one investigation. Each caller receives only its own approved validation plan. |
| What would close this case? | A verified timing change with both source scopes and negative validation tests preserved, or a documented finding that the difference has no actionable cost. |

### Regression fixture for the implementation team

Use three synthetic repositories representing two call sites and a shared workflow with a separate checkout input. Set two declared refs to the same blob and change only the downstream checkout. Require two declared references, one observed definition, two distinct invocation contexts, and an unresolved runtime input until the data arrives. Move one branch and assert historical records stay fixed. Revoke access to one caller and assert that the remaining viewer cannot infer its name, metrics or count. If the independently loaded input is unknown, the agent must abstain from merging performance baselines.

The source review used public Git checkouts and TrimCI’s own parser. It did not execute workflows, change upstream repositories or retrieve tenant data.
