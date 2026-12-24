resource "google_compute_network" "main" {
  name                    = "${var.instance_name}-vpc"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "main" {
  name                     = "${var.instance_name}-subnet"
  region                   = var.region
  network                  = google_compute_network.main.id
  ip_cidr_range            = "10.10.0.0/24"
  stack_type               = "IPV4_IPV6"
  ipv6_access_type         = "EXTERNAL"
  private_ip_google_access = true
}

# Only allow SSH via Google Cloud IAP TCP forwarding.
# All public inbound traffic (80, 443, 8080, 22) stays closed; Cloudflare Tunnel connects outbound.
resource "google_compute_firewall" "iap_ssh" {
  name    = "${var.instance_name}-allow-iap-ssh"
  network = google_compute_network.main.id

  direction               = "INGRESS"
  source_ranges           = ["35.235.240.0/20"]
  target_service_accounts = [google_service_account.vm.email]

  allow {
    protocol = "tcp"
    ports    = ["22"]
  }
}
