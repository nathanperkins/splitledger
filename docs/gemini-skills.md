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

SplitLedger's `/mcp` server exposes **31 tools** across two OAuth scopes:

| Scope | Tools |
|---|---|
| **`ledger:read` (13 tools)** | `list_groups`, `get_group_summary`, `search_expenses`, `get_expense_detail`, `get_monthly_spending`, `list_recurring_bills`, `get_recurring_bill`, `list_linkable_recurring_expenses`, `check_duplicate_expenses`, `get_venmo_settle_link`, `list_activity_events`, `list_suggestions`, `get_fx_rate` |
| **`ledger:write` (18 tools)** | `add_expenses`, `update_expenses`, `delete_expenses`, `restore_expenses`, `add_refunds`, `update_refunds`, `delete_refunds`, `record_settlement`, `delete_settlement`, `confirm_recurring_bill`, `skip_recurring_bill`, `create_recurring_bills`, `update_recurring_bills`, `stop_recurring_bills`, `link_expenses_to_recurring_bill`, `unlink_expenses_from_recurring_bill`, `update_group_categories`, `add_comments` *(requires `ledger:write` scope granted during OAuth consent; batch tools accept 1–25 items per call; recurring bulk link/unlink accept 1–200 in-window expense IDs atomically; `add_expenses` supports `equal`, `exact`, `percent`, `shares`, `itemized`, and `personal` split modes, optional group-currency `items[]`/`tax`/`tip`, and atomic `possible_duplicate` detection)* |

**What this means for the Skills below:**
- **Weekly settle-up check** and **Monthly spending snapshot** run end-to-end with `ledger:read` (and can optionally confirm/skip due bills or record settlements after explicit confirmation when `ledger:write` is granted).
- **Log a receipt photo** extracts items/tax/tip, asks for split assignments, runs `check_duplicate_expenses` (with `candidates`), and logs directly via `add_expenses` after confirmation when `ledger:write` is granted (or outputs a copy-ready breakdown and SplitLedger group link for read-only connections).
- **Statement reconciliation:** To reconcile a bi-weekly card statement in chat, pair `list_recurring_bills` → `search_expenses` → `check_duplicate_expenses` (batch `candidates`, up to 25) → `confirm_recurring_bill` / `add_refunds` / `add_expenses`.
- **Setting up recurring bills:** Inspect repeated charges with `search_expenses` (same payee/similar description and consistent cadence/amount across recent months), check `list_recurring_bills` to avoid duplicates, create one or more rules with `create_recurring_bills` (optionally passing per-bill `link_expense_ids` atomically), and discover/link past matching in-window charges via `list_linkable_recurring_expenses` → `link_expenses_to_recurring_bill`.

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

> **Tip:** Both **Weekly settle-up check** and **Monthly spending snapshot** work great as recurring **Gemini Tasks** (for example, Sunday evenings or the 1st of each month) — mention `@SplitLedger` in your Task prompt so Gemini invokes the connector automatically.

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

1. Extract from the receipt image: merchant (`payee`), date (`YYYY-MM-DD`), `currency`, line `items[]` (`name`, `quantity`, decimal `amount` as line total; use `allocation_mode: "proportional"` for coupons/discounts or shared fees, with signed negative decimal `amount` allowed on `proportional` items only and omitting `assigned_to`/`category`), `tax`, `tip`, and total `amount` as a human-readable decimal string (e.g. `"42.50"` USD, `"1500"` JPY — never pre-multiply to cents). Flag any blurry or unreadable values.
2. Call `list_groups` to fetch my groups, `primary_currency`, `default_split`, `categories`, `members`, and `url`.
3. Ask me in one concise prompt to confirm:
   - Which group, who paid (`"me"`/`"self"` resolves to me), and how to split (default split, `equal`, `exact`, `percent`, `shares`, `personal` with optional unassigned `items[]`/`tax`/`tip`, or `itemized` line-item assignments with group-currency `items[]`/proportional tax/tip).
   - Optional category and tags.
4. Once `group_id`, `date`, `amount`, and `payee` are known, call `check_duplicate_expenses` (passing `candidates: [{ date, amount, currency, payee }]` when the receipt currency matches the group's `primary_currency`) and surface any matches—including `{ "outside_mcp_window": true }` redacted matches.
5. If `add_expenses` is available (`ledger:write` granted), ask for final confirmation before calling `add_expenses`. After the call, always check `isError`, top-level `status`, and `summary`: never claim items were saved on `failed`, `possible_duplicate`, `outside_mcp_window`, or `partial_failure`; on `partial_failure`, report per-item outcomes and never retry items that already succeeded (and only pass `force: true` after confirmation on `possible_duplicate`). For read-only connections, state that clearly and output a copy-ready expense + split breakdown along with the group's SplitLedger `url` so I can enter it in one tap.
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
