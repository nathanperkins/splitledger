@phase4 @api @ui
Feature: Ephemeral Statement Import and Private Drafts
  As a user importing credit card or bank statements (USAA, Citi, US Bank, Bilt, Splitwise, CSV, PDF)
  I want raw statement files discarded immediately after in-memory parsing
  And candidate transactions saved into my own private draft until I choose to commit or discard them

  Background:
    Given a group "Household" with members "Alex" and "Sam"
    And "Household" default split is "equal"
    And "Alex" already has an expense "Costco Wholesale Run" on "2026-12-20" for "$142.00" tagged "groceries"
    And "Alex" already has an expense "Trader Joe's Groceries" on "2026-12-05" for "$120.00" tagged "groceries"

  Scenario: Raw uploaded CSV and PDF files are never persisted to disk or storage
    When "Alex" uploads a statement file "citi-december.csv" for parsing
    Then the parse response succeeds with normalized candidate rows
    And zero raw statement files exist in the attachment storage or database blobs
    When "Alex" uploads a PDF statement "usbank-december.pdf" with Gemini opt-in disabled
    Then zero raw PDF files exist on disk or in storage

  Scenario Outline: Local CSV parser detects bank format, skips autopay rows, and flags refunds
    When "Alex" uploads a "<source>" CSV containing a purchase, a merchant refund, and an autopay payment
    Then the detected source is "<source>"
    And the autopay/bill-payment row is excluded
    And the purchase row has is_refund "false" and the refund row has is_refund "true"

    Examples:
      | source    |
      | usaa      |
      | citi      |
      | usbank    |
      | bilt      |
      | splitwise |

  Scenario: PDF parsing tries local text extraction first and only calls gemini-flash-latest with explicit opt-in
    When "Alex" uploads an unstructured PDF statement "bilt.pdf" with Gemini opt-in unchecked
    Then the backend does NOT send the PDF bytes to Gemini
    And informs the user they can opt in per upload to use transient Gemini extraction
    When "Alex" re-uploads "bilt.pdf" with the explicit per-upload Gemini opt-in toggle enabled
    Then the backend sends the PDF bytes transiently in memory to "gemini-flash-latest"
    And still discards the raw PDF bytes immediately after returning candidate rows

  Scenario: Duplicate detection, refund matching, auto-tags, and group default split populate the draft
    When "Alex" uploads a Citi CSV containing:
      | date       | description        | debit  | credit |
      | 2026-12-21 | COSTCO WHSE #0421  | 142.00 |        |
      | 2026-12-19 | TRADER JOE'S #122  |        | 18.00  |
      | 2026-12-22 | BLUE BOTTLE COFFEE | 14.75  |        |
    Then "COSTCO WHSE #0421" is flagged as a possible duplicate of "Costco Wholesale Run" and defaulted unchecked
    And "TRADER JOE'S #122" is flagged as a refund suggesting parent expense "Trader Joe's Groceries"
    And "BLUE BOTTLE COFFEE" is defaulted checked as a new expense using the "Household" default split
    And "COSTCO WHSE #0421" omits duplicate auto-suggested tag "groceries" under category "Groceries"

  Scenario: Import draft is strictly private to the uploader and persists indefinitely
    Given "Alex" parses "citi-december.csv" creating private draft "D1"
    When "Sam" attempts to list or open draft "D1"
    Then the request is rejected with HTTP 403 Forbidden
    When "Alex" reloads the browser and returns days later
    Then draft "D1" is still available with all edits intact (no automatic expiration)

  Scenario: Editing rows inside a draft and committing creates expenses and linked refunds
    Given "Alex" has private draft "D1" containing "BLUE BOTTLE COFFEE" ($14.75) and refund "TRADER JOE'S #122" ($18.00)
    When "Alex" edits "BLUE BOTTLE COFFEE" description to "Blue Bottle Morning Latte" and tags to "coffee,dining" inside the draft
    And links "TRADER JOE'S #122" to parent expense "Trader Joe's Groceries"
    And clicks "Commit Selected"
    Then "Blue Bottle Morning Latte" ($14.75) is added above the settlement line tagged "coffee,dining"
    And a confirmed "$18.00" linked refund on "Trader Joe's Groceries" is added above the settlement line
    And draft "D1" marks those rows committed (or clears when all rows are committed or discarded)

  Scenario: Committing a duplicate import row with replace_existing updates the matched expense in place
    Given "Sam" adds a comment "Imported note stays" on "Costco Wholesale Run"
    When "Alex" uploads a Citi CSV containing:
      | date       | description       | debit  | credit |
      | 2026-12-21 | COSTCO WHSE #0421 | 150.00 |        |
    And "Alex" enables replace_existing on "COSTCO WHSE #0421" targeting "Costco Wholesale Run" and selects it
    And clicks "Commit Selected"
    Then the import commit creates 0 new expenses and 1 replacement
    And "Costco Wholesale Run" keeps its original expense ID with updated amount "$150.00" and comment "Imported note stays"

  Scenario: Multi-pair metadata added in a draft persists across reloads and commits to the ledger
    Given "Alex" has private draft "D1" containing "BLUE BOTTLE COFFEE" ($14.75)
    When "Alex" adds metadata pairs "order_id"="BB-100" and "store"="Hayes Valley" to "BLUE BOTTLE COFFEE" in draft "D1"
    And reloads the browser
    Then "BLUE BOTTLE COFFEE" in draft "D1" still displays metadata pairs "order_id"="BB-100" and "store"="Hayes Valley"
    When "Alex" clicks "Commit Selected"
    Then the committed "BLUE BOTTLE COFFEE" expense includes metadata "order_id"="BB-100" and "store"="Hayes Valley"

  Scenario: Splitwise JSON export import creates exact splits, inverts settlements, carries opening balances, and enrolls placeholder members on commit
    When "Alex" inspects and parses a synthetic Splitwise JSON export with a placeholder member "Jordan" and an opening balance cutoff
    Then the Splitwise draft includes an opening balance carry-forward expense and an inverted settlement payment
    And placeholder member "Jordan" is not yet in "Household" before commit
    When "Alex" clicks "Commit Selected"
    Then placeholder member "Jordan" is enrolled in "Household" as a non-loginable member
    And the committed Splitwise settlement and expense are persisted chronologically with notes

  Scenario: Draft row edited with category and personal split mode commits with zero balance impact
    Given "Alex" has private draft "D1" containing "SOLO GEAR SHOP" ($45.00)
    When "Alex" edits "SOLO GEAR SHOP" category to "Shopping" and split_mode to "personal" inside draft "D1"
    And clicks "Commit Selected"
    Then the committed "SOLO GEAR SHOP" expense has category "Shopping", split_mode "personal", and "$0.00" balance impact on "Sam"

  Scenario: Committed import batch items endpoint returns paginated committed ledger entries
    Given "Alex" has private draft "D1" containing "BLUE BOTTLE COFFEE" ($14.75) and refund "TRADER JOE'S #122" ($18.00)
    When links "TRADER JOE'S #122" to parent expense "Trader Joe's Groceries"
    And clicks "Commit Selected"
    Then GET import-batches items for draft "D1" returns 2 committed entries with live entity IDs
