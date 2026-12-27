# Multi-Currency & Historical FX Conversion

## 1. Scope & Supported Currencies

SplitLedger supports a configurable **group primary currency** and historical foreign-currency entry/import with exact integer minor-unit storage.

- **Supported allowlist (v1):** `USD` (ISO 4217 minor-unit exponent `2`, cents) and `JPY` (exponent `0`, whole yen).
- **Default currency:** `USD` for all new and pre-existing groups and records.
- **Normalization:** API and domain validators trim whitespace and uppercase currency codes before allowlist checking (e.g., `" jpy "` → `"JPY"`). Any code outside the allowlist is rejected with `422 Unprocessable Entity`.
- **Future ISO 4217 extensibility:** Minor-unit exponent helpers (`CurrencyMinorUnitExponent` in Go, `currencyExponent` in TS) already encode exponents for `USD`/`EUR`/`GBP`/`CAD`/`AUD` (`2`), `JPY`/`KRW` (`0`), and `KWD`/`BHD`/`OMR` (`3`). Adding a new currency in the future requires:
  1. Expanding the supported-currency allowlist in domain validation and SQLite `CHECK` constraints (table rebuild where needed).
  2. Mapping its display symbol in both Go and TypeScript formatters.
  3. Confirming decimal/rate format support (e.g., scientific notation handling if ultra-small rates such as `1e-5` are needed).

---

## 2. Group Primary Currency Model

- Every group has a single primary `currency` (`USD` or `JPY`, default `USD`).
- **Canonical ledger math:** All balances, splits, itemized tax/tip allocations, linked refunds, recurring rules, settlement lines, post-settlement adjustments, spending charts, and net-balance checks operate strictly in the **group's primary currency** minor units.
- **Immutability after financial history:** A group's primary currency may be updated via `PATCH /api/groups/{groupId}` **only when the group has zero financial history** (no expenses — including soft-deleted expenses that may be restored — no settlements, no refunds, no recurring rules, and no pending/committed import draft rows targeting the group).
  - Attempting to change `currency` on a group with existing financial history is rejected with **`409 Conflict`**.
  - Sending the group's *current* currency (no-op) succeeds without conflict.
  - Changing `currency` on an empty group records a `group_updated` activity log entry with before/after values.

---

## 3. Canonical vs. Original Money Storage

Foreign-currency transactions are converted at entry/import time and persisted with both their canonical primary-currency amount and original-currency audit fields:

| Column | Type / Constraint | Semantics |
|---|---|---|
| `currency` | `TEXT NOT NULL DEFAULT 'USD'` | Always equals the **group's primary currency**. |
| `amount_minor` | `INTEGER` (existing column) | Converted canonical amount in `currency` minor units. |
| `original_amount_minor` | `INTEGER NULL` (`> 0` when set) | Entered/imported amount in `original_currency` minor units. |
| `original_currency` | `TEXT NULL` (`'USD'` or `'JPY'`) | Source currency code when foreign; `NULL` when same as primary currency. |
| `fx_rate` | `TEXT NULL` | Exact positive fixed-point decimal string representing `1 original_currency = fx_rate currency` (e.g., `"0.00649"` for `JPY → USD`, `"154.25"` for `USD → JPY`). |
| `fx_rate_date` | `TEXT NULL` | Provider `effective_date` (`YYYY-MM-DD`) for `frankfurter_v2`, or the transaction/override date for `manual`. |
| `fx_source` | `TEXT NOT NULL DEFAULT ''` | `''` (no conversion / same currency), `'frankfurter_v2'`, or `'manual'`. |

*(Note: Issue #101 originally wrote `frankfurter`; the canonical persisted value is `'frankfurter_v2'` to match the Frankfurter v2 endpoint. API responses for same-currency `GET /api/fx/rate` queries return transient source `'identity'`, which is never persisted to SQLite.)*

### Tuple Consistency Invariant
- **Same-currency transaction** (`original_currency == NULL` or equal to group primary currency): `original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date` MUST all be `NULL`, and `fx_source` MUST be `''`.
- **Cross-currency transaction** (`original_currency != currency`): `original_amount_minor > 0`, `original_currency`, `fx_rate`, `fx_rate_date` MUST all be non-null, and `fx_source` MUST be `'frankfurter_v2'` or `'manual'`.
- Applies to `expenses`, `settlements`, and `import_draft_rows`.
- `refunds` and `recurring_rules` inherit the group's primary `currency` (no foreign-currency audit fields in v1).

---

## 4. Conversion, Rounding & Conservation Invariants

1. **Exact rational math (`big.Rat`):** Conversions never use IEEE-754 `float64`. Given integer `srcMinor >= 0`, `srcCurrency`, `dstCurrency`, and strict positive decimal `rateText`:
   ```text
   converted = srcMinor * rate * 10^(exp(dstCurrency) - exp(srcCurrency))
   ```
   - `JPY (exp 0) → USD (exp 2)`: `¥5,000 * 0.00649 * 10^2 = 3245¢ ($32.45)`.
   - `USD (exp 2) → JPY (exp 0)`: `$10.00 (1000¢) * 154.25 * 10^-2 = 1542.5 → ¥1,543`.
2. **Strict positive decimal rate syntax:** Rates must match `^(?:\d+(?:\.\d+)?|\.\d+)$` after trimming, max 64 characters, and evaluate to `> 0`. Signs (`+`/`-`), scientific notation, fractions (`1/3`), `NaN`, and `Inf` are rejected. Same-currency conversions accept an empty rate or `"1"` and reject any other rate.
3. **Half-up rounding:** For non-negative rational `num / denom` with `quot, rem = QuoRem(num, denom)`, increment `quot` iff `2 * rem >= denom`.
4. **Reject converted `<= 0`:** Although the low-level helper may return `0` when `srcMinor == 0` or a tiny amount rounds below `0.5` destination minor units, all API/import write paths persisting ledger entries MUST reject `converted <= 0` with `422 Unprocessable Entity` (or skip with an explicit warning during import).
5. **`int64` overflow safety:** If the rounded quotient does not fit in `int64`, conversion returns an error (`422` at API layer). Formatting computes magnitude in `uint64` so `math.MinInt64` never overflows.
6. **Exact split remainder conservation:** Split calculations (`equal`, `exact`, `percent`, `shares`, `itemized`, `personal`) and Splitwise import exact-split conversions run strictly **after** converting the canonical total to primary-currency minor units, allocating remainders via largest-remainder rounding (tie-breaking by sorted `user_id` ascending). Consequently:
   - `sum(owed_minor) == amount_minor` strictly on every expense.
   - `sum(LifetimeNet(U) for U in group) == 0` strictly across every group.
   - `OpenCycleNet(U) == LifetimeNet(U)` strictly for every member `U`.
   - `personal` split assigns 100% of the canonical converted amount to `paid_by_user_id` (`user_net_minor == 0`).
   - Primary-currency proportional and negative proportional line items work identically in both `USD` and `JPY` groups using exact `big.Int` signed largest-remainder allocation (`AllocateSignedExactWeights`).
7. **Live edit & adjustment compatibility:** Post-settlement edits compare canonical primary-currency `amount_minor` and `splits`, so editing a foreign-currency expense (amount, original currency, or FX rate) flows through the existing adjustment card and snapshot invariants without special cases.

---

## 5. FX Rate Provider & Caching Rules

- **Provider:** Frankfurter v2 public reference rate API (ECB daily rates, no API key required):
  ```text
  GET {baseURL}/v2/rate/{base}/{quote}?date=YYYY-MM-DD
  ```
  Default `baseURL`: `https://api.frankfurter.dev`. Timeout: `10s`.
- **SQLite cache (`fx_rates`):** Keyed by `(base_currency, quote_currency, rate_date)` where `rate_date` is the **requested** `YYYY-MM-DD` date. Stores `effective_date`, `rate_text`, `source`, and fixed-width UTC `fetched_at`.
  - Check constraints enforce supported currencies (`USD`/`JPY`), `base_currency <> quote_currency`, `source IN ('frankfurter_v2', 'manual')`, and non-empty `rate_date`, `effective_date`, `rate_text`, `fetched_at`.
- **Weekends, holidays & `effective_date`:** ECB does not publish rates on weekends or TARGET holidays. Frankfurter returns the prior business day's rate with `date = effective_date`.
  - Responses with `effective_date > reqDate` are rejected as invalid.
  - Responses with `effective_date <= reqDate` are valid.
- **Permanent-cache eligibility:**
  - **Cache permanently:** `reqDate < todayUTC`, OR (`reqDate == todayUTC` AND `effective_date == reqDate`). Past weekend/holiday dates (`reqDate < todayUTC`, `effective_date < reqDate`) are safe to cache permanently because historical ECB rates never change.
  - **Do NOT cache permanently:** Future dates (`reqDate > todayUTC`), OR same-day responses whose `effective_date < reqDate` (e.g., before ECB publishes today's rate or on a weekend/holiday today), so provisional/lagging rates are never frozen permanently.
- **Negative error cache:** Failed upstream lookups are cached in memory for `30s` (`DefaultErrorCacheTTL`, bounded to `256` entries) to avoid hammering Frankfurter during outages.
- **Uncached lookup rate limits:** Per-user (`FX_USER_PER_MIN_LIMIT=60/min`) and global outbound (`FX_GLOBAL_PER_MIN_LIMIT=120/min`) limits apply strictly to **uncached** upstream fetches (`429 Too Many Requests` + `Retry-After`). DB cache hits, identity lookups, negative-cache hits, and coalesced singleflight waiters do not consume quota.
- **Same-currency fast path:** When `base == quote`, return `{ rate: "1", effective_date: reqDate, source: "identity" }` without touching SQLite or HTTP.
- **Singleflight deduplication:** Concurrent cache misses for the same `(base, quote, reqDate)` share a single outbound HTTP request. Caller cancellation decrements the waiter count and cancels the underlying fetch only when zero waiters remain.
- **Manual override precedence & cache isolation:**
  - Per-transaction manual FX overrides supplied by a user **take precedence** over provider lookups for that transaction (storing `fx_source = 'manual'`) and **MUST NOT** be written to the shared `fx_rates` cache so one user's bank/card rate never pollutes rates seen by other users or groups.
  - If a row in `fx_rates` already has `source = 'manual'` (e.g., seeded/admin override), `UpsertFXRate` leaves it untouched (`WHERE fx_rates.source <> 'manual'`).
- **No HTTP I/O inside SQLite write locks:** FX rate fetching runs strictly **outside** SQLite write transactions. Write handlers resolve all required FX rates first, then open the transaction to validate and persist rows.

---

## 6. API Contract

### 6.1 Rate Lookup: `GET /api/fx/rate`
- **Auth:** Authenticated session required (`401` if unauthenticated).
- **Query params:** `base` (required, `USD`/`JPY`), `quote` (required, `USD`/`JPY`), `date` (optional, valid calendar `YYYY-MM-DD`, defaults to today UTC; bounded to `1999-01-04` through `todayUTC + 1 day`).
- **Response (`200 OK`):**
  ```json
  {
    "base": "JPY",
    "quote": "USD",
    "requested_date": "2026-12-20",
    "effective_date": "2026-12-18",
    "rate": "0.00649",
    "source": "frankfurter_v2"
  }
  ```
- **Errors:** `422` for unsupported currency, malformed date, or date outside `1999-01-04..todayUTC+1`; `429` + `Retry-After` when uncached FX lookup limits are exceeded; `502`/`503` when the upstream provider fails or returns an invalid payload (never silently fabricates a rate).

### 6.2 Groups
- `POST /api/groups`: Accepts optional `currency` (`USD`/`JPY`, default `USD`). Rejects unsupported codes with `422`.
- `PATCH /api/groups/{groupId}`: Accepts optional `currency`. Rejects unsupported codes with `422`; rejects changing currency after any financial history exists with `409 Conflict`. Concurrent group currency changes during in-flight expense/settlement/recurring/import writes also return `409 Conflict`. Records `group_updated` activity log on change.
- Group DTOs always include `currency`.

### 6.3 Expenses
- `POST /api/groups/{groupId}/expenses`, `PATCH /api/groups/{groupId}/expenses/{expenseId}`, and `POST /api/groups/{groupId}/expenses/{expenseId}/preview-edit` accept:
  - `amount_minor` and `currency` (optional; defaults to group primary currency) — when `currency` differs from group primary currency, `amount_minor` is interpreted as the original foreign-currency amount and triggers FX conversion. *(Request bodies do not accept `original_amount_minor` or `original_currency` directly.)*
  - `fx_rate` (optional strict positive decimal string) — when supplied for a foreign currency, treated as a **manual override** (`fx_source = 'manual'`) without calling Frankfurter or writing to `fx_rates`.
  - `fx_rate_date` (optional `YYYY-MM-DD`) — overrides the date recorded for manual overrides.
- When `fx_rate` is omitted for a foreign currency, the server resolves the rate via `fx.Service.GetRate(ctx, originalCurrency, groupCurrency, expenseDate)` before opening the write transaction.
- **Exact splits conversion:** `resolveExactSplitsForFX` automatically converts foreign-currency `exact_minor` shares via largest-remainder rounding when their sum equals the entered foreign `original_amount_minor`.
- **PATCH partial-edit rules:** Editing `amount_minor` *without* specifying `currency` treats `amount_minor` as canonical group-currency minor units and clears stale FX metadata; editing `fx_rate`/`fx_rate_date` alone on an existing foreign expense preserves its existing `original_currency` and `original_amount_minor`.
- **Edit back to primary currency clears stale FX:** Updating a foreign-currency expense back to the group's primary currency MUST clear `original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date` to `NULL` and reset `fx_source` to `''`.
- **Canonical validation:** App-layer validation strictly verifies `expenses.currency` equals the group's primary currency (and is in the allowlist), compensating for the legacy `001_phase1_core.sql` column lacking a SQLite `CHECK`.
- **Itemized & stored line items (layer behavior):**
  - **REST API:** Rejects `split_mode == "itemized"` on foreign-currency expenses with `422`. For non-itemized modes (`equal`, `exact`, `percent`, `shares`, `personal`, or group default), REST accepts `items[]`/`tax_minor`/`tip_minor` and validates them in the **group primary currency** against the canonical converted `amount_minor`.
  - **MCP write tools & Web UI:** Stricter than REST — block both `itemized` mode *and* any `items[]`/`tax`/`tip` on foreign-currency entries (asking users to enter them in the group primary currency).
- **Converted `<= 0`:** Rejected with `422`.
- Expense DTOs return `currency`, `amount_minor`, and nullable `original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date`, `fx_source`.
- Activity log diffs record changes to original currency, original amount, FX rate, and converted primary amount.

### 6.4 Settlements & Venmo Guard
- `POST /api/groups/{groupId}/settlements` accepts optional `currency` (primary or supported foreign currency `JPY`/`USD`), optional `fx_rate` manual override, and optional `fx_rate_date`, converting to canonical primary-currency `amount_minor` using `settled_date` and storing FX audit fields.
- **Venmo USD-only guard:** Generating a Venmo link or creating a settlement with `method = "venmo"` in a **non-USD primary-currency group** (e.g., `JPY`) or with foreign currency `JPY` is rejected with **`422 Unprocessable Entity`**. (`zelle`, `cash`, and `bank` remain allowed.)
- Settlement DTOs return `currency`, `amount_minor`, and nullable FX audit fields.

### 6.5 Refunds & Recurring Rules
- `refunds` and `recurring_rules` inherit the group's primary `currency` on creation and reject mismatched currencies with `422`.
- Expenses generated from recurring rules inherit the group's primary `currency` with empty FX metadata (`fx_source = ''`).

### 6.6 Export Formatting (CSV / JSON)
- Exports include `currency` formatted with the correct ISO 4217 minor-unit exponent (`2` decimals for `USD`, `0` decimals for `JPY`).
- When FX audit fields are present, CSV exports include `original_currency`, `original_amount_minor`, formatted `original_amount`, `fx_rate`, `fx_rate_date`, and `fx_source` (blank when no conversion occurred); JSON backup exports emit those fields with `omitempty`.

---

## 7. Splitwise JSON Import

Extends [statement-import.md](./statement-import.md) Section 2.3:

1. **Supported foreign rows:** Splitwise JSON exports with `currency_code` matching either the group's primary currency or a supported foreign currency (`USD`/`JPY`) are **parsed and converted** instead of skipped. Other unsupported currencies (e.g., `EUR`, `GBP`) continue to be skipped with explicit per-row warnings and counted in the inspect summary.
2. **Exponent-aware parsing:** Parse Splitwise `cost`, `owed_share`, `paid_share`, and `repayments[].amount` using the row's ISO 4217 minor-unit exponent (`0` for `JPY`, rejecting fractional yen; `2` for `USD`).
3. **FX lookup outside write lock:** During parse (before creating the draft transaction), collect distinct `(rowCurrency, groupCurrency, rowDate)` pairs and resolve historical rates via `fx.Service.GetRate` with singleflight deduplication and caching so re-imports never re-fetch.
4. **Conversion before opening balances & exact splits:**
   - Convert row totals and member shares **before** computing `preCutoffNet`, `expectedNet`, and opening-balance carry-forward rows.
   - Convert the row total first, then allocate converted member owed/paid shares via largest-remainder rounding so `sum(converted_owed) == sum(converted_paid) == converted_total` strictly — guaranteeing post-import balances match Splitwise's converted totals with zero cent drift.
   - If a row's converted total rounds to `<= 0`, skip it with an explicit warning.
5. **Draft-to-ledger propagation:** Store canonical primary-currency `currency`/`amount_minor` alongside `original_amount_minor`, `original_currency`, `fx_rate`, `fx_rate_date`, and `fx_source` on `import_draft_rows`, and copy all FX fields verbatim onto committed `expenses` and `settlements`.
6. **Duplicate check alignment:** Duplicate fingerprinting (`import_fingerprint`) and `±3`-day `amount_minor` matching run on the **canonical primary-currency** `amount_minor` so imported foreign transactions match manually entered ones.

---

## 8. UI Expectations

- **Group Settings:** Currency selector (`USD`, `JPY`) on group create and Settings tab. Disabled with an explanatory helper message once the group has any financial history.
- **Add / Edit Expense:**
  - Currency picker (`USD` / `JPY`) defaulting to the group's primary currency.
  - Selecting a foreign currency fetches `GET /api/fx/rate` for the chosen `expense_date`, displays the historical rate + effective date (noting weekend/holiday prior business day when `effective_date < requested_date`) and a live BigInt-exact converted primary-currency preview, and disables itemized mode & optional non-itemized stored line items until switched back to the group primary currency.
  - Editable **Manual rate override** input with validation feedback; clearing it reverts to the fetched provider rate.
  - Switching currency back to the group's primary currency hides FX fields and clears stale FX data on save.
- **Foreign amount badge:** Open expense rows, open & settled settlement cards, Item Detail & History, Settlement Detail, Spending View, and Import View display foreign-currency entries with both the original amount and converted primary amount, e.g.:
  - USD-primary group with JPY expense: `¥5,000 ($32.45)`
  - JPY-primary group with USD expense: `$10.00 (¥1,543)`
  *(Adjustment cards and settled expense snapshot rows omit foreign-currency badges because their DTOs carry canonical primary-currency amounts only.)*
- **Settle Up:**
  - Allows settling in either the group's primary currency or the other supported currency, showing the historical rate preview and optional manual override.
  - **Hide Venmo** option for non-USD groups (and when settling in `JPY`).
- **0-decimal `JPY` input & display:**
  - Amounts display with `¥` and comma grouping and zero decimal places (e.g., `¥5,000`, `-¥5,000`, `¥0`).
  - Inputs reject fractional digits for `JPY` and accept optional `¥` / `￥` / `JPY` prefix and commas.
  - Inputs for `USD` retain 2-decimal formatting and validation.

---

## 9. Security & Error-Handling Invariants

1. **Outbound HTTP redirect blocking:** The default FX HTTP client returns `http.ErrUseLastResponse` so redirects cannot trigger SSRF or hijack responses.
2. **Response body cap:** Provider responses are read with `io.LimitReader(resp.Body, maxResponseBytes+1)` (`64 KiB` cap) and strict trailing-data rejection (`dec.Decode(&struct{}{}) == io.EOF`).
3. **Strict currency & URL allowlists:** Only `USD`/`JPY` are accepted; `baseURL` must use `http`/`https`, non-empty host, and no query/fragment. Provider responses must echo the requested `base`/`quote`, `effective_date <= reqDate`, and a strict positive fixed-point decimal rate.
4. **Safe `%q` error quoting:** Validation and upstream errors quote untrusted strings (currency codes, dates, rates, truncated HTTP error body snippets capped at 512 bytes) with `%q` to prevent log/control-character injection.
5. **App-layer validation of `expenses.currency`:** Because `expenses.currency` predates `017_multi_currency_fx.sql` and has no SQLite `CHECK` constraint (and likewise for `refunds.currency` and `recurring_rules.currency`), all write paths MUST validate `currency` against the supported allowlist and the group's primary currency inside application code before persisting.
6. **Cache integrity:** Only validated `frankfurter_v2` responses (never user-supplied manual overrides, errors, future dates, or lagging same-day rates) are written to `fx_rates`.

---

## 10. Related Feature File

- [08_multi_currency_fx.feature](../../specs/08_multi_currency_fx.feature)
