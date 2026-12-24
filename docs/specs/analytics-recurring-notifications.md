# Net Spending, Recurring Bills, Export & Web Push

## 1. Monthly Net Spending & Tag Breakdown

Each group provides a monthly summary view on the **Spending** tab focused on monthly analytics, tag rollups, and CSV/JSON export:
- **Gross Spend:** Sum of non-deleted expenses dated in the selected `YYYY-MM`.
- **Confirmed Refunds:** Sum of non-deleted `confirmed` refunds dated in the selected `YYYY-MM`.
- **Net Spend:** `Gross Spend - Confirmed Refunds`.
- **Pending Returns:** Sum of `pending` refunds (shown separately; excluded from Net Spend until confirmed).

### Tag Rollups
- Spending breaks down by freeform `tags[]` (net of confirmed refunds inherited from the parent expense's tags).
- When an expense carries multiple tags (e.g., `["groceries", "costco"]`), it appears under each tag's rollup while **headline Net Spend counts the expense exactly once**.

---

## 2. Recurring Monthly Bills

- When adding a normal (non-itemized) expense, a member can toggle **"Repeat monthly"** to save a recurring rule inheriting that transaction's `description`, `icon`, `tags[]`, `amount_cents`, `paid_by_user_id`, and split configuration (`split_mode = "default"` when using the group's default split, or storing the explicit `equal` / `exact` / `percent` / `shares` override), scheduled for the next calendar month. Standalone recurring rules can also be created directly.
- **Month-end clamping (`1–31`):** Rules store the original `day_of_month` (`1–31`) and `next_run_date` (`YYYY-MM-DD`). Advancing to the next calendar month clamps `day_of_month` to the last day of that target month (e.g., Jan 31 → Feb 28/29 → Mar 31).
- **Suggested-then-confirmed flow:** When a rule's due date arrives (`next_run_date <= today`), SplitLedger does **not** silently auto-post the expense. Instead, it surfaces a **Suggested Recurring Bill** card above the settlement line that contributes `$0.00` to balances until confirmed.
- Active recurring bills are listed and managed under the group's **Settings** tab (with **View Recurring Bills** shortcuts from recurring entries in the **Activity** tab).
- Either group member can act on a due suggestion:
  - **Confirm** (optionally adjusting the amount, date, payer, or note if the bill changed) → atomically creates the expense above the settlement line (applying the group's *current* default split when `split_mode = "default"`) and advances `next_run_date` by one calendar month in a single transaction. Confirming the same due date a second time is rejected with `409 Conflict`, never creating a duplicate.
  - **Skip** → advances `next_run_date` by one calendar month without creating an expense.
  - **Stop repeating** → deactivates the rule (`active = 0`).

---

## 3. Splitwise Import & Data Export

- **Splitwise CSV Import:** Handled through the ephemeral statement import flow ([statement-import.md](./statement-import.md)), letting users bring over opening balances or historical expenses.
- **CSV Export:** Downloads `text/csv` containing expenses, tags, refunds, settlements, and checkpoint markers.
- **JSON Backup Export:** Downloads a complete lossless backup of the group including tags, metadata, splits, itemized lines, user checkpoints, settlement-user checkpoint links (`settlement_user_checkpoints`), settled snapshots, adjustments, recurring rules (`recurring_rules`), comments, raw and grouped reactions, and activity logs.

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
  - Recurring monthly bill becomes due (prompting group members to confirm or adjust the suggested bill)

### Target Schema
- `recurring_rules(id, group_id, description, icon, tags_json, amount_cents, currency, paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date, active, created_by, created_at, updated_at)`
- `push_subscriptions(id, user_id, endpoint UNIQUE, p256dh, auth_key, user_agent, created_at)`
