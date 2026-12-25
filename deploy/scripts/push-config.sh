#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

MODE="${1:-}"
NO_UP=false
if [[ $# -gt 2 ]] || { [[ $# -eq 2 ]] && [[ "${2:-}" != "--no-up" ]]; }; then
  echo "Usage: $0 <compose|env|all|up> [--no-up]" >&2
  exit 1
fi
if [[ "${2:-}" == "--no-up" ]]; then
  NO_UP=true
fi

if [[ "$MODE" != "compose" && "$MODE" != "env" && "$MODE" != "all" && "$MODE" != "up" ]]; then
  echo "Usage: $0 <compose|env|all|up> [--no-up]" >&2
  exit 1
fi

if [[ "$MODE" == "up" && "$NO_UP" == "true" ]]; then
  echo "ERROR: 'up' cannot be combined with '--no-up'" >&2
  exit 1
fi

load_tf_outputs

# Stream file content over SSH stdin directly into a root-owned mktemp inside /opt/splitledger
# (0750 root:root) so plaintext secrets never touch world-readable /tmp.
upload_file_atomic() {
  local local_path="$1"
  local remote_dest="$2"
  local mode="$3"
  local preserve_image="${4:-false}"

  echo "==> Uploading ${local_path} -> ${remote_dest} (mode ${mode})..."
  vm_ssh "sudo sh -c 'set -eu; umask 077; dest=\"\$1\"; mode=\"\$2\"; preserve=\"\$3\"; tmp=\$(mktemp \"\${dest}.XXXXXX\"); trap \"rm -f \\\"\$tmp\\\"\" EXIT; cat > \"\$tmp\"; if [ \"\$preserve\" = \"true\" ] && [ -f \"\$dest\" ]; then cur=\$(awk -F= \"\\\$1 == \\\"SPLITLEDGER_IMAGE\\\" { print substr(\\\$0, index(\\\$0, \\\"=\\\") + 1); exit }\" \"\$dest\"); if [ -n \"\$cur\" ]; then tmp2=\$(mktemp \"\${dest}.XXXXXX\"); trap \"rm -f \\\"\$tmp\\\" \\\"\$tmp2\\\"\" EXIT; CURRENT_IMAGE=\"\$cur\" awk \"BEGIN { updated = 0; img = ENVIRON[\\\"CURRENT_IMAGE\\\"] } /^SPLITLEDGER_IMAGE=/ { print \\\"SPLITLEDGER_IMAGE=\\\" img; updated = 1; next } { print } END { if (!updated) print \\\"SPLITLEDGER_IMAGE=\\\" img }\" \"\$tmp\" > \"\$tmp2\"; mv -f \"\$tmp2\" \"\$tmp\"; trap \"rm -f \\\"\$tmp\\\"\" EXIT; fi; fi; chmod \"\$mode\" \"\$tmp\"; chown root:root \"\$tmp\"; mv -f \"\$tmp\" \"\$dest\"; trap - EXIT' _ '${remote_dest}' '${mode}' '${preserve_image}'" < "$local_path"
}

check_env_placeholders() {
  local env_file="$1"
  # Ignore blank and comment lines so commented-out optional examples (e.g. # VAPID_SUBJECT=mailto:you@gmail.com) don't false-positive.
  if grep -E '^[[:space:]]*[^#[:space:]]' "$env_file" | grep -Eq 'REPLACE_WITH_|YOUR_PROJECT_ID|YOUR_CLIENT_ID|YOUR_CLIENT_SECRET|YOUR_CLOUDFLARE_TUNNEL_TOKEN|ledger\.yourdomain\.com|you@gmail\.com|you@example\.com|partner@gmail\.com'; then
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

  upload_file_atomic "$SPLIT_ENV" "${REMOTE_DIR}/splitledger.env" 600 "${PRESERVE_REMOTE_IMAGE:-false}"
  upload_file_atomic "$CF_ENV" "${REMOTE_DIR}/cloudflared.env" 600
fi

if [[ "$NO_UP" == "true" ]]; then
  echo "Done (skipped 'docker compose up -d')."
  exit 0
fi

# Only run `up -d` once all three required files exist on the VM (avoids chicken-and-egg on first deploy).
printf -v REMOTE_MODE '%q' "$MODE"
vm_ssh "bash -euo pipefail -s -- ${REMOTE_MODE}" <<'REMOTE'
MODE="$1"
REMOTE_DIR="/opt/splitledger"
if sudo test -f "${REMOTE_DIR}/docker-compose.yml" && sudo test -f "${REMOTE_DIR}/splitledger.env" && sudo test -f "${REMOTE_DIR}/cloudflared.env"; then
  echo "==> Applying config with docker compose up -d..."
  sudo docker compose -f "${REMOTE_DIR}/docker-compose.yml" --env-file "${REMOTE_DIR}/splitledger.env" up -d </dev/null
elif [[ "$MODE" == "up" ]]; then
  echo "ERROR: missing required file(s) in ${REMOTE_DIR} (need docker-compose.yml, splitledger.env, and cloudflared.env)." >&2
  exit 1
else
  echo "==> Config uploaded. Skipping 'docker compose up -d' until docker-compose.yml, splitledger.env, and cloudflared.env are all present."
fi
REMOTE
echo "Done."
