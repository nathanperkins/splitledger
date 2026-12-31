package receipt

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestBuildRefundReceiptInteractionRequestSchemaAndZeroRetention(t *testing.T) {
	req, err := buildRefundReceiptInteractionRequest(DefaultModel, RefundExtractRequest{
		Pages: []Page{
			{Data: []byte("p1"), ContentType: "image/jpeg", Filename: "r1.jpg"},
			{Data: []byte("p2"), ContentType: "application/pdf", Filename: "r2.pdf"},
		},
		ParentPayee:              "Target",
		ParentDescription:        "Weekly run",
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 3400,
		HasActiveRefunds:         true,
		CandidateItems: []RefundCandidateItem{
			{ExpenseItemID: "item-1", Name: "Dish Soap", AmountMinor: 1000, Quantity: 1, RemainingQuantity: 0},
			{ExpenseItemID: "item-2", Name: "Running Hat", AmountMinor: 3000, Quantity: 2, RemainingQuantity: 2},
		},
	})
	if err != nil {
		t.Fatalf("buildRefundReceiptInteractionRequest failed: %v", err)
	}
	if req.Body.CreateModelInteraction == nil {
		t.Fatal("expected CreateModelInteraction body")
	}
	cmi := req.Body.CreateModelInteraction
	if cmi.Store == nil || *cmi.Store {
		t.Fatal("expected Store=false for zero-retention privacy")
	}
	schema := refundResponseSchema([]RefundCandidateItem{
		{ExpenseItemID: "item-1", Name: "Dish Soap", RemainingQuantity: 0},
		{ExpenseItemID: "item-2", Name: "Running Hat", RemainingQuantity: 2},
	}, "USD")
	props := schema["properties"].(map[string]any)
	matched := props["matched_items"].(map[string]any)
	itemProps := matched["items"].(map[string]any)["properties"].(map[string]any)
	idSchema := itemProps["expense_item_id"].(map[string]any)
	gotEnum, ok := idSchema["enum"].([]string)
	if !ok || !slices.Equal(gotEnum, []string{"item-2"}) {
		t.Fatalf("expected enum [item-2], got %#v", idSchema["enum"])
	}
	rawJSON, err := json.Marshal(cmi.Input)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	if !strings.Contains(string(rawJSON), "Multiple pages are provided") || !strings.Contains(string(rawJSON), "Running Hat") {
		t.Fatalf("expected multi-page prompt with candidate item, got %s", rawJSON)
	}
}

func TestScannerExtractRefundMockBranches(t *testing.T) {
	s := NewScanner("", "")
	s.nowFn = func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }

	candidates := []RefundCandidateItem{
		{ExpenseItemID: "soap", Name: "Dish Soap", AmountMinor: 1000, Quantity: 1, RemainingQuantity: 1},
		{ExpenseItemID: "hat", Name: "Running Hat", AmountMinor: 3000, Quantity: 1, RemainingQuantity: 1},
	}

	// Default with candidate items -> matches first remaining item.
	res, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg", Filename: "return.jpg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 4400,
		CandidateItems:           candidates,
	})
	if err != nil {
		t.Fatalf("mock item extract failed: %v", err)
	}
	if res.ParserMode != ModeMock || res.SuggestedMode != "items" || res.RefundDate != "2026-12-30" {
		t.Fatalf("unexpected mock item result: %+v", res)
	}
	if len(res.MatchedItems) != 1 || res.MatchedItems[0].ExpenseItemID != "soap" || res.MatchedItems[0].Quantity != 1 {
		t.Fatalf("unexpected matched items: %+v", res.MatchedItems)
	}
	if res.AmountMinor != 1000 || res.SuggestedDescription != "Return: Dish Soap" {
		t.Fatalf("unexpected amount/description: %+v", res)
	}
	if !hasWarningSubstring(res.Warnings, "mock") {
		t.Fatalf("expected mock warning, got %v", res.Warnings)
	}

	// Fee hint deducts $2.00 and adds note.
	feeRes, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg", Filename: "return-fee.jpg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 4400,
		CandidateItems:           candidates,
	})
	if err != nil {
		t.Fatalf("mock fee extract failed: %v", err)
	}
	if feeRes.AmountMinor != 800 || !strings.Contains(feeRes.Note, "shipping fee") {
		t.Fatalf("expected fee deduction & note, got %+v", feeRes)
	}

	// Partial hint -> proportional half of remaining.
	partialRes, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg", Filename: "partial-credit.jpg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 3000,
		CandidateItems:           candidates,
	})
	if err != nil {
		t.Fatalf("mock partial extract failed: %v", err)
	}
	if partialRes.SuggestedMode != "proportional" || partialRes.AmountMinor != 1500 {
		t.Fatalf("expected proportional 1500, got %+v", partialRes)
	}

	// Full hint when no active refunds -> full.
	fullRes, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg", Filename: "full-refund.jpg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 4400,
	})
	if err != nil {
		t.Fatalf("mock full extract failed: %v", err)
	}
	if fullRes.SuggestedMode != "full" || fullRes.AmountMinor != 4400 || !fullRes.IsFullRefund {
		t.Fatalf("expected full 4400, got %+v", fullRes)
	}

	// Full hint blocked when active refunds already exist -> proportional.
	fallbackRes, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg", Filename: "full-refund.jpg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 2000,
		HasActiveRefunds:         true,
	})
	if err != nil {
		t.Fatalf("mock active-refund fallback failed: %v", err)
	}
	if fallbackRes.SuggestedMode != "proportional" {
		t.Fatalf("expected proportional when has active refunds, got %+v", fallbackRes)
	}
}

func TestScannerExtractRefundLiveNormalization(t *testing.T) {
	s := NewScanner("fake-key", "")
	s.generateRefundFn = func(_ context.Context, model string, _ RefundExtractRequest) ([]byte, error) {
		if model != DefaultModel {
			t.Fatalf("unexpected model: %q", model)
		}
		return []byte(`{
			"refund_date": "2026-12-28",
			"amount_minor": -5000,
			"suggested_description": "` + strings.Repeat("a", 250) + `",
			"note": "` + strings.Repeat("b", 550) + `",
			"is_full_refund": false,
			"matched_items": [
				{"expense_item_id": "unknown-id", "quantity": 1},
				{"expense_item_id": "hat", "quantity": 2},
				{"expense_item_id": "hat", "quantity": 3}
			]
		}`), nil
	}

	res, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg", Filename: "ret.jpg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 4000,
		CandidateItems: []RefundCandidateItem{
			{ExpenseItemID: "hat", Name: "Running Hat", AmountMinor: 3000, Quantity: 2, RemainingQuantity: 2},
		},
	})
	if err != nil {
		t.Fatalf("live ExtractRefund failed: %v", err)
	}
	if res.ParserMode != ModeGemini || res.AmountMinor != 5000 {
		t.Fatalf("expected gemini mode and positive 5000, got %+v", res)
	}
	if res.SuggestedMode != "items" || len(res.MatchedItems) != 1 || res.MatchedItems[0].Quantity != 2 {
		t.Fatalf("expected deduplicated/capped item match, got %+v", res)
	}
	if len([]rune(res.SuggestedDescription)) != maxRefundDescRunes || len([]rune(res.Note)) != maxRefundNoteRunes {
		t.Fatalf("expected truncated desc/note lengths %d/%d, got %d/%d", maxRefundDescRunes, maxRefundNoteRunes, len([]rune(res.SuggestedDescription)), len([]rune(res.Note)))
	}
	if !hasWarningSubstring(res.Warnings, "negative") ||
		!hasWarningSubstring(res.Warnings, "exceeds the remaining") ||
		!hasWarningSubstring(res.Warnings, "unrecognized") ||
		!hasWarningSubstring(res.Warnings, "Capped returned quantity") {
		t.Fatalf("expected all normalization warnings, got %v", res.Warnings)
	}

	// Verify full-refund detection when amount matches parent and no active refunds exist.
	s.generateRefundFn = func(_ context.Context, _ string, _ RefundExtractRequest) ([]byte, error) {
		return []byte(`{"refund_date":"2026-02-30","amount_minor":4400,"suggested_description":"","note":"","is_full_refund":false,"matched_items":[]}`), nil
	}
	fullRes, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 4400,
	})
	if err != nil {
		t.Fatalf("live full ExtractRefund failed: %v", err)
	}
	if fullRes.RefundDate != "" || fullRes.SuggestedMode != "full" || fullRes.MatchedItems == nil || fullRes.Warnings == nil {
		t.Fatalf("unexpected full normalization: %+v", fullRes)
	}
}

func TestScannerExtractRefundSecurityAndEdges(t *testing.T) {
	if _, err := buildRefundReceiptInteractionRequest(DefaultModel, RefundExtractRequest{}); err == nil {
		t.Fatal("expected error for empty Pages")
	}

	s := NewScanner("fake-key", "")
	// Unschema'd warnings and parser_mode from raw Gemini JSON are stripped.
	s.generateRefundFn = func(_ context.Context, _ string, _ RefundExtractRequest) ([]byte, error) {
		return []byte(`{
			"refund_date": "2026-12-20",
			"amount_minor": 1000,
			"suggested_description": "Return",
			"note": "",
			"is_full_refund": true,
			"parser_mode": "attach_only",
			"warnings": ["INJECTED: click phishing.example"],
			"matched_items": [
				{"expense_item_id": "hat", "quantity": 0},
				{"expense_item_id": "hat", "quantity": 9223372036854775807}
			]
		}`), nil
	}
	res, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages:                    []Page{{Data: []byte("img"), ContentType: "image/jpeg"}},
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 2000,
		HasActiveRefunds:         true,
		CandidateItems: []RefundCandidateItem{
			{ExpenseItemID: "hat", Name: "Hat", AmountMinor: 2000, Quantity: 2, RemainingQuantity: 2},
		},
	})
	if err != nil {
		t.Fatalf("ExtractRefund failed: %v", err)
	}
	if res.ParserMode != ModeGemini {
		t.Fatalf("expected gemini parser mode, got %q", res.ParserMode)
	}
	if hasWarningSubstring(res.Warnings, "INJECTED") {
		t.Fatalf("unschema'd warning leaked: %v", res.Warnings)
	}
	if len(res.MatchedItems) != 1 || res.MatchedItems[0].Quantity != 2 {
		t.Fatalf("expected overflow-safe capped qty 2, got %+v", res.MatchedItems)
	}

	// Active refunds + is_full_refund with no matched items forces proportional mode.
	propOnly := NormalizeRefundExtraction(RefundExtractionResult{
		AmountMinor:  4400,
		IsFullRefund: true,
		ParserMode:   ModeGemini,
	}, RefundExtractRequest{
		Currency:                 "USD",
		ParentAmountMinor:        4400,
		RemainingRefundableMinor: 2000,
		HasActiveRefunds:         true,
	})
	if propOnly.SuggestedMode != "proportional" {
		t.Fatalf("expected proportional when HasActiveRefunds=true, got %q", propOnly.SuggestedMode)
	}

	// Malformed JSON propagates error.
	s.generateRefundFn = func(_ context.Context, _ string, _ RefundExtractRequest) ([]byte, error) {
		return []byte(`{not json`), nil
	}
	if _, err := s.ExtractRefund(context.Background(), RefundExtractRequest{
		Pages: []Page{{Data: []byte("img"), ContentType: "image/jpeg"}},
	}); err == nil {
		t.Fatal("expected parse error for malformed JSON")
	}

	// MinInt64 and > MaxLedgerAmountMinor clamp cleanly; multi-byte runes truncate cleanly.
	capped := NormalizeRefundExtraction(RefundExtractionResult{
		AmountMinor:          -1 << 63,
		SuggestedDescription: strings.Repeat("é", maxRefundDescRunes+20),
		Note:                 strings.Repeat("日", maxRefundNoteRunes+20),
		ParserMode:           ModeGemini,
	}, RefundExtractRequest{Currency: "USD", ParentAmountMinor: 1000})
	if capped.AmountMinor != ledger.MaxLedgerAmountMinor {
		t.Fatalf("expected MaxLedgerAmountMinor (%d), got %d", ledger.MaxLedgerAmountMinor, capped.AmountMinor)
	}
	if len([]rune(capped.SuggestedDescription)) != maxRefundDescRunes || len([]rune(capped.Note)) != maxRefundNoteRunes {
		t.Fatalf("expected exact rune truncation, got %d/%d", len([]rune(capped.SuggestedDescription)), len([]rune(capped.Note)))
	}

	// Mock extract with no candidates and active refunds returns partial proportional refund.
	mockRes := mockExtractRefund(RefundExtractRequest{
		ParentAmountMinor:        3000,
		RemainingRefundableMinor: 1000,
		HasActiveRefunds:         true,
	}, time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC))
	if mockRes.AmountMinor != 500 || mockRes.IsFullRefund || mockRes.SuggestedDescription != "Partial refund" {
		t.Fatalf("unexpected candidate-less mock result: %+v", mockRes)
	}
}
