@phase1 @api
Feature: Expenses, Default Splits, Split Modes, Tags, Reactions, and Filtering
  As a couple or small group sharing expenses
  We want flexible split modes, group default splits, freeform tags, auto-tagging, arbitrary emoji reactions, and complete per-item history
  So that every shared expense is transparent and never drifts by a penny

  Background:
    Given a group "Household" with members:
      | id        | name | email            | venmo_handle |
      | user-alex | Alex | alex@example.com | @alex-demo   |
      | user-sam  | Sam  | sam@example.com  | @sam-demo    |
    And I am signed in as "Alex"

  Scenario: Equal split on an amount indivisible by participant count conserves every cent
    Given a group "Tahoe Trip" with members "Alex", "Sam", and "Jordan"
    When "Alex" adds an expense:
      | description | date       | icon | tags          | amount | paid_by | split_mode | participants      |
      | Coffee Run  | 2026-12-18 | ☕   | dining,coffee | $10.00 | Alex    | equal      | Alex, Sam, Jordan |
    Then the expense splits total exactly "$10.00"
    And member owed amounts are deterministic:
      | member | owed  |
      | Alex   | $3.34 |
      | Jordan | $3.33 |
      | Sam    | $3.33 |
    And all group net balances sum to "$0.00"

  Scenario: Group default split applies to new expenses and never retroactively alters existing ones
    Given "Household" default split is "percent" with "Alex=60%, Sam=40%"
    When "Alex" adds an expense "Rent" for "$100.00" paid by "Alex" without overriding the split
    Then "Alex" owes "$60.00" and "Sam" owes "$40.00"
    When "Alex" changes "Household" default split to "equal" (50/50)
    Then "Rent" remains split "Alex=$60.00, Sam=$40.00"
    When "Alex" adds a new expense "Electric Bill" for "$100.00" paid by "Alex" without overriding the split
    Then "Electric Bill" is split "Alex=$50.00, Sam=$50.00"

  Scenario Outline: Exact, percent, and share splits compute accurate balances
    When "Alex" adds an expense "Groceries" for "$100.00" paid by "Alex" using "<mode>" with "<config>"
    Then "Sam" owes "$<sam_owes>" and "Alex" has net balance "+$<alex_net>"

    Examples:
      | mode    | config                  | sam_owes | alex_net |
      | exact   | Alex=$60.00, Sam=$40.00 | 40.00    | 40.00    |
      | percent | Alex=60%, Sam=40%       | 40.00    | 40.00    |
      | shares  | Alex=3, Sam=2           | 40.00    | 40.00    |

  Scenario: Exact split mismatch is rejected cleanly
    When "Alex" attempts to add an expense "Target" for "$50.00" with exact splits "Alex=$30.00, Sam=$19.99"
    Then the request is rejected with a validation error explaining exact splits must sum to "$50.00"
    And no expense is created

  Scenario: Itemized split allocates tax and tip proportionally to pre-tax subtotals
    When "Alex" adds an itemized expense "Sushi Dinner" on "2026-12-20" paid by "Alex":
      | item    | qty | amount | assigned_to |
      | Ramen   | 1   | $20.00 | Alex        |
      | Sushi   | 1   | $40.00 | Sam         |
      | Edamame | 1   | $10.00 | Alex, Sam   |
    And tax is "$7.00" and tip is "$14.00"
    Then the computed grand total is "$91.00"
    And "Alex" owes "$32.50" and "Sam" owes "$58.50"
    And "Sam" owes "Alex" "$58.50"

  Scenario: Auto-tagging reuses merchant history and supports arbitrary tags and metadata
    Given "Alex" adds "Trader Joe's" for "$80.00" tagged "groceries,weekly" with metadata '{"store":"SOMA"}'
    When "Alex" starts a new expense for "Trader Joe's"
    Then SplitLedger auto-suggests tags "weekly" from group merchant history
    And "Alex" can edit tags or add arbitrary metadata keys before saving

  Scenario: Members can attach and toggle an arbitrary list of emoji reactions on expenses and comments
    Given "Alex" adds an expense "Concert Tickets" for "$120.00" split equally with comment "Front row!"
    When "Sam" adds reactions "🎉" and "🔥" to "Concert Tickets"
    And "Alex" adds reaction "🎉" to "Concert Tickets"
    And "Sam" adds reaction "❤️" to the comment "Front row!"
    Then "Concert Tickets" displays reactions "🎉" (Alex, Sam) and "🔥" (Sam)
    And the comment displays reaction "❤️" (Sam)
    When "Sam" toggles off reaction "🔥" on "Concert Tickets"
    Then only "🎉" (Alex, Sam) remains on "Concert Tickets"

  Scenario: Editing an unsettled expense updates the main card in place and preserves full item history
    Given "Alex" adds an expense "Trader Joe's" for "$80.00" split equally with "Sam" and comment "Weekly groceries"
    When "Alex" edits "Trader Joe's" from "$80.00" to "$92.00"
    Then "Household" displays one expense card for "Trader Joe's" showing "$92.00"
    And no adjustment card is created because the expense is unsettled
    And opening "Trader Joe's" item history shows:
      | event   | summary                                    |
      | created | Alex added Trader Joe's ($80.00)           |
      | comment | Weekly groceries                           |
      | updated | Alex edited Trader Joe's ($80.00 → $92.00) |
    And "Sam" owes "Alex" "$46.00"

  @ui
  Scenario: Soft-deleting and restoring an unsettled expense updates balances and history
    Given "Alex" adds an expense "Wrong Entry" for "$30.00" split equally with "Sam"
    When "Alex" deletes "Wrong Entry"
    Then "Wrong Entry" no longer appears in the open cycle
    And "Household" net balances are all "$0.00"
    When "Alex" clicks "Undo" on the delete entry in the Activity Log
    Then "Wrong Entry" reappears in the open cycle
    And "Sam" owes "Alex" "$15.00"

  Scenario: Search and tag filters narrow the feed without mutating balance totals
    Given "Alex" adds an expense "Trader Joe's" for "$60.00" tagged "groceries,household" split equally
    And "Alex" adds an expense "Pizza Night" for "$40.00" tagged "dining,date-night" split equally
    When "Alex" filters the ledger by tag "dining" and searches "Pizza"
    Then only "Pizza Night" is visible in the feed
    And the header balance still reflects the full unfiltered group balance of "+$50.00"

  Scenario: Date-range filter narrows open items inclusively without mutating balance totals
    Given "Alex" adds an expense "October Groceries" on "2026-10-15" for "$60.00" paid by "Alex" split equally with "Sam"
    And "Alex" adds an expense "November Dinner" on "2026-11-10" for "$40.00" paid by "Alex" split equally with "Sam"
    When "Alex" filters the ledger from "2026-11-01" to "2026-11-30"
    Then only "November Dinner" is visible in the feed
    And the header balance still reflects the full unfiltered group balance of "+$50.00"

  Scenario: Universal duplicate check warns on similar expenses while allowing confirmation
    Given "Alex" adds an expense "Costco Wholesale Run" on "2026-12-20" for "$142.00" paid by "Alex" split equally with "Sam"
    When "Alex" checks for duplicates on "COSTCO WHSE #0421" dated "2026-12-21" for "$142.00"
    Then the duplicate check warns that "Costco Wholesale Run" is a possible duplicate
    When "Alex" confirms and saves "COSTCO WHSE #0421" on "2026-12-21" for "$142.00"
    Then both "Costco Wholesale Run" and "COSTCO WHSE #0421" exist in "Household"

  Scenario: Universal duplicate check warns on unrelated descriptions with the same amount within 3 days
    Given "Alex" adds an expense "Trader Joe's" on "2026-12-20" for "$56.19" paid by "Alex" split equally with "Sam"
    When "Alex" checks for duplicates on "Groceries for dinner" dated "2026-12-21" for "$56.19"
    Then the duplicate check warns that "Trader Joe's" matches with reason "same_amount_date" and label "Same amount, 1 day apart"
    When "Alex" confirms and saves "Groceries for dinner" on "2026-12-21" for "$56.19"
    Then both "Trader Joe's" and "Groceries for dinner" exist in "Household"

  Scenario: Group-customizable exclusive categories work alongside freeform tags and preserve removed categories on existing expenses
    When "Alex" adds custom category "Pets" to "Household"
    And "Alex" adds an expense "Chewy AutoShip" for "$40.00" in category "Pets" tagged "vet" split equally
    And "Alex" adds an expense "Trader Joe's Run" for "$60.00" with automatic category split equally
    Then "Trader Joe's Run" has category "Groceries"
    And "Chewy AutoShip" has category "Pets"
    When "Alex" filters the ledger by category "Pets"
    Then only "Chewy AutoShip" is visible in the feed
    And the header balance still reflects the full unfiltered group balance of "+$50.00"
    When "Alex" removes custom category "Pets" from "Household"
    And "Alex" edits "Chewy AutoShip" from "$40.00" to "$45.00"
    Then "Chewy AutoShip" still has category "Pets"

  Scenario: Payee and description are individually optional with description-first category inference
    When "Alex" adds an expense with payee "Blue Bottle" and blank description for "$12.00" split equally
    Then the latest expense in "Household" has payee "Blue Bottle" and description "" and category "Dining"
    When "Alex" tries to add an expense with blank payee and blank description for "$10.00"
    Then the request is rejected with status 422
    When "Alex" adds an expense with payee "Target" and description "Ibuprofen & bandages" for "$18.50" split equally
    Then the expense for "Ibuprofen & bandages" has payee "Target" and category "Health"
    When "Alex" edits the payee of "Ibuprofen & bandages" to "CVS" and description to "First aid kit"
    Then the expense for "First aid kit" has payee "CVS" and category "Health"
    When "Alex" searches the ledger for "CVS"
    Then only "First aid kit" is visible in the feed

  Scenario: Itemized expense with proportional shipping fee and negative proportional coupon allocates net pool accurately
    When "Alex" creates an itemized expense "Winter Gear" paid by "Alex" with tax "$5.00", tip "$0.00", and allocation items:
      | name          | amount | allocation_mode | assigned_to | category |
      | Jacket        | 60.00  | assigned        | Alex        |          |
      | Boots         | 40.00  | assigned        | Sam         |          |
      | Shipping      | 5.00   | proportional    |             |          |
      | Member Coupon | -15.00 | proportional    |             |          |
    Then the expense total is "$95.00" with splits:
      | member | owed   |
      | Alex   | $57.00 |
      | Sam    | $38.00 |
    And "Household" net balances sum strictly to "$0.00"

  Scenario: Validation guards reject invalid proportional and negative line items
    When "Alex" attempts an itemized expense with a negative "assigned" item "-5.00"
    Then the request is rejected with status 422
    When "Alex" attempts an itemized expense with a "proportional" item assigned to "Alex"
    Then the request is rejected with status 422
    When "Alex" attempts an itemized expense with a negative "proportional" item carrying explicit category "Shopping"
    Then the request is rejected with status 422
    When "Alex" attempts an itemized expense with only a "proportional" item and no positive assigned subtotal
    Then the request is rejected with status 422

  Scenario: Personal split mode allows unassigned stored line items, tax, and tip with zero balance impact
    When "Alex" creates a personal expense "Running Shoes" for "$35.00" paid by "Alex" with tax "$2.00" and unassigned stored items:
      | name     | amount | allocation_mode |
      | Shoes    | 30.00  | assigned        |
      | Shipping | 3.00   | proportional    |
    Then "Running Shoes" has split_mode "personal" and 100% owed by "Alex"
    And "Household" net balances are all "$0.00"
    When "Alex" attempts a personal expense with an assigned line item
    Then the request is rejected with status 422
    When "Alex" attempts to set "Household" default split mode to "personal"
    Then the request is rejected with status 422

  Scenario: Per-item category overrides and required category_icons roll up accurately
    When "Alex" attempts to add custom category "Garden" without an emoji icon
    Then the request is rejected with status 422
    When "Alex" adds custom category "Garden" with icon "🌱" to "Household"
    And "Alex" adds an equal expense "Target Run" for "$55.00" in category "Groceries" with tax "$5.00" and categorized items:
      | name     | amount | category |
      | Apples   | 30.00  |          |
      | Vitamins | 20.00  | Health   |
    Then "Target Run" has category_breakdown:
      | category  | amount |
      | Groceries | $33.00 |
      | Health    | $22.00 |
    When "Alex" filters the ledger by category "Health"
    Then only "Target Run" is visible in the feed
    And the header balance still reflects the full unfiltered group balance of "+$27.50"

  Scenario: Activity log edit diffs capture items, tax, and tip while no-op saves log nothing
    Given "Alex" adds an equal expense "Hardware Store" for "$25.00" with tax "$2.00" and unassigned items:
      | name  | amount |
      | Nails | 23.00  |
    When "Alex" edits "Hardware Store" items to "Nails" "$18.00" and "Screws" "$10.00" with tax "$2.00" and tip "$1.00" and total "$31.00"
    Then the latest "edited" activity log for "Hardware Store" includes items, tax_minor, and tip_minor diffs
    When "Alex" re-submits an identical no-op edit for "Hardware Store"
    Then no new activity log entry is created for "Hardware Store"
