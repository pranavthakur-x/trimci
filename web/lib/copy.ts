export const RULE_TITLES: Record<string, string> = {
  CONCURRENCY_CANCEL: "Review overlapping PR runs",
  DUPLICATE_PUSH_PR_TRIGGER: "Stop running CI twice",
  MISSING_PATH_FILTERS: "Skip CI for docs-only changes",
  MISSING_DEP_CACHE: "Cache dependencies",
  BROKEN_OR_THRASHING_CACHE: "Fix the dependency cache",
  MISSING_DOCKER_GHA_CACHE: "Cache Docker layers",
  MISSING_JOB_TIMEOUT: "Add a time limit",
  ARTIFACT_RETENTION_BLOAT: "Keep artifacts for 7 days",
  MICRO_JOB_ROUNDING_TAX: "Combine tiny jobs",
  MACOS_WINDOWS_OVERKILL: "Use Linux runners",
  ARM64_RUNNER_ARBITRAGE: "Use cheaper ARM runners",
  OVERSIZED_RUNNER_RIGHTSIZE: "Use a smaller runner",
  SHALLOW_CHECKOUT_OPTIMIZATION: "Clone less git history",
  CRITICAL_PATH_PARALLEL_SHARD: "Run jobs in parallel",
};

export const RULE_SUMMARIES: Record<string, string> = {
  CONCURRENCY_CANCEL:
    "Check whether older workflow runs can stop when the same PR receives a new commit.",
  DUPLICATE_PUSH_PR_TRIGGER:
    "Push and pull request triggers can run the same commit twice. Keep push coverage for branches that need it, including branches without open pull requests.",
  MISSING_PATH_FILTERS:
    "Some pull requests only change documentation. Check that skipping work preserves required checks and documentation tests. Savings are an upper bound because setup can still run.",
  MISSING_DEP_CACHE:
    "This job installs dependencies without an explicit cache. Verify the lockfile path, then compare cold and warm runs.",
  BROKEN_OR_THRASHING_CACHE:
    "The cache key changes too often, or later runs rarely reuse what was saved. Fixing the key lets later runs restore the earlier cache.",
  MISSING_DOCKER_GHA_CACHE:
    "The Docker build rebuilds layers that have not changed. Saving those layers in the GitHub Actions cache speeds up later builds.",
  MISSING_JOB_TIMEOUT:
    "This job has no time limit, so a hung test can run for up to 6 hours. A timeout stops the job when it has clearly stalled.",
  ARTIFACT_RETENTION_BLOAT:
    "Uploaded artifacts are kept for 90 days by default. Test and pull request artifacts rarely need more than 7 days.",
  MICRO_JOB_ROUNDING_TAX:
    "Several very short jobs each get billed for a full minute. Combining them into one job avoids paying that rounding more than once.",
  MACOS_WINDOWS_OVERKILL:
    "No platform-specific tools were detected. Run the job on Linux and check native dependencies and required OS coverage before switching.",
  ARM64_RUNNER_ARBITRAGE:
    "This job runs on a large x64 Linux machine. The same size ARM machine costs less per minute for this kind of work.",
  OVERSIZED_RUNNER_RIGHTSIZE:
    "This job uses a large runner that it does not fill. Benchmark a smaller runner to check memory usage and build time.",
  SHALLOW_CHECKOUT_OPTIMIZATION:
    "Checkout downloads the full git history, but no step in this job reads that history. A shallow clone is enough.",
  CRITICAL_PATH_PARALLEL_SHARD:
    "No artifact exchange was detected. Confirm that the upstream job is not a required gate before running these jobs in parallel.",
};

export type ImpactCategory = "money" | "time" | "cache" | "storage" | "guardrail";

export type RuleImpactMeta = {
  categories: ImpactCategory[];
  headline: string;
  detail: string;
  shortLabel: string;
  timeFallbackValue: string;
  timeFallbackNote: string;
  cacheOrRiskValue: string;
  cacheOrRiskNote: string;
  standard: string;
  validationSteps: string[];
};

export const IMPACT_LABELS: Record<ImpactCategory, string> = {
  money: "Saves money",
  time: "Saves time",
  cache: "Saves cache",
  storage: "Saves storage",
  guardrail: "Cost guardrail",
};

export const RULE_IMPACT: Record<string, RuleImpactMeta> = {
  CONCURRENCY_CANCEL: {
    categories: ["guardrail"],
    headline: "Review overlapping PR runs",
    detail: "A new revision can make work on an older commit unnecessary.",
    shortLabel: "Review cancellation",
    timeFallbackValue: "Needs PR history",
    timeFallbackNote: "Compare overlapping jobs on the same PR.",
    cacheOrRiskValue: "Review required",
    cacheOrRiskNote: "Check that stopping this workflow is safe.",
    standard: "GitHub Actions concurrency",
    validationSteps: [
      "Check for deployment, publishing, migrations and cleanup work that must finish.",
      "If you enable cancellation, push a second commit while a test PR is running. Check that the older run stops and the newer one finishes.",
      "Confirm that all required checks report on the latest revision.",
    ],
  },
  DUPLICATE_PUSH_PR_TRIGGER: {
    categories: ["money", "time"],
    headline: "Eliminates double CI runs on PR commits",
    detail:
      "Stops running the exact same commit twice when both broad push and pull_request triggers fire together.",
    shortLabel: "Stops double runs",
    timeFallbackValue: "Compare duplicate runs",
    timeFallbackNote: "Check how often push and PR runs share the same commit.",
    cacheOrRiskValue: "No cache regression",
    cacheOrRiskNote: "Keeps push coverage on default/release branches intact.",
    standard: "GitHub Actions Trigger Hygiene",
    validationSteps: [
      "Confirm branches without open PRs do not require CI unless listed under push.branches.",
      "Verify branch protection required status checks match the remaining trigger event.",
    ],
  },
  MISSING_PATH_FILTERS: {
    categories: ["money", "time"],
    headline: "Skips full CI on docs-only commits",
    detail:
      "Avoids starting build and test jobs when a pull request only touches Markdown or documentation files.",
    shortLabel: "Skips docs-only CI",
    timeFallbackValue: "Check docs-only runs",
    timeFallbackNote: "Exact monthly minutes depend on how often docs-only PRs occur.",
    cacheOrRiskValue: "No cache change",
    cacheOrRiskNote: "Does not alter code build caches.",
    standard: "GitHub Actions Path Filtering Standard",
    validationSteps: [
      "Check branch protection because skipped workflows can leave required checks pending.",
      "Keep docs linters or link checkers outside paths-ignore if documentation is validated in CI.",
    ],
  },
  MISSING_DEP_CACHE: {
    categories: ["time", "cache", "money"],
    headline: "Reuses packages across CI runs",
    detail:
      "Caches lockfile-pinned dependencies so runners don’t re-download packages from the network on every commit.",
    shortLabel: "Adds dependency cache",
    timeFallbackValue: "Needs warm-run baseline",
    timeFallbackNote: "Compare cold vs. warm install duration once 2+ runs complete.",
    cacheOrRiskValue: "Uses Actions cache",
    cacheOrRiskNote: "Keyed to lockfile hash so stale dependencies automatically invalidate.",
    standard: "GitHub Actions Dependency Caching",
    validationSteps: [
      "Verify the lockfile path matches your repository layout (especially in monorepos).",
      "Compare a cold install with a second run on the same lockfile. Check for a hit and measure the time difference.",
    ],
  },
  BROKEN_OR_THRASHING_CACHE: {
    categories: ["cache", "time"],
    headline: "Improve cache reuse",
    detail:
      "Stabilizes volatile cache keys so subsequent runs restore warm caches instead of creating duplicate entries every run.",
    shortLabel: "Fixes cache thrash",
    timeFallbackValue: "Needs warm-run baseline",
    timeFallbackNote: "Restoring hits eliminates repeated cold dependency installs.",
    cacheOrRiskValue: "Check cache pressure",
    cacheOrRiskNote: "Prevents per-commit cache bloat from evicting active entries.",
    standard: "GitHub Actions Cache Lifecycle",
    validationSteps: [
      "Ensure the cache key depends on lockfile hashes rather than github.sha or timestamps.",
      "Compare cache use with your configured storage limit after repeated runs.",
    ],
  },
  MISSING_DOCKER_GHA_CACHE: {
    categories: ["time", "cache", "money"],
    headline: "Caches unchanged Docker build layers",
    detail:
      "Persists Buildx layers in GitHub Actions cache (`type=gha`) so unchanged Dockerfile layers aren’t rebuilt every run.",
    shortLabel: "Caches Docker layers",
    timeFallbackValue: "Needs warm-build baseline",
    timeFallbackNote: "Savings scale with Dockerfile layer count and build frequency.",
    cacheOrRiskValue: "Uses GHA Buildx cache",
    cacheOrRiskNote: "Watch total repo cache usage (10 GB default cap) on large images.",
    standard: "Docker Buildx CI Best Practice",
    validationSteps: [
      "Confirm docker/setup-buildx-action runs before docker/build-push-action.",
      "Verify cache-from / cache-to uses mode=max only if cache stays safely below 8 GB.",
    ],
  },
  MISSING_JOB_TIMEOUT: {
    categories: ["guardrail", "time"],
    headline: "Set an explicit job timeout",
    detail:
      "Without timeout-minutes, a deadlocked test or hanging network call occupies a runner for up to 360 minutes (6 hours).",
    shortLabel: "Prevents 6h hangs",
    timeFallbackValue: "Limits stalled runs",
    timeFallbackNote: "Check the proposed timeout against slow successful runs.",
    cacheOrRiskValue: "Runaway-bill guardrail",
    cacheOrRiskNote: "Protects CI queues and prevents runaway minute drain on hangs.",
    standard: "GitHub Actions Reliability & Cost Guardrail",
    validationSteps: [
      "Compare the proposed limit with slow successful runs, including cold builds.",
      "Leave enough time for retries and integration tests.",
    ],
  },
  ARTIFACT_RETENTION_BLOAT: {
    categories: ["storage", "money"],
    headline: "Set a retention period for temporary artifacts",
    detail:
      "Compare the proposed retention period with repository settings and download needs.",
    shortLabel: "Limits artifact storage",
    timeFallbackValue: "No runtime change",
    timeFallbackNote: "Storage optimization — job execution speed stays identical.",
    cacheOrRiskValue: "Explicit retention",
    cacheOrRiskNote: "Check current policy before shortening retention.",
    standard: "GitHub Actions Storage Governance",
    validationSteps: [
      "Confirm no compliance audit or release download flow depends on these PR artifacts after 7 days.",
      "Leave release/tag workflows at longer retention windows when needed.",
    ],
  },
  MICRO_JOB_ROUNDING_TAX: {
    categories: ["money", "time"],
    headline: "Eliminates whole-minute billing rounding waste",
    detail:
      "GitHub rounds every job up to a full billed minute. Combining tiny sub-40s jobs cuts repeated VM boot and rounding overhead.",
    shortLabel: "Cuts rounding waste",
    timeFallbackValue: "Needs run timing data",
    timeFallbackNote: "Compare setup time and concurrency before combining jobs.",
    cacheOrRiskValue: "Fewer cold checkouts",
    cacheOrRiskNote: "Shares one checkout and toolchain setup across steps.",
    standard: "GitHub Actions Runner Efficiency",
    validationSteps: [
      "Update branch protection required check names if separate job names are combined.",
      "Verify combined steps still report clear failure output in job logs.",
    ],
  },
  MACOS_WINDOWS_OVERKILL: {
    categories: ["money"],
    headline: "Moves OS-agnostic job to Ubuntu Linux",
    detail:
      "Compare runner prices and job durations for workloads that can run on Linux.",
    shortLabel: "Check Linux compatibility",
    timeFallbackValue: "Compare runner duration",
    timeFallbackNote: "Measure queue and setup time on both platforms.",
    cacheOrRiskValue: "Separate OS cache key",
    cacheOrRiskNote: "Cache keys using runner.os will prime once on Linux.",
    standard: "GitHub Actions Runner Right-Sizing",
    validationSteps: [
      "Verify no step requires Xcode, Swift, Safari/WebKit, or Windows-specific binaries.",
      "Run the full test suite on ubuntu-latest in a draft PR before merging.",
    ],
  },
  ARM64_RUNNER_ARBITRAGE: {
    categories: ["money"],
    headline: "Lower per-minute cost on ARM64 runners",
    detail:
      "GitHub-hosted larger ARM64 Linux runners cost less per minute than equivalent x64 runners for portable runtimes.",
    shortLabel: "Lower ARM64 cost",
    timeFallbackValue: "Benchmark ARM64",
    timeFallbackNote: "Benchmark p50 job duration on ARM64 before switching permanently.",
    cacheOrRiskValue: "Architecture-scoped cache",
    cacheOrRiskNote: "Include runner.arch in cache keys if native addons are compiled.",
    standard: "Cloud Compute Architecture Optimization",
    validationSteps: [
      "Check for x86-only native binaries or Docker base images without linux/arm64 manifests.",
      "Compare 5–10 ARM64 runs against your x64 duration baseline.",
    ],
  },
  OVERSIZED_RUNNER_RIGHTSIZE: {
    categories: ["money"],
    headline: "Right-sizes an underutilized larger runner",
    detail:
      "Matches runner vCPU/RAM tier to actual job workload instead of paying for idle cores.",
    shortLabel: "Right-sizes runner",
    timeFallbackValue: "Benchmark p50 duration",
    timeFallbackNote: "Ensure build time doesn’t rise enough to offset the lower per-minute rate.",
    cacheOrRiskValue: "No cache change",
    cacheOrRiskNote: "Retains existing cache keys and OS environment.",
    standard: "FinOps Compute Right-Sizing",
    validationSteps: [
      "Monitor peak memory and wall-clock time on the smaller runner in a draft PR.",
      "Confirm no out-of-memory (exit code 137) failures occur during compilation or tests.",
    ],
  },
  SHALLOW_CHECKOUT_OPTIMIZATION: {
    categories: ["time"],
    headline: "Clones only the current commit (shallow)",
    detail:
      "Removes fetch-depth: 0 when no step reads full git history, speeding up actions/checkout and reducing transfer.",
    shortLabel: "Faster git checkout",
    timeFallbackValue: "Scales with repo history",
    timeFallbackNote: "Larger git histories save more seconds on every single job run.",
    cacheOrRiskValue: "Less git bandwidth",
    cacheOrRiskNote: "No impact on Actions cache storage.",
    standard: "GitHub Actions Checkout Best Practice",
    validationSteps: [
      "Confirm no step runs git log, git describe --tags, or semantic-release/git-diff against older commits.",
    ],
  },
  CRITICAL_PATH_PARALLEL_SHARD: {
    categories: ["time"],
    headline: "Runs independent CI jobs in parallel",
    detail:
      "Removes unnecessary `needs:` dependencies so independent checks execute simultaneously and cut PR wall-clock wait.",
    shortLabel: "Faster PR feedback",
    timeFallbackValue: "Cuts PR critical path",
    timeFallbackNote: "Total runner minutes stay similar while developer wait time drops.",
    cacheOrRiskValue: "No cache change",
    cacheOrRiskNote: "Independent jobs read from the same warm repository cache.",
    standard: "CI Critical-Path Parallelization",
    validationSteps: [
      "Confirm the downstream job does not depend on artifacts, outputs, or side effects from the upstream job.",
      "Confirm branch protection still requires both jobs to succeed before merge.",
    ],
  },
};

export const ISSUE_GROUPS = [
  { key: "open", title: "To do", status: "open" },
  { key: "pr_created", title: "In progress", status: "pr_created" },
  { key: "snoozed", title: "Later", status: "snoozed" },
  { key: "resolved", title: "Done", status: "resolved" },
] as const;
