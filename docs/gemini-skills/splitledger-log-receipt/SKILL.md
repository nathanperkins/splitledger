---
name: splitledger-log-receipt
description: Extract merchant, date, line items, tax, and tip from a pasted receipt photo, ask for split assignments, check for duplicate expenses in SplitLedger, and log or prepare the entry cleanly.
---

# SplitLedger Log a Receipt Photo

Turn a receipt photo pasted into Gemini into a verified, duplicate-checked SplitLedger expense.

## Workflow

1. **Extract receipt fields from the image**
   - Read and present:
     - `payee` (merchant name)
     - `date` (`YYYY-MM-DD`)
     - `currency` (e.g. `USD`, `JPY`)
     - `items[]` (each line item `name`, `quantity`, and decimal `amount` as the **line total**, not unit price; represent coupons/discounts or shared fees with `allocation_mode: "proportional"` — signed negative decimal `amount` is allowed on `proportional` items only, omitting `assigned_to` and `category`)
     - `tax` (decimal string)
     - `tip` (decimal string)
     - Total `amount` (human-readable decimal string such as `"42.50"` for USD or `"1500"` JPY; never convert to cents/minor units)
     - `metadata`: if an order or invoice number is printed on the receipt, capture it as `{"order_id": "..."}`
   - If any number, date, or line item is blurry or ambiguous, highlight it and ask the user to confirm before proceeding.

2. **Resolve group, payer, and split assignments**
   - Call `list_groups` to list the user's groups (`id`, `name`, `primary_currency`, `default_split`, `categories`, `category_icons`, `members`, `url`).
   - Ask the user (in one concise prompt) to confirm or choose:
     - Target **group**
     - **Who paid** (`paid_by` — `"me"`/`"self"` resolves to the caller when specifying `paid_by` or assignments)
     - **Split mode / assignments**: group default split, `equal`, `exact`, `percent`, `shares`, `personal` (100% owed by the payer; optional receipt `items[]`, `tax`, and `tip` are allowed without `assigned_to`), or `itemized` assignment of each extracted line item to specific members (noting that `items[]`, `tax`, and `tip` are group-currency only, and tax/tip are split proportionally across items).
     - Optional **category** (from the group's `categories`; if existing configured categories are too generic for this purchase, propose a specific new category name and emoji icon — and offer to add it via `update_group_categories` if `ledger:write` is granted), **tags**, and `metadata` (`{"order_id": "..."}` when present).

3. **Check for duplicates and dry-run validate**
   - Once you have `group_id`, `date`, `amount`, and `payee`, call `check_duplicate_expenses` with `candidates: [{ date, amount, currency, payee, order_id? }]` (foreign-currency debits are matched against `original_amount_minor`/`original_currency` and `order_id`).
   - For itemized receipts, negative `proportional` discounts, or foreign-currency entries, call `preview_mutations` (`group_id`, `add_expenses: [...]`) to validate line-item totals, compute exact per-member splits, category breakdown, read-only FX conversion, and duplicate warnings without writing to the ledger.
   - If `summary.with_matches > 0` (or any entry in `results[]` has `has_matches: true` / `status: "possible_duplicate"`), show every returned match (including `{ "outside_mcp_window": true }` if a match falls outside the MCP visibility window) and ask whether to continue, update an existing entry, or cancel.

4. **Log the expense (or hand off for read-only connections)**
   - **If write tools (`add_expenses`, `update_expenses`, `update_group_categories`) are available (`ledger:write` scope granted):**
     - Summarize the final payload (`group`, `payee`, `date`, `amount`, `currency`, `paid_by`, `split_mode` / itemized `items[]` + `tax` + `tip`, `category`, `tags`, `metadata`) and ask for explicit confirmation before calling `update_group_categories` (if adding a proposed new category) or `add_expenses` (or `update_expenses` if enriching an existing expense — when calling `update_expenses` on an expense with active items-mode refunds, always preserve each existing `item.id` so refund line-item links remain intact).
     - After calling `add_expenses` or `update_expenses`, **always check `isError`, top-level `status`, and `summary`** before confirming:
       - Never tell the user items were saved when `isError` is `true` or `status` is `failed`, `possible_duplicate`, `outside_mcp_window`, or `partial_failure`.
       - On `partial_failure`, report per-item results clearly and **never retry items that already succeeded**.
       - On `status: "possible_duplicate"`, surface the matches and only retry with `force: true` after explicit user confirmation.
   - **If the connection is read-only (`ledger:read` only):**
     - State clearly that this connection does not have `ledger:write` permission to create expenses directly.
     - Present a clean, copy-ready summary of the extracted expense, split math / per-person shares, category (including any proposed new category), tags, `order_id` metadata, and duplicate-check result, plus the group's SplitLedger `url` from `list_groups` so the user can enter it directly in the app.
