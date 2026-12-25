#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

TAG="${1:-${TAG:-latest}}"
if [[ $# -gt 1 ]]; then
  echo "Usage: $0 [TAG]" >&2
  exit 1
fi
validate_tag "$TAG"

require_cmd docker
if ! docker buildx version >/dev/null 2>&1; then
  echo "ERROR: 'docker buildx' is required to build linux/amd64 images locally." >&2
  echo "Install or enable Docker Buildx (included with Docker Desktop) and retry." >&2
  exit 1
fi

if [[ -n "${IMAGE_REPO:-}" ]]; then
  AR_IMAGE="$IMAGE_REPO"
else
  require_cmd terraform
  if ! AR_IMAGE="$(tf_output_raw artifact_registry_image)"; then
    echo "ERROR: failed to read artifact_registry_image from Terraform output (run 'task tf:apply' first, or pass IMAGE_REPO=<region>-docker.pkg.dev/<project>/<repo>/splitledger)." >&2
    exit 1
  fi
  if [[ -z "$AR_IMAGE" || "$AR_IMAGE" == "null" ]]; then
    echo "ERROR: artifact_registry_image output is unset. Run 'task tf:apply' first (or pass IMAGE_REPO=<region>-docker.pkg.dev/<project>/<repo>/splitledger)." >&2
    exit 1
  fi
fi

validate_artifact_image "$AR_IMAGE"
TARGET_IMAGE="${AR_IMAGE}:${TAG}"
validate_image_ref "$TARGET_IMAGE"
REGISTRY_HOST="${AR_IMAGE%%/*}"

echo "==> Building and pushing ${TARGET_IMAGE} (linux/amd64)..."
# Disable provenance attestations so extra manifests don't count against Artifact Registry's keep_count = 3 cleanup policy.
if ! docker buildx build \
  --platform linux/amd64 \
  --provenance=false \
  -f "${REPO_ROOT}/Dockerfile" \
  -t "$TARGET_IMAGE" \
  --push \
  "$REPO_ROOT"; then
  echo "" >&2
  echo "ERROR: failed to build or push ${TARGET_IMAGE}." >&2
  echo "If the push failed with an authentication error, configure Docker for Artifact Registry once:" >&2
  echo "  gcloud auth configure-docker ${REGISTRY_HOST}" >&2
  exit 1
fi

echo "Done: pushed ${TARGET_IMAGE}"
