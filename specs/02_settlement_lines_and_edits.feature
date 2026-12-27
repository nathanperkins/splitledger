@phase1 @api @ui
Feature: Per-User Settlement Lines and Post-Settlement Edits
  As a user settling up regularly
  I want editing or deleting a settled expense to leave history truthful below my settlement line
  And add a clear Adjustment card above my settlement line showing what was settled and what settles next

  Background:
    Given a 2-person group "Household" with members "Alex" and "Sam"
    And "Alex" adds an expense "Sushi Dinner" on "2026-12-10" for "$100.00" paid by "Alex" split equally with "Sam"
    And "Alex" adds an expense "Electric Bill" on "2026-12-08" for "$40.00" paid by "Sam" split equally with "Alex"

  Scenario: Partial payment stays in the open cycle and does not stamp a settlement line
    When "Sam" pays "Alex" "$10.00" via "venmo" on "2026-12-12"
    Then "Sam" still owes "Alex" "$20.00"
    And neither "Alex" nor "Sam" has a new settlement line checkpoint
    And the "$10.00" payment appears inside the open cycle

  Scenario: Full settlement in a 2-person group stamps a checkpoint line for both users
    When "Sam" pays "Alex" "$30.00" via "venmo" on "2026-12-15"
    Then a Settlement Line checkpoint dated "2026-12-15" is stamped for "Alex" and "Sam"
    And the open cycle above the line is empty
    And the net balance for both "Alex" and "Sam" is "$0.00"

  Scenario: Editing a settled expense creates an Adjustment card above the line and locks the snapshot below
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" previews editing "Sushi Dinner" from "$100.00" to "$120.00"
    Then the edit preview warns that an Adjustment card will appear above the "2026-12-15" settlement line
    And the preview shows already settled "$100.00", updated "$120.00", and will settle next "+$10.00" for "Alex"
    When "Alex" saves the edit to "$120.00"
    Then below checkpoint "C1", "Sushi Dinner" still displays its locked snapshot total "$100.00" with badge "Adjusted +$20.00 above line"
    And above checkpoint "C1", one Adjustment card for "Sushi Dinner" shows:
      | field             | value             |
      | Already settled   | $100.00 ($50.00)  |
      | Updated to        | $120.00 ($60.00)  |
      | Will settle next  | +$10.00           |
    And "Sam" owes "Alex" "$10.00"
    And the open cycle sum equals each user's lifetime net balance

  Scenario: Clicking a settled item from a settlement line or adjustment card shows its complete history
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    And "Alex" edits "Sushi Dinner" from "$100.00" to "$120.00"
    When "Sam" clicks "Sushi Dinner" from below checkpoint "C1"
    Then the Item Detail & History view shows:
      | event   | detail                                                                 |
      | created | Created on 2026-12-10 at $100.00                                       |
      | settled | Settled in checkpoint C1 on 2026-12-15 at $100.00                      |
      | edited  | Edited from $100.00 to $120.00 (adjustment +$10.00 owed to Alex)       |
    When "Sam" closes it and clicks the "Sushi Dinner" Adjustment card above checkpoint "C1"
    Then the exact same complete Item Detail & History view opens

  Scenario: Double-editing a settled expense keeps one combined adjustment anchored to settled baseline
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" edits "Sushi Dinner" from "$100.00" to "$120.00"
    And "Alex" edits "Sushi Dinner" a second time from "$120.00" to "$140.00"
    Then exactly one Adjustment card for "Sushi Dinner" appears above checkpoint "C1"
    And that card shows already settled "$100.00", updated to "$140.00", and will settle next "+$20.00" for "Alex"
    And the item's full activity history contains both individual edits ("$100.00 → $120.00" and "$120.00 → $140.00")

  Scenario: Reverting a settled expense back to its settled baseline removes the open adjustment
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    And "Alex" edits "Sushi Dinner" from "$100.00" to "$120.00"
    When "Alex" edits "Sushi Dinner" back to "$100.00"
    Then the open Adjustment card above checkpoint "C1" is removed
    And both users' balances return to "$0.00"

  Scenario: Deleting and restoring a settled expense places and clears a Reversal adjustment
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" deletes "Sushi Dinner"
    Then a "Reversal" adjustment appears above checkpoint "C1" showing already settled "$100.00", updated "$0.00", and will settle next "-$50.00" for "Alex"
    And "Alex" owes "Sam" "$50.00"
    When "Alex" restores "Sushi Dinner" from the Activity Log
    Then the Reversal adjustment disappears and balances return to "$0.00"

  Scenario: Settling an adjustment advances the baseline so future edits anchor to the new checkpoint
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    And "Alex" edits "Sushi Dinner" from "$100.00" to "$116.00"
    And "Sam" pays "Alex" "$8.00" via "venmo" on "2026-12-20" creating checkpoint "C2"
    When "Alex" edits "Sushi Dinner" from "$116.00" to "$130.00"
    Then the new Adjustment card above checkpoint "C2" anchors to already settled "$116.00" (not "$100.00")
    And shows updated to "$130.00" and will settle next "+$7.00" for "Alex"

  Scenario: Adding a backdated expense dated before a settlement line places it above the line
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" adds an expense "Parking Ticket" dated "2026-12-11" for "$20.00" split equally
    Then "Parking Ticket" appears above checkpoint "C1" with badge "Backdated"
    And "Sam" owes "Alex" "$10.00"

  Scenario: Per-user settlement lines in a 3-person group with Simplify Debts
    Given a 3-person group "Tahoe Trip" with "Alex", "Sam", and "Jordan" and Simplify Debts enabled
    And "Alex" adds "Cabin" for "$300.00" paid by "Alex" split equally ($100 each)
    And "Sam" adds "Snacks" for "$60.00" paid by "Sam" split equally ($20 each)
    # Net: Alex +$180, Sam -$60, Jordan -$120
    When "Sam" pays "Alex" "$60.00" via "venmo" on "2026-12-15"
    Then "Sam" receives a personal Settlement Line checkpoint dated "2026-12-15" showing "Settled up"
    And "Alex" and "Jordan" do NOT receive settlement lines because Jordan still owes Alex "$120.00"
    When "Alex" adds "Lift Tickets" for "$100.00" paid by "Alex" split equally between "Alex" and "Jordan" only
    Then "Sam"'s view remains cleanly settled up with no new item above Sam's line
    When "Alex" edits "Cabin" from "$300.00" to "$330.00" (split equally across all three)
    Then "Sam" sees an Adjustment card above Sam's "2026-12-15" line showing Sam owes "+$10.00" next
    And "OpenCycleNet(U) == LifetimeNet(U)" holds for "Alex", "Sam", and "Jordan"

  Scenario: Multi-cycle settlement history preserves C1 and C2 settlement lines, partial payments, and settled adjustments
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    And "Alex" edits "Sushi Dinner" from "$100.00" to "$116.00"
    And "Alex" adds an expense "Brunch" on "2026-12-18" for "$40.00" paid by "Alex" split equally with "Sam"
    When "Sam" pays "Alex" "$10.00" via "zelle" on "2026-12-19"
    And "Sam" pays "Alex" "$18.00" via "venmo" on "2026-12-20" creating checkpoint "C2"
    Then "Alex"'s settled history lists checkpoints "C2" then "C1" with triggering payment details:
      | label | date       | from | to   | amount | method |
      | C2    | 2026-12-20 | Sam  | Alex | $18.00 | venmo  |
      | C1    | 2026-12-15 | Sam  | Alex | $30.00 | venmo  |
    And "Alex"'s settled payments under "C2" include both "$18.00" via "venmo" and "$10.00" via "zelle"
    And "Alex"'s settled adjustments under "C2" include "Sushi Dinner" with delta "+$8.00"
    And the open cycle sum equals each user's lifetime net balance

  Scenario: Replacing a duplicate open expense preserves ID, comments, linked refunds, and history
    Given "Sam" adds a comment "Keep this note" on "Sushi Dinner"
    And "Alex" records a confirmed "$20.00" proportional refund "Partial Credit" on "Sushi Dinner"
    When "Alex" replaces duplicate expense "Sushi Dinner" with amount "$110.00" and description "Sushi Dinner Updated"
    Then "Sushi Dinner Updated" keeps the original expense ID of "Sushi Dinner"
    And "Sushi Dinner Updated" still has comment "Keep this note", 1 linked refund, and an "edited" history entry

  Scenario: Replacing a duplicate settled expense creates an adjustment above the settlement line
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" replaces duplicate expense "Sushi Dinner" with amount "$120.00" and description "Sushi Dinner"
    Then above checkpoint "C1", one Adjustment card for "Sushi Dinner" shows:
      | field             | value             |
      | Already settled   | $100.00 ($50.00)  |
      | Updated to        | $120.00 ($60.00)  |
      | Will settle next  | +$10.00           |
    And "Sam" owes "Alex" "$10.00"

  Scenario: Settling a personal expense and toggling personal to equal and back reconciles adjustments cleanly
    Given "Alex" adds a personal expense "Solo Lunch" for "$24.00" paid by "Alex"
    And "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    Then "Solo Lunch" below checkpoint "C1" has split_mode "personal" and net impact "$0.00"
    When "Alex" changes settled "Solo Lunch" split mode to "equal"
    Then above checkpoint "C1", an adjustment card exists for "Solo Lunch" and "Sam" owes "Alex" "$12.00"
    When "Alex" changes settled "Solo Lunch" split mode back to "personal"
    Then zero open adjustment cards exist for "Solo Lunch" and balances are "$0.00"

  Scenario: Settlement details endpoint returns cycle summary and enforces owner isolation
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" fetches settlement details for checkpoint "C1"
    Then the settlement detail reports total_payment_minor 3000, net_settled_minor 3000, and includes "Sushi Dinner"
    When "Sam" attempts to fetch "Alex"'s checkpoint "C1" details
    Then the request is rejected with status 403 Forbidden

  Scenario: Bulk metadata edit updates open and settled expenses without creating adjustments
    Given "Sam" settles "$30.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    And "Alex" adds an expense "Coffee Beans" on "2026-12-18" for "$20.00" paid by "Alex" split equally with "Sam"
    When "Alex" bulk-updates "Sushi Dinner" and "Coffee Beans" to category "Dining" with tags "bulk-checked"
    Then the bulk update reports updated_count 2
    And both "Sushi Dinner" and "Coffee Beans" have category "Dining" and tag "bulk-checked"
    And zero open adjustment cards exist and "Sam" still owes "Alex" "$10.00"
