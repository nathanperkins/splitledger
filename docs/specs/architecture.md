# Architecture, Security & Platform Spec

## 1. System Stack

| Layer | Technology | Responsibility |
|---|---|---|
| **Backend & Ledger Engine** | Go + `chi/v5` + **Huma v2** | Single static binary hosting the REST API, strict runtime struct validation, and OpenAPI 3.1 schema generation (`api/openapi.json`). |
| **Database & Queries** | Pure-Go SQLite (`modernc.org/sqlite`, WAL mode, foreign keys on) + **`sqlc`** | Compile-time-checked SQL queries with zero CGO/Docker requirements locally; cleanly portable to hosted SQLite or Postgres. |
| **Frontend PWA** | React + TypeScript (strict) + Vite (Vanilla CSS) | Installable mobile & desktop web app with responsive navigation, native camera input (`accept="image/*" capture="environment"`), and Web Push support. |
| **API Type Sharing** | `openapi-typesafe` | Generates `web/src/api/schema.d.ts` directly from Huma's OpenAPI 3.1 spec so Go structs and TypeScript callers share one contract. |
| **Web Platform Standards** | Native `<dialog>`, `color-scheme: dark`, `:user-invalid`, `Temporal.PlainDate` | Accessible top-layer modals with scroll containment, dark-only warm espresso theming, post-interaction validation, and location-agnostic `YYYY-MM-DD` calendar dates (no timezone drift). |
| **AI Extraction** | Google GenAI Go SDK (`google.golang.org/genai`) | Interactions API (`v1beta` default, `store: false`, `thinking_level: "low"`, JSON Schema `response_format`) for receipt scanning and transient PDF statement extraction, with deterministic offline mock mode when `GEMINI_API_KEY` is unset. |

---

## 2. AI Model Configuration

- **Default model:** `gemini-3.5-flash-lite` — Google's low-latency GA multimodal model (served on both `v1` and `v1beta`), built for fast, cost-efficient document and receipt extraction without the high-demand queuing seen on heavier models or rolling preview aliases.
- **API surface:** Gemini **Interactions API** (`client.Interactions.Create`) with `store: false` so receipt photos and statement PDFs are never retained in API logs, `thinking_level: "low"` for fast structured extraction, and `v1beta` default (overridable via `GOOGLE_GENAI_API_VERSION`).
- **Optional override:** `GEMINI_MODEL` environment variable allows overriding the default model (e.g., to `gemini-helium` or a pinned release for regression testing or cost profiling).
- **Offline / fail-open behavior:** When `GEMINI_API_KEY` is unset, receipt/PDF extraction falls back cleanly to deterministic mock output tagged with `parser_mode: "mock"` and a visible user warning. Pre-save expense AI review (`internal/aireview/`, `POST /api/groups/{groupId}/expenses/ai-review`, **5s backend timeout / 5.5s client abort** with an inline **Skip & save now** control) runs automatically on create and edit across financial (`amount_minor`, `paid_by_user_id`, `split_mode`), core (`expense_date`, `payee`, `description`), and metadata (`category`, `tags`, `icon`, `metadata`) fields — enforcing zero retention (`store: false`), never leaking emails/`receipt_uri`/`converted_to_*`, suppressing `already_shown_duplicate_ids` from returned AI duplicates, and failing open silently to the user (HTTP `200` with `status: "unavailable"`, empty arrays, and backend log entry) when unconfigured, rate-limited, busy, over quota, timed out, skipped, or failing.

---

## 3. Attachment Storage (`receipt_uri`)

- Receipt photos are referenced by a scheme-based URI stored in `expenses.receipt_uri`:
  - Local disk storage (currently implemented): `local://<uuid>.<ext>` (confined via Go `os.Root`)
  - Cloud object storage (future): `gs://<bucket>/<object>` or `s3://<bucket>/<object>` (not yet implemented; non-`local://` schemes are currently rejected with `422`)
- A `StorageAdapter` interface resolves each URI scheme behind a single abstraction (`Put`, `Open`, `Delete`).
- **Authenticated delivery:** Attachments are served strictly via `GET /api/attachments/{id}`, which:
  1. Rejects encoded/raw path traversal (`%2f`, `%5c`, `%00`, `..`) and invalid IDs with `400 Bad Request` *before* checking auth to avoid existence/auth leaks.
  2. Verifies the caller is authenticated and a member of the owning group via `expenses.receipt_uri` or `attachments.uri` (for newly scanned receipts not yet attached to an expense), returning `403 Forbidden` otherwise — and checks group membership *before* returning `404` for soft-deleted expenses.
  3. Streams bytes from `LocalStorage` with `Content-Security-Policy: default-src 'none'; sandbox`, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`, `Vary: Cookie`, and `Content-Disposition: attachment` for PDFs/octet-stream (vs. `inline` for images).
- **Never used for bank statements:** Raw CSV/PDF bank or credit card statements never enter `StorageAdapter`. See [statement-import.md](./statement-import.md).

---

## 4. Auth, Authorization & Security Boundaries

- **Google OAuth2:** Standard authorization code flow with a short-lived CSRF `state` cookie.
- **Email allowlist (`ALLOWED_EMAILS`):** Comma-separated list of permitted Google account emails (trimmed, case-insensitive). When non-empty, `GET /api/auth/google/callback` rejects any Google account whose verified email is not listed with `403 Forbidden` before creating a user record or setting a session cookie. In `ENV=production` with Google OAuth configured, startup fails closed unless `ALLOWED_EMAILS` is populated (or `ALLOW_ANY_EMAIL=true` is explicitly set). Malformed or whitespace-only `ALLOWED_EMAILS` values fail fast at startup.
- **Bind address (`BIND_ADDR`):** Optional bind host for the HTTP listener (defaults to empty / all interfaces `:PORT`). Set `BIND_ADDR=127.0.0.1` in production behind a local reverse proxy or `cloudflared` tunnel so the app server is reachable only on loopback.
- **Session cookie:** HMAC-SHA256 signed cookie configured with `HttpOnly`, `SameSite=Lax`, and `Secure` when `ENV=production`.
- **Dev user switcher:** `GET /api/auth/dev-users` and `POST /api/auth/dev-switch` are enabled strictly when `DEV_AUTH=true` AND normalized `ENV` is explicitly `"development"`, `"local"`, or `"test"` (`api.IsDevEnv`). Arbitrary values such as `"staging"`, empty string, or `"production"` fail closed (`403 Forbidden`). Placeholder stub accounts (`is_stub=1`) are also rejected with `403`.
- **Group membership enforcement:** Every group, ledger, expense, refund, settlement, attachment, activity, and export endpoint verifies caller membership in the target group (`403 Forbidden` for non-members).
- **User avatars & upload validation:** Users can pick a custom emoji + allowlisted color preset via `PATCH /api/auth/me`, upload a JPEG/PNG/WebP profile photo up to **2 MiB** (`<= 4096px`, `<= 16 MP`, magic-byte and image-header verified, rate-limited per user) via `POST /api/auth/me/avatar`, or automatically import their Google OAuth `https://` photo strictly when no custom avatar (uploaded photo or emoji) is set. Uploaded photos strip EXIF/GPS/XMP/comment metadata (`sanitizeAvatarImageBytes`: stdlib re-encode for JPEG/PNG, `EXIF`/`XMP ` chunk stripping + `VP8X` flag clearing for WebP), count against `UPLOAD_USER_HOURLY_COUNT`, `UPLOAD_USER_DAILY_BYTES`, and `MAX_ATTACHMENTS_BYTES`, are stored via `StorageAdapter` (opaque cache-busted URL in `avatar_photo_url`), and are served strictly via `GET /api/users/{userId}/avatar` only to the user themselves or users who share a group (`403 Forbidden` otherwise), with `Cache-Control: private, max-age=300`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, and sniffed `Content-Type`. Display precedence is uploaded photo > emoji > Google OAuth photo > initials fallback.
- **Draft ownership enforcement:** Every statement import draft endpoint verifies `draft.owner_user_id == currentUser.id` (`403 Forbidden` for anyone else, including other members of the same group).

### 4.1 HTTP Security, CSRF & Cache Headers
- **Security headers (all responses):** `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, plus `Strict-Transport-Security: max-age=31536000; includeSubDomains` when `ENV=production`.
- **Same-origin CSRF middleware:** Rejects mutating requests (`POST`, `PUT`, `PATCH`, `DELETE`) with `Sec-Fetch-Site: cross-site` or mismatched `Origin` host (`403 Forbidden`). When `MCP_ENABLED=true`, `/mcp`, `/mcp/`, `/oauth/register`, `/oauth/token`, and `/oauth/revoke` bypass cookie CSRF checks (with `/mcp` independently enforcing exact `Origin == PUBLIC_URL`).
- **API cache hygiene:** Sets `Cache-Control: private, no-store` and `Vary: Cookie` on all `/api/*` responses except `/api/health` (overridden to `private, max-age=300` on `200 OK` avatar responses).

### 4.2 Global Admin Role (`ADMIN_EMAILS`) & Maintenance Mode
- **Admin allowlist:** `ADMIN_EMAILS` is parsed/validated fail-fast at startup; in local `DEV_AUTH=true` when unset, `alex@example.com` defaults to admin.
- **Endpoints:** `GET /api/maintenance` (public status/ETA) and `PUT /api/admin/maintenance` (admin-only, live updates preserving `started_at`, `expected_duration_minutes` `1–10080`, computed ETA).
- **Enforcement:** When enabled, middleware blocks non-admin `/api/*` (and `/mcp`) requests with `503 Service Unavailable` + `Retry-After` + maintenance payload while allowing admins and health/auth/maintenance bypass paths.

### 4.3 Daily In-Process Data Reconciliation Worker & Admin Alerts
- Runs in-process (`internal/reconcile/`, thin HTTP adapter in `internal/api/reconciliation.go`, migration `028_reconciliation.sql`) with `5m` initial delay, `24h` interval, `2m` tick timeout, `reconcile.Guard` overlap protection, and graceful shutdown drain.
- Executes **7 read-only integrity checks**: `expense_splits_sum`, `expense_items_sum` (including proportional/negative item invariants), `refunds_integrity`, `category_icons_coverage`, `balances_and_checkpoints` (`OpenCycleNet == LifetimeNet`, `sum(LifetimeNet) == 0`, orphan snapshots/adjustments), `sqlite_foreign_keys` (`PRAGMA foreign_key_check`), and `sqlite_quick_check` (`PRAGMA quick_check(10)`).
- Persists summary state and bounded findings in `reconciliation_state` and `reconciliation_findings` (cap `50` findings/check, `20` logged findings, strictly zero PII in summaries/logs).
- Dispatches deduplicated Web Push alerts to `ADMIN_EMAILS` users strictly on new findings, severity escalation (`warning` → `error`), or resolved-then-recurring findings (outside SQLite write locks).
- **Admin endpoints:** `GET /api/admin/reconciliation` and `POST /api/admin/reconciliation/run` (`1/15s` cooldown rate limit, `409 Conflict` if already running, `30s` timeout).

### 4.4 Rate Limits, Sustained Quotas, Storage Caps & Orphan Attachment GC
- **Sustained quotas** (configurable via env; `0` disables):
  - Gemini (shared across receipt OCR, opt-in PDF statement fallback, and pre-save expense AI review): `GEMINI_USER_HOURLY_LIMIT=30`, `GEMINI_USER_DAILY_LIMIT=100`, `GEMINI_GLOBAL_DAILY_LIMIT=250` (`429` + `Retry-After` on scans/imports; silent fail-open `200 status="unavailable"` on AI review).
  - Uploads (receipts + avatars): `UPLOAD_USER_HOURLY_COUNT=60`, `UPLOAD_USER_DAILY_BYTES=209715200` (`200 MiB`) (`429` + `Retry-After`).
  - Cumulative attachment disk cap: `MAX_ATTACHMENTS_BYTES=1073741824` (`1 GiB`, via `LocalStorage.UsageBytes()`; returns `507 Insufficient Storage`).
  - Uncached FX lookups: `FX_USER_PER_MIN_LIMIT=60`, `FX_GLOBAL_PER_MIN_LIMIT=120` (`429` + `Retry-After`; cache hits, identity lookups, negative-cache hits, and coalesced singleflight waiters are exempt).
- **Short-window per-endpoint rate limiters** (bounded to `4096` keys with stale eviction): receipt scans (`20/min`, max `4` concurrent), AI expense review (`30/min`, max `4` concurrent), imports (`20/min`, max `4` concurrent), avatars (`10/min`), push subscribe (`20/min`), push test (`5/min`), invite create (`20/hr`), invite access (`30/min`), duplicate check (`120/min`), OAuth DCR (`10/hr`), OAuth authorize/token (`60/min`), MCP (`120/min`), manual reconciliation (`1/15s`).
- **Conservative orphan attachment GC (`internal/api/attachment_gc.go`):** Runs every `6h` after `1m` initial delay; removes only flat regular non-symlink files inside `os.Root` strictly older than `24h` (`MinAge`); protects all `expenses.receipt_uri` (including soft-deleted expenses) and `users.avatar_uri`; re-verifies inside `BEGIN IMMEDIATE` to prevent TOCTOU races; prunes stale missing-file `attachments` rows.

### 4.5 Production Operations & Backup Architecture
- See [Deployment Guide (GCP Always Free VM + Cloudflare Tunnel + GCS Backups)](../deployment.md) for full runbooks:
  - **Optional Cloud Logging:** Docker `gcplogs` driver (`mode: non-blocking`, `max-buffer-size: 4m`, bounded local dual-logging cache `10m x 3` compressed so `task deploy:logs` still works) + Terraform `enable_cloud_logging` (default `true`) granting `roles/logging.logWriter`.
  - **Tiered GFS SQLite snapshots:** Daily `03:15 UTC` sandboxed `systemd` timer (`UID/GID 10001`, `flock`) running online `.backup` + `PRAGMA integrity_check` + `gzip -9`, uploading to `snapshots/daily/` and promoting Sundays to `snapshots/weekly/` and 1st-of-month to `snapshots/monthly/` with GCS retention of **30d / 90d / 365d**, 7-day soft delete, and versioning (alongside continuous Litestream replication and 15-minute attachment rsync).
  - **Container hardening & graceful shutdown:** `read_only: true`, `cap_drop: ALL`, `no-new-privileges`, UID `10001`, `/tmp` tmpfs (`64m`), `10s` HTTP drain, background worker shutdown, and pending push debounce flush.

---

## 5. PWA Capabilities & Platform Tradeoffs

SplitLedger ships as a single installable PWA rather than separate App Store / Play Store binaries to keep development and maintenance fast and avoid store review friction and annual developer fees.

### What works well on iOS, Android, and Desktop
- Full-screen Home Screen app icon, responsive layouts, and dark-only theming.
- Native camera capture for receipts (`accept="image/*" capture="environment"`).
- Venmo mobile deep links (`venmo://paycharge?...`) and desktop web fallback.
- Web Push notifications on desktop, Android, and installed iOS Home Screen PWAs (iOS 16.4+).

### Platform limitations to keep in mind
- **iOS manual installation:** Safari does not show an automatic install banner; iPhone users install once via *Share → Add to Home Screen*. Web Push works **only** after installation (not inside a regular Safari tab).
- **No iOS Web Share Target:** On iPhone, you cannot share a receipt photo or PDF directly from the OS Share sheet into a PWA; users tap inside SplitLedger to upload or snap a photo.
- **No iOS Background Sync or home-screen widgets:** Queued offline actions sync on the next foreground open rather than silently in the background.
- **Storage eviction on unused iOS PWAs:** Infrequently opened PWAs may have browser cache evicted, which does not affect server-side ledger data since SQLite is the source of truth.
- **No auto-return from Venmo:** Paying in Venmo switches apps; the user returns to SplitLedger and taps **Mark as Settled** (same limitation as native apps without private Venmo APIs).

---

## 6. Client-Side Routes, Service Worker Caching, Live Refresh & Offline Support

The Go server (`mountSPA`) serves `web/dist/index.html` for unmatched non-`/api/*` `GET`/`HEAD` paths that do not match a static asset, explicitly excluding `/mcp`, `/mcp/*`, `/oauth`, `/oauth/*`, and `/.well-known/oauth-*` (which always fail closed with `404` when disabled or unknown). To prevent stale PWA shells, `index.html` (direct and SPA fallback) and `sw.js` are served with `Cache-Control: no-cache`.

### Service Worker (`web/public/sw.js`)
- **Static app-shell cache (`SHELL_CACHE = 'splitledger-shell-v1'`):** On `install`, precaches the core shell (`/`, `/manifest.webmanifest`, `/icon.svg`, `/icon-192.png`, `/icon-512.png`, `/icon-512-maskable.png`, `/apple-touch-icon.png`, `/badge-96.png`). On `activate`, deletes any stale Cache Storage keys `!== SHELL_CACHE`.
- **Fetch strategy:**
  - `mode === 'navigate'` and precached static shell URLs use **network-first** (updating `SHELL_CACHE` on `200 OK` basic responses and falling back to cached `/` or a `503` offline message when unreachable). Non-navigate `cache: 'no-store'` requests for static shell URLs bypass `SHELL_CACHE` so app-version checks never fall back to cached HTML.
  - Immutable Vite `/assets/*` bundles use **cache-first** (caching only `response.ok && response.type === 'basic'` non-`text/html` responses).
  - `/api/*`, `/oauth/*`, `/mcp*`, `/share-receipt*`, `/.well-known/*`, and all non-`GET` requests bypass Cache Storage completely so API, auth, and MCP responses are never cached by the service worker.
- **App-version updates (`useAppUpdate`):** `SKIP_WAITING` messages run inside `event.waitUntil(self.skipWaiting())`. The `"App update available"` (`Reload`) pill appears only when the server serves a newer frontend entry bundle (or when the live build check cannot confirm a match); when a waiting worker is present while the loaded page already matches `/`, it activates silently without prompting.
- **Build metadata (`internal/buildinfo`, `web/src/lib/buildInfo.ts`):** Builds embed the short Git commit SHA (plus optional release version tag) via `APP_COMMIT`/`APP_VERSION` Docker build args or local git/VCS fallback. The backend exposes optional `version` and `commit` fields on `GET /api/health` and logs `build=<label>` on startup; the frontend displays the matching label in the `AppMenu` footer (available offline).
- **Push & Share Target:** Handles `push` events (displaying notifications and relaying `splitledger:push-refresh` `postMessage` notifications to open same-origin clients) and intercepts `POST /share-receipt` for Android PWA Web Share Target handoff via IndexedDB (`splitledger-share-intake`, 15-minute TTL).

### Live Refresh (`GET /api/groups/{groupId}/events`)
- **Server hub (`internal/api/live_refresh.go`):** `GroupEventHub` maintains monotonic per-group revision counters and a unique process boot `epoch`, fanning out coalesced updates after committed group mutations. `GET /api/groups/{groupId}/events` verifies group membership and streams `ready` (`{ group_id, revision, epoch }`), catch-up `update` events when `Last-Event-ID`/`?since=` or `?epoch=` differs, live `update` events, and `25s` `: ping` keepalives.
- **Client coordination (`web/src/lib/liveRefresh.ts`):** Opens `EventSource` only while authenticated, online, tab-visible, not maintenance-blocked, and not viewing an offline snapshot; reconnects with exponential backoff (`1s`–`30s` with ±20% jitter), throttles focus/visibility/push-relay revalidation (`2.5s`), skips speculative focus/visibility revalidation while a dialog or inline edit is open (so only actual server/SSE/push updates raise the deferred `"Ledger updated"` / `Refresh` pill), suppresses local-mutation echoes (`2s`), and defers UI refreshes while dialogs or inline edits are open.

### Offline Read-Only Snapshot, Expense Queue, Local Drafts & `Idempotency-Key`
- **Read-only ledger snapshot (`web/src/lib/offlineCache.ts`):** Saves the active user, group, and open-cycle ledger (plus up to 100 settled items, with `email` fields stripped) in `localStorage` (`splitledger:offline_snapshot_v1`) so installed PWAs remain readable offline.
- **Offline expense queue (`web/src/lib/offlineQueue.ts`):** Persists up to `50` pending expense creations per user in `localStorage` (`splitledger:offline_queue_v1:<userId>`, receipt photos excluded as online-only), auto-syncing FIFO upon reconnect.
- **Local drafts (`web/src/lib/localDrafts.ts`):** Persists up to `50` explicit drafts per user in `localStorage` (`splitledger:local_drafts_v1:<userId>`, with `email` fields and receipt URIs stripped) for settlements, refunds, expense edits, expense deletes, and optional new expenses (both offline and online). Unlike the auto-sync expense queue, local drafts stay in the ledger **Drafts** tray until the user clicks **Review & Post** while online to verify against live balances / live `ExpenseDetailDTO` before posting.
- **Offline expense detail LRU cache (`web/src/lib/offlineExpenseCache.ts`):** Caches up to `30` recently viewed `ExpenseDetailDTO` records per user in `localStorage` (`splitledger:offline_expense_cache_v1:<userId>`, with `email` fields stripped, cleared on sign-out/user switch) and synthesizes a cached-summary fallback from `OfflineSnapshot` for unvisited open-cycle (or cached settled) expenses so any cached expense can be opened offline for drafting a refund, edit, or delete.
- **Server idempotency (`035_idempotency_keys.sql`, `internal/api/expenses.go`):** `POST /api/groups/{groupId}/expenses` accepts an `Idempotency-Key` header (`1–128` chars matching `[A-Za-z0-9._:-]`) scoped to `(user_id, group_id, scope='create_expense', key)` with a 30-day opportunistic pruning TTL, replaying the created `ExpenseDetailDTO` (`200 OK`) on retries instead of creating duplicates.

React manages navigation via the History API (`pushState` / `replaceState` / `popstate`) with root-relative asset paths.

| Route | View | History & Normalization Behavior |
|---|---|---|
| `/` | Root entry | Redirects via `replaceState` to the caller's first authorized group (`/groups/:groupId/ledger`) once signed in, or remains at `/` when the caller has no groups or signs out. |
| `/invite/:token` | Group invite acceptance | Preserved across OAuth redirect via `sessionStorage`; joining replaces the URL with `/groups/:groupId/ledger`. |
| `/groups/:groupId` | Group root | Normalized via `replaceState` to `/groups/:groupId/ledger`. |
| `/groups/:groupId/ledger` | Group Ledger feed | Accepts optional `?view=chronological`. Unauthorized group IDs redirect via `replaceState` to the caller's first authorized group without firing group API requests. |
| `/groups/:groupId/spending` | Rolling, Monthly & Period Net Spending, Trends & Export | Defaults to **Rolling 30 days** ending today (canonical URL `/groups/:groupId/spending`). Accepts optional `?period=` (`rolling`/`month`/`quarter`/`year`/`all_time`), `?days=30|90|365` & `?to=YYYY-MM-DD` (when `rolling`), `?month=YYYY-MM` (validated `01`–`12`; links omitting `period=` with `month`/`quarter`/`year` infer that calendar period), repeated `?category=`, repeated `?tag=`, `?untagged=true` (combinable with `?tag=` via OR union), `?involved_only=true`, and `?shared_only=true` (orthogonal across `group` and `my_share` scopes). Legacy `?view=tags` URLs redirect via `replaceState` to `?period=all_time` while preserving `tags`, `untagged`, `scope`, and `shared_only`. Stepping periods updates query params via `replaceState` so a single Back leaves Spending. |
| `/groups/:groupId/recurring` | Recurring Bills tab | Top-level list of active and stopped recurring bills with `+ New Recurring Bill`. |
| `/groups/:groupId/recurring/:ruleId` | Recurring Bill Detail & History | Direct route for viewing, confirming/skipping, editing, stopping, and linking/unlinking expenses on a recurring bill. |
| `/groups/:groupId/activity` | Activity & Audit Log | Pushed on tab navigation; reloadable and directly linkable. |
| `/groups/:groupId/import` | Private Statement Import | Pushed on tab navigation; reloadable and directly linkable. |
| `/groups/:groupId/settings` | Group Settings | General settings (including primary currency), Categories & default emoji icons, Default Split, and Members & Invite (including placeholder member merge). |
| `/groups/:groupId/expenses/:expenseId` | Expense Item Detail & History | Pushed when opening an item. Back returns via `history.back()` when entered in-app, or navigates to `/groups/:groupId/ledger` when opened directly as a deep link. |
| `/groups/:groupId/settlements/:checkpointId` | Settlement Checkpoint Detail | Direct route for a historical settlement checkpoint. |
| `/?group=:groupId` / `/?group=:groupId&expense=:expenseId` | Legacy & Web Push deep links | Accepted for backward compatibility and upgraded via `replaceState` to `/groups/:groupId/ledger` or `/groups/:groupId/expenses/:expenseId`. |

### History API & Auth Preservation

- Each app-managed history entry stores `{ appNav: true, depth, backTo?, backCheckpointId?, backRuleId?, backExpenseId? }` in `history.state` (seeded at `depth: 0` on initial load) so in-app Back navigation returns to the exact originating view (e.g., Settlement Details or Recurring Detail) and never exits the app on direct deep links.
- Navigating via `popstate` never calls `pushState`, closes transient dialogs, updates `document.title` to match the active view and group, and resets view state cleanly whenever the group changes.
- Before Google OAuth redirects, any non-root target route is saved in `sessionStorage` (`splitledger.pending_route`, with backward-compatible reads of `splitledger.pending_invite`) and restored via `replaceState` on return to `/`. Logging out clears pending route storage and replaces the URL with `/` so private IDs do not linger in the address bar.

