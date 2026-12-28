---
name: splitledger-monthly-closeout
description: Run a comprehensive monthly closeout and subscription review in SplitLedger using get_spending_summary, optional in-window merchant rollups, recurring bill schedules, and balance/settlement checks.
---

# SplitLedger Monthly Closeout & Subscription Review

Go beyond a quick spending snapshot (`splitledger-monthly-spending`) to close out a month: explain what changed vs. prior months, spot price creep or untracked subscriptions from in-window merchant patterns, preview upcoming fixed bills, and check settlement readiness.

## Workflow

1. **Discover groups and determine the target period**
   - Call `list_groups` to get each group's `id`, `name`, `primary_currency`, `members`, and `url`.
   - Default to the current month (or just-finished month if run on the 1st–3rd of the month) in `YYYY-MM` format, plus the prior month for comparison. Also clarify whether the user wants `scope: "group"` (default) or `scope: "my_share"` (their personal share).

2. **Pull unrestricted period analytics via `get_spending_summary`**
   - Call `get_spending_summary` with `group_id`, `period: "month"`, `month: "<YYYY-MM>"`, and `scope` (`"group"` or `"my_share"`). Optionally pass `category`, `tag`, `untagged: true` (mutually exclusive with `tag`), or `involved_only: true` (when `scope` is `"group"`).
   - You can also query `period: "quarter"`, `"year"`, or `"all_time"` when the user asks for a broader closeout check.
   - Surface the exact returned metrics (zero out-of-window line-item leakage):
     - Net and gross totals, confirmed and pending refunds (use `pending_refunds_formatted` when non-zero), and exact `my_share_minor`.
     - `shared_vs_personal` and `fixed_vs_variable` splits.
     - `by_category` with prior-period deltas and `by_tag` rankings.
     - Category-level `insights` (`category_movers`, and `pace` when reviewing the current month) plus chronological `trends`.

3. **Optionally review in-window merchant rollups for anomalies & subscriptions**
   - When looking for price creep, top merchants, or untracked subscriptions, call `get_spending_summary` again with `include_by_payee: true`.
   - Clearly note that `by_payee` is strictly bounded to the caller's `mcp_window` and returns up to **25** merchants sorted by net spend descending (check `by_payee_total_merchants` and surface `by_payee_hidden_expense_count` if non-zero so totals are never mistaken for all-time history).
   - Use agent judgment on each merchant's `net_spend_formatted` (`net_spend_minor`), `visit_count`, `min_expense_formatted`, `max_expense_formatted`, `avg_expense_formatted` (or `_minor` equivalents), and `has_recurring` flag to call out:
     - Recurring-looking merchants where `has_recurring` is `false` (candidates for a recurring bill rule).
     - Noticeable price jumps or unusually high single visits compared to `avg_expense_formatted`.

4. **Check upcoming fixed bills and due occurrences**
   - Call `list_recurring_bills` (`group_id`) to review:
     - Any due/unconfirmed bills (`is_due: true` or `status: "due"`).
     - The 30-, 60-, and 90-day `upcoming_schedule` (`as_of`, `next_30_days`, `next_60_days`, `next_90_days` with `by_payer` and `by_category`, and `occurrences_90d`).
     - If `upcoming_schedule.has_truncated_rules` is `true`, mention `upcoming_schedule.truncated_rule_ids` so the user knows the forecast capped at 128 occurrences for those rules.

5. **Check settlement status and closeout readiness**
   - Call `get_group_summary` (`group_id`) for net balances, `suggested_transfers`, `open_adjustments`, and pending refunds in `recent_items` (`item_type: "refund"`, `status: "pending"`, factual `age_days`; capped by `limit`).
   - Optionally call `list_settlements` (`group_id`, `limit: 5`) to note when the group last settled.
   - For **USD** groups where the caller owes a member (`to_member` is the payment recipient), call `get_venmo_settle_link` (`group_id`, `to_member`, optional decimal `amount`, optional `note`) and include the link. **Never** call `get_venmo_settle_link` for non-USD groups (e.g. JPY).

6. **Deliver the closeout brief and confirm any optional actions**
   - Summarize clearly without dumping raw transaction history.
   - **If `ledger:write` tools are granted:** offer follow-up actions (confirm/skip due bills via `confirm_recurring_bill` — requiring `group_id`, `rule_id`, and `expected_run_date` from `next_run_date` — or `skip_recurring_bill`, create a recurring rule via `create_recurring_bills`, or record a settlement via `record_settlement`) and wait for **explicit confirmation** before calling any write tool. Always verify `isError`, top-level `status`, and (for batch tools like `create_recurring_bills`) `summary` after writes.
   - **If read-only (`ledger:read` only):** note that writes aren't enabled and include SplitLedger group/spending/rule `url`s for one-tap follow-up.

## Response Format

- **Headline:** Month total (net/gross/refunds), `my_share_formatted` (`my_share_minor`), `shared_vs_personal`, `fixed_vs_variable`, and vs.-prior-month delta.
- **What Changed:** Top `category_movers`, current-month `pace` (if applicable), and notable `by_tag` shifts.
- **Merchant & Subscription Check** *(when `include_by_payee: true`)*: Potential untracked recurring charges (`has_recurring: false`), price-creep notes, and `by_payee_hidden_expense_count` caveat if non-zero.
- **Upcoming Fixed Bills:** Due bills + 30/60/90-day `upcoming_schedule` totals by payer and category.
- **Closeout & Settle-Up:** Last settlement date, current net balance, Venmo link (USD only), stale pending refunds, and SplitLedger URLs.
