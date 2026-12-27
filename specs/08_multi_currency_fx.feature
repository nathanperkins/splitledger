@phase5 @fx
Feature: Multi-Currency Groups and Historical FX Conversion
  As a group sharing bills across USD and JPY
  We want a configurable group primary currency and historical FX conversion with audit fields
  So that balances stay exact in the group's primary currency while preserving original amounts and rates

  Background:
    Given a group "Household" with primary currency "USD" and members:
      | id        | name | email            | venmo_handle |
      | user-alex | Alex | alex@example.com | @alex-demo   |
      | user-sam  | Sam  | sam@example.com  | @sam-demo    |
    And I am signed in as "Alex"

  @api
  Scenario: Creating a JPY group uses 0-decimal minor units and exact split conservation
    When "Alex" creates a group "Tokyo Trip" with primary currency "JPY" and members "Alex", "Sam", and "Jordan"
    And "Alex" adds an expense "Ramen" on "2026-12-20" for "¥1,000" paid by "Alex" split "equal"
    Then the expense has canonical currency "JPY" and amount_minor 1000
    And the expense splits total exactly "¥1,000"
    And member owed amounts are deterministic:
      | member | owed |
      | Alex   | ¥334 |
      | Jordan | ¥333 |
      | Sam    | ¥333 |
    And all group net balances in "Tokyo Trip" sum to "¥0"

  @api
  Scenario: Group primary currency can change only before any financial history exists
    Given a group "New Trip" with primary currency "USD" and members "Alex" and "Sam"
    When "Alex" updates "New Trip" primary currency to "JPY"
    Then the request succeeds with group currency "JPY"
    When "Alex" adds an expense "Suica Card" on "2026-12-20" for "¥2,000" paid by "Alex" split "equal"
    And "Alex" attempts to update "New Trip" primary currency back to "USD"
    Then the request is rejected with status 409 Conflict
    And "New Trip" still has primary currency "JPY"

  @api
  Scenario: Unsupported currency codes are rejected cleanly
    When "Alex" attempts to create a group "Euro Trip" with primary currency "EUR"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to fetch an FX rate from "EUR" to "USD" on "2026-12-18"
    Then the request is rejected with status 422 Unprocessable Entity

  @api
  Scenario: Recording a JPY expense in a USD group fetches and caches the historical rate
    Given the FX provider returns rate "0.00649" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-20"
    When "Alex" adds an expense "Izakaya Dinner" on "2026-12-20" for "¥5,000" paid by "Alex" split "equal"
    Then the expense stores canonical amount "$32.45" in "USD"
    And the expense stores FX metadata:
      | original_amount_minor | original_currency | fx_rate | fx_rate_date | fx_source      |
      | 5000                  | JPY               | 0.00649 | 2026-12-18   | frankfurter_v2 |
    And the FX rate for "JPY/USD" on "2026-12-20" is cached in SQLite with effective date "2026-12-18"
    When "Alex" adds another expense "Matcha Latte" on "2026-12-20" for "¥1,000" paid by "Alex" split "equal"
    Then the FX provider was called only 1 time for "JPY/USD" on "2026-12-20"

  @api
  Scenario: Manual FX rate override takes precedence and does not pollute the shared cache
    When "Alex" adds an expense "Shinkansen" on "2026-12-19" for "¥10,000" with manual fx_rate "0.0068" paid by "Alex" split "equal"
    Then the expense stores canonical amount "$68.00" in "USD"
    And the expense stores FX metadata:
      | original_amount_minor | original_currency | fx_rate | fx_rate_date | fx_source |
      | 10000                 | JPY               | 0.0068  | 2026-12-19   | manual    |
    And no row exists in the fx_rates cache for "JPY/USD" on "2026-12-19"

  @api
  Scenario: Conversion rejects amounts rounding to zero and invalid rates
    When "Alex" attempts to add an expense "Tiny" on "2026-12-19" for "¥1" with manual fx_rate "0.001"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to add an expense "Bad Rate" on "2026-12-19" for "¥1,000" with manual fx_rate "-0.0065"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to add an expense "Sci Rate" on "2026-12-19" for "¥1,000" with manual fx_rate "6.5e-3"
    Then the request is rejected with status 422 Unprocessable Entity

  @api
  Scenario: Editing a foreign-currency expense back to primary currency clears stale FX metadata
    Given the FX provider returns rate "0.00649" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-18"
    And "Alex" adds an expense "Taxi" on "2026-12-18" for "¥5,000" paid by "Alex" split "equal"
    When "Alex" edits "Taxi" to "$35.00" in "USD"
    Then "Taxi" stores canonical amount "$35.00" in "USD"
    And "Taxi" has cleared FX metadata with fx_source ""

  @api
  Scenario: Future dates and lagging same-day rates are not permanently cached
    Given today in UTC is "2026-12-25"
    And the FX provider returns rate "0.0064" with effective date "2026-12-24" for "JPY" to "USD" on "2026-12-26"
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-26"
    Then the response returns rate "0.0064" with effective date "2026-12-24"
    And no row exists in the fx_rates cache for "JPY/USD" on "2026-12-26"
    And the FX provider returns rate "0.0064" with effective date "2026-12-24" for "JPY" to "USD" on "2026-12-25"
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-25"
    Then the response returns rate "0.0064" with effective date "2026-12-24"
    And no row exists in the fx_rates cache for "JPY/USD" on "2026-12-25"
    Given the FX provider returns rate "0.0065" with effective date "2026-12-25" for "JPY" to "USD" on "2026-12-25"
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-25"
    Then the response returns rate "0.0065" with effective date "2026-12-25"
    And the FX rate for "JPY/USD" on "2026-12-25" is cached in SQLite with effective date "2026-12-25"

  @api
  Scenario: Foreign-currency settlement converts to primary currency and Venmo is blocked for non-USD
    Given "Alex" adds an expense "Hotel" on "2026-12-18" for "$100.00" paid by "Alex" split "equal"
    And "Sam" settles using method "bank" for "¥5,000" on "2026-12-18" with manual fx_rate "0.0065"
    Then the settlement stores canonical amount "$32.50" in "USD" and original "¥5,000" with fx_source "manual"
    And "Sam" still owes "Alex" "$17.50"
    Given a group "Osaka Trip" with primary currency "JPY" and members "Alex" and "Sam"
    When "Alex" adds an expense "Takoyaki" on "2026-12-18" for "¥1,000" paid by "Alex" split "equal"
    And "Sam" attempts to settle in "Osaka Trip" using method "venmo"
    Then the request is rejected with status 422 Unprocessable Entity

  @api
  Scenario: Splitwise JSON import converts JPY rows before computing opening balances and preserves FX metadata
    Given the FX provider returns rate "0.0065" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-18"
    When "Alex" parses a Splitwise JSON export containing a "JPY" expense of "5000", an unsupported "EUR" expense of "20.00", and a cutoff date
    Then the "JPY" row is included with canonical amount "$32.50" and original amount_minor 5000 in "JPY"
    And the "EUR" row is skipped with an explicit unsupported-currency warning
    When "Alex" commits the selected draft rows
    Then the committed expense stores canonical amount "$32.50", original_amount_minor 5000, original_currency "JPY", fx_rate "0.0065", and fx_source "frankfurter_v2"
    And all group net balances sum to "$0.00"

  @api
  Scenario: FX date defaults to today UTC and rejects out-of-range dates
    Given the FX provider returns rate "0.0065" for "JPY" to "USD" on today in UTC
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" without a date
    Then the response returns rate "0.0065" with effective date equal to today in UTC
    When "Alex" attempts to fetch an FX rate from "JPY" to "USD" on "1999-01-03"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to fetch an FX rate from "JPY" to "USD" on 2 days from today in UTC
    Then the request is rejected with status 422 Unprocessable Entity

  @api
  Scenario: Uncached FX lookups enforce per-user rate limit while cached dates remain accessible
    Given today in UTC is "2026-12-25"
    And the per-user FX rate limit is 2 per minute
    And the FX provider returns rate "0.0065" with effective date "2026-12-10" for "JPY" to "USD" on "2026-12-10"
    And the FX provider returns rate "0.0066" with effective date "2026-12-11" for "JPY" to "USD" on "2026-12-11"
    And the FX provider returns rate "0.0067" with effective date "2026-12-12" for "JPY" to "USD" on "2026-12-12"
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-10"
    And "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-11"
    And "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-12"
    Then the last FX response is HTTP 429 with Retry-After
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-10"
    Then the response returns rate "0.0065" with effective date "2026-12-10"

  @api
  Scenario: Foreign-currency exact splits convert proportionally and personal split has zero balance impact
    Given the FX provider returns rate "0.0065" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-18"
    When "Alex" adds a JPY expense "Gift Box" on "2026-12-18" for "¥10,000" with exact splits Alex 7000 and Sam 3000
    Then the expense stores canonical amount "$65.00" with Alex owed "$45.50" and Sam owed "$19.50"
    When "Alex" adds a JPY personal expense "Solo Ramen" on "2026-12-18" for "¥2,000" paid by "Alex"
    Then the expense stores canonical amount "$13.00" in "USD" with split_mode "personal" and 100% owed by "Alex"

  @api
  Scenario: Foreign-currency itemized expense is rejected while primary JPY proportional and negative items allocate in whole yen
    When "Alex" attempts a foreign-currency itemized JPY expense in "Household"
    Then the request is rejected with status 422 Unprocessable Entity
    Given a group "Nagoya Trip" with primary currency "JPY" and members "Alex" and "Sam"
    When "Alex" adds an itemized JPY expense "Depachika" with assigned "Bento" 6000 for "Alex", "Sushi" 4000 for "Sam", proportional "Bag" 500, and proportional "Coupon" -1500
    Then the JPY expense total is "¥9,000" with Alex owed "¥5,400" and Sam owed "¥3,600"

  @api
  Scenario: CSV export preserves FX columns including formatted original_amount and Venmo link is blocked for JPY groups
    Given the FX provider returns rate "0.00649" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-20"
    And "Alex" adds an expense "Izakaya Dinner" on "2026-12-20" for "¥5,000" paid by "Alex" split "equal"
    When "Alex" downloads the group CSV export for FX verification
    Then the CSV export contains "original_amount", "5000", "JPY", "0.00649", and "frankfurter_v2"
    Given a group "Sapporo Trip" with primary currency "JPY" and members "Alex" and "Sam"
    When "Alex" adds an expense "Soup Curry" on "2026-12-20" for "¥1,500" paid by "Alex" split "equal"
    And "Sam" attempts to fetch the Venmo link for "Sapporo Trip"
    Then the request is rejected with status 422 Unprocessable Entity

  @ui
  Scenario: Foreign-currency expense displays original and converted badge and hides Venmo for JPY groups
    Given the FX provider returns rate "0.00649" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-20"
    When "Alex" opens Add Expense in "Household", selects currency "JPY", enters "5000", and saves
    Then the ledger feed displays "¥5,000 ($32.45)"
    When "Alex" creates a "JPY" group "Kyoto Trip", adds an expense "¥2,000", and opens Settle Up
    Then the "Venmo" payment method is hidden
