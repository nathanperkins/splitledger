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
    Then the recurring "PG&E" rule has amount "$105.00" and frequency "custom" while the earlier "$96.00" and "$112.00" expenses remain unchanged
    And the recurring "PG&E" rule repeats every 3 "months"
    When "Alex" adds "PG&E" expense of "$88.00" tagged "utilities" in "2026-12"
    And "Alex" attaches expense "PG&E" dated "2026-12-10" to recurring rule "PG&E"
    Then viewing recurring rule "PG&E" shows 3 linked instances totaling "$296.00"
    When "Alex" detaches expense "PG&E" dated "2026-12-10" from recurring rule "PG&E"
    Then viewing recurring rule "PG&E" shows 2 linked instances totaling "$208.00"

  @phase2 @api
  Scenario: Custom 6-month recurring bills clamp month-end dates and 1-month custom canonicalizes to monthly
    When "Alex" creates a custom recurring rule "Goose Insurance" for "$2458.68" every 6 "months" starting "2026-08-31"
    Then the recurring "Goose Insurance" rule has frequency "custom" and repeats every 6 "months"
    When "Sam" confirms the suggested "Goose Insurance" bill for "2026-08-31"
    Then the rule's next_run_date advances to "2027-02-28"
    When "Alex" skips the suggested "Goose Insurance" bill for "2027-02-28"
    Then the rule's next_run_date advances to "2027-08-31"
    When "Alex" creates a custom recurring rule "Canon Monthly" for "$15.00" every 1 "months" starting "2026-12-15"
    Then the recurring "Canon Monthly" rule has frequency "monthly" and repeats every 1 "months"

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

  @phase2 @api
  Scenario: Untagged expenses appear in the No tag bucket and filter via untagged=true
    Given "Alex" adds "Farmers Market" expense of "$40.00" tagged "groceries" in "2026-12"
    And "Alex" adds "Corner Store" expense of "$25.00" with no tags in "2026-12"
    Then the "2026-12" spending tag breakdown includes "No tag" with net "$25.00" and has_untagged true
    When "Alex" filters "2026-12" spending with untagged=true and include_items=true
    Then only "Corner Store" is returned with Net Spend "$25.00"
    When "Alex" filters "2026-12" spending with both tag "groceries" and untagged=true
    Then both "Farmers Market" and "Corner Store" are returned with Net Spend "$65.00"

  @phase2 @api
  Scenario: Multi-category receipt line items and item refunds roll up into exact category slices
    Given "Alex" adds an equal expense "Mixed Cart" in "Groceries" dated "2026-12-20" for "$55.00" with tax "$5.00" and items "Apples" "$30.00" and "Vitamins" "$20.00" in "Health"
    And "Alex" confirms an items refund of "Vitamins" on "Mixed Cart" in "2026-12"
    Then the "2026-12" spending category breakdown reports net "$33.00" for "Groceries" and "$0.00" for "Health"
    When "Alex" filters "2026-12" spending by category "Health" with include_items=true
    Then the matching items report filtered_category_minor 2200 for "Mixed Cart"

  @phase2 @api
  Scenario: Multi-month spending trends return chronological window, average, and prior-month delta
    Given "Alex" adds "Oct Power" expense of "$100.00" tagged "utilities" in "2026-10"
    And "Alex" adds "Nov Power" expense of "$140.00" tagged "utilities" in "2026-11"
    And "Alex" adds "Dec Power" expense of "$120.00" tagged "utilities" in "2026-12"
    When "Alex" requests 3-month spending trends ending "2026-12"
    Then the trend points are chronological for "2026-10", "2026-11", "2026-12" with average "$120.00" and delta vs prior "-$20.00"

  @phase2 @api
  Scenario: Bulk attaching and detaching expenses on a recurring rule updates instance stats atomically
    Given "Alex" adds an expense "Gym" on "2026-10-01" for "$50.00" with "Repeat monthly" enabled
    And "Alex" adds "Gym" expense of "$50.00" tagged "health" in "2026-11"
    And "Alex" adds "Gym" expense of "$55.00" tagged "health" in "2026-12"
    When "Alex" bulk-attaches the 2 unlinked "Gym" expenses to recurring rule "Gym"
    Then viewing recurring rule "Gym" shows 3 linked instances totaling "$155.00"
    When "Alex" bulk-detaches those 2 "Gym" expenses from recurring rule "Gym"
    Then viewing recurring rule "Gym" shows 1 linked instances totaling "$50.00"

  @phase3 @api
  Scenario: Burst of group actions coalesces into one debounced push while settlement sends immediately
    Given "Sam" has enabled Web Push notifications on an installed PWA device
    And "Alex" has enabled Web Push notifications on an installed PWA device
    When "Alex" adds two expenses "Coffee" and "Bagel" in rapid succession
    And pending debounced pushes are flushed
    Then "Sam" receives exactly 1 coalesced Web Push linking to the Activity log
    And NO Web Push notification is sent to "Alex"
    When "Alex" records a settlement payment of "$5.00" to "Sam"
    Then "Sam" immediately receives a settlement Web Push without needing a debounce flush

  @phase3 @api
  Scenario: Confirming a recurring bill queues a partner push notification
    Given "Sam" has enabled Web Push notifications on an installed PWA device
    And "Alex" has enabled Web Push notifications on an installed PWA device
    And "Alex" adds an expense "Water Bill" on "2026-11-01" for "$40.00" with "Repeat monthly" enabled
    When "Alex" confirms the due "Water Bill" bill for "2026-12-01"
    And pending debounced pushes are flushed
    Then "Sam" receives a Web Push notification for the confirmed "Water Bill"
    And NO Web Push notification is sent to "Alex"

  @phase3 @api
  Scenario: Server-tracked unread notification counts drive push badge_count and clear on read
    Given "Sam" has enabled Web Push notifications on an installed PWA device
    And "Sam" marks all notifications as read
    And "Alex" has enabled Web Push notifications on an installed PWA device
    When "Alex" adds an expense "Brunch" for "$45.00" split equally
    And pending debounced pushes are flushed
    Then "Sam" has 1 unread notification in the active group
    And "Alex" has 0 unread notifications in the active group
    And "Sam"'s latest Web Push payload includes badge_count 1
    When "Sam" marks all notifications as read
    Then "Sam" has 0 unread notifications in the active group
