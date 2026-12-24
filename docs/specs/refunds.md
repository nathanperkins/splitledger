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
   - User selects one or more line items from the parent expense (and the returned `quantity` when the original item has `quantity > 1`).
   - Defaults `amount_cents` to `selected_items_subtotal + proportional_original_tax` (and tip if applicable), capped at the parent expense's remaining refundable balance (`parent.amount_cents - sum(active_refunds.amount_cents)`) so discounted non-itemized receipts never default above remaining paid dollars; still editable (up to the remaining refundable balance) if the merchant deducted a return-shipping/restocking fee or issued a slightly different credit.
   - On **`itemized`** expenses, splits the refund **strictly according to each selected item's original assignees** — 100% to a single person for a solo-assigned item, or divided among the item's original assignees for a shared item.
   - On **non-itemized** expenses (`equal`, `exact`, `percent`, `shares`) that have stored `items[]`, splits the computed refund **according to the parent expense's actual `owed_cents` split ratio** using largest-remainder cent conservation (no per-item assignees required).
   - Tracks cumulative refunded quantities per `expense_item_id` (excluding soft-deleted refunds) so the UI shows remaining refundable quantities and rejects attempts to refund more than the un-refunded quantity.
   - Protects referenced stored items from deletion or quantity reduction below already-refunded quantities on any split mode, and prevents switching away from `itemized` while active item refunds exist.
3. **`proportional` (partial order refund):** Scales any partial refund amount across all participants strictly in proportion to the parent expense's overall split ratio (e.g., 60/40 stays 60/40) using largest-remainder cent conservation.
4. **`custom` (explicit per-person amounts):** Credits exact amounts per participant (must sum strictly to `amount_cents`), handling single-person item returns on non-itemized orders.

**Cumulative Refund Cap:** Across all modes (including imported statement refunds), active refunds (both `pending` and `confirmed`, excluding soft-deleted refunds) may never exceed the parent expense's `amount_cents`. Requests exceeding `remaining_refundable_cents` are rejected with `422 Unprocessable Entity` on creation/import, restoring a soft-deleted refund that would exceed the cap is rejected with `409 Conflict`, and editing a parent expense to lower `amount_cents` below its active refunded total is rejected with `409 Conflict`.

**Recipient:** Defaults to the parent expense's `paid_by_user_id`, editable to any member in the group.

---

## 3. Lifecycle: Pending vs. Confirmed

- **`pending`:** Displayed above affected users' settlement lines with a **Confirm credit** button. Contributes **`0¢`** to balances, does **not** subtract from monthly Net Spend, and **remains open across settlement checkpoints** until confirmed.
- **`confirmed`:** Immediately applies `credited[U] - received[U]` above affected users' settlement lines, subtracts from monthly Net Spend (under the parent expense's tags), and settles cleanly at the next user checkpoint.

---

## 4. Target Schema

- `refunds(id, group_id, expense_id, description, refund_date, amount_cents, currency, received_by_user_id, mode, refunded_items_json, splits_json, status, note, deleted_at, created_by, created_at, updated_at)`
  - `mode`: `CHECK (mode IN ('full', 'items', 'proportional', 'custom'))`
  - `refunded_items_json`: JSON array of `{ expense_item_id, quantity, amount_cents }` populated when `mode = 'items'` (default `'[]'`).
- Settled status per user tracks via `user_checkpoints` snapshots when confirmed.
