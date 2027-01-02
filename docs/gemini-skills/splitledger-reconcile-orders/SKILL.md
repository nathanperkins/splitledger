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
   - When credit/refund rows are present, also call `search_expenses` (`group_id`, `refund_status: "pending"`) to fetch open pending refunds so delayed credits can be matched cleanly.

3. **Run batch reconciliation checks, window-aware matching, and dry-run validation before asking for confirmation**
   - Call `check_duplicate_expenses` with `candidates: [{ kind?, date, amount, currency, payee, description, order_id?, external_id? }]` (1–25 per call):
     - For **charges** (`kind: "debit"`, default), include foreign-currency charges too (matched against `original_amount_minor`/`original_currency` and `order_id`/`external_id`), and inspect `recurring_hints`, `amount_diff_formatted`, `refund_count`, and `candidate_before_rolling_cutoff`.
     - For **refunds / credits** (`kind: "refund"`, group `primary_currency` only), inspect `existing_refund_matches` first (`pending_refund_match` within `-3` to `+60` days, date-independent `order_id_match`, or `similar_expense`, plus any open pending refunds returned by `search_expenses`):
       - If matching an existing `pending` refund → propose `update_refunds` (`status: "confirmed"`, updated posting `date`, and updated `amount` if needed on unsnapshotted proportional/custom refunds) rather than creating a duplicate with `add_refunds`.
       - If matching an existing `confirmed` refund → **skip** (already recorded).
       - Otherwise inspect `refund_parent_candidates` and propose `add_refunds`.
   - Call `preview_mutations` (`group_id`, `add_expenses`, `update_expenses`, `add_refunds`, `update_refunds`, max 25 combined ops) to dry-run validate splits, read-only FX conversion, update diffs, refund updates/caps, and redacted duplicate checks without mutating the ledger.
   - Check `mcp_window.rolling_cutoff_date` / `candidate_before_rolling_cutoff` before flagging older rows as missing: if an unmatched statement row has a `date` earlier than `mcp_window.rolling_cutoff_date` (and `check_duplicate_expenses` does not return a `{ "outside_mcp_window": true }` match), label it **out-of-window** instead of **missing**.
   - Surface every match clearly — including `{ "outside_mcp_window": true }` redacted matches and any `candidate_before_rolling_cutoff: true` warnings — and highlight any charge that matches a due recurring bill.

4. **Confirm the entire batch in one concise audit diff table**
   - Present a compact numbered 3-column audit diff review table (`Statement Row | Candidate SplitLedger Entry | Recommended Action`) covering proposed actions (`add_expenses`, `update_expenses`, `add_refunds`, `update_refunds`, `confirm_recurring_bill`, **out-of-window** for unmatched rows before `mcp_window.rolling_cutoff_date`, or **skip** for duplicates/pending holds).
   - Ask the user once to confirm or adjust:
     - Target **group** (if more than one) and **who paid** (`"me"`/`"self"` resolves to the caller)
     - **Split mode** per expense (omit `split_mode`/`splits` to use the group's default split; or specify `equal`, `exact`, `percent`, `shares`, `personal`, or `itemized` when line items are present) and refund **`mode`** (`"full"`, `"items"`, `"proportional"`, or `"custom"`, with `amount` for `proportional`/`custom`) for any new credits (or `status: "confirmed"`, posting `date`, and optional `amount` for `update_refunds`)
     - Proposed **category**, **tags**, and `metadata` (including `{"order_id": "..."}` when present for split shipments or combined retailer orders)
     - When proposing `update_expenses` on an existing expense that has active items-mode refunds, explicitly preserve each existing `item.id` so refund line-item links remain intact
     - Whether to **skip** or **force-add** (`force: true`) any `possible_duplicate` matches

5. **Execute writes and strictly verify batch outcomes**
   - **If `ledger:write` tools (`add_expenses`, `update_expenses`, `add_refunds`, `update_refunds`, `confirm_recurring_bill`) are available:**
     - Call `add_expenses` (1–25 items per call), `update_expenses` (1–25 items per call, preserving `item.id` whenever active items-mode refunds exist), `add_refunds` (1–25 items per call), `update_refunds` (1–25 items per call, unique `refund_id` values), or `confirm_recurring_bill` (requiring `group_id`, `rule_id`, and `expected_run_date`) only after explicit confirmation.
     - After every write, **always check `isError`, top-level `status`, and (for batch tools like `add_expenses` / `update_expenses` / `add_refunds` / `update_refunds`) `summary`** before claiming anything saved:
       - If `isError` is `true` or `status` is `failed`, `possible_duplicate`, or `outside_mcp_window` (note: `add_expenses` and `update_expenses` return per-item `web_url`, while `add_refunds` and `update_refunds` return per-item `url`; `update_expenses`, `add_refunds`, and `update_refunds` can return `outside_mcp_window`), do **not** claim items were saved — report the exact reason and matching details/URLs.
       - If `status` is `partial_failure`, list every succeeded item and every failed/skipped item separately, and **never retry items that already succeeded**.
       - Only pass `force: true` on a `possible_duplicate` item after explicit user confirmation.
     - Confirm saved writes with a concise summary (names, decimal amounts, splits, and SplitLedger `web_url`/`url`s).
   - **If the connection is read-only (`ledger:read` only):**
     - State clearly that `ledger:write` is not granted on this connection.
     - Output the 3-column audit diff table (`Statement Row | Candidate SplitLedger Entry | Recommended Action`) with verified charges, suggested categories/tags, `order_id` metadata, split math, duplicate-check results, out-of-window labels, and the group's SplitLedger `url` from `list_groups`.
