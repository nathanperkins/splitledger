#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

TAG="${TAG:-latest}"
SKIP_TF="${SKIP_TF:-false}"
SKIP_BUILD="${SKIP_BUILD:-false}"
SKIP_ENV="${SKIP_ENV:-false}"
SKIP_VERIFY="${SKIP_VERIFY:-false}"
AUTO_APPROVE="${AUTO_APPROVE:-false}"

validate_bool() {
  local name="$1"
  local val="$2"
  case "$val" in
    true|false)
      ;;
    *)
      echo "ERROR: ${name} must be 'true' or 'false', got: ${val}" >&2
      exit 1
      ;;
  esac
}

validate_bool SKIP_TF "$SKIP_TF"
validate_bool SKIP_BUILD "$SKIP_BUILD"
validate_bool SKIP_ENV "$SKIP_ENV"
validate_bool SKIP_VERIFY "$SKIP_VERIFY"
validate_bool AUTO_APPROVE "$AUTO_APPROVE"
validate_tag "$TAG"

if [[ "$SKIP_TF" != "true" ]]; then
  require_cmd terraform
  if [[ ! -d "${TF_DIR}/.terraform" ]]; then
    echo "ERROR: Terraform is not initialized in ${TF_DIR}. Run 'task tf:init' first (or pass SKIP_TF=true)." >&2
    exit 1
  fi
  echo "==> [1/5] Applying Terraform..."
  if [[ "$AUTO_APPROVE" == "true" ]]; then
    terraform -chdir="$TF_DIR" apply -auto-approve
  else
    terraform -chdir="$TF_DIR" apply
  fi

  load_tf_outputs
  echo "    Waiting for VM bootstrap (startup script) to finish..."
  READY=false
  for _ in $(seq 1 36); do
    if vm_ssh "sudo test -d /opt/splitledger && command -v docker >/dev/null && sudo docker compose version >/dev/null && sudo systemctl is-active --quiet splitledger-sync-attachments.timer" >/dev/null 2>&1; then
      READY=true
      break
    fi
    sleep 5
  done
  if [[ "$READY" != "true" ]]; then
    echo "ERROR: Timed out waiting for VM bootstrap (Docker, /opt/splitledger, splitledger-sync-attachments.timer)." >&2
    echo "Check startup script logs via 'task deploy:ssh' -> 'sudo journalctl -u google-startup-scripts.service'." >&2
    exit 1
  fi
else
  echo "==> [1/5] Skipping Terraform (SKIP_TF=true)."
fi

if [[ "$SKIP_BUILD" != "true" ]]; then
  echo "==> [2/5] Building and pushing image (${TAG})..."
  "${SCRIPT_DIR}/push-image.sh" "$TAG"
else
  echo "==> [2/5] Skipping local image build & push (SKIP_BUILD=true)."
fi

echo "==> [3/5] Uploading Compose & env config..."
"${SCRIPT_DIR}/push-config.sh" compose --no-up

if [[ "$SKIP_ENV" != "true" ]]; then
  SPLIT_ENV="${SPLITLEDGER_ENV_FILE:-${REPO_ROOT}/deploy/splitledger.env}"
  CF_ENV="${CLOUDFLARED_ENV_FILE:-${REPO_ROOT}/deploy/cloudflared.env}"
  if [[ -f "$SPLIT_ENV" && -f "$CF_ENV" ]]; then
    PRESERVE_REMOTE_IMAGE=true "${SCRIPT_DIR}/push-config.sh" env --no-up
  elif [[ -f "$SPLIT_ENV" || -f "$CF_ENV" ]]; then
    echo "ERROR: found only one local env file (expected both ${SPLIT_ENV} and ${CF_ENV}, or neither to keep existing VM envs)." >&2
    exit 1
  else
    echo "    No local deploy/*.env files found; keeping existing env files on the VM."
  fi
else
  echo "    Skipping env upload (SKIP_ENV=true)."
fi

echo "==> [4/5] Updating splitledger (${TAG}) and reconciling Compose stack..."
"${SCRIPT_DIR}/update.sh" "$TAG"
"${SCRIPT_DIR}/push-config.sh" up

if [[ "$SKIP_VERIFY" != "true" ]]; then
  echo "==> [5/5] Verifying deployment..."
  "${SCRIPT_DIR}/verify.sh"
else
  echo "==> [5/5] Skipping verification (SKIP_VERIFY=true)."
fi
