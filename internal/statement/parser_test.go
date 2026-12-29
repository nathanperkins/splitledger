package statement

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func buildTestPDF(streams []struct {
	content string
	flate   bool
	isImage bool
}) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	for i, s := range streams {
		payload := []byte(s.content)
		var dictParts []string
		if s.isImage {
			dictParts = append(dictParts, "/Subtype /Image")
		}
		if s.flate {
			var zbuf bytes.Buffer
			zw := zlib.NewWriter(&zbuf)
			_, _ = zw.Write(payload)
			_ = zw.Close()
			payload = zbuf.Bytes()
			dictParts = append(dictParts, "/Filter /FlateDecode")
		}
		dictParts = append(dictParts, fmt.Sprintf("/Length %d", len(payload)))
		fmt.Fprintf(&buf, "%d 0 obj\n<< %s >>\nstream\n", i+1, strings.Join(dictParts, " "))
		buf.Write(payload)
		buf.WriteString("\nendstream\nendobj\n")
	}
	buf.WriteString("%%EOF\n")
	return buf.Bytes()
}

type stubPDFExtractor struct {
	calls int
	res   ParseResult
	err   error
}

func (s *stubPDFExtractor) Extract(_ context.Context, _ PDFExtractRequest) (ParseResult, error) {
	s.calls++
	return s.res, s.err
}

func TestParseCSV_AllBanksAndAutopayAndRefunds(t *testing.T) {
	tests := []struct {
		name         string
		csvData      string
		wantSource   string
		wantSkipped  int
		wantPurchase ParsedRow
		wantRefund   ParsedRow
	}{
		{
			name: "usaa",
			csvData: "\xef\xbb\xbfDate,Description,Original Description,Category,Amount,Status\n" +
				"2026-12-20,COSTCO WHSE #0421,COSTCO WHSE #0421,Shopping,-$142.00,Posted\n" +
				"2026-12-21,TRADER JOE'S #122,TRADER JOE'S #122,Groceries,18.00,Posted\n" +
				"2026-12-22,AUTOPAY PAYMENT - THANK YOU,AUTOPAY PAYMENT - THANK YOU,Payment,1500.00,Posted\n",
			wantSource:   SourceUSAA,
			wantSkipped:  1,
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "COSTCO WHSE #0421", AmountMinor: 14200, IsRefund: false},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "TRADER JOE'S #122", AmountMinor: 1800, IsRefund: true},
		},
		{
			name: "citi",
			csvData: "Status,Date,Description,Debit,Credit\n" +
				"Cleared,12/20/2026,BLUE BOTTLE COFFEE,\"$14.75\",\n" +
				"Cleared,12/21/2026,TRADER JOE'S #122,,\"-18.00\"\n" +
				"Cleared,12/22/2026,ONLINE PAYMENT - THANK YOU,,\"-500.00\"\n",
			wantSource:   SourceCiti,
			wantSkipped:  1,
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "BLUE BOTTLE COFFEE", AmountMinor: 1475, IsRefund: false},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "TRADER JOE'S #122", AmountMinor: 1800, IsRefund: true},
		},
		{
			name: "citi_minimal_headers_positive_credit",
			csvData: "date,description,debit,credit\n" +
				"2026-12-22,BLUE BOTTLE COFFEE,14.75,\n" +
				"2026-12-19,TRADER JOE'S #122,,18.00\n" +
				"2026-12-23,AUTOMATIC PAYMENT,,300.00\n",
			wantSource:   SourceCiti,
			wantSkipped:  1,
			wantPurchase: ParsedRow{Date: "2026-12-22", Description: "BLUE BOTTLE COFFEE", AmountMinor: 1475, IsRefund: false},
			wantRefund:   ParsedRow{Date: "2026-12-19", Description: "TRADER JOE'S #122", AmountMinor: 1800, IsRefund: true},
		},
		{
			name: "usbank",
			csvData: "Date,Transaction,Name,Memo,Amount\n" +
				"12/20/26,DEBIT,SAFEWAY #1234,GROCERY,-88.50\n" +
				"12/21/26,CREDIT,TARGET #10,REFUND,22.10\n" +
				"12/22/26,CREDIT,DIRECTPAY PAYMENT RECEIVED,AUTOPAY,400.00\n",
			wantSource:   SourceUSBank,
			wantSkipped:  1,
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "SAFEWAY #1234", AmountMinor: 8850, IsRefund: false},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "TARGET #10", AmountMinor: 2210, IsRefund: true},
		},
		{
			name: "bilt",
			csvData: "Transaction Date,Post Date,Description,Category,Type,Amount\n" +
				"12/20/2026,12/21/2026,WHOLE FOODS MKT,Groceries,Sale,-102.45\n" +
				"12/21/2026,12/22/2026,NORDSTROM RETURN,Shopping,Return,65.00\n" +
				"12/22/2026,12/22/2026,PAYMENT - THANK YOU,Payment,Payment,1200.00\n",
			wantSource:   SourceBilt,
			wantSkipped:  1,
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "WHOLE FOODS MKT", AmountMinor: 10245, IsRefund: false},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "NORDSTROM RETURN", AmountMinor: 6500, IsRefund: true},
		},
		{
			name: "splitwise",
			csvData: "Date,Description,Category,Cost,Currency\n" +
				"2026-12-20,Costco Run,Groceries,142.00,USD\n" +
				"2026-12-21,Costco Return,Groceries,-18.50,USD\n" +
				"2026-12-22,Total balance,,0.00,USD\n" +
				"2026-12-23,Sam paid Alex,Payment,50.00,USD\n",
			wantSource:   SourceSplitwise,
			wantSkipped:  2,
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "Costco Run", AmountMinor: 14200, IsRefund: false, CategoryHint: "Groceries"},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "Costco Return", AmountMinor: 1850, IsRefund: true, CategoryHint: "Groceries"},
		},
		{
			name: "generic_commas_parens",
			csvData: "Date,Description,Amount\n" +
				"2026-12-20,Rent Payment Check,\"($2,345.67)\"\n" +
				"12/21/2026,Deposit Refund,\"$1,000.00\"\n" +
				"12/22/2026,BILL PAYMENT RECEIVED,500.00\n",
			wantSource:   SourceGeneric,
			wantSkipped:  1,
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "Rent Payment Check", AmountMinor: 234567, IsRefund: false},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "Deposit Refund", AmountMinor: 100000, IsRefund: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ParseCSV([]byte(tc.csvData))
			if err != nil {
				t.Fatalf("ParseCSV error: %v", err)
			}
			if res.Source != tc.wantSource {
				t.Fatalf("source = %q, want %q", res.Source, tc.wantSource)
			}
			if res.ParserMode != ModeLocalCSV {
				t.Fatalf("parser_mode = %q, want %q", res.ParserMode, ModeLocalCSV)
			}
			if res.SkippedPayments != tc.wantSkipped {
				t.Fatalf("skipped_payments = %d, want %d", res.SkippedPayments, tc.wantSkipped)
			}
			if len(res.Rows) != 2 {
				t.Fatalf("len(rows) = %d, want 2: %+v", len(res.Rows), res.Rows)
			}
			gotPurchase := res.Rows[0]
			gotRefund := res.Rows[1]
			if gotPurchase.Date != tc.wantPurchase.Date || gotPurchase.Description != tc.wantPurchase.Description || gotPurchase.AmountMinor != tc.wantPurchase.AmountMinor || gotPurchase.IsRefund != tc.wantPurchase.IsRefund {
				t.Fatalf("purchase mismatch: got %+v, want %+v", gotPurchase, tc.wantPurchase)
			}
			if tc.wantPurchase.CategoryHint != "" && gotPurchase.CategoryHint != tc.wantPurchase.CategoryHint {
				t.Fatalf("purchase category_hint = %q, want %q", gotPurchase.CategoryHint, tc.wantPurchase.CategoryHint)
			}
			if len(tc.wantPurchase.SuggestedTags) > 0 {
				if strings.Join(gotPurchase.SuggestedTags, ",") != strings.Join(tc.wantPurchase.SuggestedTags, ",") {
					t.Fatalf("purchase tags = %v, want %v", gotPurchase.SuggestedTags, tc.wantPurchase.SuggestedTags)
				}
			} else if tc.wantSource == SourceSplitwise && len(gotPurchase.SuggestedTags) != 0 {
				t.Fatalf("expected no duplicate category tags on splitwise purchase row, got %v", gotPurchase.SuggestedTags)
			}
			if gotRefund.Date != tc.wantRefund.Date || gotRefund.Description != tc.wantRefund.Description || gotRefund.AmountMinor != tc.wantRefund.AmountMinor || gotRefund.IsRefund != tc.wantRefund.IsRefund {
				t.Fatalf("refund mismatch: got %+v, want %+v", gotRefund, tc.wantRefund)
			}
			if tc.wantSource == SourceSplitwise && len(gotRefund.SuggestedTags) != 0 {
				t.Fatalf("expected no duplicate category tags on splitwise refund row, got %v", gotRefund.SuggestedTags)
			}
		})
	}
}

func TestParseCSV_MaxRowCapAndRuneTruncationAndInvalidDates(t *testing.T) {
	var buf strings.Builder
	buf.WriteString("Date,Description,Amount\n")
	// Invalid calendar date row should be skipped without panic.
	buf.WriteString("2026-02-30,Bad Feb Date,-10.00\n")
	buf.WriteString("13/01/2026,Bad Month Date,-10.00\n")
	longDesc := strings.Repeat("☕", 250)
	for i := 0; i < MaxParsedRows+25; i++ {
		fmt.Fprintf(&buf, "2026-12-%02d,%s,-1.25\n", (i%28)+1, longDesc)
	}

	res, err := ParseCSV([]byte(buf.String()))
	if err != nil {
		t.Fatalf("ParseCSV error: %v", err)
	}
	if len(res.Rows) != MaxParsedRows {
		t.Fatalf("len(rows) = %d, want %d", len(res.Rows), MaxParsedRows)
	}
	if gotRunes := utf8.RuneCountInString(res.Rows[0].Description); gotRunes != MaxDescriptionRunes {
		t.Fatalf("description rune count = %d, want %d", gotRunes, MaxDescriptionRunes)
	}
	if !utf8.ValidString(res.Rows[0].Description) {
		t.Fatalf("description is not valid UTF-8")
	}
	foundTruncWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "Truncated") {
			foundTruncWarn = true
		}
	}
	if !foundTruncWarn {
		t.Fatalf("expected truncation warning in %v", res.Warnings)
	}
}

func TestParsePDF_LocalUncompressedAndFlateAndEscapes(t *testing.T) {
	// Stream 1: uncompressed with escaped parens and octal space \040.
	stream1 := "BT /F1 10 Tf (12/20/2026\\040COSTCO\\040\\(WHSE\\)\\040142.00) Tj T* " +
		"[(12/21/2026) -200 (TRADER JOE\\'S) -200 (-18.00)] TJ T* " +
		"(12/22/2026 AUTOPAY PAYMENT - THANK YOU 500.00) Tj ET"
	// Stream 2: FlateDecode compressed with hex string.
	hexLine := fmt.Sprintf("<%X> Tj", []byte("2026-12-23 BLUE BOTTLE COFFEE 14.75"))
	stream2 := "BT " + hexLine + " T* (2026-12-24 TARGET REFUND 9.99 CR) Tj ET"

	pdfBytes := buildTestPDF([]struct {
		content string
		flate   bool
		isImage bool
	}{
		{content: stream1, flate: false},
		{content: stream2, flate: true},
	})

	stub := &stubPDFExtractor{}
	res, err := ParsePDF(context.Background(), PDFParseRequest{
		Data:        pdfBytes,
		Filename:    "statement.pdf",
		AllowGemini: false,
		Extractor:   stub,
	})
	if err != nil {
		t.Fatalf("ParsePDF local error: %v", err)
	}
	if stub.calls != 0 {
		t.Fatalf("extractor called %d times on locally parseable PDF", stub.calls)
	}
	if res.Source != SourcePDF || res.ParserMode != ModeLocalPDF {
		t.Fatalf("got source=%q mode=%q, want pdf/local_pdf", res.Source, res.ParserMode)
	}
	if res.SkippedPayments != 1 {
		t.Fatalf("skipped_payments = %d, want 1", res.SkippedPayments)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("len(rows) = %d, want 4: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[0].Description != "COSTCO (WHSE)" || res.Rows[0].AmountMinor != 14200 || res.Rows[0].IsRefund {
		t.Fatalf("row 0 unexpected: %+v", res.Rows[0])
	}
	if res.Rows[1].AmountMinor != 1800 || !res.Rows[1].IsRefund {
		t.Fatalf("row 1 unexpected: %+v", res.Rows[1])
	}
	if res.Rows[2].Description != "BLUE BOTTLE COFFEE" || res.Rows[2].AmountMinor != 1475 || res.Rows[2].IsRefund {
		t.Fatalf("row 2 unexpected: %+v", res.Rows[2])
	}
	if res.Rows[3].AmountMinor != 999 || !res.Rows[3].IsRefund {
		t.Fatalf("row 3 unexpected: %+v", res.Rows[3])
	}
}

func TestParsePDF_FlateBombProtection(t *testing.T) {
	// 5 MiB of zeros compresses to ~5 KiB, exceeding the 4 MiB per-stream limit.
	huge := strings.Repeat("A", maxPDFDecompressedStreamBytes+(1<<20))
	pdfBytes := buildTestPDF([]struct {
		content string
		flate   bool
		isImage bool
	}{
		{content: huge, flate: true},
	})

	stub := &stubPDFExtractor{}
	// Must reject bomb even when AllowGemini=true and never forward to extractor.
	_, err := ParsePDF(context.Background(), PDFParseRequest{
		Data:        pdfBytes,
		Filename:    "bomb.pdf",
		AllowGemini: true,
		Extractor:   stub,
	})
	if !errors.Is(err, ErrInvalidPDF) {
		t.Fatalf("err = %v, want ErrInvalidPDF", err)
	}
	if stub.calls != 0 {
		t.Fatalf("extractor called %d times on Flate bomb", stub.calls)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "decompression") {
		t.Fatalf("expected decompression limit detail in error %q", err.Error())
	}
}

func TestParsePDF_StreamTruncationWarning(t *testing.T) {
	streams := make([]struct {
		content string
		flate   bool
		isImage bool
	}, maxPDFStreams+5)
	streams[0].content = "BT (2026-12-20 BLUE BOTTLE COFFEE 14.75) Tj ET"
	for i := 1; i < len(streams); i++ {
		streams[i].content = "BT (filler line) Tj ET"
	}
	res, err := ParsePDF(context.Background(), PDFParseRequest{
		Data:     buildTestPDF(streams),
		Filename: "many.pdf",
	})
	if err != nil {
		t.Fatalf("ParsePDF error: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(strings.ToLower(w), "stream or line scan limits") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected truncation warning in %v", res.Warnings)
	}
}

func TestParseCSV_NonUSDAndAutopayPrecisionAndSanitization(t *testing.T) {
	// Non-USD rows skipped with warning; legitimate shared bills kept; autopay variants skipped; invalid UTF-8 stripped.
	badUTF8 := string([]byte{'C', 'o', 'f', 'f', 'e', 'e', 0xff, 0xfe, ' ', 'S', 'h', 'o', 'p'})
	csvData := "Date,Description,Category,Cost,Currency\n" +
		"2026-12-20,Rent ACH Payment,Housing,2000.00,USD\n" +
		"2026-12-21,Water Bill Payment,Utilities,85.00,USD\n" +
		"2026-12-22,Daycare Online Payment,Childcare,1200.00,USD\n" +
		"2026-12-23," + badUTF8 + ",Dining,12.50,USD\n" +
		"2026-12-24,Paris Dinner,Dining,55.00,EUR\n" +
		"2026-12-25,Card Bill,Payments,400.00,USD\n" +
		"2026-12-26,ONLINE PYMT - THANK YOU,General,500.00,USD\n"

	res, err := ParseCSV([]byte(csvData))
	if err != nil {
		t.Fatalf("ParseCSV error: %v", err)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("expected 4 kept rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.SkippedPayments != 2 {
		t.Fatalf("skipped_payments = %d, want 2", res.SkippedPayments)
	}
	if !utf8.ValidString(res.Rows[3].Description) || res.Rows[3].Description != "Coffee Shop" {
		t.Fatalf("expected sanitized UTF-8 description %q, got %q", "Coffee Shop", res.Rows[3].Description)
	}
	foundNonUSD := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "non-USD") {
			foundNonUSD = true
		}
	}
	if !foundNonUSD {
		t.Fatalf("expected non-USD warning in %v", res.Warnings)
	}

	// USAA original description autopay check.
	usaa := "Date,Description,Original Description,Category,Amount,Status\n" +
		"2026-12-20,Transfer In,AUTOMATIC PYMT RECEIVED,General,500.00,Posted\n" +
		"2026-12-21,Trader Joe's,TRADER JOE'S #122,Groceries,-40.00,Posted\n"
	usaaRes, err := ParseCSV([]byte(usaa))
	if err != nil {
		t.Fatalf("USAA ParseCSV error: %v", err)
	}
	if len(usaaRes.Rows) != 1 || usaaRes.SkippedPayments != 1 {
		t.Fatalf("expected USAA original description autopay skipped, got rows=%d skipped=%d", len(usaaRes.Rows), usaaRes.SkippedPayments)
	}

	// Generic CSV with € / £ amounts skipped with non-USD warning.
	genNonUSD := "Date,Description,Amount\n" +
		"2026-12-20,London Cafe,-£12.50\n" +
		"2026-12-21,Berlin Bakery,€9.00\n" +
		"2026-12-22,NY Bagel,-$7.25DB\n"
	genRes, err := ParseCSV([]byte(genNonUSD))
	if err != nil {
		t.Fatalf("generic non-USD ParseCSV error: %v", err)
	}
	if len(genRes.Rows) != 1 || genRes.Rows[0].AmountMinor != 725 {
		t.Fatalf("expected only USD row (725 cents), got %+v", genRes.Rows)
	}

	// Double negation and huge integer string rejected cleanly.
	for _, badAmt := range []string{"(-12.34)", "-($12.34)", "$-(-12.34)", strings.Repeat("9", 30) + ".00"} {
		if _, _, _, err := parseAmountMinor(badAmt); err == nil {
			t.Fatalf("expected parseAmountMinor(%q) to fail", badAmt)
		}
	}

	// No-space DB/DR suffix stripped cleanly.
	if cents, isCredit, ok, err := parseAmountMinor("15.99DR"); err != nil || !ok || isCredit || cents != 1599 {
		t.Fatalf("parseAmountMinor(15.99DR) = (%d, %t, %t, %v), want (1599, false, true, nil)", cents, isCredit, ok, err)
	}

	// csvField skips empty alias columns when fallback alias column is populated.
	got := csvField([]string{"", "Fallback Desc"}, map[string]int{"description": 0, "memo": 1}, "description", "memo")
	if got != "Fallback Desc" {
		t.Fatalf("csvField = %q, want Fallback Desc", got)
	}
}

func TestParsePDF_UnstructuredOptInGateAndMockMode(t *testing.T) {
	pdfBytes := buildTestPDF([]struct {
		content string
		flate   bool
		isImage bool
	}{
		{content: "BT (Scanned image statement no tabular rows) Tj ET", flate: false},
	})

	stub := &stubPDFExtractor{
		res: ParseResult{
			Source:     SourcePDF,
			ParserMode: ModeGeminiPDF,
			Rows:       []ParsedRow{{Date: "2026-12-20", Description: "BILT RENT", AmountMinor: 200000}},
		},
	}

	// Opt-in unchecked: must NOT call extractor.
	_, err := ParsePDF(context.Background(), PDFParseRequest{
		Data:        pdfBytes,
		Filename:    "bilt.pdf",
		AllowGemini: false,
		Extractor:   stub,
	})
	if !errors.Is(err, ErrPDFLocalExtractionFailed) {
		t.Fatalf("err = %v, want ErrPDFLocalExtractionFailed", err)
	}
	if stub.calls != 0 {
		t.Fatalf("extractor called %d times when AllowGemini=false", stub.calls)
	}

	// Opt-in checked: calls extractor once.
	res, err := ParsePDF(context.Background(), PDFParseRequest{
		Data:        pdfBytes,
		Filename:    "bilt.pdf",
		AllowGemini: true,
		Extractor:   stub,
	})
	if err != nil {
		t.Fatalf("ParsePDF opt-in error: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("extractor called %d times, want 1", stub.calls)
	}
	if res.ParserMode != ModeGeminiPDF || len(res.Rows) != 1 {
		t.Fatalf("unexpected opt-in result: %+v", res)
	}

	// Offline mock mode when GEMINI_API_KEY is unset.
	mockExt := NewGeminiPDFExtractor("", "")
	if mockExt.Model() != DefaultModel {
		t.Fatalf("default model = %q, want %q", mockExt.Model(), DefaultModel)
	}
	if mockExt.Mode() != ModeMockPDF {
		t.Fatalf("mode = %q, want %q", mockExt.Mode(), ModeMockPDF)
	}
	mockExt.nowFn = func() time.Time { return time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC) }
	mockRes, err := ParsePDF(context.Background(), PDFParseRequest{
		Data:        pdfBytes,
		Filename:    "bilt.pdf",
		AllowGemini: true,
		Extractor:   mockExt,
	})
	if err != nil {
		t.Fatalf("mock PDF extract error: %v", err)
	}
	if mockRes.ParserMode != ModeMockPDF || len(mockRes.Rows) == 0 || len(mockRes.Warnings) == 0 {
		t.Fatalf("unexpected mock PDF result: %+v", mockRes)
	}
}

func TestGeminiPDFExtractor_JSONSanitizationAndBounds(t *testing.T) {
	ext := NewGeminiPDFExtractor("test-key", "")
	var gotModel string
	ext.generateFn = func(_ context.Context, model string, _ PDFExtractRequest) ([]byte, error) {
		gotModel = model
		return []byte(`{
			"transactions": [
				{"date": "2026-12-20", "description": "  Blue Bottle Coffee  ", "amount_minor": 1475, "is_refund": false, "suggested_tags": ["#Coffee", "Dining", "coffee", "t4", "t5", "t6"]},
				{"date": "2026-12-21", "description": "AUTOPAY PAYMENT - THANK YOU", "amount_minor": 50000, "is_refund": true},
				{"date": "2026-02-30", "description": "Bad Date", "amount_minor": 100, "is_refund": false},
				{"date": "2026-12-22", "description": "Overflow", "amount_minor": 99999999999999999999999999, "is_refund": false},
				{"date": "2026-12-22", "description": "Zero", "amount_minor": 0, "is_refund": false},
				{"date": "2026-12-22", "description": "Negative", "amount_minor": -50, "is_refund": false},
				{"date": "2026-12-22", "description": "Trader Joe's #122", "amount_minor": 1800, "is_refund": true}
			],
			"warnings": ["Low scan contrast"]
		}`), nil
	}

	res, err := ext.Extract(context.Background(), PDFExtractRequest{Data: []byte("%PDF-1.4"), Filename: "scan.pdf"})
	if err != nil {
		t.Fatalf("Extract error: %v", err)
	}
	if gotModel != DefaultModel {
		t.Fatalf("model = %q, want %q", gotModel, DefaultModel)
	}
	if res.ParserMode != ModeGeminiPDF {
		t.Fatalf("parser_mode = %q, want %q", res.ParserMode, ModeGeminiPDF)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2: %+v", len(res.Rows), res.Rows)
	}
	if len(res.Rows[0].SuggestedTags) != MaxSuggestedTagsPerRow {
		t.Fatalf("tags len = %d, want %d (%v)", len(res.Rows[0].SuggestedTags), MaxSuggestedTagsPerRow, res.Rows[0].SuggestedTags)
	}
	if res.SkippedPayments != 1 {
		t.Fatalf("skipped_payments = %d, want 1", res.SkippedPayments)
	}
	if !res.Rows[1].IsRefund || res.Rows[1].AmountMinor != 1800 {
		t.Fatalf("row 1 unexpected: %+v", res.Rows[1])
	}
}

func TestGeminiPDFExtractorClientDefaultAPIVersionAndOverride(t *testing.T) {
	t.Run("defaults to v1", func(t *testing.T) {
		t.Setenv("GOOGLE_GENAI_API_VERSION", "")
		ext := NewGeminiPDFExtractor("test-key", "")
		client, err := ext.getClient()
		if err != nil {
			t.Fatalf("getClient failed: %v", err)
		}
		if got := client.ClientConfig().HTTPOptions.APIVersion; got != "v1" {
			t.Fatalf("APIVersion = %q, want %q", got, "v1")
		}
	})

	t.Run("honors GOOGLE_GENAI_API_VERSION override", func(t *testing.T) {
		t.Setenv("GOOGLE_GENAI_API_VERSION", "v1beta")
		ext := NewGeminiPDFExtractor("test-key", "")
		client, err := ext.getClient()
		if err != nil {
			t.Fatalf("getClient failed: %v", err)
		}
		if got := client.ClientConfig().HTTPOptions.APIVersion; got != "v1beta" {
			t.Fatalf("APIVersion = %q, want %q", got, "v1beta")
		}
	})
}

func TestBuildStatementPDFInteractionRequest(t *testing.T) {
	req := buildStatementPDFInteractionRequest("gemini-3.5-flash-lite", PDFExtractRequest{
		Data:     []byte("%PDF-1.4\n%%EOF\n"),
		Filename: "statement.pdf",
	})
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
	if len(inputSlice) != 2 {
		t.Fatalf("input len = %d, want 2 (text + pdf document)", len(inputSlice))
	}
	docBlock, _ := inputSlice[1].(map[string]any)
	if docBlock["type"] != "document" || docBlock["mime_type"] != "application/pdf" || docBlock["data"] == "" {
		t.Fatalf("unexpected document block: %#v", docBlock)
	}
	respFmt, _ := payload["response_format"].(map[string]any)
	if respFmt["type"] != "text" || respFmt["mime_type"] != "application/json" {
		t.Fatalf("unexpected response_format: %#v", respFmt)
	}
	schema, _ := respFmt["schema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	if props["transactions"] == nil {
		t.Fatalf("expected transactions property in response_format.schema: %#v", schema)
	}
}

func TestParseCSV_BiltRealFormatAndLegacyType(t *testing.T) {
	// Real-world Bilt CSV export: no Type column, positive charges, negative refunds/payments,
	// Raw Merchant Name, Card Last 4, Name on Card, and "Payment - Bilt Housing".
	realBilt := strings.Join([]string{
		"Transaction Date,Posted Date,Description,Amount,Card Last 4,Name on Card,Raw Merchant Name",
		"12/15/2026,12/16/2026,One 02a,19.99,4321,Alex Rivera,GOOGLE*GOOGLE*ONE 02A",
		"12/16/2026,12/17/2026,Venmo,50.00,4321,Alex Rivera,BILT VENMO",
		"12/17/2026,12/18/2026,Rent,4250.00,4321,Alex Rivera,BILT HOUSING RENT",
		"12/18/2026,12/18/2026,Payment - Bilt Housing,-4250.00,4321,Alex Rivera,PAYMENT - BILT HOUSING",
		"12/19/2026,12/19/2026,Payment,-249.99,4321,Alex Rivera,PAYMENT",
		"12/20/2026,12/21/2026,Nordstrom,-199.99,8765,Sam Rivera,NORDSTROM RETURN #104",
	}, "\n")

	res, err := ParseCSV([]byte(realBilt))
	if err != nil {
		t.Fatalf("ParseCSV real Bilt error: %v", err)
	}
	if res.Source != SourceBilt {
		t.Fatalf("source = %q, want %q", res.Source, SourceBilt)
	}
	if res.SkippedPayments != 2 {
		t.Fatalf("skipped_payments = %d, want 2 (warnings=%v)", res.SkippedPayments, res.Warnings)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("len(rows) = %d, want 4: %+v", len(res.Rows), res.Rows)
	}

	// Row 0: positive charge, Raw Merchant Name unlocks Utilities hint while preserving clean Description.
	r0 := res.Rows[0]
	if r0.Date != "2026-12-15" || r0.Description != "One 02a" || r0.AmountMinor != 1999 || r0.IsRefund {
		t.Fatalf("row 0 unexpected: %+v", r0)
	}
	if r0.CategoryHint != "Utilities" {
		t.Fatalf("row 0 category_hint = %q, want %q", r0.CategoryHint, "Utilities")
	}
	if r0.Metadata["card_last4"] != "4321" || r0.Metadata["card_name"] != "Alex Rivera" || r0.Metadata["raw_merchant_name"] != "GOOGLE*GOOGLE*ONE 02A" {
		t.Fatalf("row 0 metadata unexpected: %+v", r0.Metadata)
	}

	// Row 1: positive charge with generic description, Raw Merchant Name preserved in metadata.
	r1 := res.Rows[1]
	if r1.Description != "Venmo" || r1.AmountMinor != 5000 || r1.IsRefund {
		t.Fatalf("row 1 unexpected: %+v", r1)
	}
	if r1.Metadata["raw_merchant_name"] != "BILT VENMO" {
		t.Fatalf("row 1 raw_merchant_name = %q, want %q", r1.Metadata["raw_merchant_name"], "BILT VENMO")
	}

	// Row 2: large positive rent charge must NOT be treated as a refund or skipped as payment.
	r2 := res.Rows[2]
	if r2.Description != "Rent" || r2.AmountMinor != 425000 || r2.IsRefund {
		t.Fatalf("row 2 unexpected: %+v", r2)
	}

	// Row 3: negative refund on second household member's card.
	r3 := res.Rows[3]
	if r3.Description != "Nordstrom" || r3.AmountMinor != 19999 || !r3.IsRefund {
		t.Fatalf("row 3 unexpected: %+v", r3)
	}
	if r3.Metadata["card_last4"] != "8765" || r3.Metadata["card_name"] != "Sam Rivera" || r3.Metadata["raw_merchant_name"] != "NORDSTROM RETURN #104" {
		t.Fatalf("row 3 metadata unexpected: %+v", r3.Metadata)
	}

	// Bilt export detected solely by Raw Merchant Name / Card Last 4 (no Posted Date).
	altBilt := strings.Join([]string{
		"Transaction Date,Description,Amount,Card Last 4,Raw Merchant Name",
		"12/21/2026,Market,42.50,1111,TRADER JOE'S #122",
	}, "\n")
	altRes, err := ParseCSV([]byte(altBilt))
	if err != nil {
		t.Fatalf("ParseCSV alt Bilt error: %v", err)
	}
	if altRes.Source != SourceBilt || len(altRes.Rows) != 1 || altRes.Rows[0].IsRefund || altRes.Rows[0].AmountMinor != 4250 {
		t.Fatalf("alt Bilt unexpected: %+v", altRes)
	}

	// Older Bilt CSV with explicit Type column keeps explicit overrides working,
	// including a blank Type cell on a negative charge (must stay an expense).
	legacyBilt := strings.Join([]string{
		"Transaction Date,Post Date,Description,Category,Type,Amount",
		"12/20/2026,12/21/2026,CAFE SAMPLE,Dining,Sale,-12.34",
		"12/21/2026,12/22/2026,STORE SAMPLE,Shopping,Credit,34.56",
		"12/22/2026,12/23/2026,GAS SAMPLE,Transport,Purchase,45.00",
		"12/23/2026,12/24/2026,BLANK TYPE CHARGE,Other,,-18.90",
	}, "\n")
	legRes, err := ParseCSV([]byte(legacyBilt))
	if err != nil {
		t.Fatalf("ParseCSV legacy Bilt error: %v", err)
	}
	if legRes.Rows[0].IsRefund || !legRes.Rows[1].IsRefund || legRes.Rows[2].IsRefund {
		t.Fatalf("legacy Bilt Type overrides broken: %+v", legRes.Rows)
	}
	if legRes.Rows[3].IsRefund || legRes.Rows[3].AmountMinor != 1890 {
		t.Fatalf("legacy Bilt blank Type cell should keep negative charge as expense: %+v", legRes.Rows[3])
	}
}

func TestParseCSV_USBankRealFormatMemoAndCleanup(t *testing.T) {
	usBankCSV := strings.Join([]string{
		"Date,Transaction,Name,Memo,Amount",
		"12/15/2026,DEBIT,DOWNTOWN SCREENS         888-440-4262 KS,24431066344602173959683; 07832; ; ; ; ;,-32.50",
		"12/16/2026,DEBIT,ACME DISTRICT            800-743-5000 CA,24431066344602173959684; 04900; ; ; ; ;,-115.40",
		"12/17/2026,DEBIT,LOCAL SHOP               408-615-2300   CA,24431066344602173959685; 00300; ; ; ; ;,-25.00",
		"12/18/2026,DEBIT,CORNER BAKERY            CA,24431066344602173959686; 00263; ; ; ; ;,-14.25",
		"12/18/2026,DEBIT,BLUE BOTTLE COFFEE       800-555-0199 CA,24431066344602173959688; 05999; ; ; ; ;,-6.75",
		"12/19/2026,CREDIT,INTERNET PAYMENT THANK YOU,24431066344602173959687; 00300; ; ; ; ;,500.00",
		"12/20/2026,CREDIT,INTERNET PYMT THANK YOU,,200.00",
		"12/21/2026,CREDIT,REWARDS REDEEMED FOR STATEMENT CREDIT,,25.00",
	}, "\n")

	res, err := ParseCSV([]byte(usBankCSV))
	if err != nil {
		t.Fatalf("ParseCSV US Bank error: %v", err)
	}
	if res.Source != SourceUSBank {
		t.Fatalf("source = %q, want %q", res.Source, SourceUSBank)
	}
	if res.SkippedPayments != 3 {
		t.Fatalf("skipped_payments = %d, want 3 (warnings=%v)", res.SkippedPayments, res.Warnings)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("len(rows) = %d, want 5: %+v", len(res.Rows), res.Rows)
	}

	// Row 0: opaque name + MCC 07832 -> Entertainment, ARN extracted, phone and state stripped.
	r0 := res.Rows[0]
	if r0.Description != "DOWNTOWN SCREENS" || r0.AmountMinor != 3250 || r0.IsRefund {
		t.Fatalf("row 0 unexpected: %+v", r0)
	}
	if r0.Metadata["arn"] != "24431066344602173959683" || r0.Metadata["mcc"] != "7832" {
		t.Fatalf("row 0 metadata unexpected: %+v", r0.Metadata)
	}
	if r0.CategoryHint != "Entertainment" {
		t.Fatalf("row 0 category_hint = %q, want %q", r0.CategoryHint, "Entertainment")
	}

	// Row 1: opaque name + MCC 04900 -> Utilities, ARN extracted, phone and state stripped.
	r1 := res.Rows[1]
	if r1.Description != "ACME DISTRICT" || r1.AmountMinor != 11540 || r1.IsRefund {
		t.Fatalf("row 1 unexpected: %+v", r1)
	}
	if r1.Metadata["arn"] != "24431066344602173959684" || r1.Metadata["mcc"] != "4900" {
		t.Fatalf("row 1 metadata unexpected: %+v", r1.Metadata)
	}
	if r1.CategoryHint != "Utilities" {
		t.Fatalf("row 1 category_hint = %q, want %q", r1.CategoryHint, "Utilities")
	}

	// Row 2: placeholder MCC 00300 ignored, ARN preserved, phone and state stripped.
	r2 := res.Rows[2]
	if r2.Description != "LOCAL SHOP" || r2.Metadata["arn"] != "24431066344602173959685" {
		t.Fatalf("row 2 unexpected: %+v", r2)
	}
	if _, hasMCC := r2.Metadata["mcc"]; hasMCC || r2.CategoryHint != "" {
		t.Fatalf("row 2 should ignore placeholder MCC 00300: metadata=%+v hint=%q", r2.Metadata, r2.CategoryHint)
	}

	// Row 3: placeholder MCC 00263 ignored, trailing padded state stripped.
	r3 := res.Rows[3]
	if r3.Description != "CORNER BAKERY" || r3.Metadata["arn"] != "24431066344602173959686" {
		t.Fatalf("row 3 unexpected: %+v", r3)
	}
	if _, hasMCC := r3.Metadata["mcc"]; hasMCC || r3.CategoryHint != "" {
		t.Fatalf("row 3 should ignore placeholder MCC 00263: metadata=%+v hint=%q", r3.Metadata, r3.CategoryHint)
	}

	// Row 4: catch-all MCC 5999 must NOT override Dining keyword match for BLUE BOTTLE COFFEE.
	r4 := res.Rows[4]
	if r4.Description != "BLUE BOTTLE COFFEE" || r4.Metadata["mcc"] != "5999" {
		t.Fatalf("row 4 unexpected: %+v", r4)
	}
	if r4.CategoryHint != "" {
		t.Fatalf("row 4 category_hint = %q, want empty (catch-all MCC must not override keyword rule)", r4.CategoryHint)
	}

	// Verify US Bank name cleanup preserves legitimate merchant names.
	cleanupCases := []struct {
		in   string
		want string
	}{
		{"ACME ELECTRIC            888-440-4262 KS", "ACME ELECTRIC"},
		{"PG&E WEBRECURRING 800-743-5000 CA", "PG&E WEBRECURRING"},
		{"MERCHANT 408-615-2300 SERVICE CA", "MERCHANT  SERVICE"},
		{"ACME CO", "ACME CO"},
		{"ACME   CO", "ACME"},
		{"ACME 303-555-0100 CO", "ACME"},
		{"SOME CO   888-440-4262", "SOME CO"},
		{"BANK OF NY", "BANK OF NY"},
		{"AMZN MKTP US", "AMZN MKTP US"},
		{"888-440-4262", "888-440-4262"},
	}
	for _, tc := range cleanupCases {
		got := collapseSpaces(cleanUSBankName(tc.in))
		want := collapseSpaces(tc.want)
		if got != want {
			t.Errorf("cleanUSBankName(%q) = %q, want %q", tc.in, got, want)
		}
	}

	// Verify ARN bounds (20-26 ASCII digits) and valid MCC without ARN.
	if arn, mcc := parseUSBankMemo("12345; 05411; ; ;"); arn != "" || mcc != "5411" {
		t.Fatalf("parseUSBankMemo(short id) = (%q, %q), want (\"\", \"5411\")", arn, mcc)
	}
	if arn, mcc := parseUSBankMemo("123456789012345678901234567; 05812;"); arn != "" || mcc != "5812" {
		t.Fatalf("parseUSBankMemo(too long id) = (%q, %q), want (\"\", \"5812\")", arn, mcc)
	}
}

func TestParseCSV_CitiRealFormatNullSuffixAndPending(t *testing.T) {
	citiCSV := strings.Join([]string{
		"Status,Date,Description,Debit,Credit",
		"Cleared,12/15/2026,BLUE BOTTLE COFFEE null XXXXXXXXXXXX8089,14.75,",
		"Cleared,12/16/2026,TARGET #0421 NULL xxxx8089,,22.50",
		"Pending,12/17/2026,AIRLINE HOLD null XXXXXXXXXXXX8089,450.00,",
		"pending,12/18/2026,HOTEL HOLD,210.00,",
		"Cleared,12/19/2026,ONLINE PAYMENT - THANK YOU null XXXXXXXXXXXX8089,,-500.00",
	}, "\n")

	res, err := ParseCSV([]byte(citiCSV))
	if err != nil {
		t.Fatalf("ParseCSV Citi error: %v", err)
	}
	if res.Source != SourceCiti {
		t.Fatalf("source = %q, want %q", res.Source, SourceCiti)
	}
	if res.SkippedPayments != 1 {
		t.Fatalf("skipped_payments = %d, want 1", res.SkippedPayments)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2: %+v", len(res.Rows), res.Rows)
	}

	r0 := res.Rows[0]
	if r0.Description != "BLUE BOTTLE COFFEE" || r0.AmountMinor != 1475 || r0.IsRefund {
		t.Fatalf("row 0 unexpected: %+v", r0)
	}
	if r0.Metadata["card_last4"] != "8089" {
		t.Fatalf("row 0 card_last4 = %q, want %q", r0.Metadata["card_last4"], "8089")
	}

	r1 := res.Rows[1]
	if r1.Description != "TARGET #0421" || r1.AmountMinor != 2250 || !r1.IsRefund {
		t.Fatalf("row 1 unexpected: %+v", r1)
	}
	if r1.Metadata["card_last4"] != "8089" {
		t.Fatalf("row 1 card_last4 = %q, want %q", r1.Metadata["card_last4"], "8089")
	}

	foundPendingWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(strings.ToLower(w), "pending") && strings.Contains(w, "2") {
			foundPendingWarn = true
		}
	}
	if !foundPendingWarn {
		t.Fatalf("expected pending skip warning mentioning 2 rows in %v", res.Warnings)
	}
}

func TestParseCSV_ReviewEdgeCases(t *testing.T) {
	// 1. Non-Bilt checking CSV with "Rent Payment - Bilt" must NOT be skipped.
	checkingCSV := strings.Join([]string{
		"Date,Description,Amount",
		"2026-12-15,Rent Payment - Bilt,-3200.00",
		"2026-12-16,ACH Payment - Bilt Housing,-100.00",
	}, "\n")
	chkRes, err := ParseCSV([]byte(checkingCSV))
	if err != nil {
		t.Fatalf("ParseCSV checking error: %v", err)
	}
	if chkRes.SkippedPayments != 0 || len(chkRes.Rows) != 2 {
		t.Fatalf("checking Bilt rent rows must not be skipped: skipped=%d rows=%+v", chkRes.SkippedPayments, chkRes.Rows)
	}

	// 2. Control characters in CSV metadata must be stripped cleanly.
	ctrlBilt := strings.Join([]string{
		"Transaction Date,Posted Date,Description,Amount,Card Last 4,Name on Card,Raw Merchant Name",
		"12/15/2026,12/16/2026,Shop,19.99,43\x0021,Alex\x07 Rivera,RAW\x1b MERCHANT",
	}, "\n")
	ctrlRes, err := ParseCSV([]byte(ctrlBilt))
	if err != nil {
		t.Fatalf("ParseCSV ctrl Bilt error: %v", err)
	}
	meta := ctrlRes.Rows[0].Metadata
	if meta["card_last4"] != "4321" || meta["card_name"] != "Alex Rivera" || meta["raw_merchant_name"] != "RAW MERCHANT" {
		t.Fatalf("expected control chars stripped from metadata, got %+v", meta)
	}

	// 3. Non-Citi CSV (USAA) with Status=Pending must NOT be skipped.
	usaaPending := strings.Join([]string{
		"Date,Description,Original Description,Category,Amount,Status",
		"2026-12-20,TRADER JOE'S #122,TRADER JOE'S #122,Groceries,-45.00,Pending",
	}, "\n")
	usaaRes, err := ParseCSV([]byte(usaaPending))
	if err != nil {
		t.Fatalf("ParseCSV USAA pending error: %v", err)
	}
	if len(usaaRes.Rows) != 1 {
		t.Fatalf("non-Citi Pending row must not be skipped: %+v", usaaRes)
	}
}
