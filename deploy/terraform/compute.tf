resource "google_compute_instance" "vm" {
  name                      = var.instance_name
  machine_type              = "e2-micro"
  zone                      = var.zone
  tags                      = [var.instance_name]
  allow_stopping_for_update = true

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
      type  = "pd-standard"
      size  = var.disk_size_gb
    }
  }

  # External IPv6 only (no access_config block) avoids the ~$3.65/mo external IPv4 charge.
  # Cloudflare Tunnel connects outbound over IPv6 and serves IPv4 + IPv6 clients at the edge.
  network_interface {
    subnetwork = google_compute_subnetwork.main.id
    stack_type = "IPV4_IPV6"

    ipv6_access_config {
      network_tier = "PREMIUM"
    }
  }

  service_account {
    email  = google_service_account.vm.email
    scopes = ["https://www.googleapis.com/auth/cloud-platform"]
  }

  shielded_instance_config {
    enable_secure_boot          = true
    enable_vtpm                 = true
    enable_integrity_monitoring = true
  }

  metadata = {
    enable-oslogin         = var.enable_oslogin ? "TRUE" : "FALSE"
    block-project-ssh-keys = "TRUE"
    startup-script = templatefile("${path.module}/startup.sh.tftpl", {
      region          = var.region
      backup_bucket   = google_storage_bucket.backups.name
      snapshot_script = chomp(file("${path.module}/../scripts/snapshot.sh"))
    })
  }

  lifecycle {
    precondition {
      condition     = startswith(var.zone, "${var.region}-")
      error_message = "var.zone (${var.zone}) must belong to var.region (${var.region})."
    }
  }
}
