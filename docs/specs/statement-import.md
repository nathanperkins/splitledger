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

Handles UTF-8 BOM, currency symbols, commas, parenthesized negatives `($12.34)`, and common date formats (`YYYY-MM-DD`, `MM/DD/YYYY`, `MM/DD/YY`). Automatically skips credit-card autopay and bill-payment rows (e.g., *AUTOPAY PAYMENT - THANK YOU*).

### 2.2 PDF Parsing (Privacy-First + Explicit Per-Upload Opt-In)
1. **Default (local only):** Attempts local PDF text extraction and structured row detection without sending any data off-server.
2. **Optional transient AI fallback:** Each upload includes an explicit, **unchecked-by-default** toggle: *"Allow sending this PDF transiently to Gemini if local parsing cannot read it."*
   - When unchecked: PDF bytes never leave the server; if local extraction cannot parse rows cleanly, the UI explains the option to retry with opt-in enabled.
   - When checked: PDF bytes are sent strictly in memory to **`gemini-flash-latest`** (overridable via `GEMINI_MODEL`) using a typed JSON `ResponseSchema`, then immediately discarded.

---

## 3. Duplicate Detection, Refund Matching & Auto-Tagging

- **Shared universal engine:** Statement imports reuse the same merchant normalization, fingerprinting, and duplicate matching engine used by single manual expense entry and receipt scanning (see [ledger-and-settlements.md](./ledger-and-settlements.md)).
- **Merchant normalization & fingerprint:** Lowercases text, strips card/processor prefixes (`POS`, `SQ *`, `TST*`, `PAYPAL *`, `AMZN MKTP US`, `DEBIT CARD`, `PURCHASE`, `CHECKCARD`, `ACH`), store numbers (`#0421`, `store 12`, `store #12`), apostrophes, and punctuation noise (preserving Unicode letters/digits), expands common abbreviations (`whse` → `wholesale`, `wholefds` → `whole foods`, `mkt` → `market`, `mktp` → `marketplace`, `tjs` / `trader joes` → `trader joe`, `amzn` → `amazon`), and computes `sha256(date|amount_cents|normalized_merchant)`.
- **Duplicate detection:** Flags a candidate expense or statement row (and defaults imported rows **unchecked**; warns non-blockingly in single-entry and receipt-scan dialogs) when either:
  - Its non-empty `fingerprint` matches an active expense's non-empty `import_fingerprint` (`exact_fingerprint`), or
  - An active expense has the exact same `amount_cents` and date within `±3` days regardless of description/merchant — classified as `similar_expense` when normalized merchant **overlap coefficient** `|A ∩ B| / min(|A|, |B|) >= 0.4`, or `same_amount_date` otherwise.
- **Matches are ranked strongest first:** `exact_fingerprint` → `similar_expense` → `same_amount_date`, then smallest `|day_diff|`, highest `overlap_score`, newest `expense_date`, and ascending `expense_id`.
- **Refund detection:** Positive credits / return rows flag `is_refund = true` and suggest the best matching parent expense (overlap coefficient `|A ∩ B| / min(|A|, |B|) >= 0.4`, `amount_cents <= parent`, within `-3..+60` days).
- **Auto-tagging & default split:** Each candidate row receives auto-suggested `tags[]` (from group merchant history including overlap fallback, local keyword rules, or opt-in AI extraction) and inherits the target group's **default split** unless edited in the draft.

---

## 4. Private Persistent Drafts

- Scoped strictly to `owner_user_id`: any request from another user — including a partner in the same group — returns `403 Forbidden`.
- Persists **indefinitely** across page reloads and sessions (no automatic expiration) until the owner explicitly commits or discards rows.
- Supported draft actions:
  - Edit payee, description (at least one non-empty), date, amount, tags, multi-pair key/value `metadata` (with group metadata-key autocomplete, up to 30 validated entries), paid-by, split mode/shares, or override duplicate checkboxes.
  - Opt in per duplicate non-refund row via a **Replace existing** checkbox (`replace_existing`, defaulted unchecked) to update `replace_expense_id` in place on commit — preserving its `id`, `comments`, `reactions`, `refunds`, `receipt_uri`, `icon`, `activity_logs`, curated category, existing `metadata` (merging any non-empty metadata added on the draft row without wiping untouched keys), and existing splits/items (when split mode is `default` and compatible) while reconciling post-settlement adjustments atomically inside the commit transaction. Committing a batch containing replacements opens a confirmation modal summarizing new expenses, replacements, and refunds. Rejects `replace_existing` on refund rows (`422`), invalid/cross-group targets (`422`), duplicate replacement targets in one commit (`422`), merged metadata exceeding 30 entries (`422`), or missing/deleted targets at commit time (`409`).
  - Link refund rows to an existing parent expense (or import as standalone credit).
  - Commit selected rows (partial commit supported; remaining uncommitted rows stay in the draft).
  - Discard individual rows or the entire draft.

### Target Schema
- `import_drafts(id, owner_user_id, target_group_id, source, parser_mode, created_at, updated_at)`
- `import_draft_rows(id, draft_id, row_date, payee, description, amount_cents, is_refund, tags_json, metadata_json, paid_by_user_id, split_mode, split_config_json, fingerprint, duplicate_of_expense_id, duplicate_reason, replace_existing, replace_expense_id, suggested_parent_expense_id, selected, committed_at)`
