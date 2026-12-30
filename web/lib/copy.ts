export const RULE_TITLES: Record<string, string> = {
  CONCURRENCY_CANCEL: "Cancel outdated runs",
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
    "When a pull request gets a new commit, older runs of this workflow keep going. Canceling those outdated runs saves the minutes they would have used.",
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

export const ISSUE_GROUPS = [
  { key: "open", title: "To do", status: "open" },
  { key: "pr_created", title: "In progress", status: "pr_created" },
  { key: "snoozed", title: "Later", status: "snoozed" },
  { key: "resolved", title: "Done", status: "resolved" },
] as const;

export const YAML_PRESETS: Record<string, string> = {
  macos_overkill: `name: Web App CI
on: [push, pull_request]

jobs:
  build:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - run: |
          npm ci
          npm run build
`,
  docker_pinned: `name: Container Build
on:
  pull_request:

jobs:
  container:
    runs-on: ubuntu-latest-8-cores
    steps:
      - uses: actions/checkout@v4
      - uses: docker/build-push-action@v6
        with:
          context: .
          push: false
`,
  micro_jobs: `name: Checks
on:
  pull_request:

jobs:
  format-check:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: npm run fmt:check
  type-check:
    runs-on: ubuntu-latest
    needs: format-check
    steps:
      - uses: actions/checkout@v4
      - run: npm run typecheck
`,
  secret_guard: `name: Deploy
on: [push]

jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: echo "Token ghp_1234567890abcdefghijklmnopqrstuvwx"
`,
};

export const DEFAULT_AUDIT_YAML = YAML_PRESETS.macos_overkill;

export const COMPARE_BEFORE = `name: Core API CI
on:
  pull_request:
concurrency:
  group: \${{ github.workflow }}-\${{ github.ref }}
  cancel-in-progress: true
jobs:
  test:
    runs-on: ubuntu-latest
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          cache: true
      - run: go test ./...`;

export const COMPARE_AFTER = `name: Core API CI
on: [push, pull_request]
jobs:
  test:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: go test ./...`;
