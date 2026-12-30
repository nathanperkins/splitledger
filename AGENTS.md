# AGENTS.md — SplitLedger Contributor & Agent Guide

SplitLedger is a shared expense ledger and installable PWA built with a single-binary Go backend (`chi/v5` + Huma v2 + pure-Go SQLite/`sqlc`), a React 19 + TypeScript + Vite frontend (`web/`), and an optional stateless Remote MCP server (`/mcp` + OAuth 2.1).

## 1. Repository Layout

| Path | Responsibility |
|---|---|
| `cmd/server/` | Binary entrypoint (`main.go`), env config & validation, `--export-openapi`, SPA mount, background workers (attachment GC, reconciliation, push debounce). |
| `internal/api/` | HTTP/Huma handlers, router & middleware, SSE live refresh (`live_refresh.go`), monthly budgets (`budgets.go`), Remote MCP server (`mcp_server.go`, `mcp_*_tools.go`, `mcp_ui/`), quotas & rate limits (`limits.go`). |
| `internal/ledger/` | Pure domain math & invariants: integer `*_minor` money/FX, all 6 split modes (`splits.go`), category allocation (`item_categories.go`), refunds (`refunds.go`), settlement checkpoints (`settlement.go`), duplicates (`duplicates.go`), property tests (`property_test.go`). |
| `internal/db/` | Embedded SQLite migrations (`migrations/001..035_*.sql`), `sqlc` queries (`queries/*.sql`), generated Go package (`sqlc/`). |
| `internal/auth/` | HMAC-SHA256 session cookies, Google OAuth2, OAuth 2.1 + PKCE + DCR for `/mcp`. |
| `internal/bdd/` | Godog `@api` BDD runner and step definitions executing `specs/*.feature` against the HTTP API and SQLite. |
| `internal/receipt/`, `internal/statement/` | Gemini receipt & PDF extractors (`v1beta` Interactions API, `store: false`), local CSV/PDF/Splitwise JSON parsers. |
| `internal/fx/`, `internal/push/`, `internal/reconcile/`, `internal/storage/`, `internal/seed/` | Frankfurter FX cache, Web Push (VAPID), daily data reconciliation worker, `os.Root`-confined local storage, dev demo seeding. |
| `web/src/` | React SPA (`App.tsx`, `components/`, `lib/` offline cache/queue/liveRefresh/splitDraft + `*.test.ts`, `api/client.ts` & generated `api/schema.d.ts`, `styles/`). |
| `web/public/sw.js` | Service Worker: `SHELL_CACHE` (`splitledger-shell-v1`), Web Push + `postMessage` relay, Android Web Share Target (`POST /share-receipt` → IndexedDB). |
| `e2e/` | Playwright Python E2E scripts (`test_*.py`) covering desktop & mobile viewports. |
| `specs/`, `docs/specs/` | Gherkin `.feature` suites (`01`–`09`) and living Markdown specifications (plus `docs/gemini-skills.md`, `docs/deployment.md`). |
| `api/openapi.json` | Generated OpenAPI 3.1 spec exported from Huma routes. |
| `Taskfile.yml`, `deploy/` | `go-task` automation, Docker/Compose/Terraform/Litestream/GCS backup runbooks. |

## 2. Verification Commands

Prefer fast targeted checks while iterating, then run full gates before wrapping up non-trivial changes.

### Fast Targeted Checks
- **Domain math & property tests:** `go test -count=1 ./internal/ledger/...`
- **Targeted API / MCP / auth tests:** `go test -count=1 ./internal/api -run TestName`
- **Godog API BDD suite:** `go test -count=1 ./internal/bdd`
- **Frontend unit tests:** `pnpm --dir web run test` (`node --test 'src/**/*.test.ts'`)
- **Frontend typecheck:** `pnpm --dir web run typecheck` (`tsc --noEmit`)
- **Specs & Markdown link lint:** `python3 scripts/check_specs.py` (or `task check:specs`)
- **Single Playwright E2E test:** `task test:e2e TEST=e2e/test_<name>.py`

### Full Suites (`Taskfile.yml`)
- **All static checks:** `task lint` (`fmt:check`, `vet`, `typecheck`, `check:specs`)
- **All Go + Godog BDD tests (race detector):** `task test` (`go test -race -count=1 ./...`)
- **Full lint + Go suite:** `task check`
- **Production build (`web/dist/` + `bin/splitledger`):** `task build`
- **All Playwright E2E scripts:** `task test:e2e`
- **Local dev servers:** `task dev` (runs `dev:api` with `ENV=development DEV_AUTH=true` + `dev:web`)

## 3. Codegen Workflows

- **`task sqlc`:** Re-run whenever editing `internal/db/migrations/*.sql` or `internal/db/queries/*.sql`. Regenerates `internal/db/sqlc/*.go`; commit the generated files with your SQL changes.
- **`task openapi`:** Re-run whenever adding or modifying Huma routes, inputs, outputs, or DTO schema tags in `internal/api/`. Exports `api/openapi.json` (`go run ./cmd/server --export-openapi api/openapi.json`) and regenerates `web/src/api/schema.d.ts` (`pnpm --dir web run codegen`).

## 4. Non-Negotiable Domain & Security Invariants

1. **Integer minor units (`*_minor`):** Store, compute, and settle all monetary amounts in `int64` minor units (`USD` cents, `JPY` whole yen) — never floats. Allocate splits, taxes, tips, and refunds in exact precision via deterministic largest-remainder rounding (`internal/ledger`).
2. **Per-user settlement-line & zero-sum invariants:** For every group member `U`, open items displayed above `U`'s latest settlement checkpoint must satisfy `OpenCycleNet(U) == LifetimeNet(U)`, and across every group `sum(LifetimeNet(U) for U in group) == 0`.
3. **Strict `ValidateItemsTotal` across all 6 split modes:** Across `equal`, `exact`, `percent`, `shares`, `itemized`, and `personal`, whenever `len(items) > 0`, `sum(items.amount_minor) + tax_minor + tip_minor == amount_minor`. Negative `amount_minor` values are allowed **only** on `allocation_mode: "proportional"` items with empty `assigned_user_ids` and empty `category`.
4. **Fail-closed auth & `DEV_AUTH` guards:** `DEV_AUTH=true` is honored **only** when normalized `ENV` is `development`, `local`, or `test` (`api.IsDevEnv`). In `ENV=production`, startup fails closed if `SESSION_SECRET` is `< 32` bytes or if Google OAuth is configured without `ALLOWED_EMAILS` (unless `ALLOW_ANY_EMAIL=true`). Stub accounts (`is_stub=1`) are always rejected (`403`).
5. **Never leak `receipt_uri` in MCP outputs:** `/mcp` clears session cookies, authenticates strictly via `Authorization: Bearer`, re-checks `ALLOWED_EMAILS` live, and enforces `mcp_window` (`MCP_HISTORY_DAYS` or open cycle) and `ledger:read`/`ledger:write` scopes. MCP tools expose only `has_receipt: bool`, omit `receipt_uri` from all tool schemas/outputs, and `sanitizeMCPHistory` recursively scrubs `receipt_uri` from `before_json`/`after_json` (`internal/api/mcp_window.go`). Receipt binaries stay behind `GET /api/attachments/{id}` with group-membership checks.
6. **Zero-retention statement parsing & draft isolation:** Raw bank/card CSVs and PDFs are parsed strictly in memory (`clear(data)`, `store: false` on Gemini Interactions API) and never touch disk or `StorageAdapter`. Import drafts enforce `draft.owner_user_id == currentUser.id` (`403` for any other user).

## 5. Living Specs & `scripts/check_specs.py`

- Behavior changes start as diffs to `docs/specs/*.md` and `specs/*.feature` alongside implementation.
- `python3 scripts/check_specs.py` validates every `specs/*.feature` file (Gherkin headers, step prefixes, uniform table columns, and tag inheritance), verifies `docs/gemini-skills/*/SKILL.md` vs `docs/gemini-skills.md` parity, and checks root `*.md`, `docs/**/*.md`, `specs/**/*.md`, and `deploy/**/*.md` for broken relative links, `#section` fragment anchors, and forbidden local filesystem paths (`file://`, `/home/`, `/Users/`, Windows drive paths) outside inline backticks.
- Keep living spec counts and descriptions aligned with code (e.g., `/mcp` currently exposes **36 curated tools: 17 read + 19 write**).

## 6. Refactoring & Modularity Awareness

Several existing files remain large monoliths (see `scripts/hygiene_baseline.json` for the complete grandfathered list) — avoid growing them further when adding features or fixing bugs; extract focused modules instead:
- **Hard `>= 1,000`-line freeze:** Any file at or above `1,000` lines is frozen by `scripts/check_hygiene.py` (`HARD_FREEZE_LINES = 1000`). Raising or adding a `file_line_ceilings` entry `>= 1,000` (even with a `"reason"` dict) fails CI (`--base-ref origin/<base_ref>`); split the file into smaller cohesive modules first.
- **Backend (`internal/api/`):** `ledger_tx.go`, `oauth_server.go`, `refunds.go`.
- **Frontend (`web/src/`):** `components/expenses/SplitEditor.tsx`, `components/groups/GroupSettingsView.tsx`.
- Prefer small, self-contained files (`internal/api/budgets.go`, `internal/api/live_refresh.go`, `web/src/lib/*.ts`, focused `web/src/components/*/*.tsx`) with unit tests colocated alongside domain helpers.
