# TrimCI Operations Runbook (Phase 1 Production Readiness)

This runbook covers staging deployment, persistent sessions, monitoring & alerts, PostgreSQL backups & recovery, Stripe billing reconciliation, and read-only field trial gates.

See the [workflow evidence pilot](evidence-pilot.md) for workspace selection, collection limits, verification and rollback.

## 1. Staging Deployment

1. Copy `.env.staging.example` to `.env.staging` and populate non-default secrets:
   - `POSTGRES_PASSWORD`: 32+ random characters.
   - `SESSION_SECRET`: 32+ byte random hex (`openssl rand -hex 32`). Used for cookie HMAC **and** AES-256-GCM encryption of OAuth tokens stored in `trimci_sessions`.
   - `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET`, `GITHUB_WEBHOOK_SECRET`, `GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY_PEM`.
   - `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`, `STRIPE_PRICE_CREDITS` (test keys in staging).
   - `TRIMCI_METRICS_TOKEN`: Bearer token for Prometheus scrapes of `GET /metrics`.
   - `TRIMCI_ALERT_WEBHOOK_URL`: HTTPS webhook (Slack / PagerDuty / Alertmanager) for critical & warning operational alerts.
2. Start the staging stack:
   ```sh
   docker compose -f docker-compose.staging.yml --env-file .env.staging up -d --build
   ```
3. Verify readiness:
   ```sh
   curl -fsS http://127.0.0.1:8080/healthz
   curl -fsS http://127.0.0.1:8080/readyz
   ```

## 2. Persistent Sessions & Secret Rotation

- User OAuth tokens are encrypted with **AES-256-GCM** (random 96-bit nonce, AAD bound to `sid:login`) and persisted in PostgreSQL (`trimci_sessions`). Sessions survive server restarts and rolling deployments.
- Expired rows in `trimci_sessions` are automatically pruned every 5 minutes by the server maintenance loop.
- **Rotating `SESSION_SECRET`**: Changing `SESSION_SECRET` invalidates all active cookies and encrypted tokens immediately (clean force-logout). Schedule during low traffic or after an incident.

## 3. Monitoring, Readiness & Alerting

### Health & Readiness Probes
- `GET /healthz`: Liveness probe (`200 OK`).
- `GET /readyz`: Readiness probe that pings PostgreSQL, measures DB latency, and reports storage mode and dead-letter queue count (`503 Service Unavailable` when DB is unreachable).

### Prometheus Metrics (`GET /metrics`)
- Protected by `Authorization: Bearer <TRIMCI_METRICS_TOKEN>`. If `TRIMCI_METRICS_TOKEN` is unset, only loopback requests (`127.0.0.1` / `::1`) are allowed.
- Key metrics:
  - `trimci_database_up` (alert if `== 0` for `> 1m`)
  - `trimci_http_errors_5xx_total` (alert on sudden rate spike `> 5` in 5m)
  - `trimci_queue_dead_current` and `trimci_queue_jobs_dead_total` (alert if `> 0`)
  - `trimci_stripe_webhooks_total{event_type,outcome}` (alert on `outcome="error"` or `outcome="invalid_signature"`)
  - `trimci_credits_granted_total`, `trimci_credits_debited_total`, `trimci_credits_refunded_total`
  - `trimci_active_sessions`

### Built-in Operational Alerts (`TRIMCI_ALERT_WEBHOOK_URL`)
Alerts are SSRF-validated (external HTTPS only), rate-limited with a 5-minute per-key cooldown, and triggered automatically on:
- Recovered HTTP panics (`critical`)
- Database readiness or janitor reconciliation failures (`critical`)
- Background job dead-letter transitions (`warning`)
- Stripe charge disputes (`critical`) or refunds where workspace credits were already spent (`warning`)

## 4. Backups & Disaster Recovery

### Automated Daily Backups
Schedule `scripts/backup-postgres.sh` via cron or systemd timer (recommended: daily at `02:00 UTC`, 14-day retention):
```sh
DATABASE_URL="$DATABASE_URL" BACKUP_DIR=/var/backups/trimci BACKUP_RETENTION_DAYS=14 \
  ./scripts/backup-postgres.sh
```
Each backup produces an atomic custom-format dump (`trimci-<UTC>.dump`) and a `.sha256` checksum, and verifies archive integrity with `pg_restore --list`.

### Weekly Verification & Recovery Drill
1. Checksum & archive verification (non-destructive):
   ```sh
   ./scripts/restore-postgres.sh --verify-only /var/backups/trimci/trimci-<UTC>.dump
   ```
2. Full restore into a disposable database (recommended weekly DR test):
   ```sh
   DATABASE_URL="postgres://trimci:...@localhost:5432/trimci_dr_test?sslmode=disable" \
     ./scripts/restore-postgres.sh /var/backups/trimci/trimci-<UTC>.dump
   ```
   The script restores inside a single transaction and prints row counts for `organizations`, `repositories`, `findings`, `job_queue`, `trimci_teams_state`, and `trimci_sessions`.

## 5. Stripe Billing & Credit Accounting Verification

- Configure Stripe webhooks to deliver:
  - `checkout.session.completed`
  - `checkout.session.async_payment_succeeded`
  - `charge.refunded`
  - `charge.dispute.created`
- Every Checkout Session signs `metadata[workspace_id]`, `metadata[credits]`, and `metadata[signature]` (HMAC-SHA256) on both the Checkout Session and `payment_intent_data[metadata]`.
- All grants, scan/PR/AI debits, automatic failed-job refunds, Stripe refunds (full and partial), and charge disputes are recorded idempotently in the workspace credit ledger (`GET /api/v1/billing/ledger`, owner/admin only) with an invariant check (`accounting_balanced`).

## 6. Read-Only Field Trial Gate (Before Onboarding Paying Pilot Customers)

1. Run read-only corpus verification in CI:
   ```sh
   ./bin/trimci field-trial verify-corpus testdata/fieldtrial
   ```
2. Run read-only field trials scaling `1 -> 3 -> 10-20` repositories:
   ```sh
   ./bin/trimci field-trial run --repos owner/repo1,owner/repo2 --top 5 --out trial-manifest.json
   ```
3. Record independent maintainer verdicts (`applicable_correct`, `correct_unwanted`, `incorrect`, `unsafe`, `insufficient_evidence`) and score:
   ```sh
   ./bin/trimci field-trial score trial-manifest.json --out trial-scorecard.md --strict
   ```
4. **Release gate**: `PASS` requires `>= 45/50` applicable & technically correct findings, `>= 16/20` known eligible cases detected, `0` negative-control false patches, and `0` unsafe checked edits. Smaller samples remain `INCONCLUSIVE`. Any unsafe checked edit blocks that rule.
