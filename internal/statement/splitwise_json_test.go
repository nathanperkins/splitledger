package statement

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func syntheticSplitwiseFixture() []byte {
	raw := `{
		"user": { "id": 100, "first_name": "Alex", "last_name": "Rivera", "email": "alex@example.com" },
		"groups": [
			{
				"id": 10,
				"name": "Household",
				"members": [
					{ "id": 100, "first_name": "Alex", "last_name": "Rivera", "email": "alex@example.com" },
					{ "id": 200, "first_name": "Sam", "last_name": "Lee", "email": "sam@example.com" }
				]
			},
			{
				"id": 20,
				"name": "Ski Trip",
				"members": [
					{ "id": 100, "first_name": "Alex", "last_name": "Rivera", "email": "alex@example.com" },
					{ "id": 200, "first_name": "Sam", "last_name": "Lee", "email": "sam@example.com" },
					{ "id": 300, "first_name": "Jordan", "last_name": "Kim", "email": "jordan@example.com" }
				]
			}
		],
		"friends": [
			{ "id": 400, "first_name": "Casey", "last_name": "Patel", "email": "casey@example.com" },
			{ "id": 500, "first_name": "Devon", "last_name": "Wu", "email": "devon@example.com" }
		],
		"expenses": [
			{
				"id": 1,
				"group_id": 10,
				"description": "Trader Joes",
				"details": "Weekly groceries",
				"payment": false,
				"cost": "100.01",
				"currency_code": "USD",
				"date": "2026-11-01T12:00:00Z",
				"deleted_at": null,
				"repeats": true,
				"category": { "id": 12, "name": "Groceries" },
				"users": [
					{ "user_id": 100, "paid_share": "100.01", "owed_share": "50.01", "net_balance": "50.00" },
					{ "user_id": 200, "paid_share": "0.00", "owed_share": "50.00", "net_balance": "-50.00" }
				],
				"repayments": [
					{ "from": 200, "to": 100, "amount": "50.00" }
				]
			},
			{
				"id": 2,
				"group_id": 10,
				"description": "Payment",
				"details": "Settling November",
				"payment": true,
				"cost": "30.00",
				"currency_code": "USD",
				"date": "2026-11-15T18:00:00Z",
				"deleted_at": null,
				"transaction_method": "venmo",
				"transaction_id": "TX-991",
				"users": [
					{ "user_id": 200, "paid_share": "30.00", "owed_share": "0.00", "net_balance": "30.00" },
					{ "user_id": 100, "paid_share": "0.00", "owed_share": "30.00", "net_balance": "-30.00" }
				],
				"repayments": [
					{ "from": 100, "to": 200, "amount": "30.00" }
				]
			},
			{
				"id": 3,
				"group_id": 10,
				"description": "Deleted Item",
				"payment": false,
				"cost": "15.00",
				"currency_code": "USD",
				"date": "2026-12-01T10:00:00Z",
				"deleted_at": "2026-12-02T10:00:00Z",
				"users": [
					{ "user_id": 100, "paid_share": "15.00", "owed_share": "7.50" },
					{ "user_id": 200, "paid_share": "0.00", "owed_share": "7.50" }
				],
				"repayments": [
					{ "from": 200, "to": 100, "amount": "7.50" }
				]
			},
			{
				"id": 4,
				"group_id": 10,
				"description": "Paris Cafe",
				"payment": false,
				"cost": "22.00",
				"currency_code": "EUR",
				"date": "2026-12-02T10:00:00Z",
				"deleted_at": null,
				"users": [
					{ "user_id": 100, "paid_share": "22.00", "owed_share": "11.00" },
					{ "user_id": 200, "paid_share": "0.00", "owed_share": "11.00" }
				],
				"repayments": [
					{ "from": 200, "to": 100, "amount": "11.00" }
				]
			},
			{
				"id": 5,
				"group_id": 10,
				"description": "Internet Bill",
				"details": "Fiber monthly",
				"payment": false,
				"cost": "80.00",
				"currency_code": "USD",
				"date": "2026-12-05T10:00:00Z",
				"deleted_at": null,
				"category": { "id": 8, "name": "TV/Phone/Internet" },
				"users": [
					{ "user_id": 200, "paid_share": "80.00", "owed_share": "40.00" },
					{ "user_id": 100, "paid_share": "0.00", "owed_share": "40.00" }
				],
				"repayments": [
					{ "from": 100, "to": 200, "amount": "40.00" }
				]
			},
			{
				"id": 6,
				"group_id": 10,
				"description": "Group Dinner Multi-Payer",
				"payment": false,
				"cost": "100.00",
				"currency_code": "USD",
				"date": "2026-12-06T10:00:00Z",
				"deleted_at": null,
				"users": [
					{ "user_id": 100, "paid_share": "60.00", "owed_share": "50.00" },
					{ "user_id": 200, "paid_share": "40.00", "owed_share": "50.00" }
				],
				"repayments": []
			},
			{
				"id": 7,
				"group_id": 10,
				"description": "Offline Bank Settle",
				"payment": true,
				"cost": "20.00",
				"currency_code": "USD",
				"date": "2026-12-10T10:00:00Z",
				"deleted_at": null,
				"transaction_method": "offline",
				"users": [
					{ "user_id": 200, "paid_share": "20.00", "owed_share": "0.00" },
					{ "user_id": 100, "paid_share": "0.00", "owed_share": "20.00" }
				],
				"repayments": [
					{ "from": 100, "to": 200, "amount": "20.00" }
				]
			},
			{
				"id": 8,
				"group_id": 20,
				"description": "Cabin Booking",
				"payment": false,
				"cost": "300.00",
				"currency_code": "USD",
				"date": "2026-12-01T10:00:00Z",
				"deleted_at": null,
				"category": { "id": 31, "name": "Hotel" },
				"users": [
					{ "user_id": 100, "paid_share": "300.00", "owed_share": "100.00" },
					{ "user_id": 200, "paid_share": "0.00", "owed_share": "100.00" },
					{ "user_id": 300, "paid_share": "0.00", "owed_share": "100.00" }
				],
				"repayments": [
					{ "from": 200, "to": 100, "amount": "100.00" },
					{ "from": 300, "to": 100, "amount": "100.00" }
				]
			},
			{
				"id": 9,
				"group_id": 20,
				"description": "Lift Passes",
				"payment": false,
				"cost": "150.00",
				"currency_code": "USD",
				"date": "2026-12-02T10:00:00Z",
				"deleted_at": null,
				"users": [
					{ "user_id": 100, "paid_share": "150.00", "owed_share": "75.00" },
					{ "user_id": 200, "paid_share": "0.00", "owed_share": "75.00" }
				],
				"repayments": [
					{ "from": 200, "to": 100, "amount": "75.00" }
				]
			},
			{
				"id": 10,
				"group_id": 0,
				"description": "Concert Tickets",
				"payment": false,
				"cost": "120.00",
				"currency_code": "USD",
				"date": "2026-12-03T10:00:00Z",
				"deleted_at": null,
				"users": [
					{ "user_id": 100, "paid_share": "120.00", "owed_share": "60.00" },
					{ "user_id": 400, "paid_share": "0.00", "owed_share": "60.00" }
				],
				"repayments": [
					{ "from": 400, "to": 100, "amount": "60.00" }
				]
			},
			{
				"id": 11,
				"group_id": null,
				"description": "Brunch with Devon",
				"payment": false,
				"cost": "60.00",
				"currency_code": "USD",
				"date": "2026-12-04T10:00:00Z",
				"deleted_at": null,
				"users": [
					{ "user_id": 500, "paid_share": "60.00", "owed_share": "30.00" },
					{ "user_id": 100, "paid_share": "0.00", "owed_share": "30.00" }
				],
				"repayments": [
					{ "from": 100, "to": 500, "amount": "30.00" }
				]
			}
		]
	}`
	return []byte(raw)
}

func TestInspectSplitwiseJSON(t *testing.T) {
	res, err := InspectSplitwiseJSON(syntheticSplitwiseFixture())
	if err != nil {
		t.Fatalf("InspectSplitwiseJSON: %v", err)
	}
	if res.CurrentUser == nil || res.CurrentUser.SplitwiseUserID != 100 {
		t.Fatalf("unexpected current_user: %+v", res.CurrentUser)
	}
	if len(res.Groups) != 3 {
		t.Fatalf("expected 3 groups (Household, Ski Trip, Non-group), got %d: %+v", len(res.Groups), res.Groups)
	}

	var hh, ng *SplitwiseGroupSummary
	for i := range res.Groups {
		switch res.Groups[i].SplitwiseGroupID {
		case 10:
			hh = &res.Groups[i]
		case 0:
			ng = &res.Groups[i]
		}
	}
	if hh == nil {
		t.Fatal("missing Household group 10")
	}
	if hh.ExpenseCount != 3 || hh.SettlementCount != 2 || hh.SkippedDeletedCount != 1 || hh.SkippedNonUSDCount != 1 {
		t.Fatalf("unexpected Household counts: %+v", hh)
	}
	if hh.LatestSettlementDate != "2026-12-10" || hh.MinDate != "2026-11-01" || hh.MaxDate != "2026-12-10" {
		t.Fatalf("unexpected Household dates: %+v", hh)
	}
	if ng == nil || ng.Name != "Non-group expenses" || ng.ExpenseCount != 2 {
		t.Fatalf("unexpected Non-group summary: %+v", ng)
	}
	if len(ng.Friends) != 2 || ng.Friends[0].Name != "Casey Patel" || ng.Friends[1].Name != "Devon Wu" {
		t.Fatalf("unexpected Non-group friends: %+v", ng.Friends)
	}
}

func TestParseSplitwiseJSONFullAndSettlementInversion(t *testing.T) {
	res, err := ParseSplitwiseJSON(syntheticSplitwiseFixture(), SplitwiseParseOptions{
		SplitwiseGroupID:   10,
		IncludeSettlements: true,
		MemberMap: map[int64]string{
			100: "u_alex",
			200: "u_sam",
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}
	if res.Source != SourceSplitwise || res.ParserMode != ModeSplitwiseJSON {
		t.Fatalf("unexpected source/mode: %s / %s", res.Source, res.ParserMode)
	}
	// Rows: id=1 (exp), id=2 (venmo settlement), id=5 (exp), id=7 (offline->bank settlement).
	// Skipped: id=3 (deleted), id=4 (EUR), id=6 (multi-payer).
	if len(res.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Skipped.Deleted != 1 || res.Skipped.NonUSD != 1 || res.Skipped.MultiPayer != 1 {
		t.Fatalf("unexpected skip stats: %+v", res.Skipped)
	}
	// Verify multi-payer warning includes date, description, and amount.
	foundMultiWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "2026-12-06") && strings.Contains(w, "Group Dinner Multi-Payer") && strings.Contains(w, "$100.00") {
			foundMultiWarn = true
		}
	}
	if !foundMultiWarn {
		t.Fatalf("expected explicit multi-payer warning, got %v", res.Warnings)
	}

	// Row 0: Trader Joes (exact split, note, splitwise_id metadata, repeats ignored)
	r0 := res.Rows[0]
	if r0.Date != "2026-11-01" || r0.AmountMinor != 10001 || r0.PaidByUserID != "u_alex" || r0.SplitMode != "exact" {
		t.Fatalf("unexpected r0: %+v", r0)
	}
	if r0.ExactMinor["u_alex"] != 5001 || r0.ExactMinor["u_sam"] != 5000 {
		t.Fatalf("unexpected r0 exact splits: %+v", r0.ExactMinor)
	}
	if r0.Note != "Weekly groceries" || r0.Metadata["splitwise_id"] != "1" || r0.CategoryHint != "Groceries" {
		t.Fatalf("unexpected r0 metadata/note/category: %+v", r0)
	}
	if len(r0.SuggestedTags) != 0 {
		t.Fatalf("expected no duplicate category tags in r0.SuggestedTags, got %v", r0.SuggestedTags)
	}

	// Row 1: Payment id=2 -> Splitwise repayments[{from: 100, to: 200}] inverted to u_sam -> u_alex!
	r1 := res.Rows[1]
	if !r1.IsSettlement || r1.PaidByUserID != "u_sam" || r1.SettlementToUserID != "u_alex" || r1.AmountMinor != 3000 {
		t.Fatalf("expected inverted settlement u_sam -> u_alex $30.00, got %+v", r1)
	}
	if r1.SettlementMethod != "venmo" || r1.Metadata["splitwise_tx_id"] != "TX-991" {
		t.Fatalf("expected venmo method and tx id, got %+v", r1)
	}

	// Row 3: Offline settlement id=7 -> bank
	r3 := res.Rows[3]
	if !r3.IsSettlement || r3.SettlementMethod != "bank" || r3.PaidByUserID != "u_sam" || r3.SettlementToUserID != "u_alex" {
		t.Fatalf("expected offline->bank inverted settlement, got %+v", r3)
	}

	// Verify final net balances:
	// id=1: Alex +5000, Sam -5000
	// id=2: Sam pays Alex 3000 -> Alex +2000, Sam -2000
	// id=5: Sam pays 8000 (4000 each) -> Alex -2000, Sam +2000
	// id=7: Sam pays Alex 2000 -> Alex -4000, Sam +4000
	if res.ExpectedPostImportBalances["u_alex"] != -4000 || res.ExpectedPostImportBalances["u_sam"] != 4000 {
		t.Fatalf("unexpected ExpectedPostImportBalances: %+v", res.ExpectedPostImportBalances)
	}
}

func TestParseSplitwiseJSONOpeningBalanceCarryForward(t *testing.T) {
	res, err := ParseSplitwiseJSON(syntheticSplitwiseFixture(), SplitwiseParseOptions{
		SplitwiseGroupID:      10,
		DateFrom:              "2026-12-01",
		IncludeSettlements:    true,
		IncludeOpeningBalance: true,
		MemberMap: map[int64]string{
			100: "u_alex",
			200: "u_sam",
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON with opening balance: %v", err)
	}
	// Pre-cutoff (before 2026-12-01): id=1 (+5000 Alex / -5000 Sam) + id=2 (Sam pays Alex 3000) => Alex +2000, Sam -2000.
	if res.PreCutoffBalances["u_alex"] != 2000 || res.PreCutoffBalances["u_sam"] != -2000 {
		t.Fatalf("unexpected PreCutoffBalances: %+v", res.PreCutoffBalances)
	}
	if res.OpeningBalanceRowCount != 1 {
		t.Fatalf("expected 1 opening balance row, got %d", res.OpeningBalanceRowCount)
	}
	ob := res.Rows[0]
	if ob.Date != "2026-12-01" || ob.AmountMinor != 2000 || ob.PaidByUserID != "u_alex" || ob.ExactMinor["u_sam"] != 2000 {
		t.Fatalf("unexpected opening balance row: %+v", ob)
	}
	if ob.Metadata["splitwise_opening_balance"] != "true" || ob.Description != "Opening balance carry-forward (Splitwise)" {
		t.Fatalf("unexpected opening balance metadata/desc: %+v", ob)
	}
	// Expected post-import balances must match full-history import to the exact penny!
	if res.ExpectedPostImportBalances["u_alex"] != -4000 || res.ExpectedPostImportBalances["u_sam"] != 4000 {
		t.Fatalf("unexpected ExpectedPostImportBalances: %+v", res.ExpectedPostImportBalances)
	}

	// Without IncludeOpeningBalance, pre-cutoff balance is NOT carried forward.
	noOB, err := ParseSplitwiseJSON(syntheticSplitwiseFixture(), SplitwiseParseOptions{
		SplitwiseGroupID:      10,
		DateFrom:              "2026-12-01",
		IncludeSettlements:    true,
		IncludeOpeningBalance: false,
		MemberMap: map[int64]string{
			100: "u_alex",
			200: "u_sam",
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON without opening balance: %v", err)
	}
	if noOB.OpeningBalanceRowCount != 0 {
		t.Fatalf("expected 0 opening balance rows, got %d", noOB.OpeningBalanceRowCount)
	}
	if noOB.ExpectedPostImportBalances["u_alex"] != -6000 || noOB.ExpectedPostImportBalances["u_sam"] != 6000 {
		t.Fatalf("unexpected post-import balances without OB: %+v", noOB.ExpectedPostImportBalances)
	}
}

func TestParseSplitwiseJSON3PersonExcludedAndUnmapped(t *testing.T) {
	// Exclude Jordan (300) -> skips Cabin Booking (id=8), imports Lift Passes (id=9).
	res, err := ParseSplitwiseJSON(syntheticSplitwiseFixture(), SplitwiseParseOptions{
		SplitwiseGroupID: 20,
		MemberMap: map[int64]string{
			100: "u_alex",
			200: "u_sam",
		},
		ExcludedUserIDs: map[int64]bool{300: true},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON with excluded user: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0].Description != "Lift Passes" || res.Skipped.ExcludedMember != 1 {
		t.Fatalf("unexpected excluded-user result: rows=%+v skipped=%+v", res.Rows, res.Skipped)
	}

	// Omit Jordan from BOTH MemberMap and ExcludedUserIDs -> must return ErrUnmappedSplitwiseMember.
	_, err = ParseSplitwiseJSON(syntheticSplitwiseFixture(), SplitwiseParseOptions{
		SplitwiseGroupID: 20,
		MemberMap: map[int64]string{
			100: "u_alex",
			200: "u_sam",
		},
	})
	if !errors.Is(err, ErrUnmappedSplitwiseMember) {
		t.Fatalf("expected ErrUnmappedSplitwiseMember, got %v", err)
	}
}

func TestParseSplitwiseJSONNonGroupFriendFilter(t *testing.T) {
	res, err := ParseSplitwiseJSON(syntheticSplitwiseFixture(), SplitwiseParseOptions{
		SplitwiseGroupID: 0,
		FriendUserIDs:    []int64{400},
		MemberMap: map[int64]string{
			100: "u_alex",
			400: "u_casey",
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON non-group friend filter: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0].Description != "Concert Tickets" {
		t.Fatalf("expected only Concert Tickets for friend 400, got %+v", res.Rows)
	}
}

func TestParseSplitwiseJSONMaxRowsBoundary(t *testing.T) {
	type exp struct {
		ID           int64  `json:"id"`
		GroupID      int64  `json:"group_id"`
		Description  string `json:"description"`
		Cost         string `json:"cost"`
		CurrencyCode string `json:"currency_code"`
		Date         string `json:"date"`
		Users        []any  `json:"users"`
		Repayments   []any  `json:"repayments"`
	}
	exps := make([]exp, 0, MaxSplitwiseRows+10)
	for i := 1; i <= MaxSplitwiseRows+10; i++ {
		exps = append(exps, exp{
			ID:           int64(i),
			GroupID:      1,
			Description:  fmt.Sprintf("Item %d", i),
			Cost:         "10.00",
			CurrencyCode: "USD",
			Date:         "2026-12-01T12:00:00Z",
			Users: []any{
				map[string]any{"user_id": 1, "paid_share": "10.00", "owed_share": "5.00"},
				map[string]any{"user_id": 2, "paid_share": "0.00", "owed_share": "5.00"},
			},
			Repayments: []any{
				map[string]any{"from": 2, "to": 1, "amount": "5.00"},
			},
		})
	}
	payload, err := json.Marshal(map[string]any{
		"user":     map[string]any{"id": 1, "first_name": "Alex"},
		"groups":   []any{map[string]any{"id": 1, "name": "Big", "members": []any{map[string]any{"id": 1, "first_name": "Alex"}, map[string]any{"id": 2, "first_name": "Sam"}}}},
		"expenses": exps,
	})
	if err != nil {
		t.Fatalf("marshal big fixture: %v", err)
	}
	res, err := ParseSplitwiseJSON(payload, SplitwiseParseOptions{
		SplitwiseGroupID: 1,
		MemberMap:        map[int64]string{1: "u_alex", 2: "u_sam"},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON big fixture: %v", err)
	}
	if len(res.Rows) != MaxSplitwiseRows {
		t.Fatalf("expected %d rows (truncated), got %d", MaxSplitwiseRows, len(res.Rows))
	}
	foundTruncWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "Truncated") {
			foundTruncWarn = true
		}
	}
	if !foundTruncWarn {
		t.Fatalf("expected truncation warning, got %v", res.Warnings)
	}
	wantNet := int64(MaxSplitwiseRows) * 500
	if res.ExpectedPostImportBalances["u_alex"] != wantNet || res.ExpectedPostImportBalances["u_sam"] != -wantNet {
		t.Fatalf("ExpectedPostImportBalances must match emitted %d rows (±%d), got %+v",
			MaxSplitwiseRows, wantNet, res.ExpectedPostImportBalances)
	}
}

func TestParseSplitwiseJSONInfersFromRepaymentsWhenUsersMissing(t *testing.T) {
	raw := []byte(`{
		"user": { "id": 100, "first_name": "Nathan", "last_name": "Perkins" },
		"groups": [
			{
				"id": 10,
				"name": "Home",
				"members": [
					{ "id": 100, "first_name": "Nathan" },
					{ "id": 200, "first_name": "Partner" },
					{ "id": 300, "first_name": "Roommate" }
				]
			}
		],
		"expenses": [
			{
				"id": 1,
				"group_id": 10,
				"description": "Chip clips for steak",
				"payment": false,
				"cost": "7.63",
				"currency_code": "USD",
				"date": "2023-06-11T22:29:22Z",
				"deleted_at": null,
				"repayments": [
					{ "from": 200, "to": 100, "amount": "3.81" }
				]
			},
			{
				"id": 2,
				"group_id": 10,
				"description": "Paid entirely for partner",
				"payment": false,
				"cost": "50.00",
				"currency_code": "USD",
				"date": "2023-06-12T10:00:00Z",
				"deleted_at": null,
				"repayments": [
					{ "from": 200, "to": 100, "amount": "50.00" }
				]
			},
			{
				"id": 3,
				"group_id": 10,
				"description": "Three-way dinner",
				"payment": false,
				"cost": "90.00",
				"currency_code": "USD",
				"date": "2023-06-13T19:00:00Z",
				"deleted_at": null,
				"repayments": [
					{ "from": 200, "to": 100, "amount": "30.00" },
					{ "from": 300, "to": 100, "amount": "30.00" }
				]
			},
			{
				"id": 4,
				"group_id": 10,
				"description": "Multi-to ambiguous",
				"payment": false,
				"cost": "40.00",
				"currency_code": "USD",
				"date": "2023-06-14T19:00:00Z",
				"deleted_at": null,
				"repayments": [
					{ "from": 300, "to": 100, "amount": "20.00" },
					{ "from": 300, "to": 200, "amount": "20.00" }
				]
			},
			{
				"id": 5,
				"group_id": 10,
				"description": "No repayments",
				"payment": false,
				"cost": "15.00",
				"currency_code": "USD",
				"date": "2023-06-15T19:00:00Z",
				"deleted_at": null,
				"repayments": []
			},
			{
				"id": 6,
				"group_id": 10,
				"description": "Repayments exceed cost",
				"payment": false,
				"cost": "10.00",
				"currency_code": "USD",
				"date": "2023-06-16T19:00:00Z",
				"deleted_at": null,
				"repayments": [
					{ "from": 200, "to": 100, "amount": "12.00" }
				]
			},
			{
				"id": 7,
				"group_id": 10,
				"description": "Self repayment",
				"payment": false,
				"cost": "10.00",
				"currency_code": "USD",
				"date": "2023-06-17T19:00:00Z",
				"deleted_at": null,
				"repayments": [
					{ "from": 100, "to": 100, "amount": "5.00" }
				]
			},
			{
				"id": 8,
				"group_id": 10,
				"description": "Users present zero payers",
				"payment": false,
				"cost": "20.00",
				"currency_code": "USD",
				"date": "2023-06-18T19:00:00Z",
				"deleted_at": null,
				"users": [
					{ "user_id": 100, "paid_share": "0.00", "owed_share": "10.00" },
					{ "user_id": 200, "paid_share": "0.00", "owed_share": "10.00" }
				],
				"repayments": []
			},
			{
				"id": 9,
				"group_id": 10,
				"description": "Lacma",
				"payment": false,
				"cost": "50.0",
				"currency_code": "USD",
				"date": "2025-11-08T20:20:21Z",
				"created_by": { "id": 100, "first_name": "Nathan", "last_name": "Perkins" },
				"deleted_at": null,
				"repayments": []
			}
		]
	}`)

	res, err := ParseSplitwiseJSON(raw, SplitwiseParseOptions{
		SplitwiseGroupID:   10,
		IncludeSettlements: true,
		MemberMap: map[int64]string{
			100: "u_nathan",
			200: "u_partner",
			300: "u_roommate",
		},
	})
	if err != nil {
		t.Fatalf("ParseSplitwiseJSON: %v", err)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("expected 4 valid rows, got %d: %+v (warnings: %v)", len(res.Rows), res.Rows, res.Warnings)
	}

	// id=1: $7.63, Partner owes $3.81, Nathan owes remainder $3.82
	r0 := res.Rows[0]
	if r0.AmountMinor != 763 || r0.PaidByUserID != "u_nathan" || r0.ExactMinor["u_nathan"] != 382 || r0.ExactMinor["u_partner"] != 381 {
		t.Fatalf("unexpected row 0: %+v", r0)
	}
	// id=2: $50.00, Partner owes all $50.00 (payerOwed == 0 omitted)
	r1 := res.Rows[1]
	if r1.AmountMinor != 5000 || r1.PaidByUserID != "u_nathan" || r1.ExactMinor["u_partner"] != 5000 || r1.ExactMinor["u_nathan"] != 0 {
		t.Fatalf("unexpected row 1: %+v", r1)
	}
	// id=3: $90.00, 3-way split inferred
	r2 := res.Rows[2]
	if r2.AmountMinor != 9000 || r2.PaidByUserID != "u_nathan" || r2.ExactMinor["u_nathan"] != 3000 || r2.ExactMinor["u_partner"] != 3000 || r2.ExactMinor["u_roommate"] != 3000 {
		t.Fatalf("unexpected row 2: %+v", r2)
	}
	// id=9: $50.00 solo expense attributed to created_by (zero net balance impact)
	r3 := res.Rows[3]
	if r3.Description != "Lacma" || r3.AmountMinor != 5000 || r3.PaidByUserID != "u_nathan" || r3.ExactMinor["u_nathan"] != 5000 {
		t.Fatalf("unexpected row 3 (solo): %+v", r3)
	}

	// Verify exact net balances (id=9 contributes $0.00 net):
	// Nathan: +381 + 5000 + 6000 = +11381
	// Partner: -381 - 5000 - 3000 = -8381
	// Roommate: -3000
	if res.ExpectedPostImportBalances["u_nathan"] != 11381 ||
		res.ExpectedPostImportBalances["u_partner"] != -8381 ||
		res.ExpectedPostImportBalances["u_roommate"] != -3000 {
		t.Fatalf("unexpected ExpectedPostImportBalances: %+v", res.ExpectedPostImportBalances)
	}

	joined := strings.Join(res.Warnings, "\n")
	for _, want := range []string{
		`Skipped multi-payer expense 2023-06-14 "Multi-to ambiguous"`,
		`Skipped expense 2023-06-15 "No repayments" ($15.00): missing share and repayment details.`,
		`Skipped expense 2023-06-16 "Repayments exceed cost" ($10.00): repayments exceed total cost.`,
		`Skipped expense 2023-06-17 "Self repayment" ($10.00): invalid repayment amounts (invalid participant (from=100, to=100)).`,
		`Skipped expense 2023-06-18 "Users present zero payers" ($20.00): no payer found in share details.`,
		`Imported 2025-11-08 "Lacma" ($50.00) as a solo expense (no repayments in Splitwise; $0.00 balance impact).`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected warning %q in:\n%s", want, joined)
		}
	}
}

func TestMapSplitwiseCategoryFallbackHints(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"General", ""},
		{"general", ""},
		{"Other", ""},
		{"Payment", ""},
		{"Payments", ""},
		{"", ""},
		{"Groceries", "Groceries"},
		{"Dining out", "Dining"},
		{"Electricity", "Utilities"},
		{"Rent", "Housing"},
		{"Taxi", "Transport"},
		{"Hotel", "Travel"},
		{"Clothing", "Shopping"},
		{"Medical expenses", "Health"},
		{"Movies", "Entertainment"},
	}
	for _, tc := range cases {
		var cat *swCategory
		if tc.raw != "" {
			cat = &swCategory{Name: tc.raw}
		}
		if got := mapSplitwiseCategory(cat); got != tc.want {
			t.Errorf("mapSplitwiseCategory(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
