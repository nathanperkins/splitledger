#!/bin/sh
set -eu

DATABASE_PATH="${DATABASE_PATH:-/data/splitledger.db}"
LITESTREAM_GCS_BUCKET="${LITESTREAM_GCS_BUCKET:-}"
LITESTREAM_GCS_PATH="${LITESTREAM_GCS_PATH:-db/splitledger.db}"
LITESTREAM_SYNC_INTERVAL="${LITESTREAM_SYNC_INTERVAL:-10s}"

matches() {
	printf '%s\n' "$1" | grep -Eq "$2"
}

has_dotdot() {
	case "$1" in
		*..*|".."*)
			return 0
			;;
		*)
			return 1
			;;
	esac
}

if [ -n "$LITESTREAM_GCS_BUCKET" ]; then
	if ! matches "$LITESTREAM_GCS_BUCKET" '^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$' || has_dotdot "$LITESTREAM_GCS_BUCKET"; then
		echo "ERROR: LITESTREAM_GCS_BUCKET is invalid" >&2
		exit 1
	fi
	if ! matches "$LITESTREAM_GCS_PATH" '^[A-Za-z0-9._/-]+$' || has_dotdot "$LITESTREAM_GCS_PATH" || [ "${LITESTREAM_GCS_PATH#/}" != "$LITESTREAM_GCS_PATH" ]; then
		echo "ERROR: LITESTREAM_GCS_PATH is invalid" >&2
		exit 1
	fi
	if ! matches "$LITESTREAM_SYNC_INTERVAL" '^[0-9]+(ms|s|m|h)$'; then
		echo "ERROR: LITESTREAM_SYNC_INTERVAL is invalid (expected e.g. 10s, 1m)" >&2
		exit 1
	fi
	if ! matches "$DATABASE_PATH" '^/[A-Za-z0-9._/-]+$' || has_dotdot "$DATABASE_PATH"; then
		echo "ERROR: DATABASE_PATH is invalid (must be a clean absolute path)" >&2
		exit 1
	fi

	CONFIG_FILE="/tmp/litestream.yml"
	umask 077
	printf 'dbs:\n  - path: "%s"\n    replica:\n      type: gcs\n      bucket: "%s"\n      path: "%s"\n      sync-interval: "%s"\n' \
		"$DATABASE_PATH" \
		"$LITESTREAM_GCS_BUCKET" \
		"$LITESTREAM_GCS_PATH" \
		"$LITESTREAM_SYNC_INTERVAL" > "$CONFIG_FILE"

	# Restore synchronously before starting SplitLedger so the database exists before SQLite opens it.
	litestream restore -if-db-not-exists -if-replica-exists -config "$CONFIG_FILE" "$DATABASE_PATH"

	exec litestream replicate -config "$CONFIG_FILE" -exec /usr/local/bin/splitledger
fi

exec /usr/local/bin/splitledger
