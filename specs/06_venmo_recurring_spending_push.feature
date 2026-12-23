Feature: Venmo Settlements, Recurring Bills, Tag Net Spending, Export, and Web Push
  As a couple using SplitLedger every week
  I want effortless Venmo settle-up, recurring monthly bills, tag-based net spending, backups, and Web Push alerts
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
  Scenario: Recurring monthly bills inherit the group default split and materialize idempotently
    Given "Alex" creates a recurring rule "Sonic Fiber Internet" for "$50.00" due on day "1" next run "2026-12-01"
    When due recurring bills are executed on "2026-12-23"
    Then one expense "Sonic Fiber Internet" for "$50.00" dated "2026-12-01" is created
    And the rule's next_run_date advances to "2027-01-01"
    When due recurring bills are executed a second time on "2026-12-23"
    Then no duplicate expense is created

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
