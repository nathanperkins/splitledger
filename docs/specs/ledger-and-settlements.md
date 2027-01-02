# Ledger, Splits, Tags, Reactions & Settlement Lines

## 1. Monetary Representation & Sign Conventions

### 1.1 Integer Minor Units (Why Not Subcents)
- All stored balances, expense totals, split shares, refund credits, and settlements use integer ISO 4217 minor units (`int64`, named `*_minor`), scoped by each record's `currency` code (group primary currency, default `"USD"`).
- **API-supported currencies:** Strictly **`USD`** (exponent `2`, cents) and **`JPY`** (exponent `0`, whole yen). `CurrencyMinorUnitExponent` encodes the broader ISO table (`EUR`/`GBP`/`CAD`/`AUD` = `2`, `JPY`/`KRW` = `0`, `KWD`/`BHD`/`OMR` = `3`) for future extensibility; unknown codes default to `2`.
- **No subcent storage needed:** Storing fractional minor units creates unpayable balances (e.g., `$3.3333`) that cannot be transferred over Venmo or settled to exact zero. Instead, all intermediate math (percentages, share weights, itemized tax/tip/proportional ratios, proportional refunds) runs in exact precision and rounds to exact minor units using **largest-remainder allocation**, guaranteeing `sum(owed_minor) == amount_minor` strictly on every transaction.

### 1.2 Sign Conventions
Positive `net[U]` means **the group owes `U`**. Negative `net[U]` means **`U` owes the group**.

- **Expense:** `net[U] += paid[U] - owed[U]`
  - *Example:* Alex pays `$100.00` split `$50.00` / `$50.00` → Alex `+5000¢`, Sam `-5000¢`.
- **Confirmed Linked Refund:** `net[U] += credited[U] - received[U]` (details in [refunds.md](./refunds.md)).
- **Pending Refund:** Contributes `0¢` (`¥0`) until confirmed.
- **Settlement (`from` pays `to` amount):** `net[from] += amount`, `net[to] -= amount`.
- **Post-Settlement Adjustment (per user `U`):** `delta[U] = updatedNet[U] - settledSnapshotNet[U]`.

---

## 2. Expenses, Group Default Split & Split Modes

Every expense records:
- `expense_date` (`YYYY-MM-DD`, location-agnostic calendar date)
- `payee` (optional store/vendor/recipient name, max 120 chars; at least one of `payee` or `description` is required)
- `description` (optional expense description/memo, max 200 chars; at least one of `payee` or `description` is required)
- `icon` (optional single emoji **per-item override**, stored as `""` when omitted; resolved at display time via `item.icon → group.category_icons[category] → built-in default → 🧾`)
- `category` (primary category from the group's customizable category list, e.g., `"Groceries"`, `"Dining"`, `"Pets"`, defaulting to `"Other"` if no signal matches; individual line items may also carry optional `category` overrides)
- `tags[]` (freeform lowercase tags, e.g., `["groceries", "weekly", "date-night"]`)
- `metadata` (optional arbitrary JSON key/value map, up to 30 pairs, key ≤ 64 bytes, value ≤ 500 bytes, no control characters, duplicate trimmed keys rejected; e.g., `{"store": "Costco", "order_id": "1234"}`)
- `amount_minor`, `currency` (group primary currency: `"USD"` or `"JPY"`), plus optional FX audit columns (`original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date`, `fx_source`)
- `paid_by_user_id`, `split_mode`, `splits`, optional `recurring_rule_id`
- `receipt_uri` (optional; see [architecture.md](./architecture.md))
- `import_fingerprint` (SHA-256 fingerprint of normalized date, integer minor units, and payee name for duplicate detection)
- `items[]` (optional on **all 6 split modes** in the group's primary currency, with `allocation_mode` `"assigned"` or `"proportional"` and optional `category`), `tax_minor`, `tip_minor`
- `comments[]`
- `reactions[]` (arbitrary list of `{ emoji, user_id, created_at }` entries on expenses and comments)

### 2.1 Group Default Split & Group Settings (Non-Retroactive)
- Each group stores a configurable default split rule (`default_split_mode` + `default_split_config`, e.g., `equal` or `percent: { Alex: 60, Sam: 40 }`; `personal` is disallowed as a group default split), primary `currency` (`USD`/`JPY`, locked with `409 Conflict` once financial history exists), an ordered list of `categories` (initialized with 11 starter categories: `Groceries`, `Dining`, `Household`, `Utilities`, `Housing`, `Transport`, `Travel`, `Shopping`, `Health`, `Entertainment`, `Other`), and required default emoji icons per category (`category_icons_json` / `category_icons`).
- All new expenses created in the group (manual entry, receipt scan, recurring bills, and statement imports) pre-apply the group's default split unless overridden for that specific expense.
- **Changing a group's default split affects only future expenses** — it never modifies any existing open or settled expense.
- Each group's **Settings** tab (`/groups/:groupId/settings`) houses **General** settings (group name, optional emoji icon, primary `currency`, `Simplify Debts`), **Categories** management (adding custom categories up to 50 total with required non-empty emoji icons, editing `category_icons`, or removing non-`"Other"` categories while always retaining `"Other"` as fallback), **Default Split**, and **Members & Invite** (member roster, single-use **Invite** link generation, adding existing users, and owner **Merge…** for placeholder stub members). Recurring bills live on the dedicated **Recurring** tab (`/groups/:groupId/recurring`). Changes to group name, icon, `currency`, `Simplify Debts`, `categories`, or `category_icons` via `PATCH /api/groups/{groupId}` record a `group_updated` activity log entry with structured before/after values (skipping no-op saves).
- **Non-destructive category removal:** Removing a category from Group Settings prevents new expenses from selecting it while preserving the historical category string on existing open expenses, settled snapshots, recurring rules, and pending import draft rows. Editing an unrelated field on an expense with an archived category preserves that category intact; reassigning it validates against the group's current categories.

### 2.2 Split Modes (6 Modes)
1. **`equal`:** Divides evenly across selected participants; remainder minor units go deterministically to sorted `user_id`s (e.g., `$10.00` split 3 ways → `$3.34`, `$3.33`, `$3.33`).
2. **`exact`:** Explicit minor-unit amounts per participant; rejected unless `sum(amounts) == amount_minor`.
3. **`percent`:** Percentages summing to `100%` (±`0.05%`); largest-remainder allocation to exact minor unit.
4. **`shares`:** Positive numeric weights (e.g., `3:2`); largest-remainder allocation to exact minor unit.
5. **`itemized`:** Each line item has `allocation_mode` (`"assigned"` default or `"proportional"`):
   - **`assigned` items** divide equally among `assigned_user_ids` (deterministic remainder; negative amounts rejected with `422`).
   - **`proportional` items** (receipt-wide fees, shipping, CRV, or negative coupons/discounts) cannot have `assigned_user_ids`, require assigned items with a strictly positive subtotal, and are the **only** items allowed to have negative `amount_minor`. Negative proportional items cannot carry an explicit `category`.
   - The netted proportional pool `tax_minor + tip_minor + sum(proportional items.amount_minor)` allocates in a single pass via **`AllocateSignedExactWeights`** proportionally to each member's pre-tax assigned subtotal so `sum(owed_minor) == amount_minor`. If discounts push any member's share `< 0` or the grand total `<= 0`, the request is rejected with `422`.
6. **`personal`:** Assigns 100% (`amount_minor`) to `paid_by_user_id` (`user_net_minor == 0` for every member, `$0.00` balance impact). Rejects other participants or `exact`/`percent`/`shares` config; cannot be set as `groups.default_split_mode`; supported on expenses, recurring rules, and statement imports; allows unassigned stored `items[]`, `tax_minor`, and `tip_minor` (`assigned_user_ids` must be empty). In the Ledger feed, personal cards are visually de-emphasized at rest (muted dashed surface, `Personal` badge, `"No balance impact"` status, matching non-participant cards) when `user_net_minor === 0` and no open adjustment/removal exists, restoring full contrast on hover/focus/selection.

### 2.3 Split Editor, Stored Line Items & Add/Edit Expense UX
- **Stored line items on all split modes (`StoredLineItemsSection`):** Whenever `items[]` are attached on *any* split mode, `sum(items.amount_minor) + tax_minor + tip_minor == amount_minor` is strictly enforced (`ValidateItemsTotal`). Both **Add Expense** and **Edit Expense** expose optional non-itemized line items behind **+ Add receipt line items (optional)** (auto-expanded when items exist) with live `Items + tax + tip` sum comparison, a one-click **Sync total to $X.XX** button when mismatched, **Clear items** + **Undo clear**, and a foreign-currency guard disabling line items when `currency !== group.currency`. In **Edit Expense**, **Revert to settled** preserves attached items when their sum matches the settled snapshot or warns and clears them otherwise.
- **Reset to group default (Edit Expense):** `SplitEditor` displays `"Using group default (<label>)"` when the draft matches the group's default split, or a **`Reset to default (<label>)`** button when diverged, resetting split mode/weights to the group default while preserving meaningful attached line items, tax, and tip.
- **Negative line-item input UX:** Line-item amount inputs use `type="text"` to permit signed values. Typing a leading `-` or negative value on an `assigned` item auto-switches the row to **`proportional`** (clearing assignees and explicit category, announcing via `aria-live="polite"`), paired with a **`+ Add Discount / Fee`** button across `SplitEditor` and `ScanReceiptDialog`.
- **Add Expense "More options":** Primary fields (`Payee`, `Description`, `Date`, `Amount`, `Paid by`, `Category`) are visible immediately; secondary fields (`Currency`, `Icon override`, `Tags`, `Override group default split` / stored line items, `Initial comment`, `Metadata`, `Repeat` recurring schedule) collapse behind a **More options** toggle with a compact live summary badge (auto-expanding on validation/API errors inside collapsed fields).
- **Balance Card headline formatting:** Displays the unsigned formatted amount colored green (`tone-pos`) or red (`tone-neg`) with screen-reader text (`" owed to you"` / `" you owe"`), `"Settled up ($0.00)"` when zero, and contextual counterparty/checkpoint copy.

### 2.4 Universal Duplicate Detection
- Every expense creation and update flow — **single manual entry**, **expense edits**, **receipt scanning**, **recurring bill confirmations**, and **statement imports** — computes `import_fingerprint = sha256(date|amount_minor|normalized_merchant)` (stored as `NULL` when normalized merchant text is empty) and shares the same duplicate detection rules.
- `POST /api/groups/{groupId}/expenses/check-duplicates` accepts `payee` + `description`, is rate-limited per user, queries active (non-deleted) group expenses within `±3` days or matching `import_fingerprint`, returns up to the top 20 matches without mutating data, and flags **any** active expense where either:
  - Its non-empty `fingerprint` equals an active expense's non-empty `import_fingerprint` (`exact_fingerprint`), or
  - An active expense has the exact same `amount_minor` and `expense_date` within `±3` days regardless of description/merchant — labeled `similar_expense` when normalized merchant **overlap coefficient** `|A ∩ B| / min(|A|, |B|) >= 0.4`, or `same_amount_date` otherwise.
- Matches are ranked strongest first: `exact_fingerprint` → `similar_expense` → `same_amount_date`, then smallest `|day_diff|`, highest `overlap_score`, newest `expense_date`, and ascending `expense_id`.
- Duplicate matches produce **non-blocking amber warnings** listing each matching expense (description, date, amount, payer, and match reason) and switch the submit button to **Add Anyway** / **Save Anyway**. If the user submits before the debounced check settles and matches are found, submission pauses once to show the alert banner; clicking **Add Anyway** / **Save Anyway** saves directly for the current `(description, date, amount)` values. Editing any of those fields clears the warning state.
- Each duplicate warning row also offers a **Replace** button that opens a confirmation preview (old vs. new fields, plus `Already settled -> Updated to -> Will settle next` via `preview-edit` when the match sits below a settlement line) and updates the matched expense in place via `PATCH /api/groups/{groupId}/expenses/{expenseId}` instead of creating a duplicate. Replacement preserves the expense's `id`, `comments`, `reactions`, `refunds`, chronological `activity_logs` history, `metadata` (merging supplied metadata pairs into existing pairs, or omitting `metadata` when no pairs are entered so existing metadata stays intact), and existing `receipt_uri` (in receipt scanning, a new photo is attached automatically when the target has no receipt, or kept intact unless the user explicitly opts to replace it). When replacing an expense with a different amount and no replacement items supplied, stale non-itemized stored items are cleared explicitly. Active item-mode refund invariants are strictly enforced.

### 2.5 Pre-Save AI Expense Review
- On **Add Expense** and **Save Changes**, the client automatically calls `POST /api/groups/{groupId}/expenses/ai-review` (`internal/aireview/`, Gemini Interactions API with `store: false`, **5s backend timeout**, **5.5s client abort timeout**). While checking (`Reviewing…`), an inline **Skip & save now** button aborts the in-flight review and commits immediately with zero error or banner.
- **Silent fail-open:** Unconfigured (`GEMINI_API_KEY` unset), rate-limited (`30/min`, max `4` concurrent), quota-exceeded, provider errors, timeouts, skips, or responses with no actionable findings return/behave as silent pass-through (`200 status="unavailable"` logged on the backend only) and save immediately with no user-facing AI message.
- **Unmistakable Diff Card & cherry-picking:** Actionable findings replace the form before saving with a visual Diff Card showing new AI-discovered duplicates (deduplicated against `already_shown_duplicate_ids`), related recurring-rule or similar-expense matches, and proposed field changes sorted **financial first** (`Financial` badge) with red-tinted removed (`−`) and green-tinted added (`+`) chips, per-field checkboxes (all checked by default), `Select all` / `Select none` (when 2+ changes), **Back to Edit**, **Reject & Save As-Is**, and **Accept & Save** / **Accept N Changes & Save** / **Save Anyway**.
- **All-field proposals & safety invariants:** Prompts check spelling typos, merchant casing, extracting `payee` from `description`, decimal/amount typos, recurring rule links, near duplicates, payer/split consistency, dates, and metadata conventions. Sanitization strictly validates every proposed value:
  - **`amount_minor`** (`int64 > 0 && <= MaxLedgerAmountMinor`): suppressed when `has_items` is true, `split_mode` is `itemized` or `exact`, or currency differs from the group primary currency (`ValidateItemsTotal` and exact-sum invariants are never violated).
  - **`paid_by_user_id`**: validated strictly against group member IDs (emails are never sent to AI or returned); displayed as `OldName → NewName`.
  - **`split_mode`**: restricted to `"equal"` (all group member IDs as `participants`, clears `percents`/`exact_minor`/`shares`) or `"personal"` (clears `participants`/`percents`/`exact_minor`/`shares`); suppressed when `has_items && split_mode == "itemized"`.
  - **`expense_date`** (strict `YYYY-MM-DD`), **`payee`** (`<= 120` chars), **`description`** (`<= 200` chars), **`category`** (active group categories only), **`tags`** (`NormalizeTags`), **`icon`** (`<= 32` bytes), and **`metadata`** (max 30 entries, `converted_to_*` stripped).
- Editing a settled expense with proposed financial changes displays: *"Settled expense — accepting updates your next settlement adjustment."*

---

## 3. Categories, Tags, Auto-Suggestion & Arbitrary Reactions

### 3.1 Primary Category, Per-Item Overrides, Freeform Tags & Metadata
- Every expense has one primary `category` chosen from the group's customizable category list, **plus** optional per-item `category` overrides on stored line items (`expense_items.category`). When items span multiple categories (and `sum(items) + tax + tip == amount_minor`), `category_breakdown[]` allocates exact minor units across categories via `AllocateExpenseCategories` (signed largest-remainder distribution of tax, tip, and uncategorized proportional items; positive categorized proportional items keep their explicit category; negative proportional items forbid explicit categories) for Ledger badges, Item Detail, Settlement Details, and Spending rollups without double-counting.
- Every configured category requires a non-empty default emoji icon in `groups.category_icons_json` / `category_icons`.
- Expenses also support **multiple freeform `tags[]`** (for cross-cutting labels like `#costco`, `#date-night`, `#vet`, `#reimbursable`) plus optional multi-pair key/value **`metadata`** (edited via dynamic key/value rows with live duplicate-key and blank-key validation, 30-pair cap indicator, and full key/value display in Item Detail & History as well as before/after Activity Log diffs).
- **Group autocomplete suggestions (`GET /api/groups/{groupId}/suggestions`):** Returns the group's distinct normalized `tags[]` (from non-deleted expenses and active recurring rules), `metadata_keys[]` (from non-deleted expenses), `payees[]`, `descriptions[]`, and `payee_descriptions` (mapping each canonical returned payee to its top 10 paired descriptions). Tags and metadata keys are ranked by frequency descending then alphabetically (capped at 200 each); payees, descriptions, and per-payee descriptions trim/collapse internal whitespace, deduplicate case-insensitively using the latest date's casing, and rank by frequency descending, latest date descending, then case-insensitive label ascending (capped at 200 payees, 200 descriptions, and 10 descriptions per payee). Payee and Description inputs across Add Expense, Edit Expense, New Recurring Bill, and Statement Import use an accessible ARIA combobox (`AutocompleteInput`) with diacritic-/punctuation-insensitive matching (prefix > word-boundary prefix > substring), payee-paired description prioritization, keyboard navigation (`ArrowDown`, `ArrowUp`, `Enter`, `Escape`), IME composition safety (`isComposing`), and offline fallback derived from cached ledger items. Tag inputs across Add Expense, Edit Expense, Scan Receipt, and Statement Import offer comma-token filtered clickable suggestion chips without blocking freeform new tags; metadata key inputs across Add Expense, Edit Expense, and Scan Receipt offer `<datalist>` autocomplete plus quick-add chips combining group metadata keys with helpful defaults (`order_id`, `store`, `note`, `receipt_ref`).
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
- **Filtering, chronological view & bulk metadata edit:**
  - Filtering the ledger supports free-text search (payee, description, category, **per-item override categories**, **formatted canonical and original FX monetary amounts**, comments, adjustments, refunds), **multi-select category filtering** (repeated `?category=` to include and repeated `?exclude_category=` to exclude, case-insensitive, slice-aware on mixed-category receipts so a receipt stays visible when any non-excluded slice in `category_breakdown` remains), **multi-select tag filtering** (repeated `?tag=` plus combinable `?untagged=true` to include via OR union, and repeated `?exclude_tag=` plus `?exclude_untagged=true` to exclude), and **inclusive date-range filtering** (`?date_from=YYYY-MM-DD&date_to=YYYY-MM-DD`, validated as real ISO dates with `date_from <= date_to`) — filters combine via AND across dimensions (e.g., `#racing` excluding `#sim-racing`) and never alter header balance totals (settled settlements are hidden whenever any category, tag, or untagged include/exclude filter is active). `GET /api/groups/{groupId}/ledger` also returns unfiltered `available_tags[]` and `has_untagged` across open expenses, settled snapshots, non-caller settled expenses, and due recurring bills so every group tag (and `No tag`) is immediately selectable in the Ledger **All tags** popover even while settled history is collapsed. Applying a positive Ledger filter (tag, `No tag`, category, search query, or date range) in **By cycle** view automatically reveals matching settled history (skipping empty cycles with server-side cursor pagination via **Load older settled items** / **Show more settled items**) and restores the prior settled expansion state when filters are cleared (unless manually toggled). The Ledger UI reuses Spending's shared multi-select checkbox popovers (**All categories** and **All tags**, omitted when a group has no tags) alongside **Date: All** as visually unified toolbar controls: each popover supports inline search at `10+` options, a `Clear` action when active, combinable `No tag` filtering in **All tags**, a per-row `−` exclude button (including `No tag`, supporting simultaneous include + exclude in the same popover), and a dismissible active-filter pills strip (`Category: ...`, `Tag: #...`, `No tag`, red-tinted `Exclude: ...`, and `Clear filters`) below the toolbar row; **Date: All** opens a matching popover with quick presets (`All dates`, `This month`, `Last month`, `Last 30 days`, `Last 3 months`, `This year`), **Month**, **Around a date** (`±N days`, default `±7`, range `1–90`), and **Custom** bounds, automatically switching to **Chronological** view (unless overridden via `view=grouped`), syncing query parameters in the URL (`month`, `year`, `around` + `days`, `from`/`to`), and offering **View in Spending →** for month/year ranges.
  - `GET /api/groups/{groupId}/ledger?view=chronological` returns a flat date-descending feed with cursor pagination and `Open`/`Settled` badges.
  - `PATCH /api/groups/{groupId}/expenses/bulk` updates category, tags, metadata, or recurring links on up to **200** open or settled expenses without altering balances, snapshots, or checkpoints.

### 3.2 Icon Override vs. Arbitrary Emoji Reactions
- `icon`: Optional single emoji **override** on an expense (stored as `""` when blank; `AddExpenseDialog` no longer pre-fills `icon` from `suggestTags`, though `/api/tags/suggest` still computes and returns `icon`). Resolved at display time via `item.icon → group.category_icons[category] → built-in default → 🧾`.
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
- **Multi-cycle settlement history:** Expanding **Show more** groups settled history by personal checkpoint (`C2`, then `C1`, … in descending sequence order). Each settlement line divider displays the triggering payment summary (e.g., `✓ Settled up · Dec 15 · Sam paid you $90.00 via Venmo ›`; checkpoint label `C1` stays in the API DTO and Settlement Details view). Each checkpoint section displays all settlement payment(s) closed by that checkpoint (including earlier partial payments whose open cycle closed when that checkpoint hit `$0.00`), settled adjustment cards, and locked expense and refund snapshots. Unchanged expenses keep their original checkpoint snapshot so items are never duplicated across cycles.
- **Backdated open items:** Any open expense or open refund dated strictly before `U`'s latest settlement line (`is_backdated: true`) lands **above** `U`'s settlement line; in **By cycle** view, backdated open items are grouped flat beneath a single `Backdated · before <date>` section divider directly above the settlement line (without per-card `Backdated` badges or prior-month headers).
- **Unaffected members:** In a 3+ person group, edits with `delta[M] == 0` leave member `M`'s settled view undisturbed.
- **Unified Item Detail & History:** Clicking an expense from *any* location (open cycle, below a settlement line, adjustment card, or linked refund card) opens the exact same complete chronological history view.

### 4.1 Settlement Details Page
- Route: `/groups/:groupId/settlements/:checkpointId` backed by `GET /api/groups/{groupId}/settlements/checkpoints/{checkpointId}` (scoped strictly to the checkpoint owner; returns `403` for other group members or non-members and `404` if not found in the group).
- Entry points: every settlement line divider on the **Ledger** feed (latest and prior `C{seq}` cycles) is an interactive button, and **Activity** log `settled` entries expose a **View Settlement** button when a caller-owned checkpoint matches.
- **Cycle timeline & metadata:** Displays the cycle label (`C{seq}`), settled date, covered period range (earliest to latest settled expense date, falling back to prior checkpoint settled date or the cycle's settled date), signed net balance settled, and all linked payment transfers (including earlier partial payments closed by this checkpoint; `total_payment_minor` is the unsigned gross transfer volume), with Previous / Next cycle navigation (`← C{seq-1}`, `C{seq+1} →`).
- **Spending graphs & filtering:** Shows Gross Spend, Confirmed Refunds (respecting **per-item category overrides** via `AllocateExpenseCategories` / `AllocateRefundCategories` and returning `category_breakdown`, crediting `items`-mode refunds to each refunded item's effective category and other modes proportionally across parent slices), Net Spend, and Total Payments alongside interactive **Category Breakdown** and **Tag Breakdown** bar charts and filter chips (`?category=` and `?tag=`). Available filter chips are computed over the full unfiltered set of items contributing to spending rollups (settled expenses and settled refunds, excluding adjustment-only items) so chips stay stable and never lead to empty `$0` charts; `?category=` / `?tag=` filter `spending` aggregates on the server (returning the full item arrays), and the UI synchronizes the KPIs, bar charts, and settled items list.
- **Settled items & drill-down:** Lists settled adjustments (baseline → updated → delta), locked expense snapshots (excluding re-anchored adjustment snapshots to prevent double-counting, displaying live non-financial metadata—payee, description, icon, category, and date—with snapshot fallback while keeping amounts and shares locked, and showing an `Edited after cycle` badge when the live expense had a financial edit, adjustment, or deletion), and settled refund snapshots (displaying live description and refund date with snapshot fallback while keeping amounts and credits locked). Clicking any settled item opens Item Detail & History with **← Back to Settlement** returning directly to that exact cycle.

### 4.2 Activity Log Diffs, Burst Grouping, AI Provenance & Timestamps
- **Structured line-item, tax & tip edit diffs:** `edited` entries capture `tax_minor`, `tip_minor`, and `items[]` (id, name, amount, qty, assignees, category, `allocation_mode`) in `before_json`/`after_json`; the UI renders priority-sorted diff lines (financial lines never collapsed; items matched by ID → signature → name showing `+added`, `-removed`, and modified fields, capped at 8 parts + `+N more`). No-op `PATCH` saves skip activity logging and push notifications.
- **Consecutive burst grouping:** Collapses consecutive same-group/same-actor/same-month/same-source/same-client entries within a 5-minute gap and 10-minute total span for expense, refund, comment, and recurring actions (including coalescing interleaved `recurring_created` + `recurring_linked` setup bursts into `"created N recurring bills and linked M expenses"`), with shared single-field highlights and expandable child rows.
- **AI agent provenance:** `activity_logs` stamps `source` (`'web'` or `'mcp'`, with legacy `NULL` grouped under `web`) and snapshots sanitized `oauth_client_name` (strips control/bidi/format runes, collapses whitespace, caps at 120 runes) so revoked grants keep their label. Activity feed renders a `via <ClientName>` (or `via AI`) badge; Activity Detail displays `Recorded via: AI agent (...)`. `GET /api/groups/{groupId}/activity` supports `?source=web|mcp`, `?q=`, `?category=`, `?actor_user_id=`, `?month=`, `?tz=`, and keyset pagination.
- **Full timestamp tooltips & detail views:** `DateBadge` renders `<time title="..." aria-label="...">` with full localized date, time, and timezone (`MMM D, YYYY, H:MM AM/PM TZ`) for timestamps (and collapsed local time ranges for grouped bursts), while Item Detail History and Activity Detail panels display full `formatEventDateTime` timestamps.

---

## 5. Venmo Settlements

- Each user stores an editable `venmo_handle` (`@handle`).
- **Settle Up (Venmo)** prefills the exact amount owed and recipient handle, offering:
  - Mobile deep link: `venmo://paycharge?txn=pay&recipients=<handle>&amount=<amt>&note=<note>`
  - Desktop/web fallback: `https://venmo.com/<handle>?txn=pay&amount=<amt>&note=<note>`
- **USD-only guard:** Venmo links (`GET .../venmo-link`) and Venmo settlements (`POST .../settlements` with `method: "venmo"`) are strictly restricted to **USD in USD groups** (`422 Unprocessable Entity` otherwise).
- Also supports recording `zelle`, `cash`, or `bank` transfers (full or partial, in `USD` or `JPY`).
- After completing the external transfer, the user clicks **Mark as Settled** to post the settlement entry (and stamp a settlement line when `net[U] == 0`).
- **Two-step handoff & return reminder:** Public Venmo P2P deep links are one-way and cannot redirect back to SplitLedger automatically. After clicking **Open Venmo App** or **Open Venmo Web**, the **Settle Up** dialog advances to **Step 2 · Confirm in SplitLedger** (demoting **Open Venmo App** to secondary style so **Mark as Settled** is the sole primary CTA, and updating to a *"Welcome back"* prompt when focus/visibility returns). Launching Venmo also stores a user-scoped pending handoff in `localStorage` (`splitledger:venmo_handoff_v1:<userId>`, 24-hour TTL, cleared on settle, dismiss, or sign-out) so if the mobile OS reloads the PWA on return, the Ledger tab displays a **Finish Venmo settlement?** banner with 1-tap confirmation, **Edit Details**, **Dismiss**, and a duplicate-payment guard when the balance is already settled.

---

## 6. Target Core Schema

- `users(id, email UNIQUE, name, avatar_url, avatar_emoji, avatar_color, avatar_uri, is_stub, venmo_handle, google_sub, created_at)`
- `groups(id, name, icon, currency, default_split_mode, default_split_config_json, simplify_debts, categories_json, category_icons_json, created_at)`
- `group_members(group_id, user_id, role, joined_at)`
- `expenses(id, group_id, payee, description, icon, category, tags_json, metadata_json, expense_date, amount_minor, currency, original_amount_minor, original_currency, fx_rate, fx_rate_date, fx_source, paid_by_user_id, split_mode, tax_minor, tip_minor, receipt_uri, import_fingerprint, recurring_rule_id, deleted_at, created_by, created_at, updated_at)`
  - `split_mode`: `CHECK (split_mode IN ('equal', 'exact', 'percent', 'shares', 'itemized', 'personal'))`
- `expense_splits(id, expense_id, user_id, owed_minor, share_value)`
- `expense_items(id, expense_id, name, amount_minor, quantity, assigned_user_ids_json, category, allocation_mode)`
  - `CHECK (allocation_mode = 'proportional' OR amount_minor >= 0)`
- `expense_comments(id, expense_id, user_id, body, created_at)`
- `reactions(id, group_id, entity_type, entity_id, user_id, emoji, created_at)`
- `settlements(id, group_id, from_user_id, to_user_id, amount_minor, currency, original_amount_minor, original_currency, fx_rate, fx_rate_date, fx_source, method, note, settled_date, created_by, created_at)`
- `user_checkpoints(id, group_id, user_id, settlement_id, seq, settled_date, created_at)`
- `settlement_user_checkpoints(settlement_id, user_id, user_checkpoint_id)`
- `expense_user_snapshots(id, expense_id, user_checkpoint_id, user_id, payee, description, icon, category, expense_date, total_minor, paid_by_user_id, owed_minor, user_net_minor, splits_json, created_at)`
- `adjustments(id, group_id, expense_id, affected_user_id, kind, baseline_checkpoint_id, baseline_total_minor, baseline_splits_json, baseline_user_net_minor, updated_total_minor, updated_splits_json, updated_user_net_minor, delta_minor, summary, settled_checkpoint_id, created_by, created_at, updated_at)`
- `activity_logs(id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, source, oauth_client_name, created_at)`
