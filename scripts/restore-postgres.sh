#!/usr/bin/env bash
# Verified PostgreSQL restore script for TrimCI disaster recovery drills and incident recovery.
# Usage:
#   DATABASE_URL=postgres://... ./scripts/restore-postgres.sh /var/backups/trimci/trimci-20270101T000000Z.dump
#   ./scripts/restore-postgres.sh --verify-only /var/backups/trimci/trimci-20270101T000000Z.dump
set -euo pipefail

VERIFY_ONLY=0
if [[ "${1:-}" == "--verify-only" ]]; then
  VERIFY_ONLY=1
  shift
fi

DUMP_FILE="${1:?usage: restore-postgres.sh [--verify-only] <backup.dump>}"
[[ -f "$DUMP_FILE" ]] || { echo "error: backup file not found: $DUMP_FILE" >&2; exit 1; }

command -v pg_restore >/dev/null 2>&1 || { echo "error: pg_restore not found in PATH" >&2; exit 1; }
command -v sha256sum >/dev/null 2>&1 || { echo "error: sha256sum not found in PATH" >&2; exit 1; }

SUM_FILE="${DUMP_FILE}.sha256"
if [[ -f "$SUM_FILE" ]]; then
  echo "[restore] verifying SHA-256 checksum from ${SUM_FILE}"
  (cd "$(dirname "$DUMP_FILE")" && sha256sum -c "$(basename "$SUM_FILE")")
else
  echo "[restore] warning: checksum file ${SUM_FILE} not found; verifying archive header only" >&2
fi

echo "[restore] inspecting archive table of contents"
TOC_LINES="$(pg_restore --list "$DUMP_FILE" | wc -l | tr -d ' ')"
echo "[restore] archive readable (${TOC_LINES} TOC entries)"

if (( VERIFY_ONLY == 1 )); then
  echo "[restore] --verify-only passed"
  exit 0
fi

: "${DATABASE_URL:?DATABASE_URL must be set for restore}"
command -v psql >/dev/null 2>&1 || { echo "error: psql not found in PATH" >&2; exit 1; }

echo "[restore] restoring ${DUMP_FILE} into target database"
pg_restore \
  --clean \
  --if-exists \
  --no-owner \
  --no-acl \
  --single-transaction \
  --dbname="$DATABASE_URL" \
  "$DUMP_FILE"

echo "[restore] running post-restore integrity checks"
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "
SELECT 'organizations' AS table_name, COUNT(*) AS row_count FROM organizations
UNION ALL SELECT 'repositories', COUNT(*) FROM repositories
UNION ALL SELECT 'findings', COUNT(*) FROM findings
UNION ALL SELECT 'job_queue', COUNT(*) FROM job_queue
UNION ALL SELECT 'trimci_teams_state', COUNT(*) FROM trimci_teams_state
UNION ALL SELECT 'trimci_sessions', COUNT(*) FROM trimci_sessions
ORDER BY table_name;
"

echo "[restore] completed and verified successfully"
