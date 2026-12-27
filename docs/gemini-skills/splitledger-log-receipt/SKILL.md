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
     - Total `amount` (human-readable decimal string such as `"42.50"` for USD or `"1500"` for JPY; never convert to cents/minor units)
   - If any number, date, or line item is blurry or ambiguous, highlight it and ask the user to confirm before proceeding.

2. **Resolve group, payer, and split assignments**
   - Call `list_groups` to list the user's groups (`id`, `name`, `primary_currency`, `default_split`, `categories`, `members`, `url`).
   - Ask the user (in one concise prompt) to confirm or choose:
     - Target **group**
     - **Who paid** (`paid_by` — `"me"`/`"self"` resolves to the caller when specifying `paid_by` or assignments)
     - **Split mode / assignments**: group default split, `equal`, `exact`, `percent`, `shares`, `personal` (100% owed by the payer; optional receipt `items[]`, `tax`, and `tip` are allowed without `assigned_to`), or `itemized` assignment of each extracted line item to specific members (noting that `items[]`, `tax`, and `tip` are group-currency only, and tax/tip are split proportionally across items).
     - Optional **category** (from the group's `categories`) and **tags**.

3. **Check for duplicates**
   - Once you have `group_id`, `date`, `amount`, and `payee`, call `check_duplicate_expenses` with `candidates: [{ date, amount, currency, payee }]`:
     - `currency` must match the target group's `primary_currency` (`check_duplicate_expenses` only accepts the group's primary currency; if the receipt is in a foreign currency, skip `check_duplicate_expenses` or note that FX conversion happens when creating the expense).
   - If `summary.with_matches > 0` (or any entry in `results[]` has `has_matches: true`), show every returned match (including `{ "outside_mcp_window": true }` if a match falls outside the MCP visibility window) and ask whether to continue or cancel.

4. **Log the expense (or hand off for read-only connections)**
   - **If `add_expenses` is available (`ledger:write` scope granted):**
     - Summarize the final payload (`group`, `payee`, `date`, `amount`, `currency`, `paid_by`, `split_mode` / itemized `items[]` + `tax` + `tip`, `category`, `tags`) and ask for explicit confirmation before calling `add_expenses`.
     - After calling `add_expenses`, **always check `isError`, top-level `status`, and `summary`** before confirming:
       - Never tell the user items were saved when `isError` is `true` or `status` is `failed`, `possible_duplicate`, `outside_mcp_window`, or `partial_failure`.
       - On `partial_failure`, report per-item results clearly and **never retry items that already succeeded**.
       - On `status: "possible_duplicate"`, surface the matches and only retry with `force: true` after explicit user confirmation.
   - **If the connection is read-only (`ledger:read` only):**
     - State clearly that this connection does not have `ledger:write` permission to create expenses directly.
     - Present a clean, copy-ready summary of the extracted expense, split math / per-person shares, category/tags, and duplicate-check result, plus the group's SplitLedger `url` from `list_groups` so the user can enter it directly in the app.
