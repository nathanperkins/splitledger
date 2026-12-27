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

  @api
  Scenario: Cross-site and mismatched-Origin mutating API requests are rejected with CSRF 403
    Given a group "Household" containing only "Alex" and "Sam"
    When "Alex" sends a mutating request to "/api/groups" with Sec-Fetch-Site "cross-site"
    Then the server responds with HTTP 403 Forbidden
    When "Alex" sends a mutating request to "/api/groups" with mismatched Origin "https://evil.example.com"
    Then the server responds with HTTP 403 Forbidden

  @api
  Scenario: API responses include security and no-store cache headers including HSTS in production
    Given the server runs with "ENV=production"
    When a client calls "GET /api/auth/session"
    Then the response includes security headers "nosniff", "DENY", "no-store", and "Strict-Transport-Security"

  @api
  Scenario: Non-dev ENV values like staging hard-disable DEV_AUTH
    Given the server runs with "ENV=staging" and DEV_AUTH enabled
    When a client calls "POST /api/auth/dev-switch"
    Then the server responds with HTTP 403 Forbidden

  @api
  Scenario: Admin RBAC gates maintenance mode and maintenance blocks non-admin API traffic with 503
    Given a group "Household" containing only "Alex" and "Sam" with admin "alex@example.com"
    When non-admin "Sam" calls "PUT /api/admin/maintenance"
    Then the server responds with HTTP 403 Forbidden
    When admin "Alex" enables maintenance mode
    Then non-admin "Sam" calling "GET /api/groups" receives HTTP 503 Service Unavailable with Retry-After
    And admin "Alex" calling "GET /api/groups" still receives HTTP 200 OK
    And public "GET /api/health" and "GET /api/maintenance" still receive HTTP 200 OK

  @api
  Scenario: Admin data reconciliation reports clean state and enforces cooldown
    Given a group "Household" containing only "Alex" and "Sam" with admin "alex@example.com"
    And "Alex" adds an expense "Clean Groceries" for "$40.00" split equally with "Sam"
    When admin "Alex" triggers "POST /api/admin/reconciliation/run"
    Then reconciliation reports status "ok" with 0 open findings
    When admin "Alex" immediately triggers "POST /api/admin/reconciliation/run" again
    Then the server responds with HTTP 429 Too Many Requests

  @api
  Scenario: Admin data reconciliation detects injected split drift with zero PII
    Given a group "Household" containing only "Alex" and "Sam" with admin "alex@example.com"
    And "Alex" adds an expense "Secret Merchant" for "$40.00" split equally with "Sam"
    When split drift is injected into SQLite for "Secret Merchant"
    And admin "Alex" triggers "POST /api/admin/reconciliation/run"
    Then reconciliation reports status "findings" containing "expense_splits_sum" with no email or payee PII
