#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

require_cmd terraform
require_cmd gh

WIF_PROVIDER="$(tf_output_raw github_wif_provider 2>/dev/null || true)"
WIF_SA="$(tf_output_raw github_actions_service_account 2>/dev/null || true)"
AR_IMAGE="$(tf_output_raw artifact_registry_image 2>/dev/null || true)"

if [[ -z "$WIF_PROVIDER" || "$WIF_PROVIDER" == "null" || -z "$WIF_SA" || "$WIF_SA" == "null" ]]; then
  echo "ERROR: github_wif_provider or github_actions_service_account is unset." >&2
  echo "Set github_repository = \"OWNER/REPO\" in deploy/terraform/terraform.tfvars and run 'task tf:apply' first." >&2
  exit 1
fi
if [[ -z "$AR_IMAGE" || "$AR_IMAGE" == "null" ]]; then
  echo "ERROR: artifact_registry_image output is unset. Run 'task tf:apply' first." >&2
  exit 1
fi

REPO_FLAG=()
if [[ -n "${GITHUB_REPO:-}" ]]; then
  validate_github_repo "$GITHUB_REPO"
  REPO_FLAG=(--repo "$GITHUB_REPO")
fi

echo "==> Setting GitHub Actions repository variables..."
gh variable set GCP_WIF_PROVIDER --body "$WIF_PROVIDER" "${REPO_FLAG[@]}"
gh variable set GCP_WIF_SERVICE_ACCOUNT --body "$WIF_SA" "${REPO_FLAG[@]}"
gh variable set ARTIFACT_REGISTRY_IMAGE --body "$AR_IMAGE" "${REPO_FLAG[@]}"
echo "Done: GCP_WIF_PROVIDER, GCP_WIF_SERVICE_ACCOUNT, and ARTIFACT_REGISTRY_IMAGE updated."
