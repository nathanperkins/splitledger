#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

ROLLBACK=false
TAG="latest"

if [[ "${1:-}" == "--rollback" ]]; then
  ROLLBACK=true
  shift
  TAG="${1:-}"
elif [[ $# -ge 1 && -n "$1" ]]; then
  TAG="$1"
fi

if [[ -n "$TAG" ]]; then
  validate_tag "$TAG"
fi

load_tf_outputs

if [[ "$ROLLBACK" == "true" && -z "$TAG" ]]; then
  echo "==> Rolling back to previous image recorded on ${TF_INSTANCE_NAME}..."
  TARGET_IMAGE=""
else
  TARGET_IMAGE="${TF_ARTIFACT_IMAGE}:${TAG}"
  validate_image_ref "$TARGET_IMAGE"
  echo "==> Deploying ${TARGET_IMAGE} to ${TF_INSTANCE_NAME}..."
fi

printf -v REMOTE_ARGS '%q %q' "$TARGET_IMAGE" "$ROLLBACK"
vm_ssh "bash -euo pipefail -s -- ${REMOTE_ARGS}" <<'REMOTE'
TARGET_IMAGE="$1"
ROLLBACK="$2"
REMOTE_DIR="/opt/splitledger"
ENV_FILE="${REMOTE_DIR}/splitledger.env"
PREV_FILE="${REMOTE_DIR}/.previous_image"

if ! sudo test -f "${REMOTE_DIR}/docker-compose.yml"; then
  echo "ERROR: ${REMOTE_DIR}/docker-compose.yml not found on VM. Run 'task deploy' or 'task deploy:sync-compose' first." >&2
  exit 1
fi
if ! sudo test -f "$ENV_FILE"; then
  echo "ERROR: ${ENV_FILE} not found on VM. Run 'task deploy' or 'task deploy:env' first." >&2
  exit 1
fi
if ! sudo test -f "${REMOTE_DIR}/cloudflared.env"; then
  echo "ERROR: ${REMOTE_DIR}/cloudflared.env not found on VM. Run 'task deploy' or 'task deploy:env' first." >&2
  exit 1
fi

CURRENT_IMAGE="$(sudo awk -F= '$1 == "SPLITLEDGER_IMAGE" { print substr($0, index($0, "=") + 1); exit }' "$ENV_FILE")"

if [[ "$ROLLBACK" == "true" && -z "$TARGET_IMAGE" ]]; then
  if ! sudo test -s "$PREV_FILE"; then
    echo "ERROR: no previous image recorded at ${PREV_FILE}. Pass an explicit TAG (e.g. task deploy:rollback TAG=sha-abc1234)." >&2
    exit 1
  fi
  TARGET_IMAGE="$(sudo cat "$PREV_FILE")"
  echo "Rolling back: ${CURRENT_IMAGE} -> ${TARGET_IMAGE}"
fi

# Validate TARGET_IMAGE (especially when read from .previous_image) before touching Compose or env file.
if ! [[ "$TARGET_IMAGE" =~ ^[a-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9._/-]+:[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || [[ "$TARGET_IMAGE" == *..* ]]; then
  echo "ERROR: refusing to deploy invalid image reference: ${TARGET_IMAGE}" >&2
  exit 1
fi

# Pull BEFORE modifying .previous_image or splitledger.env so failed pulls leave active config intact.
echo "==> Pulling ${TARGET_IMAGE}..."
sudo env SPLITLEDGER_IMAGE="$TARGET_IMAGE" docker compose -f "${REMOTE_DIR}/docker-compose.yml" --env-file "$ENV_FILE" pull splitledger </dev/null

if [[ -n "$CURRENT_IMAGE" && "$CURRENT_IMAGE" != "$TARGET_IMAGE" ]]; then
  sudo sh -c 'umask 077; printf "%s\n" "$1" > "$2"' _ "$CURRENT_IMAGE" "$PREV_FILE"
fi

# Update SPLITLEDGER_IMAGE atomically using ENVIRON (never awk -v) while keeping chmod 600.
TMP_ENV="$(sudo mktemp "${REMOTE_DIR}/.splitledger.env.XXXXXX")"
trap 'sudo rm -f "$TMP_ENV"' EXIT
sudo env TARGET_IMAGE="$TARGET_IMAGE" awk '
  BEGIN { updated = 0; img = ENVIRON["TARGET_IMAGE"] }
  /^SPLITLEDGER_IMAGE=/ { print "SPLITLEDGER_IMAGE=" img; updated = 1; next }
  { print }
  END { if (!updated) print "SPLITLEDGER_IMAGE=" img }
' "$ENV_FILE" | sudo tee "$TMP_ENV" >/dev/null
sudo chmod 600 "$TMP_ENV"
sudo mv -f "$TMP_ENV" "$ENV_FILE"
trap - EXIT

sudo docker compose -f "${REMOTE_DIR}/docker-compose.yml" --env-file "$ENV_FILE" up -d splitledger </dev/null

echo "==> Waiting for /api/health..."
for i in $(seq 1 15); do
  if curl -sf --max-time 5 http://127.0.0.1:8080/api/health >/dev/null </dev/null; then
    echo "Healthy on attempt ${i}!"
    sudo docker image prune -f >/dev/null </dev/null || true
    sudo docker compose -f "${REMOTE_DIR}/docker-compose.yml" --env-file "$ENV_FILE" ps </dev/null
    exit 0
  fi
  sleep 2
done

echo "ERROR: SplitLedger failed health check after restart. Recent logs:" >&2
sudo docker compose -f "${REMOTE_DIR}/docker-compose.yml" --env-file "$ENV_FILE" logs --tail=40 splitledger >&2 </dev/null
exit 1
REMOTE
