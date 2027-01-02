package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

var expectedSpendingCSVHeader = []string{
	"record_type",
	"date",
	"id",
	"payee",
	"description",
	"category",
	"category_breakdown",
	"tags",
	"amount_minor",
	"amount",
	"total_amount_minor",
	"total_amount",
	"currency",
	"paid_or_received_by",
	"status",
	"linked_expense_id",
	"note",
	"original_amount_minor",
	"original_amount",
	"original_currency",
	"fx_rate",
	"fx_rate_date",
	"fx_source",
}

func csvRecordsByHeader(t *testing.T, body []byte) ([]string, []map[string]string) {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("expected CSV header row, got empty output")
	}
	header := rows[0]
	out := make([]map[string]string, 0, len(rows)-1)
	for _, r := range rows[1:] {
		if len(r) != len(header) {
			t.Fatalf("CSV column mismatch: got %d, want %d (%v)", len(r), len(header), r)
		}
		rec := make(map[string]string, len(header))
		for i, col := range header {
			rec[col] = r[i]
		}
		out = append(out, rec)
	}
	return header, out
}

func csvNetSpendMinor(t *testing.T, rows []map[string]string) int64 {
	t.Helper()
	var gross, confirmed int64
	for _, row := range rows {
		amt, err := strconv.ParseInt(row["amount_minor"], 10, 64)
		if err != nil {
			t.Fatalf("invalid amount_minor %q on row %+v: %v", row["amount_minor"], row, err)
		}
		switch row["record_type"] {
		case "expense":
			gross += amt
		case "refund":
			if row["status"] == "confirmed" {
				confirmed += amt
			}
		default:
			t.Fatalf("unexpected record_type %q in spending CSV", row["record_type"])
		}
	}
	return gross - confirmed
}

func TestSpendingExportAuthValidationAndHeaders(t *testing.T) {
	ts, sessions, queries, alex, sam, eve, _, _ := setupRefundAPITest(t)

	// Create a group whose name has legacy quotes/CRLF to test defense-in-depth Content-Disposition sanitization.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Household",
		"member_ids": []string{sam.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID
	if _, err := queries.UpdateGroupDetails(context.Background(), sqlc.UpdateGroupDetailsParams{
		Name:           "\"Household\"\r\nTest",
		Icon:           grp.Icon,
		SimplifyDebts:  1,
		CategoriesJson: marshalJSONString(grp.Categories, "[]"),
		ID:             gid,
	}); err != nil {
		t.Fatalf("update group name: %v", err)
	}

	// Unauthenticated -> 401
	resp, _ = doRefundReq(t, ts, sessions, "", http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauth status = %d, want 401", resp.StatusCode)
	}

	// Non-member -> 403
	resp, _ = doRefundReq(t, ts, sessions, eve.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-member status = %d, want 403", resp.StatusCode)
	}

	// Invalid query params matching /spending contract
	bad400 := []string{
		"?format=xml",
		"?period=decade",
		"?period=quarter&quarter=2026-Q5",
		"?period=year&year=26",
		"?scope=everyone",
		"?untagged=maybe",
		"?involved_only=yes",
	}
	for _, qs := range bad400 {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export"+qs, nil)
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("query %q status = %d, want 400 (body=%s)", qs, r.StatusCode, string(b))
		}
	}

	bad422 := []string{
		"?period=month&month=2026-13",
	}
	for _, qs := range bad422 {
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export"+qs, nil)
		if r.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("query %q status = %d, want 422 (body=%s)", qs, r.StatusCode, string(b))
		}
	}
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?period=month&month=2026-12&tag=groceries&untagged=true", nil); r.StatusCode != http.StatusOK {
		t.Errorf("query tag+untagged status = %d, want 200 (body=%s)", r.StatusCode, string(b))
	}

	// Default format is CSV and Content-Disposition filename is strictly sanitized (no CR/LF/quotes).
	csvResp, csvBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?period=month&month=2026-12", nil)
	if csvResp.StatusCode != http.StatusOK {
		t.Fatalf("default format CSV status=%d body=%s", csvResp.StatusCode, string(csvBody))
	}
	if ct := csvResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Content-Type = %q, want text/csv", ct)
	}
	if ns := csvResp.Header.Get("X-Content-Type-Options"); ns != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", ns)
	}
	if cc := csvResp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", cc)
	}
	if disp := csvResp.Header.Get("Content-Disposition"); disp != `attachment; filename="splitledger-household-test-2026-12.csv"` {
		t.Errorf("Content-Disposition = %q, want sanitized month CSV filename", disp)
	}
	header, _ := csvRecordsByHeader(t, csvBody)
	if !slices.Equal(header, expectedSpendingCSVHeader) {
		t.Errorf("CSV header = %v, want %v", header, expectedSpendingCSVHeader)
	}

	// Empty all_time JSON produces non-null empty slices and expected filename.
	jsonResp, jsonBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=json&period=all_time", nil)
	if jsonResp.StatusCode != http.StatusOK {
		t.Fatalf("all_time JSON status=%d body=%s", jsonResp.StatusCode, string(jsonBody))
	}
	if disp := jsonResp.Header.Get("Content-Disposition"); disp != `attachment; filename="splitledger-household-test-all-time-spending.json"` {
		t.Errorf("JSON Content-Disposition = %q", disp)
	}
	var report SpendingReportExport
	if err := json.Unmarshal(jsonBody, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.Items == nil || report.Summary.ByCategory == nil || report.Summary.ByTag == nil {
		t.Errorf("expected non-null empty slices in empty report: %+v", report)
	}
	if report.Filters.Period != "all_time" || report.Filters.PeriodLabel != "All Time" {
		t.Errorf("unexpected filters: %+v", report.Filters)
	}
}

func TestSpendingExportPeriodsFiltersFormulaNeutralizationAndFullBackupUnchanged(t *testing.T) {
	ts, sessions, queries, alex, sam, eve, _, _ := setupRefundAPITest(t)
	now := db.NowRFC3339()

	// Create a 3-member group so involved_only distinguishes expenses involving Alex vs not.
	resp, body := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":       "Household",
		"member_ids": []string{sam.ID, eve.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", resp.StatusCode, string(body))
	}
	var grp GroupDetailDTO
	if err := json.Unmarshal(body, &grp); err != nil {
		t.Fatalf("decode group: %v", err)
	}
	gid := grp.ID

	// Add a formula-like category name directly so legacy categories are covered in CSV neutralization.
	if _, err := queries.UpdateGroupDetails(context.Background(), sqlc.UpdateGroupDetailsParams{
		Name:           grp.Name,
		Icon:           grp.Icon,
		SimplifyDebts:  1,
		CategoriesJson: marshalJSONString(append(grp.Categories, "=EVILCAT"), "[]"),
		ID:             gid,
	}); err != nil {
		t.Fatalf("update group categories: %v", err)
	}

	postExp := func(actor string, payload map[string]any) ExpenseDetailDTO {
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

	postRef := func(expID string, payload map[string]any) RefundDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodPost, "/api/groups/"+gid+"/expenses/"+expID+"/refunds", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create refund status=%d body=%s", r.StatusCode, string(b))
		}
		var out RefundDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode refund: %v", err)
		}
		return out
	}

	// 1. 2025 expense (untagged; only in all_time, referenced by cross-period refund in 2026-12)
	exp2025 := postExp(alex.ID, map[string]any{
		"payee":           "Old Mart",
		"description":     "2025 Supplies",
		"category":        "Groceries",
		"expense_date":    "2025-11-10",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 1000, sam.ID: 1000},
	})

	// 2. 2026-Q1 expense (in year=2026 and all_time, not Q4 or Dec)
	expQ1 := postExp(alex.ID, map[string]any{
		"payee":           "Winter Utility",
		"description":     "Jan Electric",
		"category":        "Utilities",
		"expense_date":    "2026-01-15",
		"amount_minor":    6000,
		"paid_by_user_id": alex.ID,
		"tags":            []string{"bills"},
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 2000, sam.ID: 4000},
	})

	// 3. 2026-10 (Q4, not Dec) expense NOT involving Alex (Sam pays for Sam & Eve; untagged)
	expOctOther := postExp(sam.ID, map[string]any{
		"payee":           "Side Cafe",
		"description":     "Sam and Eve Lunch",
		"category":        "Dining",
		"expense_date":    "2026-10-20",
		"amount_minor":    3000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{sam.ID: 1500, eve.ID: 1500},
	})

	// 4. 2026-12 single-slice category override expense (parent Other, 1 item categorized Groceries; untagged)
	expSingleOverride := postExp(alex.ID, map[string]any{
		"payee":           "Roaster",
		"description":     "Single Slice Override",
		"category":        "Other",
		"expense_date":    "2026-12-02",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Coffee Beans", "amount_minor": 800, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})

	// 5. 2026-12 mixed-category itemized expense (Groceries + Dining, tagged "party")
	expDecMixed := postExp(alex.ID, map[string]any{
		"payee":           "Mega Market",
		"description":     "Mixed Receipt",
		"category":        "Groceries",
		"expense_date":    "2026-12-03",
		"paid_by_user_id": alex.ID,
		"tags":            []string{"party"},
		"split_mode":      "itemized",
		"items": []map[string]any{
			{"name": "Produce", "amount_minor": 600, "quantity": 1, "category": "Groceries", "assigned_user_ids": []string{alex.ID, sam.ID}},
			{"name": "Cake", "amount_minor": 400, "quantity": 1, "category": "Dining", "assigned_user_ids": []string{alex.ID, sam.ID}},
		},
	})

	// 6. 2026-12 FX / multi-currency expense (1000 JPY @ 0.007 manual -> 700 minor USD; untagged)
	expFX := postExp(alex.ID, map[string]any{
		"payee":           "Tokyo Shop",
		"description":     "JPY Purchase",
		"category":        "Shopping",
		"expense_date":    "2026-12-04",
		"amount_minor":    1000,
		"currency":        "JPY",
		"fx_rate":         "0.007",
		"fx_rate_date":    "2026-12-03",
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
	})

	// 7. 2026-12 formula-injection expense (tagged "@tag", "+plus" directly in SQLite)
	expDecFormula := postExp(alex.ID, map[string]any{
		"payee":           "=SUM(1,1)",
		"description":     "+CMD",
		"category":        "=EVILCAT",
		"expense_date":    "2026-12-05",
		"amount_minor":    1000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{alex.ID: 300, sam.ID: 700},
	})
	if _, err := queries.UpdateExpense(context.Background(), sqlc.UpdateExpenseParams{
		Payee:        "=SUM(1,1)",
		Description:  "\t+CMD",
		Icon:         expDecFormula.Icon,
		Category:     "=EVILCAT",
		TagsJson:     marshalJSONString([]string{"@tag", "+plus"}, "[]"),
		MetadataJson: "{}",
		ExpenseDate:  "2026-12-05",
		AmountMinor:  1000,
		Currency:     "USD",
		PaidByUserID: alex.ID,
		SplitMode:    "exact",
		UpdatedAt:    now,
		ID:           expDecFormula.ID,
		GroupID:      gid,
	}); err != nil {
		t.Fatalf("seed formula expense tags: %v", err)
	}

	// 8. Soft-deleted expense in 2026-12 (must never appear in Spending export)
	expDel := postExp(alex.ID, map[string]any{
		"description":     "Deleted December Item",
		"expense_date":    "2026-12-06",
		"amount_minor":    999,
		"paid_by_user_id": alex.ID,
	})
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gid+"/expenses/"+expDel.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete expense status=%d body=%s", r.StatusCode, string(b))
	}

	// 9. Confirmed refund on formula expense in 2026-12 with leading CR note seeded directly
	refDec := postRef(expDecFormula.ID, map[string]any{
		"description":  "-2+3",
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 200,
		"note":         "=HYPERLINK(\"http://evil\")",
	})
	if _, err := queries.UpdateRefundStatusAndMeta(context.Background(), sqlc.UpdateRefundStatusAndMetaParams{
		Status:      "confirmed",
		Description: "-2+3",
		RefundDate:  "2026-12-07",
		Note:        "\r=HYPERLINK(\"http://evil\")",
		UpdatedAt:   now,
		ID:          refDec.ID,
		GroupID:     gid,
	}); err != nil {
		t.Fatalf("seed legacy CR refund note: %v", err)
	}

	// 10. Pending refund on formula expense in 2026-12 (status=pending, excluded from net, included in pending_refunds_minor)
	refPending := postRef(expDecFormula.ID, map[string]any{
		"description":  "Pending Carrier Return",
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 150,
		"note":         "Awaiting bank credit",
	})

	// 11. Soft-deleted refund in 2026-12 (must never appear in Spending export)
	refDel := postRef(expDecFormula.ID, map[string]any{
		"description":  "Deleted December Refund",
		"refund_date":  "2026-12-07",
		"mode":         "proportional",
		"status":       "pending",
		"amount_minor": 50,
	})
	if r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodDelete, "/api/groups/"+gid+"/refunds/"+refDel.ID, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("delete refund status=%d body=%s", r.StatusCode, string(b))
	}

	// 12. Cross-period confirmed refund in 2026-12 linked to 2025-11-10 parent expense (untagged)
	refCrossPeriod := postRef(exp2025.ID, map[string]any{
		"description":  "Cross-Period Refund",
		"refund_date":  "2026-12-09",
		"mode":         "proportional",
		"status":       "confirmed",
		"amount_minor": 400,
		"note":         "Late return",
	})

	// 13. Settlement in 2026-12 for Sam's exact balance to Alex
	// (1000 + 4000 + 400 + 500 + 350 + 700 - 140 - 200 = 6610) stamps settlement_line C1.
	stResp, stBody := doRefundReq(t, ts, sessions, sam.ID, http.MethodPost, "/api/groups/"+gid+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 6610,
		"method":       "venmo",
		"settled_date": "2026-12-08",
	})
	if stResp.StatusCode != http.StatusCreated {
		t.Fatalf("create settlement status=%d body=%s", stResp.StatusCode, string(stBody))
	}

	getJSON := func(qs string) SpendingReportExport {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=json&"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending/export?%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingReportExport
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode SpendingReportExport for %s: %v", qs, err)
		}
		return out
	}

	getSummary := func(qs string) SpendingSummaryDTO {
		t.Helper()
		r, b := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending?include_items=true&"+qs, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET spending?%s status=%d body=%s", qs, r.StatusCode, string(b))
		}
		var out SpendingSummaryDTO
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode SpendingSummaryDTO for %s: %v", qs, err)
		}
		return out
	}

	itemIDs := func(items []SpendingItemDTO) []string {
		ids := make([]string, 0, len(items))
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		slices.Sort(ids)
		return ids
	}

	decIDs := []string{expSingleOverride.ID, expDecMixed.ID, expFX.ID, expDecFormula.ID, refDec.ID, refPending.ID, refCrossPeriod.ID}
	q4AllIDs := append([]string{expOctOther.ID}, decIDs...)
	yearAllIDs := append([]string{expQ1.ID}, q4AllIDs...)
	allTimeIDs := append([]string{exp2025.ID}, yearAllIDs...)

	for _, tc := range []struct {
		name    string
		qs      string
		wantIDs []string
	}{
		{"month 2026-12", "period=month&month=2026-12", decIDs},
		{"quarter 2026-Q4", "period=quarter&quarter=2026-Q4", q4AllIDs},
		{"quarter 2026-Q4 involved_only", "period=quarter&quarter=2026-Q4&involved_only=true", decIDs},
		{"quarter 2026-Q4 my_share", "period=quarter&quarter=2026-Q4&scope=my_share", decIDs},
		{"year 2026", "period=year&year=2026", yearAllIDs},
		{"all_time", "period=all_time", allTimeIDs},
		{"filter category Groceries", "period=year&year=2026&category=Groceries", []string{expSingleOverride.ID, expDecMixed.ID, refCrossPeriod.ID}},
		{"filter tag party", "period=all_time&tag=party", []string{expDecMixed.ID}},
		{"filter untagged Q4", "period=quarter&quarter=2026-Q4&untagged=true", []string{expOctOther.ID, expSingleOverride.ID, expFX.ID, refCrossPeriod.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := getJSON(tc.qs)
			summary := getSummary(tc.qs)

			gotIDs := itemIDs(report.Items)
			wantSorted := slices.Clone(tc.wantIDs)
			slices.Sort(wantSorted)
			if !slices.Equal(gotIDs, wantSorted) {
				t.Errorf("items IDs = %v, want %v", gotIDs, wantSorted)
			}
			if report.Summary.GrossSpendMinor != summary.GrossSpendMinor ||
				report.Summary.ConfirmedRefundsMinor != summary.ConfirmedRefundsMinor ||
				report.Summary.NetSpendMinor != summary.NetSpendMinor ||
				report.Summary.PendingRefundsMinor != summary.PendingRefundsMinor {
				t.Errorf("summary mismatch: report=%+v spending=%+v", report.Summary, summary)
			}
			if !reflect.DeepEqual(report.Summary.ByCategory, summary.ByCategory) {
				t.Errorf("by_category mismatch: report=%+v spending=%+v", report.Summary.ByCategory, summary.ByCategory)
			}
			if !slices.Equal(report.Summary.ByTag, summary.ByTag) {
				t.Errorf("by_tag mismatch: report=%+v spending=%+v", report.Summary.ByTag, summary.ByTag)
			}
			if report.GroupID != gid || report.GroupName != "Household" || report.Currency != "USD" || report.ExportedAt == "" {
				t.Errorf("unexpected report metadata: %+v", report)
			}
			if report.Filters.Period != summary.Period ||
				report.Filters.Scope != summary.Scope ||
				report.Filters.FromDate != summary.FromDate ||
				report.Filters.ToDate != summary.ToDate ||
				report.Filters.Category != summary.ActiveCategory ||
				report.Filters.Tag != summary.ActiveTag ||
				report.Filters.Untagged != summary.ActiveUntagged ||
				report.Filters.InvolvedOnly != summary.InvolvedOnly {
				t.Errorf("filters mismatch: report=%+v spending=%+v", report.Filters, summary)
			}
		})
	}

	// Verify scope=group CSV for month=2026-12: header, single-slice override, FX JPY metadata, pending/cross-period refunds, exclusions, and net reconciliation.
	decGroupSummary := getSummary("period=month&month=2026-12")
	decGroupResp, decGroupBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=month&month=2026-12", nil)
	if decGroupResp.StatusCode != http.StatusOK {
		t.Fatalf("Dec group CSV status=%d body=%s", decGroupResp.StatusCode, string(decGroupBody))
	}
	if strings.Contains(string(decGroupBody), "Deleted December Item") || strings.Contains(string(decGroupBody), "Deleted December Refund") {
		t.Errorf("Spending CSV must exclude soft-deleted expenses and refunds")
	}
	decHeader, decRows := csvRecordsByHeader(t, decGroupBody)
	if !slices.Equal(decHeader, expectedSpendingCSVHeader) {
		t.Fatalf("Dec group CSV header = %v, want %v", decHeader, expectedSpendingCSVHeader)
	}
	if len(decRows) != len(decIDs) {
		t.Fatalf("Dec group CSV rows = %d, want %d", len(decRows), len(decIDs))
	}
	if gotNet := csvNetSpendMinor(t, decRows); gotNet != decGroupSummary.NetSpendMinor {
		t.Errorf("Dec group CSV net = %d, want summary net %d", gotNet, decGroupSummary.NetSpendMinor)
	}
	if decGroupSummary.PendingRefundsMinor != 150 {
		t.Errorf("Dec group pending_refunds_minor = %d, want 150", decGroupSummary.PendingRefundsMinor)
	}
	var sawOverride, sawFX, sawPending, sawCross bool
	for _, row := range decRows {
		switch row["id"] {
		case expSingleOverride.ID:
			sawOverride = true
			if row["category"] != "Other" || row["category_breakdown"] != "Groceries: 8.00" {
				t.Errorf("single-slice override CSV row wrong: category=%q breakdown=%q", row["category"], row["category_breakdown"])
			}
		case expFX.ID:
			sawFX = true
			if row["amount_minor"] != "700" || row["amount"] != "7.00" || row["currency"] != "USD" ||
				row["original_amount_minor"] != "1000" || row["original_amount"] != "1000" ||
				row["original_currency"] != "JPY" || row["fx_rate"] != "0.007" ||
				row["fx_rate_date"] != "2026-12-03" || row["fx_source"] != "manual" {
				t.Errorf("FX JPY CSV row wrong: %+v", row)
			}
		case refPending.ID:
			sawPending = true
			if row["status"] != "pending" || row["amount_minor"] != "150" || row["linked_expense_id"] != expDecFormula.ID {
				t.Errorf("pending refund CSV row wrong: %+v", row)
			}
		case refCrossPeriod.ID:
			sawCross = true
			if row["status"] != "confirmed" || row["amount_minor"] != "400" || row["linked_expense_id"] != exp2025.ID {
				t.Errorf("cross-period refund CSV row wrong: %+v", row)
			}
		}
	}
	if !sawOverride || !sawFX || !sawPending || !sawCross {
		t.Fatalf("missing Dec group CSV rows: override=%t fx=%t pending=%t cross=%t", sawOverride, sawFX, sawPending, sawCross)
	}

	// Verify CSV for quarter=2026-Q4&scope=my_share: filename, header, no settlements, formula neutralization, share vs total, and net reconciliation.
	q4MyShareSummary := getSummary("period=quarter&quarter=2026-Q4&scope=my_share")
	q4Resp, q4Body := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=quarter&quarter=2026-Q4&scope=my_share", nil)
	if q4Resp.StatusCode != http.StatusOK {
		t.Fatalf("Q4 my_share CSV status=%d body=%s", q4Resp.StatusCode, string(q4Body))
	}
	if disp := q4Resp.Header.Get("Content-Disposition"); disp != `attachment; filename="splitledger-household-2026-Q4-my-share.csv"` {
		t.Errorf("Q4 my_share Content-Disposition = %q", disp)
	}
	q4Header, rows := csvRecordsByHeader(t, q4Body)
	if !slices.Equal(q4Header, expectedSpendingCSVHeader) {
		t.Fatalf("Q4 my_share CSV header = %v, want %v", q4Header, expectedSpendingCSVHeader)
	}
	if len(rows) != len(decIDs) {
		t.Fatalf("Q4 my_share CSV row count = %d, want %d", len(rows), len(decIDs))
	}
	if gotNet := csvNetSpendMinor(t, rows); gotNet != q4MyShareSummary.NetSpendMinor {
		t.Errorf("Q4 my_share CSV net = %d, want summary net %d", gotNet, q4MyShareSummary.NetSpendMinor)
	}
	var sawMixed, sawFormula, sawRef, sawOverrideShare bool
	for _, row := range rows {
		switch row["id"] {
		case expSingleOverride.ID:
			sawOverrideShare = true
			if row["amount_minor"] != "400" || row["total_amount_minor"] != "800" || row["category_breakdown"] != "Groceries: 4.00" {
				t.Errorf("single-slice override my_share row wrong: %+v", row)
			}
		case expDecMixed.ID:
			sawMixed = true
			if row["amount_minor"] != "500" || row["amount"] != "5.00" || row["total_amount_minor"] != "1000" || row["total_amount"] != "10.00" {
				t.Errorf("mixed exp amounts wrong: %+v", row)
			}
			if !strings.Contains(row["category_breakdown"], "Groceries:") || !strings.Contains(row["category_breakdown"], "Dining:") {
				t.Errorf("mixed exp category_breakdown missing: %q", row["category_breakdown"])
			}
		case expDecFormula.ID:
			sawFormula = true
			if row["payee"] != "'=SUM(1,1)" {
				t.Errorf("payee not neutralized: %q", row["payee"])
			}
			if row["description"] != "'\t+CMD" {
				t.Errorf("description with leading tab not neutralized: %q", row["description"])
			}
			if row["category"] != "'=EVILCAT" {
				t.Errorf("category not neutralized: %q", row["category"])
			}
			if row["tags"] != "'@tag,+plus" {
				t.Errorf("tags not neutralized: %q", row["tags"])
			}
			if row["amount_minor"] != "300" || row["total_amount_minor"] != "1000" {
				t.Errorf("formula exp share/total wrong: amount=%s total=%s", row["amount_minor"], row["total_amount_minor"])
			}
		case refDec.ID:
			sawRef = true
			if row["description"] != "'-2+3" {
				t.Errorf("refund description not neutralized: %q", row["description"])
			}
			if row["note"] != "'\r=HYPERLINK(\"http://evil\")" {
				t.Errorf("refund note with leading CR not neutralized: %q", row["note"])
			}
			if row["amount_minor"] != "60" || row["total_amount_minor"] != "200" {
				t.Errorf("refund share/total wrong: amount=%s total=%s", row["amount_minor"], row["total_amount_minor"])
			}
			if row["linked_expense_id"] != expDecFormula.ID || row["status"] != "confirmed" {
				t.Errorf("refund link/status wrong: %+v", row)
			}
		}
	}
	if !sawMixed || !sawFormula || !sawRef || !sawOverrideShare {
		t.Fatalf("missing expected Q4 my_share CSV rows: mixed=%t formula=%t ref=%t override=%t", sawMixed, sawFormula, sawRef, sawOverrideShare)
	}

	// Verify category filter on mixed + single-override receipts in my_share exports exact matched slice amounts summing to net_spend_minor.
	catSummary := getSummary("period=month&month=2026-12&scope=my_share&category=Groceries")
	catResp, catBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/spending/export?format=csv&period=month&month=2026-12&scope=my_share&category=Groceries", nil)
	if catResp.StatusCode != http.StatusOK {
		t.Fatalf("mixed category CSV status=%d body=%s", catResp.StatusCode, string(catBody))
	}
	_, catRows := csvRecordsByHeader(t, catBody)
	if len(catRows) != 3 {
		t.Fatalf("Groceries my_share CSV rows = %d, want 3: %+v", len(catRows), catRows)
	}
	if gotNet := csvNetSpendMinor(t, catRows); gotNet != catSummary.NetSpendMinor {
		t.Errorf("Groceries my_share CSV net = %d, want summary net %d", gotNet, catSummary.NetSpendMinor)
	}
	for _, row := range catRows {
		if row["id"] == expDecMixed.ID && (row["amount_minor"] != "300" || row["total_amount_minor"] != "1000") {
			t.Errorf("mixed category my_share CSV mismatch: %+v", row)
		}
		if row["id"] == expSingleOverride.ID && (row["amount_minor"] != "400" || row["total_amount_minor"] != "800") {
			t.Errorf("single override category my_share CSV mismatch: %+v", row)
		}
		if row["id"] == refCrossPeriod.ID && (row["amount_minor"] != "200" || row["total_amount_minor"] != "400") {
			t.Errorf("cross-period Groceries refund my_share CSV mismatch: %+v", row)
		}
	}

	// Verify full lossless /api/groups/{groupId}/export remains untouched (contains settlements, settlement_line, and GroupBackupExport).
	fullCSVResp, fullCSVBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/export?format=csv", nil)
	if fullCSVResp.StatusCode != http.StatusOK {
		t.Fatalf("full CSV status=%d body=%s", fullCSVResp.StatusCode, string(fullCSVBody))
	}
	_, fullRows := csvRecordsByHeader(t, fullCSVBody)
	types := map[string]bool{}
	for _, r := range fullRows {
		types[r["record_type"]] = true
	}
	for _, want := range []string{"expense", "refund", "settlement", "settlement_line"} {
		if !types[want] {
			t.Errorf("full CSV missing record_type %q (got %v)", want, types)
		}
	}

	fullJSONResp, fullJSONBody := doRefundReq(t, ts, sessions, alex.ID, http.MethodGet, "/api/groups/"+gid+"/export?format=json", nil)
	if fullJSONResp.StatusCode != http.StatusOK {
		t.Fatalf("full JSON backup status=%d body=%s", fullJSONResp.StatusCode, string(fullJSONBody))
	}
	var backup GroupBackupExport
	if err := json.Unmarshal(fullJSONBody, &backup); err != nil {
		t.Fatalf("decode full JSON backup: %v", err)
	}
	if backup.SchemaVersion != backupSchemaVersion || len(backup.Settlements) != 1 || len(backup.Expenses) != 8 || len(backup.Refunds) != 4 {
		t.Errorf("unexpected full backup: schema=%d settlements=%d expenses=%d refunds=%d", backup.SchemaVersion, len(backup.Settlements), len(backup.Expenses), len(backup.Refunds))
	}
}
