# Deploying SplitLedger (GCP Always Free VM + Cloudflare Tunnel + GCS Backups)

Deploy SplitLedger on a **$0/month Always Free** Google Cloud `e2-micro` VM with:

- **Terraform** managing GCP infrastructure (IPv6-only VPC, IAP-only SSH, GCS backup bucket, Artifact Registry, least-privilege VM service account, and the VM) with remote state in GCS.
- **Cloudflare Tunnel (`cloudflared`)** connecting outbound over IPv6 to serve HTTPS on your custom domain to both IPv4 and IPv6 clients — **zero open inbound ports**.
- **Continuous GCS backups:** Litestream v0.5 replicates SQLite WAL changes to Cloud Storage, a daily systemd timer uploads tiered (GFS) `.db.gz` snapshots, and a 15-minute systemd timer `rsync`s receipt attachments.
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
                    ├── Docker gcplogs ──► Cloud Logging (gcplogs-docker-driver, 30d default retention)
                    ├── Litestream v0.5 ──► gs://<backup-bucket>/db/splitledger.db
                    ├── systemd timer (daily) ──► gs://<backup-bucket>/snapshots/{daily,weekly,monthly}/
                    └── systemd timer (15m) ──► gs://<backup-bucket>/attachments/
```

| Resource | Configuration | Free Tier Allowance | Est. Cost |
|---|---|---|---|
| Compute Engine VM | `e2-micro` in `us-west1`, `us-central1`, or `us-east1` | 1 instance-month | **$0/mo** |
| Boot disk | 30 GB `pd-standard` (not Balanced/SSD) | 30 GB-months | **$0/mo** |
| External IP | IPv6 only (no `access_config` / IPv4) | Unlimited external IPv6 | **$0/mo** |
| Cloud Storage (backups + tfstate) | `STANDARD` in the same free-tier region | 5 GB-months + 5k Class A / 50k Class B ops | **$0/mo** |
| Cloud Logging | Docker `gcplogs` driver (no Ops Agent), `_Default` 30-day retention | 50 GiB/month ingestion + 30d default retention | **$0/mo** |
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
| Logs (local VM cache) | `task deploy:logs` *(or `SERVICE=cloudflared TAIL=100`)* | Tails container logs from Docker's bounded dual-logging cache over SSH |
| Cloud Logs (persisted) | `task deploy:cloud-logs` *(or `SERVICE=splitledger TAIL=100 FRESHNESS=7d`)* | Reads persisted container logs from Cloud Logging via `gcloud logging read` without SSH |
| Restart a service | `task deploy:restart` *(or `SERVICE=cloudflared`)* | Restarts a single service |
| Full health & backup check | `task deploy:verify PUBLIC_URL=https://...` | Checks containers, health, tunnel logs, backup timers, disk, Litestream objects, and tiered snapshots |
| Non-destructive DB restore test | `task deploy:verify-restore` | Restores SQLite from GCS to `/tmp/verify.db` in-container and deletes it |
| Interactive SSH | `task deploy:ssh` | Opens an IAP SSH session |

*(SplitLedger handles `SIGTERM` gracefully with `stop_grace_period: 30s`, letting Litestream flush final WAL segments before exiting. Artifact Registry keeps the 3 most recent image versions under the 0.5 GB free tier; deploy with distinct tags such as `TAG=v1.0.0` or `TAG=sha-$(git rev-parse --short HEAD)` when you want fast `.previous_image` rollbacks.)*

### Cloud Logging

Container stdout/stderr for both `splitledger` and `cloudflared` ships directly to Cloud Logging using Docker's built-in `gcplogs` driver — **no GCP Ops Agent** is installed, keeping memory usage minimal on the 1 GB RAM `e2-micro` VM:

- **Non-blocking delivery:** `mode: non-blocking` with `max-buffer-size: "4m"` prevents container stdout stalls during transient Cloud Logging API hiccups.
- **Dual logging kept enabled:** `cache-disabled: "false"` with `cache-max-size: "10m"`, `cache-max-file: "3"`, and `cache-compress: "true"` keeps a bounded local ring-buffer cache on disk so `task deploy:logs` and `task deploy:verify` continue working over SSH.
- **Free-tier cost:** Couple-scale logs are only a few MB/month — far under the **50 GiB/month** ingestion and **30-day `_Default` bucket retention** free tier.
- **Alerts:** User-facing reconciliation alerts stay inside Web Push (`#281`), avoiding Cloud Monitoring setup and notification channels.

**Rollout order for an existing VM** *(Docker's `gcplogs` driver calls `Ping()` on container startup and refuses to start containers if the API or IAM role is missing)*:

1. Enable the Logging API:
   ```bash
   gcloud services enable logging.googleapis.com --project=YOUR_PROJECT_ID
   ```
   *(Or re-run `task tf:bootstrap PROJECT_ID=YOUR_PROJECT_ID`.)*
2. Grant `roles/logging.logWriter` to the VM service account:
   ```bash
   task tf:apply
   ```
3. Upload and apply the updated Compose file:
   ```bash
   task deploy:sync-compose
   ```
   *(After Step 1, running `task deploy` also applies Terraform before syncing Compose.)*

> **Opting out:**
> 1. Revert the `logging:` blocks in `deploy/docker-compose.yml` to `driver: json-file` with `max-size: "10m"` and `max-file: "3"`.
> 2. Run `task deploy:sync-compose` so the VM stops using `gcplogs`.
> 3. Set `enable_cloud_logging = false` in `deploy/terraform/terraform.tfvars` and run `task tf:apply`.

**Useful Logs Explorer queries** (Cloud Console → Logging → Logs Explorer; replace `YOUR_PROJECT_ID` and `splitledger` if you customized `instance_name`). *(Go's default `log`/`slog` logger writes to `stderr`, so filter on `jsonPayload.message` rather than Cloud Logging `severity`.)*

- **All SplitLedger container logs:**
  ```text
  logName="projects/YOUR_PROJECT_ID/logs/gcplogs-docker-driver"
  jsonPayload.instance.name="splitledger"
  jsonPayload.container.name="/splitledger"
  ```
- **Warnings, errors, and failures:**
  ```text
  logName="projects/YOUR_PROJECT_ID/logs/gcplogs-docker-driver"
  jsonPayload.instance.name="splitledger"
  jsonPayload.container.name="/splitledger"
  (jsonPayload.message:"WARNING:" OR jsonPayload.message:" WARN " OR jsonPayload.message:" ERROR " OR jsonPayload.message:"failed")
  ```
- **Quota denials & storage caps:**
  ```text
  logName="projects/YOUR_PROJECT_ID/logs/gcplogs-docker-driver"
  jsonPayload.instance.name="splitledger"
  jsonPayload.container.name="/splitledger"
  (jsonPayload.message:"gemini quota denied" OR jsonPayload.message:"attachment storage cap exceeded")
  ```
- **Reconciliation activity:**
  ```text
  logName="projects/YOUR_PROJECT_ID/logs/gcplogs-docker-driver"
  jsonPayload.instance.name="splitledger"
  jsonPayload.container.name="/splitledger"
  jsonPayload.message:"reconciliation"
  ```

### Database Backups & Tiered Snapshots (GFS)

SplitLedger combines three complementary layers inside the same versioned GCS backup bucket (`prevent_destroy = true`, 7-day soft delete):

| Prefix | Producer & Schedule | Retention | Versioning / Noncurrent Behavior |
|---|---|---|---|
| `db/` | Litestream v0.5 (every `10s` WAL sync, `24h` snapshot) | ~24h live PITR | Noncurrent versions deleted `30` days after Litestream removes them (`backup_retention_days`) + 7d soft delete |
| `snapshots/daily/` | `splitledger-snapshot.timer` (`03:15 UTC` daily, + up to `5m` jitter) | **30 days** | `age = 30` (applies to live + noncurrent) + ~24h async lifecycle pass + 7d soft delete |
| `snapshots/weekly/` | Server-side copy from `daily/` on **Sundays** | **90 days (~3 mo)** | `age = 90` (applies to live + noncurrent) + ~24h async lifecycle pass + 7d soft delete |
| `snapshots/monthly/` | Server-side copy from `daily/` on **1st of month** | **365 days (1 yr)** | `age = 365` (applies to live + noncurrent) + ~24h async lifecycle pass + 7d soft delete |
| `attachments/` | `splitledger-sync-attachments.timer` (every `15m`, append-only `rsync`) | Indefinite | Noncurrent versions deleted `30` days after deletion/overwrite + 7d soft delete |

Each snapshot is created by [`deploy/scripts/snapshot.sh`](../deploy/scripts/snapshot.sh) (installed at `/usr/local/bin/splitledger-snapshot.sh` and run sandboxed as UID/GID `10001`). It uses SQLite's online `.backup` API against the live WAL database with a 30s busy timeout, verifies `PRAGMA integrity_check; == ok`, compresses with `gzip -9`, and uploads atomically to GCS with `--content-type=application/gzip`. Sunday and 1st-of-month copies are promoted server-side from the daily object (so if the 1st falls on a Sunday, both `weekly/` and `monthly/` are written). Receipt files under `attachments/` are already append-only with immutable IDs and are **not** duplicated into snapshot prefixes.

**Versioning & noncurrent interaction:** The bucket has Object Versioning enabled with an unscoped `days_since_noncurrent_time = var.backup_retention_days` (`30` days) rule. The prefix-scoped `age` rules omit `with_state` (defaulting to both live and noncurrent versions). In GCS, when multiple `Delete` rules exist, any matching rule triggers deletion:
- When a snapshot reaches its tier age (30 / 90 / 365 days), GCS archives it to noncurrent and immediately makes that noncurrent version eligible for permanent deletion on the next lifecycle pass (~24h asynchronously), followed by the 7-day soft-delete window — it does **not** sit for an extra 30 days as noncurrent.
- If a snapshot is deleted or overwritten early (e.g., compromised VM credentials), the unscoped `days_since_noncurrent_time` rule keeps that noncurrent version recoverable until `30` days (or the tier's `age`, whichever comes first), plus the 7-day soft-delete window.
- Keeping the noncurrent rule unscoped also ensures any custom `LITESTREAM_GCS_PATH` prefix continues to expire old versions automatically.

**Storage impact vs. 5 GB GCS Always Free tier:** At steady state there are at most **30 daily + 13 weekly + 12 monthly = 55** live `.db.gz` objects (~56 during async lifecycle overlap), plus roughly 9–10 objects in the 7-day soft-delete window (**~64–66 objects** total including soft delete). Typical SQLite finance databases compress 3–5× with `gzip -9`:
- **1 MB compressed** DB → ~55 MB live / **~65 MB** with soft delete (~1.3% of the 5 GB free tier)
- **10 MB compressed** DB → ~550 MB live / **~650 MB** with soft delete (~13% of the 5 GB free tier)
- **50 MB compressed** DB → ~2.75 GB live / **~3.25 GB** with soft delete (~65% of the 5 GB free tier)

Daily uploads plus weekly/monthly server-side copies total ~33–37 Class A write operations per month (well under the 5,000/month free tier) and incur zero egress for same-region VM↔bucket transfers (downloading snapshots locally counts against the 1 GB/month free-tier internet egress allowance).

> **Rolling out to an existing VM:** Updating `metadata.startup-script` via `task tf:apply` does not automatically re-run the startup script on an already-running VM. After `task tf:apply`, open `task deploy:ssh` and either reboot (`sudo reboot`) or run `sudo google_metadata_script_runner startup`. Trigger an immediate first snapshot with `sudo systemctl start splitledger-snapshot.service` and confirm with `task deploy:verify`.

#### Restoring from a Standalone Snapshot

To inspect or roll back to a specific daily, weekly, or monthly snapshot:

```bash
BUCKET="$(terraform -chdir=deploy/terraform output -raw backup_bucket)"

# 1. List available snapshots and pick one (e.g. monthly/2026-12-01.db.gz)
gcloud storage ls -l "gs://${BUCKET}/snapshots/daily/"
gcloud storage ls -l "gs://${BUCKET}/snapshots/weekly/"
gcloud storage ls -l "gs://${BUCKET}/snapshots/monthly/"

# 2. Download, decompress, and verify integrity locally (or on the VM)
gcloud storage cp "gs://${BUCKET}/snapshots/daily/YYYY-MM-DD.db.gz" ./restore.db.gz
gunzip ./restore.db.gz
sqlite3 -readonly ./restore.db "PRAGMA integrity_check;"   # must print: ok
# (Inside a read-only directory, use: sqlite3 "file:./restore.db?immutable=1" "PRAGMA integrity_check;")
```

To replace the live production database on the VM with the verified `restore.db` (run via `task deploy:ssh` after placing the verified file at `/root/restore.db` with mode `0600`):

```bash
COMPOSE="sudo docker compose -f /opt/splitledger/docker-compose.yml --env-file /opt/splitledger/splitledger.env"
BUCKET="$(sudo grep '^LITESTREAM_GCS_BUCKET=' /opt/splitledger/splitledger.env | cut -d= -f2-)"
# Adjust if you overrode LITESTREAM_GCS_PATH in /opt/splitledger/splitledger.env (default: db/splitledger.db).
LITESTREAM_PATH="$(sudo grep '^LITESTREAM_GCS_PATH=' /opt/splitledger/splitledger.env | cut -d= -f2- || true)"
LITESTREAM_PATH="${LITESTREAM_PATH:-db/splitledger.db}"
TS="$(date -u +%Y%m%dT%H%M%SZ)"

# 1. Stop SplitLedger so SQLite and Litestream release the database cleanly
${COMPOSE} stop splitledger

# 2. Move aside the existing DB, WAL/SHM sidecars, and Litestream metadata dir as root
#    (expand inside root shell so -wal/-shm are not missed inside 0750 /var/lib/splitledger)
sudo mkdir -m 0700 "/var/lib/splitledger-pre-restore-${TS}"
sudo sh -c "for f in /var/lib/splitledger/splitledger.db /var/lib/splitledger/splitledger.db-wal /var/lib/splitledger/splitledger.db-shm /var/lib/splitledger/.splitledger.db-litestream; do [ ! -e \"\$f\" ] || mv \"\$f\" '/var/lib/splitledger-pre-restore-${TS}/'; done"

# 3. Archive the old live Litestream replica so Litestream starts a clean generation
#    from the restored snapshot instead of hitting a TXID mismatch
gcloud storage mv "gs://${BUCKET}/${LITESTREAM_PATH}" "gs://${BUCKET}/db/pre-restore-${TS}/"

# 4. Install the restored database with app ownership and permissions
sudo install -o 10001 -g 10001 -m 0640 /root/restore.db /var/lib/splitledger/splitledger.db

# 5. Start SplitLedger and verify health + replication
${COMPOSE} up -d splitledger
curl -sf http://127.0.0.1:8080/api/health && echo ""
```

Once verified, remove the local staging files and the archived GCS replica (live objects under `db/pre-restore-${TS}/` are not expired by the noncurrent lifecycle rule):

```bash
sudo rm -rf "/var/lib/splitledger-pre-restore-${TS}" /root/restore.db
gcloud storage rm -r "gs://${BUCKET}/db/pre-restore-${TS}/"
```

Receipt attachments under `/var/lib/splitledger/attachments/` are unaffected.

### Disaster Recovery (Full VM Rebuild)

Both SQLite (`Litestream` plus daily/weekly/monthly snapshots) and receipt attachments (`systemd` rsync timer) live in the protected GCS bucket (`prevent_destroy = true`, 7-day soft delete):

1. Restore your saved `deploy/splitledger.env` and `deploy/cloudflared.env` locally (from your password manager).
2. Run:
   ```bash
   task deploy PUBLIC_URL=https://ledger.yourdomain.com
   ```
   Terraform recreates the VM (`startup.sh.tftpl` automatically restores `/var/lib/splitledger/attachments/` from GCS and installs both backup timers), builds & pushes the image locally (pass `SKIP_BUILD=true` if the tag is already in Artifact Registry), uploads Compose and env files, starts `splitledger` and `cloudflared`, and verifies health. On startup, `deploy/entrypoint.sh` sees `/data/splitledger.db` is missing and automatically restores it from GCS via Litestream before starting SplitLedger. (If the live Litestream replica is ever unavailable, fall back to the standalone snapshot restore procedure above.)
