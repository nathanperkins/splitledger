variable "project_id" {
  description = "GCP project ID where SplitLedger resources will be created."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID."
  }
}

variable "region" {
  description = "GCP region (restricted to Always Free US regions to prevent accidental billing)."
  type        = string
  default     = "us-west1"

  validation {
    condition     = contains(["us-west1", "us-central1", "us-east1"], var.region)
    error_message = "region must be one of us-west1, us-central1, or us-east1 to stay on the GCP Always Free tier."
  }
}

variable "zone" {
  description = "GCP zone inside var.region for the e2-micro VM."
  type        = string
  default     = "us-west1-b"

  validation {
    condition     = can(regex("^(us-west1|us-central1|us-east1)-[a-z]$", var.zone))
    error_message = "zone must be a valid zone inside us-west1, us-central1, or us-east1."
  }
}

variable "instance_name" {
  description = "Name of the Compute Engine VM instance (also prefixes the VM service account)."
  type        = string
  default     = "splitledger"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,20}[a-z0-9]$", var.instance_name))
    error_message = "instance_name must be lowercase alphanumeric/hyphens and at most 22 characters."
  }
}

variable "public_assets_bucket_name" {
  description = "Globally unique public-read GCS bucket name for non-sensitive brand assets (e.g. MCP icon-512.png). Defaults to <project_id>-splitledger-public-assets."
  type        = string
  default     = ""

  validation {
    condition     = var.public_assets_bucket_name == "" || (can(regex("^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$", var.public_assets_bucket_name)) && !can(regex("\\.\\.", var.public_assets_bucket_name)))
    error_message = "public_assets_bucket_name must be empty or a valid lowercase GCS bucket name."
  }
}

variable "backup_bucket_name" {
  description = "Globally unique GCS bucket name for SQLite (Litestream) and receipt backups. Defaults to <project_id>-splitledger-backups."
  type        = string
  default     = ""

  validation {
    condition     = var.backup_bucket_name == "" || (can(regex("^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$", var.backup_bucket_name)) && !can(regex("\\.\\.", var.backup_bucket_name)))
    error_message = "backup_bucket_name must be empty or a valid lowercase GCS bucket name."
  }
}

variable "artifact_registry_repo" {
  description = "Artifact Registry Docker repository ID for SplitLedger images."
  type        = string
  default     = "splitledger"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{0,62}$", var.artifact_registry_repo))
    error_message = "artifact_registry_repo must be lowercase alphanumeric/hyphens starting with a letter."
  }
}

variable "disk_size_gb" {
  description = "Standard persistent boot disk size in GB (Always Free covers up to 30 GB)."
  type        = number
  default     = 30

  validation {
    condition     = var.disk_size_gb >= 10 && var.disk_size_gb <= 30
    error_message = "disk_size_gb must be between 10 and 30 GB to stay within the Always Free pd-standard allowance."
  }
}

variable "backup_retention_days" {
  description = "Days to retain noncurrent object versions in the GCS backup bucket."
  type        = number
  default     = 30

  validation {
    condition     = var.backup_retention_days >= 7 && var.backup_retention_days <= 365
    error_message = "backup_retention_days must be between 7 and 365."
  }
}

variable "enable_oslogin" {
  description = "Enable OS Login on the VM for IAM-managed SSH via IAP."
  type        = bool
  default     = true
}

variable "billing_account_id" {
  description = "Optional GCP billing account ID (XXXXXX-XXXXXX-XXXXXX) to create a monthly billing budget alert. Leave empty to disable."
  type        = string
  default     = ""

  validation {
    condition     = var.billing_account_id == "" || can(regex("^[A-Z0-9]{6}-[A-Z0-9]{6}-[A-Z0-9]{6}$", var.billing_account_id))
    error_message = "billing_account_id must be empty or match XXXXXX-XXXXXX-XXXXXX (from `gcloud billing accounts list`)."
  }
}

variable "monthly_budget_usd" {
  description = "Monthly budget threshold in USD for the billing budget alert (emails at 50% actual, 100% actual, and 100% forecasted)."
  type        = number
  default     = 5

  validation {
    condition     = var.monthly_budget_usd >= 1 && var.monthly_budget_usd <= 1000 && floor(var.monthly_budget_usd) == var.monthly_budget_usd
    error_message = "monthly_budget_usd must be a whole integer between 1 and 1000."
  }
}

locals {
  backup_bucket_name        = var.backup_bucket_name != "" ? var.backup_bucket_name : "${var.project_id}-splitledger-backups"
  public_assets_bucket_name = var.public_assets_bucket_name != "" ? var.public_assets_bucket_name : "${var.project_id}-splitledger-public-assets"
}
