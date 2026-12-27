# Linked Refunds

## 1. Design Approach: User Action Backed by a Linked Record

In the UI, a refund is simply an **"Add Refund"** action directly on an existing expense — there is no disconnected "negative expense" workaround. Under the hood, refunds are stored as a **linked `refunds` record** referencing `expense_id` rather than overwriting the parent expense.

**Why a linked record works cleanly:**
- Preserves the original purchase date and settled snapshot below any settlement line while putting the refund on its actual refund date **above** the line.
- Supports refunding either an **entire order** or **individual items** (such as one returned item from a multi-item Amazon, Costco, or Target order) while automatically honoring how the original payment was split.
- Supports refunds issued to a **different person** than the original payer (e.g., store credit/voucher).
- Cleanly tracks a **`pending` → `confirmed`** lifecycle while waiting for card credits to post.
- Distinguishes real merchant returns from typo edits inside the parent expense's unified **Item Detail & History** view.
- Lets imported credit-card statement refund rows link directly to their parent purchase.

The data boundary stays small and modular so the UX can evolve easily (e.g., inline refund chips vs. standalone feed cards) without changing the underlying ledger math.

---

## 2. Refund Modes & Balance Sign Convention

```text
net[U] += credited[U] - received[U]
```

Every refund uses one of four modes:

1. **`full` (entire order):** Reverses the parent expense's exact original `expense_splits`. Works identically whether the original payment was split equally, by exact amounts, by percentage, by shares, or itemized with tax and tip.
2. **`items` (single or multiple items on any order with stored `items[]`, e.g., Amazon/Costco/Target):**
   - User selects one or more assigned line items from the parent expense (and the returned `quantity` when the original item has `quantity > 1`).
   - Defaults `amount_minor` to `selected_items_subtotal + proportional_net_pool`, where the netted proportional pool is `tax_minor + tip_minor + sum(proportional items.amount_minor)` (including both positive proportional fees/shipping and negative proportional discounts/coupons), scaled by `selectedSubTotal / parentSubtotal` with signed half-up rounding, and capped at the parent expense's remaining refundable balance (`parent.amount_minor - sum(active_refunds.amount_minor)`). If proportional discounts drive the computed default `<= 0` and no explicit `amount_minor` is provided, the request is rejected with `422 Unprocessable Entity`. The amount remains editable (up to the remaining refundable balance) if the merchant deducted a return-shipping/restocking fee or issued a different credit.
   - `refundable_items[]` excludes proportional items (`allocation_mode != "assigned"`) and `$0` items (`amount_minor <= 0`). Attempting to directly refund a proportional item in `items` mode is rejected with `422 Unprocessable Entity`.
   - On **`itemized`** expenses, splits the refund **strictly according to each selected item's original assignees** — 100% to a single person for a solo-assigned item, or divided among the item's original assignees for a shared item.
   - On **non-itemized** expenses (`equal`, `exact`, `percent`, `shares`, `personal`) that have stored `items[]`, splits the computed refund **according to the parent expense's actual `owed_minor` split ratio** using largest-remainder cent conservation (no per-item assignees required; on `personal` expenses, 100% credits the payer).
   - Tracks cumulative refunded quantities per `expense_item_id` (excluding soft-deleted refunds) so the UI shows remaining refundable quantities and rejects attempts to refund more than the un-refunded quantity.
   - Protects referenced stored items from deletion, quantity reduction below already-refunded quantities, reducing `amount_minor` below already-refunded minor units (`409 Conflict`), or switching an already-refunded item's `allocation_mode` to `"proportional"` (`409 Conflict`), and prevents switching away from `itemized` while active item refunds exist. Restoring a soft-deleted `items` refund whose item was deleted or changed to `proportional` is also rejected with `409 Conflict`.
3. **`proportional` (partial order refund):** Scales any partial refund amount across all participants strictly in proportion to the parent expense's overall split ratio (e.g., 60/40 stays 60/40) using largest-remainder cent conservation.
4. **`custom` (explicit per-person amounts):** Credits exact amounts per participant (must sum strictly to `amount_minor`), handling single-person item returns on non-itemized orders.

**Cumulative Refund Cap & Lifecycle Guards:** Across all modes (including imported statement refunds), active refunds (both `pending` and `confirmed`, excluding soft-deleted refunds) may never exceed the parent expense's `amount_minor`. Requests exceeding `remaining_refundable_minor` are rejected with `422 Unprocessable Entity` on creation/import, creating or restoring a `full` refund when any active refund already exists is rejected with `409 Conflict`, restoring a soft-deleted refund that would exceed the cap is rejected with `409 Conflict`, editing a parent expense to lower `amount_minor` below its active refunded total is rejected with `409 Conflict`, and deleting an expense with active linked refunds is rejected with `409 Conflict`. Refunds must match the group's primary currency (`USD` or `JPY`, `422` otherwise).

**Recipient:** Defaults to the parent expense's `paid_by_user_id`, editable to any member in the group.

---

## 3. Lifecycle: Pending vs. Confirmed

- **`pending`:** Displayed above affected users' settlement lines with a **Confirm credit** button. Contributes **`0¢`** (`¥0`) to balances, does **not** subtract from monthly Net Spend, and **remains open across settlement checkpoints** until confirmed. In both the Ledger feed and Item Detail, pending refund cards are visually muted at rest (dashed border, muted badges/amounts, no net-delta row in the feed, showing `"$0.00 balance impact until confirmed · stays open across settlement lines"`), restoring full contrast on hover/focus.
- **`confirmed`:** Immediately applies `credited[U] - received[U]` above affected users' settlement lines, subtracts from monthly Net Spend (crediting each refunded item's effective category in `items` mode or allocating proportionally across the parent's category slices in other modes via `AllocateRefundCategories`, under the parent expense's tags), and settles cleanly at the next user checkpoint.
- **Settled refund immutability:** Once a refund has been captured in `refund_user_snapshots`, its status cannot be toggled, and it cannot be soft-deleted or restored (`409 Conflict`).

---

## 4. Target Schema

- `refunds(id, group_id, expense_id, description, refund_date, amount_minor, currency, received_by_user_id, mode, refunded_items_json, splits_json, status, note, deleted_at, created_by, created_at, updated_at)`
  - `mode`: `CHECK (mode IN ('full', 'items', 'proportional', 'custom'))`
  - `refunded_items_json`: JSON array of `{ expense_item_id, quantity, amount_minor }` populated when `mode = 'items'` (default `'[]'`).
- `refund_user_snapshots(id, refund_id, expense_id, user_checkpoint_id, user_id, description, refund_date, amount_minor, received_by_user_id, credited_minor, user_net_minor, splits_json, created_at)` tracks settled refund snapshots per user checkpoint.
