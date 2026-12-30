# SplitLedger Specifications

SplitLedger is a shared expense ledger for households, partners, and small groups. It runs as a responsive **desktop and mobile installable web app (PWA)** covering iPhone, Android, and desktop browsers from a single codebase.

These documents are **living specifications** describing the target design of the system. Executable acceptance criteria live alongside them in [`specs/`](../../specs/).

---

## Core Invariants & Guiding Principles

1. **Integer minor units (`*_minor`):** Monetary amounts are stored and settled in integer ISO 4217 minor units (`int64` cents for `USD`, whole yen for `JPY`). Every row stores a `currency` code (group primary currency `"USD"` or `"JPY"`), and foreign-currency entries persist original amounts and historical FX audit metadata (`original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date`, `fx_source`). Intermediate division (splits, tax/tip/proportional ratios, proportional refunds) runs in exact precision and allocates remainder minor units deterministically via largest-remainder rounding so balances never drift by a penny or yen and never block settlement on phantom fractions.
2. **Per-User Settlement-Line Invariant:** For every member `U` in a group, the signed balance deltas of all open items displayed **above `U`'s latest settlement line** sum strictly to `U`'s exact lifetime net balance:
   ```text
   OpenCycleNet(U) == LifetimeNet(U)
   ```
   Across every group, all member balances sum strictly to zero:
   ```text
   sum(LifetimeNet(U) for U in group) == 0
   ```
3. **Complete Per-Item History:** Selecting an expense from *any* view — open cycle, settlement checkpoint below the line, adjustment card, or linked refund card — opens the unified **Item Detail & History** view containing its complete chronological history (creation, every edit diff, settlement checkpoints crossed, adjustments generated, linked refunds, comments, reactions, soft-deletes, and restores).
4. **Ephemeral Statement Processing + Private Persistent Drafts:** Raw bank/card statements (CSV or PDF) are parsed strictly in memory within the upload request and discarded immediately before the response returns. Only structured candidate rows are saved to a private per-user draft retained indefinitely until explicitly committed or discarded.
5. **Spec-Driven + Layered BDD:** Product behavior changes begin as edits to `docs/specs/*.md` and `specs/*.feature`. Implementation is verified by three complementary test tiers:
   - **Tier 1 — API & Domain BDD (`Godog` in Go):** Executes `@api` scenarios from `specs/*.feature` directly against the HTTP API and SQLite database.
   - **Tier 2 — UI E2E BDD (`Playwright`):** Executes `@ui` and `@mobile` scenarios on desktop (`1280x800`) and mobile (`390x844`) viewports, asserting zero console errors, zero horizontal overflow, accessible native dialogs, and capturing screenshots for visual review.
   - **Tier 3 — Property-Based Ledger Invariant Tests:** Runs randomized sequences of expenses, splits, edits, double edits, deletes, restores, pending/confirmed refunds, and partial/full settlements across 2–4 person groups, asserting the zero-sum, cent-conservation, and per-user settlement-line invariants after every step.

---

## Specification Index

| Domain | Spec Document | Feature File(s) |
|---|---|---|
| Architecture, Storage, AI Model, Auth, Live Refresh & PWA | [architecture.md](./architecture.md) | [07_auth_groups_and_security.feature](../../specs/07_auth_groups_and_security.feature) |
| Expenses, Default Splits, Tags, Reactions, Settlement Lines & Venmo | [ledger-and-settlements.md](./ledger-and-settlements.md) | [01_expenses_and_splits.feature](../../specs/01_expenses_and_splits.feature), [02_settlement_lines_and_edits.feature](../../specs/02_settlement_lines_and_edits.feature), [06_venmo_recurring_spending_push.feature](../../specs/06_venmo_recurring_spending_push.feature) |
| Linked Refunds | [refunds.md](./refunds.md) | [03_refunds.feature](../../specs/03_refunds.feature) |
| AI Itemized Receipt Scanning | [receipt-scanning.md](./receipt-scanning.md) | [04_receipt_scanning.feature](../../specs/04_receipt_scanning.feature) |
| Ephemeral Statement Import & Private Drafts | [statement-import.md](./statement-import.md) | [05_statement_import_drafts.feature](../../specs/05_statement_import_drafts.feature) |
| Net Spending, Monthly Budgets, Recurring Bills, Export & Web Push | [analytics-recurring-notifications.md](./analytics-recurring-notifications.md) | [06_venmo_recurring_spending_push.feature](../../specs/06_venmo_recurring_spending_push.feature) |
| Multi-Currency & Historical FX Conversion | [multi-currency-fx.md](./multi-currency-fx.md) | [08_multi_currency_fx.feature](../../specs/08_multi_currency_fx.feature) |
| Remote MCP Server & Gemini Connected Apps | [mcp-integration.md](./mcp-integration.md) | [09_mcp_integration.feature](../../specs/09_mcp_integration.feature) |

---

## Phased Delivery Plan

| Phase | Scope | Feature Files |
|---|---|---|
| **Phase 1 — Core Ledger & Settlement Lines** | Expenses, group default splits, all 6 split modes (including `personal`), proportional & negative line items, freeform tags/metadata & auto-tagging, exclusive categories with default emoji icons & per-item category overrides, arbitrary emoji reactions, complete per-item history, soft-delete/undo, tag/search filtering, per-user settlement lines, post-settlement adjustment cards, Venmo settle-up, Google OAuth + dev switcher. | `01`, `02`, `06` (Venmo), `07` |
| **Phase 2 — Linked Refunds & Analytics** | Linked full/proportional/custom/items refunds, non-payer recipients, pending vs. confirmed refunds, multi-period & tag-based net spending (slices, insights, heatmap, wrapped, trends), optional monthly category budgets with pace indicators & 80%/100% Web Push alerts, multi-cadence recurring bills, Splitwise import, CSV/JSON export. | `03`, `06` (Recurring/Spending/Export) |
| **Phase 3 — AI Receipt Scanning & Push** | Camera/upload receipt photos & PDFs via `receipt_uri` / `expense_attachments`, Gemini itemized OCR + offline mock mode + graceful `402` out-of-credits fallback, proportional fees/discounts, personal mode item preservation, AI-suggested tags, debounced PWA Web Push notifications, SSE live refresh, offline read-only cache & idempotent expense queue. | `04`, `06` (Web Push) |
| **Phase 4 — Ephemeral Statement Import & Drafts** | In-memory CSV (USAA, Citi, US Bank, Bilt, Splitwise, generic) and privacy-first PDF parsing, automatic transient Gemini PDF fallback (with `402` out-of-credits surfacing), duplicate & refund matching, private persistent drafts. | `05` |
| **Phase 5 — Multi-Currency & Historical FX** | Group primary currency (`USD`/`JPY`), cached Frankfurter v2 historical FX conversion, manual rate overrides, Venmo USD-only guard, Splitwise JSON `JPY` import, and currency-aware UI/exports. | `08` |
| **Phase 6 — Remote MCP Server & Gemini Connected Apps** | Opt-in stateless Streamable HTTP `/mcp` server (36 curated tools: 17 read + 19 write, 6 inline `ui://` cards), OAuth 2.1 + PKCE + RFC 7591 DCR (Google redirect URI allowlist; non-rotating refresh tokens for confidential clients, rotating for public clients), scoped read/write tools with `destructiveHint`, duplicate guard, AI agent provenance marking, and Connected AI Apps management UI/API. | `09` |
