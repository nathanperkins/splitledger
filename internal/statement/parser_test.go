package statement

import (
	"bytes"
	"compress/zlib"
	"context"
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
			wantPurchase: ParsedRow{Date: "2026-12-20", Description: "Costco Run", AmountMinor: 14200, IsRefund: false, SuggestedTags: []string{"groceries"}},
			wantRefund:   ParsedRow{Date: "2026-12-21", Description: "Costco Return", AmountMinor: 1850, IsRefund: true, SuggestedTags: []string{"groceries"}},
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
			if len(tc.wantPurchase.SuggestedTags) > 0 && strings.Join(gotPurchase.SuggestedTags, ",") != strings.Join(tc.wantPurchase.SuggestedTags, ",") {
				t.Fatalf("purchase tags = %v, want %v", gotPurchase.SuggestedTags, tc.wantPurchase.SuggestedTags)
			}
			if gotRefund.Date != tc.wantRefund.Date || gotRefund.Description != tc.wantRefund.Description || gotRefund.AmountMinor != tc.wantRefund.AmountMinor || gotRefund.IsRefund != tc.wantRefund.IsRefund {
				t.Fatalf("refund mismatch: got %+v, want %+v", gotRefund, tc.wantRefund)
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
