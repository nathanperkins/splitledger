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

  # Retain noncurrent object versions for backup_retention_days across all prefixes
  # (protects Litestream segments, receipts, custom LITESTREAM_GCS_PATH prefixes, and
  # prematurely deleted/overwritten snapshots).
  lifecycle_rule {
    condition {
      days_since_noncurrent_time = var.backup_retention_days
    }
    action {
      type = "Delete"
    }
  }

  # Tiered GFS database snapshot retention (30d daily / 90d weekly / 365d monthly).
  # Leaving with_state unset (default: ANY) matches both live and archived (noncurrent)
  # versions, so GCS archives a snapshot at age N and permanently deletes that resulting
  # noncurrent version on a subsequent lifecycle pass (~24h, then held for the 7-day
  # soft-delete window) instead of keeping it for an extra backup_retention_days (30d).
  # If a snapshot is deleted or overwritten before age N, the unscoped rule above still
  # protects the noncurrent version until days_since_noncurrent_time (or age N) elapses.
  lifecycle_rule {
    condition {
      age            = 30
      matches_prefix = ["snapshots/daily/"]
    }
    action {
      type = "Delete"
    }
  }

  lifecycle_rule {
    condition {
      age            = 90
      matches_prefix = ["snapshots/weekly/"]
    }
    action {
      type = "Delete"
    }
  }

  lifecycle_rule {
    condition {
      age            = 365
      matches_prefix = ["snapshots/monthly/"]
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
