# Net Spending, Recurring Bills, Export & Web Push

## 1. Monthly Net Spending, Category Breakdown & Tag Breakdown

Each group provides a monthly summary view on the **Spending** tab focused on monthly analytics, exclusive category rollups, freeform tag rollups, interactive filtering, and CSV/JSON export:
- **Gross Spend:** Sum of non-deleted expenses dated in the selected `YYYY-MM`.
- **Confirmed Refunds:** Sum of non-deleted `confirmed` refunds dated in the selected `YYYY-MM`.
- **Net Spend:** `Gross Spend - Confirmed Refunds`.
- **Pending Returns:** Sum of `pending` refunds (shown separately; excluded from Net Spend until confirmed).

### Category & Tag Rollups + Interactive Filtering
- **Category Breakdown (`by_category`):** Every expense belongs to exactly one exclusive `category`, and linked refunds credit their parent expense's category. Because categories are mutually exclusive, `by_category` sums cleanly to Net Spend without overlap.
- **Tag Breakdown (`by_tag`):** Spending also breaks down by freeform `tags[]` (net of confirmed refunds inherited from the parent expense's tags). When an expense carries multiple tags (e.g., `["groceries", "costco"]`), it appears under each tag's rollup while **headline Net Spend counts the expense exactly once**.
- **Interactive Filtering (`?category=` & `?tag=`):** `GET /api/groups/{groupId}/spending` accepts optional `?category=` (case-insensitive exact match) and `?tag=` query parameters to recompute headline KPIs, `by_category`, and `by_tag`. The API always returns `available_categories` and `available_tags` computed across the full unfiltered month so filter chips remain stable while slicing data; clicking any chip or bar toggles that filter, and a **Clear filters** action resets both.

---

## 2. Recurring Bills (Multi-Cadence)

- When adding a normal (non-itemized) expense, a member can toggle **"Repeat"** and pick a **Frequency** (`weekly`, `biweekly`, `monthly` [default], `quarterly`, or `yearly`) to save a recurring rule inheriting that transaction's `payee`, `description`, `icon`, `category`, `tags[]`, `amount_minor`, `paid_by_user_id`, and split configuration (`split_mode = "default"` when using the group's default split, or storing the explicit `equal` / `exact` / `percent` / `shares` override), scheduled for the next cycle. API callers omitting `recurring_frequency` (or `frequency` on standalone rules) default to `monthly`. Standalone recurring rules can also be created directly.
- **Deterministic date advancement & clamping:**
  - `weekly`: advances `next_run_date` by `+7` calendar days.
  - `biweekly`: advances `next_run_date` by `+14` calendar days.
  - `monthly` (`+1` month), `quarterly` (`+3` months), and `yearly` (`+1` year): preserve the original anchor `day_of_month` (`1–31`) and clamp to the last calendar day of the target month so month-end and leap-day schedules recover on later cycles (e.g., Jan 31 → Feb 28/29 → Mar 31; quarterly anchor 31: Nov 30 → Feb 28/29 → May 31; yearly leap day: Feb 29, 2024 → Feb 28, 2025 → Feb 29, 2028).
- **Suggested-then-confirmed flow:** When a rule's due date arrives (`next_run_date <= today`), SplitLedger does **not** silently auto-post the expense. Instead, it surfaces a **Suggested Recurring Bill** card above the settlement line showing its cadence (`Every <Weekday>`, `Every other <Weekday>`, `Repeats monthly (day N)`, `Repeats quarterly (day N)`, or `Repeats yearly (day N)`) that contributes `$0.00` to balances until confirmed.
- Active and stopped recurring bills are listed with their cadence badge (plus weekday schedule for `weekly`/`biweekly` rules or anchor day for `monthly`/`quarterly`/`yearly` rules) and linked instance count under the group's **Settings** tab (with **View Recurring Bills** and direct rule detail shortcuts from recurring entries in the **Activity** tab).
- Clicking any recurring rule (or **Details / Edit** on a due suggestion card) opens the **Recurring Bill Detail & History** view (`/groups/:groupId/recurring/:ruleId`, backed by `GET /api/groups/{groupId}/recurring/{ruleId}`):
  - **Non-retroactive editing (`PATCH /api/groups/{groupId}/recurring/{ruleId}`):** Active rules can be edited for payee, description, icon, category, tags, expected amount, payer, cadence (`weekly`, `biweekly`, `monthly`, `quarterly`, `yearly`), anchor `day_of_month` (`1–31`), next due date, and split configuration (`default` or explicit `equal`/`exact`/`percent`/`shares`). Changes apply only to future occurrences and never modify previously posted expenses; stopped rules return `409 Conflict`.
  - **Linked instance history & cost trend:** Expenses created via `"Repeat"` or confirmed from a due suggestion automatically record `recurring_rule_id`. The detail view aggregates instance count, total, average, min–max range, latest delta vs. previous, a chronological trend bar visualization (up to the 12 most recent instances), and clickable expense rows showing payer, settled/open state, and your net share.
  - **Attach / detach existing expenses:** Members can link any existing non-deleted group expense (`POST /api/groups/{groupId}/recurring/{ruleId}/expenses`, searchable via `GET /api/groups/{groupId}/recurring/{ruleId}/linkable-expenses` capped at 50 results) or unlink an attached expense (`DELETE /api/groups/{groupId}/recurring/{ruleId}/expenses/{expenseId}`) from either the recurring detail view or the expense detail view without altering balances, splits, or settlement checkpoints. Re-attaching an already linked expense is idempotent (`200 OK`); linking an expense already attached to another rule reassigns it. All link/unlink and edit actions record `recurring_updated`, `recurring_linked`, or `recurring_unlinked` activity entries.
- Either group member can act on a due suggestion:
  - **Confirm** (optionally adjusting the amount, date, payer, or note if the bill changed) → atomically creates the expense above the settlement line linked via `recurring_rule_id` (preserving the rule's `category` even if later removed from Group Settings, and applying the group's *current* default split when `split_mode = "default"`) and advances `next_run_date` by one cadence period in a single transaction. Confirming the same due date a second time is rejected with `409 Conflict`, never creating a duplicate.
  - **Skip** → advances `next_run_date` by one cadence period without creating an expense.
  - **Stop repeating** → opens a cadence-aware confirmation dialog and deactivates the rule (`active = 0`).

---

## 3. Splitwise Import & Data Export

- **Splitwise CSV Import:** Handled through the ephemeral statement import flow ([statement-import.md](./statement-import.md)), honoring Splitwise's `Category` column when present and letting users bring over opening balances or historical expenses.
- **CSV Export:** Downloads `text/csv` containing expenses, `category`, `tags`, refunds, settlements, and checkpoint markers (with spreadsheet formula neutralization on free-text columns including `category`).
- **JSON Backup Export:** Downloads a complete lossless backup (`schema_version: 2`) of the group including group `categories`, expense `recurring_rule_id` links, expense and snapshot `category` values, tags, metadata, splits, itemized lines, user checkpoints, settlement-user checkpoint links (`settlement_user_checkpoints`), settled snapshots, adjustments, recurring rules (`recurring_rules` including `frequency` and `instance_count`), comments, raw and grouped reactions, and activity logs.

---

## 4. Web Push Notifications (PWA)

- Uses the standard Web Push API with VAPID keys — works on desktop browsers, Android Chrome, and installed iOS Home Screen PWAs (iOS 16.4+).
- **Simple controls:** A single per-device **Enable / Disable Notifications** toggle (no granular preference matrix).
- **Triggers:** Sends push notifications to *other* group members (never self-notifications) on:
  - Expense added
  - Expense edited (clearly flagging post-settlement adjustments above the settlement line)
  - Comment added or emoji reaction added
  - Refund logged or confirmed
  - Settlement payment recorded (noting when a settlement line checkpoint is stamped)
  - Recurring bill becomes due (prompting group members to confirm or adjust the suggested bill)

### Target Schema
- `recurring_rules(id, group_id, payee, description, icon, category, tags_json, amount_minor, currency, paid_by_user_id, split_mode, split_config_json, frequency, day_of_month, next_run_date, active, created_by, created_at, updated_at)`
- `expenses(..., recurring_rule_id REFERENCES recurring_rules(id) ON DELETE SET NULL, ...)`
- `push_subscriptions(id, user_id, endpoint UNIQUE, p256dh, auth_key, user_agent, created_at)`
