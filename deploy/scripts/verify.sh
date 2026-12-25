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

echo "==> Checking VM containers, health, cloudflared, timer, and disk..."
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
echo '--- Attachment backup timer ---'
systemctl list-timers --no-pager splitledger-sync-attachments.timer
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
