#!/usr/bin/env bash
set -euo pipefail
umask 077

BACKUP_BUCKET="${BACKUP_BUCKET:-}"
DATABASE_PATH="${DATABASE_PATH:-/var/lib/splitledger/splitledger.db}"
SNAPSHOT_PREFIX="${SNAPSHOT_PREFIX:-snapshots}"
SNAPSHOT_DATE="${SNAPSHOT_DATE:-$(date -u +%F)}"
LOCK_FILE="${LOCK_FILE:-/run/splitledger-snapshot/snapshot.lock}"
SQLITE3_BIN="${SQLITE3_BIN:-sqlite3}"
GCLOUD_BIN="${GCLOUD_BIN:-/usr/bin/gcloud}"
GZIP_BIN="${GZIP_BIN:-gzip}"

if ! [[ "$BACKUP_BUCKET" =~ ^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$ ]] || [[ "$BACKUP_BUCKET" == *..* ]]; then
  echo "ERROR: BACKUP_BUCKET is missing or invalid: ${BACKUP_BUCKET}" >&2
  exit 1
fi

if ! [[ "$DATABASE_PATH" =~ ^/[A-Za-z0-9._/-]+$ ]] || [[ "$DATABASE_PATH" == *..* ]]; then
  echo "ERROR: DATABASE_PATH must be a clean absolute path: ${DATABASE_PATH}" >&2
  exit 1
fi

if ! [[ "$SNAPSHOT_PREFIX" =~ ^[A-Za-z0-9._/-]+$ ]] || [[ "$SNAPSHOT_PREFIX" == *..* ]] || [[ "$SNAPSHOT_PREFIX" == /* ]] || [[ "$SNAPSHOT_PREFIX" == */ ]]; then
  echo "ERROR: SNAPSHOT_PREFIX is invalid: ${SNAPSHOT_PREFIX}" >&2
  exit 1
fi

if ! [[ "$SNAPSHOT_DATE" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]]; then
  echo "ERROR: SNAPSHOT_DATE must be YYYY-MM-DD: ${SNAPSHOT_DATE}" >&2
  exit 1
fi

# Verify calendar validity (GNU date silently rolls over invalid dates like 2026-02-30).
normalized_date="$(date -u -d "$SNAPSHOT_DATE" +%F 2>/dev/null || true)"
if [[ "$normalized_date" != "$SNAPSHOT_DATE" ]]; then
  echo "ERROR: SNAPSHOT_DATE is not a valid calendar date: ${SNAPSHOT_DATE}" >&2
  exit 1
fi

day_of_week="$(date -u -d "$SNAPSHOT_DATE" +%u)"   # 1=Mon .. 7=Sun
day_of_month="$(date -u -d "$SNAPSHOT_DATE" +%d)"  # 01 .. 31

if [[ ! -f "$DATABASE_PATH" ]]; then
  echo "ERROR: SQLite database not found at ${DATABASE_PATH}" >&2
  exit 1
fi

# Prevent overlapping runs via non-blocking flock.
if [[ ! -d "$(dirname "$LOCK_FILE")" ]]; then
  echo "ERROR: lock directory does not exist: $(dirname "$LOCK_FILE")" >&2
  exit 1
fi
exec 9>"$LOCK_FILE"
if ! flock -n 9; then
  echo "Snapshot already running (lock held: ${LOCK_FILE}); skipping." >&2
  exit 0
fi

# Ensure all temporary files (including uncompressed DB copy) stay private and are cleaned up on exit/signal.
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/splitledger-snapshot.XXXXXX")"
if [[ "$WORK_DIR" == *"'"* ]] || [[ "$WORK_DIR" == *$'\n'* ]]; then
  rm -rf "$WORK_DIR"
  echo "ERROR: temporary directory contains unsafe characters: ${WORK_DIR}" >&2
  exit 1
fi
cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

snapshot_db="${WORK_DIR}/snapshot.db"
snapshot_gz="${WORK_DIR}/${SNAPSHOT_DATE}.db.gz"

echo "==> [${SNAPSHOT_DATE}] Creating online SQLite backup of ${DATABASE_PATH}..."
"$SQLITE3_BIN" -bail "$DATABASE_PATH" ".timeout 30000" ".backup '${snapshot_db}'"

if [[ ! -s "$snapshot_db" ]]; then
  echo "ERROR: SQLite backup produced an empty file: ${snapshot_db}" >&2
  exit 1
fi

echo "==> [${SNAPSHOT_DATE}] Verifying snapshot integrity..."
integrity="$("$SQLITE3_BIN" -bail "$snapshot_db" "PRAGMA integrity_check;")"
if [[ "$integrity" != "ok" ]]; then
  echo "ERROR: snapshot integrity_check failed: ${integrity}" >&2
  exit 1
fi

echo "==> [${SNAPSHOT_DATE}] Compressing snapshot..."
"$GZIP_BIN" -9 -c "$snapshot_db" > "$snapshot_gz"
if [[ ! -s "$snapshot_gz" ]]; then
  echo "ERROR: gzip produced an empty archive: ${snapshot_gz}" >&2
  exit 1
fi
rm -f "$snapshot_db" "${snapshot_db}-wal" "${snapshot_db}-shm"

gz_bytes="$(wc -c < "$snapshot_gz" | tr -d '[:space:]')"
daily_uri="gs://${BACKUP_BUCKET}/${SNAPSHOT_PREFIX}/daily/${SNAPSHOT_DATE}.db.gz"

# GCS object creation is atomic: partial/failed uploads are never exposed at the destination URI.
echo "==> [${SNAPSHOT_DATE}] Uploading daily snapshot (${gz_bytes} bytes) to ${daily_uri}..."
"$GCLOUD_BIN" storage cp --content-type=application/gzip "$snapshot_gz" "$daily_uri"

if [[ "$day_of_week" == "7" ]]; then
  weekly_uri="gs://${BACKUP_BUCKET}/${SNAPSHOT_PREFIX}/weekly/${SNAPSHOT_DATE}.db.gz"
  echo "==> [${SNAPSHOT_DATE}] Promoting Sunday snapshot to ${weekly_uri}..."
  "$GCLOUD_BIN" storage cp "$daily_uri" "$weekly_uri"
fi

if [[ "$day_of_month" == "01" ]]; then
  monthly_uri="gs://${BACKUP_BUCKET}/${SNAPSHOT_PREFIX}/monthly/${SNAPSHOT_DATE}.db.gz"
  echo "==> [${SNAPSHOT_DATE}] Promoting monthly snapshot to ${monthly_uri}..."
  "$GCLOUD_BIN" storage cp "$daily_uri" "$monthly_uri"
fi

echo "==> [${SNAPSHOT_DATE}] Snapshot backup complete (${gz_bytes} bytes)."
