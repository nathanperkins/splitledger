# Net Spending, Monthly Budgets, Recurring Bills, Export & Web Push

## 1. Net Spending Analytics & Monthly Category Budgets

Each group provides a **Spending** tab (`/groups/:groupId/spending`) supporting **Monthly** (`month`), **Quarterly** (`quarter`), **Yearly** (`year`), and **All-Time** (`all_time`) views across `scope=group` (with optional `involved_only=true`) or `scope=my_share`, plus an orthogonal `shared_only=true` filter (*All expenses* vs. *Shared only*), backed by exact integer minor-unit aggregation (`internal/api/spending_aggregation.go`) and CSV/JSON export. Legacy `?view=tags` URLs redirect smoothly to `?period=all_time` while preserving `tag`, `untagged`, `scope`, and `shared_only`:
- **Gross Spend:** Sum of non-deleted expenses in the selected period and scope.
- **Confirmed Refunds:** Sum of non-deleted `confirmed` refunds in the selected period and scope.
- **Net Spend:** `Gross Spend - Confirmed Refunds`.
- **Pending Returns:** Sum of `pending` refunds (shown separately; excluded from Net Spend until confirmed).

### Period Analytics, Slices, Insights & Visuals
- **Period Granularities & Scopes (`GET /api/groups/{groupId}/spending`):** Supports `period=month` (`YYYY-MM`), `quarter` (`YYYY-Q1`..`YYYY-Q4`), `year` (`YYYY`), and `all_time`, with `scope=group` (default) or `scope=my_share` (caller's owed share minus caller's refund credits).
- **Analytics Slices & Insights:**
  - `shared_vs_personal`: Exact split between shared expenses and `split_mode = "personal"` entries.
  - `fixed_vs_variable`: Exact split between recurring-rule-linked (`fixed`) and one-off (`variable`) spend.
  - `top_merchants`: Top 8 merchants ranked by net spend descending (`SpendingSlicesCards`, with click-to-filter/highlight).
  - `insights`: Zero-LLM insights (`SpendingInsightsStrip`) highlighting top `category_movers` vs. prior bounded period and current-month `pace`.
  - `daily_net`: Active daily net spend points rendered as a **Calendar Heatmap** (`SpendingCalendarHeatmap`) for `period=month`.
  - `wrapped`: Summary highlights (`biggest_expense`, `most_visited_merchant`, `highest_spend_month`, `total_refunds_recovered_minor`, `by_member`) for `quarter`, `year`, and `all_time` (`SpendingWrappedCard`).
  - `trends` & `SpendingCompositionChart`: Adaptive chronological trend buckets with per-category net breakdowns (plus `GET /api/groups/{groupId}/spending/trends` for 1–12 month windows).
- **All-Time Tag Directory API (`GET /api/groups/{groupId}/spending/tags`):** Retained on the backend for backwards compatibility; lists all-time totals, counts, and date spans for every tag (plus untagged) respecting `scope=group|my_share` and `shared_only=true`. In the UI, tag drill-downs use the unified **All-Time** period with the `#tag` or **No tag** filter instead of a separate Tags view.
- **Category Breakdown (`by_category`):** Every expense has a primary `category` **and** optional per-item `category` overrides on stored line items (`expense_items.category`). Exact slice rollups (`AllocateExpenseCategories` / `AllocateRefundCategories`) allocate `tax_minor`, `tip_minor`, and uncategorized proportional items/discounts via signed largest-remainder rounding (while positive categorized proportional items stay in their explicit category). Linked `items`-mode refunds credit each refunded item's effective category directly, and other refund modes allocate proportionally across the parent's category slices. Because slice allocations conserve minor units strictly, `by_category` still sums cleanly to Net Spend without overlap.
- **Tag Breakdown (`by_tag`) & `"No tag"` bucket:** Spending breaks down by freeform `tags[]` (net of confirmed refunds inherited from the parent expense's tags). Untagged expenses (and their linked refunds) roll up into a `"No tag"` entry (`untagged: true`, with `has_untagged` controlling chip visibility). Multi-tagged expenses appear under each tag's rollup while **headline Net Spend counts the expense exactly once**.
- **Interactive Filtering (`?category=`, `?tag=`, `?untagged=true`, `?involved_only=true`, `?shared_only=true`):** `GET /api/groups/{groupId}/spending` accepts optional `?category=` (case-insensitive exact match), `?tag=`, `?untagged=true` (mutually exclusive with `?tag=`, returning `422` if both are supplied), `?involved_only=true` (*All group spending* vs. *Involving me*, where the caller is payer or non-zero split participant), and orthogonal `?shared_only=true` (*All expenses* vs. *Shared only*, excluding all `split_mode=personal` expenses—including the caller's own—and their linked refunds across both `group` and `my_share` scopes, `trends`, `tags`, `all_time` date bounds, CSV/JSON exports with `-shared-only` filename suffix, and MCP spending tools). `available_categories` and `available_tags` stay computed across the full unfiltered period so filter chips remain stable. In the UI, the unified top header bar (`SpendingHeaderCard`) houses **Budgets**, an anchored **Export** popover (**Export CSV** / **Export JSON**), period selector/stepper (**Monthly | Quarterly | Yearly | All-Time**), and a compact filter strip (**Group | My Share**, **Shared only**, **Involving me**, an accessible `ⓘ` help popover `SpendingFilterHelp` alongside `title` hover/focus hints explaining each scope/filter toggle, Category `<select>`, anchored **Tags** popover, and dismissible active-filter pills).
- **Card Order & Paginated Matching Expenses (`?include_items=true`):** Returns contributing `items[]` (expenses and refunds, including `category_breakdown` and `filtered_category_minor` for mixed-category items). `Category Breakdown` and `Tag Breakdown` render above `Spending Trends`, analytics slices, and the `Daily Activity` calendar heatmap. **Matching Expenses & Refunds** auto-expands near the top (below the KPI strip) whenever a breakdown drill-down filter (category, tag, untagged, day, or merchant) is active; when unfiltered, it stays available at the bottom collapsed by default (lazily fetching `?include_items=true` only when expanded via **Show expenses**). The matching list paginates client-side at **20 items per page** (`Previous` / `Next` and `Showing X–Y of N`).

### Optional Monthly Category Budgets (`033_monthly_budgets.sql`, `internal/api/budgets.go`)
- **Configuration (`GET/PUT/DELETE /api/groups/{groupId}/budgets`):** Groups may optionally configure an overall monthly budget (`scope_key = ''`) and up to **50** per-category monthly targets (`target_minor` `1..100000000000`, `alerts_enabled` toggle). `PUT` replaces targets atomically; `DELETE` clears all targets and alert history.
- **Shared Net Spend & Pace Calculation:** Evaluates **shared net spend** (`ExcludePersonal: true`, excluding `personal`-only expenses) for the requested `YYYY-MM` month, returning `spent_minor`, `remaining_minor`, `used_pct`, pro-rata `pace_delta_minor` (`spent_minor - pro_rata_target`), and `status`: `ok` (`< 80%`), `warning` (`80–99%`), or `over` (`>= 100%`). Also exposed read-only to MCP via `get_group_budgets`.
- **Current-Month Web Push Alerts (`budget_alert_events`):** When expenses or refunds touching the **current UTC month** cross `80%` or `100%` of an alert-enabled budget, `checkAndNotifyBudgetThresholds` dispatches deduplicated immediate Web Push alerts linking to `/groups/{groupId}/spending` (past-month backdated edits never fire retroactive alerts; jumping straight to `100%` records `80%` as well).

---

## 2. Recurring Bills (Multi-Cadence)

- When adding a normal (non-itemized) expense, a member can toggle **"Repeat"** and pick a **Frequency** (`weekly`, `biweekly`, `monthly` [default], `quarterly`, or `yearly`) to save a recurring rule inheriting that transaction's `payee`, `description`, `icon`, `category`, `tags[]`, `amount_minor`, `currency` (locked to group primary currency), `paid_by_user_id`, and split configuration (`split_mode = "default"` when using the group's default split, or storing the explicit `equal` / `exact` / `percent` / `shares` / `personal` override), scheduled for the next cycle. API callers omitting `recurring_frequency` (or `frequency` on standalone rules) default to `monthly`. Standalone recurring rules can also be created directly.
- **Deterministic date advancement & clamping:**
  - `weekly`: advances `next_run_date` by `+7` calendar days.
  - `biweekly`: advances `next_run_date` by `+14` calendar days.
  - `monthly` (`+1` month), `quarterly` (`+3` months), and `yearly` (`+1` year): preserve the original anchor `day_of_month` (`1–31`) and clamp to the last calendar day of the target month so month-end and leap-day schedules recover on later cycles (e.g., Jan 31 → Feb 28/29 → Mar 31; quarterly anchor 31: Nov 30 → Feb 28/29 → May 31; yearly leap day: Feb 29, 2024 → Feb 28, 2025 → Feb 29, 2028).
- **Suggested-then-confirmed flow:** When a rule's due date arrives (`next_run_date <= today`), SplitLedger does **not** silently auto-post the expense. Instead, it surfaces a compact clickable pending card (`DueRecurringCard`) above the settlement line showing its `Recurring due` badge, category badge, cadence detail (`Every <Weekday>`, `Every other <Weekday>`, `Repeats monthly (day N)`, `Repeats quarterly (day N)`, or `Repeats yearly (day N)`), payer/amount, and `$0.00 impact until confirmed`. Action controls (**Confirm**, **Skip**, **Edit Rule**, **Stop repeating**) live in the **Recurring Bill Detail & History** view rather than inline on the ledger card.
- Active and stopped recurring bills live in the dedicated top-level **Recurring** tab (`/groups/:groupId/recurring`, with `+ New Recurring Bill` and direct `Edit` / `Stop repeating` actions per active rule, plus direct rule detail shortcuts from recurring entries in **Activity**).
- Clicking any recurring rule or due card opens **Recurring Bill Detail & History** (`/groups/:groupId/recurring/:ruleId`, backed by `GET /api/groups/{groupId}/recurring/{ruleId}`):
  - **Non-retroactive editing (`PATCH /api/groups/{groupId}/recurring/{ruleId}`):** Active rules can be edited for payee, description, icon, category, tags, expected amount, payer, cadence (`weekly`, `biweekly`, `monthly`, `quarterly`, `yearly`), anchor `day_of_month` (`1–31`), next due date, and split configuration (`default` or explicit `equal`/`exact`/`percent`/`shares`/`personal`). Changes apply only to future occurrences and never modify previously posted expenses; stopped rules return `409 Conflict`.
  - **Linked instance history & cost trend:** Expenses created via `"Repeat"` or confirmed from a due suggestion automatically record `recurring_rule_id`. The detail view aggregates instance count, total, average, min–max range, latest delta vs. previous, a **newest → oldest** (reverse-chronological) trend bar visualization (up to the 12 most recent instances), and clickable expense rows showing payer, settled/open state, and your net share.
  - **Attach / detach existing expenses (single & bulk):** Members can link (`POST /api/groups/{groupId}/recurring/{ruleId}/expenses`, searchable via `GET .../linkable-expenses` capped at 50 results) or unlink (`DELETE .../expenses/{expenseId}`) individual expenses, or atomically bulk-link / bulk-unlink up to **200** expense IDs via `POST .../links` and `POST .../unlinks` (emitting a single summary activity entry when >1 item), without altering balances, splits, or settlement checkpoints. Re-attaching an already linked expense is idempotent (`200 OK`); linking an expense already attached to another rule reassigns it. All link/unlink and edit actions record `recurring_updated`, `recurring_linked`, or `recurring_unlinked` activity entries.
- Either group member can act on a due suggestion from `RecurringDetailView`:
  - **Confirm** (optionally adjusting the amount, date, payer, or note; adjusting amount on an `exact`-split rule scales shares proportionally via `AllocateExactWeights`) → atomically creates the expense above the settlement line linked via `recurring_rule_id` (preserving the rule's `category` even if later removed from Group Settings, and applying the group's *current* default split when `split_mode = "default"`), advances `next_run_date` by one cadence period, and queues a debounced partner push notification. Confirming the same due date a second time is rejected with `409 Conflict`, never creating a duplicate.
  - **Skip** → advances `next_run_date` by one cadence period without creating an expense.
  - **Stop repeating** → opens a cadence-aware confirmation dialog and deactivates the rule (`active = 0`). Existing linked expenses stay linked to the stopped schedule so history remains intact and the rule can be resumed anytime.
  - **Resume repeating (`POST /api/groups/{groupId}/recurring/{ruleId}/resume`)** → available from both the **Stopped Recurring Bills** list and the stopped rule detail header. Opens a confirmation modal prefilled with the next upcoming occurrence on or after today (`NextUpcomingRecurringDate`, preserving anchor-day clamping such as 31st → Feb 28/29 → Mar 31) and the expected amount (locked for `exact`-split rules; changing `amount_minor` on an `exact`-split rule returns `422`). Reactivates the rule (`active = 1`) while keeping all linked expenses intact, records a `recurring_resumed` activity entry with before/after diff, and rejects already-active rules with `409 Conflict`.

---

## 3. Splitwise Import & Data Export

- **Splitwise CSV / JSON Import:** Handled through the ephemeral statement import flow ([statement-import.md](./statement-import.md)), honoring Splitwise's `Category` column when present, converting `USD`/`JPY` with historical FX, and letting users bring over opening balances or historical expenses.
- **CSV Export:** Downloads `text/csv` containing expenses, `category`, `tags`, FX columns (`original_amount`, `original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date`, `fx_source`), refunds, settlements, and checkpoint markers (with spreadsheet formula neutralization on free-text columns including `category`).
- **JSON Backup Export:** Downloads a complete lossless backup (`schema_version: 2`) of the group including group `currency`, `categories`, `category_icons`, expense `recurring_rule_id` links, FX audit fields (`omitempty`), expense/item/snapshot `category` values, tags, metadata, splits, itemized lines (`allocation_mode`), user checkpoints, `settlement_user_checkpoints`, settled snapshots, adjustments, `recurring_rules` (including `frequency` and `instance_count`), comments, raw and grouped reactions, and activity logs.
- **Export safety caps:** `100,000` rows per section and `50 MiB` max payload.

---

## 4. Web Push Notifications (PWA)

- Uses the standard Web Push API with VAPID keys — works on desktop browsers, Android Chrome, and installed iOS Home Screen PWAs (iOS 16.4+).
- **Simple controls:** A single per-device **Enable / Disable Notifications** toggle (no granular preference matrix), plus `POST /api/push/test` (`5/min/user`). Subscription management (`POST/DELETE /api/push/subscribe`) enforces `20/min/user`, max `20` subscriptions/user, and `409 Conflict` if an endpoint already belongs to another user.
- **Debouncing & coalescing (`pending_push_notifications`):** Most group mutations coalesce per `(group_id, actor_user_id)` with a **2-minute sliding idle window** and **10-minute max wait cap** (flushed every `10s` and on graceful shutdown), summarizing bursts into one notification linking to Activity. **Immediate (non-debounced)** pushes are sent for **settlement payments** and **member joins via invite**.
- **Triggers:** Sends push notifications to *other* group members (never self-notifications) on:
  - Expense created, edited (flagging post-settlement adjustments above the settlement line), deleted, restored, or bulk-edited
  - Comment added or emoji reaction added
  - Refund logged, confirmed, or deleted
  - Settlement payment recorded (immediate; noting when a settlement line checkpoint is stamped) or deleted via MCP (`delete_settlement`, immediate)
  - Recurring bill confirmed (debounced)
  - Statement import committed (debounced summary)
  - Group settings or default split updated, stub member merged
  - Member joined via invite (immediate)
  - Monthly budget `80%` / `100%` threshold crossed in the current UTC month (immediate, deduplicated via `budget_alert_events`, sent to all subscribed group members)
- **App icon & in-app notification badges (`user_notification_state`):**
  - Unread counts are tracked server-side per user as `activity_logs` created by other users (`actor_user_id <> caller.id`) at or after `group_members.joined_at` and strictly after `user_notification_state.last_seen_at` (existing non-stub users are backfilled at `0` unread on upgrade).
  - `GET /api/notifications/unread` returns `{ total_unread, by_group, seen_at }`.
  - `POST /api/notifications/read` monotonically advances `last_seen_at` to `max(now, max_activity_created_at, existing.last_seen_at)` and returns `{ total_unread: 0, by_group: {}, cleared_total, cleared_by_group, seen_at }`.
  - Group Web Push deliveries resolve each recipient's live cross-group total unread count into `badge_count` (never blocking delivery on lookup failures). The Service Worker calls `navigator.setAppBadge(badge_count)` when no same-origin window is focused, and clears the OS badge on focused push, `notificationclick`, and app open/focus.
  - Opening or focusing the app immediately clears the OS badge and calls `POST /api/notifications/read`; cleared counts remain visible in-app on the **Activity** tab (and as a group badge/menu dot for other groups) until the user opens each group's **Activity** tab, without double-counting subsequent live updates.

### Target Schema
- `group_budgets(group_id, scope_key, category, target_minor, alerts_enabled, updated_by_user_id, updated_at)`
- `budget_alert_events(group_id, month, scope_key, threshold_pct, sent_at)`
- `recurring_rules(id, group_id, payee, description, icon, category, tags_json, amount_minor, currency, paid_by_user_id, split_mode, split_config_json, frequency, day_of_month, next_run_date, active, created_by, created_at, updated_at)`
- `expenses(..., recurring_rule_id REFERENCES recurring_rules(id) ON DELETE SET NULL, ...)`
- `push_subscriptions(id, user_id, endpoint UNIQUE, p256dh, auth, user_agent, created_at, updated_at)`
- `pending_push_notifications` (per `(group_id, actor_user_id)` debounce/coalesce queue)
- `user_notification_state(user_id PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, last_seen_at, updated_at)`
