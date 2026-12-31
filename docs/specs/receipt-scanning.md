# Receipt Scanning & Photo Attachment

## 1. User Flow

1. User opens **Scan Receipt** on desktop or mobile (file picker with `accept="image/jpeg,image/png,image/webp,application/pdf,.pdf" multiple` so both photos and PDFs can be selected).
2. Receipt uploads **always** parse via Gemini automatically (or deterministic local mock mode when `GEMINI_API_KEY` is unset) and always store & attach the receipt file(s) — no opt-in checkbox is required. A compact hint indicates offline mock mode when `GEMINI_API_KEY` is unset.
   - Selecting **2–10 files** presents a staging choice:
     - **One multi-page receipt** (default when any image is present): sends all files in a single Gemini call instructing boundary deduplication across overlapping pages, stores every page, and attaches all of them to one expense via the `expense_attachments` join table (`receipt_uri` stays the primary page for compatibility).
     - **Separate receipts (queue)** (default when all files are PDFs): scans and reviews each file sequentially with **Save & Next**, **Skip**, and **Cancel Queue**.
3. SplitLedger validates and uploads each file through `StorageAdapter`, assigning a scheme-based **`receipt_uri`** (`local://<uuid>.<ext>`; non-`local://` schemes are currently rejected with `422`).
   - Upload validation enforces **10 MiB** max per file, **10 files / 14 MiB** total per multi-page scan (safely within Gemini's inline base64 request cap), JPEG/PNG/WebP (max `10,000 px` per side / `40M` pixels) or safe PDF (`ValidatePDFSafety` rejecting corrupt/oversized/bomb PDFs).
   - By default (`allow_gemini` omitted or `true`), extraction runs via the Gemini **Interactions API** (`v1beta` default, overridable with `GOOGLE_GENAI_API_VERSION`) using **`gemini-3.5-flash-lite`** (overridable with `GEMINI_MODEL`), `store: false` (zero-retention), `thinking_level: "low"`, and a JSON Schema `response_format` (including the group's categories as enum values), or falls back to deterministic local mock mode when `GEMINI_API_KEY` is unset (returning a sample Amazon invoice for `.pdf` uploads). Passing `allow_gemini=false` explicitly skips extraction and returns `parser_mode: "attach_only"`.
   - **Graceful fallback (including Gemini `402` out-of-credits):** If Gemini extraction fails, times out, hits Gemini quota limits, or returns `402 Payment Required` (`payment_required` / `PAYMENT_REQUIRED` when the Gemini API key is out of credits), the server still stores & attaches all uploaded receipt files and returns `201 Created` with `parser_mode: "attach_only"`, empty draft fields (`items: []`), and a warning banner (specifically advising the user to enter details manually and check billing in Google AI Studio on `402`) so the receipt is never lost (client cancellations still return `408` with no orphan blob; storage cap `507` and upload quota `429` still enforce hard limits). Partial storage/DB failures during multi-file upload roll back cleanly with zero orphan blobs.
4. After upload, the form defaults to the **group's default split mode** (`equal`, `percent`, or `shares`) while still populating and saving all extracted **`items[]`**, **`tax_minor`**, and **`tip_minor`** in an editable **Stored Line Items** view for visibility, category rollups, and single-item refunds. Users can switch to **`itemized`** split at any time for per-item assignment and signed proportional pool allocation, or to **`personal`** mode (preserving unassigned `items[]`, `tax_minor`, and `tip_minor` with `$0.00` balance impact).
5. Saving stores the expense with `receipt_uri` / `receipt_uris[]` and optional `items[]`, `tax_minor`, and `tip_minor` across **any** of the 6 split modes. Duplicate detection & in-place replacement inside `ScanReceiptDialog` preserves existing items on `attach_only` replacements (`applyAttachOnlyPatchGuard`) and defaults to keeping existing receipt attachment(s) unless the user opts to replace them. Opening or editing the expense later preserves all attached pages (`receipt_attachments[]`), renders PDFs as download cards (never broken `<img>`), and provides `Prev` / `Next` navigation in the photo lightbox.
6. **Share-to-SplitLedger (Android PWA Web Share Target):** Users can send photos or PDFs straight from Android's PWA Share Sheet (`share_target` → `POST /share-receipt` intercepted in `sw.js` → IndexedDB handoff expiring after 15 minutes). See [share-receipts.md](../share-receipts.md).

---

## 2. Structured Extraction Output

- `GET /api/receipts/config` (authenticated): returns `{ gemini_configured, gemini_model, extraction_mode }`.
- `POST /api/groups/{groupId}/receipts/scan` (`multipart/form-data` with `file` or multiple `files` and optional boolean `allow_gemini`, defaulting to `true`):
  - `attachment_id`, `receipt_uri`, `preview_url`, `content_type`, `size_bytes`, and `attachments[]` (all uploaded pages in order)
  - `merchant` / `suggested_payee` (string — pre-fills the expense's `Payee` input)
  - `suggested_description` (string — currently returned as `""`, reserved for forward compatibility)
  - `date` (`YYYY-MM-DD`, empty string if unreadable)
  - `icon` (single emoji matching merchant type)
  - `suggested_category` (string — auto-suggested using description-first category inference)
  - `suggested_tags[]` (Gemini proposes 1–3 lowercase freeform tags; merged with group merchant history & keyword rules, capped at **5** tags via `maxMergedTags = 5`)
  - `items[]`: `{ name, amount_minor, quantity, category?, allocation_mode? }` (`allocation_mode`: `"assigned"` default or `"proportional"`)
  - `tax_minor`, `tip_minor`, `total_minor`
  - `parser_mode`: `"gemini"`, `"mock"`, or `"attach_only"` (fallback or explicit `allow_gemini=false`)
  - `warnings[]`: explicit notices including:
    - Mock mode indicator when `GEMINI_API_KEY` is unset
    - Graceful manual-entry fallback notice when Gemini fails, times out, hits quota, or returns `402` out-of-credits (pointing to Google AI Studio billing)
    - Dropped negative non-proportional items
    - Mismatch alert whenever `sum(items) + tax_minor + tip_minor != printed total_minor`

### Gemini Prompt & Normalization Rules
- Item-specific discounts fold into that item's `amount_minor`.
- Receipt-wide/cart-wide coupons or discounts emit as **negative** `amount_minor` with `allocation_mode: "proportional"` and empty `category`; receipt-wide fees/shipping/CRV emit as positive `proportional` items.
- Normalization drops negative non-proportional items with a warning, strips `category` on negative proportional items, canonicalizes positive item categories against group categories (collapsing parent matches), and caps items at **200** / quantity at **10,000**.

### Rate Limits, Quotas & Orphan GC
- 20 scans/min/user, max 4 concurrent scans; Gemini quotas shared with PDF fallback (`30/hr/user`, `100/day/user`, `250/day global`); upload quotas (`60/hr/user`, `200 MiB/day/user`); `1 GiB` storage cap (`507`).
- Background orphan attachment GC sweeps every `6h` for flat unreferenced files older than `24h` (see [architecture.md](./architecture.md)).

---

## 3. Stored Line Items & Allocation Math

- Optional `items[]` (with `assigned_user_ids` defaulting to `[]`), `tax_minor`, and `tip_minor` are allowed on **all 6 split modes** (`equal`, `exact`, `percent`, `shares`, `itemized`, `personal`). On `personal` expenses, `assigned_user_ids` **must** remain empty.
- **Strict total equality across all split modes:** Whenever `len(items) > 0`, both backend (`ValidateItemsTotal`) and frontend (`validateNonItemizedReceiptTotal` / `SplitEditor`) enforce `sum(items.amount_minor) + tax_minor + tip_minor == amount_minor`. Discounts, coupons, and fees are represented as `allocation_mode: "proportional"` items (including negative amounts) so the sum matches `amount_minor`.
- Switching an expense's `split_mode` away from `itemized` preserves stored `items[]` unless explicitly cleared (`items: []`, `tax_minor: 0`, `tip_minor: 0`).
- **UI parity (`ScanReceiptDialog` & `SplitEditor`):** Both itemized and non-itemized **Stored Line Items** editors offer `Item` / `Proportional` allocation mode selection, `+ Add Line Item` and `+ Add Discount / Fee` buttons, negative-item category lock (disabled select showing `Spread proportionally`), auto-switching assigned items to `proportional` upon typing `-` or a negative amount with an `aria-live="polite"` announcement, and live multi-category breakdown summary. Non-itemized stored items are also editable in `AddExpenseDialog` and `ItemDetailView` (with **Sync total** and **Clear items** / **Undo clear**).
- On `itemized` splits:
  - Shared `assigned` items divide equally among assigned users (deterministic remainder).
  - Proportional items cannot have `assigned_user_ids`; negative amounts are allowed **only** on `proportional` items and cannot carry an explicit `category`; positive assigned subtotal is required whenever any proportional item exists.
  - The netted proportional pool `tax_minor + tip_minor + sum(proportional items)` allocates in a single pass via **signed largest-remainder rounding** (`AllocateSignedExactWeights`) proportionally to each person's pre-tax assigned subtotal so `sum(owed_minor) == grand_total_minor`. Discounts pushing any member's share `< 0` or total `<= 0` are rejected (`422`).
- Line items remain editable after saving (including post-settlement edits, which trigger the standard adjustment card above affected users' settlement lines).

---

## 4. Post-Creation Attachment Management & Refund Receipt Scanning

1. **Attach-only post-creation management (`allow_gemini=false`):**
   - Existing **non-deleted expenses** always display the **Receipt** section (`ItemDetailReceipts`), even when 0 files are attached. Users can click **Attach Receipt** (0 files) or **+ Add Page** (1–9 files) to upload JPEG/PNG/WebP/PDF files via `POST /api/groups/{groupId}/receipts/scan` with `allow_gemini=false`, then persist the ordered list via `PATCH /api/groups/{groupId}/expenses/{expenseId}` (`receipt_uris[]`). Individual pages can be removed after a confirmation dialog. Amounts, splits, line items, and balances are untouched (attaching/removing on a settled expense creates **0** adjustments).
   - Existing **non-deleted refunds — both open and settled** — display attached receipts in a compact strip with thumbnail lightbox previews, PDF download cards, per-page **Remove** confirmation, and inline **Attach receipt** / **+ Add receipt** file controls directly on the refund card (`ItemDetailRefunds`), calling `POST .../receipts/scan` (`allow_gemini=false`) + `PATCH /api/groups/{groupId}/refunds/{refundId}` (`receipt_uris[]`). Attachment-only edits never modify refund amounts, splits, balances, or `refund_user_snapshots`; no-op `PATCH` calls skip activity log writes.
   - Audit logs record `receipt_count` alongside `receipt_uri`. The UI formats `receipt_count` as page additions/removals (`attached`, `added 1 page (2 total)`, `removed`) and never renders raw `local://...` URIs.
2. **Return receipt scanning during refund creation:**
   - `AddRefundDialog` includes an optional **Return Receipt** uploader/dropzone (`RefundReceiptSection`).
   - Uploading the first file(s) calls `POST /api/groups/{groupId}/expenses/{expenseId}/refunds/scan` (`multipart/form-data`, same 10 MiB/file, 14 MiB/batch, max 10 pages, rate limit, concurrency, upload quota, and `1 GiB` storage cap as expense scans). When `allow_gemini` is omitted/`true`, extraction runs via Gemini Interactions API (`store: false`, `thinking_level: "low"`, JSON Schema constraining `matched_items[].expense_item_id` to refundable parent items) or deterministic mock mode when `GEMINI_API_KEY` is unset. Gemini errors, timeouts, quota hits, and `402` out-of-credits fall back cleanly to `201 Created` with `parser_mode: "attach_only"` and a manual-entry warning banner so the uploaded receipt is preserved.
   - Subsequent **+ Add Page** uploads inside `AddRefundDialog` use `allow_gemini=false` so user edits in the form are not overwritten.
   - Submitting `POST /api/groups/{groupId}/expenses/{expenseId}/refunds` accepts optional `receipt_uri` / `receipt_uris[]` (max 10) and writes `refunds.receipt_uri` and `refund_attachments` atomically inside the creation transaction.
3. **Storage, Security, Backup & MCP Invariants:**
   - Migration `036_refund_receipt_attachments.sql` adds `refunds.receipt_uri` (unique partial index) and `refund_attachments(refund_id, attachment_uri UNIQUE, position, created_at)`.
   - `verifyReceiptURIForEntityTx` enforces group ownership (`403`), existence (`422`), and global exclusivity across both expenses and refunds (`409` on reuse).
   - `GET /api/attachments/{id}` checks `refunds.receipt_uri` and `refund_attachments`, verifying group membership (`403`) **before** revealing whether the refund is soft-deleted (`404`; restores back to `200`).
   - Background `RunAttachmentGC` protects URIs referenced by both active and soft-deleted expenses and refunds, removing only unreferenced orphans older than `24h`.
   - JSON backup exports include the primary `receipt_uri` on both `BackupExpenseDTO` and `BackupRefundDTO` (consistent with existing backup format).
   - MCP tools (`get_expense_detail`, `list_activity_events`, `add_refunds`, `update_refunds`) expose only `has_receipt: bool` on refunds and never expose `receipt_uri`, `receipt_uris`, or `receipt_attachments` (`scrubReceiptURIKey` recursively strips all three keys from history JSON).

