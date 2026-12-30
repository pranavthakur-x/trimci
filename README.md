# ⚡ TrimCI — Autonomous GitHub Actions FinOps Autopilot

TrimCI is an ultra-lightweight, single-binary Go GitHub App & CLI that watches GitHub Actions workflow runs, detects wasted compute, opens **surgical, comment-preserving YAML Pull Requests** with **silent Draft-PR live benchmarks**, garbage-collects stale PR caches before hitting GitHub's 10 GB eviction cliff, and blocks new cost regressions on teammate PRs.

---

## Architecture Highlights (1 Go Binary + 1 PostgreSQL 16 DB, Zero Redis)

- **In-Process Open-Source Compilers:** Directly embeds `github.com/rhysd/actionlint` (GitHub Actions schema & `${{ }}` expression AST), `mvdan.cc/sh/v3/syntax` (Bash/POSIX `run:` command AST), and `github.com/goccy/go-yaml` (comment-preserving YAML AST).
- **4-Compiler Closed Verification Gate (Copilot Autofix / Meta SapFix Pattern):** Every patch must pass `actionlint`, `mvdan/sh`, Security non-regression (`pull_request_target` / template-injection check), `0` deleted comments diff hygiene, and Getafix efficacy re-analysis before any branch or PR is created.
- **Silent `draft: true` 2-Pass Live Benchmark:** Opens optimization PRs as `draft: true` (suppressing `CODEOWNERS` notifications), verifies warm-cache speedup on the repo's real CI, and promotes via GraphQL `markPullRequestReadyForReview` **only after** empirical savings are confirmed.
- **4-Lock Anti-Churn Engine:** Shift-Left PR Cost Guardrails, Active 10 GB Merged-Branch Cache Cleaner, Zombie Cron & Flaky Retry Watchdog, and Zero-Login Pinned GitHub Issue Checkbox Control Center.
- **Stripe-Grade Observability:** Prefixed resource IDs (`req_...`, `find_...`, `pr_...`, `spn_...`), `context.Context` parent-child span tracing (`internal/obs`), and automatic secret redaction.

---

## Quick Start

### 1. Build Both Static Binaries (`bin/trimci` & `bin/trimci-server`)
```bash
make build
```

### 2. Audit Any Local Repository Offline (`<15ms`)
```bash
./bin/trimci audit-dir ./testdata/corpus/bloated-monorepo
```

### 3. Audit Any Live GitHub Repository (14-Day Telemetry + Cache Logs)
```bash
export GITHUB_TOKEN="ghp_..." # optional for public repositories
./bin/trimci audit-github cli/cli
```

### 4. Run the API server and Next.js app
```bash
# API + webhooks (in-memory store when DATABASE_URL is unset):
./bin/trimci-server
# Open the API on http://localhost:8080

# Product UI:
cd web && npm install && npm run dev
# Open http://localhost:3000 for the site, or http://localhost:3000/app for the workspace

# Or with PostgreSQL 16 (partitioned tables + FOR UPDATE SKIP LOCKED queue):
docker compose up --build
```

### 5. Run Full Test Suite Under Go Race Detector
```bash
make vet && make test
```
