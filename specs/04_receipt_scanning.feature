@phase3 @api @ui
Feature: AI Itemized Receipt Scanning
  As a user splitting restaurant or store receipts
  I want to snap or upload a receipt photo, tap who got each item, and split tax and tip proportionally
  So that I never have to type out line items or calculate tax ratios by hand

  Background:
    Given a group "Household" with members "Alex" and "Sam"
    And I am signed in as "Alex"

  @mobile
  Scenario: Uploading a receipt photo stores a receipt_uri and extracts itemized lines in mock mode
    Given "GEMINI_API_KEY" is not configured
    When "Alex" uploads a receipt photo "target-receipt.jpg" in the Scan Receipt modal
    Then the uploaded image is saved via StorageAdapter with a scheme URI like "local://<id>.jpg"
    And the UI loads the preview through the authenticated "/api/attachments/<id>" endpoint
    And the parser mode is marked "mock" with a clear banner explaining mock data is shown
    And extracted line items, tax, tip, and suggested tags appear in an editable tap-to-assign list

  Scenario: Live Gemini extraction uses gemini-flash-latest, suggests tags, and warns on total mismatch
    Given "GEMINI_API_KEY" is configured and "GEMINI_MODEL" defaults to "gemini-flash-latest"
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
