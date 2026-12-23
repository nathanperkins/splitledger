# Net Spending, Recurring Bills, Export & Web Push

## 1. Monthly Net Spending & Tag Breakdown

Each group provides a monthly summary view showing:
- **Gross Spend:** Sum of non-deleted expenses dated in the selected `YYYY-MM`.
- **Confirmed Refunds:** Sum of non-deleted `confirmed` refunds dated in the selected `YYYY-MM`.
- **Net Spend:** `Gross Spend - Confirmed Refunds`.
- **Pending Returns:** Sum of `pending` refunds (shown separately; excluded from Net Spend until confirmed).

### Tag Rollups
- Spending breaks down by freeform `tags[]` (net of confirmed refunds inherited from the parent expense's tags).
- When an expense carries multiple tags (e.g., `["groceries", "costco"]`), it appears under each tag's rollup while **headline Net Spend counts the expense exactly once**.

---

## 2. Recurring Monthly Bills

- Templates define: `description`, `icon`, `tags[]`, `amount_cents`, `paid_by_user_id`, optional split override (defaults to the group's **default split**), `day_of_month` (`1–28`), and `next_run_date` (`YYYY-MM-DD`).
- Materializing due rules (`next_run_date <= today`) creates the expense above the settlement line and advances `next_run_date` by one calendar month atomically in a single transaction so running twice never produces duplicates.

---

## 3. Splitwise Import & Data Export

- **Splitwise CSV Import:** Handled through the ephemeral statement import flow ([statement-import.md](./statement-import.md)), letting users bring over opening balances or historical expenses.
- **CSV Export:** Downloads `text/csv` containing expenses, tags, refunds, settlements, and checkpoint markers.
- **JSON Backup Export:** Downloads a complete lossless backup of the group including splits, itemized lines, user checkpoints, settled snapshots, adjustments, comments, reactions, and activity logs.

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

### Target Schema
- `recurring_rules(id, group_id, description, icon, tags_json, amount_cents, paid_by_user_id, split_mode, split_config_json, day_of_month, next_run_date, active, created_at)`
- `push_subscriptions(id, user_id, endpoint UNIQUE, p256dh, auth_key, user_agent, created_at)`
