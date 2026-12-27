#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 3 ]]; then
  echo "Usage: $0 <GCP_PROJECT_ID> [REGION=us-west1] [STATE_BUCKET=<project>-splitledger-tfstate]" >&2
  exit 1
fi

PROJECT_ID="$1"
REGION="${2:-us-west1}"
STATE_BUCKET="${3:-${PROJECT_ID}-splitledger-tfstate}"

case "$REGION" in
  us-west1|us-central1|us-east1)
    ;;
  *)
    echo "ERROR: REGION must be one of us-west1, us-central1, or us-east1 for GCP Always Free tier (got: $REGION)" >&2
    exit 1
    ;;
esac

if ! [[ "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "ERROR: PROJECT_ID is not a valid GCP project ID: $PROJECT_ID" >&2
  exit 1
fi

if ! [[ "$STATE_BUCKET" =~ ^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$ ]] || [[ "$STATE_BUCKET" == *..* ]]; then
  echo "ERROR: STATE_BUCKET is not a valid GCS bucket name: $STATE_BUCKET" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BACKEND_FILE="${SCRIPT_DIR}/backend.hcl"

echo "==> Enabling required GCP APIs on project ${PROJECT_ID}..."
gcloud services enable \
  compute.googleapis.com \
  storage.googleapis.com \
  iam.googleapis.com \
  iamcredentials.googleapis.com \
  sts.googleapis.com \
  artifactregistry.googleapis.com \
  iap.googleapis.com \
  logging.googleapis.com \
  cloudresourcemanager.googleapis.com \
  billingbudgets.googleapis.com \
  serviceusage.googleapis.com \
  --project="${PROJECT_ID}"

if gcloud storage buckets describe "gs://${STATE_BUCKET}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
  echo "==> State bucket gs://${STATE_BUCKET} already exists."
else
  echo "==> Creating Terraform state bucket gs://${STATE_BUCKET} in ${REGION}..."
  gcloud storage buckets create "gs://${STATE_BUCKET}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --default-storage-class=STANDARD \
    --uniform-bucket-level-access \
    --public-access-prevention
fi

echo "==> Ensuring object versioning and 30-day noncurrent version cleanup on gs://${STATE_BUCKET}..."
LIFECYCLE_FILE="$(mktemp)"
trap 'rm -f "${LIFECYCLE_FILE}"' EXIT
cat > "${LIFECYCLE_FILE}" <<'EOF'
{
  "rule": [
    {
      "action": { "type": "Delete" },
      "condition": { "daysSinceNoncurrentTime": 30 }
    }
  ]
}
EOF
gcloud storage buckets update "gs://${STATE_BUCKET}" --versioning --lifecycle-file="${LIFECYCLE_FILE}"
rm -f "${LIFECYCLE_FILE}"
trap - EXIT

echo "==> Writing ${BACKEND_FILE}..."
cat > "${BACKEND_FILE}" <<EOF
bucket = "${STATE_BUCKET}"
prefix = "splitledger/prod"
EOF

cat <<EOF

Bootstrap complete!
Next steps:
  1. cd deploy/terraform
  2. cp terraform.tfvars.example terraform.tfvars   # set project_id = "${PROJECT_ID}"
  3. terraform init -backend-config=backend.hcl
  4. terraform plan
  5. terraform apply
EOF
