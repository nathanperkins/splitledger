package receipt

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func TestScannerDefaultModelAndMode(t *testing.T) {
	mock := NewScanner("", "")
	if mock.Model() != "gemini-3.5-flash-lite" {
		t.Fatalf("default model = %q, want gemini-3.5-flash-lite", mock.Model())
	}
	if mock.Mode() != ModeMock {
		t.Fatalf("empty key mode = %q, want %q", mock.Mode(), ModeMock)
	}

	live := NewScanner("test-key", "  ")
	if live.Model() != "gemini-3.5-flash-lite" {
		t.Fatalf("blank model = %q, want gemini-3.5-flash-lite", live.Model())
	}
	if live.Mode() != ModeGemini {
		t.Fatalf("configured key mode = %q, want %q", live.Mode(), ModeGemini)
	}

	custom := NewScanner("test-key", "gemini-flash-lite-latest")
	if custom.Model() != "gemini-flash-lite-latest" {
		t.Fatalf("custom model = %q, want gemini-flash-lite-latest", custom.Model())
	}
}

func TestScannerMockExtractionDinnerRamenAndMismatchHint(t *testing.T) {
	s := NewScanner("", "")
	s.nowFn = func() time.Time { return time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC) }

	res, err := s.Extract(context.Background(), ExtractRequest{
		Data:            []byte{0xff, 0xd8, 0xff},
		ContentType:     "image/jpeg",
		Filename:        "target-receipt.jpg",
		MerchantHistory: map[string][]string{"target": {"household", "essentials"}},
	})
	if err != nil {
		t.Fatalf("mock Extract failed: %v", err)
	}
	if res.ParserMode != ModeMock {
		t.Fatalf("parser_mode = %q, want mock", res.ParserMode)
	}
	if res.Merchant != "Target" || res.Date != "2026-12-24" {
		t.Fatalf("unexpected merchant/date: %q %q", res.Merchant, res.Date)
	}
	if len(res.Items) != 2 || res.TaxMinor != 400 || res.TipMinor != 0 || res.TotalMinor != 4400 {
		t.Fatalf("unexpected mock items/totals: %+v", res)
	}
	if !slices.Contains(res.SuggestedTags, "essentials") || !slices.Contains(res.SuggestedTags, "groceries") {
		t.Fatalf("expected merged tags, got %v", res.SuggestedTags)
	}
	if !hasWarningSubstring(res.Warnings, "mock") {
		t.Fatalf("expected mock warning, got %v", res.Warnings)
	}
	if hasWarningSubstring(res.Warnings, "differ from printed total") {
		t.Fatalf("did not expect mismatch warning for target-receipt.jpg, got %v", res.Warnings)
	}

	mismatch, err := s.Extract(context.Background(), ExtractRequest{
		Data:        []byte{0xff, 0xd8, 0xff},
		ContentType: "image/jpeg",
		Filename:    "target-mismatch.jpg",
	})
	if err != nil {
		t.Fatalf("mock mismatch Extract failed: %v", err)
	}
	if !hasWarningSubstring(mismatch.Warnings, "$2.00") || !hasWarningSubstring(mismatch.Warnings, "differ from printed total") {
		t.Fatalf("expected $2.00 mismatch warning, got %v", mismatch.Warnings)
	}

	dinner, err := s.Extract(context.Background(), ExtractRequest{
		Data:        []byte{0xff, 0xd8, 0xff},
		ContentType: "image/jpeg",
		Filename:    "dinner-ramen.jpg",
	})
	if err != nil {
		t.Fatalf("mock dinner Extract failed: %v", err)
	}
	if dinner.Merchant != "Ramen House" || dinner.TotalMinor != 7500 || dinner.TaxMinor != 500 || dinner.TipMinor != 1000 {
		t.Fatalf("unexpected dinner mock result: %+v", dinner)
	}

	dinnerMismatch, err := s.Extract(context.Background(), ExtractRequest{
		Data:        []byte{0xff, 0xd8, 0xff},
		ContentType: "image/jpeg",
		Filename:    "ramen-mismatch.jpg",
	})
	if err != nil {
		t.Fatalf("mock ramen mismatch Extract failed: %v", err)
	}
	if dinnerMismatch.TotalMinor != 7700 || !hasWarningSubstring(dinnerMismatch.Warnings, "$2.00") {
		t.Fatalf("expected ramen mismatch $77.00 / $2.00 warning, got %+v", dinnerMismatch)
	}
}

func TestScannerLiveGeminiSanitizationTagMergeAndMismatch(t *testing.T) {
	s := NewScanner("fake-api-key", "")
	var gotModel string
	s.generateFn = func(_ context.Context, model string, _ ExtractRequest) ([]byte, error) {
		gotModel = model
		return []byte(`{
			"merchant": "  Mensho Tokyo  ",
			"date": "2026-02-30",
			"icon": "",
			"suggested_tags": ["#Dining", "Ramen"],
			"items": [
				{"name": "Tori Paitan", "amount_minor": 4000, "quantity": 0},
				{"name": "Coupon", "amount_minor": -500, "quantity": 1},
				{"name": "", "amount_minor": 2000, "quantity": 2},
				{"name": "", "amount_minor": 0, "quantity": 1}
			],
			"tax_minor": 500,
			"tip_minor": 1000,
			"total_minor": 7700
		}`), nil
	}

	res, err := s.Extract(context.Background(), ExtractRequest{
		Data:            []byte("img"),
		ContentType:     "image/jpeg",
		MerchantHistory: map[string][]string{"mensho tokyo": {"sf", "ramen"}},
	})
	if err != nil {
		t.Fatalf("live Extract failed: %v", err)
	}
	if gotModel != "gemini-3.5-flash-lite" {
		t.Fatalf("model passed to Gemini = %q, want gemini-3.5-flash-lite", gotModel)
	}
	if res.ParserMode != ModeGemini {
		t.Fatalf("parser_mode = %q, want gemini", res.ParserMode)
	}
	if res.Merchant != "Mensho Tokyo" {
		t.Fatalf("merchant = %q, want Mensho Tokyo", res.Merchant)
	}
	if res.Date != "" {
		t.Fatalf("invalid date 2026-02-30 should be cleared, got %q", res.Date)
	}
	if res.Icon != "🍽️" {
		t.Fatalf("icon = %q, want 🍽️ from ledger.SuggestTags", res.Icon)
	}
	// History tags ("sf", "ramen") preserved ahead of Gemini tags ("dining").
	wantTags := []string{"sf", "ramen", "dining"}
	if !slices.Equal(res.SuggestedTags, wantTags) {
		t.Fatalf("suggested_tags = %v, want %v", res.SuggestedTags, wantTags)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items len = %d, want 2 (got %+v)", len(res.Items), res.Items)
	}
	if res.Items[0].Quantity != 1 || res.Items[1].Name != "Item" || res.Items[1].Quantity != 2 {
		t.Fatalf("unexpected sanitized items: %+v", res.Items)
	}
	if !hasWarningSubstring(res.Warnings, "negative line item") {
		t.Fatalf("expected negative item warning, got %v", res.Warnings)
	}
	if !hasWarningSubstring(res.Warnings, "$2.00") || !hasWarningSubstring(res.Warnings, "$75.00") || !hasWarningSubstring(res.Warnings, "$77.00") {
		t.Fatalf("expected $2.00 mismatch warning, got %v", res.Warnings)
	}

	// Ensure NormalizeAndCheck is idempotent.
	again := NormalizeAndCheck(res, map[string][]string{"mensho tokyo": {"sf", "ramen"}})
	if len(again.Warnings) != len(res.Warnings) {
		t.Fatalf("NormalizeAndCheck duplicated warnings: before=%v after=%v", res.Warnings, again.Warnings)
	}
}

func TestScannerOverflowBoundsStringCapsAndHistoryTagPriority(t *testing.T) {
	longMerchant := strings.Repeat("é", 150) // 300 UTF-8 bytes
	longItem := strings.Repeat("🍜", 80)      // 320 UTF-8 bytes
	longIcon := strings.Repeat("🧾", 15)      // 60 UTF-8 bytes
	longTag := strings.Repeat("t", 100)

	res := NormalizeAndCheck(ExtractionResult{
		Merchant:      longMerchant,
		Date:          "2026-12-20",
		Icon:          longIcon,
		SuggestedTags: []string{"llm1", "llm2", "llm3", longTag},
		Items: []LineItem{
			{Name: longItem, AmountMinor: math.MaxInt64, Quantity: 50000},
			{Name: "Second", AmountMinor: ledger.MaxLedgerAmountMinor, Quantity: 2},
		},
		TaxMinor:   ledger.MaxLedgerAmountMinor + 10,
		TipMinor:   ledger.MaxLedgerAmountMinor + 20,
		TotalMinor: 0,
		ParserMode: ModeGemini,
	}, map[string][]string{
		strings.ToLower(truncateUTF8Bytes(longMerchant, maxMerchantLen)): {"hist1", "hist2", "hist3"},
	})

	if len(res.Merchant) > maxMerchantLen || !utf8.ValidString(res.Merchant) {
		t.Fatalf("merchant not safely truncated: len=%d valid=%t", len(res.Merchant), utf8.ValidString(res.Merchant))
	}
	if len(res.Items[0].Name) > maxItemNameLen || !utf8.ValidString(res.Items[0].Name) {
		t.Fatalf("item name not safely truncated: len=%d valid=%t", len(res.Items[0].Name), utf8.ValidString(res.Items[0].Name))
	}
	if len(res.Icon) > maxIconBytes || !utf8.ValidString(res.Icon) {
		t.Fatalf("icon not safely truncated: len=%d valid=%t", len(res.Icon), utf8.ValidString(res.Icon))
	}
	if res.Items[0].AmountMinor != ledger.MaxLedgerAmountMinor || res.Items[0].Quantity != maxItemQuantity {
		t.Fatalf("item 0 not capped: %+v", res.Items[0])
	}
	if res.TaxMinor != ledger.MaxLedgerAmountMinor || res.TipMinor != ledger.MaxLedgerAmountMinor || res.TotalMinor != ledger.MaxLedgerAmountMinor {
		t.Fatalf("totals not capped safely: tax=%d tip=%d total=%d", res.TaxMinor, res.TipMinor, res.TotalMinor)
	}
	if !hasWarningSubstring(res.Warnings, "exceeds maximum ledger limit") {
		t.Fatalf("expected overflow warning, got %v", res.Warnings)
	}
	if !hasWarningSubstring(res.Warnings, "quantity exceeded") {
		t.Fatalf("expected quantity cap warning, got %v", res.Warnings)
	}
	wantTags := []string{"hist1", "hist2", "hist3", "llm1", "llm2"}
	if !slices.Equal(res.SuggestedTags, wantTags) {
		t.Fatalf("history tags should take priority up to 5: got %v want %v", res.SuggestedTags, wantTags)
	}
}

func TestScannerBadJSONAndNegativeTotals(t *testing.T) {
	s := NewScanner("fake-api-key", "")
	s.generateFn = func(_ context.Context, _ string, _ ExtractRequest) ([]byte, error) {
		return []byte(`{not json`), nil
	}
	if _, err := s.Extract(context.Background(), ExtractRequest{Data: []byte("img"), ContentType: "image/jpeg"}); err == nil {
		t.Fatal("expected error for malformed Gemini JSON")
	}

	s.generateFn = func(_ context.Context, _ string, _ ExtractRequest) ([]byte, error) {
		return nil, errors.New("upstream unavailable")
	}
	if _, err := s.Extract(context.Background(), ExtractRequest{Data: []byte("img"), ContentType: "image/jpeg"}); err == nil || !strings.Contains(err.Error(), "upstream unavailable") {
		t.Fatalf("expected upstream error, got %v", err)
	}

	clamped := NormalizeAndCheck(ExtractionResult{
		Merchant:   "Corner Store",
		Date:       "2026-12-20",
		Items:      []LineItem{{Name: "Milk", AmountMinor: 500, Quantity: 1}},
		TaxMinor:   -10,
		TipMinor:   -20,
		TotalMinor: -100,
		ParserMode: ModeGemini,
	}, nil)
	if clamped.TaxMinor != 0 || clamped.TipMinor != 0 || clamped.TotalMinor != 500 {
		t.Fatalf("expected clamped totals (0,0,500), got %+v", clamped)
	}
	if len(clamped.Warnings) < 3 {
		t.Fatalf("expected warnings for clamped negative totals, got %v", clamped.Warnings)
	}
}

func TestScannerItemCategoryNormalizationAndSchema(t *testing.T) {
	allowed := []string{"Groceries", "Gaming", "Household", "Other"}
	schema := receiptResponseSchema(allowed)
	props, _ := schema["properties"].(map[string]any)
	items, _ := props["items"].(map[string]any)
	itemSchema, _ := items["items"].(map[string]any)
	itemProps, _ := itemSchema["properties"].(map[string]any)
	catProp, _ := itemProps["category"].(map[string]any)
	if catProp == nil {
		t.Fatal("expected category property in receipt response schema items")
	}
	enumVals, _ := catProp["enum"].([]string)
	if !slices.Equal(enumVals, allowed) {
		t.Fatalf("schema category enum = %v, want %v", enumVals, allowed)
	}

	s := NewScanner("fake-api-key", "")
	s.generateFn = func(_ context.Context, _ string, _ ExtractRequest) ([]byte, error) {
		return []byte(`{
			"merchant": "Costco",
			"date": "2026-12-20",
			"icon": "🛒",
			"suggested_tags": ["costco"],
			"items": [
				{"name": "Kirkland Milk", "amount_minor": 1000, "quantity": 1, "category": "groceries"},
				{"name": "Switch Controller", "amount_minor": 6000, "quantity": 1, "category": "gaming"},
				{"name": "Mystery Box", "amount_minor": 500, "quantity": 1, "category": "InvalidCategory"}
			],
			"tax_minor": 500,
			"tip_minor": 0,
			"total_minor": 8000
		}`), nil
	}

	res, err := s.Extract(context.Background(), ExtractRequest{
		Data:        []byte("img"),
		ContentType: "image/jpeg",
		Categories:  allowed,
	})
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if res.Items[0].Category != "Groceries" || res.Items[1].Category != "Gaming" || res.Items[2].Category != "" {
		t.Fatalf("unexpected extracted item categories: %+v", res.Items)
	}

	collapsed := NormalizeAndCheckWithCategories(res, nil, allowed, "Groceries")
	if collapsed.Items[0].Category != "" {
		t.Fatalf("expected item matching parent Groceries to collapse to empty string, got %q", collapsed.Items[0].Category)
	}
	if collapsed.Items[1].Category != "Gaming" {
		t.Fatalf("expected Gaming override preserved, got %q", collapsed.Items[1].Category)
	}
	if collapsed.Items[2].Category != "" {
		t.Fatalf("expected invalid category cleared, got %q", collapsed.Items[2].Category)
	}
}

func TestNormalizeNegativeProportionalDiscount(t *testing.T) {
	res := ExtractionResult{
		Merchant:   "Target",
		ParserMode: ModeGemini,
		Items: []LineItem{
			{Name: "Toaster", AmountMinor: 4000, Quantity: 1, Category: "Household"},
			{Name: "Cart Coupon", AmountMinor: -1000, Quantity: 1, Category: "Household", AllocationMode: "proportional"},
			{Name: "Bad Discount", AmountMinor: -500, Quantity: 1, AllocationMode: "assigned"},
		},
		TaxMinor:   300,
		TotalMinor: 3300,
	}
	out := NormalizeAndCheckWithCategories(res, nil, []string{"Household", "Groceries"}, "")
	if len(out.Items) != 2 {
		t.Fatalf("got %d items (%+v), want 2 (Toaster + proportional Cart Coupon)", len(out.Items), out.Items)
	}
	if out.Items[0].AllocationMode != "" {
		t.Fatalf("expected default assigned allocation_mode omitted on Toaster, got %q", out.Items[0].AllocationMode)
	}
	if out.Items[1].Name != "Cart Coupon" || out.Items[1].AmountMinor != -1000 || out.Items[1].AllocationMode != "proportional" || out.Items[1].Category != "" {
		t.Fatalf("unexpected Cart Coupon item: %+v", out.Items[1])
	}
	if !hasWarningSubstring(out.Warnings, "skipped negative line item") {
		t.Fatalf("expected warning for skipped negative assigned item, got %v", out.Warnings)
	}
	if hasWarningSubstring(out.Warnings, "differ from printed total") {
		t.Fatalf("expected exact total match with Cart Coupon (4000-1000+300=3300), got %v", out.Warnings)
	}
}

func TestScannerMultiPageAndPDFMock(t *testing.T) {
	s := NewScanner("", "")
	s.nowFn = func() time.Time { return time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC) }

	pdfRes, err := s.Extract(context.Background(), ExtractRequest{
		Data:        []byte("%PDF-1.4\n%%EOF\n"),
		ContentType: "application/pdf",
		Filename:    "amazon-order.pdf",
	})
	if err != nil {
		t.Fatalf("mock PDF Extract failed: %v", err)
	}
	if pdfRes.ParserMode != ModeMock || pdfRes.Merchant != "Amazon" || pdfRes.TotalMinor != 6480 || len(pdfRes.Items) != 2 {
		t.Fatalf("unexpected PDF mock result: %+v", pdfRes)
	}

	req := ExtractRequest{
		Pages: []Page{
			{Data: []byte("p1"), ContentType: "image/jpeg", Filename: "p1.jpg"},
			{Data: []byte("p2"), ContentType: "image/png", Filename: "p2.png"},
		},
	}
	pages := req.effectivePages()
	if len(pages) != 2 || pages[0].Filename != "p1.jpg" || pages[1].Filename != "p2.png" {
		t.Fatalf("unexpected effectivePages: %+v", pages)
	}

	legacy := ExtractRequest{Data: []byte("single"), ContentType: "image/webp", Filename: "s.webp"}
	legacyPages := legacy.effectivePages()
	if len(legacyPages) != 1 || legacyPages[0].Filename != "s.webp" {
		t.Fatalf("unexpected legacy effectivePages: %+v", legacyPages)
	}

	live := NewScanner("fake-key", "")
	var gotReq ExtractRequest
	live.generateFn = func(_ context.Context, _ string, r ExtractRequest) ([]byte, error) {
		gotReq = r
		return []byte(`{"merchant":"Costco","date":"2026-12-28","items":[{"name":"Milk","amount_minor":500,"quantity":1}],"tax_minor":0,"tip_minor":0,"total_minor":500}`), nil
	}
	multiRes, err := live.Extract(context.Background(), req)
	if err != nil {
		t.Fatalf("live multi-page Extract failed: %v", err)
	}
	if multiRes.Merchant != "Costco" || len(gotReq.effectivePages()) != 2 {
		t.Fatalf("expected multi-page request forwarded to generateFn, got %+v / %+v", multiRes, gotReq.Pages)
	}
}

func TestScannerClientDefaultAPIVersionAndOverride(t *testing.T) {
	t.Run("defaults to v1", func(t *testing.T) {
		t.Setenv("GOOGLE_GENAI_API_VERSION", "")
		s := NewScanner("test-key", "")
		client, err := s.getClient()
		if err != nil {
			t.Fatalf("getClient failed: %v", err)
		}
		if got := client.ClientConfig().HTTPOptions.APIVersion; got != "v1" {
			t.Fatalf("APIVersion = %q, want %q", got, "v1")
		}
	})

	t.Run("honors GOOGLE_GENAI_API_VERSION override", func(t *testing.T) {
		t.Setenv("GOOGLE_GENAI_API_VERSION", "v1beta")
		s := NewScanner("test-key", "")
		client, err := s.getClient()
		if err != nil {
			t.Fatalf("getClient failed: %v", err)
		}
		if got := client.ClientConfig().HTTPOptions.APIVersion; got != "v1beta" {
			t.Fatalf("APIVersion = %q, want %q", got, "v1beta")
		}
	})
}

func TestBuildReceiptInteractionRequest(t *testing.T) {
	req, err := buildReceiptInteractionRequest("gemini-3.5-flash-lite", ExtractRequest{
		Pages: []Page{
			{Data: []byte("img-bytes"), ContentType: "image/jpeg; charset=binary", Filename: "p1.jpg"},
			{Data: []byte("%PDF-1.4\n%%EOF\n"), ContentType: "application/pdf", Filename: "p2.pdf"},
		},
		Categories: []string{"Groceries", "Household"},
	})
	if err != nil {
		t.Fatalf("buildReceiptInteractionRequest failed: %v", err)
	}
	body := req.Body.CreateModelInteraction
	if body == nil {
		t.Fatal("expected CreateModelInteraction body")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal interaction body: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal interaction JSON: %v", err)
	}
	if payload["model"] != "gemini-3.5-flash-lite" {
		t.Fatalf("model = %v, want gemini-3.5-flash-lite", payload["model"])
	}
	if store, ok := payload["store"].(bool); !ok || store {
		t.Fatalf("store = %#v, want false", payload["store"])
	}
	genCfg, _ := payload["generation_config"].(map[string]any)
	if genCfg["thinking_level"] != "low" {
		t.Fatalf("generation_config.thinking_level = %#v, want low", genCfg["thinking_level"])
	}
	inputSlice, _ := payload["input"].([]any)
	if len(inputSlice) != 3 {
		t.Fatalf("input len = %d, want 3 (text + image + pdf document)", len(inputSlice))
	}
	imgBlock, _ := inputSlice[1].(map[string]any)
	if imgBlock["type"] != "image" || imgBlock["mime_type"] != "image/jpeg" || imgBlock["data"] == "" {
		t.Fatalf("unexpected image block: %#v", imgBlock)
	}
	docBlock, _ := inputSlice[2].(map[string]any)
	if docBlock["type"] != "document" || docBlock["mime_type"] != "application/pdf" || docBlock["data"] == "" {
		t.Fatalf("unexpected document block: %#v", docBlock)
	}
	respFmt, _ := payload["response_format"].(map[string]any)
	if respFmt["type"] != "text" || respFmt["mime_type"] != "application/json" {
		t.Fatalf("unexpected response_format: %#v", respFmt)
	}
	schema, _ := respFmt["schema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	if props["items"] == nil || props["total_minor"] == nil {
		t.Fatalf("expected items and total_minor in response_format.schema: %#v", schema)
	}

	if _, err := buildReceiptInteractionRequest("gemini-3.5-flash-lite", ExtractRequest{
		Data:        []byte("nope"),
		ContentType: "application/octet-stream",
	}); err == nil {
		t.Fatal("expected error for unsupported receipt content type")
	}

	if _, err := buildReceiptInteractionRequest("gemini-3.5-flash-lite", ExtractRequest{}); err == nil {
		t.Fatal("expected error when no pages are provided")
	}
}
