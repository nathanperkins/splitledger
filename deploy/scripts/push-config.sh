#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

MODE="${1:-}"
if [[ "$MODE" != "compose" && "$MODE" != "env" && "$MODE" != "all" ]]; then
  echo "Usage: $0 <compose|env|all>" >&2
  exit 1
fi

load_tf_outputs

# Stream file content over SSH stdin directly into a root-owned mktemp inside /opt/splitledger
# (0750 root:root) so plaintext secrets never touch world-readable /tmp.
upload_file_atomic() {
  local local_path="$1"
  local remote_dest="$2"
  local mode="$3"

  echo "==> Uploading ${local_path} -> ${remote_dest} (mode ${mode})..."
  vm_ssh "sudo sh -c 'set -eu; umask 077; tmp=\$(mktemp \"\${1}.XXXXXX\"); trap \"rm -f \\\"\$tmp\\\"\" EXIT; cat > \"\$tmp\"; chmod ${mode} \"\$tmp\"; chown root:root \"\$tmp\"; mv -f \"\$tmp\" \"\$1\"; trap - EXIT' _ '${remote_dest}'" < "$local_path"
}

check_env_placeholders() {
  local env_file="$1"
  # Ignore blank and comment lines so commented-out optional examples (e.g. # VAPID_SUBJECT=mailto:you@gmail.com) don't false-positive.
  if grep -E '^[[:space:]]*[^#[:space:]]' "$env_file" | grep -Eq 'REPLACE_WITH_|YOUR_PROJECT_ID|YOUR_CLIENT_ID|YOUR_CLIENT_SECRET|YOUR_CLOUDFLARE_TUNNEL_TOKEN|ledger\.yourdomain\.com|you@gmail\.com|partner@gmail\.com'; then
    echo "ERROR: ${env_file} still contains placeholder values." >&2
    exit 1
  fi
}

if [[ "$MODE" == "compose" || "$MODE" == "all" ]]; then
  upload_file_atomic "${REPO_ROOT}/deploy/docker-compose.yml" "${REMOTE_DIR}/docker-compose.yml" 640
fi

if [[ "$MODE" == "env" || "$MODE" == "all" ]]; then
  SPLIT_ENV="${SPLITLEDGER_ENV_FILE:-${REPO_ROOT}/deploy/splitledger.env}"
  CF_ENV="${CLOUDFLARED_ENV_FILE:-${REPO_ROOT}/deploy/cloudflared.env}"

  for f in "$SPLIT_ENV" "$CF_ENV"; do
    if [[ ! -f "$f" ]]; then
      echo "ERROR: missing local env file: ${f}" >&2
      echo "Create it from ${f}.example (gitignored), chmod 600, fill in real values, and re-run." >&2
      exit 1
    fi
  done

  check_env_placeholders "$SPLIT_ENV"
  check_env_placeholders "$CF_ENV"

  upload_file_atomic "$SPLIT_ENV" "${REMOTE_DIR}/splitledger.env" 600
  upload_file_atomic "$CF_ENV" "${REMOTE_DIR}/cloudflared.env" 600
fi

# Only run `up -d` once all three required files exist on the VM (avoids chicken-and-egg on first deploy).
vm_ssh "bash -euo pipefail -s" <<'REMOTE'
REMOTE_DIR="/opt/splitledger"
if sudo test -f "${REMOTE_DIR}/docker-compose.yml" && sudo test -f "${REMOTE_DIR}/splitledger.env" && sudo test -f "${REMOTE_DIR}/cloudflared.env"; then
  echo "==> Applying config with docker compose up -d..."
  sudo docker compose -f "${REMOTE_DIR}/docker-compose.yml" --env-file "${REMOTE_DIR}/splitledger.env" up -d
else
  echo "==> Config uploaded. Skipping 'docker compose up -d' until docker-compose.yml, splitledger.env, and cloudflared.env are all present."
fi
REMOTE
echo "Done."
