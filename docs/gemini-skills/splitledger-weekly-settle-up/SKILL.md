---
name: splitledger-weekly-settle-up
description: Weekly SplitLedger settle-up check across all household and shared groups. Summarizes exact open balances, highlights due or unconfirmed recurring bills, and generates Venmo settle links for USD groups.
---

# SplitLedger Weekly Settle-Up Check

Run a concise weekly settle-up review using `@SplitLedger` MCP tools.

## Workflow

1. **Discover groups and members**
   - Call `list_groups` to get every group's `id`, `name`, `primary_currency`, `members`, and `url`.
   - If the user asked about a specific group, focus on that group; otherwise check all groups.

2. **Fetch balances and recurring bills**
   - For each group, call:
     - `get_group_summary` (`group_id`) for `your_balance_formatted`, `balances`, `suggested_transfers`, `open_adjustments`, and `mcp_window`.
     - `list_recurring_bills` (`group_id`) for active recurring rules, `status` (`"due"` vs `"upcoming"`), `is_due`, `next_run_date`, and `linked_expenses`.

3. **Generate Venmo links (USD groups only)**
   - For each `USD` group where the user owes a member (`to_member` is the payment recipient; omitting `amount` defaults to the balance the caller owes them), call `get_venmo_settle_link` (`group_id`, `to_member`, optional `amount` as a decimal string such as `"25.50"`, optional `note`).
   - Do **not** call `get_venmo_settle_link` for non-`USD` groups (for example `JPY`); Venmo links are `USD`-only.
   - If `get_venmo_settle_link` returns an error (such as a missing Venmo handle), note it clearly and fall back to the SplitLedger group URL.

4. **Check for due / unconfirmed recurring bills**
   - Highlight any rule in `list_recurring_bills` where `is_due` is `true` or `status == "due"`, showing `payee`, `amount_formatted`, `next_run_date`, `paid_by_name`, and the rule `url`.
   - If `ledger:write` tools (`confirm_recurring_bill` / `skip_recurring_bill` / `record_settlement`) are available, ask for explicit confirmation before calling them; for read-only connections, share the rule/group URL so the user can confirm, skip, or settle in the SplitLedger web app.

## Response Format

Keep the summary scannable by group:
- **Open balances & suggested transfers:** Group name (`primary_currency`), your net balance (`your_balance_formatted`), who owes whom (`suggested_transfers`), any `open_adjustments`, and the group ledger `url`. Mention settled `$0.00` groups in a single brief line.
- **Venmo settle links (USD only):** Include `mobile_deep_link` and `desktop_url` when returned.
- **Due recurring bills:** List any unconfirmed/due bills with amount, due date, usual payer, and direct `url` (or state "None due").
