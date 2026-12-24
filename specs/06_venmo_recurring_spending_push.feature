Feature: Venmo Settlements, Recurring Bills, Tag Net Spending, Export, and Web Push
  As a couple using SplitLedger every week
  I want effortless Venmo settle-up, recurring bills, tag-based net spending, backups, and Web Push alerts
  So that SplitLedger replaces Splitwise end to end

  Background:
    Given a group "Household" with members:
      | name | email            | venmo_handle |
      | Alex | alex@example.com | @alex-demo   |
      | Sam  | sam@example.com  | @sam-demo    |

  @phase1 @api @ui
  Scenario: Venmo settle-up generates prefilled mobile deep link and desktop web fallback
    Given "Sam" owes "Alex" "$42.50"
    And I am signed in as "Sam"
    When "Sam" opens "Settle Up (Venmo)"
    Then the prefilled amount is "$42.50" and recipient is "Alex (@alex-demo)"
    And the mobile deep link is "venmo://paycharge?txn=pay&recipients=alex-demo&amount=42.50&note=SplitLedger%20settle%20up"
    And the desktop fallback link starts with "https://venmo.com/alex-demo?txn=pay&amount=42.50"
    When "Sam" taps "Mark as Settled"
    Then a Settlement Line checkpoint is stamped via "venmo" and balances hit "$0.00"

  @phase2 @api
  Scenario: Recurring monthly bills surface as due suggestions, confirm idempotently with optional adjustments, and support skip
    Given "Alex" adds an expense "Sonic Fiber Internet" on "2026-11-01" for "$50.00" with "Repeat monthly" enabled
    When "Sam" checks due recurring bills on "2026-12-23"
    Then "Sonic Fiber Internet" for "$50.00" appears as a due suggestion dated "2026-12-01" with "$0.00" balance impact
    When "Sam" confirms the suggested "Sonic Fiber Internet" bill for "2026-12-01" adjusted to "$55.00"
    Then one expense "Sonic Fiber Internet" for "$55.00" dated "2026-12-01" is created
    And the rule's next_run_date advances to "2027-01-01"
    When "Sam" attempts to confirm "Sonic Fiber Internet" for "2026-12-01" a second time
    Then the duplicate confirmation is rejected with HTTP 409 Conflict and no duplicate expense is created
    When "Alex" skips the suggested "Sonic Fiber Internet" bill for "2027-01-01"
    Then the rule's next_run_date advances to "2027-02-01" without creating a new expense

  @phase2 @api
  Scenario: Quarterly recurring bills clamp month-end dates and advance by three months on confirm
    Given "Alex" adds an expense "Water District" on "2026-11-30" for "$120.00" repeating "quarterly"
    When "Sam" checks due recurring bills on "2027-03-01"
    Then "Water District" for "$120.00" appears as a due suggestion dated "2027-02-28" with "$0.00" balance impact
    When "Sam" confirms the suggested "Water District" bill for "2027-02-28" adjusted to "$125.00"
    Then one expense "Water District" for "$125.00" dated "2027-02-28" is created
    And the rule's next_run_date advances to "2027-05-30"

  @phase2 @api
  Scenario: Recurring rules support non-retroactive editing, instance history stats, and attaching or detaching existing expenses
    Given "Alex" adds an expense "PG&E" on "2026-10-18" for "$96.00" with "Repeat monthly" enabled
    And "Sam" checks due recurring bills on "2026-11-20"
    When "Sam" confirms the suggested "PG&E" bill for "2026-11-18" adjusted to "$112.00"
    And "Alex" updates the recurring "PG&E" rule amount to "$105.00" and frequency to "quarterly"
    Then the recurring "PG&E" rule has amount "$105.00" and frequency "quarterly" while the earlier "$96.00" and "$112.00" expenses remain unchanged
    When "Alex" adds "PG&E" expense of "$88.00" tagged "utilities" in "2026-12"
    And "Alex" attaches expense "PG&E" dated "2026-12-10" to recurring rule "PG&E"
    Then viewing recurring rule "PG&E" shows 3 linked instances totaling "$296.00"
    When "Alex" detaches expense "PG&E" dated "2026-12-10" from recurring rule "PG&E"
    Then viewing recurring rule "PG&E" shows 2 linked instances totaling "$208.00"

  @phase2 @api
  Scenario: Monthly net spending subtracts confirmed refunds and avoids double-counting multi-tagged items
    Given "Alex" adds "Costco" expense of "$200.00" tagged "groceries,household" in "2026-12"
    And "Alex" adds a confirmed "$30.00" refund linked to "Costco" in "2026-12"
    And "Alex" adds a pending "$15.00" refund linked to "Costco" in "2026-12"
    Then the "2026-12" spending summary reports:
      | metric            | value   |
      | Gross Spend       | $200.00 |
      | Confirmed Refunds | $30.00  |
      | Net Spend         | $170.00 |
      | Pending Returns   | $15.00  |
    And the tag breakdown shows "$170.00" under "groceries" and "$170.00" under "household" without doubling headline Net Spend

  @phase2 @api
  Scenario: Monthly spending reports exclusive category breakdowns alongside tags with interactive category and tag filtering
    When "Alex" adds custom category "Pets" to "Household"
    And "Alex" adds "Trader Joe's" expense of "$100.00" in category "Groceries" tagged "weekly,organic" in "2026-12"
    And "Alex" adds a confirmed "$20.00" refund linked to "Trader Joe's" in "2026-12"
    And "Alex" adds "Neighborhood Vet" expense of "$60.00" in category "Pets" tagged "vet" in "2026-12"
    Then the "2026-12" spending summary reports:
      | metric            | value   |
      | Gross Spend       | $160.00 |
      | Confirmed Refunds | $20.00  |
      | Net Spend         | $140.00 |
      | Pending Returns   | $0.00   |
    And the category breakdown reports:
      | category  | net    |
      | Groceries | $80.00 |
      | Pets      | $60.00 |
    When "Alex" filters "2026-12" spending by category "Pets"
    Then the filtered spending Net Spend is "$60.00" with available categories "Groceries,Pets" and available tags "organic,vet,weekly"

  @phase2 @api
  Scenario: Exporting group ledger produces complete CSV and JSON backup downloads
    Given "Household" contains expenses, linked refunds, and a settlement checkpoint
    When "Alex" downloads CSV export
    Then the response has Content-Type "text/csv" containing expense, tags, refund, and settlement_line rows
    When "Alex" downloads JSON backup export
    Then the response contains full splits, snapshots, adjustments, comments, reactions, metadata, and activity logs

  @phase3 @api @mobile
  Scenario: Web Push notifications alert partner devices and never self-notify the actor
    Given "Sam" has enabled Web Push notifications on an installed PWA device
    And "Alex" has enabled Web Push notifications on an installed PWA device
    When "Alex" adds an expense "Dinner" for "$60.00" split equally
    Then a Web Push payload is queued for "Sam" describing "Alex added Dinner ($60.00)"
    And NO Web Push notification is sent to "Alex"
    When "Alex" edits a settled expense creating an adjustment above the line
    Then "Sam" receives a push mentioning the post-settlement adjustment
