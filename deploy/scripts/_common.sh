#!/usr/bin/env bash
# Shared helpers for SplitLedger deploy scripts.

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${TF_DIR:-${REPO_ROOT}/deploy/terraform}"
REMOTE_DIR="/opt/splitledger"
# shellcheck disable=SC2034 # Sourced by verify.sh and vm.sh
REMOTE_COMPOSE="sudo docker compose -f ${REMOTE_DIR}/docker-compose.yml --env-file ${REMOTE_DIR}/splitledger.env"

require_cmd() {
  local cmd="$1"
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "ERROR: required command not found: ${cmd}" >&2
    exit 1
  fi
}

tf_output_raw() {
  local name="$1"
  terraform -chdir="$TF_DIR" output -raw "$name"
}

validate_tag() {
  local tag="$1"
  if ! [[ "$tag" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]]; then
    echo "ERROR: invalid image tag: ${tag}" >&2
    exit 1
  fi
}

validate_image_ref() {
  local ref="$1"
  if ! [[ "$ref" =~ ^[a-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9._/-]+:[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || [[ "$ref" == *..* ]]; then
    echo "ERROR: invalid image reference: ${ref}" >&2
    exit 1
  fi
}

validate_service() {
  local svc="$1"
  case "$svc" in
    ""|splitledger|cloudflared)
      ;;
    *)
      echo "ERROR: invalid service '${svc}' (expected splitledger, cloudflared, or empty for all)" >&2
      exit 1
      ;;
  esac
}

validate_tail() {
  local tail_n="$1"
  if ! [[ "$tail_n" =~ ^[1-9][0-9]{0,4}$ ]]; then
    echo "ERROR: tail count must be a positive integer (1..99999), got: ${tail_n}" >&2
    exit 1
  fi
}

validate_freshness() {
  local freshness="$1"
  if ! [[ "$freshness" =~ ^[1-9][0-9]{0,3}[smhd]$ ]]; then
    echo "ERROR: freshness must be a positive duration like 30m, 24h, or 7d (got: ${freshness})" >&2
    exit 1
  fi
}

validate_artifact_image() {
  local img="$1"
  if ! [[ "$img" =~ ^[a-z0-9][a-z0-9-]*-docker\.pkg\.dev/[a-z0-9-]+/[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)+$ ]] || [[ "$img" == *..* ]]; then
    echo "ERROR: invalid Artifact Registry image path (expected <region>-docker.pkg.dev/<project>/<repo>/<image> without tag): ${img}" >&2
    exit 1
  fi
}

load_tf_outputs() {
  require_cmd terraform
  require_cmd gcloud

  TF_INSTANCE_NAME="$(tf_output_raw instance_name)"
  TF_ZONE="$(tf_output_raw zone)"
  TF_BACKUP_BUCKET="$(tf_output_raw backup_bucket)"
  TF_ARTIFACT_IMAGE="$(tf_output_raw artifact_registry_image)"
  TF_PROJECT_ID="${PROJECT_ID:-$(printf '%s' "$TF_ARTIFACT_IMAGE" | awk -F/ '{print $2}')}"

  if ! [[ "$TF_INSTANCE_NAME" =~ ^[a-z][a-z0-9-]{0,62}$ ]]; then
    echo "ERROR: invalid instance_name from Terraform output: ${TF_INSTANCE_NAME}" >&2
    exit 1
  fi
  if ! [[ "$TF_ZONE" =~ ^[a-z]+-[a-z]+[0-9]+-[a-z]$ ]]; then
    echo "ERROR: invalid zone from Terraform output: ${TF_ZONE}" >&2
    exit 1
  fi
  if ! [[ "$TF_PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
    echo "ERROR: invalid project_id: ${TF_PROJECT_ID}" >&2
    exit 1
  fi
  if ! [[ "$TF_BACKUP_BUCKET" =~ ^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$ ]] || [[ "$TF_BACKUP_BUCKET" == *..* ]]; then
    echo "ERROR: invalid backup_bucket from Terraform output: ${TF_BACKUP_BUCKET}" >&2
    exit 1
  fi
  validate_artifact_image "$TF_ARTIFACT_IMAGE"
}

vm_ssh() {
  gcloud compute ssh "$TF_INSTANCE_NAME" \
    --zone="$TF_ZONE" \
    --project="$TF_PROJECT_ID" \
    --tunnel-through-iap \
    --command="$1"
}

vm_ssh_interactive() {
  gcloud compute ssh "$TF_INSTANCE_NAME" \
    --zone="$TF_ZONE" \
    --project="$TF_PROJECT_ID" \
    --tunnel-through-iap
}
