@phase6 @mcp @api
Feature: Remote MCP Server & OAuth 2.1 (Gemini Connected Apps)
  As a household SplitLedger member
  I want to securely connect SplitLedger to Gemini via a remote MCP server with OAuth 2.1
  So that I can query balances and manage shared expenses from Gemini chat and tasks without weakening authentication or exposing sensitive data

  Background:
    Given a group "Household" with primary currency "USD" and default split "equal" and members:
      | id        | name | email            | venmo_handle |
      | user-alex | Alex | alex@example.com | @alex-demo   |
      | user-sam  | Sam  | sam@example.com  | @sam-demo    |
    And "MCP_ENABLED" is "true" and "PUBLIC_URL" is "https://ledger.example.com"
    And "ALLOWED_EMAILS" is "alex@example.com,sam@example.com"

  @oauth @security
  Scenario: MCP and OAuth routes fail closed with 404 even when SPA assets are mounted
    Given "MCP_ENABLED" is "false" and the SPA fallback is mounted
    When an unauthenticated client requests "GET /.well-known/oauth-protected-resource"
    Then the response status is 404
    When an unauthenticated client requests "POST /mcp"
    Then the response status is 404

  @oauth @security
  Scenario: Production startup rejects MCP_ENABLED without an HTTPS PUBLIC_URL
    Given "ENV" is "production" and "MCP_ENABLED" is "true" and "PUBLIC_URL" is "http://ledger.example.com"
    When the server validates startup configuration
    Then startup fails with an error requiring an HTTPS PUBLIC_URL

  @oauth
  Scenario: Discovery metadata advertises RFC 9728, RFC 8414, PKCE S256, and DCR
    When an unauthenticated client requests "GET /.well-known/oauth-protected-resource/mcp"
    Then the response status is 200 and JSON contains resource "https://ledger.example.com/mcp" and authorization_servers "https://ledger.example.com"
    When an unauthenticated client requests "GET /.well-known/oauth-protected-resource"
    Then the response status is 200 and JSON contains resource "https://ledger.example.com/mcp" and authorization_servers "https://ledger.example.com"
    When an unauthenticated client requests "GET /.well-known/oauth-protected-resource/other"
    Then the response status is 404
    When an unauthenticated client requests "GET /.well-known/oauth-authorization-server"
    Then the response status is 200 and JSON advertises response_types_supported "code", code_challenge_methods_supported "S256", registration_endpoint "https://ledger.example.com/oauth/register", and scopes "ledger:read,ledger:write"

  @oauth @security
  Scenario: Dynamic Client Registration allows Google redirect URIs and rejects invalid or arbitrary URIs
    When a client posts to "/oauth/register" with redirect_uri "https://oauth-redirect.googleusercontent.com/r/splitledger"
    Then the response status is 201 with an opaque client_id
    When a client posts to "/oauth/register" with redirect_uri "https://antigravity.google/oauth-callback"
    Then the response status is 201 with an opaque client_id
    When a client posts to "/oauth/register" with redirect_uri "https://antigravity.google.com/oauth/callback"
    Then the response status is 201 with an opaque client_id
    When a client posts to "/oauth/register" with redirect_uri "https://antigravity.google/oauth-callback/extra"
    Then the response status is 400 with error "invalid_redirect_uri"
    When a client posts to "/oauth/register" with redirect_uri "https://antigravity.google.com/oauth-callback"
    Then the response status is 400 with error "invalid_redirect_uri"
    When a client posts to "/oauth/register" with redirect_uri "https://evil.example.com/callback"
    Then the response status is 400 with error "invalid_redirect_uri"
    When a client posts to "/oauth/register" with redirect_uri "https://oauth-redirect.googleusercontent.com/r/splitledger?foo=bar"
    Then the response status is 400 with error "invalid_redirect_uri"
    When "ENV" is "production" and a client posts to "/oauth/register" with redirect_uri "http://localhost:6274/oauth/callback"
    Then the response status is 400 with error "invalid_redirect_uri"

  @oauth @security
  Scenario: Invalid authorize requests render a local 400 error page and never redirect
    When a client requests "GET /oauth/authorize" with an unknown client_id and redirect_uri "https://evil.example.com/cb"
    Then the response status is 400 and no Location header is returned
    Given a dynamically registered client with redirect_uri "https://oauth-redirect.googleusercontent.com/r/splitledger"
    When a client requests "GET /oauth/authorize" with an unregistered redirect_uri "https://oauth-redirect.googleusercontent.com/r/other"
    Then the response status is 400 and no Location header is returned
    When a client requests "GET /oauth/authorize" with code_challenge_method "plain"
    Then the response status is 400 and no Location header is returned
    When a client requests "GET /oauth/authorize" with resource "https://other.example.com/mcp"
    Then the response status is 400 and no Location header is returned

  @oauth @security
  Scenario: Unauthenticated MCP requests return 401 with WWW-Authenticate and ignore session cookies
    Given "Alex" holds a valid web "splitledger_session" cookie
    When a request is sent to "POST /mcp" with only the "splitledger_session" cookie and no Bearer token
    Then the response status is 401
    And the "WWW-Authenticate" header includes resource_metadata "https://ledger.example.com/.well-known/oauth-protected-resource"

  @oauth @security
  Scenario: Browser cross-origin POST to /mcp is rejected and maintenance mode returns 503
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When a request is sent to "POST /mcp" with Origin "https://evil.example.com" and the Bearer token
    Then the response status is 403
    When maintenance mode is enabled
    And a request is sent to "POST /mcp" with the Bearer token
    Then the response status is 503

  @oauth @security
  Scenario: Consent CSRF mismatch and unauthenticated login redirect use server-side pending state safely
    Given a dynamically registered client with redirect_uri "https://oauth-redirect.googleusercontent.com/r/splitledger"
    When an unauthenticated browser hits "GET /oauth/authorize" with valid PKCE parameters
    Then SplitLedger stores a server-side pending auth record and redirects to "/api/auth/google/login" without a freeform return_to URL
    And submitting "POST /oauth/authorize/decision" with an invalid or missing CSRF token returns 403

  @oauth @security
  Scenario: Full OAuth 2.1 PKCE authorization code flow handles confidential non-rotating and public rotating refresh tokens and revokes on replay
    Given a dynamically registered confidential client with redirect_uri "https://oauth-redirect.googleusercontent.com/r/splitledger"
    And "Alex" completes Google sign-in and approves scopes "ledger:read ledger:write" on the consent page
    When the client exchanges the authorization code at "/oauth/token" with an invalid PKCE "code_verifier"
    Then "/oauth/token" rejects it with error "invalid_grant"
    When the client exchanges the authorization code at "/oauth/token" with the matching PKCE "code_verifier"
    Then the response returns an access_token expiring in 3600 seconds and a refresh_token
    And only SHA-256 hashes of the authorization code, access_token, and refresh_token are stored in SQLite
    When the client refreshes using the refresh_token
    Then "/oauth/token" returns a new access_token (invalidating the prior access_token) and the exact same refresh_token with an extended 90-day expiry
    When the client replays the original authorization code
    Then "/oauth/token" rejects it with error "invalid_grant" and revokes the previously issued grant
    Given a dynamically registered public client with redirect_uri "https://oauth-redirect.googleusercontent.com/r/splitledger"
    And "Alex" completes Google sign-in and approves scopes "ledger:read ledger:write" on the consent page
    When the public client exchanges its authorization code and refreshes using its refresh_token
    Then the public client receives a new rotated refresh_token and the prior refresh_token is rejected with "invalid_grant"

  @oauth @security
  Scenario: Confidential client auth is enforced on /oauth/token and /oauth/revoke
    Given two dynamically registered confidential clients "client-a" and "client-b"
    And "client-a" holds an active OAuth grant with access_token and refresh_token
    When "client-b" calls "POST /oauth/revoke" with "client-a"'s token
    Then the response status is 200 and "client-a"'s token remains active
    When "client-a" calls "POST /oauth/token" refresh with the wrong client_secret
    Then the response status is 401 with error "invalid_client"

  @oauth @security
  Scenario: Removing a user from ALLOWED_EMAILS immediately blocks existing MCP tokens
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "ALLOWED_EMAILS" is updated to "sam@example.com"
    And "Alex" invokes MCP tool "list_groups"
    Then the response status is 401

  @oauth @security
  Scenario: Read-only consent hides and denies write tools
    Given "Alex" unchecked "ledger:write" on the OAuth consent page and approved only "ledger:read"
    When Gemini calls MCP "tools/list" with Alex's token
    Then read tools like "list_groups" and "get_group_summary" are listed
    And write tools like "add_expenses" and "record_settlement" are omitted
    When Gemini calls MCP tool "add_expenses" with Alex's read-only token
    Then the call fails with an "insufficient_scope" error and no expense is created

  @oauth @security
  Scenario: Revoking an OAuth grant via Connected AI Apps API invalidates tokens immediately
    Given "Alex" holds an active OAuth grant "grant-1" with access_token and refresh_token
    When "Alex" calls "DELETE /api/auth/oauth-apps/grant-1" with a valid web session
    Then calling MCP tool "list_groups" with the revoked access_token returns 401
    And refreshing with the revoked refresh_token at "/oauth/token" fails with "invalid_grant"

  @oauth @security
  Scenario: Non-member cannot access another user's group via MCP
    Given a group "Private Trip" containing only "Sam"
    And "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "get_group_summary" for "Private Trip"
    Then the tool returns a forbidden error

  Scenario: add_expenses uses group default split, converts decimal amounts, and blocks likely duplicates unless forced
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "add_expenses" on "Household" with payee "Trader Joe's", amount "42.50", currency "USD", date "2026-12-20", paid_by "Alex"
    Then an expense is created with amount_minor 4250, split_mode "equal", Alex owed 2125, and Sam owed 2125
    And the tool result includes a deep link "https://ledger.example.com/groups/<groupId>/expenses/<expenseId>"
    When "Alex" calls MCP tool "add_expenses" again with the same payee, amount, currency, and date without "force: true"
    Then no duplicate expense is created and the result reports status "possible_duplicate" with the existing match
    When "Alex" retries with "force: true"
    Then a second expense is created with amount_minor 4250

  Scenario: check_duplicate_expenses supports batch reconciliation signals while preserving Section 7.6 redaction
    Given "Alex" holds a valid Bearer access token with scope "ledger:read"
    When "Alex" calls MCP tool "check_duplicate_expenses" with debit candidates carrying "order_id", foreign currency "JPY", or near-amount tip deltas, and refund candidates with "kind" "refund"
    Then debit matches rank "order_id_match", "exact_fingerprint", "fx_original_match", "similar_expense", "same_amount_date", and "near_amount_same_merchant" with enriched metadata and "recurring_hints"
    And refund candidates return "existing_refund_matches" and "refund_parent_candidates" while rejecting foreign currencies
    And every match or refund whose record or parent is outside the MCP visibility window is redacted strictly to "{ outside_mcp_window: true }" even when "exclude_expense_id" is supplied

  Scenario: add_expenses accepts optional itemized line items, tax, and tip
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "add_expenses" on "Household" with split_mode "itemized", payee "Target", amount "44.00", currency "USD", date "2026-12-21", paid_by "Alex", tax "4.00", tip "0.00", and items:
      | name        | amount | assigned_to |
      | Dish Soap   | 10.00  | Alex, Sam   |
      | Running Hat | 30.00  | Sam         |
    Then an itemized expense is created with amount_minor 4400, Alex owed 550, and Sam owed 3850

  Scenario: Decimal precision mismatch is rejected and Venmo link enforces USD-only guard
    Given a group "Tokyo Trip" with primary currency "JPY" and members "Alex" and "Sam"
    And "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "add_expenses" on "Tokyo Trip" with payee "Ramen", amount "1000.5", currency "JPY", date "2026-12-22", paid_by "Alex"
    Then the tool returns a validation error and no expense is created
    When "Alex" calls MCP tool "get_venmo_settle_link" for "Tokyo Trip"
    Then the tool returns an error explaining Venmo links are USD-only

  Scenario: Excluded sensitive surfaces are never exposed as MCP tools
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When Gemini calls MCP "tools/list" with Alex's token
    Then no tool exposes statement import drafts, receipt image binaries, avatars, push subscriptions, group invites, admin maintenance, or hard deletes

  Scenario: Write tool annotations, idempotent restore_expenses, and audit trail
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When Gemini inspects MCP tool annotations
    Then read tools have readOnlyHint true and write tools "add_expenses", "update_expenses", "delete_expenses", "add_refunds", "update_refunds", "delete_refunds", "record_settlement", "delete_settlement", "confirm_recurring_bill", "skip_recurring_bill", "create_recurring_bills", "update_recurring_bills", "stop_recurring_bills", "link_expenses_to_recurring_bill", "unlink_expenses_from_recurring_bill", "update_group_categories", "add_comments", and "merge_tags" have destructiveHint true
    And idempotent write tools "restore_expenses", "update_group_categories", "update_recurring_bills", "link_expenses_to_recurring_bill", "unlink_expenses_from_recurring_bill", and "merge_tags" have idempotentHint true
    And "restore_expenses" has destructiveHint false and idempotentHint true
    When "Alex" creates an expense via "add_expenses", soft-deletes it via "delete_expenses", restores it twice via "restore_expenses"
    Then both restore calls succeed without error, the expense is active, and the actions appear in the group's activity log attributed to "Alex"

  @security @window
  Scenario: Detailed item reads and writes enforce the 40-day rolling floor after a recent settlement
    Given "MCP_HISTORY_DAYS" is "40"
    And "Household" has a settled expense "Old Rent" dated 60 days ago and a settled expense "Recent Groceries" dated 20 days ago
    And "Alex" settled up 5 days ago
    And "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "search_expenses" on "Household"
    Then "Recent Groceries" is returned with mcp_window metadata including includes_open_cycle true
    And "Old Rent" is omitted
    When "Alex" calls MCP tool "get_expense_detail" for "Old Rent"
    Then the tool returns an "outside_mcp_window" error containing the PWA deep link
    When "Alex" calls MCP tool "update_expenses", "delete_expenses", "restore_expenses", "add_refunds", or "add_comments" for "Old Rent"
    Then each tool returns an "outside_mcp_window" error and modifies nothing

  @window
  Scenario: Long open cycle extends MCP visibility back to the caller's latest settlement line
    Given "MCP_HISTORY_DAYS" is "40"
    And "Alex" settled up 80 days ago
    And "Household" has an open-cycle expense "Flight" dated 70 days ago and a pre-settlement expense "Old Dinner" dated 90 days ago
    And "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "search_expenses" on "Household"
    Then "Flight" is returned
    And "Old Dinner" is omitted
    And "get_group_summary" returns exact net balances summing to zero

  @window
  Scenario: Group with no settlement line yet treats the beginning of the group as the open-cycle start
    Given "MCP_HISTORY_DAYS" is "40"
    And a new group "Legacy Import" with members "Alex" and "Sam" and no settlement checkpoints
    And "Legacy Import" has an unsettled expense "Sofa" dated 120 days ago
    And "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "search_expenses" on "Legacy Import"
    Then "Sofa" is returned (paginated within per-call limits)

  @window
  Scenario: get_monthly_spending returns unrestricted aggregated trends without exposing old line items
    Given "MCP_HISTORY_DAYS" is "40"
    And "Household" has a settled expense "Old Sushi" dated 180 days ago tagged "dining"
    And "Alex" settled up 5 days ago
    And "Alex" holds a valid Bearer access token with scope "ledger:read"
    When "Alex" calls MCP tool "get_monthly_spending" for the month containing "Old Sushi"
    Then the aggregated spending totals include "dining" for that month with no line-item descriptions, payees, or notes
    And calling MCP tool "search_expenses" for that same month omits "Old Sushi"

  Scenario: Proportional allocation_mode and negative proportional discounts work via add_expenses and update_expenses
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "add_expenses" with proportional shipping "5.00" and negative coupon "-15.00" on "Winter Gear"
    Then the MCP itemized expense total is 9500 with Alex owed 5700 and Sam owed 3800
    When "Alex" calls MCP tool "update_expenses" preserving item IDs without specifying allocation_mode
    Then the proportional and negative items preserve allocation_mode "proportional"
    When "Alex" calls MCP tool "add_expenses" with a proportional item carrying assigned_to or a negative item carrying category
    Then the tool returns a validation error

  Scenario: MCP personal split mode allows unassigned items, tax, and tip and rejects splits or assigned items
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "add_expenses" with split_mode "personal", amount "35.00", tax "2.00", and unassigned items
    Then an expense is created with split_mode "personal" and 100% owed by "Alex"
    When "Alex" calls MCP tool "add_expenses" with split_mode "personal" and an assigned item
    Then the tool returns a validation error

  Scenario: Collection field update semantics and update_group_categories required category_icons
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    And "Alex" creates an MCP expense "Coffee Shop" with tags "coffee,morning" and metadata "order_id"="123"
    When "Alex" calls MCP tool "update_expenses" with tags_add "cafe", tags_remove "morning", metadata_set "store"="Hayes", and metadata_remove "order_id"
    Then "Coffee Shop" has tags "coffee,cafe" and metadata "store"="Hayes"
    When "Alex" calls MCP tool "update_expenses" combining tags and tags_add
    Then the tool returns a validation error
    When "Alex" calls MCP tool "update_group_categories" adding "Garden" without category_icons
    Then the tool returns a validation error
    When "Alex" calls MCP tool "update_group_categories" adding "Garden" with category_icons "🌱"
    Then "Household" categories include "Garden" with icon "🌱"

  Scenario: Recurring batch creation atomically links existing in-window expenses
    Given "Alex" holds a valid Bearer access token with scope "ledger:read ledger:write"
    And "Alex" creates an MCP expense "Streaming Sub" with tags "entertainment" and metadata "plan"="family"
    When "Alex" calls MCP tool "create_recurring_bills" linking "Streaming Sub"
    Then the new recurring bill reports 1 linked instance for "Streaming Sub"

  Scenario: MCP writes stamp AI agent provenance that survives grant revocation
    Given "Alex" holds an active MCP client named "Gemini Helper" with scope "ledger:read ledger:write"
    When "Alex" calls MCP tool "add_expenses" via "Gemini Helper" for "Agent Coffee"
    And "Alex" revokes the "Gemini Helper" OAuth grant
    Then the group activity log filtered by source "mcp" still shows "Agent Coffee" with oauth_client_name "Gemini Helper"

  Scenario: Inline UI card resources and MCP_ICON_URL discovery metadata are exposed
    Given "MCP_ICON_URL" is "https://cdn.example.com/splitledger-icon.png"
    And "Alex" holds a valid Bearer access token with scope "ledger:read"
    When an unauthenticated client fetches OAuth discovery metadata
    Then both well-known endpoints advertise logo_uri "https://cdn.example.com/splitledger-icon.png"
    When Gemini calls MCP "resources/list" and reads a card resource
    Then all 6 ui:// card resources are listed and readable as "text/html;profile=mcp-app"

  Scenario: Read-only preview_mutations validates add, update, and refund batches without mutating state
    Given "Alex" holds a valid Bearer access token with scope "ledger:read"
    When "Alex" calls MCP tool "preview_mutations" with add_expenses, update_expenses, and add_refunds entries
    Then "preview_mutations" returns dry_run true with per-item statuses, computed splits, diffs, and refund caps
    And out-of-window update or refund targets return "outside_mcp_window" without leaking expense fields
    And duplicate warnings on add_expenses redact out-of-window matches to outside_mcp_window true
    And no rows are written to expenses, expense_splits, expense_items, refunds, activity_logs, or fx_rates

