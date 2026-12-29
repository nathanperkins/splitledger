package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func TestSpendingTagsModeAPI(t *testing.T) {
	ts, sessions, _, alex, sam, eve, _, _ := setupRefundAPITest(t)

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Tags Mode Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	// Create an empty group for empty-tags assertion.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Empty Tags Group",
		"member_ids":     []string{sam.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create empty group status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptyGrp GroupDetailDTO
	if err := json.Unmarshal(body, &emptyGrp); err != nil {
		t.Fatalf("decode empty group: %v", err)
	}

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getTags := func(actor, query string) SpendingTagsResponseDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending/tags"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending/tags%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingTagsResponseDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending/tags%s: %v", query, err)
		}
		return out
	}
	assertInvariants := func(label string, res SpendingTagsResponseDTO, expectScope string, expectCallerID string) {
		t.Helper()
		if res.Scope != expectScope {
			t.Fatalf("%s: scope=%q want %q", label, res.Scope, expectScope)
		}
		if res.SharedVsPersonal == nil {
			t.Fatalf("%s: expected non-nil shared_vs_personal", label)
		}
		sp := *res.SharedVsPersonal
		if sp.SharedGrossMinor+sp.PersonalGrossMinor != res.GrossSpendMinor {
			t.Fatalf("%s: shared+personal gross=%d+%d != %d", label, sp.SharedGrossMinor, sp.PersonalGrossMinor, res.GrossSpendMinor)
		}
		if sp.SharedConfirmedRefundsMinor+sp.PersonalConfirmedRefundsMinor != res.ConfirmedRefundsMinor {
			t.Fatalf("%s: shared+personal confirmed=%d+%d != %d", label, sp.SharedConfirmedRefundsMinor, sp.PersonalConfirmedRefundsMinor, res.ConfirmedRefundsMinor)
		}
		if sp.SharedNetMinor+sp.PersonalNetMinor != res.NetSpendMinor {
			t.Fatalf("%s: shared+personal net=%d+%d != %d", label, sp.SharedNetMinor, sp.PersonalNetMinor, res.NetSpendMinor)
		}
		if sp.SharedPendingRefundsMinor+sp.PersonalPendingRefundsMinor != res.PendingRefundsMinor {
			t.Fatalf("%s: shared+personal pending=%d+%d != %d", label, sp.SharedPendingRefundsMinor, sp.PersonalPendingRefundsMinor, res.PendingRefundsMinor)
		}

		var memGross, memConf, memNet, memPend, memShared, memPersonal int64
		for _, m := range res.ByMember {
			if m.GrossSpendMinor-m.ConfirmedRefundsMinor != m.NetSpendMinor {
				t.Fatalf("%s: member %s net=%d != %d-%d", label, m.UserID, m.NetSpendMinor, m.GrossSpendMinor, m.ConfirmedRefundsMinor)
			}
			if m.SharedNetMinor+m.PersonalNetMinor != m.NetSpendMinor {
				t.Fatalf("%s: member %s shared+personal=%d+%d != net %d", label, m.UserID, m.SharedNetMinor, m.PersonalNetMinor, m.NetSpendMinor)
			}
			memGross += m.GrossSpendMinor
			memConf += m.ConfirmedRefundsMinor
			memNet += m.NetSpendMinor
			memPend += m.PendingRefundsMinor
			memShared += m.SharedNetMinor
			memPersonal += m.PersonalNetMinor
		}
		if memGross != res.GrossSpendMinor || memConf != res.ConfirmedRefundsMinor || memNet != res.NetSpendMinor || memPend != res.PendingRefundsMinor {
			t.Fatalf("%s: by_member totals (%d,%d,%d,%d) != headline (%d,%d,%d,%d)",
				label, memGross, memConf, memNet, memPend, res.GrossSpendMinor, res.ConfirmedRefundsMinor, res.NetSpendMinor, res.PendingRefundsMinor)
		}
		if memShared != sp.SharedNetMinor || memPersonal != sp.PersonalNetMinor {
			t.Fatalf("%s: by_member shared/personal (%d,%d) != (%d,%d)",
				label, memShared, memPersonal, sp.SharedNetMinor, sp.PersonalNetMinor)
		}
		if expectScope == "my_share" {
			if res.NetSpendMinor != 0 || res.GrossSpendMinor != 0 || res.ConfirmedRefundsMinor != 0 || res.PendingRefundsMinor != 0 {
				if len(res.ByMember) != 1 || res.ByMember[0].UserID != expectCallerID {
					t.Fatalf("%s: expected single caller %s in my_share by_member, got %+v", label, expectCallerID, res.ByMember)
				}
			}
		}

		var catNet int64
		for _, c := range res.ByCategory {
			if c.GrossSpendMinor-c.ConfirmedRefundsMinor != c.NetSpendMinor {
				t.Fatalf("%s: category %s net mismatch: %+v", label, c.Category, c)
			}
			catNet += c.NetSpendMinor
		}
		if catNet != res.NetSpendMinor {
			t.Fatalf("%s: category sum=%d != net=%d (%+v)", label, catNet, res.NetSpendMinor, res.ByCategory)
		}

		if res.Items != nil {
			var itGross, itConf, itPend int64
			for _, it := range res.Items {
				if it.Kind == "expense" {
					itGross += it.AmountMinor
				} else if it.RefundStatus == "confirmed" {
					itConf += it.AmountMinor
				} else if it.RefundStatus == "pending" {
					itPend += it.AmountMinor
				}
			}
			if itGross != res.GrossSpendMinor || itConf != res.ConfirmedRefundsMinor || itPend != res.PendingRefundsMinor {
				t.Fatalf("%s: items totals (%d,%d,%d) != headline (%d,%d,%d)",
					label, itGross, itConf, itPend, res.GrossSpendMinor, res.ConfirmedRefundsMinor, res.PendingRefundsMinor)
			}
		}
	}

	// Auth & validation checks.
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending/tags", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth spending/tags status=%d want 401", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member spending/tags status=%d want 403", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?tag=japan-2026&untagged=true", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("tag+untagged status=%d want 422", resp.StatusCode)
	}
	resp, _ = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/tags?scope=invalid", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid scope status=%d want 400", resp.StatusCode)
	}

	// Empty group returns empty tags slice.
	resp, body = doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+emptyGrp.ID+"/spending/tags", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty group spending/tags status=%d body=%s", resp.StatusCode, string(body))
	}
	var emptyRes SpendingTagsResponseDTO
	if err := json.Unmarshal(body, &emptyRes); err != nil {
		t.Fatalf("decode empty tags: %v", err)
	}
	if emptyRes.Tags == nil || len(emptyRes.Tags) != 0 || emptyRes.SharedVsPersonal != nil || emptyRes.ByCategory == nil || emptyRes.ByMember == nil {
		t.Fatalf("unexpected empty group tags response: %+v", emptyRes)
	}

	// Seed multi-year tagged expenses under "japan-2026":
	// 1) Shared mixed-category itemized receipt (2025-11-20): $100.00 (Dining 4000, Travel 6000), exact 6001/3999
	expMixed := mustExp(alex.ID, map[string]any{
		"description":     "Tokyo Mixed Booking",
		"amount_minor":    10000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2025-11-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 6001, sam.ID: 3999},
		"category":        "Travel",
		"tags":            []string{"japan-2026", "vacation"},
		"items": []map[string]any{
			{"name": "Rail pass", "amount_minor": 6000, "quantity": 1, "category": "Travel", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Ramen", "amount_minor": 4000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})
	// Cross-year confirmed refund (2026-01-15) received by SAM with custom credits {alex: 1500, sam: 500}.
	mustRef(sam.ID, expMixed.ID, map[string]any{
		"description":         "Hotel fee rebate",
		"refund_date":         "2026-01-15",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        2000,
		"custom_credits":      map[string]int64{alex.ID: 1500, sam.ID: 500},
	})
	// Pending refund (2026-02-02) for $10.00 (equal -> Alex 500, Sam 500).
	mustRef(alex.ID, expMixed.ID, map[string]any{
		"description":         "Pending transit credit",
		"refund_date":         "2026-02-02",
		"mode":                "custom",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"amount_minor":        1000,
		"custom_credits":      map[string]int64{alex.ID: 500, sam.ID: 500},
	})
	// 2) Personal expense (2025-12-10) by Sam under same tag: $50.00 (split_mode == "personal")
	expPersonal := mustExp(sam.ID, map[string]any{
		"description":     "Sam Camera Lens",
		"amount_minor":    5000,
		"expense_date":    "2025-12-10",
		"paid_by_user_id": sam.ID,
		"split_mode":      "personal",
		"category":        "Shopping",
		"tags":            []string{"japan-2026"},
	})
	// Personal confirmed refund (2026-01-25): $10.00
	mustRef(sam.ID, expPersonal.ID, map[string]any{
		"description":         "Lens rebate",
		"refund_date":         "2026-01-25",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        1000,
	})
	// 3) Untagged expense larger than tags ($500.00) -> MUST still appear LAST in tags picker!
	mustExp(alex.ID, map[string]any{
		"description":     "Monthly Rent",
		"amount_minor":    50000,
		"expense_date":    "2026-01-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Housing",
	})
	// 4) Smaller tag "alpha" (tied net with "beta" -> alphabetical tag ASC).
	mustExp(alex.ID, map[string]any{
		"description":     "Beta coffee",
		"amount_minor":    1000,
		"expense_date":    "2026-01-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"beta"},
	})
	mustExp(alex.ID, map[string]any{
		"description":     "Alpha tea",
		"amount_minor":    1000,
		"expense_date":    "2026-01-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"category":        "Dining",
		"tags":            []string{"alpha"},
	})

	// Directory without selection: verify sort order (net DESC, tag ASC, untagged LAST).
	dir := getTags(alex.ID, "")
	if len(dir.Tags) != 5 {
		t.Fatalf("expected 5 tag rows (japan-2026, vacation, alpha, beta, untagged), got %+v", dir.Tags)
	}
	wantOrder := []string{"japan-2026", "vacation", "alpha", "beta", "No tag"}
	for i, want := range wantOrder {
		if dir.Tags[i].Tag != want {
			t.Fatalf("tag[%d]=%q want %q (all=%+v)", i, dir.Tags[i].Tag, want, dir.Tags)
		}
	}
	if !dir.Tags[4].Untagged {
		t.Fatalf("expected last tag to have untagged=true, got %+v", dir.Tags[4])
	}
	if dir.SharedVsPersonal != nil || dir.Items != nil {
		t.Fatalf("expected no detail fields when no tag selected, got %+v", dir)
	}

	// Selected tag "japan-2026" in group scope (default include_items omitted -> true!).
	// Shared: gross 10000, confirmed 2000, net 8000, pending 1000.
	// Personal: gross 5000, confirmed 1000, net 4000, pending 0.
	// Total: gross 15000, confirmed 3000, net 12000, pending 1000.
	// Span: 2025-11-20 .. 2026-02-02 (spans both expenses and refunds across years!).
	jpGroup := getTags(alex.ID, "?tag=%23Japan%202026")
	if jpGroup.SelectedTag != "japan-2026" || jpGroup.Untagged {
		t.Fatalf("unexpected selected_tag: %+v", jpGroup)
	}
	if jpGroup.FromDate != "2025-11-20" || jpGroup.ToDate != "2026-02-02" {
		t.Fatalf("unexpected japan-2026 span: %s..%s", jpGroup.FromDate, jpGroup.ToDate)
	}
	if jpGroup.GrossSpendMinor != 15000 || jpGroup.ConfirmedRefundsMinor != 3000 || jpGroup.NetSpendMinor != 12000 || jpGroup.PendingRefundsMinor != 1000 {
		t.Fatalf("unexpected japan-2026 group totals: %+v", jpGroup)
	}
	if jpGroup.SharedVsPersonal.SharedNetMinor != 8000 || jpGroup.SharedVsPersonal.PersonalNetMinor != 4000 {
		t.Fatalf("unexpected japan-2026 shared_vs_personal: %+v", jpGroup.SharedVsPersonal)
	}
	if len(jpGroup.Items) != 5 {
		t.Fatalf("expected default include_items=true to return 5 items (2 exp + 3 ref), got %d", len(jpGroup.Items))
	}
	if jpGroup.Items[0].Date != "2026-02-02" || jpGroup.Items[len(jpGroup.Items)-1].Date != "2025-11-20" {
		t.Fatalf("expected items sorted newest-first, got first=%s last=%s", jpGroup.Items[0].Date, jpGroup.Items[len(jpGroup.Items)-1].Date)
	}
	assertInvariants("jpGroup", jpGroup, "group", alex.ID)
	// Check exact per-member shares:
	// Alex: gross 6001, confirmed 1500, net 4501, pending 500, shared 4501, personal 0.
	// Sam: gross 3999+5000=8999, confirmed 500+1000=1500, net 7499, pending 500, shared 3499, personal 4000.
	if len(jpGroup.ByMember) != 2 || jpGroup.ByMember[0].UserID != sam.ID || jpGroup.ByMember[0].NetSpendMinor != 7499 || jpGroup.ByMember[0].PersonalNetMinor != 4000 || jpGroup.ByMember[1].UserID != alex.ID || jpGroup.ByMember[1].NetSpendMinor != 4501 {
		t.Fatalf("unexpected jpGroup by_member: %+v", jpGroup.ByMember)
	}

	// include_items=false omits items while keeping totals & breakdowns.
	jpNoItems := getTags(alex.ID, "?tag=japan-2026&include_items=false")
	if jpNoItems.Items != nil || jpNoItems.NetSpendMinor != 12000 {
		t.Fatalf("expected include_items=false to omit items, got %+v", jpNoItems)
	}

	// my_share scope for Alex: MUST credit Alex 1500 (from refund RECEIVED BY SAM!), excluding Sam's personal expense.
	jpAlex := getTags(alex.ID, "?tag=japan-2026&scope=my_share")
	if jpAlex.GrossSpendMinor != 6001 || jpAlex.ConfirmedRefundsMinor != 1500 || jpAlex.NetSpendMinor != 4501 || jpAlex.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected jpAlex my_share totals: %+v", jpAlex)
	}
	if jpAlex.SharedVsPersonal.PersonalGrossMinor != 0 || jpAlex.SharedVsPersonal.SharedNetMinor != 4501 {
		t.Fatalf("unexpected jpAlex shared_vs_personal: %+v", jpAlex.SharedVsPersonal)
	}
	assertInvariants("jpAlex", jpAlex, "my_share", alex.ID)

	// my_share scope for Sam: includes shared share + Sam's personal expense and personal refund.
	jpSam := getTags(sam.ID, "?tag=japan-2026&scope=my_share")
	if jpSam.GrossSpendMinor != 8999 || jpSam.ConfirmedRefundsMinor != 1500 || jpSam.NetSpendMinor != 7499 || jpSam.PendingRefundsMinor != 500 {
		t.Fatalf("unexpected jpSam my_share totals: %+v", jpSam)
	}
	assertInvariants("jpSam", jpSam, "my_share", sam.ID)

	// untagged=true returns Monthly Rent ($500.00) only.
	unt := getTags(alex.ID, "?untagged=true")
	if !unt.Untagged || unt.SelectedTag != "" || unt.NetSpendMinor != 50000 || len(unt.Items) != 1 {
		t.Fatalf("unexpected untagged detail: %+v", unt)
	}
	assertInvariants("untagged", unt, "group", alex.ID)

	// Non-existent tag returns 200 with zero totals and empty slices.
	missing := getTags(alex.ID, "?tag=does-not-exist")
	if missing.SelectedTag != "does-not-exist" || missing.NetSpendMinor != 0 || len(missing.Items) != 0 || missing.SharedVsPersonal == nil {
		t.Fatalf("unexpected missing tag response: %+v", missing)
	}
	assertInvariants("missing", missing, "group", alex.ID)
}

func TestSpendingTagsModeAPI_EdgeCases(t *testing.T) {
	ctx := context.Background()
	ts, sqlDB, q, sessions := newInternalTestServer(t)
	now := db.NowRFC3339()

	alex := seedInternalTestUser(t, ctx, q, "u-alex", "alex@example.com", "Alex", "")
	sam := seedInternalTestUser(t, ctx, q, "u-sam", "sam@example.com", "Sam", "")
	pat := seedInternalTestUser(t, ctx, q, "u-pat", "pat@example.com", "Pat", "")

	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":           "Tags Edge Group",
		"member_ids":     []string{sam.ID, pat.ID},
		"simplify_debts": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	mustExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create expense status=%d body=%s", r.StatusCode, string(b))
		}
		var out ExpenseDetailDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode expense: %v", err)
		}
		return out
	}
	mustRef := func(actor, expID string, payload map[string]any) {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
	}
	getTags := func(actor, query string) SpendingTagsResponseDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, actor, http.MethodGet, "/api/groups/"+gid+"/spending/tags"+query, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending/tags%s status=%d body=%s", query, r.StatusCode, string(b))
		}
		var out SpendingTagsResponseDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode spending/tags%s: %v", query, err)
		}
		return out
	}

	// (a) Soft-deleted parent personal expense with an active confirmed refund -> still inherits parent tag & split_mode="personal", producing negative net spend!
	delParent := mustExp(alex.ID, map[string]any{
		"description":     "Canceled Solo Flight",
		"amount_minor":    10000,
		"expense_date":    "2025-12-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "personal",
		"category":        "Travel",
		"tags":            []string{"deleted-parent-tag"},
	})
	mustRef(alex.ID, delParent.ID, map[string]any{
		"description":         "Airline credit",
		"refund_date":         "2026-01-10",
		"mode":                "full",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
	})
	if _, err := q.SoftDeleteExpense(ctx, sqlc.SoftDeleteExpenseParams{
		DeletedAt: sql.NullString{String: now, Valid: true},
		UpdatedAt: now,
		ID:        delParent.ID,
		GroupID:   gid,
	}); err != nil {
		t.Fatalf("soft delete parent expense: %v", err)
	}

	// (b) & (c) Mixed-category itemized expense with Pat participating, itemized refund (mode="items"), and then remove Pat from group_members.
	mixedItemExp := mustExp(alex.ID, map[string]any{
		"description":     "Target Run",
		"amount_minor":    9000,
		"tax_minor":       0,
		"tip_minor":       0,
		"expense_date":    "2026-02-01",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"category":        "Shopping",
		"tags":            []string{"mixed-edge"},
		"items": []map[string]any{
			{"name": "Jacket", "amount_minor": 6000, "quantity": 1, "category": "Shopping", "assigned_user_ids": []string{alex.ID, sam.ID, pat.ID}},
			{"name": "Snacks", "amount_minor": 3000, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID, pat.ID}},
		},
	})
	var snacksItemID string
	for _, it := range mixedItemExp.Items {
		if it.Name == "Snacks" {
			snacksItemID = it.ID
		}
	}
	if snacksItemID == "" {
		t.Fatalf("missing Snacks item ID in %+v", mixedItemExp.Items)
	}
	// Refund the full Dining line item (mode: "items", 3000 minor across Alex/Sam/Pat = 1000 each).
	mustRef(sam.ID, mixedItemExp.ID, map[string]any{
		"description":         "Returned snacks",
		"refund_date":         "2026-02-05",
		"mode":                "items",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"items":               []map[string]any{{"expense_item_id": snacksItemID, "quantity": 1}},
	})
	// (d) Member net credit: give Sam a custom refund exceeding Sam's owed share on this tag!
	// Sam currently owes 2000 (Jacket share) after Snacks refund; refund another 3000 credited wholly to Sam -> Sam net = -1000, Alex = 2000, Pat = 2000, tag net = 3000!
	mustRef(alex.ID, mixedItemExp.ID, map[string]any{
		"description":         "Price match for Sam",
		"refund_date":         "2026-02-08",
		"mode":                "custom",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        3000,
		"custom_credits":      map[string]int64{sam.ID: 3000},
	})
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, gid, pat.ID); err != nil {
		t.Fatalf("remove Pat from group_members: %v", err)
	}

	// Verify (a): soft-deleted parent still lends tag and split_mode="personal", resulting in negative net spend (-10000).
	delRes := getTags(alex.ID, "?tag=deleted-parent-tag")
	if delRes.GrossSpendMinor != 0 || delRes.ConfirmedRefundsMinor != 10000 || delRes.NetSpendMinor != -10000 {
		t.Fatalf("unexpected deleted-parent totals: %+v", delRes)
	}
	if delRes.SharedVsPersonal == nil || delRes.SharedVsPersonal.PersonalConfirmedRefundsMinor != 10000 || delRes.SharedVsPersonal.PersonalNetMinor != -10000 || delRes.SharedVsPersonal.SharedNetMinor != 0 {
		t.Fatalf("expected deleted parent refund to inherit split_mode=personal, got %+v", delRes.SharedVsPersonal)
	}
	if len(delRes.Items) != 1 || !delRes.Items[0].ParentDeleted {
		t.Fatalf("expected 1 refund item with parent_deleted=true, got %+v", delRes.Items)
	}
	if len(delRes.ByMember) != 1 || delRes.ByMember[0].NetSpendMinor != -10000 || delRes.ByMember[0].PersonalNetMinor != -10000 {
		t.Fatalf("unexpected deleted-parent by_member: %+v", delRes.ByMember)
	}

	// Verify (b), (c), (d): former member fallback, items-mode refund category netting, and member net credit!
	mixRes := getTags(alex.ID, "?tag=mixed-edge")
	if mixRes.GrossSpendMinor != 9000 || mixRes.ConfirmedRefundsMinor != 6000 || mixRes.NetSpendMinor != 3000 {
		t.Fatalf("unexpected mixed-edge totals: %+v", mixRes)
	}
	var catNet int64
	for _, c := range mixRes.ByCategory {
		catNet += c.NetSpendMinor
	}
	if catNet != mixRes.NetSpendMinor {
		t.Fatalf("mixed-edge category sum=%d != net=%d (%+v)", catNet, mixRes.NetSpendMinor, mixRes.ByCategory)
	}
	var memNet int64
	var foundFormer, foundSamNeg bool
	for _, m := range mixRes.ByMember {
		memNet += m.NetSpendMinor
		if m.UserID == pat.ID {
			if m.Name != "Former member" || m.NetSpendMinor != 2000 {
				t.Fatalf("expected Pat fallback 'Former member' with net 2000, got %+v", m)
			}
			foundFormer = true
		}
		if m.UserID == sam.ID {
			if m.NetSpendMinor != -1000 {
				t.Fatalf("expected Sam net credit -1000, got %+v", m)
			}
			foundSamNeg = true
		}
	}
	if memNet != mixRes.NetSpendMinor {
		t.Fatalf("mixed-edge by_member sum=%d != net=%d (%+v)", memNet, mixRes.NetSpendMinor, mixRes.ByMember)
	}
	if !foundFormer || !foundSamNeg {
		t.Fatalf("expected both former member and negative member share, got %+v", mixRes.ByMember)
	}
}
