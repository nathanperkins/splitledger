---
name: splitledger-household-hygiene
description: Run a household ledger hygiene triage across SplitLedger using deterministic filters, recurring bill checks, and tag suggestions, then propose prioritized cleanup batches with explicit confirmation before writes.
---

# SplitLedger Household Hygiene & Triage

Run an agent-driven ledger cleanup sweep for a SplitLedger group (or all groups): use deterministic MCP filters to gather facts, apply your own judgment to prioritize what actually needs attention, and propose small, clean batch fixes for confirmation.

## Workflow

1. **Discover groups and open balance context**
   - Call `list_groups` to get each group's `id`, `name`, `primary_currency`, `categories`, `members`, and `url`.
   - For the target group(s), call `get_group_summary` for net balances, `open_adjustments`, pending refunds in `recent_items` (`item_type: "refund"`, `status: "pending"`, factual `age_days`; capped by `limit`, so always rely on the `search_expenses` sweep with `refund_status: "pending"` for the full in-window list), and `mcp_window`.
   - If you are reviewing recent settlement history before suggesting any undo (`delete_settlement`), call `list_settlements` (`group_id`, optional `date_from`/`date_to`/`member`, `limit`, `cursor`).

2. **Run focused `search_expenses` hygiene sweeps**
   Call `search_expenses` with targeted deterministic filters inside `mcp_window` (skip noisy full dumps; paginate only if `next_cursor` is returned and relevant):
   - **Pending refunds:** `refund_status: "pending"` (note: conflicts with `include_refunds: false` and `has_receipt`). Highlight stale pending refunds using the returned factual `age_days` field so the user can follow up or confirm/delete them.
   - **Untagged items:** `untagged: true` (mutually exclusive with `tag`). Look for clusters that clearly belong to a trip, event, or shared project.
   - **`"Other"` category:** `category: "Other"` (or the group's uncategorized catch-all). Suggest more specific categories from `list_groups.categories`.
   - **Missing receipts:** `has_receipt: false` (note: excludes refunds). Prioritize larger or warranty/reimbursement-worthy purchases rather than flagging every small coffee.
   - **Possible untracked recurring charges:** `recurring: false`. Spot repeated merchants/amounts that look like subscriptions or fixed bills without a recurring rule (do not rely on rigid heuristics — use judgment).
   - You can also slice by `split_mode` (`"shared"`, `"personal"`, `"equal"`, `"exact"`, `"percent"`, `"shares"`, `"itemized"`) if the user asks to audit a specific split pattern.

3. **Check recurring bills and unlinked past charges**
   - Call `list_recurring_bills` (`group_id`) to surface:
     - Due or overdue bills (`is_due: true` or `status: "due"`).
     - The 30/60/90-day `upcoming_schedule` (check `upcoming_schedule.has_truncated_rules` / `upcoming_schedule.truncated_rule_ids` and note if any rule hit the 128-iteration occurrence cap).
   - For active rules that might have unlinked past payments inside `mcp_window`, call `list_linkable_recurring_expenses` (`group_id`, required `rule_id`, optional `query`/`limit` up to 50) per active rule to find matching candidates.

4. **Check tag consistency with `list_suggestions`**
   - Call `list_suggestions` (`group_id`) to inspect frequent `tags` (computed from in-window visible expenses plus active recurring rules), `metadata_keys`, and recent `payees` (strictly in-window visible expenses).
   - Spot near-duplicate or inconsistent tags (for example `#grocery` vs `#groceries`, `#japan2026` vs `#japan-2026`) that are good candidates for `merge_tags`.

5. **Present a prioritized triage plan and confirm before any write**
   - Group findings by priority (**Needs attention**, **Quick cleanups**, **Nice to have**) and explain briefly *why* each item matters (e.g. a 30+ day pending refund or repeated unlinked subscription) rather than dumping every raw row.
   - Propose concrete batch actions and ask for **explicit confirmation** before calling any `ledger:write` tool:
     - `update_expenses` / `update_refunds` (categories, tags, confirming/updating pending refunds — 1–25 items per call, strictly inside `mcp_window`)
     - `link_expenses_to_recurring_bill` (1–200 in-window expense IDs) or `create_recurring_bills` / `confirm_recurring_bill` (requires `group_id`, `rule_id`, and `expected_run_date` from `next_run_date`) / `skip_recurring_bill`
     - `merge_tags` (`group_id`, `source_tags` 1–25, `target_tag`, optional `include_recurring` defaulting to `true`). **Always warn clearly** that `merge_tags` runs **group-wide** across all non-deleted expenses (and active recurring rules when `include_recurring` is `true`), not just inside `mcp_window`, and returns aggregate counts only (`updated_expenses`, `updated_recurring_rules`, `scope: "group_wide"`).
   - **After any write call:** always check `isError`, top-level `status`, and (for batch tools like `update_expenses` / `update_refunds` / `create_recurring_bills`) `summary` (report per-item outcomes on `partial_failure`, never retry succeeded items, and note `outside_mcp_window` URLs). For `merge_tags`, report `updated_expenses`, `updated_recurring_rules`, and `scope: "group_wide"`.
   - **If the connection is read-only (`ledger:read` only):** state that clearly and output a prioritized checklist with copy-ready edits and SplitLedger item/group `url`s so the user can apply them in the web app.

## Response Format

Keep the report scannable:
- **Balance & Window Context:** brief group summary + `mcp_window` note.
- **Top Priorities:** numbered list of highest-signal items (stale pending refunds with `age_days`, due bills, likely untracked subscriptions).
- **Suggested Cleanups:** grouped proposals for recategorizing, tagging, linking recurring bills, or merging near-duplicate tags.
- **Confirm to Apply:** single concise prompt asking which batches to apply (or copy-ready SplitLedger links in read-only mode).
