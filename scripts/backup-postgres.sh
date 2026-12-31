#!/usr/bin/env bash
# Atomic, checksummed PostgreSQL backup script for TrimCI staging & production.
# Usage: DATABASE_URL=postgres://... BACKUP_DIR=/var/backups/trimci ./scripts/backup-postgres.sh
set -euo pipefail
umask 077

: "${DATABASE_URL:?DATABASE_URL must be set}"
BACKUP_DIR="${BACKUP_DIR:-./backups}"
BACKUP_RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-14}"
TIMESTAMP="$(date -u +%Y%m%dT%H%M%SZ)"

command -v pg_dump >/dev/null 2>&1 || { echo "error: pg_dump not found in PATH" >&2; exit 1; }
command -v sha256sum >/dev/null 2>&1 || { echo "error: sha256sum not found in PATH" >&2; exit 1; }

mkdir -p "$BACKUP_DIR"
TMP_FILE="$(mktemp "$BACKUP_DIR/.trimci-${TIMESTAMP}.XXXXXX.dump")"
FINAL_FILE="$BACKUP_DIR/trimci-${TIMESTAMP}.dump"
SUM_FILE="${FINAL_FILE}.sha256"

cleanup() {
  rm -f "$TMP_FILE"
}
trap cleanup EXIT

echo "[backup] dumping PostgreSQL database -> ${FINAL_FILE}"
pg_dump \
  --format=custom \
  --compress=6 \
  --no-owner \
  --no-acl \
  --dbname="$DATABASE_URL" \
  --file="$TMP_FILE"

mv "$TMP_FILE" "$FINAL_FILE"
trap - EXIT

(cd "$BACKUP_DIR" && sha256sum "$(basename "$FINAL_FILE")") > "$SUM_FILE"

echo "[backup] verifying archive readability via pg_restore --list"
pg_restore --list "$FINAL_FILE" >/dev/null

if [[ "$BACKUP_RETENTION_DAYS" =~ ^[0-9]+$ ]] && (( BACKUP_RETENTION_DAYS > 0 )); then
  find "$BACKUP_DIR" -maxdepth 1 -type f \( -name 'trimci-*.dump' -o -name 'trimci-*.dump.sha256' \) \
    -mtime +"$BACKUP_RETENTION_DAYS" -delete
fi

SIZE_BYTES="$(stat -c%s "$FINAL_FILE" 2>/dev/null || wc -c < "$FINAL_FILE")"
echo "[backup] completed successfully: ${FINAL_FILE} (${SIZE_BYTES} bytes)"
echo "[backup] checksum: $(cat "$SUM_FILE")"
