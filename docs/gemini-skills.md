# Gemini Skills for `@SplitLedger`

> Tracking issue: [#198](https://github.com/nathanperkins/splitledger/issues/198) · Connector spec: [Remote MCP Server & Gemini Connected Apps](./specs/mcp-integration.md)

Reusable **Gemini Skill** templates paired with SplitLedger's `@SplitLedger` Custom Connected App (`/mcp`) so household members get consistent, repeatable workflows in Gemini chat and scheduled Tasks.

---

## 1. Prerequisites (`@SplitLedger` Connector)

1. Your SplitLedger instance has `MCP_ENABLED=true` and `PUBLIC_URL=https://<your-domain>` configured (see [mcp-integration.md](./specs/mcp-integration.md)).
2. Your personal Google Account email is in SplitLedger's `ALLOWED_EMAILS` allowlist (Gemini Custom Connected Apps also requires a personal Google Account, 18+, with Gemini History enabled).
3. Link SplitLedger once in Gemini:
   - Open `gemini.google.com` → **Connectors** (Connected Apps) → **+ Custom**
   - Enter `https://<your-domain>/mcp` and complete the SplitLedger OAuth 2.1 consent flow.

> **After server updates:** Whenever SplitLedger updates its MCP server metadata, tool descriptions/schemas, or `ui://` cards, **reconnect (re-sync) `@SplitLedger`** in Gemini (`Connectors` → `@SplitLedger` → disconnect/reconnect) so Gemini picks up the latest snapshot.
>
> **Tip — Instructions for Gemini:** To get reliable routing without typing `@SplitLedger` every time, add a short note in Gemini's **Instructions for Gemini** settings, for example:
> `For shared household or group expenses, balances, recurring bills, settling up, and monthly spending summaries, use @SplitLedger. Present a concise breakdown with member names and decimal amounts before calling write tools.`

### Current MCP Tool Availability (Read + Write Tools)

SplitLedger's `/mcp` server exposes **36 tools** across two OAuth scopes:

| Scope | Tools |
|---|---|
| **`ledger:read` (17 tools)** | `list_groups`, `get_group_summary`, `search_expenses`, `get_expense_detail`, `get_monthly_spending`, `get_spending_summary`, `get_group_budgets`, `list_recurring_bills`, `get_recurring_bill`, `list_linkable_recurring_expenses`, `check_duplicate_expenses`, `get_venmo_settle_link`, `list_settlements`, `list_activity_events`, `list_suggestions`, `get_fx_rate`, `preview_mutations` |
| **`ledger:write` (19 tools)** | `add_expenses`, `update_expenses`, `delete_expenses`, `restore_expenses`, `add_refunds`, `update_refunds`, `delete_refunds`, `record_settlement`, `delete_settlement`, `confirm_recurring_bill`, `skip_recurring_bill`, `create_recurring_bills`, `update_recurring_bills`, `stop_recurring_bills`, `link_expenses_to_recurring_bill`, `unlink_expenses_from_recurring_bill`, `update_group_categories`, `add_comments`, `merge_tags` *(requires `ledger:write` scope granted during OAuth consent; batch tools accept 1–25 items per call; recurring bulk link/unlink accept 1–200 in-window expense IDs atomically; `add_expenses` supports `equal`, `exact`, `percent`, `shares`, `itemized`, and `personal` split modes, optional group-currency `items[]`/`tax`/`tip`, and per-item atomic writes with `possible_duplicate` detection; `merge_tags` runs group-wide and returns aggregate counts only)* |

**What this means for the Skills below:**
- **Weekly settle-up check**, **Monthly spending snapshot**, **Household hygiene & triage**, and **Monthly closeout & subscription review** run end-to-end with `ledger:read` (including `get_group_budgets` for monthly budget pace, and can optionally apply confirmed edits, recurring updates, tag merges, or settlements when `ledger:write` is granted).
- **Log a receipt photo** and **Reconcile credit card / email orders** extract amounts/items, run batch `check_duplicate_expenses` (up to 25 `candidates`), and log or update entries directly via `add_expenses` / `update_expenses` / `add_refunds` / `update_refunds` / `confirm_recurring_bill` (and optionally `update_group_categories`) after confirmation when `ledger:write` is granted (or output a copy-ready breakdown and SplitLedger group link for read-only connections).
- **Statement reconciliation:** To reconcile a bi-weekly card statement in chat, pair `list_recurring_bills` → `search_expenses` → `check_duplicate_expenses` (batch `candidates`, up to 25) → `preview_mutations` → `confirm_recurring_bill` / `add_refunds` / `update_refunds` / `add_expenses` / `update_expenses`.
- **Setting up recurring bills:** Inspect repeated charges with `search_expenses` (including hygiene filters `untagged`, `has_receipt`, `refund_status`, `recurring`, `split_mode`), check `list_recurring_bills` (with 30/60/90-day `upcoming_schedule`) to avoid duplicates, create one or more rules with `create_recurring_bills` (optionally passing per-bill `link_expense_ids` atomically), and discover/link past matching in-window charges via `list_linkable_recurring_expenses` → `link_expenses_to_recurring_bill`.

---

## 2. Why `SKILL.md` Files Instead of `/mcp` Auto-Discovery?

Gemini Custom Connected Apps ingests the MCP server's `Instructions` string automatically on connection, which handles cross-cutting guardrails (like checking `mcp_window`, using decimal amounts, and checking duplicates). However, Gemini Custom Connected Apps does not currently auto-discover multi-step workflow templates via MCP Prompts (`prompts/list`) or the SEP-2640 Skills-over-MCP extension.

Publishing these workflows as standard [Agent Skills](https://agentskills.io/) (`SKILL.md` with YAML `name`/`description` frontmatter) lets you upload or paste them once into Gemini's **Skills** tab and reuse them in any chat or Task.

---

## 3. Setup in Gemini's Skills Tab

Open [`gemini.google.com/customize/skills`](https://gemini.google.com/customize/skills) and add any of the canonical Skills below using either option:

- **Option A — Upload a `SKILL.md` file (or folder zip):**
  Download or zip the canonical Skill folder (e.g. `splitledger-weekly-settle-up/SKILL.md`) and upload it in Gemini's **Skills** tab.
- **Option B — Create a Skill by pasting:**
  Click **New skill**, copy the `name` and `description` from the linked `SKILL.md` frontmatter, and paste the corresponding prompt from [Section 4](#4-copy-pasteable-skill-prompts).

| Skill | Canonical `SKILL.md` | Suggested Chat Trigger |
|---|---|---|
| **Weekly settle-up check** | [`splitledger-weekly-settle-up/SKILL.md`](./gemini-skills/splitledger-weekly-settle-up/SKILL.md) | `Run my @SplitLedger weekly settle-up check` |
| **Log a receipt photo** | [`splitledger-log-receipt/SKILL.md`](./gemini-skills/splitledger-log-receipt/SKILL.md) | *(Attach receipt photo)* `Log this receipt to @SplitLedger` |
| **Monthly spending snapshot** | [`splitledger-monthly-spending/SKILL.md`](./gemini-skills/splitledger-monthly-spending/SKILL.md) | `Show my @SplitLedger monthly spending snapshot` |
| **Reconcile credit card / email orders** | [`splitledger-reconcile-orders/SKILL.md`](./gemini-skills/splitledger-reconcile-orders/SKILL.md) | *(Paste order emails / card alerts)* `Reconcile these orders in @SplitLedger` |
| **Household hygiene & triage** | [`splitledger-household-hygiene/SKILL.md`](./gemini-skills/splitledger-household-hygiene/SKILL.md) | `Run a @SplitLedger household hygiene triage` |
| **Monthly closeout & subscription review** | [`splitledger-monthly-closeout/SKILL.md`](./gemini-skills/splitledger-monthly-closeout/SKILL.md) | `Run my @SplitLedger monthly closeout and subscription review` |

> **Tip:** **Weekly settle-up check**, **Monthly spending snapshot**, **Household hygiene & triage**, and **Monthly closeout & subscription review** all work great as recurring **Gemini Tasks** (for example, Sunday evenings or the 1st of each month) — mention `@SplitLedger` in your Task prompt so Gemini invokes the connector automatically.

---

## 4. Copy-Pasteable Skill Prompts

### 4.1 Weekly Settle-Up Check

Canonical file: [`docs/gemini-skills/splitledger-weekly-settle-up/SKILL.md`](./gemini-skills/splitledger-weekly-settle-up/SKILL.md)

```markdown
Run a weekly settle-up check using @SplitLedger:

1. Call `list_groups` to discover all groups, currencies, members, and web URLs.
2. For each group (or the requested group), call:
   - `get_group_summary` for exact net balances (`your_balance_formatted`), `suggested_transfers`, `open_adjustments`, and `mcp_window`.
   - `list_recurring_bills` to spot any due/unconfirmed recurring bills (`is_due: true` or `status: "due"`).
3. For USD groups where you owe a member (`to_member` is the payment recipient; omitting `amount` defaults to what you owe them), call `get_venmo_settle_link` (`group_id`, `to_member`, optional decimal `amount` like `"25.50"`, optional `note`) and include the returned Venmo link. Never call `get_venmo_settle_link` for non-USD groups (e.g. JPY).
4. Summarize concisely by group:
   - Net balance, suggested transfers, open adjustments, and group URL (keep `$0.00` settled groups to one line).
   - Venmo settle links for USD groups.
   - Any due/unconfirmed recurring bills with amount, due date, usual payer, and rule URL (or confirm via `confirm_recurring_bill` / skip via `skip_recurring_bill` / record via `record_settlement` only after explicit approval when `ledger:write` is granted).
```

### 4.2 Log a Receipt Photo

Canonical file: [`docs/gemini-skills/splitledger-log-receipt/SKILL.md`](./gemini-skills/splitledger-log-receipt/SKILL.md)

```markdown
Help me log a pasted receipt photo to @SplitLedger:

1. Extract from the receipt image: merchant (`payee`), date (`YYYY-MM-DD`), `currency`, line `items[]` (`name`, `quantity`, decimal `amount` as line total; use `allocation_mode: "proportional"` for coupons/discounts or shared fees, with signed negative decimal `amount` allowed on `proportional` items only and omitting `assigned_to`/`category`), `tax`, `tip`, total `amount` as a human-readable decimal string (e.g. `"42.50"` USD, `"1500"` JPY — never pre-multiply to cents), and `metadata` (`{"order_id": "..."}` if an order/invoice ID is printed on the receipt). Flag any blurry or unreadable values.
2. Call `list_groups` to fetch my groups, `primary_currency`, `default_split`, `categories`, `category_icons`, `members`, and `url`.
3. Ask me in one concise prompt to confirm:
   - Which group, who paid (`"me"`/`"self"` resolves to me), and how to split (default split, `equal`, `exact`, `percent`, `shares`, `personal` with optional unassigned `items[]`/`tax`/`tip`, or `itemized` line-item assignments with group-currency `items[]`/proportional tax/tip).
   - Optional category (if existing configured `categories` are too generic, propose a specific new category and emoji icon to add via `update_group_categories`), tags, and `order_id` metadata when present.
4. Once `group_id`, `date`, `amount`, and `payee` are known, call `check_duplicate_expenses` (passing `candidates: [{ date, amount, currency, payee, order_id? }]`, including foreign-currency debits). For itemized receipts, negative `proportional` discounts, or foreign-currency entries, call `preview_mutations` (`group_id`, `add_expenses: [...]`) to validate line-item totals, exact splits, category breakdown, read-only FX conversion, and duplicate warnings without writing to the ledger. Surface any matches—including `{ "outside_mcp_window": true }` redacted matches.
5. If write tools (`add_expenses`, `update_expenses`, `update_group_categories`) are available (`ledger:write` granted), ask for final confirmation before calling `update_group_categories` (if adding a proposed new category) or `add_expenses` (or `update_expenses` if enriching an existing expense — preserving each existing `item.id` whenever active items-mode refunds exist). After calling `add_expenses` or `update_expenses`, always check `isError`, top-level `status`, and `summary`: never claim items were saved on `failed`, `possible_duplicate`, `outside_mcp_window`, or `partial_failure`; on `partial_failure`, report per-item outcomes and never retry items that already succeeded (and only pass `force: true` after confirmation on `possible_duplicate`). For read-only connections, state that clearly and output a copy-ready expense + split breakdown (including any proposed category and `order_id` metadata) along with the group's SplitLedger `url` so I can enter it in one tap.
```

### 4.3 Monthly Spending Snapshot

Canonical file: [`docs/gemini-skills/splitledger-monthly-spending/SKILL.md`](./gemini-skills/splitledger-monthly-spending/SKILL.md)

```markdown
Generate a monthly spending snapshot using @SplitLedger:

1. Call `list_groups` to identify the target group(s), `primary_currency`, and web URLs.
2. Determine the target month and prior month in `YYYY-MM` format (default: current month vs. previous month), or a 1–12 month range (`from_month` + `to_month`).
3. Call `get_monthly_spending` (`group_id`, either `month` per month or `from_month`+`to_month`, optional `category`/`tag`). `get_monthly_spending` has no history limit and returns aggregated category/tag totals only—do NOT call `search_expenses` to dump old individual line items.
4. Present a crisp comparison:
   - Headline `net_spend_formatted`, `gross_spend_formatted`, `confirmed_refunds_formatted`, and `pending_refunds_formatted` (if non-zero), plus month-over-month delta and percentage change.
   - Top categories (`by_category`) ranked by `net_spend_minor` with month-over-month changes.
   - Top tags (`by_tag`) ranked by `net_spend_minor` (noting that multi-tag expenses appear under each tag).
   - Include the SplitLedger spending `url` returned by `get_monthly_spending`.
```

### 4.4 Reconcile Credit Card / Email Orders

Canonical file: [`docs/gemini-skills/splitledger-reconcile-orders/SKILL.md`](./gemini-skills/splitledger-reconcile-orders/SKILL.md)

```markdown
Help me reconcile a pasted batch of emailed order confirmations or credit card alerts against @SplitLedger:

1. Parse every charge and refund/credit into a numbered table with `payee`, brief `description`, `metadata` (`{"order_id": "..."}` whenever retailer order IDs are present so split shipments or combined retailer orders can be correlated), `date` (`YYYY-MM-DD`; flag missing/ambiguous years or posting-vs-order dates), `currency`, human-readable decimal `amount` (e.g. `"42.50"` USD, `"1500"` JPY — never pre-multiply to cents), and kind (charge vs refund/credit). Flag partial shipments, split charges, tips/adjustments, or pending holds. Process batches larger than 25 items in chunks of at most 25.
2. Call `list_groups` for group IDs, `primary_currency`, `default_split`, `categories`, `category_icons`, `members`, and `url`. Call `get_group_summary` (`group_id`) for `mcp_window.rolling_cutoff_date` (also returned by `search_expenses` and `check_duplicate_expenses`) before classifying older rows. Call `list_suggestions` (`group_id`; optionally pass `payee`/`description` for a `suggested` `{ category, icon, tags }` object) for frequent tags/metadata hints, and optionally `list_recurring_bills` if any charge looks like a fixed subscription. When credit/refund rows are present, also call `search_expenses` (`group_id`, `refund_status: "pending"`) to fetch open pending refunds.
3. Call `check_duplicate_expenses` with `candidates: [{ kind?, date, amount, currency, payee, description, order_id?, external_id? }]` (1–25 per call): include foreign-currency charges for `kind: "debit"` (matched against `original_amount_minor`/`original_currency` and `order_id`/`external_id`, checking `recurring_hints`, `amount_diff_formatted`, `refund_count`, and `candidate_before_rolling_cutoff`), and pass `kind: "refund"` (group `primary_currency` only) for refunds/credits to inspect `existing_refund_matches` first (`pending_refund_match` within `-3` to `+60` days, date-independent `order_id_match`, or `similar_expense`, plus any open pending refunds from `search_expenses`): if matching an existing `pending` refund, propose `update_refunds` (`status: "confirmed"`, posting `date`, and optional `amount` on unsnapshotted proportional/custom refunds) rather than creating a duplicate with `add_refunds`; if matching an existing `confirmed` refund, skip; otherwise inspect `refund_parent_candidates` and propose `add_refunds`. Call `preview_mutations` (`group_id`, `add_expenses`, `update_expenses`, `add_refunds`, `update_refunds`, max 25 combined ops) to dry-run validate splits, read-only FX conversion, update diffs, refund updates/caps, and redacted duplicate checks without mutating the ledger. Check `mcp_window.rolling_cutoff_date` / `candidate_before_rolling_cutoff` before flagging older rows as missing — label any unmatched row dated earlier than `mcp_window.rolling_cutoff_date` (without a `{ "outside_mcp_window": true }` duplicate match) as **out-of-window** instead of **missing**. Surface all matches including `{ "outside_mcp_window": true }` redacted matches.
4. Present one concise 3-column audit diff review table (`Statement Row | Candidate SplitLedger Entry | Recommended Action`) covering `add_expenses`, `update_expenses`, `add_refunds`, `update_refunds`, `confirm_recurring_bill`, **out-of-window**, or skip, and confirm target group, who paid (`"me"`/`"self"` resolves to me), expense split mode (omit for default split; or `equal`, `exact`, `percent`, `shares`, `personal`, or `itemized`), refund `mode` (`"full"`, `"items"`, `"proportional"`, or `"custom"`, with `amount` for `proportional`/`custom`) for new credits (or `status: "confirmed"`, posting `date`, and optional `amount` for `update_refunds`), category, tags, `metadata` (including `{"order_id": "..."}`), preserving each existing `item.id` when updating expenses via `update_expenses` that have active items-mode refunds, and whether to skip or pass `force: true` on any `possible_duplicate`.
5. If `ledger:write` tools are available, call `add_expenses` / `update_expenses` (preserving `item.id` whenever active items-mode refunds exist) / `add_refunds` / `update_refunds` / `confirm_recurring_bill` (requires `group_id`, `rule_id`, and `expected_run_date` from `next_run_date`) only after explicit confirmation. After every write, check `isError`, top-level `status`, and (for batch tools like `add_expenses` / `update_expenses` / `add_refunds` / `update_refunds`) `summary`: do not claim items were saved on `failed`, `possible_duplicate`, or `outside_mcp_window` (`add_expenses` and `update_expenses` return per-item `web_url`, while `add_refunds` and `update_refunds` return per-item `url`; `update_expenses`, `add_refunds`, and `update_refunds` can return `outside_mcp_window`); on `partial_failure`, list succeeded and failed/skipped items separately and never retry items that already succeeded (only pass `force: true` after confirmation). For read-only connections, say so clearly and output the 3-column audit diff table (`Statement Row | Candidate SplitLedger Entry | Recommended Action`) with duplicate-check results, out-of-window labels, `order_id` metadata, split math, and the group's SplitLedger `url`.
```

### 4.5 Household Hygiene & Triage

Canonical file: [`docs/gemini-skills/splitledger-household-hygiene/SKILL.md`](./gemini-skills/splitledger-household-hygiene/SKILL.md)

```markdown
Run a household hygiene triage across @SplitLedger:

1. Call `list_groups` to get group IDs, currencies, categories, members, and web URLs, then call `get_group_summary` for net balances, `open_adjustments`, pending refunds in `recent_items` (`item_type: "refund"`, `status: "pending"`, factual `age_days`; capped by `limit`), and `mcp_window`. Optionally call `list_settlements` if reviewing recent settlements before undoing one (`delete_settlement`).
2. Run focused `search_expenses` sweeps inside `mcp_window`:
   - `refund_status: "pending"` (highlight stale pending refunds by `age_days`; do not combine with `include_refunds: false` or `has_receipt`)
   - `untagged: true` (mutually exclusive with `tag`)
   - `category: "Other"` (or uncategorized catch-all)
   - `has_receipt: false` (excludes refunds; prioritize larger/warranty-worthy purchases)
   - `recurring: false` (spot repeated charges that may need a recurring bill rule)
3. Call `list_recurring_bills` for due/overdue bills (`is_due: true` or `status: "due"`) and the 30/60/90-day `upcoming_schedule` (flag `upcoming_schedule.has_truncated_rules` / `upcoming_schedule.truncated_rule_ids` if present), plus `list_linkable_recurring_expenses` (`group_id`, required `rule_id`, optional `query`/`limit`) per active rule for unlinked past charges.
4. Call `list_suggestions` (`group_id`) to spot near-duplicate or inconsistent tags (`tags` includes in-window expenses plus active recurring rules) suitable for `merge_tags`.
5. Group findings into **Needs attention**, **Quick cleanups**, and **Nice to have**, explaining why each matters. Propose concrete batch actions (`update_expenses`, `update_refunds`, `link_expenses_to_recurring_bill`, `create_recurring_bills`, `confirm_recurring_bill` requiring `expected_run_date`, `skip_recurring_bill`, `merge_tags`) and wait for explicit confirmation before calling any write tool — clearly warning that `merge_tags` runs **group-wide** (not just inside `mcp_window`) and returns aggregate counts only (`updated_expenses`, `updated_recurring_rules`, `scope: "group_wide"`). Always check `isError`, top-level `status`, and (for batch tools) `summary` after writes; for read-only connections, output a copy-ready checklist with SplitLedger `url`s.
```

### 4.6 Monthly Closeout & Subscription Review

Canonical file: [`docs/gemini-skills/splitledger-monthly-closeout/SKILL.md`](./gemini-skills/splitledger-monthly-closeout/SKILL.md)

> Expands on [4.3 Monthly Spending Snapshot](#43-monthly-spending-snapshot) with `get_spending_summary`, optional in-window `by_payee` merchant rollups, and upcoming recurring bills.

```markdown
Run a monthly closeout and subscription review using @SplitLedger:

1. Call `list_groups` to identify the target group(s), `primary_currency`, members, and web URLs. Pick the target month (`YYYY-MM`, defaulting to current month or just-finished month early in the month) and scope (`"group"` or `"my_share"`).
2. Call `get_spending_summary` (`group_id`, `period: "month"`, `month`, `scope`, optional `category`/`tag`/`untagged: true` mutually exclusive with `tag`/`involved_only: true` when `scope` is `"group"`) for unrestricted period totals: net/gross/refunds (`pending_refunds_formatted` if non-zero), exact `my_share_formatted` (`my_share_minor`), `shared_vs_personal`, `fixed_vs_variable`, `by_category` with prior-period deltas, `by_tag`, `insights` (`category_movers`, current-month `pace`), and `trends`.
3. Optionally call `get_spending_summary` again with `include_by_payee: true` for in-window merchant rollups (up to 25 merchants in `by_payee`: `net_spend_formatted`, `visit_count`, `min_expense_formatted`, `max_expense_formatted`, `avg_expense_formatted`, `has_recurring`; check `by_payee_total_merchants` and surface `by_payee_hidden_expense_count` if non-zero) to spot price creep or untracked subscriptions (`has_recurring: false`).
4. Call `list_recurring_bills` for due/unconfirmed bills and the 30/60/90-day `upcoming_schedule` totals by payer and category (note `upcoming_schedule.has_truncated_rules` / `upcoming_schedule.truncated_rule_ids` if present).
5. Call `get_group_summary` (and optionally `list_settlements` with `limit: 5`) for current net balances, last settlement date, `open_adjustments`, and stale pending refunds in `recent_items` (`item_type: "refund"`, `status: "pending"`, `age_days`). For **USD** groups where I owe money, call `get_venmo_settle_link` (`to_member` is recipient); never call it for non-USD groups.
6. Deliver a crisp closeout brief. Offer optional follow-up writes (`confirm_recurring_bill` requiring `group_id`, `rule_id`, and `expected_run_date` from `next_run_date`, `skip_recurring_bill`, `create_recurring_bills`, `record_settlement`) only after explicit confirmation, checking `isError`, top-level `status`, and (for batch tools like `create_recurring_bills`) `summary` afterward; for read-only connections, include SplitLedger `url`s for one-tap follow-up.
```
