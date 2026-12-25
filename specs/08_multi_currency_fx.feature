@phase5 @fx @api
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

  Scenario: Group primary currency can change only before any financial history exists
    Given a group "New Trip" with primary currency "USD" and members "Alex" and "Sam"
    When "Alex" updates "New Trip" primary currency to "JPY"
    Then the request succeeds with group currency "JPY"
    When "Alex" adds an expense "Suica Card" on "2026-12-20" for "¥2,000" paid by "Alex" split "equal"
    And "Alex" attempts to update "New Trip" primary currency back to "USD"
    Then the request is rejected with status 409 Conflict
    And "New Trip" still has primary currency "JPY"

  Scenario: Unsupported currency codes are rejected cleanly
    When "Alex" attempts to create a group "Euro Trip" with primary currency "EUR"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to fetch an FX rate from "EUR" to "USD" on "2026-12-18"
    Then the request is rejected with status 422 Unprocessable Entity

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

  Scenario: Manual FX rate override takes precedence and does not pollute the shared cache
    When "Alex" adds an expense "Shinkansen" on "2026-12-19" for "¥10,000" with manual fx_rate "0.0068" paid by "Alex" split "equal"
    Then the expense stores canonical amount "$68.00" in "USD"
    And the expense stores FX metadata:
      | original_amount_minor | original_currency | fx_rate | fx_rate_date | fx_source |
      | 10000                 | JPY               | 0.0068  | 2026-12-19   | manual    |
    And no row exists in the fx_rates cache for "JPY/USD" on "2026-12-19"

  Scenario: Conversion rejects amounts rounding to zero and invalid rates
    When "Alex" attempts to add an expense "Tiny" on "2026-12-19" for "¥1" with manual fx_rate "0.001"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to add an expense "Bad Rate" on "2026-12-19" for "¥1,000" with manual fx_rate "-0.0065"
    Then the request is rejected with status 422 Unprocessable Entity
    When "Alex" attempts to add an expense "Sci Rate" on "2026-12-19" for "¥1,000" with manual fx_rate "6.5e-3"
    Then the request is rejected with status 422 Unprocessable Entity

  Scenario: Editing a foreign-currency expense back to primary currency clears stale FX metadata
    Given the FX provider returns rate "0.00649" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-18"
    And "Alex" adds an expense "Taxi" on "2026-12-18" for "¥5,000" paid by "Alex" split "equal"
    When "Alex" edits "Taxi" to "$35.00" in "USD"
    Then "Taxi" stores canonical amount "$35.00" in "USD"
    And "Taxi" has cleared FX metadata with fx_source ""

  Scenario: Future dates and lagging same-day rates are not permanently cached
    Given today in UTC is "2026-12-25"
    And the FX provider returns rate "0.0064" with effective date "2026-12-24" for "JPY" to "USD" on "2026-12-25"
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-25"
    Then the response returns rate "0.0064" with effective date "2026-12-24"
    And no row exists in the fx_rates cache for "JPY/USD" on "2026-12-25"
    Given the FX provider returns rate "0.0065" with effective date "2026-12-25" for "JPY" to "USD" on "2026-12-25"
    When "Alex" requests GET /api/fx/rate for "JPY" to "USD" on "2026-12-25"
    Then the response returns rate "0.0065" with effective date "2026-12-25"
    And the FX rate for "JPY/USD" on "2026-12-25" is cached in SQLite with effective date "2026-12-25"

  Scenario: Foreign-currency settlement converts to primary currency and Venmo is blocked for non-USD
    Given "Alex" adds an expense "Hotel" on "2026-12-18" for "$100.00" paid by "Alex" split "equal"
    And "Sam" settles using method "bank" for "¥5,000" on "2026-12-18" with manual fx_rate "0.0065"
    Then the settlement stores canonical amount "$32.50" in "USD" and original "¥5,000" with fx_source "manual"
    And "Sam" owes "Alex" "$17.50"
    Given a group "Osaka Trip" with primary currency "JPY" and members "Alex" and "Sam"
    When "Alex" adds an expense "Takoyaki" on "2026-12-18" for "¥1,000" paid by "Alex" split "equal"
    And "Sam" attempts to settle in "Osaka Trip" using method "venmo"
    Then the request is rejected with status 422 Unprocessable Entity

  Scenario: Splitwise JSON import converts JPY rows before computing opening balances and preserves FX metadata
    Given the FX provider returns rate "0.0065" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-18"
    When "Alex" parses a Splitwise JSON export containing a "JPY" expense of "5000", an unsupported "EUR" expense of "20.00", and a cutoff date
    Then the "JPY" row is included with canonical amount "$32.50" and original amount_minor 5000 in "JPY"
    And the "EUR" row is skipped with an explicit unsupported-currency warning
    When "Alex" commits the selected draft rows
    Then the committed expense stores canonical amount "$32.50", original_amount_minor 5000, original_currency "JPY", fx_rate "0.0065", and fx_source "frankfurter_v2"
    And all group net balances sum to "$0.00"

  @ui
  Scenario: Foreign-currency expense displays original and converted badge and hides Venmo for JPY groups
    Given the FX provider returns rate "0.00649" with effective date "2026-12-18" for "JPY" to "USD" on "2026-12-20"
    When "Alex" opens Add Expense in "Household", selects currency "JPY", enters "5000", and saves
    Then the ledger feed displays "¥5,000 ($32.45)"
    When "Alex" creates a "JPY" group "Kyoto Trip", adds an expense "¥2,000", and opens Settle Up
    Then the "Venmo" payment method is hidden
