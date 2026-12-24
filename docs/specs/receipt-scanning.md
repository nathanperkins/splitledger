# Receipt Scanning & Photo Attachment

## 1. User Flow

1. User opens **Scan Receipt** on desktop (file picker) or mobile (native camera capture via `accept="image/jpeg,image/png,image/webp" capture="environment"`).
2. An explicit **`Parse receipt with Gemini`** checkbox sits above the dropzone, **unchecked by default** (matching PDF statement import privacy posture), and clearly indicates whether the server has Gemini configured (`gemini-flash-latest`), runs in deterministic offline mock mode, or will attach the photo only.
3. SplitLedger validates and uploads the image through `StorageAdapter`, assigning a scheme-based **`receipt_uri`** (`local://<uuid>.<ext>` locally, `gs://...` or `s3://...` in cloud).
   - When `allow_gemini` is `false` or omitted, no extraction runs — the endpoint returns `parser_mode: "attach_only"` with empty draft fields and `items: []`.
   - When `allow_gemini` is `true`, extraction runs via **`gemini-flash-latest`** (overridable with `GEMINI_MODEL`) using a typed JSON `ResponseSchema`, or falls back to deterministic local mock mode when `GEMINI_API_KEY` is unset.
4. After upload, the form defaults to the **group's default split mode** (`equal`, `percent`, or `shares`) while still populating and saving all extracted **`items[]`**, **`tax_cents`**, and **`tip_cents`** for visibility and single-item refunds. Users can switch to **`itemized`** split at any time for per-item assignment and proportional tax & tip allocation.
5. Saving stores the expense with `receipt_uri` and optional `items[]`, `tax_cents`, and `tip_cents` across **any** split mode. Opening or editing the expense later preserves the original photo and line-item structure.

---

## 2. Structured Extraction Output

- `GET /api/receipts/config` (authenticated): returns `{ gemini_configured, gemini_model, extraction_mode }`.
- `POST /api/groups/{groupId}/receipts/scan` (`multipart/form-data` with `file` and optional boolean `allow_gemini`, defaulting to `false`):
  - `merchant` / `suggested_payee` (string — pre-fills the expense's `Payee` input)
  - `suggested_description` (string — optional memo/purpose pre-fill alongside `Payee`)
  - `date` (`YYYY-MM-DD`, empty string if unreadable)
  - `icon` (single emoji matching merchant type)
  - `suggested_category` (string — auto-suggested using description-first category inference)
  - `suggested_tags[]` (1–3 lowercase freeform tags, merged with group merchant history & keyword rules)
  - `items[]`: `{ name, amount_cents, quantity }`
  - `tax_cents`, `tip_cents`, `total_cents`
  - `parser_mode`: `"attach_only"`, `"gemini"`, or `"mock"`
  - `warnings[]`: explicit notices including:
    - Mock mode indicator when `GEMINI_API_KEY` is unset and `allow_gemini=true`
    - Mismatch alert whenever `sum(items) + tax_cents + tip_cents != printed total_cents`

---

## 3. Stored Line Items & Allocation Math

- Optional `items[]` (with `assigned_user_ids` defaulting to `[]`), `tax_cents`, and `tip_cents` are allowed on **any** split mode (`equal`, `exact`, `percent`, `shares`, `itemized`).
- On non-itemized splits, `sum(items) + tax_cents + tip_cents` may differ from `amount_cents` (e.g., discounts, coupons, or fees) without blocking save, and switching an expense's `split_mode` away from `itemized` preserves stored `items[]` unless explicitly cleared (`items: []`).
- On `itemized` splits:
  - Shared items divide equally among assigned users (deterministic cent remainder).
  - Tax and tip allocate strictly proportionally to each person's pre-tax subtotal using largest-remainder rounding so `sum(owed_cents) == grand_total_cents`.
- Line items remain editable after saving (including post-settlement edits, which trigger the standard adjustment card above affected users' settlement lines).
