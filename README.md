# SplitLedger

A shared expense ledger for splitting bills and settling up cleanly — featuring **linked full-order and itemized refunds**, **AI itemized receipt scanning** (with proportional fees/discounts and personal receipt items), **ephemeral statement imports with private drafts** (including multi-currency Splitwise JSON), **multi-currency (`USD`/`JPY`) historical FX conversion**, **exclusive categories with per-item category overrides**, **Venmo settle-up**, **multi-cadence recurring bills** (`weekly`/`biweekly`/`monthly`/`quarterly`/`yearly`), **tag- & category-based net spending with trends**, **Web Push PWA notifications**, and **Remote MCP / Gemini Connected Apps**.

Designed as a responsive desktop and mobile installable web app (PWA) powered by a Go + SQLite backend and a React + TypeScript frontend.

## Living Specifications & BDD Suite

Product behavior is developed spec-first: changes begin as diffs to [`docs/specs/`](./docs/specs/README.md) and [`specs/`](./specs/) before implementation.

- **Specifications:** [`docs/specs/README.md`](./docs/specs/README.md)
  - [Architecture, Security & Platform](./docs/specs/architecture.md)
  - [Ledger, Splits, Tags, Reactions & Settlement Lines](./docs/specs/ledger-and-settlements.md)
  - [Linked Refunds](./docs/specs/refunds.md)
  - [AI Itemized Receipt Scanning](./docs/specs/receipt-scanning.md)
  - [Ephemeral Statement Import & Private Drafts](./docs/specs/statement-import.md)
  - [Net Spending, Recurring Bills, Export & Web Push](./docs/specs/analytics-recurring-notifications.md)
  - [Multi-Currency & Historical FX Conversion](./docs/specs/multi-currency-fx.md)
  - [Remote MCP Server & Gemini Connected Apps](./docs/specs/mcp-integration.md)
- **Executable BDD Scenarios (`specs/`):**
  - [`01_expenses_and_splits.feature`](./specs/01_expenses_and_splits.feature)
  - [`02_settlement_lines_and_edits.feature`](./specs/02_settlement_lines_and_edits.feature)
  - [`03_refunds.feature`](./specs/03_refunds.feature)
  - [`04_receipt_scanning.feature`](./specs/04_receipt_scanning.feature)
  - [`05_statement_import_drafts.feature`](./specs/05_statement_import_drafts.feature)
  - [`06_venmo_recurring_spending_push.feature`](./specs/06_venmo_recurring_spending_push.feature)
  - [`07_auth_groups_and_security.feature`](./specs/07_auth_groups_and_security.feature)
  - [`08_multi_currency_fx.feature`](./specs/08_multi_currency_fx.feature)
  - [`09_mcp_integration.feature`](./specs/09_mcp_integration.feature)

## Task Runner (`Taskfile.yml`)

This repository uses [go-task](https://taskfile.dev/) via [`Taskfile.yml`](./Taskfile.yml). Run `task --list` to see all available tasks:

- **Setup & Codegen:** `task setup`, `task sqlc`, `task openapi`
- **Local Dev & Build:** `task dev` (`dev:api` + `dev:web`), `task build`, `task run`, `task clean`
- **Lint & Tests:** `task lint`, `task test`, `task test:e2e`, `task check`
- **Database (`SQLite`):** `task db:backup`, `task db:restore`, `task db:check`, `task db:shell`, `task db:reset` (override path with `DB_PATH=...`)
- **Secrets:** `task secrets:session`, `task secrets:vapid`
- **Terraform & Production Deployment:** `tf:bootstrap`, `tf:init`, `tf:plan`, `tf:apply`, `tf:output`, `deploy`, `deploy:push-image`, `deploy:sync-compose`, `deploy:env`, `deploy:update`, `deploy:rollback`, `deploy:status`, `deploy:logs`, `deploy:cloud-logs`, `deploy:restart`, `deploy:ssh`, `deploy:verify`, `deploy:verify-restore`

## Deployment

See the [Deployment Guide](./docs/deployment.md) for running SplitLedger on a **$0/month Always Free GCP `e2-micro` VM** with Terraform (GCS remote state), IPv6-only networking behind Cloudflare Tunnel, `ALLOWED_EMAILS` sign-in allowlisting, optional Cloud Logging via Docker `gcplogs` + `roles/logging.logWriter`, continuous GCS backups via Litestream, daily tiered GFS SQLite snapshots (`30d`/`90d`/`365d`), and 15-minute receipt/avatar attachment GCS rsync.

## Gemini Integration (MCP & Skills)

See [Gemini Skills for `@SplitLedger`](./docs/gemini-skills.md) for reusable workflow templates and setup steps paired with the [Remote MCP Server & Gemini Connected Apps](./docs/specs/mcp-integration.md) integration.
