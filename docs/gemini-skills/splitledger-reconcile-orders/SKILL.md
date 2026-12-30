---
name: splitledger-reconcile-orders
description: Parse a batch of emailed order receipts or credit card alerts, check duplicates against SplitLedger, confirm splits and categories in one prompt, and log verified entries safely via add_expenses.
---

# SplitLedger Reconcile Credit Card / Email Orders

Turn a pasted batch of emailed order confirmations, credit card alerts, or bank-app charge notifications into duplicate-checked, verified SplitLedger expenses (and linked refunds when credits appear).

## Workflow

1. **Parse every charge and credit from the pasted text**
   - Extract each item cleanly into a numbered table showing:
     - `payee` (merchant name — strip noisy order/store numbers only if helpful while keeping the recognizable merchant)
     - `description` (brief item/order summary if present)
     - `metadata` (store retailer order numbers as `{"order_id": "..."}` whenever present so split shipments or combined retailer orders can be correlated reliably across statements and expenses)
     - `date` (`YYYY-MM-DD`; flag any missing/ambiguous year or posting-vs-order date)
     - `currency` (e.g. `USD`, `JPY`) and decimal `amount` as a human-readable string (e.g. `"42.50"` USD, `"1500"` JPY — **never** pre-multiply into cents/minor units)
     - Kind: **charge** (expense) vs **refund / credit** (candidate for `add_refunds` against an existing expense)
   - Flag any partial shipments, split-charged orders, tips/adjustments, pending holds, or ambiguous amounts and ask the user to confirm before logging.
   - If the batch contains more than **25** items, process it in chunks of at most 25 items (matching the MCP batch limit).

2. **Discover groups, defaults, visibility window, and suggestions**
   - Call `list_groups` to get each group's `id`, `name`, `primary_currency`, `default_split`, `categories`, `category_icons`, `members`, and `url`.
   - Call `get_group_summary` (`group_id`) to read `mcp_window.rolling_cutoff_date` (also returned by `search_expenses`) before classifying older statement rows.
   - Call `list_suggestions` (`group_id`; optionally pass `payee` or `description` to receive a `suggested` `{ category, icon, tags }` object) for frequent `tags`, `metadata_keys`, and contextual category hints when helpful.
   - Optionally call `list_recurring_bills` (`group_id`) if any pasted alert looks like a scheduled subscription or fixed bill (so you can confirm a due bill via `confirm_recurring_bill` with `expected_run_date` from `next_run_date` instead of creating a duplicate expense).

3. **Run batch duplicate checks and window-aware matching before asking for confirmation**
   - Check `mcp_window.rolling_cutoff_date` before flagging older rows as missing: if an unmatched statement row has a `date` earlier than `mcp_window.rolling_cutoff_date` (and `check_duplicate_expenses` does not return a `{ "outside_mcp_window": true }` match), label it **out-of-window** instead of **missing**.
   - For charges matching the target group's `primary_currency`, call `check_duplicate_expenses` with `candidates: [{ date, amount, currency, payee, description }]` (1–25 per call).
   - Skip `check_duplicate_expenses` only for foreign-currency items (`currency != primary_currency`), noting that FX conversion happens when creating the expense.
   - Call `search_expenses` (`group_id`, `query`, optional `date_from`/`date_to`) to check existing entries by merchant or `order_id` in `metadata` (for split shipments / combined retailer orders) and to locate matching parent expenses inside `mcp_window` before proposing `add_refunds` or `update_expenses`.
   - Surface every match clearly — including `{ "outside_mcp_window": true }` redacted matches — and highlight any charge that looks like a due recurring bill.

4. **Confirm the entire batch in one concise audit diff table**
   - Present a compact numbered 3-column audit diff review table (`Statement Row | Candidate SplitLedger Entry | Recommended Action`) covering proposed actions (`add_expenses`, `update_expenses`, `add_refunds`, `confirm_recurring_bill`, **out-of-window** for unmatched rows before `mcp_window.rolling_cutoff_date`, or **skip** for duplicates/pending holds).
   - Ask the user once to confirm or adjust:
     - Target **group** (if more than one) and **who paid** (`"me"`/`"self"` resolves to the caller)
     - **Split mode** per expense (omit `split_mode`/`splits` to use the group's default split; or specify `equal`, `exact`, `percent`, `shares`, `personal`, or `itemized` when line items are present) and refund **`mode`** (`"full"`, `"items"`, `"proportional"`, or `"custom"`, with `amount` for `proportional`/`custom`) for any credits
     - Proposed **category**, **tags**, and `metadata` (including `{"order_id": "..."}` when present for split shipments or combined retailer orders)
     - When proposing `update_expenses` on an existing expense that has active items-mode refunds, explicitly preserve each existing `item.id` so refund line-item links remain intact
     - Whether to **skip** or **force-add** (`force: true`) any `possible_duplicate` matches

5. **Execute writes and strictly verify batch outcomes**
   - **If `ledger:write` tools (`add_expenses`, `update_expenses`, `add_refunds`, `confirm_recurring_bill`) are available:**
     - Call `add_expenses` (1–25 items per call), `update_expenses` (1–25 items per call, preserving `item.id` whenever active items-mode refunds exist), `add_refunds` (1–25 items per call), or `confirm_recurring_bill` (requiring `group_id`, `rule_id`, and `expected_run_date`) only after explicit confirmation.
     - After every write, **always check `isError`, top-level `status`, and (for batch tools like `add_expenses` / `update_expenses` / `add_refunds`) `summary`** before claiming anything saved:
       - If `isError` is `true` or `status` is `failed`, `possible_duplicate`, or `outside_mcp_window` (note: `add_expenses` and `update_expenses` return per-item `web_url`, while `add_refunds` returns per-item `url`; `update_expenses` and `add_refunds` can return `outside_mcp_window`), do **not** claim items were saved — report the exact reason and matching details/URLs.
       - If `status` is `partial_failure`, list every succeeded item and every failed/skipped item separately, and **never retry items that already succeeded**.
       - Only pass `force: true` on a `possible_duplicate` item after explicit user confirmation.
     - Confirm saved writes with a concise summary (names, decimal amounts, splits, and SplitLedger `web_url`/`url`s).
   - **If the connection is read-only (`ledger:read` only):**
     - State clearly that `ledger:write` is not granted on this connection.
     - Output the 3-column audit diff table (`Statement Row | Candidate SplitLedger Entry | Recommended Action`) with verified charges, suggested categories/tags, `order_id` metadata, split math, duplicate-check results, out-of-window labels, and the group's SplitLedger `url` from `list_groups`.
