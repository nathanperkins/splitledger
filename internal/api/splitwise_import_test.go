package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func postSplitwiseMultipartTest(t *testing.T, serverURL, path string, cookie *http.Cookie, filename string, fileBytes []byte, fields map[string]string) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(fileBytes); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, serverURL+path, &body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do multipart request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, respBody
}

func doSplitwiseJSONTest(t *testing.T, serverURL, method, path string, payload any, cookie *http.Cookie) (int, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, serverURL+path, bodyReader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, respBody
}

func syntheticAPISplitwiseJSON() []byte {
	return []byte(`{
		"user": { "id": 10, "first_name": "Alex", "last_name": "Rivera", "email": "alex@example.com" },
		"groups": [
			{
				"id": 99,
				"name": "Household",
				"members": [
					{ "id": 10, "first_name": "Alex", "last_name": "Rivera", "email": "alex@example.com" },
					{ "id": 20, "first_name": "Sam", "last_name": "Lee", "email": "sam@example.com" },
					{ "id": 30, "first_name": "Jordan", "last_name": "Kim", "email": "jordan.real@thirdparty.example" }
				]
			}
		],
		"expenses": [
			{
				"id": 101,
				"group_id": 99,
				"description": "Pre-cutoff Groceries",
				"payment": false,
				"cost": "60.00",
				"currency_code": "USD",
				"date": "2026-11-10T12:00:00Z",
				"category": { "id": 1, "name": "Groceries" },
				"users": [
					{ "user_id": 10, "paid_share": "60.00", "owed_share": "30.00" },
					{ "user_id": 20, "paid_share": "0.00", "owed_share": "30.00" }
				],
				"repayments": [
					{ "from": 20, "to": 10, "amount": "30.00" }
				]
			},
			{
				"id": 102,
				"group_id": 99,
				"description": "Shared Dinner",
				"details": "Split three ways with tip",
				"payment": false,
				"cost": "90.00",
				"currency_code": "USD",
				"date": "2026-12-05T19:00:00Z",
				"category": { "id": 2, "name": "Dining out" },
				"users": [
					{ "user_id": 10, "paid_share": "90.00", "owed_share": "30.00" },
					{ "user_id": 20, "paid_share": "0.00", "owed_share": "30.00" },
					{ "user_id": 30, "paid_share": "0.00", "owed_share": "30.00" }
				],
				"repayments": [
					{ "from": 20, "to": 10, "amount": "30.00" },
					{ "from": 30, "to": 10, "amount": "30.00" }
				]
			},
			{
				"id": 103,
				"group_id": 99,
				"description": "Payment",
				"details": "Venmo settle for dinner",
				"payment": true,
				"cost": "60.00",
				"currency_code": "USD",
				"date": "2026-12-06T09:00:00Z",
				"transaction_method": "venmo",
				"transaction_id": "VTX-103",
				"users": [
					{ "user_id": 20, "paid_share": "60.00", "owed_share": "0.00" },
					{ "user_id": 10, "paid_share": "0.00", "owed_share": "60.00" }
				],
				"repayments": [
					{ "from": 10, "to": 20, "amount": "60.00" }
				]
			}
		]
	}`)
}

func TestSplitwiseImport_InspectParseStubAuthCleanupAndCommit(t *testing.T) {
	env := newImportTestEnv(t, true)
	alexCookie := env.cookie(t, env.alex.ID)
	samCookie := env.cookie(t, env.sam.ID)
	group := env.group

	// 1. Inspect returns suggested_member_map, latest_settlement_date, and empty history flag.
	inspectCode, inspectBody := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/inspect", alexCookie, "export.json", syntheticAPISplitwiseJSON(), nil)
	if inspectCode != http.StatusOK {
		t.Fatalf("inspect failed (%d): %s", inspectCode, string(inspectBody))
	}
	var inspected api.SplitwiseInspectResponse
	if err := json.Unmarshal(inspectBody, &inspected); err != nil {
		t.Fatalf("decode inspect: %v", err)
	}
	if inspected.TargetGroupHasHistory {
		t.Fatal("expected fresh group to have target_group_has_history=false")
	}
	if inspected.SuggestedMemberMap["10"] != env.alex.ID || inspected.SuggestedMemberMap["20"] != env.sam.ID {
		t.Fatalf("unexpected suggested_member_map: %+v", inspected.SuggestedMemberMap)
	}
	if len(inspected.Groups) != 1 || inspected.Groups[0].LatestSettlementDate != "2026-12-06" {
		t.Fatalf("unexpected inspect groups: %+v", inspected.Groups)
	}

	// 2. Parse with create_stub for Jordan (30) and date_from=2026-12-01 (opening balance carry-forward).
	mappings := map[string]any{
		"10": map[string]any{"action": "map", "user_id": env.alex.ID},
		"20": map[string]any{"action": "map", "user_id": env.sam.ID},
		"30": map[string]any{"action": "create_stub", "name": "Jordan Placeholder"},
	}
	mapJSON, _ := json.Marshal(mappings)
	parseCode, parseBody := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/parse", alexCookie, "export.json", syntheticAPISplitwiseJSON(), map[string]string{
		"splitwise_group_id":      "99",
		"member_mappings_json":    string(mapJSON),
		"date_from":               "2026-12-01",
		"include_settlements":     "true",
		"include_opening_balance": "true",
	})
	if parseCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", parseCode, string(parseBody))
	}
	var parsed api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBody, &parsed); err != nil {
		t.Fatalf("decode parse: %v", err)
	}
	if len(parsed.BalancePreview.CreatedStubUserIDs) != 1 {
		t.Fatalf("expected 1 created stub user, got %+v", parsed.BalancePreview.CreatedStubUserIDs)
	}
	stubID := parsed.BalancePreview.CreatedStubUserIDs[0]

	// Verify stub user security: synthetic non-routable email, is_stub=1, NOT in group_members yet!
	stubUser, err := env.q.GetUserByID(context.Background(), stubID)
	if err != nil {
		t.Fatalf("load stub user: %v", err)
	}
	if stubUser.IsStub != 1 || stubUser.GoogleSub.Valid {
		t.Fatalf("unexpected stub flags: %+v", stubUser)
	}
	if stubUser.Email != "stub+"+stubID+"@stub.splitledger.local" {
		t.Fatalf("stub email must be synthetic non-routable, got %q", stubUser.Email)
	}
	inGroup, err := env.q.IsGroupMember(context.Background(), sqlc.IsGroupMemberParams{GroupID: group.ID, UserID: stubID})
	if err != nil || inGroup {
		t.Fatalf("stub user must NOT be added to group_members before commit (inGroup=%v err=%v)", inGroup, err)
	}

	// Hard auth blocks: dev-switch 403, excluded from dev-users, signed cookie rejected 401.
	swCode, swBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/auth/dev-switch", map[string]any{"user_id": stubID}, nil)
	if swCode != http.StatusForbidden {
		t.Fatalf("expected 403 dev-switch for stub user, got %d: %s", swCode, string(swBody))
	}
	devUsersCode, devUsersBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/auth/dev-users", nil, nil)
	if devUsersCode != http.StatusOK {
		t.Fatalf("list dev users failed (%d): %s", devUsersCode, string(devUsersBody))
	}
	var devUsersResp struct {
		Users []api.UserDTO `json:"users"`
	}
	if err := json.Unmarshal(devUsersBody, &devUsersResp); err != nil {
		t.Fatalf("decode dev users: %v", err)
	}
	for _, u := range devUsersResp.Users {
		if u.ID == stubID || u.IsStub {
			t.Fatalf("stub user leaked in dev-users: %+v", u)
		}
	}
	stubToken, err := env.sessions.Sign(stubID)
	if err != nil {
		t.Fatalf("sign stub cookie: %v", err)
	}
	meCode, meBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/auth/me", nil, env.sessions.BuildCookie(stubToken))
	if meCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 /api/auth/me for forged stub session, got %d: %s", meCode, string(meBody))
	}

	// 3. Discarding a draft cleans up orphan stub user!
	discardCode, discardBody := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/parse", alexCookie, "export2.json", syntheticAPISplitwiseJSON(), map[string]string{
		"splitwise_group_id":      "99",
		"member_mappings_json":    string(mapJSON),
		"date_from":               "2026-12-01",
		"include_settlements":     "true",
		"include_opening_balance": "true",
	})
	if discardCode != http.StatusCreated {
		t.Fatalf("second parse failed (%d): %s", discardCode, string(discardBody))
	}
	var parsed2 api.SplitwiseParseResponse
	if err := json.Unmarshal(discardBody, &parsed2); err != nil {
		t.Fatalf("decode second parse: %v", err)
	}
	stub2ID := parsed2.BalancePreview.CreatedStubUserIDs[0]
	delCode, delBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodDelete, "/api/import-drafts/"+parsed2.Draft.ID, nil, alexCookie)
	if delCode != http.StatusOK {
		t.Fatalf("delete draft failed (%d): %s", delCode, string(delBody))
	}
	if _, err := env.q.GetUserByID(context.Background(), stub2ID); err == nil {
		t.Fatalf("expected orphan stub user %s to be deleted on draft discard", stub2ID)
	}

	// 4. Commit first draft: enrolls stub, commits opening balance + dinner + inverted settlement chronologically,
	//    persists note as comment on dinner, and stamps checkpoint for Sam (who hits $0.00)!
	commitCode, commitBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/import-drafts/"+parsed.Draft.ID+"/commit", nil, alexCookie)
	if commitCode != http.StatusOK {
		t.Fatalf("commit failed (%d): %s", commitCode, string(commitBody))
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(commitBody, &commitResp); err != nil {
		t.Fatalf("decode commit: %v", err)
	}
	if len(commitResp.CommittedExpenses) != 2 || len(commitResp.CommittedSettlements) != 1 {
		t.Fatalf("expected 2 expenses + 1 settlement committed, got %d / %d", len(commitResp.CommittedExpenses), len(commitResp.CommittedSettlements))
	}
	st := commitResp.CommittedSettlements[0]
	if st.FromUserID != env.sam.ID || st.ToUserID != env.alex.ID || st.AmountMinor != 6000 || st.Method != "venmo" {
		t.Fatalf("unexpected committed settlement direction/method: %+v", st)
	}

	// Verify stub user IS now enrolled in group_members with is_stub=true on GroupMemberDTO.
	groupCode, groupBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+group.ID, nil, alexCookie)
	if groupCode != http.StatusOK {
		t.Fatalf("get group failed (%d): %s", groupCode, string(groupBody))
	}
	var groupDetail api.GroupDetailDTO
	if err := json.Unmarshal(groupBody, &groupDetail); err != nil {
		t.Fatalf("decode group detail: %v", err)
	}
	foundStubMember := false
	for _, m := range groupDetail.Members {
		if m.ID == stubID && m.IsStub {
			foundStubMember = true
		}
	}
	if !foundStubMember {
		t.Fatalf("expected stub user %s in group members with is_stub=true, got %+v", stubID, groupDetail.Members)
	}

	// Verify dinner comment note was persisted.
	var foundNote bool
	for _, exp := range commitResp.CommittedExpenses {
		if exp.Description == "Shared Dinner" {
			for _, c := range exp.Comments {
				if c.Body == "Split three ways with tip" {
					foundNote = true
				}
			}
		}
	}
	if !foundNote {
		t.Fatal("expected Splitwise details note to be persisted as initial comment on Shared Dinner")
	}

	// Verify Sam hit $0.00 and received a checkpoint!
	samLedgerCode, samLedgerBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+group.ID+"/ledger?include_settled=true", nil, samCookie)
	if samLedgerCode != http.StatusOK {
		t.Fatalf("sam ledger failed (%d): %s", samLedgerCode, string(samLedgerBody))
	}
	var samLedger api.LedgerResponse
	if err := json.Unmarshal(samLedgerBody, &samLedger); err != nil {
		t.Fatalf("decode sam ledger: %v", err)
	}
	if samLedger.YourBalanceMinor != 0 || len(samLedger.Checkpoints) != 1 {
		t.Fatalf("expected Sam balance=0 and 1 checkpoint after chronological settlement, got bal=%d cps=%d",
			samLedger.YourBalanceMinor, len(samLedger.Checkpoints))
	}

	// 5. Re-parsing the same export flags the existing settlement as duplicate & unchecked by default,
	//    and inspect now reports target_group_has_history=true!
	inspect2Code, inspect2Body := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/inspect", alexCookie, "export.json", syntheticAPISplitwiseJSON(), nil)
	if inspect2Code != http.StatusOK {
		t.Fatalf("second inspect failed (%d): %s", inspect2Code, string(inspect2Body))
	}
	var inspected2 api.SplitwiseInspectResponse
	if err := json.Unmarshal(inspect2Body, &inspected2); err != nil {
		t.Fatalf("decode second inspect: %v", err)
	}
	if !inspected2.TargetGroupHasHistory || inspected2.CheckpointCount != 1 {
		t.Fatalf("expected target_group_has_history=true and checkpoint_count=1, got %+v", inspected2)
	}
	mapWithExistingStub := map[string]any{
		"10": map[string]any{"action": "map", "user_id": env.alex.ID},
		"20": map[string]any{"action": "map", "user_id": env.sam.ID},
		"30": map[string]any{"action": "map", "user_id": stubID},
	}
	map2JSON, _ := json.Marshal(mapWithExistingStub)
	parse3Code, parse3Body := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/parse", alexCookie, "export.json", syntheticAPISplitwiseJSON(), map[string]string{
		"splitwise_group_id":      "99",
		"member_mappings_json":    string(map2JSON),
		"date_from":               "2026-12-01",
		"include_settlements":     "true",
		"include_opening_balance": "true",
	})
	if parse3Code != http.StatusCreated {
		t.Fatalf("re-parse failed (%d): %s", parse3Code, string(parse3Body))
	}
	var parsed3 api.SplitwiseParseResponse
	if err := json.Unmarshal(parse3Body, &parsed3); err != nil {
		t.Fatalf("decode re-parse: %v", err)
	}
	foundDupSettlement := false
	for _, r := range parsed3.Draft.Rows {
		if r.IsSettlement {
			if r.DuplicateReason != "existing_settlement" || r.Selected {
				t.Fatalf("expected duplicate settlement flagged and unchecked, got %+v", r)
			}
			foundDupSettlement = true
		}
	}
	if !foundDupSettlement {
		t.Fatal("expected settlement row in re-parsed draft")
	}
}

func TestSplitwiseImport_ReviewHardeningFixes(t *testing.T) {
	env := newImportTestEnv(t, false)
	alexCookie := env.cookie(t, env.alex.ID)
	group := env.group

	// Build a Splitwise JSON where:
	// - Jordan (30) appears ONLY in a pre-cutoff expense (so when IncludeOpeningBalance=false,
	//   Jordan is NOT materialized as a stub and must NOT leak as __sw_stub_:30 in balance_preview!)
	// - Morgan (40) appears in a post-cutoff expense with a >120-rune multi-byte UTF-8 + control-char name.
	fixture := []byte(`{
		"user": { "id": 10, "first_name": "Alex", "email": "alex@example.com" },
		"groups": [{
			"id": 42,
			"name": "Hardening",
			"members": [
				{ "id": 10, "first_name": "Alex", "email": "alex@example.com" },
				{ "id": 20, "first_name": "Sam", "email": "sam@example.com" },
				{ "id": 30, "first_name": "PreOnly" },
				{ "id": 40, "first_name": "Morgan" }
			]
		}],
		"expenses": [
			{
				"id": 201,
				"group_id": 42,
				"description": "Pre-cutoff stub expense",
				"payment": false,
				"cost": "20.00",
				"currency_code": "USD",
				"date": "2026-11-01T12:00:00Z",
				"users": [
					{ "user_id": 10, "paid_share": "20.00", "owed_share": "10.00" },
					{ "user_id": 30, "paid_share": "0.00", "owed_share": "10.00" }
				],
				"repayments": [{ "from": 30, "to": 10, "amount": "10.00" }]
			},
			{
				"id": 202,
				"group_id": 42,
				"description": "Post-cutoff dinner",
				"payment": false,
				"cost": "50.00",
				"currency_code": "USD",
				"date": "2026-12-10T18:00:00Z",
				"users": [
					{ "user_id": 10, "paid_share": "50.00", "owed_share": "25.00" },
					{ "user_id": 40, "paid_share": "0.00", "owed_share": "25.00" }
				],
				"repayments": [{ "from": 40, "to": 10, "amount": "25.00" }]
			}
		]
	}`)

	// 130 multi-byte runes ("é" is 2 bytes in UTF-8) plus ASCII control chars \x00, \n, \x7f.
	var longName []rune
	for i := 0; i < 130; i++ {
		if i == 5 {
			longName = append(longName, '\x00', '\n', '\x7f')
		}
		longName = append(longName, 'é')
	}
	mapJSON, _ := json.Marshal(map[string]any{
		"10": map[string]any{"action": "map", "user_id": env.alex.ID},
		"20": map[string]any{"action": "map", "user_id": env.sam.ID},
		"30": map[string]any{"action": "create_stub", "name": "PreOnly"},
		"40": map[string]any{"action": "create_stub", "name": string(longName)},
	})

	parseCode, parseBody := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/parse", alexCookie, "hardening.json", fixture, map[string]string{
		"splitwise_group_id":      "42",
		"member_mappings_json":    string(mapJSON),
		"date_from":               "2026-12-01",
		"include_settlements":     "true",
		"include_opening_balance": "false",
	})
	if parseCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", parseCode, string(parseBody))
	}
	var parsed api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBody, &parsed); err != nil {
		t.Fatalf("decode parse: %v", err)
	}

	// 1. Assert NO __sw_stub_ sentinel leaks into pre_cutoff_balances or expected_post_import_balances.
	for k := range parsed.BalancePreview.PreCutoffBalances {
		if len(k) >= 10 && k[:10] == "__sw_stub_" {
			t.Fatalf("leaked stub sentinel in pre_cutoff_balances: %q", k)
		}
	}
	for k := range parsed.BalancePreview.ExpectedPostImportBalances {
		if len(k) >= 10 && k[:10] == "__sw_stub_" {
			t.Fatalf("leaked stub sentinel in expected_post_import_balances: %q", k)
		}
	}

	// 2. Assert UTF-8 rune-safe truncation (<=120 runes, valid UTF-8, no control chars).
	if len(parsed.BalancePreview.CreatedStubUserIDs) != 1 {
		t.Fatalf("expected only Morgan stub created (PreOnly unreferenced), got %v", parsed.BalancePreview.CreatedStubUserIDs)
	}
	stubID := parsed.BalancePreview.CreatedStubUserIDs[0]
	stubUser, err := env.q.GetUserByID(context.Background(), stubID)
	if err != nil {
		t.Fatalf("get stub user: %v", err)
	}
	if len([]rune(stubUser.Name)) != 120 {
		t.Fatalf("expected stub name truncated to 120 runes, got %d runes (%q)", len([]rune(stubUser.Name)), stubUser.Name)
	}
	for _, r := range stubUser.Name {
		if r < 0x20 || r == 0x7f || r != 'é' {
			t.Fatalf("unexpected rune %q in sanitized stub name", r)
		}
	}

	// 3. Reject adding stub user directly via handleCreateGroup (ID & email) and handleAddGroupMember.
	c1, b1 := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Bad Group ID",
		"member_ids": []string{stubID},
	}, alexCookie)
	if c1 != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 creating group with stub member_id, got %d: %s", c1, string(b1))
	}
	c2, b2 := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups", map[string]any{
		"name":          "Bad Group Email",
		"member_emails": []string{stubUser.Email},
	}, alexCookie)
	if c2 != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 creating group with stub member_email, got %d: %s", c2, string(b2))
	}
	c3, b3 := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+group.ID+"/members", map[string]any{
		"user_id": stubID,
	}, alexCookie)
	if c3 != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 adding stub via /members, got %d: %s", c3, string(b3))
	}

	// 4. Toggling an exact-split expense row referencing stubID to is_settlement=true clears stale split_mode/split_config_json.
	row := parsed.Draft.Rows[0]
	if row.SplitMode != "exact" {
		t.Fatalf("expected initial row split_mode=exact, got %q", row.SplitMode)
	}
	pCode, pBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPatch, "/api/import-drafts/"+parsed.Draft.ID+"/rows/"+row.ID, map[string]any{
		"is_settlement":         true,
		"paid_by_user_id":       env.sam.ID,
		"settlement_to_user_id": env.alex.ID,
		"settlement_method":     "venmo",
	}, alexCookie)
	if pCode != http.StatusOK {
		t.Fatalf("toggle row to settlement failed (%d): %s", pCode, string(pBody))
	}
	var updated api.ImportDraftDTO
	if err := json.Unmarshal(pBody, &updated); err != nil {
		t.Fatalf("decode updated draft: %v", err)
	}
	uRow := updated.Rows[0]
	if !uRow.IsSettlement || uRow.SplitMode != "default" {
		t.Fatalf("expected is_settlement=true and split_mode=default, got %+v", uRow)
	}
	if len(uRow.SplitConfig.Participants) != 0 || len(uRow.SplitConfig.ExactMinor) != 0 || len(uRow.SplitConfig.Percents) != 0 || len(uRow.SplitConfig.Shares) != 0 {
		t.Fatalf("expected empty split_config after toggling to settlement, got %+v", uRow.SplitConfig)
	}
}

func TestSplitwiseImport_SourceTimestampReplayAndCheckpoints(t *testing.T) {
	env := newImportTestEnv(t, true)
	ctx := context.Background()
	alexCookie := env.cookie(t, env.alex.ID)
	group := env.group

	// Reproduce Issue #148:
	// - Prior expense leaves Alex (Nathan) owing Sam (Wanlin) $4,992.88.
	// - On 2026-12-23 at 18:00Z, Alex pays Sam $4,992.88 -> stamps checkpoint C1 at $0.00.
	// - On 2026-12-23 at 20:00Z (updated 20:05Z), Starbucks auto reload $25.00 (Sam paid, Alex owes $13.42).
	// - On 2026-12-24 at 10:00Z, Alex pays Sam $13.42 -> stamps checkpoint C2 closing only Starbucks.
	payload := []byte(`{
		"user": { "id": 10, "first_name": "Nathan", "last_name": "P" },
		"groups": [
			{
				"id": 500,
				"name": "Household",
				"members": [
					{ "id": 10, "first_name": "Nathan", "last_name": "P" },
					{ "id": 20, "first_name": "Wanlin", "last_name": "L" }
				]
			}
		],
		"expenses": [
			{
				"id": 1001,
				"group_id": 500,
				"description": "Prior rent and bills",
				"payment": false,
				"cost": "4992.88",
				"currency_code": "USD",
				"date": "2026-12-20T00:00:00Z",
				"created_at": "2026-12-20T12:00:00Z",
				"updated_at": "2026-12-20T12:00:00Z",
				"users": [
					{ "user_id": 20, "paid_share": "4992.88", "owed_share": "0.00" },
					{ "user_id": 10, "paid_share": "0.00", "owed_share": "4992.88" }
				]
			},
			{
				"id": 1002,
				"group_id": 500,
				"description": "Payment",
				"payment": true,
				"cost": "4992.88",
				"currency_code": "USD",
				"date": "2026-12-23T00:00:00Z",
				"created_at": "2026-12-23T18:00:00Z",
				"updated_at": "2026-12-23T18:00:00Z",
				"repayments": [
					{ "from": 20, "to": 10, "amount": "4992.88" }
				]
			},
			{
				"id": 1003,
				"group_id": 500,
				"description": "Starbucks auto reload",
				"payment": false,
				"cost": "25.00",
				"currency_code": "USD",
				"date": "2026-12-23T00:00:00Z",
				"created_at": "2026-12-23T20:00:00Z",
				"updated_at": "2026-12-23T20:05:00Z",
				"users": [
					{ "user_id": 20, "paid_share": "25.00", "owed_share": "11.58" },
					{ "user_id": 10, "paid_share": "0.00", "owed_share": "13.42" }
				]
			},
			{
				"id": 1004,
				"group_id": 500,
				"description": "Payment",
				"payment": true,
				"cost": "13.42",
				"currency_code": "USD",
				"date": "2026-12-24T00:00:00Z",
				"created_at": "2026-12-24T10:00:00Z",
				"updated_at": "2026-12-24T10:00:00Z",
				"repayments": [
					{ "from": 20, "to": 10, "amount": "13.42" }
				]
			}
		]
	}`)

	mappings := map[string]any{
		"10": map[string]any{"action": "map", "user_id": env.alex.ID},
		"20": map[string]any{"action": "map", "user_id": env.sam.ID},
	}
	mapJSON, _ := json.Marshal(mappings)
	parseCode, parseBody := postSplitwiseMultipartTest(t, env.server.URL, "/api/groups/"+group.ID+"/imports/splitwise/parse", alexCookie, "export.json", payload, map[string]string{
		"splitwise_group_id":   "500",
		"member_mappings_json": string(mapJSON),
		"include_settlements":  "true",
	})
	if parseCode != http.StatusCreated {
		t.Fatalf("parse failed (%d): %s", parseCode, string(parseBody))
	}
	var parsed api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBody, &parsed); err != nil {
		t.Fatalf("decode parse: %v", err)
	}

	commitCode, commitBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/import-drafts/"+parsed.Draft.ID+"/commit", nil, alexCookie)
	if commitCode != http.StatusOK {
		t.Fatalf("commit failed (%d): %s", commitCode, string(commitBody))
	}

	ledgerCode, ledgerBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+group.ID+"/ledger?include_settled=true", nil, alexCookie)
	if ledgerCode != http.StatusOK {
		t.Fatalf("get ledger failed (%d): %s", ledgerCode, string(ledgerBody))
	}
	var ldg api.LedgerResponse
	if err := json.Unmarshal(ledgerBody, &ldg); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}

	// Must produce TWO distinct checkpoints (C1 for $4,992.88, C2 for $13.42).
	if len(ldg.Checkpoints) != 2 {
		t.Fatalf("expected 2 checkpoints (C1=$4,992.88, C2=$13.42), got %d: %+v", len(ldg.Checkpoints), ldg.Checkpoints)
	}
	cpBySeq := map[int]api.UserCheckpointDTO{}
	for _, cp := range ldg.Checkpoints {
		cpBySeq[cp.Seq] = cp
	}
	c1, ok1 := cpBySeq[1]
	c2, ok2 := cpBySeq[2]
	if !ok1 || !ok2 {
		t.Fatalf("expected checkpoint seqs 1 and 2, got %+v", ldg.Checkpoints)
	}
	if c1.Settlement == nil || c1.Settlement.AmountMinor != 499288 || c1.Settlement.CreatedAt != "2026-12-23T18:00:00.000000000Z" {
		t.Fatalf("unexpected C1 closing settlement: %+v", c1.Settlement)
	}
	if c2.Settlement == nil || c2.Settlement.AmountMinor != 1342 || c2.Settlement.CreatedAt != "2026-12-24T10:00:00.000000000Z" {
		t.Fatalf("unexpected C2 closing settlement: %+v", c2.Settlement)
	}

	// Starbucks must sit in C2 (NOT C1), and SettledItemDTO.CreatedAt must equal the expense's source created_at.
	var priorItem, starbucksItem *api.SettledItemDTO
	for i := range ldg.SettledItems {
		item := &ldg.SettledItems[i]
		switch item.Description {
		case "Prior rent and bills":
			priorItem = item
		case "Starbucks auto reload":
			starbucksItem = item
		}
	}
	if priorItem == nil || priorItem.CheckpointSeq != 1 || priorItem.CreatedAt != "2026-12-20T12:00:00.000000000Z" {
		t.Fatalf("unexpected prior settled item: %+v", priorItem)
	}
	if starbucksItem == nil || starbucksItem.CheckpointSeq != 2 || starbucksItem.CreatedAt != "2026-12-23T20:00:00.000000000Z" {
		t.Fatalf("unexpected Starbucks settled item: %+v", starbucksItem)
	}

	// Verify DB columns + imported_at metadata on Starbucks expense.
	sbExp, err := env.q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: starbucksItem.ExpenseID, GroupID: group.ID})
	if err != nil {
		t.Fatalf("get Starbucks expense: %v", err)
	}
	if sbExp.CreatedAt != "2026-12-23T20:00:00.000000000Z" || sbExp.UpdatedAt != "2026-12-23T20:05:00.000000000Z" {
		t.Fatalf("unexpected Starbucks DB timestamps: created=%q updated=%q", sbExp.CreatedAt, sbExp.UpdatedAt)
	}
	var sbMeta map[string]string
	if err := json.Unmarshal([]byte(sbExp.MetadataJson), &sbMeta); err != nil {
		t.Fatalf("decode Starbucks metadata: %v", err)
	}
	if sbMeta["imported_at"] == "" {
		t.Fatalf("expected metadata[imported_at] to be set, got %+v", sbMeta)
	}
	if _, hasOld := sbMeta["splitwise_created_at"]; hasOld {
		t.Fatalf("metadata must not contain splitwise_created_at: %+v", sbMeta)
	}
	if sbMeta["imported_at"] == sbExp.CreatedAt {
		t.Fatalf("expected imported_at (%q) to differ from source created_at (%q)", sbMeta["imported_at"], sbExp.CreatedAt)
	}

	// Confirm Starbucks's source created_at sorts strictly above C1's settlement created_at on the same day.
	if !(starbucksItem.CreatedAt > c1.Settlement.CreatedAt) {
		t.Fatalf("expected Starbucks created_at (%q) > C1 settlement created_at (%q)", starbucksItem.CreatedAt, c1.Settlement.CreatedAt)
	}
}

func TestSplitwiseImport_SourceTimestampMetadataCapFXAndCSV(t *testing.T) {
	env := newImportTestEnv(t, true)
	ctx := context.Background()
	alexCookie := env.cookie(t, env.alex.ID)
	now := db.NowRFC3339()

	// 1. 30-key metadata cap: a draft row with source_created_at and 30 non-imported_at keys must fail commit with 422
	// rather than persisting 31 metadata entries.
	draft, err := env.q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
		ID:            db.NewID(),
		OwnerUserID:   env.alex.ID,
		TargetGroupID: env.group.ID,
		Source:        "splitwise",
		ParserMode:    "splitwise_json",
		FilenameHint:  "cap.json",
		WarningsJson:  "[]",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	fullMeta := make(map[string]string, 30)
	for i := 0; i < 30; i++ {
		fullMeta[fmt.Sprintf("k%02d", i)] = "v"
	}
	fullMetaJSON, _ := json.Marshal(fullMeta)
	capRow, err := env.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        0,
		RowDate:         "2026-12-20",
		Description:     "Full metadata row",
		AmountMinor:     1000,
		TagsJson:        "[]",
		MetadataJson:    string(fullMetaJSON),
		PaidByUserID:    env.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_meta_cap",
		Selected:        1,
		SourceCreatedAt: sql.NullString{String: "2026-12-20T10:00:00.000000000Z", Valid: true},
		SourceUpdatedAt: sql.NullString{String: "2026-12-20T10:05:00.000000000Z", Valid: true},
	})
	if err != nil {
		t.Fatalf("create 30-key row: %v", err)
	}

	capCode, capBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", nil, alexCookie)
	if capCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when committing 30-key Splitwise row without room for imported_at, got %d: %s", capCode, string(capBody))
	}

	// Remove 1 row (deselect capRow) and add:
	// - Row 1: foreign-currency Splitwise row (SetExpenseFX must preserve SourceUpdatedAt, not overwrite with now)
	// - Row 2: CSV-like row with NULL SourceCreatedAt (must NOT receive metadata["imported_at"])
	pCode, pBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+capRow.ID, map[string]any{
		"selected": false,
	}, alexCookie)
	if pCode != http.StatusOK {
		t.Fatalf("deselect cap row failed (%d): %s", pCode, string(pBody))
	}

	fxRow, err := env.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        1,
		RowDate:         "2026-12-10",
		Description:     "Tokyo Ramen",
		AmountMinor:     3200,
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    env.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_fx_ts",
		Selected:        1,
		SourceCreatedAt: sql.NullString{String: "2026-12-10T09:00:00.000000000Z", Valid: true},
		SourceUpdatedAt: sql.NullString{String: "2026-12-10T09:15:00.000000000Z", Valid: true},
	})
	if err != nil {
		t.Fatalf("create fx row: %v", err)
	}
	if _, err := env.q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
		Currency:            "USD",
		OriginalAmountMinor: sql.NullInt64{Int64: 5000, Valid: true},
		OriginalCurrency:    sql.NullString{String: "JPY", Valid: true},
		FxRate:              sql.NullString{String: "0.0064", Valid: true},
		FxRateDate:          sql.NullString{String: "2026-12-10", Valid: true},
		FxSource:            "manual",
		ID:                  fxRow.ID,
		DraftID:             draft.ID,
	}); err != nil {
		t.Fatalf("set fx row: %v", err)
	}

	if _, err := env.q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID:              db.NewID(),
		DraftID:         draft.ID,
		RowIndex:        2,
		RowDate:         "2026-12-11",
		Description:     "Plain CSV Coffee",
		AmountMinor:     550,
		TagsJson:        "[]",
		MetadataJson:    "{}",
		PaidByUserID:    env.alex.ID,
		SplitMode:       "default",
		SplitConfigJson: "{}",
		Fingerprint:     "fp_csv_no_ts",
		Selected:        1,
	}); err != nil {
		t.Fatalf("create csv-like row: %v", err)
	}

	cCode, cBody := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/import-drafts/"+draft.ID+"/commit", nil, alexCookie)
	if cCode != http.StatusOK {
		t.Fatalf("commit fx + csv rows failed (%d): %s", cCode, string(cBody))
	}
	var commitResp api.CommitImportDraftResponse
	if err := json.Unmarshal(cBody, &commitResp); err != nil {
		t.Fatalf("decode commit: %v", err)
	}
	if len(commitResp.CommittedExpenses) != 2 {
		t.Fatalf("expected 2 committed expenses, got %d", len(commitResp.CommittedExpenses))
	}

	var fxExpID, csvExpID string
	for _, exp := range commitResp.CommittedExpenses {
		switch exp.Description {
		case "Tokyo Ramen":
			fxExpID = exp.ID
		case "Plain CSV Coffee":
			csvExpID = exp.ID
		}
	}
	fxExp, err := env.q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: fxExpID, GroupID: env.group.ID})
	if err != nil {
		t.Fatalf("load fx expense: %v", err)
	}
	if fxExp.CreatedAt != "2026-12-10T09:00:00.000000000Z" || fxExp.UpdatedAt != "2026-12-10T09:15:00.000000000Z" {
		t.Fatalf("SetExpenseFX clobbered timestamps: created=%q updated=%q", fxExp.CreatedAt, fxExp.UpdatedAt)
	}
	var fxMeta map[string]string
	if err := json.Unmarshal([]byte(fxExp.MetadataJson), &fxMeta); err != nil {
		t.Fatalf("decode fx metadata: %v", err)
	}
	if fxMeta["imported_at"] == "" {
		t.Fatalf("expected imported_at on FX Splitwise expense, got %+v", fxMeta)
	}

	csvExp, err := env.q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: csvExpID, GroupID: env.group.ID})
	if err != nil {
		t.Fatalf("load csv expense: %v", err)
	}
	var csvMeta map[string]string
	if err := json.Unmarshal([]byte(csvExp.MetadataJson), &csvMeta); err != nil {
		t.Fatalf("decode csv metadata: %v", err)
	}
	if _, exists := csvMeta["imported_at"]; exists {
		t.Fatalf("CSV import row without source_created_at must NOT get imported_at: %+v", csvMeta)
	}
}
