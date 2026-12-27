@phase2 @api @ui
Feature: First-Class Linked Refunds
  As a user returning an entire order or individual items (e.g., from an Amazon order)
  I want refunds linked directly to their original expense and split according to how the original payment was split
  So that balances stay accurate, refunds appear above settlement lines, and spending totals show net spend

  Background:
    Given a group "Household" with members "Alex" and "Sam"

  Scenario: Full linked refund cancels out the original expense cleanly
    Given "Alex" adds "Airbnb Deposit" for "$400.00" split equally with "Sam"
    When "Alex" adds a "full" confirmed refund of "$400.00" linked to "Airbnb Deposit" received by "Alex"
    Then the refund is linked directly to "Airbnb Deposit"
    And opening "Airbnb Deposit" item history includes the "$400.00" linked refund event
    And group balances are all "$0.00"
    And monthly net spend is "$0.00" (gross "$400.00" minus confirmed refunds "$400.00")

  Scenario: Refunding an entire itemized Amazon order reverses the exact original split
    Given "Alex" adds an itemized expense "Amazon Order" paid by "Alex":
      | item        | qty | unit_price | assigned_to |
      | Yoga Mat    | 1   | $40.00     | Sam         |
      | Soap Refill | 2   | $20.00     | Alex, Sam   |
      | USB-C Cable | 1   | $20.00     | Alex        |
    And tax is "$10.00" and tip is "$0.00"
    # Total $110.00 — Alex owes $44.00, Sam owes $66.00 (Sam owes Alex $66.00)
    When "Alex" adds a "full" confirmed refund of "$110.00" linked to "Amazon Order" received by "Alex"
    Then credited refund shares are Alex "$44.00" and Sam "$66.00"
    And group balances are all "$0.00"

  Scenario: Refunding a single solo item in an Amazon order credits only its original assignee
    Given "Alex" adds an itemized expense "Amazon Order" paid by "Alex":
      | item        | qty | unit_price | assigned_to |
      | Yoga Mat    | 1   | $40.00     | Sam         |
      | Soap Refill | 2   | $20.00     | Alex, Sam   |
      | USB-C Cable | 1   | $20.00     | Alex        |
    And tax is "$10.00" and tip is "$0.00"
    When "Alex" adds an "items" confirmed refund linked to "Amazon Order" received by "Alex" selecting:
      | item     | qty |
      | Yoga Mat | 1   |
    Then the default refund amount is "$44.00" ($40.00 item + $4.00 proportional tax)
    And credited refund shares are Alex "$0.00" and Sam "$44.00"
    And "Sam" now owes "Alex" "$22.00" (original "$66.00" minus "$44.00" credit)

  Scenario: Refunding partial quantity of a shared item splits according to that item's original split and prevents over-refunding
    Given "Alex" adds an itemized expense "Amazon Order" paid by "Alex":
      | item        | qty | unit_price | assigned_to |
      | Yoga Mat    | 1   | $40.00     | Sam         |
      | Soap Refill | 2   | $20.00     | Alex, Sam   |
      | USB-C Cable | 1   | $20.00     | Alex        |
    And tax is "$10.00" and tip is "$0.00"
    When "Alex" adds an "items" confirmed refund linked to "Amazon Order" received by "Alex" selecting:
      | item        | qty |
      | Soap Refill | 1   |
    Then the default refund amount is "$22.00" ($20.00 item + $2.00 proportional tax)
    And credited refund shares are Alex "$11.00" and Sam "$11.00"
    And "Sam" now owes "Alex" "$55.00"
    And the remaining refundable quantity for "Soap Refill" is "1"
    When "Alex" attempts to refund quantity "2" of "Soap Refill"
    Then the request is rejected with a validation error explaining only "1" remains refundable

  Scenario: Partial proportional refund preserves unequal split ratios
    Given "Alex" adds "Couch" for "$100.00" split 60/40 (Alex "$60.00", Sam "$40.00")
    When "Alex" adds a "proportional" confirmed refund of "$40.00" received by "Alex"
    Then credited refund shares are Alex "$24.00" and Sam "$16.00"
    And "Sam" now owes "Alex" "$24.00" (original "$40.00" minus "$16.00" credit)

  Scenario: Custom item refund credits only the person returning their item
    Given "Alex" adds "Target Run" for "$100.00" split equally ($50 each)
    When "Alex" adds a "custom" confirmed refund of "$30.00" received by "Alex" credited strictly to "Sam"
    Then "Sam" now owes "Alex" "$20.00"

  Scenario: Refund received by a non-payer adjusts balances accurately
    Given "Alex" adds "Hotel" for "$200.00" split equally ($100 each)
    When "Sam" receives a "$50.00" "proportional" confirmed voucher refund linked to "Hotel"
    Then the refund delta is Alex "+$25.00" and Sam "-$25.00"
    And "Sam" owes "Alex" "$125.00"

  Scenario: Refund on a settled expense appears above the latest settlement line
    Given "Alex" adds "Trader Joe's" for "$120.00" on "2026-12-05" split equally
    And "Sam" settles "$60.00" via "venmo" on "2026-12-15" creating checkpoint "C1"
    When "Alex" logs a confirmed "$18.00" proportional refund linked to "Trader Joe's" on "2026-12-19"
    Then the refund appears above checkpoint "C1"
    And "Alex" owes "Sam" "$9.00"
    And "Trader Joe's" below checkpoint "C1" keeps its locked settled snapshot of "$120.00"

  Scenario: Pending refund does not alter balances and survives a settlement checkpoint until confirmed
    Given "Alex" adds "Costco Run" for "$142.00" split equally ($71 each)
    When "Alex" adds a "pending" proportional refund of "$22.00" linked to "Costco Run"
    Then "Sam" still owes "Alex" "$71.00"
    And monthly confirmed refunds remain "$0.00" while pending returns show "$22.00"
    When "Sam" pays "Alex" "$71.00" via "venmo" on "2026-12-23" creating checkpoint "C1"
    Then the pending "$22.00" refund remains open above checkpoint "C1"
    When "Alex" clicks "Confirm credit" on the pending refund
    Then "Alex" now owes "Sam" "$11.00"
    And monthly confirmed refunds update to "$22.00"

  Scenario: Cumulative refund cap blocks over-refunding across modes and caps item defaults
    Given "Alex" adds "Target Coupon Run" for "$44.00" split equally with "Sam" and tax "$4.00" with items:
      | item        | qty | unit_price |
      | Dish Soap   | 1   | $10.00     |
      | Running Hat | 1   | $30.00     |
    And "Alex" adds a "proportional" confirmed refund of "$10.00" linked to "Target Coupon Run" received by "Alex"
    When "Alex" adds an "items" confirmed refund linked to "Target Coupon Run" received by "Alex" selecting:
      | item        | qty |
      | Dish Soap   | 1   |
      | Running Hat | 1   |
    Then the default refund amount is "$34.00" (capped at remaining refundable dollars)
    And group balances are all "$0.00"
    When "Alex" attempts a "proportional" refund of "$1.00" linked to "Target Coupon Run"
    Then the refund request is rejected with status "422" mentioning "remaining refundable balance"

  Scenario: Items refund on an itemized expense with proportional fee and negative coupon scales net pool
    Given "Alex" adds an itemized expense "Outdoor Order" paid by "Alex" with tax "$5.00" and proportional items:
      | name          | amount | allocation_mode | assigned_to |
      | Jacket        | 60.00  | assigned        | Alex        |
      | Boots         | 40.00  | assigned        | Sam         |
      | Member Coupon | -15.00 | proportional    |             |
    When "Alex" adds an "items" confirmed refund linked to "Outdoor Order" received by "Alex" selecting:
      | item   | qty |
      | Jacket | 1   |
    Then the default refund amount is "$54.00" (net proportional pool scaled)
    And refundable_items for "Outdoor Order" excludes "Member Coupon"
    When "Alex" attempts to directly refund proportional item "Member Coupon" on "Outdoor Order"
    Then the refund request is rejected with status "422" mentioning "proportional"

  Scenario: Steep proportional discount making item refund default non-positive requires explicit amount
    Given "Alex" adds an itemized expense "Heavy Discount Order" paid by "Alex" with tax "$0.00" and proportional items:
      | name        | amount | allocation_mode | assigned_to |
      | Shirt       | 0.50   | assigned        | Alex        |
      | Pants       | 99.50  | assigned        | Sam         |
      | Huge Rebate | -99.90 | proportional    |             |
    When "Alex" attempts an "items" confirmed refund linked to "Heavy Discount Order" without an explicit amount selecting:
      | item  | qty |
      | Shirt | 1   |
    Then the refund request is rejected with status "422" mentioning "non-positive"
    When "Alex" adds an "items" confirmed refund of "$0.10" linked to "Heavy Discount Order" received by "Alex" selecting:
      | item  | qty |
      | Shirt | 1   |
    Then the default refund amount is "$0.10" (explicit override succeeds)

  Scenario: Protecting refunded items from switching to proportional across active and restored refunds
    Given "Alex" adds an itemized expense "Apparel Order" paid by "Alex" with tax "$0.00" and proportional items:
      | name  | amount | allocation_mode | assigned_to |
      | Shirt | 25.00  | assigned        | Alex        |
      | Scarf | 15.00  | assigned        | Sam         |
    And "Alex" adds an "items" confirmed refund linked to "Apparel Order" received by "Alex" selecting:
      | item  | qty |
      | Shirt | 1   |
    When "Alex" attempts to switch refunded item "Shirt" on "Apparel Order" to "proportional"
    Then the request fails with HTTP 409 Conflict
    When "Alex" soft-deletes that refund, switches "Shirt" on "Apparel Order" to "proportional", and attempts to restore the refund
    Then the refund restore fails with HTTP 409 Conflict mentioning "proportional"

  Scenario: Items refund on a mixed-category expense credits each refunded item's override category
    Given "Alex" adds an equal expense "Pharmacy Run" in category "Groceries" dated "2026-12-20" for "$55.00" with tax "$5.00" and categorized refund items:
      | name     | amount | category |
      | Apples   | 30.00  |          |
      | Vitamins | 20.00  | Health   |
    When "Alex" adds an "items" confirmed refund on "2026-12-21" linked to "Pharmacy Run" received by "Alex" selecting:
      | item     | qty |
      | Vitamins | 1   |
    Then monthly spending for "2026-12" reports net "$33.00" for "Groceries" and "$0.00" for "Health"

