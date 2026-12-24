# Architecture, Security & Platform Spec

## 1. System Stack

| Layer | Technology | Responsibility |
|---|---|---|
| **Backend & Ledger Engine** | Go + `chi/v5` + **Huma v2** | Single static binary hosting the REST API, strict runtime struct validation, and OpenAPI 3.1 schema generation (`api/openapi.json`). |
| **Database & Queries** | Pure-Go SQLite (`modernc.org/sqlite`, WAL mode, foreign keys on) + **`sqlc`** | Compile-time-checked SQL queries with zero CGO/Docker requirements locally; cleanly portable to hosted SQLite or Postgres. |
| **Frontend PWA** | React + TypeScript (strict) + Vite (Vanilla CSS) | Installable mobile & desktop web app with responsive navigation, native camera input (`accept="image/*" capture="environment"`), and Web Push support. |
| **API Type Sharing** | `openapi-typescript` | Generates `web/src/api/schema.d.ts` directly from Huma's OpenAPI 3.1 spec so Go structs and TypeScript callers share one contract. |
| **Web Platform Standards** | Native `<dialog>`, `light-dark()`, `:user-invalid`, `Temporal.PlainDate` | Accessible top-layer modals with scroll containment, OS-aware light/dark theming, post-interaction validation, and location-agnostic `YYYY-MM-DD` calendar dates (no timezone drift). |
| **AI Extraction** | Google GenAI Go SDK (`google.golang.org/genai`) | Typed JSON `ResponseSchema` outputs for receipt scanning and opt-in PDF statement extraction, with deterministic offline mock mode when `GEMINI_API_KEY` is unset. |

---

## 2. AI Model Configuration

- **Default model:** `gemini-flash-latest` — Google's official rolling alias that tracks the latest stable Gemini Flash model (automatically picking up newer Flash releases as they become GA, with advance notice before alias updates).
- **Optional pinning:** `GEMINI_MODEL` environment variable allows overriding the alias to a pinned version (e.g., for regression testing or cost profiling).
- **Offline fallback:** When `GEMINI_API_KEY` is unset, extraction falls back cleanly to deterministic mock output tagged with `parser_mode: "mock"` and a visible user warning.

---

## 3. Attachment Storage (`receipt_uri`)

- Receipt photos are referenced by a scheme-based URI stored in `expenses.receipt_uri`:
  - Local disk development: `local://<uuid>.<ext>`
  - Cloud object storage (future): `gs://<bucket>/<object>` or `s3://<bucket>/<object>`
- A `StorageAdapter` interface resolves each URI scheme behind a single abstraction (`Put`, `Open`, `Delete`).
- **Authenticated delivery:** Attachments are served strictly via `GET /api/attachments/{id}`, which:
  1. Verifies the caller is authenticated and a member of the owning expense's group (`403 Forbidden` otherwise).
  2. Rejects any invalid ID or path traversal attempt (`400`/`404`).
  3. Streams bytes from the adapter (or issues a short-lived signed URL for cloud schemes).
- **Never used for bank statements:** Raw CSV/PDF bank or credit card statements never enter `StorageAdapter`. See [statement-import.md](./statement-import.md).

---

## 4. Auth, Authorization & Security Boundaries

- **Google OAuth2:** Standard authorization code flow with a short-lived CSRF `state` cookie.
- **Email allowlist (`ALLOWED_EMAILS`):** Comma-separated list of permitted Google account emails (trimmed, case-insensitive). When non-empty, `GET /api/auth/google/callback` rejects any Google account whose verified email is not listed with `403 Forbidden` before creating a user record or setting a session cookie. In `ENV=production` with Google OAuth configured, startup fails closed unless `ALLOWED_EMAILS` is populated (or `ALLOW_ANY_EMAIL=true` is explicitly set). Malformed or whitespace-only `ALLOWED_EMAILS` values fail fast at startup.
- **Bind address (`BIND_ADDR`):** Optional bind host for the HTTP listener (defaults to empty / all interfaces `:PORT`). Set `BIND_ADDR=127.0.0.1` in production behind a local reverse proxy or `cloudflared` tunnel so the app server is reachable only on loopback.
- **Session cookie:** HMAC-SHA256 signed cookie configured with `HttpOnly`, `SameSite=Lax`, and `Secure` when `ENV=production`.
- **Dev user switcher:** `POST /api/auth/dev-switch` is enabled strictly when `DEV_AUTH=true` and `ENV != "production"`; production returns `403 Forbidden`.
- **Group membership enforcement:** Every group, ledger, expense, refund, settlement, attachment, activity, and export endpoint verifies caller membership in the target group (`403 Forbidden` for non-members).
- **User avatars & upload validation:** Users can pick a custom emoji + allowlisted color preset via `PATCH /api/auth/me`, upload a JPEG/PNG/WebP profile photo up to **2 MiB** (`<= 4096px`, `<= 16 MP`, magic-byte and image-header verified, rate-limited per user) via `POST /api/auth/me/avatar`, or automatically import their Google OAuth `https://` photo strictly when no custom avatar (uploaded photo or emoji) is set. Uploaded photos are stored via `StorageAdapter` (opaque cache-busted URL in `avatar_photo_url`) and served strictly via `GET /api/users/{userId}/avatar` only to the user themselves or users who share a group (`403 Forbidden` otherwise), with `Cache-Control: private, max-age=300`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, and sniffed `Content-Type`. Display precedence is uploaded photo > emoji > Google OAuth photo > initials fallback.
- **Draft ownership enforcement:** Every statement import draft endpoint verifies `draft.owner_user_id == currentUser.id` (`403 Forbidden` for anyone else, including other members of the same group).
- **Production deployment:** See [Deployment Guide (GCP Always Free VM + Cloudflare Tunnel + GCS Backups)](../deployment.md).

---

## 5. PWA Capabilities & Platform Tradeoffs

SplitLedger ships as a single installable PWA rather than separate App Store / Play Store binaries to keep development and maintenance fast and avoid store review friction and annual developer fees.

### What works well on iOS, Android, and Desktop
- Full-screen Home Screen app icon, responsive layouts, and OS-aware light/dark theming.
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

## 6. Client-Side Routes

The Go server serves `web/dist/index.html` for all non-`/api/*` `GET`/`HEAD` paths that do not match a static asset, and the React app manages navigation via the browser History API (`pushState` / `replaceState` / `popstate`) with root-relative asset paths.

| Route | View | History & Normalization Behavior |
|---|---|---|
| `/` | Root entry | Redirects via `replaceState` to the caller's first authorized group (`/groups/:groupId/ledger`) once signed in, or remains at `/` when the caller has no groups or signs out. |
| `/invite/:token` | Group invite acceptance | Preserved across OAuth redirect via `sessionStorage`; joining replaces the URL with `/groups/:groupId/ledger`. |
| `/groups/:groupId` | Group root | Normalized via `replaceState` to `/groups/:groupId/ledger`. |
| `/groups/:groupId/ledger` | Group Ledger feed | Pushed on group or tab navigation; unauthorized group IDs redirect via `replaceState` to the caller's first authorized group without firing group API requests. |
| `/groups/:groupId/spending` | Monthly Net Spending & Export | Accepts optional `?month=YYYY-MM` (strictly validated, month `01`–`12`). Stepping months updates `?month=` via `replaceState` so a single Back leaves Spending. |
| `/groups/:groupId/activity` | Activity & Audit Log | Pushed on tab navigation; reloadable and directly linkable. |
| `/groups/:groupId/import` | Private Statement Import | Pushed on tab navigation; reloadable and directly linkable. |
| `/groups/:groupId/settings` | Group Settings | Group-level settings tab (general settings, default split, members & invites, active recurring bills). |
| `/groups/:groupId/expenses/:expenseId` | Expense Item Detail & History | Pushed when opening an item. Back returns via `history.back()` when entered in-app, or navigates to `/groups/:groupId/ledger` when opened directly as a deep link. |
| `/groups/:groupId/settlements/:checkpointId` | Settlement Checkpoint Detail | Direct route for a historical settlement checkpoint. |
| `/?group=:groupId` / `/?group=:groupId&expense=:expenseId` | Legacy & Web Push deep links | Accepted for backward compatibility and upgraded via `replaceState` to `/groups/:groupId/ledger` or `/groups/:groupId/expenses/:expenseId`. |

### History API & Auth Preservation

- Each app-managed history entry stores `{ appNav: true, depth }` in `history.state` (seeded at `depth: 0` on initial load) so in-app Back navigation never exits the app on direct deep links.
- Navigating via `popstate` never calls `pushState`, closes transient dialogs, updates `document.title` to match the active view and group, and resets view state cleanly whenever the group changes.
- Before Google OAuth redirects, any non-root target route is saved in `sessionStorage` (`splitledger.pending_route`, with backward-compatible reads of `splitledger.pending_invite`) and restored via `replaceState` on return to `/`. Logging out clears pending route storage and replaces the URL with `/` so private IDs do not linger in the address bar.

