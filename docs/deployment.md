# Deploying SplitLedger (GCP Always Free VM + Cloudflare Tunnel + GCS Backups)

Deploy SplitLedger on a **$0/month Always Free** Google Cloud `e2-micro` VM with:

- **Terraform** managing GCP infrastructure (IPv6-only VPC, IAP-only SSH, GCS backup bucket, Artifact Registry, least-privilege VM service account, and the VM) with remote state in GCS.
- **Cloudflare Tunnel (`cloudflared`)** connecting outbound over IPv6 to serve HTTPS on your custom domain to both IPv4 and IPv6 clients — **zero open inbound ports**.
- **Continuous GCS backups:** Litestream v0.5 replicates SQLite WAL changes to Cloud Storage, and a systemd timer `rsync`s receipt attachments every 15 minutes.
- **Auth:** Google OAuth consent screen in **Testing** mode **plus** `ALLOWED_EMAILS` enforced directly inside SplitLedger.

All repeatable commands live in `Taskfile.yml` and delegate to scripts under [`deploy/scripts/`](../deploy/scripts/).

---

## Architecture & Cost Breakdown

```text
Phones / Desktop (IPv4 or IPv6, HTTPS)
  └── Cloudflare Edge (custom domain, WAF/DDoS, automatic TLS)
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
| Artifact Registry | Docker repo with cleanup policy (keep 3 recent) | 0.5 GB-months | **$0/mo** |
| Cloudflare Tunnel | Free Zero Trust plan (up to 50 users) | Free forever | **$0/mo** |
| Domain DNS | Existing domain hosted on Cloudflare | — | Domain renewal only |

> **Cost guardrail:** Terraform validates `region`, `zone`, `disk_size_gb`, `backup_bucket_name`, and `artifact_registry_repo`, sets `prevent_destroy = true` and a 7-day soft delete on the backup bucket, and omits `access_config` (no paid IPv4).

---

## Prerequisites

- **GCP account** with an active project and billing linked (required even for Always Free).
- [`gcloud` CLI](https://cloud.google.com/sdk/docs/install) authenticated (`gcloud auth login`).
- **Terraform** `>= 1.6.0` (or OpenTofu) and **go-task** (`task`).
- **Cloudflare account** managing DNS for your custom domain.
- **Docker** with `buildx` (for building and pushing `linux/amd64` images locally).

---

## One-Time Setup

### 1. Provision GCP with Terraform

```bash
# 1. Enable APIs, create tfstate bucket, write deploy/terraform/backend.hcl
task tf:bootstrap PROJECT_ID=YOUR_PROJECT_ID REGION=us-west1

# 2. Configure variables:
#    - Required: project_id, matching region/zone
#    - Recommended: billing_account_id = "XXXXXX-XXXXXX-XXXXXX" (from `gcloud billing accounts list`)
cp deploy/terraform/terraform.tfvars.example deploy/terraform/terraform.tfvars

# 3. Initialize, review plan, and apply
task tf:init
task tf:plan   # Confirm: e2-micro, 30 GB pd-standard, ipv6_access_config only, IAP-only TCP 22
task tf:apply
task tf:output
```

> **IAP SSH access:** Non-owner IAM accounts need `roles/iap.tunnelResourceAccessor` and `roles/compute.osAdminLogin`.
>
> **Lock file:** Commit `deploy/terraform/.terraform.lock.hcl` to git (it locks provider versions/checksums like `go.sum`, not state—remote state and runtime locking stay in GCS).

### 2. Configure Docker Auth & Push First Image

Images are built locally for `linux/amd64` via `docker buildx` and pushed directly to Artifact Registry—no GitHub Actions image publisher or Workload Identity Federation (WIF) setup is needed. Configure Docker's GCP credential helper once (adjust the registry host if you changed `region`):

```bash
gcloud auth configure-docker us-west1-docker.pkg.dev

# Build and push the initial :latest image (or pass TAG=v1.0.0):
task deploy:push-image
```

> **Upgrading from an earlier GitHub Actions/WIF setup:**
> 1. Remove `github_repository` from your local `deploy/terraform/terraform.tfvars` (if set) and run `task tf:apply` from your laptop to delete the old Workload Identity Pool, provider, and `splitledger-gha` service account from GCP.
> 2. Delete the old GitHub repository variables (`GCP_WIF_PROVIDER`, `GCP_WIF_SERVICE_ACCOUNT`, and `ARTIFACT_REGISTRY_IMAGE`) in **Settings → Secrets and variables → Actions → Variables** (or with `gh variable delete`).

### 3. Configure Cloudflare Tunnel (Dashboard)

Terraform stays GCP-only so no Cloudflare API token lives in Terraform state. *(Tunnel-only usage with Google OAuth inside SplitLedger consumes **0** Zero Trust seats.)*

1. Open the Cloudflare dashboard:
   - **Main dashboard (`dash.cloudflare.com`):** **Networking → Tunnels**
   - **Zero Trust / Cloudflare One (`one.dash.cloudflare.com`):** **Networks → Connectors → Tunnels**
2. Click **Create a tunnel → Cloudflared**, name it `splitledger`, and save.
3. Choose **Docker** and copy **only** the token string after `--token ` for `TUNNEL_TOKEN` (do **not** run the dashboard's `docker run` command). If the wizard waits for a connector before letting you continue, leave that tab open and proceed to steps 4–5 below—once `cloudflared` connects, it will let you finish adding the route.
4. Add the route (**Public Hostname**, or **Routes → Add route → Published application** in the newer UI):
   - **Subdomain / Domain:** e.g. `ledger.yourdomain.com` *(Cloudflare automatically creates the proxied DNS record)*
   - **Service Type:** `HTTP`
   - **Service URL:** `127.0.0.1:8080` *(not `localhost:8080` — Debian may resolve `localhost` to `::1` while SplitLedger binds to `127.0.0.1`)*

Keep Cloudflare defaults (no "Cache Everything" rule, no Cloudflare Access layer in front of Google OAuth, SSL/TLS at **Full** or **Full (strict)**, MFA enabled on your Cloudflare account).

### 4. Configure Google OAuth & Local Env Files

1. In [Google Cloud Console](https://console.cloud.google.com/) → **Google Auth Platform** (or **APIs & Services → OAuth consent screen**):
   - Audience: **External**, keep status in **Testing** mode, and add **only** allowed Gmail addresses under **Test users**.
   - SplitLedger issues its own 30-day HMAC-signed cookie, so Testing mode's 7-day Google token limit does not force weekly re-logins.
2. Create an OAuth **Web application** client with Authorized redirect URI:
   - `https://ledger.yourdomain.com/api/auth/google/callback`
3. Create local gitignored env files from the templates:
   ```bash
   cp deploy/splitledger.env.example deploy/splitledger.env
   cp deploy/cloudflared.env.example deploy/cloudflared.env
   chmod 600 deploy/splitledger.env deploy/cloudflared.env
   task secrets:session   # paste into SESSION_SECRET
   task secrets:vapid     # optional: paste into VAPID_* (replace mailto:you@example.com with a real email)
   ```
   Fill in `SPLITLEDGER_IMAGE`, `ALLOWED_EMAILS`, `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL`, `LITESTREAM_GCS_BUCKET`, and `TUNNEL_TOKEN`. Optionally add `PUBLIC_URL=https://ledger.yourdomain.com` to your root `.env` so `task deploy` and `task deploy:verify` pick it up automatically. Keep a copy of both env files in your password manager for disaster recovery.
   - **Fail-closed auth:** In production with Google OAuth configured, SplitLedger refuses to start without `ALLOWED_EMAILS` (unless `ALLOW_ANY_EMAIL=true`). To revoke an existing session immediately after removing an email, rotate `SESSION_SECRET`.
   - **Optional AI extraction:** Set `GEMINI_API_KEY` (and optional `GEMINI_MODEL`). Leave blank for offline mock mode.

### 5. First Deploy & Verify

Once Docker auth is configured for Artifact Registry:

```bash
task deploy PUBLIC_URL=https://ledger.yourdomain.com
```

This runs Terraform apply, builds and pushes the `linux/amd64` image locally, uploads `docker-compose.yml` + local `deploy/*.env` files, pulls & starts `splitledger` (waiting for `/api/health`), brings up `cloudflared`, and verifies the VM, GCS backups, and public URL. *(If you kept Cloudflare's tunnel wizard open from step 3, it should now show Connected—add the route and re-run `task deploy:verify PUBLIC_URL=https://ledger.yourdomain.com`.)*

> **DNS negative cache note:** If `curl` fails with exit status `6` right after adding the tunnel route, check `dig @1.1.1.1 ledger.yourdomain.com +short`. If Cloudflare returns proxy IPs, your router/ISP is still caching the earlier `NXDOMAIN` (Cloudflare's default SOA negative TTL is 30 min); test immediately on cellular or with `curl --resolve`.
>
> **IPv6 pull note:** If pulling `cloudflare/cloudflared` from Docker Hub fails over IPv6 on the VM, mirror it into Artifact Registry (`docker pull cloudflare/cloudflared:2026.12.2`, tag and push to `${artifact_registry_repo}/cloudflared:2026.12.2`), set `CLOUDFLARED_IMAGE` in `deploy/splitledger.env`, and re-run `task deploy`.

Also verify in a browser: sign in with an allowed Gmail account, confirm an unlisted account is blocked, and test *Add to Home Screen* + push notifications on mobile.

---

## Day-2 Operations

| Task | Command | What it does |
|---|---|---|
| **Full deploy (after any PR)** | `task deploy` | Runs `tf:apply`, builds & pushes the `linux/amd64` image locally, uploads `docker-compose.yml` + local `deploy/*.env` (if present), deploys `splitledger`, reconciles `cloudflared`, and runs `verify` *(flags: `SKIP_TF=true`, `SKIP_BUILD=true`, `SKIP_ENV=true`, `SKIP_VERIFY=true`, `AUTO_APPROVE=true`, `TAG=...`, `PUBLIC_URL=https://...`)* |
| Build & push image only | `task deploy:push-image` *(or `TAG=v1.0.0`)* | Builds `linux/amd64` locally via `docker buildx` and pushes to Artifact Registry |
| Deploy pushed image only | `task deploy:update` | Saves current tag, pulls `:latest`, restarts `splitledger`, waits for `/api/health` |
| Pin a specific tag | `task deploy:update TAG=v1.0.0` | Updates `SPLITLEDGER_IMAGE`, pulls, restarts, checks health |
| Roll back | `task deploy:rollback` *(or `TAG=v1.0.0`)* | Restores previous image saved in `/opt/splitledger/.previous_image` and restarts *(requires distinct tags per deploy; default `:latest` overwrites in place)* |
| Update Compose file | `task deploy:sync-compose` | Uploads `deploy/docker-compose.yml` (`chmod 640`) and applies it |
| Push updated secrets | `task deploy:env` | Validates placeholders, uploads both `.env` files (`chmod 600`), applies them |
| Status & disk/RAM | `task deploy:status` | Runs `docker compose ps`, `df -h`, and `free -h` on the VM |
| Logs | `task deploy:logs` *(or `SERVICE=cloudflared TAIL=100`)* | Tails container logs |
| Restart a service | `task deploy:restart` *(or `SERVICE=cloudflared`)* | Restarts a single service |
| Full health & backup check | `task deploy:verify PUBLIC_URL=https://...` | Checks containers, health, tunnel logs, backup timer, disk, and GCS objects |
| Non-destructive DB restore test | `task deploy:verify-restore` | Restores SQLite from GCS to `/tmp/verify.db` in-container and deletes it |
| Interactive SSH | `task deploy:ssh` | Opens an IAP SSH session |

*(SplitLedger handles `SIGTERM` gracefully with `stop_grace_period: 30s`, letting Litestream flush final WAL segments before exiting. Artifact Registry keeps the 3 most recent image versions under the 0.5 GB free tier; deploy with distinct tags such as `TAG=v1.0.0` or `TAG=sha-$(git rev-parse --short HEAD)` when you want fast `.previous_image` rollbacks.)*

### Disaster Recovery (Full VM Rebuild)

Both SQLite (`Litestream`) and receipt attachments (`systemd` rsync timer) live in the protected GCS bucket (`prevent_destroy = true`, 7-day soft delete):

1. Restore your saved `deploy/splitledger.env` and `deploy/cloudflared.env` locally (from your password manager).
2. Run:
   ```bash
   task deploy PUBLIC_URL=https://ledger.yourdomain.com
   ```
   Terraform recreates the VM (`startup.sh.tftpl` automatically restores `/var/lib/splitledger/attachments/` from GCS), builds & pushes the image locally (pass `SKIP_BUILD=true` if the tag is already in Artifact Registry), uploads Compose and env files, starts `splitledger` and `cloudflared`, and verifies health. On startup, `deploy/entrypoint.sh` sees `/data/splitledger.db` is missing and automatically restores it from GCS via Litestream before starting SplitLedger.
