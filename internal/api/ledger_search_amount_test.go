package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
)

func TestLedgerSearchByAmount(t *testing.T) {
	h := newTestHarness(t, "development", true, auth.OAuthConfig{})
	g := mustCreateGroup(t, h, "Search By Amount", []string{"sam@example.com"}, true, h.alex.ID)

	alexCookie := h.sessionCookie(t, h.alex.ID)
	samCookie := h.sessionCookie(t, h.sam.ID)

	// Cycle 1 (settled):
	// SettledStay: $200.00 split equally ($100 each).
	settledStay := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "SettledStay",
		"expense_date":    "2026-12-01",
		"amount_minor":    20000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	// SettledCredit: $33.40 refund on SettledStay received by Alex.
	rec := h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, settledStay.ID), map[string]any{
		"description":         "SettledCredit",
		"refund_date":         "2026-12-02",
		"amount_minor":        3340,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create settled refund = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	// Close Cycle 1: Sam pays Alex $83.30 via venmo.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 8330,
		"method":       "venmo",
		"note":         "Cycle 1 close",
		"settled_date": "2026-12-03",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create C1 settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	// Open cycle:
	// Edit SettledStay $200.00 -> $150.00, creating an open adjustment with delta_minor = -2500 for Alex.
	rec = h.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", g.ID, settledStay.ID), map[string]any{
		"amount_minor": 15000,
	}, alexCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch SettledStay = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	// Open expense: $25.00.
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Coffee",
		"expense_date":    "2026-12-10",
		"amount_minor":    2500,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	// Open expense: $4,250.00.
	retreat := mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "Retreat",
		"expense_date":    "2026-12-11",
		"amount_minor":    425000,
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	// Open FX expense: ¥5,000 JPY converted to $35.00 USD.
	mustCreateExpense(t, h, g.ID, h.alex.ID, map[string]any{
		"description":     "TokyoRamen",
		"expense_date":    "2026-12-12",
		"amount_minor":    5000,
		"currency":        "JPY",
		"fx_rate":         "0.007",
		"fx_rate_date":    "2026-12-12",
		"paid_by_user_id": h.alex.ID,
		"split_mode":      "equal",
		"participants":    []string{h.alex.ID, h.sam.ID},
	})
	// Open refund: $17.80 on Retreat.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", g.ID, retreat.ID), map[string]any{
		"description":         "OpenRefund",
		"refund_date":         "2026-12-13",
		"amount_minor":        1780,
		"received_by_user_id": h.alex.ID,
		"mode":                "proportional",
		"status":              "confirmed",
	}, alexCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create open refund = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	// Open partial settlement: Sam pays Alex $64.55 via zelle.
	rec = h.doJSON(t, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", g.ID), map[string]any{
		"from_user_id": h.sam.ID,
		"to_user_id":   h.alex.ID,
		"amount_minor": 6455,
		"method":       "zelle",
		"note":         "Partial open settle",
		"settled_date": "2026-12-14",
	}, samCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create open settlement = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}

	queryLedger := func(q string) api.LedgerResponse {
		t.Helper()
		endpoint := fmt.Sprintf("/api/groups/%s/ledger?include_settled=true&q=%s", g.ID, url.QueryEscape(q))
		r := h.doJSON(t, http.MethodGet, endpoint, nil, alexCookie)
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 (body=%s)", endpoint, r.Code, r.Body.String())
		}
		var out api.LedgerResponse
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode ledger for q=%q: %v", q, err)
		}
		return out
	}

	unfiltered := queryLedger("")

	hasOpenExp := func(l api.LedgerResponse, desc string) bool {
		for _, e := range l.OpenExpenses {
			if e.Description == desc {
				return true
			}
		}
		return false
	}
	hasSettledExp := func(l api.LedgerResponse, desc string) bool {
		for _, e := range l.SettledItems {
			if e.Description == desc {
				return true
			}
		}
		return false
	}
	hasOpenRefund := func(l api.LedgerResponse, desc string) bool {
		for _, r := range l.OpenRefunds {
			if r.Description == desc {
				return true
			}
		}
		return false
	}
	hasSettledRefund := func(l api.LedgerResponse, desc string) bool {
		for _, r := range l.SettledRefunds {
			if r.Description == desc {
				return true
			}
		}
		return false
	}
	hasOpenAdj := func(l api.LedgerResponse, desc string) bool {
		for _, a := range l.OpenAdjustments {
			if a.Description == desc {
				return true
			}
		}
		return false
	}
	hasOpenSt := func(l api.LedgerResponse, amt int64) bool {
		for _, s := range l.OpenSettlements {
			if s.AmountMinor == amt {
				return true
			}
		}
		return false
	}
	hasSettledSt := func(l api.LedgerResponse, amt int64) bool {
		for _, s := range l.SettledSettlements {
			if s.AmountMinor == amt {
				return true
			}
		}
		return false
	}

	cases := []struct {
		query string
		check func(t *testing.T, l api.LedgerResponse)
	}{
		{
			query: "25",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Coffee") || !hasOpenExp(l, "Retreat") {
					t.Errorf("q=25 open_expenses = %+v, want Coffee and Retreat", l.OpenExpenses)
				}
				if !hasOpenAdj(l, "SettledStay") {
					t.Errorf("q=25 should match negative -2500 adjustment delta on SettledStay, got %+v", l.OpenAdjustments)
				}
				if hasOpenExp(l, "TokyoRamen") {
					t.Errorf("q=25 should not match TokyoRamen")
				}
			},
		},
		{
			query: "25.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Coffee") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=25.00 open_expenses = %+v, want only Coffee", l.OpenExpenses)
				}
				if !hasOpenAdj(l, "SettledStay") {
					t.Errorf("q=25.00 should match -2500 adjustment delta, got %+v", l.OpenAdjustments)
				}
			},
		},
		{
			query: "$25",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Coffee") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=$25 open_expenses = %+v, want only Coffee", l.OpenExpenses)
				}
				if !hasOpenAdj(l, "SettledStay") {
					t.Errorf("q=$25 should match -2500 adjustment delta, got %+v", l.OpenAdjustments)
				}
			},
		},
		{
			query: "$25.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Coffee") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=$25.00 open_expenses = %+v, want only Coffee", l.OpenExpenses)
				}
				if !hasOpenAdj(l, "SettledStay") {
					t.Errorf("q=$25.00 should match -2500 adjustment delta, got %+v", l.OpenAdjustments)
				}
			},
		},
		{
			query: "4250",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Retreat") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=4250 open_expenses = %+v, want only Retreat", l.OpenExpenses)
				}
			},
		},
		{
			query: "4,250",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Retreat") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=4,250 open_expenses = %+v, want only Retreat", l.OpenExpenses)
				}
			},
		},
		{
			query: "$4,250.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Retreat") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=$4,250.00 open_expenses = %+v, want only Retreat", l.OpenExpenses)
				}
			},
		},
		{
			query: "$4250.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "Retreat") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=$4250.00 open_expenses = %+v, want only Retreat", l.OpenExpenses)
				}
			},
		},
		{
			query: "¥5000",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "TokyoRamen") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=¥5000 open_expenses = %+v, want only TokyoRamen", l.OpenExpenses)
				}
			},
		},
		{
			query: "¥5,000",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "TokyoRamen") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=¥5,000 open_expenses = %+v, want only TokyoRamen", l.OpenExpenses)
				}
			},
		},
		{
			query: "$35.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "TokyoRamen") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=$35.00 open_expenses = %+v, want only TokyoRamen (converted USD)", l.OpenExpenses)
				}
			},
		},
		{
			query: "$200.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasSettledExp(l, "SettledStay") || len(l.SettledItems) != 1 {
					t.Errorf("q=$200.00 settled_items = %+v, want only SettledStay", l.SettledItems)
				}
				if !hasOpenAdj(l, "SettledStay") {
					t.Errorf("q=$200.00 should match baseline_total_minor on SettledStay adjustment")
				}
			},
		},
		{
			query: "150.00",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenAdj(l, "SettledStay") || len(l.OpenAdjustments) != 1 {
					t.Errorf("q=150.00 open_adjustments = %+v, want SettledStay", l.OpenAdjustments)
				}
			},
		},
		{
			query: "$17.80",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenRefund(l, "OpenRefund") || len(l.OpenRefunds) != 1 {
					t.Errorf("q=$17.80 open_refunds = %+v, want only OpenRefund", l.OpenRefunds)
				}
			},
		},
		{
			query: "33.40",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasSettledRefund(l, "SettledCredit") || len(l.SettledRefunds) != 1 {
					t.Errorf("q=33.40 settled_refunds = %+v, want only SettledCredit", l.SettledRefunds)
				}
			},
		},
		{
			query: "$64.55",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenSt(l, 6455) || len(l.OpenSettlements) != 1 {
					t.Errorf("q=$64.55 open_settlements = %+v, want only 6455", l.OpenSettlements)
				}
			},
		},
		{
			query: "83.30",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasSettledSt(l, 8330) || len(l.SettledSettlements) != 1 {
					t.Errorf("q=83.30 settled_settlements = %+v, want only 8330", l.SettledSettlements)
				}
			},
		},
		{
			query: "999.99",
			check: func(t *testing.T, l api.LedgerResponse) {
				if len(l.OpenExpenses) != 0 || len(l.SettledItems) != 0 ||
					len(l.OpenRefunds) != 0 || len(l.SettledRefunds) != 0 ||
					len(l.OpenAdjustments) != 0 || len(l.SettledAdjustments) != 0 ||
					len(l.OpenSettlements) != 0 || len(l.SettledSettlements) != 0 {
					t.Errorf("q=999.99 should match nothing, got open=%d/%d/%d/%d settled=%d/%d/%d/%d",
						len(l.OpenExpenses), len(l.OpenRefunds), len(l.OpenAdjustments), len(l.OpenSettlements),
						len(l.SettledItems), len(l.SettledRefunds), len(l.SettledAdjustments), len(l.SettledSettlements))
				}
			},
		},
		{
			query: "tokyo",
			check: func(t *testing.T, l api.LedgerResponse) {
				if !hasOpenExp(l, "TokyoRamen") || len(l.OpenExpenses) != 1 {
					t.Errorf("q=tokyo open_expenses = %+v, want only TokyoRamen", l.OpenExpenses)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run("q="+tc.query, func(t *testing.T) {
			res := queryLedger(tc.query)
			if res.OpenCycleNetMinor != unfiltered.OpenCycleNetMinor {
				t.Errorf("OpenCycleNetMinor = %d, want unfiltered %d", res.OpenCycleNetMinor, unfiltered.OpenCycleNetMinor)
			}
			tc.check(t, res)
		})
	}
}
