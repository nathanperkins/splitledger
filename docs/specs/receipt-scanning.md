# AI Itemized Receipt Scanning

## 1. User Flow

1. User taps **Scan Receipt** on desktop (file picker) or mobile (native camera capture via `accept="image/*" capture="environment"`).
2. SplitLedger uploads the image through `StorageAdapter`, assigning a scheme-based **`receipt_uri`** (`local://<uuid>.<ext>` locally, `gs://...` or `s3://...` in cloud).
3. Extraction runs via **`gemini-flash-latest`** (overridable with `GEMINI_MODEL`) using a typed JSON `ResponseSchema`, or falls back to deterministic local mock mode when `GEMINI_API_KEY` is unset.
4. User reviews the photo side-by-side with extracted line items, edits any price/name/tax/tip/date/tags, taps person chips to assign individual or shared items, and inspects the live proportional tax & tip preview.
5. Saving creates a standard `itemized` expense storing `receipt_uri`, line items, tax, tip, and suggested tags. Opening or editing the expense later preserves the original photo and line-item structure.

---

## 2. Structured Extraction Output

- `merchant` / `suggested_payee` (string — pre-fills the expense's `Payee` input)
- `suggested_description` (string — optional memo/purpose pre-fill alongside `Payee`)
- `date` (`YYYY-MM-DD`, empty string if unreadable)
- `icon` (single emoji matching merchant type)
- `suggested_category` (string — auto-suggested using description-first category inference)
- `suggested_tags[]` (1–3 lowercase freeform tags, merged with group merchant history & keyword rules)
- `items[]`: `{ name, amount_cents, quantity }`
- `tax_cents`, `tip_cents`, `total_cents`
- `parser_mode`: `"gemini"` or `"mock"`
- `warnings[]`: explicit notices including:
  - Mock mode indicator when `GEMINI_API_KEY` is unset
  - Mismatch alert whenever `sum(items) + tax_cents + tip_cents != printed total_cents`

---

## 3. Allocation & Math

- Shared items divide equally among assigned users (deterministic cent remainder).
- Tax and tip allocate strictly proportionally to each person's pre-tax subtotal using largest-remainder rounding so `sum(owed_cents) == grand_total_cents`.
- Line items remain editable after saving (including post-settlement edits, which trigger the standard adjustment card above affected users' settlement lines).
