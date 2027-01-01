# Ephemeral Statement Import & Private Drafts

## 1. Zero-Retention Guarantee

Uploaded bank and credit card statement files (CSV or PDF) are processed **strictly in memory** inside the upload HTTP request and discarded immediately before the response returns. Raw statement bytes are **never** written to disk, `StorageAdapter`, database blobs, or application logs.

Only normalized candidate transaction rows are persisted — inside a **private per-user draft** that stays invisible to all other users until committed or discarded.

---

## 2. Parsing Pipeline

### 2.1 CSV Parsing (100% Local)
Auto-detects and parses:
- **USAA**
- **Citi**
- **US Bank**
- **Bilt**
- **Splitwise** (historical expense export)
- **Generic** CSVs (`Date`, `Description`, `Amount` or `Debit`/`Credit`)

Handles UTF-8 BOM, currency symbols, commas, parenthesized negatives `($12.34)`, and common date formats (`YYYY-MM-DD`, `MM/DD/YYYY`, `MM/DD/YY`). Automatically skips credit-card autopay and bill-payment rows (e.g., *AUTOPAY PAYMENT - THANK YOU*), Citi `Pending` rows, and non-USD rows; extracts bank metadata (`raw_merchant`, MCC, etc.) and `category_hint`; caps parsed CSV/PDF rows at **1,000**.

### 2.2 PDF Parsing (Local First + Automatic Transient Gemini Fallback)
1. **Local text extraction first:** Attempts fast pure-Go local PDF text extraction and structured row detection without sending any data off-server.
2. **Automatic transient AI fallback:** When local extraction yields zero valid transactions (e.g., scanned/image PDFs), the backend automatically sends the PDF bytes strictly in memory via the Gemini **Interactions API** (`v1beta` default, `store: false`, `thinking_level: "low"`, JSON Schema `response_format`) to **`gemini-3.5-flash-lite`** (overridable via `GEMINI_MODEL`), then immediately discards them — no checkbox or retry toggle required in the UI. Decompression bombs are always rejected with `422` and never forwarded to Gemini. Shares the Gemini quota (`30/hr/user`, `100/day/user`, `250/day global`, charged only when local extraction fails), and falls back to `parser_mode: "mock_pdf"` with a warning when `GEMINI_API_KEY` is unset. If Gemini returns `402 Payment Required` (`payment_required` / `PAYMENT_REQUIRED`, out of credits), the endpoint rejects the import with `402 Payment Required` (`code: "gemini_credits_exhausted"`) instructing the user to add credits or check billing in Google AI Studio without saving a draft. (API callers may still pass `allow_gemini_pdf=false` explicitly to disable fallback.)

### 2.3 Splitwise JSON Export Import (100% Local + Historical FX)
1. **Inspect step:** Uploads the Splitwise JSON export strictly in memory (up to 20 MiB) to discover groups (plus a synthetic non-group expenses scope with per-friend breakdowns), `currency_counts` per group and `target_group_currency`, member directories, date bounds, latest settlement dates, skipped deleted/unsupported-currency counts (`skipped_non_usd_count` / `skipped.non_usd` retained for compatibility), case-insensitive email/name mapping suggestions against active non-stub group members, and whether the target group already has recorded history.
2. **Member mapping & placeholder users:** Each Splitwise member maps to an existing group member, creates a non-loginable placeholder user (`is_stub = 1`, synthetic non-routable email `stub+<id>@stub.splitledger.local`, `google_sub = NULL`), or skips/excludes rows touching that user. Placeholder users cannot authenticate via session cookies, Google OAuth, or dev sign-in, are excluded from dev-user listings, join `group_members` only when referenced rows are committed, and are automatically cleaned up when an uncommitted draft or row referencing them is discarded.
3. **Date filtering, multi-currency FX, settlements & opening balances:** Supports optional `from`/`to` dates with a quick *"Since last Splitwise settlement"* preset, friend filtering for non-group expenses, multi-currency `USD` and `JPY` conversion via `FXResolver` (preserving `original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date`, `fx_source`, and enforcing Venmo-in-USD only), optional historical settlement inclusion (inverting Splitwise's debt-reversal `repayments` direction and mapping `transaction_method` to `venmo`/`zelle`/`cash`/`bank`), and optional opening balance carry-forward rows synthesized via exact debt simplification so post-import net balances match Splitwise to the penny. When a non-payment Splitwise row omits `users`, infers the single payer (`repayments[].to`) and exact owed shares (`repayments[].from`, with `cost - sum(repayments)` assigned to the payer) provided all repayments share one `to` recipient and do not exceed `cost`. Skips deleted rows, unsupported currencies (outside `USD`/`JPY`), non-positive/round-to-zero amounts, excluded-user rows, rows missing both `users` and `repayments`, and genuine multi-payer/ambiguous rows (with explicit per-row warnings); ignores Splitwise `repeats` flags; preserves `details` as initial comments on expenses, notes on settlements, and `source_created_at`/`source_updated_at` (recording `imported_at` metadata when source timestamps are preserved); records `splitwise_id` and `splitwise_tx_id` metadata; caps parsed output at 5,000 rows.

### 2.4 Upload Limits & Quotas
- CSV/PDF upload cap: **10 MiB** (Splitwise JSON: **20 MiB**), **20 parses/min/user**, max **4** concurrent parses, max **20** active drafts per user (`maxActiveImportDraftsPerUser`).

---

## 3. Duplicate Detection, Refund Matching & Auto-Tagging

- **Shared universal engine:** Statement imports reuse the same merchant normalization, fingerprinting, and duplicate matching engine used by single manual expense entry and receipt scanning (see [ledger-and-settlements.md](./ledger-and-settlements.md)).
- **Merchant normalization & fingerprint:** Lowercases text, strips card/processor prefixes (`POS`, `SQ *`, `TST*`, `PAYPAL *`, `AMZN MKTP US`, `DEBIT CARD`, `PURCHASE`, `CHECKCARD`, `ACH`), store numbers (`#0421`, `store 12`, `store #12`), apostrophes, and punctuation noise (preserving Unicode letters/digits), expands common abbreviations (`whse` → `wholesale`, `wholefds` → `whole foods`, `mkt` → `market`, `mktp` → `marketplace`, `tjs` / `trader joes` → `trader joe`, `amzn` → `amazon`), and computes `sha256(date|amount_minor|normalized_merchant)`.
- **Duplicate detection:** Flags a candidate expense or statement row (and defaults imported rows **unchecked**; warns non-blockingly in single-entry and receipt-scan dialogs) when either:
  - Its non-empty `fingerprint` matches an active expense's non-empty `import_fingerprint` (`exact_fingerprint`), or
  - An active expense has the exact same `amount_minor` and date within `±3` days regardless of description/merchant — classified as `similar_expense` when normalized merchant **overlap coefficient** `|A ∩ B| / min(|A|, |B|) >= 0.4`, or `same_amount_date` otherwise.
- **Settlement duplicate detection:** Flags candidate settlement rows matching an existing settlement's `(from_user_id, to_user_id, amount_minor, settled_date)` as `existing_settlement` and defaults them **unchecked**.
- **Matches are ranked strongest first:** `exact_fingerprint` → `similar_expense` → `same_amount_date`, then smallest `|day_diff|`, highest `overlap_score`, newest `expense_date`, and ascending `expense_id`.
- **Refund detection:** Positive credits / return rows flag `is_refund = true` and suggest the best matching parent expense (overlap coefficient `|A ∩ B| / min(|A|, |B|) >= 0.4`, `amount_minor <= parent`, within `-3..+60` days).
- **Auto-tagging & default split:** Each candidate row receives auto-suggested `tags[]` (from group merchant history including overlap fallback, local keyword rules, or automatic AI fallback extraction) and inherits the target group's **default split** unless edited in the draft (Splitwise JSON expenses preserve exact per-member shares).

---

## 4. Private Persistent Drafts

- Scoped strictly to `owner_user_id`: any request from another user — including a partner in the same group — returns `403 Forbidden`.
- Persists **indefinitely** across page reloads and sessions (no automatic expiration) until the owner explicitly commits or discards rows.
- Scalable review UI supports compact summary rows (auto-enabled above 25 rows with a Compact / Detailed toggle), filter chips (`All`, `Expenses`, `Settlements`, `Duplicates`), bulk selection actions (`Select all`, `Deselect all`, `Deselect duplicates`), and pagination (`50` rows per page).
- Supported draft actions:
  - Edit payee, description (with group payee/description autocomplete and payee-paired description prioritization; at least one non-empty), date, amount, exclusive `category`, tags, multi-pair key/value `metadata` (with group metadata-key autocomplete, up to 30 validated entries), notes, paid-by, settlement recipient/method, split mode (`default`, `equal`, `exact`, `percent`, `shares`, `personal`) & shares, or override duplicate checkboxes.
  - Opt in per duplicate non-refund, non-settlement row via a **Replace existing** checkbox (`replace_existing`, defaulted unchecked) to update `replace_expense_id` in place on commit — preserving its `id`, `comments`, `reactions`, `refunds`, `receipt_uri`, `icon`, `activity_logs`, curated category, existing `payee`/`description` when omitted on the row, existing `metadata` (merging any non-empty metadata added on the draft row without wiping untouched keys), and merging non-empty tags (capped at 20). For split/items compatibility: if `existing.split_mode == "itemized"` and `amount_minor` changes, it switches to the group default split; if a non-itemized expense has stored `items[]` and `amount_minor` changes, `ValidateItemsTotal` rejects the replacement with `422`. Committing a batch containing replacements, settlements, or Splitwise JSON imports opens a confirmation modal summarizing counts, balance reconciliation, pending placeholder members, and existing-group safety reminders. Rejects `replace_existing` on refund/settlement rows (`422`), invalid/cross-group targets (`422`), duplicate replacement targets in one commit (`422`), merged metadata exceeding 30 entries (`422`), or missing/deleted targets at commit time (`409`).
  - Link refund rows to an existing parent expense.
  - Commit selected rows atomically (enrolling referenced placeholder users in `group_members`, committing replacements first, ordering remaining rows chronologically when settlements are present so historical settlement lines stamp checkpoints accurately, and queuing a single debounced summary Web Push notification to partners; partial commit supported).
  - Inspect committed rows via `GET /api/groups/{groupId}/import-batches/{draftId}/items` (paginated audit view).
  - Discard individual rows or the entire draft (automatically cleaning up orphaned placeholder users).

### Target Schema
- `users(..., is_stub)`
- `import_drafts(id, owner_user_id, target_group_id, source, parser_mode, filename_hint, warnings_json, created_at, updated_at)`
- `import_draft_rows(id, draft_id, row_index, row_date, payee, description, category, amount_minor, currency, original_amount_minor, original_currency, fx_rate, fx_rate_date, fx_source, is_refund, is_settlement, settlement_to_user_id, settlement_method, note, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json, fingerprint, duplicate_of_expense_id, duplicate_reason, replace_existing, replace_expense_id, suggested_parent_expense_id, selected, source_created_at, source_updated_at, committed_at, committed_expense_id, committed_refund_id, committed_settlement_id)`
