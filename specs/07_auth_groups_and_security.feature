@phase1
Feature: Auth, Access Control, Responsive PWA Layout, and Accessibility
  As a user trusting SplitLedger with shared household finances
  I want secure Google OAuth, strict authorization checks, authenticated attachments, and a polished mobile/desktop PWA
  So that our ledger stays private and effortless on iPhone, Android, and desktop

  @api
  Scenario: Google OAuth callback sets an HttpOnly SameSite=Lax session cookie
    Given Google OAuth credentials are configured
    When a user completes the OAuth login callback with a valid state cookie and authorization code
    Then the response sets a session cookie with "HttpOnly" and "SameSite=Lax"
    And redirects the user to "/"

  @api
  Scenario: ALLOWED_EMAILS blocks unlisted Google accounts during OAuth callback
    Given Google OAuth credentials are configured with ALLOWED_EMAILS "alex@example.com, sam@example.com"
    When an unlisted user "stranger@example.com" completes the OAuth login callback
    Then the server responds with HTTP 403 Forbidden
    And no session cookie is set and no user exists for "stranger@example.com"

  @api
  Scenario: Dev user switcher is hard-disabled in production
    Given the server runs with "ENV=production"
    When a client calls "POST /api/auth/dev-switch"
    Then the server responds with HTTP 403 Forbidden

  @api
  Scenario: Non-members cannot view or modify another group's ledger
    Given a group "Household" containing only "Alex" and "Sam"
    And an authenticated user "Jordan" who is NOT a member of "Household"
    When "Jordan" requests "Household"'s ledger, activity log, recurring bills, or CSV/JSON exports
    Then every request is rejected with HTTP 403 Forbidden

  @api
  Scenario: Authenticated attachment endpoint blocks path traversal and non-member access
    Given a receipt image attached to an expense in "Household" with URI "local://abc123.jpg"
    When a client requests "/api/attachments/..%2F..%2Fetc%2Fpasswd"
    Then the server responds with HTTP 400 or HTTP 404 and never reads outside the storage adapter root
    When non-member "Jordan" requests "/api/attachments/abc123.jpg"
    Then the server responds with HTTP 403 Forbidden

  @ui @mobile
  Scenario: Mobile and desktop viewports render without overflow and use accessible native dialogs
    Given I open SplitLedger on desktop viewport "1280x800" and mobile viewport "390x844"
    Then zero console errors or uncaught exceptions occur
    And mobile viewport has no horizontal overflow (scrollWidth <= innerWidth)
    When I open "Add Expense"
    Then it opens inside a native "<dialog>" modal with a visible close button and Esc dismissal
    And form validation errors appear only after user interaction (not on initial modal open)
