# TrimCI — Production Engineering Architecture & Coding Standards

This document defines the mandatory system-design patterns, observability rules (modeled after Stripe's Canonical Log Lines & Prefixed IDs), type-safety rules, and edge-case invariants enforced across the TrimCI codebase.

---

## 1. System Design Patterns

1. **Hexagonal Architecture (Ports & Adapters):**
   - **Core Domain (`internal/domain`, `internal/apperr`, `internal/obs`):** Zero external I/O dependencies. Pure types, validated enums, error codes, and structured tracing.
   - **Deterministic Engines (`internal/pricing`, `internal/logparser`, `internal/astutil`, `internal/analyzer`, `internal/patcher`, `internal/benchmark`, `internal/firewall`):** Pure, stateless, thread-safe domain services operating on in-memory models and `io.Reader` streams. Sub-millisecond execution and 100% deterministic unit testability.
   - **Ports & Infrastructure Adapters (`internal/store`, `internal/queue`, `internal/ratelimit`, `internal/ghapp`, `internal/web`):** Explicit Go interfaces (`RepositoryStore`, `JobQueue`, `GitHubClient`) decoupling Postgres (`pgx/v5`), In-Memory test stores, and GitHub REST/GraphQL APIs.
2. **Strategy & Rule-Registry Pattern (`internal/analyzer` & `internal/patcher`):**
   - Each optimization rule implements the `RuleDetector` and `RulePatcher` interfaces and registers deterministically into an immutable registry. Adding or circuit-breaking a rule requires zero changes to the orchestration loop.
3. **Explicit Finite-State Machine (`internal/benchmark`):**
   - Every optimization PR transitions strictly through validated FSM edges (`DETECTED` → `OBSERVING` → `DRAFT_PR_OPENED` → `PASS1_CACHE_PRIMING` → `BENCHMARKING` → `READY_FOR_REVIEW` / `AUTO_CLOSED_REGRESSED` → `MERGED` → `REALIZED_CONFIRMED`). Illegal transitions return `ErrCodeInvalidStateTransition`.
4. **Transactional Queue Pattern (`internal/queue`):**
   - Uses PostgreSQL `FOR UPDATE SKIP LOCKED` so domain state mutations and background job enqueues commit inside the **same ACID transaction**, eliminating dual-write bugs and removing Redis operational overhead.

---

## 2. Stripe-Grade Observability, Request IDs & Function Tracing (`internal/obs`)

1. **Prefixed Resource & Request IDs (Stripe Convention):**
   - Every request/webhook/CLI run/worker job carries a cryptographically random, time-sortable prefixed ID:
     - `req_<hex>` — HTTP / Webhook / CLI / Worker execution correlation ID
     - `org_<hex>` — Organization ID
     - `find_<hex>` — Optimization Finding ID
     - `pr_<hex>` — Optimization PR tracking ID
     - `bench_<hex>` — Benchmark pass ID
     - `qjob_<hex>` — Queue job ID
2. **Mandatory `context.Context` & Function-Level Span Logging:**
   - Every service, store, analyzer, patcher, and adapter entry point accepts `ctx context.Context` as its first parameter (or initializes a scoped span) and invokes:
     ```go
     ctx, span := obs.StartSpan(ctx, "package.FunctionName", slog.String("repo", repoName))
     defer span.End(&err)
     ```
   - Every `span.End(&err)` emits a structured JSON/text canonical log line containing:
     - `request_id` (guaranteed non-empty; auto-minted `req_...` if absent)
     - `span_id` & `parent_span_id` (full call-tree reconstruction)
     - `fn` (exact `package.FunctionName` invoked)
     - `duration_us` / `duration_ms`
     - `status` (`ok` or `error`) and `err_code` (typed `apperr.Code`)
3. **Automatic Secret Redaction:**
   - Any log attribute matching `token`, `secret`, `password`, `authorization`, `private_key`, or `webhook_url` is automatically masked (`[REDACTED]`) inside the `slog.Handler` before reaching stdout.

---

## 3. Enums, Domain Models & Error Handling Rules

1. **Zero Magic Strings:**
   - All finite states and categories are strongly typed Go enums with `IsValid() bool`, `Validate() error`, and `All()` enumerators.
2. **Typed Error Taxonomy (`internal/apperr`):**
   - Never return bare `fmt.Errorf` without a domain code at boundary layers. Wrap causes with `apperr.Wrap(code, op, msg, err)` preserving `errors.Is` and `errors.As`.
3. **Defensive Stream & Arithmetic Bounds:**
   - Every external HTTP body or ZIP archive entry MUST be wrapped in `io.LimitReader` (e.g., `MaxWebhookBytes = 10 MiB`, `MaxLogStreamBytes = 10 MiB`, `MaxZipEntries = 256` to defeat ZIP-bomb attacks).
   - Timestamp subtraction MUST clamp negative durations to `0` (`clock skew` & `run_attempt > 1` protection).
   - HMAC-SHA256 webhook verification MUST use `crypto/hmac.Equal` (constant-time comparison).

---

## 4. Testing Rules (Happy Cases + Hostile Edge Cases)

- Every package MUST ship a `*_test.go` suite run under `go test -race ./...`.
- Every rule & subsystem MUST test:
  1. **Happy Path:** Expected detection, exact `ceil(sec/60)` dollar math, clean comment-preserving YAML patch, 0 `actionlint` errors.
  2. **False-Positive / Safety Guard Path:** Required status check deadlock guard, `merge_group` queue protection, `terraform apply` deploy guard, `pull_request_target` security block, `pnpm` ordering trap, matrix key collision, monorepo `TURBO_TOKEN` skip, fork PR filter, clock skew, `410 Gone` / corrupt ZIP streams.
