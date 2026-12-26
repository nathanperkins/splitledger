# Ledger, Splits, Tags, Reactions & Settlement Lines

## 1. Monetary Representation & Sign Conventions

### 1.1 Integer Minor Units (Why Not Subcents)
- All stored balances, expense totals, split shares, refund credits, and settlements use integer ISO 4217 minor units (`int64`, named `*_minor`), scoped by each record's `currency` code (default `"USD"`).
- Currency minor-unit exponents follow ISO 4217: e.g., `USD`/`EUR`/`GBP`/`CAD`/`AUD` = `2` (100 minor units per major unit, cents), `JPY`/`KRW` = `0` (whole units), and `KWD`/`BHD`/`OMR` = `3` (1000 minor units per major unit). Unknown currency codes default to `2`.
- **No subcent storage needed:** Storing fractional minor units creates unpayable balances (e.g., `$3.3333`) that cannot be transferred over Venmo or settled to exact zero. Instead, all intermediate math (percentages, share weights, itemized tax & tip ratios, proportional refunds) runs in full floating/rational precision and rounds to exact minor units using **largest-remainder allocation**, guaranteeing `sum(owed_minor) == amount_minor` strictly on every transaction.

### 1.2 Sign Conventions
Positive `net[U]` means **the group owes `U`**. Negative `net[U]` means **`U` owes the group**.

- **Expense:** `net[U] += paid[U] - owed[U]`
  - *Example:* Alex pays `$100.00` split `$50.00` / `$50.00` → Alex `+5000¢`, Sam `-5000¢`.
- **Confirmed Linked Refund:** `net[U] += credited[U] - received[U]` (details in [refunds.md](./refunds.md)).
- **Pending Refund:** Contributes `0¢` until confirmed.
- **Settlement (`from` pays `to` amount):** `net[from] += amount`, `net[to] -= amount`.
- **Post-Settlement Adjustment (per user `U`):** `delta[U] = updatedNet[U] - settledSnapshotNet[U]`.

---

## 2. Expenses, Group Default Split & Split Modes

Every expense records:
- `expense_date` (`YYYY-MM-DD`, location-agnostic calendar date)
- `payee` (optional store/vendor/recipient name, max 120 chars; at least one of `payee` or `description` is required)
- `description` (optional expense description/memo, max 200 chars; at least one of `payee` or `description` is required)
- `icon` (optional single emoji summarizing the entry, auto-suggested from category/tags/payee)
- `category` (one exclusive category from the group's customizable category list, e.g., `"Groceries"`, `"Dining"`, `"Pets"`, defaulting to `"Other"` if no signal matches)
- `tags[]` (freeform lowercase tags, e.g., `["groceries", "weekly", "date-night"]`)
- `metadata` (optional arbitrary JSON key/value map, up to 30 pairs, key ≤ 64 bytes, value ≤ 500 bytes, no control characters, duplicate trimmed keys rejected; e.g., `{"store": "Costco", "order_id": "1234"}`)
- `amount_minor`, `currency` (`"USD"`)
- `paid_by_user_id`, `split_mode`, `splits`
- `receipt_uri` (optional; see [architecture.md](./architecture.md))
- `import_fingerprint` (SHA-256 fingerprint of normalized date, integer cents, and payee name for duplicate detection)
- `items[]` (when itemized), `tax_minor`, `tip_minor`
- `comments[]`
- `reactions[]` (arbitrary list of `{ emoji, user_id, created_at }` entries on expenses and comments)

### 2.1 Group Default Split & Group Settings (Non-Retroactive)
- Each group stores a configurable default split rule (`default_split_mode` + `default_split_config`, e.g., `equal` or `percent: { Alex: 60, Sam: 40 }`) and an ordered list of exclusive `categories` (initialized with 11 starter categories: `Groceries`, `Dining`, `Household`, `Utilities`, `Housing`, `Transport`, `Travel`, `Shopping`, `Health`, `Entertainment`, `Other`).
- All new expenses created in the group (manual entry, receipt scan, recurring bills, and statement imports) pre-apply the group's default split unless overridden for that specific expense.
- **Changing a group's default split affects only future expenses** — it never modifies any existing open or settled expense.
- Each group's **Settings** tab (`/groups/:groupId/settings`) houses **General** settings (group name, optional emoji icon, `Simplify Debts`), **Categories** management (adding custom categories up to 50 total or removing non-`"Other"` categories while always retaining `"Other"` as fallback), **Default Split**, **Members & Invite** (member roster, single-use **Invite** link generation, and adding existing users), and active **Recurring Bills**, keeping the Balance card focused on everyday actions (**+ Add Expense**, **Scan Receipt**, and settling up). Changes to group name, icon, `Simplify Debts`, or `categories` via `PATCH /api/groups/{groupId}` record a `group_updated` activity log entry with structured before/after values (skipping no-op saves).
- **Non-destructive category removal:** Removing a category from Group Settings prevents new expenses from selecting it while preserving the historical category string on existing open expenses, settled snapshots, recurring rules, and pending import draft rows. Editing an unrelated field on an expense with an archived category preserves that category intact; reassigning it validates against the group's current categories.

### 2.2 Split Modes
1. **`equal`:** Divides evenly across selected participants; remainder cents go deterministically to sorted `user_id`s (e.g., `$10.00` split 3 ways → `$3.34`, `$3.33`, `$3.33`).
2. **`exact`:** Explicit cent amounts per participant; rejected unless `sum(amounts) == amount_minor`.
3. **`percent`:** Percentages summing to `100%` (±`0.05%`); largest-remainder allocation to exact cent.
4. **`shares`:** Positive numeric weights (e.g., `3:2`); largest-remainder allocation to exact cent.
5. **`itemized`:** Each line item is divided equally among its assigned people; `tax_minor` and `tip_minor` are allocated proportionally to each person's pre-tax subtotal via largest-remainder rounding.

### 2.3 Universal Duplicate Detection
- Every expense creation and update flow — **single manual entry**, **expense edits**, **receipt scanning**, **recurring bill confirmations**, and **statement imports** — computes `import_fingerprint = sha256(date|amount_minor|normalized_merchant)` (stored as `NULL` when normalized merchant text is empty) and shares the same duplicate detection rules.
- `POST /api/groups/{groupId}/expenses/check-duplicates` is rate-limited per user, queries active (non-deleted) group expenses within `±3` days or matching `import_fingerprint`, returns up to the top 20 matches without mutating data, and flags **any** active expense where either:
  - Its non-empty `fingerprint` equals an active expense's non-empty `import_fingerprint` (`exact_fingerprint`), or
  - An active expense has the exact same `amount_minor` and `expense_date` within `±3` days regardless of description/merchant — labeled `similar_expense` when normalized merchant **overlap coefficient** `|A ∩ B| / min(|A|, |B|) >= 0.4`, or `same_amount_date` otherwise.
- Matches are ranked strongest first: `exact_fingerprint` → `similar_expense` → `same_amount_date`, then smallest `|day_diff|`, highest `overlap_score`, newest `expense_date`, and ascending `expense_id`.
- Duplicate matches produce **non-blocking amber warnings** listing each matching expense (description, date, amount, payer, and match reason) and switch the submit button to **Add Anyway** / **Save Anyway**. If the user submits before the debounced check settles and matches are found, submission pauses once to show the alert banner; clicking **Add Anyway** / **Save Anyway** saves directly for the current `(description, date, amount)` values. Editing any of those fields clears the warning state.
- Each duplicate warning row also offers a **Replace** button that opens a confirmation preview (old vs. new fields, plus `Already settled -> Updated to -> Will settle next` via `preview-edit` when the match sits below a settlement line) and updates the matched expense in place via `PATCH /api/groups/{groupId}/expenses/{expenseId}` instead of creating a duplicate. Replacement preserves the expense's `id`, `comments`, `reactions`, `refunds`, chronological `activity_logs` history, `metadata` (merging supplied metadata pairs into existing pairs, or omitting `metadata` when no pairs are entered so existing metadata stays intact), and existing `receipt_uri` (in receipt scanning, a new photo is attached automatically when the target has no receipt, or kept intact unless the user explicitly opts to replace it). Active item-mode refund invariants are strictly enforced.

---

## 3. Categories, Tags, Auto-Suggestion & Arbitrary Reactions

### 3.1 Exclusive Category Alongside Freeform Tags & Metadata
- Every expense belongs to **exactly one exclusive `category`** chosen from the group's customizable category list (giving non-overlapping budget rollups that sum directly to Net Spend), while also supporting **multiple freeform `tags[]`** (for cross-cutting labels like `#costco`, `#date-night`, `#vet`, `#reimbursable`) plus optional multi-pair key/value **`metadata`** (edited via dynamic key/value rows with live duplicate-key and blank-key validation, 30-pair cap indicator, and full key/value display in Item Detail & History as well as before/after Activity Log diffs).
- **Group autocomplete suggestions (`GET /api/groups/{groupId}/suggestions`):** Returns the group's distinct normalized `tags[]` (from non-deleted expenses and active recurring rules) and `metadata_keys[]` (from non-deleted expenses), each ranked by frequency descending then alphabetically and capped at 200 entries. Tag inputs across Add Expense, Edit Expense, Scan Receipt, and Statement Import offer comma-token filtered clickable suggestion chips without blocking freeform new tags; metadata key inputs across Add Expense, Edit Expense, and Scan Receipt offer `<datalist>` autocomplete plus quick-add chips combining group metadata keys with helpful defaults (`order_id`, `store`, `note`, `receipt_ref`).
- **Auto-suggestion pipeline** (applied as editable suggestions on create, receipt scan, recurring creation, and statement import):
  - **Category suggestion priority** (always resolves to a category currently configured on the group, falling back to `"Other"`):
    1. **Deterministic description keyword rules:** Specific item/memo phrases on `description` (e.g., *Ibuprofen & bandages* → `Health`, *Yoga mat* → `Health`, *Coffee beans* → `Dining`) win first so the purchase reason overrides generic retail merchants.
    2. **Deterministic payee keyword rules:** Falls back to `payee` keywords (e.g., *Trader Joe's* → `Groceries`, *PG&E / Sonic* → `Utilities`, *BART / Parking* → `Transport`) when `description` has no keyword match.
    3. **Explicit tag signals:** Tags matching a configured group category name (including custom categories like `#pets` → `Pets`) or standard aliases (e.g., `#coffee` → `Dining`, `#rent` → `Housing`).
    4. **Group merchant history:** Reuses the category from previously recorded expenses keyed by `payee` (falling back to `description` when `payee` is empty), matching normalized keys or token overlap coefficient `>= 0.4` with at least two meaningful shared tokens.
    5. **Fallback:** `"Other"`.
    - Statement imports also honor an explicit CSV `Category` column (such as Splitwise exports) before falling back to the suggestion pipeline.
  - **Auto-tagging pipeline:** Reuses tags from group merchant history (exact normalized merchant key or overlap `>= 0.4` with `>= 2` meaningful shared tokens), local keyword rules, and AI suggestions during receipt scanning or opt-in PDF statement extraction.
- Both `payee` and `description` are rendered without repeating text when only one is set (or when both match case-insensitively).
- Filtering the ledger supports free-text search (payee, description, category, comments, adjustments, refunds), **exact category filtering** (`?category=`, case-insensitive), and **tag filtering** (`?tag=`) — filters never alter header balance totals.

### 3.2 Icon vs. Arbitrary Emoji Reactions
- `icon`: Optional single visual emoji next to the expense title for quick scannability (auto-suggested from tags/category/payee, user-editable).
- `reactions[]`: An **arbitrary list** of emoji reactions attached to any expense or comment (multiple members can react with any emoji, add multiple emojis, or toggle their own reaction off).

---

## 4. Per-User Settlement Lines & Post-Settlement Edits

Checkpoints are scoped **per user (`user_checkpoints` + `expense_user_snapshots`)**:

- **2-person groups (Household):** Because `net[A] == -net[B]`, both users hit `$0.00` on the same payment, so both receive a matching settlement line simultaneously.
- **3+ person groups (e.g., trip groups with Simplify Debts):** The moment Sam pays Sam's net balance and hits `0¢`, SplitLedger stamps a **Settlement Line** on **Sam's** view (`Settled up · Dec 15`) and snapshots Sam's share of every open item. Alex and Jordan continue seeing open items until *their* balances hit `$0.00`.
- **Partial payments:** Payments that leave `net[U] != 0` never stamp a settlement line; they appear as payment entries inside `U`'s open cycle.

```mermaid
flowchart TD
    A["User edits or deletes an expense E"] --> B{"Is E settled beneath user U's latest checkpoint?"}
    B -- No --> C["Update E in place above U's line; log full diff in item history"]
    B -- Yes --> D["Compute delta[U] = updatedNet[U] - settledSnapshotNet[U]"]
    D --> E{"Is delta[U] == 0?"}
    E -- Yes --> F["Delete any open adjustment for (E, U); U's settlement line stays clean"]
    E -- No --> G["Keep E's settled snapshot locked below U's line with 'Adjusted' badge"]
    G --> H["Upsert ONE combined Adjustment card for (E, U) above U's latest line"]
    H --> I["Show: Already settled -> Updated to -> Will settle next"]
```

### Rules
- **Unsettled edits:** Updating an unsettled expense updates its card directly in the main feed and appends a complete before/after diff to the item's activity log.
- **Locked settled snapshot:** Below `U`'s settlement line, the original settled amount and `U`'s settled share never change. An inline badge indicates e.g. `Adjusted +$20.00 above line` or `Removed above line`.
- **One combined Adjustment card per settled expense per open cycle:** Editing the *same* settled expense twice before the next settlement updates that single open Adjustment card so **"Already settled"** stays anchored to `U`'s settled snapshot while **"Updated to"** and **"Will settle next"** reflect the latest state. Both individual edits are recorded chronologically inside the item's full activity history.
- **Live edit preview:** Before saving an edit to a settled expense, the editor previews `Already settled -> Updated to -> Will settle next`.
- **Reverting to settled baseline:** Editing a settled expense back so `delta[U] == 0` deletes the open adjustment card automatically.
- **Delete & restore settled expense:** Soft-deleting places a **Reversal** adjustment card (`Already settled -> $0.00 -> Will settle next`) above `U`'s line; restoring removes or recomputes it.
- **Re-anchoring at next checkpoint:** When `U` next settles to `$0.00` (`C2`), open adjustments settle into `C2` and new `expense_user_snapshots` record the `C2` baseline. Future edits anchor to `C2`, not `C1`.
- **Multi-cycle settlement history:** Expanding **Show more** groups settled history by personal checkpoint (`C2`, then `C1`, … in descending sequence order). Each settlement line divider displays the triggering payment summary (e.g., `✓ Settled up · Dec 15 (C1) · Sam paid you $90.00 via Venmo`). Each checkpoint section displays all settlement payment(s) closed by that checkpoint (including earlier partial payments whose open cycle closed when that checkpoint hit `$0.00`), settled adjustment cards, and locked expense and refund snapshots. Unchanged expenses keep their original checkpoint snapshot so items are never duplicated across cycles.
- **Backdated expenses:** A newly created expense dated before `U`'s latest settlement line always lands **above** `U`'s settlement line with a `Backdated` badge.
- **Unaffected members:** In a 3+ person group, edits with `delta[M] == 0` leave member `M`'s settled view undisturbed.
- **Unified Item Detail & History:** Clicking an expense from *any* location (open cycle, below a settlement line, adjustment card, or linked refund card) opens the exact same complete chronological history view.

### 4.1 Settlement Details Page
- Route: `/groups/:groupId/settlements/:checkpointId` backed by `GET /api/groups/{groupId}/settlements/checkpoints/{checkpointId}` (scoped strictly to the checkpoint owner; returns `403` for other group members or non-members and `404` if not found in the group).
- Entry points: every settlement line divider on the **Ledger** feed (latest and prior `C{seq}` cycles) is an interactive button, and **Activity** log `settled` entries expose a **View Settlement** button when a caller-owned checkpoint matches.
- **Cycle timeline & metadata:** Displays the cycle label (`C{seq}`), settled date, covered period range (earliest to latest settled expense date, falling back to prior checkpoint settled date or the cycle's settled date), signed net balance settled, and all linked payment transfers (including earlier partial payments closed by this checkpoint; `total_payment_minor` is the unsigned gross transfer volume), with Previous / Next cycle navigation (`← C{seq-1}`, `C{seq+1} →`).
- **Spending graphs & filtering:** Shows Gross Spend, Confirmed Refunds (credited to their parent expense's category and tags), Net Spend, and Total Payments alongside interactive **Category Breakdown** and **Tag Breakdown** bar charts and filter chips (`?category=` and `?tag=`). Available filter chips are computed over the full unfiltered set of items contributing to spending rollups (settled expenses and settled refunds, excluding adjustment-only items) so chips stay stable and never lead to empty `$0` charts; `?category=` / `?tag=` filter `spending` aggregates on the server (returning the full item arrays), and the UI synchronizes the KPIs, bar charts, and settled items list.
- **Settled items & drill-down:** Lists settled adjustments (baseline → updated → delta), locked expense snapshots (excluding re-anchored adjustment snapshots to prevent double-counting, displaying live non-financial metadata—payee, description, icon, category, and date—with snapshot fallback while keeping amounts and shares locked, and showing an `Edited after cycle` badge when the live expense had a financial edit, adjustment, or deletion), and settled refund snapshots (displaying live description and refund date with snapshot fallback while keeping amounts and credits locked). Clicking any settled item opens Item Detail & History with **← Back to Settlement** returning directly to that exact cycle.

---

## 5. Venmo Settlements

- Each user stores an editable `venmo_handle` (`@handle`).
- **Settle Up (Venmo)** prefills the exact amount owed and recipient handle, offering:
  - Mobile deep link: `venmo://paycharge?txn=pay&recipients=<handle>&amount=<amt>&note=<note>`
  - Desktop/web fallback: `https://venmo.com/<handle>?txn=pay&amount=<amt>&note=<note>`
- Also supports recording `zelle`, `cash`, or `bank` transfers (full or partial).
- After completing the external transfer, the user clicks **Mark as Settled** to post the settlement entry (and stamp a settlement line when `net[U] == 0`).

---

## 6. Target Core Schema

- `users(id, email UNIQUE, name, avatar_url, venmo_handle, google_sub, created_at)`
- `groups(id, name, icon, default_split_mode, default_split_config_json, simplify_debts, categories_json, created_at)`
- `group_members(group_id, user_id, role, joined_at)`
- `expenses(id, group_id, payee, description, icon, category, tags_json, metadata_json, expense_date, amount_minor, currency, paid_by_user_id, split_mode, tax_minor, tip_minor, receipt_uri, import_fingerprint, deleted_at, created_by, created_at, updated_at)`
- `expense_splits(id, expense_id, user_id, owed_minor, share_value)`
- `expense_items(id, expense_id, name, amount_minor, quantity, assigned_user_ids_json)`
- `expense_comments(id, expense_id, user_id, body, created_at)`
- `reactions(id, group_id, entity_type, entity_id, user_id, emoji, created_at)`
- `settlements(id, group_id, from_user_id, to_user_id, amount_minor, method, note, settled_date, created_by, created_at)`
- `user_checkpoints(id, group_id, user_id, settlement_id, seq, settled_date, created_at)`
- `expense_user_snapshots(id, expense_id, user_checkpoint_id, user_id, payee, description, icon, category, expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at)`
- `adjustments(id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id, baseline_total_minor, baseline_splits_json, updated_total_minor, updated_splits_json, delta_minor, summary, settled_checkpoint_id, created_by, created_at, updated_at)`
- `activity_logs(id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at)`
