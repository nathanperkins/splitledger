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

APP_COMMIT="${APP_COMMIT:-}"
if [[ -z "$APP_COMMIT" ]] && command -v git >/dev/null 2>&1; then
  APP_COMMIT="$(git -C "$REPO_ROOT" rev-parse --short=7 HEAD 2>/dev/null || true)"
  if [[ -n "$APP_COMMIT" ]] && [[ -n "$(git -C "$REPO_ROOT" status --porcelain --untracked-files=no 2>/dev/null || true)" ]]; then
    APP_COMMIT="${APP_COMMIT}-dirty"
  fi
fi

APP_VERSION="${APP_VERSION:-}"
if [[ -z "$APP_VERSION" ]] && command -v git >/dev/null 2>&1; then
  APP_VERSION="$(git -C "$REPO_ROOT" describe --tags --exact-match 2>/dev/null || true)"
fi

if ! [[ "$APP_COMMIT" =~ ^[A-Za-z0-9._-]{0,64}$ ]]; then
  echo "ERROR: invalid APP_COMMIT value: ${APP_COMMIT}" >&2
  exit 1
fi
if ! [[ "$APP_VERSION" =~ ^[A-Za-z0-9._-]{0,64}$ ]]; then
  echo "ERROR: invalid APP_VERSION value: ${APP_VERSION}" >&2
  exit 1
fi

echo "==> Building and pushing ${TARGET_IMAGE} (linux/amd64, commit=${APP_COMMIT:-none}, version=${APP_VERSION:-none})..."
# Disable provenance attestations so extra manifests don't count against Artifact Registry's keep_count = 3 cleanup policy.
if ! docker buildx build \
  --platform linux/amd64 \
  --provenance=false \
  --build-arg "APP_COMMIT=${APP_COMMIT}" \
  --build-arg "APP_VERSION=${APP_VERSION}" \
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
