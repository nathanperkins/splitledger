# Remote MCP Server & Gemini Connected Apps Integration

> Tracking issue: [#173](https://github.com/nathanperkins/splitledger/issues/173)

This specification defines SplitLedger's **remote, stateless Streamable HTTP Model Context Protocol (MCP) server** (`/mcp`) and its **OAuth 2.1 authorization server** (`/oauth/*`, `/.well-known/*`), enabling household users to connect SplitLedger directly to the **Gemini web/mobile app and agent/task mode** via [Custom Connected Apps](https://support.google.com/gemini/answer/17209137?hl=en) (and local MCP tools such as MCP Inspector in non-production environments).

---

## 1. Goals, Audience & Non-Goals

### Goals
- **Zero extra infrastructure:** Run `/mcp` and OAuth 2.1 directly inside SplitLedger's single Go binary behind the existing GCP Always Free `e2-micro` + SQLite + Cloudflare Tunnel setup (\$0/month additional cost; no extra sidecar or Cloud Run service).
- **Zero extra Gemini API spend:** Tool calls run under each caller's own Gemini account quota rather than SplitLedger's `GEMINI_API_KEY`.
- **Same invariants & trust boundary:** Reuse SplitLedger's existing `*server` handler logic, SQLite transactions, exact integer minor-unit math, group membership checks, `ALLOWED_EMAILS` allowlist, maintenance-mode enforcement, and `activity_logs` audit trail.
- **Household-first onboarding:** One-time link flow (`gemini.google.com → Connectors → + Custom → https://<domain>/mcp`) using RFC 7591 Dynamic Client Registration (DCR) so household members do not configure client IDs or secrets manually.

### Non-Goals (v1)
- Public Google Connected Console catalog submission, privacy policy hosting, or app review (household / `ALLOWED_EMAILS` only).
- Third-party hosted MCP clients in production (production DCR allowlists Google redirect URIs only; expanding the allowlist for other clients such as Claude or ChatGPT is deferred until requested).
- Android `AppFunctions` (SplitLedger is a cross-platform PWA, not a native Android binary).
- Exposing private statement import drafts, receipt image binaries, avatars, push subscriptions, group invites, or admin/maintenance endpoints via MCP.
- Per-group consent checkboxes on the OAuth screen (tokens cover all groups the caller belongs to, enforced live on every call).
- Sandboxed iframe UI widgets (`meta.ui.resourceUri`) — **shipped:** **6** static, self-contained `ui://` cards live in `internal/api/mcp_ui_cards.go` (`balance-summary.html`, `expense-confirmation.html`, `monthly-spending.html`, `search-expenses.html`, `recurring-bills.html`, `duplicate-check.html`).
- In-app "Connected AI Apps" management UI — **shipped:** `web/src/components/groups/ConnectedAppsDialog.tsx` and `/api/auth/session` fields (`mcp_enabled`, `mcp_url`).

---

## 2. Configuration & Feature Gate

MCP and OAuth 2.1 endpoints are **opt-in and fail-closed**:

| Environment Variable | Default | Purpose |
|---|---|---|
| `MCP_ENABLED` | `false` | Enables `/.well-known/oauth-*`, `/oauth/*`, `/mcp`, and `/api/auth/oauth-apps*`. When `false`, those paths **must return `404 Not Found`** (never falling through to `mountSPA` `web/dist/index.html`). |
| `PUBLIC_URL` | *(empty)* | Canonical public origin for OAuth metadata `issuer`, RFC 9728 `resource`, and PWA deep links (e.g. `https://ledger.example.com`, no trailing slash). **Required** when `MCP_ENABLED=true`. |
| `MCP_HISTORY_DAYS` | `100` | Rolling day floor for detailed item visibility on `/mcp` (see [Section 7.6](#76-data-visibility-window)). Must be a positive integer. |
| `MCP_ICON_URL` | *(fallback `<PUBLIC_URL>/icon-512.png`)* | Optional HTTPS branding icon URL exposed as `logo_uri` on both well-known OAuth metadata endpoints and in MCP `Implementation.Icons` (alongside `/icon-512.png`, `/icon-192.png`, `/logo.svg`). Must be valid `https://` with no whitespace/control chars, no userinfo, and no fragment. |
| `DEV_AUTH` | `false` | Unchanged; strictly forbidden in `ENV=production`. Never bypasses OAuth Bearer auth on `/mcp`. |

### Startup Validation
When `MCP_ENABLED=true`:
1. `PUBLIC_URL` must be a valid URL with no path, query, or fragment (trimmed of any trailing `/`).
2. When `ENV=production`, `PUBLIC_URL` must use `https://` and Google OAuth (`GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL`) must be configured (respecting `ALLOWED_EMAILS` fail-closed rules in [architecture.md](./architecture.md)).
3. When `ENV != "production"`, `http://localhost:<port>` / `http://127.0.0.1:<port>` is permitted for local MCP Inspector testing.
4. `MCP_HISTORY_DAYS` (when set) must parse as a positive integer (`>= 1`).
5. `MCP_ICON_URL` (when set) must be a valid `https://` URL with no whitespace/control chars, no userinfo, and no fragment.
6. Any invalid configuration fails fast at server startup with an explicit error message.

### SPA Fallback Guard
Because `mountSPA` serves `web/dist/index.html` with `200 OK` for unmatched `GET`/`HEAD` paths outside `/api/*`, it explicitly returns `404 Not Found` for `/.well-known/oauth-*`, `/oauth/*`, and `/mcp` when `MCP_ENABLED=false` (and for unknown subpaths like `/.well-known/oauth-protected-resource/<other>` even when enabled).

---

## 3. Transport, Middleware & Protocol

- **Endpoint:** `POST /mcp` (and standard SDK handling for protocol negotiation; `GET /mcp` and `DELETE /mcp` return `405 Method Not Allowed` in stateless mode) on the main SplitLedger HTTP server.
- **SDK:** Official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk/mcp`).
- **Mode:** `StreamableHTTPOptions{Stateless: true}` so the server speaks the stateless `2026-07-28` MCP Streamable HTTP spec while remaining backward-compatible with `2025-11-25` clients.
- **Authentication:** Requires `Authorization: Bearer <access_token>`. Unauthenticated or invalid/expired tokens return `401 Unauthorized` with:
  ```http
  WWW-Authenticate: Bearer realm="splitledger", resource_metadata="<PUBLIC_URL>/.well-known/oauth-protected-resource"
  ```
- **No cookie auth on `/mcp`:** Global `AuthMiddleware` (`internal/auth/context.go`) attaches cookie users to `r.Context()` for browser routes. The `/mcp` middleware **must ignore and clear any pre-attached cookie user** and authenticate strictly via `Authorization: Bearer <token>`, eliminating cross-site cookie CSRF against MCP.
- **CSRF middleware scoping:** `csrfOriginMiddlewareWithOptions(deps.MCPEnabled)` (`internal/api/router.go`) scopes cookie CSRF origin checks to cookie-authenticated `/api/*` routes and `POST /oauth/authorize/decision`, while applying explicit per-endpoint rules to:
  - **`/mcp`:** Allow non-browser requests with no `Origin` header; reject requests with an `Origin` header whose exact scheme, host, and port do not match `PUBLIC_URL` (`403 Forbidden`).
  - **`/oauth/register`, `/oauth/token`, `/oauth/revoke`:** Accept non-browser and browser-based OAuth client requests (e.g., MCP Inspector on `http://localhost:6274` calling `http://localhost:8080` in non-production) without cookie CSRF checks; enforce CORS headers strictly for allowlisted origins in non-prod only (no wildcard `Access-Control-Allow-Origin: *` with credentials).
- **Maintenance mode:** `/mcp` must respect SplitLedger's maintenance mode (returning `503 Service Unavailable` when maintenance mode is active, rather than being bypassed by `isMaintenanceBypassRequest`'s non-`/api/` check in `internal/api/maintenance.go`).
- **Response cache scope:** `ServerOptions.SetCacheable` configures `cacheScope: "private"` and `ttlMs: 0` on `initialize` and `tools/list` (and list responses) so per-user scope-filtered tool surfaces are never cached publicly across callers (overriding `go-sdk`'s `"public"` default).

---

## 4. OAuth 2.1 Authorization Server

SplitLedger acts as an **OAuth 2.1 Authorization Server** using **Google OAuth2 (`internal/auth/oauth.go`)** strictly as the upstream identity provider — Google access tokens and `splitledger_session` cookies are never exposed to MCP clients.

References: [Connected Apps Platform OAuth 2.1 Guide](https://developers.google.com/connected-apps/mcp/oauth), RFC 9728, RFC 8414, RFC 8707, RFC 7591, RFC 7636, RFC 7009.

### 4.1 Discovery Metadata Endpoints (public, HTTP 200 JSON)

1. **`GET /.well-known/oauth-protected-resource/mcp`** (RFC 9728 §3.3 path-scoped) and convenience root alias **`GET /.well-known/oauth-protected-resource`**:
   ```json
   {
     "resource": "<PUBLIC_URL>/mcp",
     "authorization_servers": ["<PUBLIC_URL>"],
     "scopes_supported": ["ledger:read", "ledger:write"],
     "bearer_methods_supported": ["header"],
     "logo_uri": "<MCP_ICON_URL or PUBLIC_URL/icon-512.png>"
   }
   ```
   Unknown `/.well-known/oauth-protected-resource/<other>` paths return `404 Not Found`.

2. **`GET /.well-known/oauth-authorization-server`**:
   ```json
   {
     "issuer": "<PUBLIC_URL>",
     "authorization_endpoint": "<PUBLIC_URL>/oauth/authorize",
     "token_endpoint": "<PUBLIC_URL>/oauth/token",
     "registration_endpoint": "<PUBLIC_URL>/oauth/register",
     "revocation_endpoint": "<PUBLIC_URL>/oauth/revoke",
     "response_types_supported": ["code"],
     "grant_types_supported": ["authorization_code", "refresh_token"],
     "code_challenge_methods_supported": ["S256"],
     "token_endpoint_auth_methods_supported": ["none", "client_secret_post", "client_secret_basic"],
     "scopes_supported": ["ledger:read", "ledger:write"],
     "authorization_response_iss_parameter_supported": true,
     "logo_uri": "<MCP_ICON_URL or PUBLIC_URL/icon-512.png>"
   }
   ```

Both endpoints return `Cache-Control: public, max-age=300` and HTTP `200 OK` without requiring authentication.

### 4.2 Dynamic Client Registration (`POST /oauth/register`, RFC 7591)

- Accepts JSON registration requests containing `client_name`, `redirect_uris`, optional `grant_types`, `response_types`, `scope`, and `token_endpoint_auth_method`.
- **Auth method defaults & validation:**
  - Supported values: `"none"` (public PKCE client), `"client_secret_post"`, and `"client_secret_basic"`.
  - When omitted, defaults to `"client_secret_basic"` per RFC 7591 §2.
  - Any unsupported value returns `400 Bad Request` (`invalid_client_metadata`).
  - Confidential clients receive a generated opaque `client_secret` (returned once; only its SHA-256 hash is stored).
- **Strict Redirect URI Allowlist:** Every URI in `redirect_uris` must pass strict parsing and match one of:
  - Production & all environments (exact host, HTTPS scheme, default port 443 only, non-empty path segment after prefix):
    - `https://oauth-redirect.googleusercontent.com/r/<non-empty>`
    - `https://oauth-redirect.googleusercontent.com/a/<non-empty>`
    - `https://oauth-redirect-sandbox.googleusercontent.com/r/<non-empty>`
    - `https://oauth-redirect-sandbox.googleusercontent.com/a/<non-empty>`
    - `https://oauth-redirect-test.googleusercontent.com/r/<non-empty>`
    - `https://oauth-redirect-test.googleusercontent.com/a/<non-empty>`
  - Production & all environments (exact URI match, HTTPS scheme, no explicit port):
    - `https://antigravity.google/oauth-callback` (Antigravity App, CLI, and IDE)
    - `https://antigravity.google.com/oauth/callback` (Antigravity Remote Agents)
  - Non-production only (`ENV != "production"`):
    - `http://localhost:<port>/<path>` or `http://127.0.0.1:<port>/<path>` (exact host check — rejecting lookalikes like `localhost.evil.com`).
  - Reject any URI containing userinfo, fragments (`#`), query strings (`?`), backslashes (`\`), raw or percent-encoded traversal (`..`, `%2e`, `%2f`), or wildcards with `400 Bad Request` (`invalid_redirect_uri`).
- Caps `client_name` length (120 chars), escapes it on the consent screen, and stores an opaque `client_id` in `oauth_clients`.
- Enforces strict per-IP rate limiting (Section 8).

### 4.3 Authorization & Consent Flow (`GET /oauth/authorize`, `POST /oauth/authorize/decision`)

1. Validates:
   - `client_id` exists and `redirect_uri` matches one of that client's registered allowlisted URIs exactly.
   - `response_type=code`.
   - `code_challenge_method=S256` and non-empty `code_challenge`.
   - Optional `resource` (RFC 8707): if present, must equal `<PUBLIC_URL>/mcp`; otherwise reject with `invalid_target`.
   - Optional `scope`: space-delimited subset of `ledger:read`, `ledger:write`; defaults to `ledger:read ledger:write`.
   - Rejects invalid `client_id`, `redirect_uri`, PKCE, or `resource` with a **local `400` HTML error page** — **never** redirects to an unverified URI.
2. **Unauthenticated login redirect (no open-redirect `return_to`):**
   - If the browser lacks a valid `splitledger_session` cookie (authenticated non-stub user), persists the validated authorization request in a short-lived server-side pending record (10-minute TTL, opaque random `pending_auth_id`) and sets a signed `HttpOnly`, `SameSite=Lax`, `Secure` (in prod) cookie scoped to `/api/auth/google/callback` + `/oauth/authorize`, then redirects to `/api/auth/google/login`.
   - **Never** accept an arbitrary `return_to` URL in query parameters. On successful Google OAuth callback (after `ALLOWED_EMAILS` validation), if a valid pending-auth cookie is present, clear it and redirect strictly to `/oauth/authorize?pending=<pending_auth_id>`.
3. Renders a clean, self-contained HTML **consent page** (strict CSP, `X-Frame-Options: DENY`, `Cache-Control: no-store`):
   - Displays the escaped `client_name`, signed-in user email, and redirect host.
   - Includes a per-request **CSRF token** bound to a double-submit `HttpOnly` cookie, `user_id`, and `pending_auth_id` (since `SessionManager` cookies are stateless `{uid, exp}`).
   - Shows scope checkboxes:
     - **`ledger:read`** — View groups, balances, expenses, spending summaries, recurring bills, and Venmo links *(required, always checked)*.
     - **`ledger:write`** — Create/edit/soft-delete/restore expenses, add refunds, confirm recurring bills, and record settlements *(checked by default; user may uncheck for read-only access)*.
   - Includes clear **Allow** and **Cancel** buttons and notes that data returned to the connected AI app leaves SplitLedger and may be stored in that AI app's history.
   - **CSP `form-action`:** Restricted to `'self'` only (`oauthConsentCSP()`) — no external redirect origins are needed because `POST /oauth/authorize/decision` returns a `200 OK` HTML redirect page instead of an HTTP `302`.
4. On **Cancel**: consumes the pending record and returns `200 OK` HTML (`oauthRedirectTemplate`) navigating via `<meta http-equiv="refresh" content="0;url=...">` (plus a **Continue** button) to `redirect_uri` with `error=access_denied`, original `state`, and `iss=<PUBLIC_URL>` (RFC 9207).
5. On **Allow**:
   - Verifies CSRF token, `user_id` match, and non-expired `pending_auth_id`, then atomically consumes the pending record.
   - Generates a cryptographically random authorization code (32 bytes, base64url), stores only its **SHA-256 hash** with `code_challenge`, granted scopes, `user_id`, `client_id`, `redirect_uri`, `resource`, and **5-minute expiry** in `oauth_auth_codes`.
   - Returns `200 OK` HTML (`oauthRedirectTemplate`) navigating via `<meta http-equiv="refresh" content="0;url=...">` (plus a **Continue** button) to `redirect_uri?code=<code>&state=<state>&iss=<PUBLIC_URL>` (RFC 9207).

### 4.4 Token Exchange & Refresh (`POST /oauth/token`)

Accepts `application/x-www-form-urlencoded` and always responds with `Cache-Control: no-store` and `Pragma: no-cache`:

- **Client authentication (both grants):**
  - Enforces the client's registered `token_endpoint_auth_method`:
    - `"none"`: requires `client_id` in form body and **rejects** any supplied `client_secret`.
    - `"client_secret_post"`: requires `client_id` and `client_secret` in form body; constant-time SHA-256 hash compare.
    - `"client_secret_basic"`: parses HTTP Basic Auth with RFC 6749 §2.3.1 `application/x-www-form-urlencoded` decoding; constant-time SHA-256 hash compare.
  - Rejects mismatched auth methods or bad secrets with `401 invalid_client`.
- **RFC 8707 `resource` validation:** if supplied on `/oauth/token`, must equal `<PUBLIC_URL>/mcp`; otherwise reject with `400 invalid_target`.
- **`grant_type=authorization_code`**:
  - Validates `code_verifier` format per RFC 7636 §4.1 (`43–128` characters matching `[A-Za-z0-9\-._~]`).
  - Looks up SHA-256 hash of `code`:
    - If `used_at IS NOT NULL` (**code replay**): immediately revoke any `oauth_tokens` grant minted from that authorization code (OAuth 2.1 §4.1.2) and return `400 invalid_grant`.
    - Rejects missing or expired codes with `400 invalid_grant`.
  - Atomically marks `used_at = now` inside a SQLite transaction.
  - Verifies exact `client_id` and `redirect_uri` match.
  - Verifies `BASE64URL(SHA256(code_verifier)) == code_challenge` in constant time.
  - Re-checks that the user exists, is non-stub, and still passes `ALLOWED_EMAILS` (if configured).
  - Issues:
    - **Access token:** opaque 32-byte random token, **1-hour TTL** (`expires_in: 3600`).
    - **Refresh token:** opaque 32-byte random token, **90-day sliding TTL** (capped by a **365-day absolute max grant lifetime**, `OAuthMaxGrantLifetime`), omitted only when the client did not request the `refresh_token` grant.
  - Stores only **SHA-256 hashes** of both tokens in `oauth_tokens` (recording `source_code_hash` for replay revocation).
- **`grant_type=refresh_token`**:
  - Looks up SHA-256 hash of `refresh_token`; verifies `client_id` match, `revoked_at IS NULL`, `refresh_expires_at > now`, and grant age `< OAuthMaxGrantLifetime` (365 days).
  - Optional `scope` parameter: must be a subset of the grant's originally authorized scopes (downscoping allowed; escalation rejected with `400 invalid_scope`).
  - Re-checks user exists, is non-stub, and still passes `ALLOWED_EMAILS`.
  - **Rotation policy by client type:**
    - **Confidential clients (`client_secret_basic` / `client_secret_post`):** keep **non-rotating** refresh tokens (for persistent Gemini Connected Apps linking) — generates a new 1-hour access token (invalidating the prior access token), extends `refresh_expires_at` up to `min(now + 90 days, created_at + 365 days)`, and returns the same `refresh_token`.
    - **Public clients (`token_endpoint_auth_method == "none"`):** **rotate** refresh tokens on every refresh per OAuth 2.1 §4.3.1 — generates both a new 1-hour access token and a new refresh token, replacing both hashes in place so the prior access and refresh tokens are immediately invalidated.
  - Updates `last_used_at` on both `oauth_tokens` and `oauth_clients`.

### 4.5 Token Revocation (`POST /oauth/revoke`, RFC 7009)

- Authenticates the calling client using its registered `token_endpoint_auth_method` (RFC 7009 §2.1).
- Accepts `token` (access or refresh token) and optional `token_type_hint`.
- Looks up by SHA-256 hash and **only if `grant.client_id == caller_client_id`** marks the grant revoked (`revoked_at = now`).
- Always returns `200 OK` for valid authenticated requests (even if token is unknown, already revoked, or belongs to another client) so callers cannot probe token existence.

### 4.6 Per-Request Validation Rules on `/mcp`

On every MCP request:
1. Ignore any cookie user pre-attached by global `AuthMiddleware`.
2. Check maintenance mode; return `503 Service Unavailable` when active.
3. Extract `Authorization: Bearer <token>` and look up `SHA256(token)` in `oauth_tokens`.
4. Reject with `401` (with `WWW-Authenticate` header) if missing, revoked, or expired (`access_expires_at <= now`).
5. Verify the owning user exists, `is_stub == 0`, and **still matches `ALLOWED_EMAILS`** (when `ALLOWED_EMAILS` is non-empty).
6. Attach the user and granted scopes to `context.Context`.
7. Update `last_used_at` (throttled to at most once per minute per grant to avoid unnecessary SQLite writes).
8. For every tool call, verify the required scope (`ledger:read` or `ledger:write`) — return an MCP error with `insufficient_scope` if lacking — and execute against the user's **live group membership** (`403` / forbidden error for non-members).

---

## 5. SQLite Schema (`oauth_*` tables & activity provenance)

Migration `022_oauth_mcp.sql` defines:

- **`oauth_clients`**:
  - `id TEXT PRIMARY KEY` (opaque client ID)
  - `client_name TEXT NOT NULL`
  - `client_secret_hash TEXT` (nullable for public PKCE clients; SHA-256 hex)
  - `redirect_uris_json TEXT NOT NULL`
  - `grant_types_json TEXT NOT NULL`
  - `scope TEXT NOT NULL`
  - `token_endpoint_auth_method TEXT NOT NULL` (with `CHECK` constraints validating supported methods and secret presence)
  - `created_at TEXT NOT NULL`
  - `last_used_at TEXT`
- **`oauth_pending_auths`** (short-lived server-side pending login/consent state):
  - `id TEXT PRIMARY KEY` (opaque pending ID)
  - `client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE`
  - `redirect_uri TEXT NOT NULL`
  - `state TEXT NOT NULL`
  - `scope TEXT NOT NULL`
  - `code_challenge TEXT NOT NULL`
  - `resource TEXT`
  - `expires_at TEXT NOT NULL`
  - `created_at TEXT NOT NULL`
- **`oauth_auth_codes`**:
  - `code_hash TEXT PRIMARY KEY` (SHA-256 hex)
  - `client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE`
  - `user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE`
  - `redirect_uri TEXT NOT NULL`
  - `scope TEXT NOT NULL`
  - `code_challenge TEXT NOT NULL`
  - `resource TEXT`
  - `expires_at TEXT NOT NULL`
  - `used_at TEXT`
  - `created_at TEXT NOT NULL`
- **`oauth_tokens`**:
  - `id TEXT PRIMARY KEY` (grant ID shown in Connected AI Apps management API)
  - `client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE`
  - `user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE`
  - `source_code_hash TEXT` (for OAuth 2.1 replay revocation)
  - `scope TEXT NOT NULL`
  - `access_token_hash TEXT NOT NULL UNIQUE` (SHA-256 hex)
  - `refresh_token_hash TEXT UNIQUE` (nullable when `refresh_token` grant is not requested; SHA-256 hex)
  - `access_expires_at TEXT NOT NULL`
  - `refresh_expires_at TEXT NOT NULL`
  - `revoked_at TEXT`
  - `created_at TEXT NOT NULL`
  - `last_used_at TEXT`

Indexes on `oauth_tokens` (`user_id`/`revoked_at`, `client_id`, `source_code_hash`, `refresh_expires_at`, `revoked_at`), `oauth_auth_codes(expires_at)`, and `oauth_pending_auths(expires_at)`. Expired/used codes, expired pending auths, long-revoked tokens, and unused `oauth_clients` (`last_used_at IS NULL` older than 24 hours) are pruned opportunistically (no background daemon required).

Migration `025_activity_logs_agent_source.sql` adds `source` (`'web'` or `'mcp'`, legacy `NULL` grouped under `web`) and sanitized `oauth_client_name` (strips control/bidi/format runes, collapses whitespace, caps at 120 runes, snapshotted at write time so revoked grants retain their label) to `activity_logs`.

---

## 6. In-App Connected AI Apps Management UI & API

Both the API and lightweight Settings dialog (`web/src/components/groups/ConnectedAppsDialog.tsx`, linked from `AppMenu`) are shipped, with `/api/auth/session` exposing `mcp_enabled` and `mcp_url`:

- `GET /api/auth/oauth-apps` (cookie-authenticated, own user only): lists active (non-revoked, non-expired refresh) grants with `{ id, client_name, scope, created_at, last_used_at, refresh_expires_at }`. Never returns token hashes or secrets.
- `DELETE /api/auth/oauth-apps/{grantId}` (cookie-authenticated, verifies `grant.user_id == currentUser.id`): immediately sets `revoked_at = now` so the next MCP or refresh call fails with `401`.

---

## 7. Curated MCP Tool Surface

Rather than dumping all 50+ REST endpoints from `api/openapi.json`, `/mcp` exposes a curated set of **36 semantic tools** (**17 read + 19 write**) focused strictly on evaluating and managing expenses and recurring bills, implemented as thin wrappers inside `internal/api` calling existing `*server` handler methods with `auth.WithUser(ctx, user)`.

### 7.1 Server Instructions
At initialization, the MCP server advertises concise `Instructions` (under 1,000 characters) guiding models to:
- Pass human-readable decimal amounts (e.g., `"42.50"` `USD`, `"1500"` `JPY`); never pre-multiply into cents/minor units.
- Omit `split_mode` and `splits` to keep group defaults (on create) or existing splits (on update), and use `use_default_split: true` to reset an expense to the group's default split on update.
- Follow update collection semantics: `field` replaces, while `field_add`/`field_remove`/`field_set` merge incrementally.
- **Always check `isError`, `status`, and `summary` after writes:** never claim items were saved on `failed`, `possible_duplicate`, `outside_mcp_window`, or `partial_failure`; never retry already-succeeded items on `partial_failure`, and pass `force: true` on `possible_duplicate` only after explicit user confirmation.
- For recurring bills, inspect via `search_expenses` / `list_recurring_bills`, create with `create_recurring_bills`, and link past charges via `link_expenses_to_recurring_bill`.
- Confirm saved writes with a human-readable breakdown (names, decimal amounts, split) and returned SplitLedger URLs; include Venmo links for `USD` balances.
- Respect `mcp_window` bounds when summarizing detailed history.

### 7.2 Monetary & Identifier Conventions
- **Amounts:** Tool inputs accept decimal strings or numbers (e.g. `"42.50"` for `USD`, `"1500"` for `JPY`), validated strictly to the currency's minor-unit precision (rejecting excess decimals like `"10.5"` in `JPY` or `"10.123"` in `USD` — never rounding silently). Tool outputs include both formatted display strings (e.g. `"$42.50"`) and integer `amount_minor` + `currency`.
- **Group & member resolution:** Tools accept either `user_id`, case-insensitive email, or case-insensitive unique display name within the group, falling back to `"me"`/`"self"` for the authenticated caller when no member matches; ambiguous names return a clear structured error listing matching members so the model asks the user to clarify.
- **Dates:** Strictly `YYYY-MM-DD` calendar dates (`Temporal.PlainDate` semantics, zero timezone drift).
- **Deep links:** Tool responses include `url` built from `PUBLIC_URL` (e.g., `<PUBLIC_URL>/groups/{groupId}/expenses/{expenseId}` or `<PUBLIC_URL>/groups/{groupId}/ledger`).

### 7.3 Read Tools (`scope: ledger:read`, `readOnlyHint: true`, `destructiveHint: false`)

| Tool | Purpose & Notes |
|---|---|
| `list_groups` | Lists all groups the caller belongs to with `id`, `name`, `primary_currency`, `default_split`, `categories`, `category_icons`, and member list (`id`, `name`, `email`, `is_stub`). |
| `get_group_summary` | Returns exact per-member net balances (`OpenCycleNet == LifetimeNet`), `category_icons`, suggested transfers, `mcp_window` metadata, and recent open-cycle ledger items within the [Section 7.6](#76-data-visibility-window) window (capped limit, default 25, max 100; includes factual `age_days` on pending refunds). Attaches `ui://splitledger/balance-summary.html`. |
| `search_expenses` | Searches/filters a group's expenses & refunds **within the [Section 7.6](#76-data-visibility-window) window** by query text/amount/metadata, tag, `untagged` (bool, mutually exclusive with `tag` when `true`), category, `exclude_categories` (array, slice-aware on mixed receipts), `exclude_tags` (array), `exclude_untagged` (bool), `date_from`/`date_to`, `payer`, `settled` status, `has_receipt` (bool, excludes refunds), `refund_status` (`"pending"`\|`"confirmed"`, refunds only; conflicts with `include_refunds=false` and `has_receipt`), `recurring` (bool), `split_mode` (`"shared"`\|`"personal"`\|`"equal"`\|`"exact"`\|`"percent"`\|`"shares"`\|`"itemized"`, where `"personal"` matches `split_mode=personal` or sole-ower expenses with exactly one non-zero `owed_minor` share regardless of payer, `"shared"` matches all other expenses, and explicit modes match the stored `split_mode`), or `include_refunds` (default `true`), with `sort_by` (`"date"` or `"amount"`), keyset pagination (`limit`, `cursor`), exact server-computed slice-aware `summary` rollups (`gross_total`, `refunds_total`, `net_total`, `by_category`, `by_payer`) over all matched visible items, `category_breakdown`, `metadata`, metadata-audit fields (`has_receipt`, `comment_count`, `refund_count`, `recurring_rule_id`), pending refund `age_days`, and `mcp_window` metadata. On refunds, `untagged`, `exclude_categories`, `exclude_tags`, `exclude_untagged`, `recurring`, and `split_mode` (including sole-ower status) match only when the parent expense is inside the visibility window (preventing exclusion-oracle leaks). Attaches `ui://splitledger/search-expenses.html`. |
| `get_expense_detail` | Full detail for one expense **within the [Section 7.6](#76-data-visibility-window) window** (returns `outside_mcp_window` + PWA deep link if outside) including splits, optional `items[]` (with `allocation_mode` and per-item `category`)/`tax`/`tip`, `category_breakdown`, `metadata`, linked refunds (with factual `age_days` on pending refunds), comments, reactions, FX metadata, and chronological edit history. Excludes raw receipt image bytes. |
| `get_monthly_spending` | **Unrestricted aggregated trends:** tag- and category-based net spending totals for either a single `month` (`YYYY-MM`) or an inclusive 1–12 month range (`from_month` + `to_month`), with optional `categories` (array, takes precedence over legacy `category`), `category`, `exclude_categories` (array, slice-aware subtraction conserving `sum(by_category) == net_spend_minor`), `tags` (array, OR union, takes precedence over legacy `tag`), `tag`, `exclude_tags` (array), `untagged` (bool, combinable with `tag`/`tags` via OR union), `exclude_untagged` (bool), `involved_only` (bool, default `false`), and `shared_only` (bool, default `false`, excluding all `split_mode=personal` and sole-ower expenses with exactly one non-zero `owed_minor` share regardless of payer, along with their linked refunds) filters. Emits `active_categories` when 1+ categories are selected (and `active_category` when exactly 1), `active_tags` when 1+ tags are selected (and `active_tag` when exactly 1), and echoes `excluded_categories`, `excluded_tags`, and `excluded_untagged` when active, serializing repeated `category=`, `exclude_category=`, `tag=`, and `exclude_tag=` params (plus `untagged=true` / `exclude_untagged=true` independently) in `url`. Returns aggregate totals only — never individual line-item payees, descriptions, notes, or merchants. Attaches `ui://splitledger/monthly-spending.html`. |
| `get_spending_summary` | **Unrestricted period analytics + opt-in windowed merchant rollup:** returns `rolling` (`days: 30|90|365`, optional `to_date` `YYYY-MM-DD`, emitting `rolling_days` and `range` trend buckets)/`month`/`quarter`/`year`/`all_time` totals (`group` or `my_share`), exact `my_share_minor`, `shared_vs_personal`, `fixed_vs_variable`, `by_category` (with prior-period deltas), `by_tag`, category-level `insights` (`category_movers` & current-month `pace`; `category_movers` omitted only when exactly 1 category is selected), and chronological `trends` (excluding `top_merchants`, `wrapped`, `daily_net`, and `by_category_net`). Supports optional `categories` (array, takes precedence over legacy `category`), `category`, `exclude_categories` (array, slice-aware subtraction conserving `sum(by_category) == net_spend_minor`), `tags` (array, OR union, takes precedence over legacy `tag`), `tag`, `exclude_tags` (array), `untagged` (combinable with `tag`/`tags` via OR union), `exclude_untagged` (bool), `involved_only`, and `shared_only` (excluding all `split_mode=personal` and sole-ower expenses with exactly one non-zero `owed_minor` share regardless of payer, along with their linked refunds across both `group` and `my_share` scopes). Emits `active_categories` when 1+ categories are selected (and `active_category` when exactly 1), `active_tags` when 1+ tags are selected (and `active_tag` when exactly 1), and echoes `excluded_categories`, `excluded_tags`, and `excluded_untagged` when active, serializing repeated `category=`, `exclude_category=`, `tag=`, and `exclude_tag=` params (plus `untagged=true` / `exclude_untagged=true` independently; `period=rolling&days=...&to=...` for rolling windows) in `url`. When `include_by_payee=true`, adds `by_payee` (capped at 25, with `min`/`max`/`avg`, `has_recurring`, `by_payee_hidden_expense_count`, `by_payee_total_merchants`, and `mcp_window`) strictly filtered by [Section 7.6](#76-data-visibility-window) without reading out-of-window parent expense fields on refunds. |
| `get_group_budgets` | **Unrestricted monthly budgets:** returns optional overall and per-category monthly budget targets for a group (`group_id`, optional `month` `YYYY-MM` defaulting to current UTC month) alongside exact shared net spend (excluding `personal`-mode and sole-ower expenses regardless of payer, plus their linked refunds), `remaining_minor`, `used_pct`, pro-rata `pace_delta_minor`, `status` (`"ok"` < 80% \| `"warning"` 80–99% \| `"over"` >= 100%), and `alerts_enabled` in integer minor units plus formatted display strings (never exposes individual expense descriptions). |
| `list_recurring_bills` | Lists active recurring rules (including `frequency`, `interval_count`, `interval_unit`), current due/upcoming/linked status (optional `as_of` `YYYY-MM-DD`; linked historical expense details respect [Section 7.6](#76-data-visibility-window)), and a 30/60/90-day `upcoming_schedule` projection (`next_30_days`, `next_60_days`, `next_90_days` with `by_payer`/`by_category` totals, plus chronological `occurrences_90d` flagging overdue rules with `is_due: true`; emits `has_truncated_rules: true` and `truncated_rule_ids` when a long-overdue rule hits the 128-occurrence safety cap). Attaches `ui://splitledger/recurring-bills.html`. |
| `get_recurring_bill` | Full detail for one active or stopped recurring bill rule (optional `as_of` `YYYY-MM-DD`) plus linked in-window expenses and stats computed strictly over visible instances. Out-of-window linked expenses are never leaked and are counted in `hidden_out_of_window_count`. |
| `list_linkable_recurring_expenses` | Lists up to 50 non-deleted in-window expenses not currently linked to a recurring bill rule, ranked by payee/description similarity (optional `query`/`limit`). Reports query-independent `hidden_out_of_window_count`. |
| `check_duplicate_expenses` | Batch-checks 1–25 candidate debits or refunds (`candidates[]`: `{ kind?, date, amount, currency?, payee?, description?, order_id?, external_id?, exclude_expense_id? }`) against a single group snapshot of active expenses, refunds, FX originals (`original_amount_minor`/`original_currency`), `metadata` reference keys (`order_id`, `external_id`, `statement_ref`), and active recurring bill rules. Supports `order_id_match`, `exact_fingerprint`, `fx_original_match`, `similar_expense`, `same_amount_date`, and `near_amount_same_merchant` debit matches (allowing foreign currencies on debit candidates), enriched match metadata (`recurring_rule_id`, `split_mode`, `refund_count`, `original_amount_*`, `amount_diff_*`), `recurring_hints` (including `frequency`, `interval_count`, `interval_unit`), `candidate_before_rolling_cutoff`, and refund-mode `existing_refund_matches` (with `pending_refund_match` across `-3` to `+60` days, date-independent `order_id_match` on existing refunds, `similar_expense` within `±3` days for confirmed refunds, and factual `age_days` on visible pending refund matches) + `refund_parent_candidates` (refunds require group primary currency). Any match or refund whose record or parent sits outside the [Section 7.6](#76-data-visibility-window) window returns `{ outside_mcp_window: true }` without exposing details. Attaches `ui://splitledger/duplicate-check.html`. |
| `get_venmo_settle_link` | Generates a Venmo settle-up link for a `USD` group (returns a clear error explaining Venmo is `USD`-only for non-`USD` groups, matching [multi-currency-fx.md](./multi-currency-fx.md)). |
| `list_settlements` | Lists recorded group settlements (newest first by `settled_date`, `created_at`, `id`) strictly within the [Section 7.6](#76-data-visibility-window) window with exact `delete_settlement` parity (open settlements, settlements dated or created within the rolling day floor, or the caller's latest checkpoint settlement). Supports optional `date_from`/`date_to`, `member` (including `"me"`/`"self"`), `limit`, and `cursor`, returning FX metadata when present and checkpoint deep links (`<PUBLIC_URL>/groups/{groupId}/settlements/{checkpointId}`) when the caller has a checkpoint on the settlement. |
| `list_activity_events` | Lists recent group activity events with filters (`category`, `actor`, `query`, `limit`, `cursor`), returning `source` (`web`\|`mcp`) and `oauth_client_name` snapshot, strictly filtered by [Section 7.6](#76-data-visibility-window) (excludes out-of-window expense/refund events and excluded surfaces like `import_batch`/`invite_created`, and recursively scrubs `receipt_uri` from `before_json`/`after_json`). |
| `list_suggestions` | Returns the group's configured `categories`, `category_icons`, frequent `tags`, recent `payees`, and frequent `metadata_keys` (plus optional contextual `suggested` category/tags/`icon` for a candidate `payee`/`description`), computed strictly from expenses inside the caller's [Section 7.6](#76-data-visibility-window) window. |
| `get_fx_rate` | Returns cached or live historical FX rates (via `api.frankfurter.dev`, `openWorldHint: true`) between supported currencies (`USD`, `JPY`) for an optional `YYYY-MM-DD` date (outbound HTTP runs strictly outside SQLite write locks). |
| `preview_mutations` | Read-only dry-run validator (`openWorldHint: true`, matching `get_fx_rate`) for 1–25 combined `add_expenses`, `update_expenses`, `add_refunds`, and/or `update_refunds` operations (reusing live validation helpers with zero DB writes, including non-persisting FX lookups via `GetRateReadOnly` memoized per batch that never upsert `fx_rates`). `force` is ignored (duplicates are always reported), and multiple `add_refunds`/`update_refunds` entries in one batch each validate independently against the current committed refundable balance. Returns per-item status (`valid`, `no_op`, `possible_duplicate`, `outside_mcp_window`, `invalid`), exact splits, `category_breakdown`, redacted duplicate warnings, update `diff`, `will_create_adjustment`, and refund `credits`/`remaining_refundable_after_minor`. Out-of-window update/refund targets return `outside_mcp_window` with zero field leakage. Always returns `isError: false` when producing the validation report (failing with `isError: true` only on malformed top-level args or non-member/unauthorized requests). |

### 7.4 Write Tools (`scope: ledger:write`, `readOnlyHint: false`)

All write tools record standard `activity_logs` entries attributed to the authenticated user (with `source = 'mcp'` and sanitized `oauth_client_name` snapshot) and preserve all settlement-line and zero-sum invariants. Per-item batch tools (1–25 per call) run each item independently in its own atomic transaction so one invalid or out-of-window item never poisons valid entries, whereas `link_expenses_to_recurring_bill` and `unlink_expenses_from_recurring_bill` accept 1–200 expense IDs and run all-or-nothing atomically in a single transaction.

Batch write responses use `mcpBatchJSONResult`: when **0 items succeed**, the response sets `isError: true` with a top-level `status` (`failed`, `possible_duplicate`, or `outside_mcp_window`) and `message` so clients never misreport unsaved writes; mixed batches return `isError: false` with top-level `status: "partial_failure"` so already-saved items are never retried. Member references (`paid_by` including `confirm_recurring_bill.paid_by`, `search_expenses.payer`, `list_settlements.member`, `splits[].member`, `items[].assigned_to`, `received_by`, `custom_credits[].member`, `from_member`, `to_member` including `get_venmo_settle_link.to_member`, and `actor`) resolve `"me"`/`"self"` (case-insensitive) to the authenticated caller as a fallback after exact user ID, email, and unique display name lookup.

| Tool | Annotations | Purpose & Notes |
|---|---|---|
| `add_expenses` | `destructiveHint: true` | Creates 1–25 expenses (`expenses[]`, optional top-level `force` with per-item override). Each item accepts `payee`, `amount` (optional **only** when `split_mode == "itemized"` and `items[]` is non-empty), `currency`, `paid_by`, optional `description`, `date` (defaults to server UTC today), `split_mode` (`equal`/`exact`/`percent`/`shares`/`itemized`/`personal`; omitting `split_mode`+`splits` uses group default; passing `"equal"` with omitted `splits[]` splits equally among all group members, while `exact`/`percent`/`shares` require `splits[]`), `splits[]`, `tags[]`, `metadata` (up to 30 string key/value pairs), `category`, `fx_rate`, `fx_rate_date`, optional group-currency `items[]`/`tax`/`tip` (blocked for foreign-currency entries), and `force`. Line items support `allocation_mode` (`"assigned"` default or `"proportional"`), signed negative decimal `amount` on `proportional` items only (e.g., `"-10.00"`, forbidding `assigned_to` and `category`), and per-item `category` overrides; responses include `category_breakdown`. `personal` mode assigns 100% to `paid_by`, rejects `splits[]`, and allows unassigned group-currency `items[]`/`tax`/`tip` summing to `amount`. **Duplicate guard:** returns `status: "possible_duplicate"` with `matches` unless forced. Attaches `ui://splitledger/expense-confirmation.html` when caller also holds `ledger:read`. |
| `update_expenses` | `destructiveHint: true` | Edits 1–25 existing expenses (`updates[]`, unique `expense_id`s) **within the [Section 7.6](#76-data-visibility-window) window** (returns `outside_mcp_window` + PWA deep link if outside; supports `use_default_split: true` — mutually exclusive with `split_mode`/`splits`, resetting to the group's default split rule — and switching `split_mode` to `"equal"` with omitted `splits[]` to split equally among all group members; post-settlement edits generating adjustment cards, `item.id` preservation — omitting `allocation_mode` or `category` when `item.id` matches preserves the prior value, passing `category: ""` clears override to inherit parent — `fx_rate`/`fx_rate_date`, `personal` mode with unassigned items, full-replace `tags`/`metadata`, and atomic incremental `tags_add`/`tags_remove` and `metadata_set`/`metadata_remove`). Attaches `ui://splitledger/expense-confirmation.html` when caller also holds `ledger:read`. |
| `delete_expenses` | `destructiveHint: true` | Soft-deletes 1–25 expenses (`expense_ids[]`, deduplicated in order) **within the [Section 7.6](#76-data-visibility-window) window** (recoverable via `restore_expenses`). Hard delete is never exposed. |
| `restore_expenses` | `destructiveHint: false`, `idempotentHint: true` | Restores 1–25 soft-deleted expenses (`expense_ids[]`, deduplicated in order) **within the [Section 7.6](#76-data-visibility-window) window**, treating already-active expenses as `already_active` no-ops. |
| `add_refunds` | `destructiveHint: true` | Creates 1–25 linked full, proportional, or custom/itemized refunds (`refunds[]`) against existing expenses **within the [Section 7.6](#76-data-visibility-window) window** (including pending/confirmed status and non-payer recipient support). Attaches `ui://splitledger/expense-confirmation.html` when caller also holds `ledger:read`. |
| `update_refunds` | `destructiveHint: true` | Updates 1–25 existing refunds (`updates[]`, unique `refund_id`s) **within the [Section 7.6](#76-data-visibility-window) window** (checked against parent expense), supporting status (`pending`/`confirmed`), description, date, note, and decimal `amount` (`+ custom_credits`) on unsnapshotted proportional/custom refunds. |
| `delete_refunds` | `destructiveHint: true` | Soft-deletes 1–25 unsnapshotted refunds (`refund_ids[]`, deduplicated in order) **within the [Section 7.6](#76-data-visibility-window) window** (checked against parent expense). |
| `record_settlement` | `destructiveHint: true` | Records a partial or full settlement between group members (`currency`, `method` defaulting `"venmo"` for USD+USD else `"bank"`, optional `fx_rate`, `fx_rate_date`, `note`), advancing settlement checkpoints cleanly. |
| `delete_settlement` | `destructiveHint: true` | Undoes a recent or open-cycle settlement (and any latest settlement checkpoints it stamped), restoring member balances and reconciling post-settlement adjustments. Rejects older historical checkpoints outside [Section 7.6](#76-data-visibility-window) with `outside_mcp_window`. |
| `confirm_recurring_bill` | `destructiveHint: true` | Confirms a due recurring bill instance. Inputs: `group_id`, `rule_id`, `expected_run_date` (`YYYY-MM-DD` idempotency guard), and optional overrides (`amount`, `date`, `paid_by`, `note`). |
| `skip_recurring_bill` | `destructiveHint: true` | Skips the current occurrence of an active recurring bill rule and advances `next_run_date` (optional `expected_run_date` idempotency guard). |
| `create_recurring_bills` | `destructiveHint: true` | Creates 1–25 recurring bill schedules (`bills[]`, independent atomic tx per rule) with `weekly`/`monthly`/`yearly`/`custom` cadence (`interval_count` + `interval_unit`: `days` 1–365, `weeks` 1–52, `months` 1–60, `years` 1–10; `1 weeks`/`1 months`/`1 years` auto-canonicalize to presets), decimal `amount`, `paid_by`, optional `icon` (empty inherits category default), `category` (auto-suggested if omitted), `tags`, `split_mode` (including `personal`; `"equal"` with omitted `splits[]` defaults to all group members)/`splits`, `day_of_month`, `next_run_date`, and optional per-bill atomic `link_expense_ids` (rolls back only that rule if any ID is invalid or outside [Section 7.6](#76-data-visibility-window)). Rejects the batch upfront if any `link_expense_id` overlaps across two bills. |
| `update_recurring_bills` | `destructiveHint: true`, `idempotentHint: true` | Partially updates 1–25 active recurring rules (`updates[]`, unique `rule_id`s, independent atomic tx per rule): payee, description, icon override, category, `tags` (or incremental `tags_add`/`tags_remove`), decimal amount, currency, payer, split config (including `personal`; `"equal"` with omitted `splits[]` defaults to all group members), cadence (`frequency`, `interval_count`, `interval_unit`), `day_of_month`, `next_run_date`. Rejects duplicate `rule_id`s upfront; stopped rules fail with `conflict` without affecting siblings. |
| `stop_recurring_bills` | `destructiveHint: true` | Deactivates 1–25 active recurring bill rules (`rule_ids[]`, unique `rule_id`s, independent atomic tx per rule) so they no longer surface future due suggestions while preserving linked historical expenses. Rejects duplicate `rule_id`s upfront; already-stopped rules fail with `conflict` without affecting siblings. |
| `link_expenses_to_recurring_bill` | `destructiveHint: true`, `idempotentHint: true` | Atomically links 1–200 existing non-deleted **in-window** expenses to a recurring rule without affecting balances or checkpoints; rejects the entire batch with `outside_mcp_window` before mutating if any ID is out of window. |
| `unlink_expenses_from_recurring_bill` | `destructiveHint: true`, `idempotentHint: true` | Atomically unlinks 1–200 **in-window** expenses from a recurring rule without deleting them or affecting balances; rejects the entire batch with `outside_mcp_window` before mutating if any ID is out of window. Already-unlinked or other-rule expenses are idempotent no-ops. |
| `update_group_categories` | `destructiveHint: true`, `idempotentHint: true` | Updates a group's allowed category picker list and default emoji icons (`category_icons`). Accepts either `categories` (full ordered replacement) or incremental `add`/`remove` lists (mutually exclusive; `"Other"` is always preserved). Every category in `categories` or newly added in `add` requires a non-empty emoji in `category_icons` (no silent auto-defaulting); `category_icons` can also be passed alone to update icons on existing categories. |
| `merge_tags` | `destructiveHint: true`, `idempotentHint: true` | Atomically renames a single tag or merges 1–25 `source_tags` into `target_tag` **group-wide** across all non-deleted expenses and, by default (`include_recurring: true`), active recurring bill rules without altering amounts, splits, dates, checkpoints, settlements, categories, metadata, or recurring links. Returns aggregate counts only (`updated_expenses`, `updated_recurring_rules`, `scope: "group_wide"`) — zero expense IDs, payees, descriptions, or dates. Logs a single group-level `tags_merged` activity entry when at least one row changes (`no_op` otherwise). |
| `add_comments` | `destructiveHint: true` | Adds 1–25 comments (`comments[]`: `{ expense_id, body }`) onto active expenses **within the [Section 7.6](#76-data-visibility-window) window**. |

#### Collection Field Update Semantics

Update tools follow a unified convention (omitting a field always preserves existing values):
- **`field`** performs **full replacement** (`[]` or `{}` clears).
- **`field_add` / `field_remove`** (for list collections) or **`field_set` / `field_remove`** (for map collections) perform **incremental merge** atomically inside the write transaction, and are **mutually exclusive** with the corresponding full-replace `field`.

| Tool | Field(s) | Semantics | Notes |
|---|---|---|---|
| `update_expenses` | `tags` vs `tags_add` / `tags_remove` | **Replace-all OR incremental** | Mutually exclusive. `tags: []` clears all tags. Incremental applies `tags_remove` first then `tags_add`, normalizes (strip leading `#`, trim, lowercase, whitespace→`-`, dedupe), rejects control chars, and enforces max 20 tags / 64B each. |
| `update_expenses` | `metadata` vs `metadata_set` / `metadata_remove` | **Replace-all OR incremental** | Mutually exclusive. `metadata: {}` clears **all** metadata including keys like `imported_at` (matching REST `PATCH`). Incremental removes `metadata_remove` then sets `metadata_set` (preserving untouched keys); overlapping keys after trimming are rejected. Up to 30 total entries (`64B` key, `500B` value max). |
| `update_expenses` | `items`, `splits` | **Replace-all** | Replaces the full list (pass `items: []` to clear optional items; preserve `item.id` when active items-mode refunds exist — omitting `allocation_mode` or `category` on a matching `item.id` preserves prior values, passing `category: ""` clears the override; `splits` pairs with `split_mode`). |
| `update_recurring_bills` | `tags` vs `tags_add` / `tags_remove` | **Replace-all OR incremental** | Mutually exclusive. `tags: []` clears tags. Incremental applies `tags_remove` first then `tags_add`, normalized with max 20 tags / 64B each. |
| `update_recurring_bills` | `splits` | **Replace-all** | Replaces the split allocation (paired with `split_mode`). |
| `update_group_categories` | `categories` vs `add` / `remove`, `category_icons` | **Replace-all OR incremental** | `categories` and `add`/`remove` are mutually exclusive (named `add`/`remove` for backward compatibility). Applies `remove` first then `add`; `"Other"` is always preserved. `category_icons` requires a non-empty emoji for every category in `categories` or newly added in `add`, and can be passed alone to update existing icons. |

*(When `ledger:write` is not present on the caller's token, `tools/list` omits write tools and direct write calls return an `insufficient_scope` error.)*

### 7.5 Explicitly Excluded from MCP
To minimize data exposure and prompt-injection blast radius, the following never appear on `/mcp`:
- Statement import & private drafts (`/api/groups/*/imports/*`, `/api/imports/*`) — sensitive raw bank/credit card data.
- Receipt image binary downloads (`/api/attachments/*`) and uploads.
- User profile avatar uploads/management.
- Web Push subscriptions and VAPID config.
- Group creation, deletion, settings updates, member merge, or invite token creation/acceptance.
- Emoji reactions and refund restore.
- Admin/maintenance endpoints (`/api/admin/*`).
- Any hard-delete operation.

### 7.6 Data Visibility Window

To prevent MCP clients from dumping full historical ledgers into external AI chat histories while keeping current balance math and recent workflows intact, **detailed item access** is bounded server-side per caller and per group:

- **Visibility rule:** An item (expense or linked refund) is visible via MCP if **either**:
  1. Its calendar `date` is `>= server_utc_today - MCP_HISTORY_DAYS` (default **100 days**, inclusive), **OR**
  2. It sits **above the caller's most recent settlement line** (the caller's open cycle, including any post-settlement adjustment cards).
- **Groups with no settlement line yet:** Treat the beginning of the group as the caller's last settlement line — all unsettled items remain visible (still paginated and capped per call).
- **Server-side enforcement (reads & writes):** `search_expenses`, `get_expense_detail`, `list_settlements`, `list_activity_events`, `list_suggestions`, `update_expenses`, `delete_expenses`, `restore_expenses`, `add_refunds`, `update_refunds`, `delete_refunds`, `delete_settlement`, and `add_comments` all enforce this rule server-side. Direct-ID calls targeting an out-of-window item fail with structured error code `outside_mcp_window` and the item's PWA deep link (`<PUBLIC_URL>/groups/{groupId}/expenses/{expenseId}` or `<PUBLIC_URL>/groups/{groupId}/ledger`) — without exposing item fields.
- **Unrestricted aggregates (no item leakage):**
  - `get_group_summary` always returns exact aggregate per-member net balances (`OpenCycleNet == LifetimeNet`).
  - `get_monthly_spending` has **no history limit** (single month or 1–12 month range) because it returns aggregated tag/category totals only (no payees, descriptions, merchants, or notes).
  - `get_spending_summary` has **no history limit** for its aggregate analytics (`month`/`quarter`/`year`/`all_time`, `my_share_minor`, `shared_vs_personal`, `fixed_vs_variable`, `by_category`, `by_tag`, category-level `insights`, `trends`). It never emits `top_merchants`, `wrapped`, `daily_net`, or `by_category_net`. Only when the caller explicitly passes `include_by_payee: true` does it include `by_payee`, which is strictly bounded by the caller's [Section 7.6](#76-data-visibility-window) window (excluding out-of-window expenses, reporting `by_payee_hidden_expense_count`, and never reading out-of-window parent expense fields for refunds).
  - `get_group_budgets` has **no history limit** because it returns only configured monthly budget targets and aggregate group/category shared net spend (`spent_minor`, `remaining_minor`, `used_pct`, `pace_delta_minor`, `status`) with zero individual item details.
  - `merge_tags` executes **group-wide** across all non-deleted expenses (and active recurring rules when `include_recurring` is `true`, the default) so tag cleanup never leaves stale historical tags behind, while preserving strict privacy by returning **aggregate counts only** (`updated_expenses`, `updated_recurring_rules`, `scope: "group_wide"`) and logging a single group-level `tags_merged` `activity_logs` row — zero expense IDs, payees, descriptions, or dates appear in either the tool response or `activity_logs`.
- **Response transparency:** Listing and summary responses include:
  ```json
  "mcp_window": {
    "history_days": 100,
    "rolling_cutoff_date": "YYYY-MM-DD",
    "includes_open_cycle": true,
    "has_settlement_line": true
  }
  ```
  so models know their exact visibility boundary instead of assuming older months are empty.
- **Duplicate checks:** `check_duplicate_expenses` (across `matches`, `existing_refund_matches`, and `refund_parent_candidates`, including `order_id_match`, `fx_original_match`, and `near_amount_same_merchant`) and `add_expenses`'s built-in duplicate guard run server-side without returning payee, description, metadata, `order_id`, or URL details for any match (or refund whose parent expense is) outside the caller's visibility window (returning only `{ outside_mcp_window: true }`). `exclude_expense_id` applies only to visible in-window matches, and `candidate_before_rolling_cutoff` is computed strictly from the candidate's date.

---

## 8. Security, Rate Limiting & Cloudflare Compatibility

### Security Controls
- **Token storage:** Only SHA-256 hashes of authorization codes, access tokens, refresh tokens, and client secrets are persisted in SQLite (protecting GCS Litestream backups from replay).
- **Allowlist enforcement at every step:** `ALLOWED_EMAILS` is checked during Google login, authorization code exchange, token refresh, **and** every `/mcp` request — removing an email immediately cuts off existing MCP tokens.
- **No confused deputy / prompt injection containment:**
  - Read (`ledger:read`) and write (`ledger:write`) scopes are separated and user-selectable at consent time.
  - All mutating/irreversible write tools (except idempotent `restore_expenses`) carry `destructiveHint: true` (triggering Gemini's explicit user confirmation prompt).
  - Sensitive banking/statement drafts and hard deletes are completely unreachable from MCP.
  - Detailed item reads and writes are bounded to the [Section 7.6](#76-data-visibility-window) window (`MCP_HISTORY_DAYS`, default `100`, or back to the caller's latest settlement line); aggregated trends (`get_monthly_spending`, `get_spending_summary` aggregate fields, net balances) and aggregate-counts-only `merge_tags` remain unrestricted.
- **Redirect URI pinning:** `POST /oauth/register` strictly rejects any redirect URI outside the allowlist (Section 4.2).
- **Pending-auth state instead of `return_to`:** Login redirects use opaque server-stored pending records, preventing open-redirect/login-CSRF attacks.
- **Consent page hardening:** Escaped client metadata, double-submit CSRF cookie bound to `user_id` + `pending_auth_id`, strict CSP with `form-action 'self'` (returning `200 OK` HTML meta-refresh redirect page rather than `302`), `X-Frame-Options: DENY`, `Cache-Control: no-store`.
- **No sensitive logging:** Never log bearer tokens, refresh tokens, authorization codes, client secrets, or `code_verifier`.

### Rate Limiting (coordinates with [#170](https://github.com/nathanperkins/splitledger/issues/170))
Existing `receiptRateLimiter` instances in `internal/api/receipts.go` are keyed strictly by `userID`. For unauthenticated OAuth endpoints behind `cloudflared` (where `r.RemoteAddr` is always `127.0.0.1`), a **trusted-proxy IP extractor** reads `CF-Connecting-IP` **only** when `r.RemoteAddr` is loopback (`127.0.0.1`/`::1`) or a configured trusted proxy (bucketing IPv6 addresses by `/64`):
- `POST /oauth/register` (per-IP, tight — e.g., 10/hour)
- `POST /oauth/token` & `POST /oauth/revoke` (per-IP, e.g., 60/min)
- `POST /mcp` (per-user, e.g., 120/min)

### Privacy Notice (Gemini Consumer Requirements)
Gemini Custom Connected Apps require a **personal** Google Account (US, English, 18+) with **Gemini History enabled**. Any data returned by MCP tools (merchant names, amounts, member names, notes, categories/tags) is sent to Google's servers and may appear in chat/task history.

### Cloudflare Compatibility Checklist
- **No Cloudflare Access** layer in front of `/.well-known/*`, `/oauth/*`, or `/mcp` (consistent with [deployment.md](../deployment.md)).
- **Bot Fight Mode** must be **Off** on Free plans (it cannot be bypassed by WAF Skip rules and breaks automated OAuth/MCP discovery).
- **AI Crawler and Agent access policies → Agents** (and Personal Agents) set to **`Allow (do not block)`**.
- **Cache rules** must not cache `/oauth/*` or `/mcp`.
- During rollout, inspect **Domain → Security → Analytics → Events** to verify zero Cloudflare challenges against Google's requests.

---

## 9. Phased Delivery & Validation

1. **Spec:** `docs/specs/mcp-integration.md`, `specs/09_mcp_integration.feature`, and `docs/specs/README.md`.
2. **OAuth 2.1 + migration:** `022_oauth_mcp.sql`, `MCP_ENABLED`/`PUBLIC_URL`/`MCP_HISTORY_DAYS`/`MCP_ICON_URL` startup validation, `mountSPA` `404` guards, scoped `csrfOriginMiddleware`, discovery metadata (with `logo_uri`), DCR, server-side pending-auth Google login integration, consent UI, token/refresh/revoke endpoints (non-rotating refresh for confidential clients, rotating for public clients, 365-day max grant lifetime), `/api/auth/oauth-apps` management endpoints, trusted-proxy IP rate limits, and security tests.
3. **MCP server + 36-tool surface (17 read + 19 write):** `modelcontextprotocol/go-sdk/mcp` stateless `/mcp` handler, Bearer middleware (ignoring cookie user + enforcing maintenance mode), `Origin` validation, `tools/list` scope filtering, [Section 7.6](#76-data-visibility-window) window helper, **6** inline `ui://` cards, read-only `preview_mutations` dry-run validator (with non-persisting FX lookup), plural batch ops (expenses, refunds, comments, recurring bills, links/unlinks), proportional/negative items, `personal` mode items, `category_icons`, collection update semantics, group-wide aggregate-counts-only `merge_tags`, period spending analytics (`get_spending_summary`), monthly category budgets (`get_group_budgets`), 30/60/90-day recurring schedule (`list_recurring_bills.upcoming_schedule`), and AI agent provenance (`025_activity_logs_agent_source.sql`).
4. **Connected AI Apps UI (shipped):** `ConnectedAppsDialog.tsx` with active grants list, Revoke button, and 1-click "Copy MCP URL" setup helper accessible from `AppMenu`.

### Rollout Validation
1. Local validation with `npx @modelcontextprotocol/inspector` (using `ENV=development`, `MCP_ENABLED=true`, `PUBLIC_URL=http://localhost:8080`).
2. Deploy to `e2-micro` behind Cloudflare Tunnel with `MCP_ENABLED=true` and `PUBLIC_URL=https://<domain>`.
3. Verify in **Gemini Developer Mode** and connect via `gemini.google.com → Connectors → + Custom → https://<domain>/mcp`.
4. Test read + write confirmations (`@SplitLedger`) on web and mobile, and check Cloudflare **Security → Analytics → Events** for clean pass-through.
