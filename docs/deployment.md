# Deploying SplitLedger (GCP Always Free VM + Cloudflare Tunnel + GCS Backups)

This guide walks through deploying SplitLedger on a **$0/month Always Free** Google Cloud `e2-micro` VM with:

- **Terraform** managing the GCP infrastructure (custom VPC, dual-stack external IPv6 subnet, IAP-only SSH firewall, GCS backup bucket, Artifact Registry repo, least-privilege VM service account, and the VM itself) with remote state in GCS.
- **Cloudflare Tunnel (`cloudflared`)** connecting outbound over IPv6 to serve your custom domain over HTTPS to both IPv4 and IPv6 clients — with **zero open inbound firewall ports**.
- **Continuous GCS backups:** Litestream v0.5 replicates SQLite WAL changes to Cloud Storage, and a systemd timer `rsync`s receipt attachments every 15 minutes.
- **Defense-in-depth auth:** Google OAuth consent screen in **Testing** mode **plus** `ALLOWED_EMAILS` enforced directly inside SplitLedger.

---

## Architecture & Cost Breakdown

```text
Phones / Desktop (IPv4 or IPv6, HTTPS)
  └── Cloudflare Edge (your custom domain, WAF/DDoS, automatic TLS)
        └── Outbound IPv6 tunnel (cloudflared, TUNNEL_EDGE_IP_VERSION=6)
              └── GCP e2-micro VM (Debian 12, 30 GB pd-standard, IPv6 only)
                    ├── SplitLedger (127.0.0.1:8080, non-root, read_only, API + PWA)
                    ├── Litestream v0.5 ──► gs://<backup-bucket>/db/splitledger.db
                    └── systemd timer (15m) ──► gs://<backup-bucket>/attachments/
```

| Resource | Configuration | Free Tier Allowance | Est. Cost |
|---|---|---|---|
| Compute Engine VM | `e2-micro` in `us-west1`, `us-central1`, or `us-east1` | 1 instance-month | **$0/mo** |
| Boot disk | 30 GB `pd-standard` (not Balanced/SSD) | 30 GB-months | **$0/mo** |
| External IP | IPv6 only (no `access_config` / IPv4) | Unlimited external IPv6 | **$0/mo** |
| Cloud Storage (backups + tfstate) | `STANDARD` in the same free-tier region | 5 GB-months + 5k Class A / 50k Class B ops | **$0/mo** |
| Artifact Registry | Docker repo with cleanup policy (keep 3 tagged) | 0.5 GB-months | **$0/mo** |
| Cloudflare Tunnel | Free Zero Trust plan (up to 50 users) | Free forever | **$0/mo** |
| Domain DNS | Existing domain hosted on Cloudflare | — | Domain renewal only |

> **Cost guardrail:** Terraform validates `region`, `zone`, `disk_size_gb`, `backup_bucket_name`, and `artifact_registry_repo`, sets `prevent_destroy = true` and a 7-day `soft_delete_policy` on the backup bucket, and omits `access_config` so you cannot accidentally provision a billed Balanced disk or external IPv4 (~$3.65/mo). Check `terraform plan` before applying.

> **Note on IPv6-only outbound traffic:** Google APIs (OAuth, Gemini, GCS, Artifact Registry), Cloudflare Tunnel, and Debian `apt` mirrors support IPv6. Some third-party registries (including Docker Hub depending on region) may intermittently lack IPv6 AAAA records; if pulling `cloudflare/cloudflared` fails on the VM, mirror it into your Artifact Registry repo and set `CLOUDFLARED_IMAGE` in `splitledger.env`. Verify iOS Safari/PWA Web Push (`web.push.apple.com`) once live as well.

---

## Prerequisites

On your local machine (or Cloud Shell):

- A **GCP account** with an active project and billing account linked (required even for Always Free).
- [`gcloud` CLI](https://cloud.google.com/sdk/docs/install) authenticated (`gcloud auth login`).
- **Terraform** `>= 1.6.0` (or OpenTofu).
- **Docker** with `buildx` (for building the `linux/amd64` container image).
- A **Cloudflare account** managing DNS for your custom domain (e.g., `yourdomain.com`).

---

## Part 1 — Provision GCP with Terraform

Terraform manages all GCP resources and stores its state in a dedicated versioned GCS bucket.

### 1.1 Bootstrap APIs and Remote State Bucket

Run the idempotent bootstrap script from the repo root (choose `us-west1`, `us-central1`, or `us-east1`):

```bash
./deploy/terraform/bootstrap.sh YOUR_PROJECT_ID us-west1
```

This script:
1. Enables `compute`, `storage`, `iam`, `iamcredentials`, `sts`, `artifactregistry`, `iap`, and `cloudresourcemanager` APIs.
2. Creates a private, versioned `STANDARD` GCS bucket `<PROJECT_ID>-splitledger-tfstate`.
3. Writes `deploy/terraform/backend.hcl` (gitignored).

### 1.2 Configure Variables & Apply

```bash
cd deploy/terraform
cp terraform.tfvars.example terraform.tfvars
# Edit terraform.tfvars and set project_id = "YOUR_PROJECT_ID" (and matching region/zone).
# To enable automated GitHub Actions builds (Part 2), also set:
#   github_repository = "OWNER/REPO"

terraform init -backend-config=backend.hcl
terraform plan
```

Before running `apply`, confirm in the `terraform plan` output:
- `machine_type = "e2-micro"`
- `type = "pd-standard"` and `size = 30`
- `network_interface` has `ipv6_access_config` and **no** `access_config` block (no external IPv4)
- Only one ingress firewall rule: TCP `22` from `35.235.240.0/20` (Google IAP)

Then apply and save the outputs:

```bash
terraform apply
terraform output
```

Note down these output values:
- `artifact_registry_image` (e.g., `us-west1-docker.pkg.dev/YOUR_PROJECT_ID/splitledger/splitledger`)
- `backup_bucket` (e.g., `YOUR_PROJECT_ID-splitledger-backups`)
- `iap_ssh_command`
- `github_wif_provider` and `github_actions_service_account` (populated when `github_repository` is set)

> **IAP SSH access:** If you are using a non-owner IAM account, grant yourself `roles/iap.tunnelResourceAccessor` and `roles/compute.osAdminLogin` on the project before running the `iap_ssh_command`.

---

## Part 2 — Build & Push the Container Image

The Dockerfile builds the React PWA (`web/dist`), compiles a static pure-Go binary (`CGO_ENABLED=0`), bundles Litestream `v0.5.21`, and runs as non-root user `10001:10001` on Alpine Linux. Never build on the 1 GB `e2-micro` VM itself.

### 2.1 Automated Builds via GitHub Actions (Recommended)

[`.github/workflows/docker.yml`](../.github/workflows/docker.yml) builds the `linux/amd64` image on every relevant pull request (dry-run only) and pushes to Artifact Registry on pushes to `main` and `v*` tags using keyless GCP Workload Identity Federation (no long-lived service account keys).

1. Set `github_repository = "OWNER/REPO"` in `deploy/terraform/terraform.tfvars` and run `terraform apply`. Terraform creates the Workload Identity Pool, OIDC provider (restricted to `OWNER/REPO` on `refs/heads/main` and `refs/tags/v*`), and a dedicated service account granted `roles/artifactregistry.writer` **only** on the SplitLedger Artifact Registry repository.
2. In your GitHub repository under **Settings → Secrets and variables → Actions → Variables**, create these three repository variables using `terraform output`:

| Variable | Terraform Output |
|---|---|
| `GCP_WIF_PROVIDER` | `terraform -chdir=deploy/terraform output -raw github_wif_provider` |
| `GCP_WIF_SERVICE_ACCOUNT` | `terraform -chdir=deploy/terraform output -raw github_actions_service_account` |
| `ARTIFACT_REGISTRY_IMAGE` | `terraform -chdir=deploy/terraform output -raw artifact_registry_image` |

Until all three repository variables are set, pushes to `main` and `v*` tags still run a dry-run `linux/amd64` build and emit a notice instead of failing.

**Tagging scheme:**
- `:latest` — updated on pushes to the default branch (`main`).
- `:sha-<short>` — pushed for every commit (used for pinning and rollbacks).
- `:<version>` and `:<major>.<minor>` — pushed for `v*` semver tags (e.g., `v1.2.3` publishes `:1.2.3` and `:1.2`).

Build provenance attestations are disabled (`provenance: false`) so extra attestation manifests do not count against Artifact Registry's `keep_count = 3` Always Free cleanup policy.

### 2.2 Manual Local Build (Fallback)

To build and push from your local machine instead of CI:

```bash
# Return to repository root
cd ../..

# Authenticate Docker with Artifact Registry (match your chosen region)
gcloud auth configure-docker us-west1-docker.pkg.dev

# Build for linux/amd64 and push
IMAGE="$(terraform -chdir=deploy/terraform output -raw artifact_registry_image):latest"
docker buildx build --platform linux/amd64 -t "${IMAGE}" --push .
```

---

## Part 3 — Configure Cloudflare Tunnel (Cloudflare Dashboard)

Terraform intentionally stays GCP-only so you do not need to store a Cloudflare API token in Terraform state. Set up the tunnel once in the Cloudflare dashboard:

1. Sign in to the [Cloudflare Zero Trust dashboard](https://one.dash.cloudflare.com/) (enable the **Free** plan if prompted — $0/mo up to 50 users).
2. Navigate to **Networks → Tunnels → Create a tunnel**.
3. Select **Cloudflared** as the connector type, name it `splitledger`, and click **Save tunnel**.
4. Under **Install and run a connector**, pick Docker (or any option) solely to copy the long token string after `--token `. Save it for `TUNNEL_TOKEN` in `cloudflared.env` — **do not** run the dashboard's `docker run` command on your VM (`deploy/docker-compose.yml` runs `cloudflared` for you with IPv6 and read-only hardening).
5. Click **Next** and add a **Public Hostname** route:
   - **Subdomain:** `ledger` (or your preferred subdomain)
   - **Domain:** `yourdomain.com`
   - **Service Type:** `HTTP`
   - **Service URL:** `127.0.0.1:8080`

> **Important:** Use `127.0.0.1:8080` — **not** `localhost:8080`. On Debian Linux, `localhost` may resolve to IPv6 `::1` while SplitLedger intentionally binds strictly to `127.0.0.1:8080`, which would cause HTTP 502 errors.

### Recommended Cloudflare Settings for the Subdomain

- **Do NOT add a "Cache Everything" rule:** Cloudflare's defaults respect `Set-Cookie` and `Cache-Control: private, no-store`.
- **Do NOT put Cloudflare Access in front of SplitLedger:** Google OAuth Testing mode + `ALLOWED_EMAILS` already gates access without double logins or PWA manifest/service worker issues.
- **Keep Cloudflare MFA enabled & tunnel routing minimal:** Because `cloudflared` shares `network_mode: host`, only route public hostnames to `http://127.0.0.1:8080` — never to loopback admin ports or `169.254.169.254`.
- **SSL/TLS mode:** Leave your zone at **Full** or **Full (strict)**; Cloudflare terminates TLS at the edge automatically for Tunnel hostnames.

---

## Part 4 — Configure Google OAuth, Secrets & Optional Features

### 4.1 Google OAuth 2.0 Web Client

1. In [Google Cloud Console](https://console.cloud.google.com/), select your project and open **Google Auth Platform** (or **APIs & Services → OAuth consent screen**).
2. Configure branding:
   - **App name:** `SplitLedger`
   - **Support email:** your email
   - **Audience:** **External**
3. Leave the publishing status in **Testing** mode (no Google app verification required).
   - Under **Test users**, add **only** the Gmail addresses allowed to sign in (e.g., you and your partner).
   - Because SplitLedger issues its own 30-day HMAC-signed session cookie instead of relying on Google refresh tokens, Testing mode's 7-day Google token limit does not force weekly re-logins.
4. Open **Clients** (or **Credentials → Create Credentials → OAuth client ID**):
   - **Application type:** `Web application`
   - **Authorized redirect URIs:** `https://ledger.yourdomain.com/api/auth/google/callback`
5. Save the generated `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`.

### 4.2 Required Secrets

- **`SESSION_SECRET`:** Generate locally with:
  ```bash
  openssl rand -hex 32
  ```
- **`ALLOWED_EMAILS`:** Comma-separated list of permitted Google emails (case-insensitive, trimmed), e.g., `you@gmail.com,partner@gmail.com`. Any unlisted Google account receives `403 Forbidden` before a user row or session cookie is created.
  - **Fail-closed default:** In `ENV=production` with Google OAuth configured, SplitLedger refuses to start if `ALLOWED_EMAILS` is unset or malformed (unless you explicitly opt in with `ALLOW_ANY_EMAIL=true`).
  - **Revoking an existing user:** Removing an email from `ALLOWED_EMAILS` blocks new OAuth logins immediately, but existing 30-day session cookies remain valid until they expire. Rotate `SESSION_SECRET` (or delete the user row from SQLite) to revoke active sessions right away.

### 4.3 Optional Features

- **AI receipt scanning & PDF statement extraction (`GEMINI_API_KEY`):** Create a key in [Google AI Studio](https://aistudio.google.com/). Leave unset to run in deterministic offline mock mode. Optionally pin `GEMINI_MODEL` (defaults to `gemini-flash-latest`).
- **Web Push PWA notifications (`VAPID_*`):** Generate a VAPID key pair once using Node/npx (or any Web Push CLI):
  ```bash
  npx web-push generate-vapid-keys
  ```
  Set `VAPID_PUBLIC_KEY`, `VAPID_PRIVATE_KEY`, and `VAPID_SUBJECT=mailto:you@gmail.com`.

---

## Part 5 — Deploy & Start SplitLedger on the VM

### 5.1 Upload `docker-compose.yml` and Env Templates

SplitLedger and `cloudflared` use **separate env files** (`splitledger.env` and `cloudflared.env`) so the app container never sees `TUNNEL_TOKEN` and `cloudflared` never sees app/OAuth secrets.

Use IAP to copy the files to the VM (replace instance/zone/project with your Terraform outputs):

```bash
VM="$(terraform -chdir=deploy/terraform output -raw instance_name)"
ZONE="$(terraform -chdir=deploy/terraform output -raw zone)"
PROJECT="YOUR_PROJECT_ID"

gcloud compute scp deploy/docker-compose.yml "${VM}:/tmp/docker-compose.yml" \
  --zone="${ZONE}" --project="${PROJECT}" --tunnel-through-iap
gcloud compute scp deploy/splitledger.env.example "${VM}:/tmp/splitledger.env.example" \
  --zone="${ZONE}" --project="${PROJECT}" --tunnel-through-iap
gcloud compute scp deploy/cloudflared.env.example "${VM}:/tmp/cloudflared.env.example" \
  --zone="${ZONE}" --project="${PROJECT}" --tunnel-through-iap
```

### 5.2 SSH In, Create Env Files, and Start the Stack

```bash
gcloud compute ssh "${VM}" --zone="${ZONE}" --project="${PROJECT}" --tunnel-through-iap
```

On the VM:

```bash
# Confirm the startup script finished installing Docker, swap, and the backup timer
sudo journalctl -u google-startup-scripts.service --no-pager | tail -n 30

# Move Compose file and create restricted env files
sudo mv /tmp/docker-compose.yml /opt/splitledger/docker-compose.yml
sudo mv /tmp/splitledger.env.example /opt/splitledger/splitledger.env
sudo mv /tmp/cloudflared.env.example /opt/splitledger/cloudflared.env
sudo chmod 600 /opt/splitledger/splitledger.env /opt/splitledger/cloudflared.env
sudo chmod 640 /opt/splitledger/docker-compose.yml

# Edit both env files with your real values:
sudo nano /opt/splitledger/splitledger.env
sudo nano /opt/splitledger/cloudflared.env

# Pull images and start both services
cd /opt/splitledger
sudo docker compose --env-file splitledger.env pull
sudo docker compose --env-file splitledger.env up -d
```

> **If pulling `cloudflare/cloudflared` fails over IPv6:** Check `getent aaaa registry-1.docker.io`. If Docker Hub cannot be reached over IPv6 from your region, mirror the image from your local machine into Artifact Registry (`docker pull cloudflare/cloudflared:2026.11.2`, tag and push to `${artifact_registry_repo}/cloudflared:2026.11.2`) and set `CLOUDFLARED_IMAGE` in `splitledger.env`.

> **Note:** Both containers run with `network_mode: host`, `read_only: true`, `cap_drop: [ALL]`, and `no-new-privileges:true`. SplitLedger binds strictly to `127.0.0.1:8080`, so it is unreachable directly on the VM's external IPv6 address.

### 5.3 Verification Checklist

1. **Local health check on the VM:**
   ```bash
   curl -sf http://127.0.0.1:8080/api/health
   sudo docker compose -f /opt/splitledger/docker-compose.yml --env-file /opt/splitledger/splitledger.env ps
   ```
2. **Cloudflare Tunnel IPv6 registration:**
   ```bash
   sudo docker compose -f /opt/splitledger/docker-compose.yml --env-file /opt/splitledger/splitledger.env logs --tail=30 cloudflared
   ```
   Look for `Registered tunnel connection` lines (over IPv6). In the Cloudflare dashboard, the tunnel status should show **Healthy**.
3. **Public HTTPS endpoint:**
   ```bash
   curl -sf https://ledger.yourdomain.com/api/health
   ```
4. **Google OAuth & `ALLOWED_EMAILS`:**
   - Open `https://ledger.yourdomain.com` in a browser and sign in with an allowed Gmail address — confirm login succeeds and redirects to `/`.
   - Confirm an unlisted email is blocked (by Google Testing mode and/or SplitLedger returning `403 Forbidden`).
5. **Litestream SQLite backup in GCS:**
   Wait ~30 seconds after creating a group/expense, then from your local machine run:
   ```bash
   BUCKET="$(terraform -chdir=deploy/terraform output -raw backup_bucket)"
   gcloud storage ls -l "gs://${BUCKET}/db/"
   ```
6. **Attachment backup timer on the VM:**
   ```bash
   systemctl list-timers splitledger-sync-attachments.timer
   sudo systemctl start splitledger-sync-attachments.service
   sudo journalctl -u splitledger-sync-attachments.service --no-pager -n 20
   ```
7. **Mobile PWA & Push:**
   - On iPhone Safari: *Share → Add to Home Screen*, open the installed PWA, and test enabling notifications (requires iOS 16.4+ installed Home Screen app).
   - On Android Chrome: *Install app*, then test enabling notifications.

---

## Part 6 — Day-2 Operations

### Updating SplitLedger

With GitHub Actions configured (Part 2.1), merging to `main` automatically builds and pushes `:latest` and `:sha-<short>` (and pushing a `v*` tag pushes semver tags alongside `:sha-<short>`).

To deploy the latest image on the VM:

```bash
cd /opt/splitledger
sudo docker compose --env-file splitledger.env pull splitledger
sudo docker compose --env-file splitledger.env up -d splitledger
```

To **pin or roll back** to a specific commit image (within the 3 most recent versions retained by Artifact Registry), edit `SPLITLEDGER_IMAGE` in `/opt/splitledger/splitledger.env` to use its `:sha-<short>` tag (for example, `...:sha-abc1234`), then pull and restart:

```bash
sudo nano /opt/splitledger/splitledger.env
cd /opt/splitledger
sudo docker compose --env-file splitledger.env pull splitledger
sudo docker compose --env-file splitledger.env up -d splitledger
```

If deploying without GitHub Actions, build and push from your local machine first:

```bash
IMAGE="$(terraform -chdir=deploy/terraform output -raw artifact_registry_image):latest"
docker buildx build --platform linux/amd64 -t "${IMAGE}" --push .
```

SplitLedger handles `SIGTERM` gracefully (draining HTTP requests and closing SQLite cleanly), while Litestream flushes final WAL segments before exiting (`stop_grace_period: 30s`). Artifact Registry's cleanup policy deletes versions older than 24 hours except the 3 most recent versions (`keep-recent-versions`) so storage stays under the 0.5 GB free limit.

### Monitoring Backups & Disk

```bash
# View Litestream logs inside the SplitLedger container
sudo docker compose -f /opt/splitledger/docker-compose.yml --env-file /opt/splitledger/splitledger.env logs --tail=50 splitledger

# Check free disk space and swap usage
df -h / /var/lib/splitledger
free -h
```

### Testing a Restore / Disaster Recovery (Full VM Rebuild)

Because both SQLite (`Litestream`) and receipt attachments (`systemd` rsync timer) are stored in the versioned GCS bucket (`force_destroy = false`, `prevent_destroy = true`, 7-day soft delete), rebuilding from scratch takes only a few minutes:

1. Re-run `terraform apply` inside `deploy/terraform/` to recreate the VM (existing GCS bucket and Artifact Registry repo are preserved).
2. On boot, `startup.sh.tftpl` automatically restores `/var/lib/splitledger/attachments` from `gs://<backup-bucket>/attachments/`.
3. Upload `deploy/docker-compose.yml` and your saved `splitledger.env` + `cloudflared.env` (both `chmod 600`), then run `sudo docker compose --env-file splitledger.env pull && sudo docker compose --env-file splitledger.env up -d`.
4. On container startup, `deploy/entrypoint.sh` sees `/data/splitledger.db` is missing and runs `litestream restore -if-db-not-exists -if-replica-exists` from GCS before launching SplitLedger.

To verify your SQLite backup non-destructively at any time (without stopping SplitLedger), run a restore to `/tmp/verify.db` (note: `/tmp` is a 64 MB RAM-backed `tmpfs` inside the container, so delete it immediately afterward):

```bash
sudo docker compose -f /opt/splitledger/docker-compose.yml --env-file /opt/splitledger/splitledger.env exec splitledger \
  sh -c 'litestream restore -config /tmp/litestream.yml -o /tmp/verify.db /data/splitledger.db && ls -lh /tmp/verify.db && rm -f /tmp/verify.db'
```
