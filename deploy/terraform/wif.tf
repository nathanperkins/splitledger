# Optional Workload Identity Federation for keyless GitHub Actions image pushes.
# Enabled only when var.github_repository is set (e.g., "nathanperkins/splitledger").
resource "google_iam_workload_identity_pool" "github" {
  count = var.github_repository != "" ? 1 : 0

  workload_identity_pool_id = "${var.instance_name}-github"
  display_name              = "SplitLedger GitHub Actions"
  description               = "Workload Identity Pool for GitHub Actions image publishing."
}

resource "google_iam_workload_identity_pool_provider" "github" {
  count = var.github_repository != "" ? 1 : 0

  workload_identity_pool_id          = google_iam_workload_identity_pool.github[0].workload_identity_pool_id
  workload_identity_pool_provider_id = "github-actions"
  display_name                       = "GitHub Actions OIDC"

  attribute_mapping = {
    "google.subject"       = "assertion.sub"
    "attribute.repository" = "assertion.repository"
    "attribute.ref"        = "assertion.ref"
  }

  # Restrict token exchange strictly to docker.yml in the configured repo on main or v* release tags.
  attribute_condition = "assertion.repository == '${var.github_repository}' && (assertion.ref == 'refs/heads/main' || assertion.ref.startsWith('refs/tags/v')) && assertion.job_workflow_ref.startsWith('${var.github_repository}/.github/workflows/docker.yml@')"

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "github_actions" {
  count = var.github_repository != "" ? 1 : 0

  account_id   = "${var.instance_name}-gha"
  display_name = "SplitLedger GitHub Actions image publisher"
}

# Least-privilege access: push only to the single SplitLedger Artifact Registry repo.
resource "google_artifact_registry_repository_iam_member" "gha_ar_writer" {
  count = var.github_repository != "" ? 1 : 0

  project    = var.project_id
  location   = google_artifact_registry_repository.app.location
  repository = google_artifact_registry_repository.app.repository_id
  role       = "roles/artifactregistry.writer"
  member     = "serviceAccount:${google_service_account.github_actions[0].email}"
}

resource "google_service_account_iam_member" "gha_wif_user" {
  count = var.github_repository != "" ? 1 : 0

  service_account_id = google_service_account.github_actions[0].name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github[0].name}/attribute.repository/${var.github_repository}"
}
