---
name: splitledger-monthly-spending
description: Monthly SplitLedger spending snapshot comparing the current and prior month by top categories and tags using aggregated totals only, without dumping old individual line items.
---

# SplitLedger Monthly Spending Snapshot

Compare monthly household or group spending cleanly using `@SplitLedger` aggregated totals.

## Workflow

1. **Discover groups**
   - Call `list_groups` to get each group's `id`, `name`, `primary_currency`, and `url`.
   - Use the requested group, or summarize each active group if the user asks for an overall snapshot.

2. **Pull aggregated monthly totals**
   - Determine the target month and prior month in `YYYY-MM` format (for example, the current calendar month and the immediately preceding month, or a multi-month range up to 12 months).
   - Call `get_monthly_spending` (`group_id`, either `month` or `from_month` + `to_month`, optional `category`, optional `tag`).
   - `get_monthly_spending` has **no history limit** (`history_limit_applied: false`) and returns aggregated category and tag totals only.
   - Do **not** call `search_expenses` to dump individual historical line items when building a monthly snapshot. Only look up recent in-window items via `search_expenses` if the user explicitly asks to drill into a specific recent expense.

3. **Compare and highlight trends**
   - Show side-by-side headline totals for both months:
     - `net_spend_formatted` (headline figure)
     - `gross_spend_formatted` and `confirmed_refunds_formatted` (when refunds > 0)
     - `pending_refunds_formatted` (mention separately if non-zero)
     - Month-over-month change (signed amount and percentage when the prior month is non-zero)
   - Rank top categories from `by_category` by `net_spend_minor` descending, showing each category's current vs. prior month `net_spend_formatted` and biggest movers.
   - Rank top tags from `by_tag` by `net_spend_minor` descending (note briefly that multi-tag expenses appear under each tag, so tag totals may overlap and not sum to overall net spend).
   - Include the `url` returned by `get_monthly_spending` so the user can inspect the full spending breakdown in SplitLedger.
