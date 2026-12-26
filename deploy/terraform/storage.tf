resource "google_storage_bucket" "backups" {
  name                        = local.backup_bucket_name
  location                    = var.region
  storage_class               = "STANDARD"
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  force_destroy               = false

  versioning {
    enabled = true
  }

  # Retain deleted objects/generations for 7 days even if deleted via compromised VM credentials.
  soft_delete_policy {
    retention_duration_seconds = 604800
  }

  lifecycle_rule {
    condition {
      days_since_noncurrent_time = var.backup_retention_days
    }
    action {
      type = "Delete"
    }
  }

  lifecycle {
    prevent_destroy = true
  }
}

resource "google_artifact_registry_repository" "app" {
  location      = var.region
  repository_id = var.artifact_registry_repo
  description   = "Container images for SplitLedger"
  format        = "DOCKER"

  cleanup_policies {
    id     = "delete-old-versions"
    action = "DELETE"
    condition {
      tag_state  = "ANY"
      older_than = "86400s"
    }
  }

  cleanup_policies {
    id     = "keep-recent-versions"
    action = "KEEP"
    most_recent_versions {
      keep_count = 3
    }
  }
}

# Dedicated public-read bucket strictly for non-sensitive static brand assets
# (currently web/public/icon-512.png for Gemini Custom Connected Apps CSP compatibility).
# Private SQLite and receipt backups remain isolated in google_storage_bucket.backups
# with public_access_prevention = "enforced".
resource "google_storage_bucket" "public_assets" {
  name                        = local.public_assets_bucket_name
  location                    = var.region
  storage_class               = "STANDARD"
  uniform_bucket_level_access = true
  public_access_prevention    = "inherited"
  force_destroy               = true
}

resource "google_storage_bucket_iam_member" "public_assets_viewer" {
  bucket = google_storage_bucket.public_assets.name
  role   = "roles/storage.objectViewer"
  #trivy:ignore:AVD-GCP-0001 Intentional public read strictly for static brand icon assets (backups stay private).
  member = "allUsers"
}

resource "google_storage_bucket_object" "mcp_icon" {
  name          = "icon-512.png"
  bucket        = google_storage_bucket.public_assets.name
  source        = "${path.module}/../../web/public/icon-512.png"
  content_type  = "image/png"
  cache_control = "public, max-age=86400"
}
