#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

RESTORE_TEST=false
if [[ "${1:-}" == "--restore-test" ]]; then
  RESTORE_TEST=true
fi

load_tf_outputs

if [[ "$RESTORE_TEST" == "true" ]]; then
  echo "==> Running non-destructive Litestream restore test on ${TF_INSTANCE_NAME}..."
  vm_ssh "${REMOTE_COMPOSE} exec -T splitledger sh -c 'set -eu; trap \"rm -f /tmp/verify.db\" EXIT; litestream restore -config /tmp/litestream.yml -o /tmp/verify.db /data/splitledger.db && ls -lh /tmp/verify.db'"
  echo "Restore test passed."
  exit 0
fi

echo "==> Checking VM containers, health, cloudflared, timers, and disk..."
vm_ssh "bash -euo pipefail -s" <<'REMOTE'
REMOTE_COMPOSE="sudo docker compose -f /opt/splitledger/docker-compose.yml --env-file /opt/splitledger/splitledger.env"
echo '--- Containers ---'
${REMOTE_COMPOSE} ps </dev/null
echo ''
echo '--- Local /api/health ---'
curl -sf --max-time 5 http://127.0.0.1:8080/api/health </dev/null && echo ''
echo ''
echo '--- Recent cloudflared logs ---'
${REMOTE_COMPOSE} logs --tail=10 cloudflared </dev/null
echo ''
echo '--- Backup timers ---'
systemctl list-timers --no-pager splitledger-sync-attachments.timer splitledger-snapshot.timer
if ! systemctl is-active --quiet splitledger-snapshot.timer; then
  echo 'WARNING: splitledger-snapshot.timer is not active (re-run startup script or reboot after applying Terraform).' >&2
fi
echo ''
echo '--- Disk & Memory ---'
df -h / /var/lib/splitledger
free -h
echo ''
echo '--- Reboot Status ---'
if [[ -f /var/run/reboot-required ]]; then
  echo 'Reboot required (run: sudo reboot via task deploy:ssh)'
  cat /var/run/reboot-required.pkgs 2>/dev/null || true
else
  echo 'No reboot required.'
fi
REMOTE

echo ""
echo "==> Checking GCS backups in gs://${TF_BACKUP_BUCKET}/db/..."
if GCS_LIST="$(gcloud storage ls -l -r "gs://${TF_BACKUP_BUCKET}/db/" 2>&1)"; then
  printf '%s\n' "$GCS_LIST" | tail -n 15
else
  echo "WARNING: no backup objects found yet under gs://${TF_BACKUP_BUCKET}/db/ (wait ~15s after first start for Litestream sync, or check container logs)." >&2
fi

GCS_ERR="$(mktemp)"
trap 'rm -f "$GCS_ERR"' EXIT

echo ""
echo "==> Checking tiered snapshots in gs://${TF_BACKUP_BUCKET}/snapshots/daily/..."
if SNAPSHOT_LIST="$(gcloud storage ls -l "gs://${TF_BACKUP_BUCKET}/snapshots/daily/" 2>"$GCS_ERR")"; then
  printf '%s\n' "$SNAPSHOT_LIST" | tail -n 10
  LATEST_SNAPSHOT="$(printf '%s\n' "$SNAPSHOT_LIST" | awk '/\/[0-9]{4}-[0-9]{2}-[0-9]{2}\.db\.gz$/ { print $NF }' | sort | tail -n 1)"
  if [[ -z "$LATEST_SNAPSHOT" ]]; then
    echo "WARNING: objects exist under gs://${TF_BACKUP_BUCKET}/snapshots/daily/, but none match YYYY-MM-DD.db.gz." >&2
  else
    LATEST_DATE="${LATEST_SNAPSHOT##*/}"
    LATEST_DATE="${LATEST_DATE%.db.gz}"
    CUTOFF_DATE="$(date -u -d '2 days ago' +%F 2>/dev/null || date -u -v-2d +%F 2>/dev/null || true)"
    if [[ -n "$CUTOFF_DATE" && "$LATEST_DATE" < "$CUTOFF_DATE" ]]; then
      echo "WARNING: latest daily snapshot (${LATEST_DATE}) is older than 2 days (cutoff: ${CUTOFF_DATE}). Check splitledger-snapshot.service logs." >&2
    fi
  fi
elif grep -qi 'matched no objects' "$GCS_ERR"; then
  echo "WARNING: no daily snapshots found yet under gs://${TF_BACKUP_BUCKET}/snapshots/daily/ (runs daily at 03:15 UTC; trigger manually with 'sudo systemctl start splitledger-snapshot.service')." >&2
else
  echo "WARNING: failed to list gs://${TF_BACKUP_BUCKET}/snapshots/daily/:" >&2
  cat "$GCS_ERR" >&2
fi
for tier in weekly monthly; do
  if TIER_LIST="$(gcloud storage ls -l "gs://${TF_BACKUP_BUCKET}/snapshots/${tier}/" 2>"$GCS_ERR")"; then
    echo ""
    echo "==> Recent ${tier} snapshots in gs://${TF_BACKUP_BUCKET}/snapshots/${tier}/..."
    printf '%s\n' "$TIER_LIST" | tail -n 5
  elif ! grep -qi 'matched no objects' "$GCS_ERR"; then
    echo "WARNING: failed to list gs://${TF_BACKUP_BUCKET}/snapshots/${tier}/:" >&2
    cat "$GCS_ERR" >&2
  fi
done
rm -f "$GCS_ERR"
trap - EXIT

if [[ -n "${PUBLIC_URL:-}" ]]; then
  if ! [[ "$PUBLIC_URL" =~ ^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._/-]*)?$ ]]; then
    echo "ERROR: PUBLIC_URL must be an https:// URL without query/fragment" >&2
    exit 1
  fi
  echo ""
  echo "==> Checking public endpoint ${PUBLIC_URL%/}/api/health..."
  PUBLIC_HOST="${PUBLIC_URL#https://}"
  PUBLIC_HOST="${PUBLIC_HOST%%/*}"
  PUBLIC_HOST="${PUBLIC_HOST%%:*}"
  if curl -sf --max-time 10 "${PUBLIC_URL%/}/api/health"; then
    echo ""
  else
    rc=$?
    if [[ "$rc" -eq 6 ]]; then
      echo "Hint: DNS did not resolve '${PUBLIC_HOST}'. If you just created the tunnel route, your router/ISP may still be caching NXDOMAIN (check with: dig @1.1.1.1 ${PUBLIC_HOST} +short)." >&2
    fi
    exit "$rc"
  fi
fi
