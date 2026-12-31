@phase3 @api @ui
Feature: Receipt Photo Attachment & Automatic AI Extraction
  As a user attaching or scanning receipts
  I want receipts automatically parsed with Gemini and attached to my expense
  So that logging is fast on mobile while still preserving the photo for manual entry if AI parsing fails

  Background:
    Given a group "Household" with members "Alex" and "Sam"
    And I am signed in as "Alex"

  @mobile
  Scenario: Uploading a receipt photo without GEMINI_API_KEY automatically extracts itemized lines in mock mode
    Given "GEMINI_API_KEY" is not configured
    When "Alex" uploads a receipt photo "target-receipt.jpg"
    Then the uploaded image is saved via StorageAdapter with a scheme URI like "local://<id>.jpg"
    And the UI loads the preview through the authenticated "/api/attachments/<id>" endpoint
    And the parser mode is marked "mock" with a clear banner explaining mock data is shown
    And extracted line items, tax, tip, and suggested tags appear in an editable tap-to-assign list

  @mobile
  Scenario: Explicit allow_gemini=false still attaches the receipt photo without extraction
    Given "GEMINI_API_KEY" is not configured
    When "Alex" uploads a receipt photo "plain-receipt.jpg" without Gemini opt-in
    Then the uploaded image is saved via StorageAdapter with a scheme URI like "local://<id>.jpg"
    And the UI loads the preview through the authenticated "/api/attachments/<id>" endpoint
    And the parser mode is marked "attach_only" with no extracted line items

  Scenario: Live Gemini extraction uses gemini-3.5-flash-lite, suggests tags, and warns on total mismatch
    Given "GEMINI_API_KEY" is configured and "GEMINI_MODEL" defaults to "gemini-3.5-flash-lite"
    And Gemini returns items summing to "$60.00", tax "$5.00", tip "$10.00", printed total "$77.00", and suggested tags "dining,ramen"
    When "Alex" uploads a receipt photo "dinner.jpg"
    Then the parsed result includes parser mode "gemini" and suggested tags "dining,ramen"
    And a warning banner notifies the user of the "$2.00" difference from the printed total

  Scenario: Assigning individual and shared items calculates proportional tax and tip and attaches receipt_uri
    When "Alex" assigns extracted receipt items:
      | item        | price  | assigned_to |
      | Dish Soap   | $10.00 | Alex, Sam   |
      | Running Hat | $30.00 | Sam         |
    And tax is "$4.00" and tip is "$0.00"
    And saves the receipt as an expense paid by "Alex"
    Then the saved expense total is "$44.00" with its receipt_uri attached
    And "Alex" owes "$5.50" ($5.00 subtotal + $0.50 tax) and "Sam" owes "$38.50" ($35.00 subtotal + $3.50 tax)
    And opening the expense later preserves the original line items and receipt image for editing

  Scenario: Storing extracted line items on an equal split supports single-item refunds split by parent share
    When "Alex" saves an equal split expense of "$44.00" paid by "Alex" with tax "$4.00", tip "$0.00", and stored line items:
      | item        | price  | quantity |
      | Dish Soap   | $10.00 | 1        |
      | Running Hat | $30.00 | 1        |
    And "Alex" logs an items refund for "Dish Soap" quantity 1
    Then the refund amount is "$11.00" credited "$5.50" to "Alex" and "$5.50" to "Sam"

  Scenario: Personal split preserves scanned receipt items, tax, and tip with zero balance impact
    When "Alex" saves a personal receipt expense of "$35.00" paid by "Alex" with tax "$2.00", tip "$0.00", and unassigned items:
      | name     | price  | quantity |
      | Notebook | $20.00 | 1        |
      | Pens     | $13.00 | 1        |
    Then the saved personal receipt expense keeps 2 stored items and tax "$2.00" with "$0.00" balance impact
    When "Alex" attempts to save a personal receipt expense with an assigned line item
    Then the receipt expense request is rejected with HTTP 422

  Scenario: Receipt scan extracts proportional fee and negative coupon, strips negative item category, and allocates shares
    Given "GEMINI_API_KEY" is configured and "GEMINI_MODEL" defaults to "gemini-3.5-flash-lite"
    And Gemini returns proportional receipt items with a negative coupon carrying category "Shopping"
    When "Alex" uploads a receipt photo "coupon-receipt.jpg"
    Then the scanned negative proportional coupon has its category stripped to ""
    When "Alex" saves the scanned proportional receipt as an itemized expense
    Then the saved expense total is "$95.00" with Alex owing "$57.00" and Sam owing "$38.00"

  Scenario: Non-itemized expense with stored receipt items enforces exact total match
    When "Alex" attempts to save an equal expense of "$40.00" with tax "$4.00" and stored items totaling "$40.00"
    Then the receipt expense request is rejected with HTTP 422
    When "Alex" adds a negative proportional discount of "-$4.00" so items plus tax match "$40.00"
    Then the equal expense saves with status 201 and preserves 3 stored items

  Scenario: Uploading a PDF receipt stores the PDF safely and extracts mock invoice details
    Given "GEMINI_API_KEY" is not configured
    When "Alex" uploads a receipt PDF "amazon-invoice.pdf"
    Then the uploaded PDF is saved with content type "application/pdf" and a ".pdf" URI
    And the parsed result includes parser mode "mock" and 1 attachment in attachments

  Scenario: Uploading multiple receipt pages attaches every page to one expense
    Given "GEMINI_API_KEY" is not configured
    When "Alex" uploads 2 receipt photos "page1.jpg" and "page2.jpg" together
    Then the scan returns 2 attachments in order
    When "Alex" saves the multi-page receipt as an expense paid by "Alex"
    Then the expense detail lists 2 receipt_attachments in order

  Scenario: Attaching, adding a page, and removing receipts on an existing expense leaves balances unchanged
    When "Alex" creates an equal expense "Coffee Run" of "$12.00" paid by "Alex" without a receipt
    And "Alex" attaches receipt photo "coffee.jpg" to "Coffee Run" without Gemini extraction
    Then the expense "Coffee Run" lists 1 receipt_attachment with amount "$12.00"
    When "Alex" adds receipt photo "coffee-p2.jpg" to "Coffee Run" without Gemini extraction
    Then the expense "Coffee Run" lists 2 receipt_attachments
    When "Alex" removes the first receipt from "Coffee Run"
    Then the expense "Coffee Run" lists 1 receipt_attachment and group balances are unchanged

  Scenario: Scanning a return receipt during refund creation pre-fills refund fields and attaches the receipt
    Given "GEMINI_API_KEY" is not configured
    When "Alex" creates an itemized expense "Target Return Order" of "$44.00" paid by "Alex" with tax "$4.00" and items:
      | name        | price  | quantity | assigned_to |
      | Dish Soap   | $10.00 | 1        | Alex, Sam   |
      | Running Hat | $30.00 | 1        | Sam         |
    And "Alex" scans return receipt "return-partial.jpg" for expense "Target Return Order"
    Then the refund scan parser mode is "mock" and returns 1 attachment
    When "Alex" creates a refund on "Target Return Order" using the scanned refund receipt
    Then the saved refund lists 1 receipt_attachment and the receipt binary loads for group members

  Scenario: Attaching and removing receipts on existing open and settled refunds keeps balances and snapshots unchanged
    When "Alex" creates an equal expense "Refundable Order" of "$50.00" paid by "Alex" without a receipt
    And "Alex" logs a confirmed proportional refund "Partial Credit" of "$20.00" on "Refundable Order" without a receipt
    And "Alex" attaches receipt photo "refund-open.jpg" to refund "Partial Credit" without Gemini extraction
    Then the refund "Partial Credit" lists 1 receipt_attachment
    When "Sam" settles up "$15.00" with "Alex"
    And "Alex" adds receipt photo "refund-settled.jpg" to refund "Partial Credit" without Gemini extraction
    Then the refund "Partial Credit" lists 2 receipt_attachments while settled
    When "Alex" removes the first receipt from refund "Partial Credit"
    Then the refund "Partial Credit" lists 1 receipt_attachment and the refund remains settled

