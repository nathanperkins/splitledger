output "instance_name" {
  description = "Compute Engine VM name."
  value       = google_compute_instance.vm.name
}

output "zone" {
  description = "Compute Engine VM zone."
  value       = google_compute_instance.vm.zone
}

output "ipv6_address" {
  description = "Assigned external IPv6 address of the VM (no external IPv4 is allocated)."
  value       = try(google_compute_instance.vm.network_interface[0].ipv6_access_config[0].external_ipv6, null)
}

output "backup_bucket" {
  description = "GCS bucket used for Litestream SQLite replication and attachment backups."
  value       = google_storage_bucket.backups.name
}

output "artifact_registry_image" {
  description = "Full Artifact Registry image path (without tag) for SplitLedger."
  value       = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.app.repository_id}/splitledger"
}

output "service_account_email" {
  description = "Dedicated least-privilege VM service account email."
  value       = google_service_account.vm.email
}

output "iap_ssh_command" {
  description = "Command to SSH into the VM securely over IAP."
  value       = "gcloud compute ssh ${google_compute_instance.vm.name} --zone=${google_compute_instance.vm.zone} --project=${var.project_id} --tunnel-through-iap"
}

output "cloud_logging_enabled" {
  description = "Whether roles/logging.logWriter is granted to the VM service account."
  value       = var.enable_cloud_logging
}
