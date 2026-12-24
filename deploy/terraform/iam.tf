resource "google_service_account" "vm" {
  account_id   = "${var.instance_name}-vm"
  display_name = "SplitLedger VM runtime service account"
}

# Least-privilege access: only the single backup bucket and single Artifact Registry repo.
resource "google_storage_bucket_iam_member" "vm_backups_object_user" {
  bucket = google_storage_bucket.backups.name
  role   = "roles/storage.objectUser"
  member = "serviceAccount:${google_service_account.vm.email}"
}

resource "google_artifact_registry_repository_iam_member" "vm_ar_reader" {
  project    = var.project_id
  location   = google_artifact_registry_repository.app.location
  repository = google_artifact_registry_repository.app.repository_id
  role       = "roles/artifactregistry.reader"
  member     = "serviceAccount:${google_service_account.vm.email}"
}
