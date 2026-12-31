package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/receipt"
	"github.com/nathanperkins/splitledger/internal/storage"
)

func attachTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 245, G: 245, B: 240, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func attachTestPDF(label string) []byte {
	return []byte(fmt.Sprintf(
		"%%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 144] /Contents 4 0 R >>\nendobj\n4 0 obj\n<< /Length %d >>\nstream\nBT (%s) Tj ET\nendstream\nendobj\n%%%%EOF\n",
		len(label)+18, label,
	))
}

type stubRefundReceiptExtractor struct {
	res receipt.RefundExtractionResult
	err error
	fn  func(receipt.RefundExtractRequest) (receipt.RefundExtractionResult, error)
}

func (s stubRefundReceiptExtractor) Mode() string  { return receipt.ModeGemini }
func (s stubRefundReceiptExtractor) Model() string { return receipt.DefaultModel }
func (s stubRefundReceiptExtractor) Extract(_ context.Context, _ receipt.ExtractRequest) (receipt.ExtractionResult, error) {
	return receipt.ExtractionResult{}, errors.New("unused")
}
func (s stubRefundReceiptExtractor) ExtractRefund(_ context.Context, req receipt.RefundExtractRequest) (receipt.RefundExtractionResult, error) {
	if s.fn != nil {
		return s.fn(req)
	}
	return s.res, s.err
}

func doInternalMultipart(t *testing.T, router http.Handler, path, filename, contentType string, data []byte, allowGemini string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if allowGemini != "" {
		if err := mw.WriteField("allow_gemini", allowGemini); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	hdr.Set("Content-Type", contentType)
	part, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func uploadAttachOnly(t *testing.T, router http.Handler, groupID, filename, ct string, data []byte, cookie *http.Cookie) ScanReceiptResponse {
	t.Helper()
	rec := doInternalMultipart(t, router, "/api/groups/"+groupID+"/receipts/scan", filename, ct, data, "false", cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("attach-only upload = %d: %s", rec.Code, rec.Body.String())
	}
	var out ScanReceiptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode scan: %v", err)
	}
	if out.ParserMode != receipt.ModeAttachOnly {
		t.Fatalf("parser_mode = %q, want %q", out.ParserMode, receipt.ModeAttachOnly)
	}
	return out
}

func TestPostCreationExpenseReceiptsAndSettledZeroAdjustments(t *testing.T) {
	store, _ := newInternalTestStorage(t)
	base := newInternalAPITestBase(t, "test", "", "", func(_ *sql.DB, _ *sqlc.Queries, deps *Deps) {
		deps.Storage = store
	})
	ctx := context.Background()
	now := db.NowRFC3339()
	group := seedTestGroupForAttach(t, base.queries, "grp_att", "Home", base.alex.ID, base.sam.ID, now)
	alexCookie := signInternalSessionCookie(t, base.sessions, base.alex.ID)
	jpg := attachTestJPEG(t)
	pdf := attachTestPDF("Receipt Page 2")

	// Create expense without a receipt.
	rec := doInternalJSON(t, base.router, "", http.MethodPost, "/api/groups/"+group.ID+"/expenses", map[string]any{
		"payee": "Blue Bottle", "description": "Coffee", "expense_date": "2026-12-01",
		"amount_minor": 1200, "paid_by_user_id": base.alex.ID, "split_mode": "equal",
		"participants": []string{base.alex.ID, base.sam.ID},
	}, alexCookie, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create expense = %d: %s", rec.Code, rec.Body.String())
	}
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &exp)

	// Attach page 1 (JPEG) and page 2 (PDF).
	p1 := uploadAttachOnly(t, base.router, group.ID, "p1.jpg", "image/jpeg", jpg, alexCookie)
	rec = doInternalJSON(t, base.router, "", http.MethodPatch, "/api/groups/"+group.ID+"/expenses/"+exp.ID, map[string]any{
		"receipt_uris": []string{p1.ReceiptURI},
	}, alexCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("attach p1 = %d: %s", rec.Code, rec.Body.String())
	}
	exp = ExpenseDetailDTO{}
	_ = json.Unmarshal(rec.Body.Bytes(), &exp)
	if len(exp.ReceiptAttachments) != 1 || exp.AmountMinor != 1200 {
		t.Fatalf("after p1: atts=%d amount=%d", len(exp.ReceiptAttachments), exp.AmountMinor)
	}

	p2 := uploadAttachOnly(t, base.router, group.ID, "p2.pdf", "application/pdf", pdf, alexCookie)
	rec = doInternalJSON(t, base.router, "", http.MethodPatch, "/api/groups/"+group.ID+"/expenses/"+exp.ID, map[string]any{
		"receipt_uris": []string{p1.ReceiptURI, p2.ReceiptURI},
	}, alexCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("attach p2 = %d: %s", rec.Code, rec.Body.String())
	}
	exp = ExpenseDetailDTO{}
	_ = json.Unmarshal(rec.Body.Bytes(), &exp)
	if len(exp.ReceiptAttachments) != 2 {
		t.Fatalf("after p2: atts=%d, want 2", len(exp.ReceiptAttachments))
	}

	// Settle group, then remove page 1 and clear page 2 -> 0 adjustments.
	setRec := doInternalJSON(t, base.router, "", http.MethodPost, "/api/groups/"+group.ID+"/settlements", map[string]any{
		"from_user_id": base.sam.ID, "to_user_id": base.alex.ID, "amount_minor": 600, "settled_date": "2026-12-02", "method": "venmo",
	}, alexCookie, nil)
	if setRec.Code != http.StatusCreated {
		t.Fatalf("settle = %d: %s", setRec.Code, setRec.Body.String())
	}

	rec = doInternalJSON(t, base.router, "", http.MethodPatch, "/api/groups/"+group.ID+"/expenses/"+exp.ID, map[string]any{
		"receipt_uris": []string{p2.ReceiptURI},
	}, alexCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove p1 = %d: %s", rec.Code, rec.Body.String())
	}
	exp = ExpenseDetailDTO{}
	_ = json.Unmarshal(rec.Body.Bytes(), &exp)
	if len(exp.ReceiptAttachments) != 1 || len(exp.Adjustments) != 0 {
		t.Fatalf("settled remove p1: atts=%d adjs=%d", len(exp.ReceiptAttachments), len(exp.Adjustments))
	}

	// Verify activity audit log recorded receipt_count transitions.
	logs, err := base.queries.ListGroupActivityLogs(ctx, group.ID)
	if err != nil {
		t.Fatalf("list logs: %v", err)
	}
	sawCount2 := false
	for _, l := range logs {
		if l.Action == "edited" && strings.Contains(l.AfterJson.String, `"receipt_count":2`) {
			sawCount2 = true
		}
	}
	if !sawCount2 {
		t.Fatalf("expected edited activity log with receipt_count:2")
	}

	// Clear all receipts on settled expense -> still 0 adjustments.
	rec = doInternalJSON(t, base.router, "", http.MethodPatch, "/api/groups/"+group.ID+"/expenses/"+exp.ID, map[string]any{
		"receipt_uris": []string{},
	}, alexCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear receipts = %d: %s", rec.Code, rec.Body.String())
	}
	exp = ExpenseDetailDTO{}
	_ = json.Unmarshal(rec.Body.Bytes(), &exp)
	if len(exp.ReceiptAttachments) != 0 || exp.ReceiptURI != "" || len(exp.Adjustments) != 0 {
		t.Fatalf("after clear: atts=%d uri=%q adjs=%d", len(exp.ReceiptAttachments), exp.ReceiptURI, len(exp.Adjustments))
	}
}

func TestRefundReceiptScanFallbackAndPostCreationOpenSettled(t *testing.T) {
	store, _ := newInternalTestStorage(t)
	ext := stubRefundReceiptExtractor{}
	base := newInternalAPITestBase(t, "test", "", "", func(_ *sql.DB, _ *sqlc.Queries, deps *Deps) {
		deps.Storage = store
		deps.Receipts = ext
	})
	ctx := context.Background()
	now := db.NowRFC3339()
	group := seedTestGroupForAttach(t, base.queries, "grp_rf", "Household", base.alex.ID, base.sam.ID, now)
	alexCookie := signInternalSessionCookie(t, base.sessions, base.alex.ID)
	jpg := attachTestJPEG(t)

	// Create itemized parent expense.
	rec := doInternalJSON(t, base.router, "", http.MethodPost, "/api/groups/"+group.ID+"/expenses", map[string]any{
		"payee": "Target", "description": "Order", "expense_date": "2026-12-01",
		"amount_minor": 4400, "tax_minor": 400, "tip_minor": 0, "paid_by_user_id": base.alex.ID, "split_mode": "itemized",
		"items": []map[string]any{
			{"name": "Soap", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{base.alex.ID, base.sam.ID}},
			{"name": "Hat", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{base.sam.ID}},
		},
	}, alexCookie, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create parent = %d: %s", rec.Code, rec.Body.String())
	}
	var parent ExpenseDetailDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &parent)
	soapID := parent.Items[0].ID

	// 404 for unknown parent expense.
	miss := doInternalMultipart(t, base.router, "/api/groups/"+group.ID+"/expenses/missing/refunds/scan", "r.jpg", "image/jpeg", jpg, "", alexCookie)
	if miss.Code != http.StatusNotFound {
		t.Fatalf("unknown parent scan = %d, want 404", miss.Code)
	}

	// Custom extractor returns matched item + restocking fee.
	var soap2ID string
	store2, _ := newInternalTestStorage(t)
	base2 := newInternalAPITestBase(t, "test", "", "", func(_ *sql.DB, _ *sqlc.Queries, deps *Deps) {
		deps.Storage = store2
		deps.Receipts = stubRefundReceiptExtractor{
			fn: func(_ receipt.RefundExtractRequest) (receipt.RefundExtractionResult, error) {
				return receipt.RefundExtractionResult{
					RefundDate: "2026-12-03", AmountMinor: 900, SuggestedDescription: "Return: Soap",
					Note: "Restocking fee", SuggestedMode: "items",
					MatchedItems: []receipt.MatchedRefundItem{{ExpenseItemID: soap2ID, Quantity: 1}},
					ParserMode:   receipt.ModeGemini,
				}, nil
			},
		}
	})
	group2 := seedTestGroupForAttach(t, base2.queries, "grp_rf2", "Home", base2.alex.ID, base2.sam.ID, now)
	c2 := signInternalSessionCookie(t, base2.sessions, base2.alex.ID)
	rec = doInternalJSON(t, base2.router, "", http.MethodPost, "/api/groups/"+group2.ID+"/expenses", map[string]any{
		"payee": "Target", "description": "Order", "expense_date": "2026-12-01",
		"amount_minor": 4400, "tax_minor": 400, "paid_by_user_id": base2.alex.ID, "split_mode": "itemized",
		"items": []map[string]any{
			{"name": "Soap", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{base2.alex.ID, base2.sam.ID}},
			{"name": "Hat", "amount_minor": 3000, "quantity": 1, "assigned_user_ids": []string{base2.sam.ID}},
		},
	}, c2, nil)
	var parent2 ExpenseDetailDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &parent2)
	soap2ID = parent2.Items[0].ID
	_ = soapID
	scanRec := doInternalMultipart(t, base2.router, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds/scan", group2.ID, parent2.ID), "ret.jpg", "image/jpeg", jpg, "", c2)
	if scanRec.Code != http.StatusCreated {
		t.Fatalf("refund scan = %d: %s", scanRec.Code, scanRec.Body.String())
	}
	var scanResp ScanRefundReceiptResponse
	_ = json.Unmarshal(scanRec.Body.Bytes(), &scanResp)
	if scanResp.ParserMode != receipt.ModeGemini || scanResp.AmountMinor != 900 || len(scanResp.MatchedItems) != 1 || scanResp.MatchedItems[0].ExpenseItemID != soap2ID {
		t.Fatalf("unexpected scanResp: %+v", scanResp)
	}

	// Gemini 402 out-of-credits falls back cleanly to attach_only.
	store402, _ := newInternalTestStorage(t)
	base402 := newInternalAPITestBase(t, "test", "", "", func(_ *sql.DB, _ *sqlc.Queries, deps *Deps) {
		deps.Storage = store402
		deps.Receipts = stubRefundReceiptExtractor{err: genai.APIError{Code: http.StatusPaymentRequired, Status: "PAYMENT_REQUIRED", Message: "credits exhausted"}}
	})
	group402 := seedTestGroupForAttach(t, base402.queries, "grp_402", "Home", base402.alex.ID, base402.sam.ID, now)
	c402 := signInternalSessionCookie(t, base402.sessions, base402.alex.ID)
	rec = doInternalJSON(t, base402.router, "", http.MethodPost, "/api/groups/"+group402.ID+"/expenses", map[string]any{
		"payee": "Target", "description": "Order", "expense_date": "2026-12-01", "amount_minor": 2000,
		"paid_by_user_id": base402.alex.ID, "split_mode": "equal",
		"participants": []string{base402.alex.ID, base402.sam.ID},
	}, c402, nil)
	var parent402 ExpenseDetailDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &parent402)
	rec402 := doInternalMultipart(t, base402.router, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds/scan", group402.ID, parent402.ID), "r.jpg", "image/jpeg", jpg, "", c402)
	if rec402.Code != http.StatusCreated {
		t.Fatalf("402 fallback = %d: %s", rec402.Code, rec402.Body.String())
	}
	var resp402 ScanRefundReceiptResponse
	_ = json.Unmarshal(rec402.Body.Bytes(), &resp402)
	if resp402.ParserMode != receipt.ModeAttachOnly || len(resp402.Attachments) != 1 || len(resp402.Warnings) == 0 || !strings.Contains(resp402.Warnings[0], "Google AI Studio") {
		t.Fatalf("unexpected 402 fallback resp: %+v", resp402)
	}

	// allow_gemini=false on refunds/scan skips extraction.
	recNoAI := doInternalMultipart(t, base2.router, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds/scan", group2.ID, parent2.ID), "plain.jpg", "image/jpeg", jpg, "false", c2)
	var respNoAI ScanRefundReceiptResponse
	_ = json.Unmarshal(recNoAI.Body.Bytes(), &respNoAI)
	if respNoAI.ParserMode != receipt.ModeAttachOnly || len(respNoAI.MatchedItems) != 0 {
		t.Fatalf("allow_gemini=false refund scan = %+v", respNoAI)
	}

	// Create refund with scanned receipt, verify open & settled PATCH attach/add/remove/clear + no-op skip.
	rfRec := doInternalJSON(t, base2.router, "", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", group2.ID, parent2.ID), map[string]any{
		"description": "Soap Return", "refund_date": "2026-12-03", "mode": "items",
		"items":        []map[string]any{{"expense_item_id": soap2ID, "quantity": 1}},
		"amount_minor": 900, "receipt_uris": []string{scanResp.ReceiptURI},
	}, c2, nil)
	if rfRec.Code != http.StatusCreated {
		t.Fatalf("create refund = %d: %s", rfRec.Code, rfRec.Body.String())
	}
	var rf RefundDTO
	_ = json.Unmarshal(rfRec.Body.Bytes(), &rf)
	if len(rf.ReceiptAttachments) != 1 || rf.ReceiptURI != scanResp.ReceiptURI {
		t.Fatalf("created refund missing receipt: %+v", rf)
	}

	// No-op PATCH does not create another activity log row.
	beforeLogs, _ := base2.queries.ListGroupActivityLogs(ctx, group2.ID)
	noop := doInternalJSON(t, base2.router, "", http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", group2.ID, rf.ID), map[string]any{
		"receipt_uris": []string{scanResp.ReceiptURI},
	}, c2, nil)
	if noop.Code != http.StatusOK {
		t.Fatalf("noop patch = %d: %s", noop.Code, noop.Body.String())
	}
	afterLogs, _ := base2.queries.ListGroupActivityLogs(ctx, group2.ID)
	if len(afterLogs) != len(beforeLogs) {
		t.Fatalf("noop PATCH wrote activity log: before=%d after=%d", len(beforeLogs), len(afterLogs))
	}

	// Settle exact balance so a settlement checkpoint is created, then add/remove/clear pages on the settled refund.
	preLedRec := doInternalJSON(t, base2.router, "", http.MethodGet, "/api/groups/"+group2.ID+"/ledger", nil, c2, nil)
	var preLed LedgerResponse
	_ = json.Unmarshal(preLedRec.Body.Bytes(), &preLed)
	settleAmt := preLed.YourBalanceMinor
	if settleAmt <= 0 {
		t.Fatalf("expected positive balance for Alex before settle, got %d", settleAmt)
	}
	setRec := doInternalJSON(t, base2.router, "", http.MethodPost, "/api/groups/"+group2.ID+"/settlements", map[string]any{
		"from_user_id": base2.sam.ID, "to_user_id": base2.alex.ID, "amount_minor": settleAmt, "settled_date": "2026-12-04", "method": "venmo",
	}, c2, nil)
	if setRec.Code != http.StatusCreated {
		t.Fatalf("settle = %d: %s", setRec.Code, setRec.Body.String())
	}
	p2 := uploadAttachOnly(t, base2.router, group2.ID, "p2.jpg", "image/jpeg", jpg, c2)
	upd := doInternalJSON(t, base2.router, "", http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", group2.ID, rf.ID), map[string]any{
		"receipt_uris": []string{scanResp.ReceiptURI, p2.ReceiptURI},
	}, c2, nil)
	if upd.Code != http.StatusOK {
		t.Fatalf("settled refund add page = %d: %s", upd.Code, upd.Body.String())
	}
	rf = RefundDTO{}
	_ = json.Unmarshal(upd.Body.Bytes(), &rf)
	if !rf.IsSettled || len(rf.ReceiptAttachments) != 2 {
		t.Fatalf("settled refund add page: settled=%v atts=%d", rf.IsSettled, len(rf.ReceiptAttachments))
	}

	// Re-attaching own URI and deduplicating duplicates succeeds (200).
	dupUpd := doInternalJSON(t, base2.router, "", http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", group2.ID, rf.ID), map[string]any{
		"receipt_uris": []string{scanResp.ReceiptURI, scanResp.ReceiptURI, p2.ReceiptURI},
	}, c2, nil)
	if dupUpd.Code != http.StatusOK {
		t.Fatalf("dedup refund patch = %d: %s", dupUpd.Code, dupUpd.Body.String())
	}
	var rfDup RefundDTO
	_ = json.Unmarshal(dupUpd.Body.Bytes(), &rfDup)
	if len(rfDup.ReceiptAttachments) != 2 {
		t.Fatalf("expected 2 deduplicated attachments, got %d", len(rfDup.ReceiptAttachments))
	}

	// Over 10 URIs rejected with 422.
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("local://00000000-0000-4000-8000-%012d.jpg", i)
	}
	if rec11 := doInternalJSON(t, base2.router, "", http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", group2.ID, rf.ID), map[string]any{
		"receipt_uris": tooMany,
	}, c2, nil); rec11.Code != http.StatusUnprocessableEntity {
		t.Fatalf("11 receipt_uris = %d, want 422", rec11.Code)
	}

	// Verify backup export includes refund receipt_uri before clearing.
	expRec := doInternalJSON(t, base2.router, "", http.MethodGet, "/api/groups/"+group2.ID+"/export?format=json", nil, c2, nil)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export?format=json = %d: %s", expRec.Code, expRec.Body.String())
	}
	if !strings.Contains(expRec.Body.String(), scanResp.ReceiptURI) {
		t.Fatalf("export.json missing refund receipt_uri %q", scanResp.ReceiptURI)
	}

	// Remove 1 page on settled refund, then clear all with empty receipt_uris (precedence over receipt_uri).
	remUpd := doInternalJSON(t, base2.router, "", http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", group2.ID, rf.ID), map[string]any{
		"receipt_uris": []string{p2.ReceiptURI},
	}, c2, nil)
	if remUpd.Code != http.StatusOK {
		t.Fatalf("settled refund remove page = %d: %s", remUpd.Code, remUpd.Body.String())
	}
	var rfRem RefundDTO
	_ = json.Unmarshal(remUpd.Body.Bytes(), &rfRem)
	if !rfRem.IsSettled || len(rfRem.ReceiptAttachments) != 1 || rfRem.ReceiptURI != p2.ReceiptURI {
		t.Fatalf("unexpected after remove page: %+v", rfRem)
	}

	clearUpd := doInternalJSON(t, base2.router, "", http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", group2.ID, rf.ID), map[string]any{
		"receipt_uri":  p2.ReceiptURI,
		"receipt_uris": []string{},
	}, c2, nil)
	if clearUpd.Code != http.StatusOK {
		t.Fatalf("settled refund clear = %d: %s", clearUpd.Code, clearUpd.Body.String())
	}
	var rfClear RefundDTO
	_ = json.Unmarshal(clearUpd.Body.Bytes(), &rfClear)
	if !rfClear.IsSettled || len(rfClear.ReceiptAttachments) != 0 || rfClear.ReceiptURI != "" {
		t.Fatalf("expected cleared settled refund, got %+v", rfClear)
	}

	// Refund activity logs record receipt_count transitions.
	rfLogs, _ := base2.queries.ListGroupActivityLogs(ctx, group2.ID)
	sawRFCount2, sawRFCount0 := false, false
	for _, l := range rfLogs {
		if strings.Contains(l.Action, "refund") && strings.Contains(l.AfterJson.String, `"receipt_count":2`) {
			sawRFCount2 = true
		}
		if strings.Contains(l.Action, "refund") && strings.Contains(l.BeforeJson.String, `"receipt_count":1`) && !strings.Contains(l.AfterJson.String, `"receipt_count":1`) {
			sawRFCount0 = true
		}
	}
	if !sawRFCount2 || !sawRFCount0 {
		t.Fatalf("expected refund receipt_count transitions (saw2=%v saw0=%v)", sawRFCount2, sawRFCount0)
	}

	// Group ledger preserves zero-sum and OpenCycleNet == LifetimeNet after settled receipt edits.
	ledRec := doInternalJSON(t, base2.router, "", http.MethodGet, "/api/groups/"+group2.ID+"/ledger", nil, c2, nil)
	if ledRec.Code != http.StatusOK {
		t.Fatalf("ledger = %d: %s", ledRec.Code, ledRec.Body.String())
	}
	var led LedgerResponse
	_ = json.Unmarshal(ledRec.Body.Bytes(), &led)
	if led.OpenCycleNetMinor != led.YourBalanceMinor {
		t.Fatalf("open cycle net %d != lifetime net %d", led.OpenCycleNetMinor, led.YourBalanceMinor)
	}
	var sumLifetime int64
	for _, b := range led.Balances {
		sumLifetime += b.BalanceMinor
	}
	if sumLifetime != 0 {
		t.Fatalf("group lifetime net not zero-sum: %d", sumLifetime)
	}

	// Timeout fallback returns 201 attach_only with warning.
	storeTO, _ := newInternalTestStorage(t)
	baseTO := newInternalAPITestBase(t, "test", "", "", func(_ *sql.DB, _ *sqlc.Queries, deps *Deps) {
		deps.Storage = storeTO
		deps.Receipts = stubRefundReceiptExtractor{err: context.DeadlineExceeded}
	})
	groupTO := seedTestGroupForAttach(t, baseTO.queries, "grp_to", "Home", baseTO.alex.ID, baseTO.sam.ID, now)
	cTO := signInternalSessionCookie(t, baseTO.sessions, baseTO.alex.ID)
	toExpRec := doInternalJSON(t, baseTO.router, "", http.MethodPost, "/api/groups/"+groupTO.ID+"/expenses", map[string]any{
		"payee": "Target", "description": "Order", "expense_date": "2026-12-01", "amount_minor": 2000,
		"paid_by_user_id": baseTO.alex.ID, "split_mode": "equal", "participants": []string{baseTO.alex.ID, baseTO.sam.ID},
	}, cTO, nil)
	var parentTO ExpenseDetailDTO
	_ = json.Unmarshal(toExpRec.Body.Bytes(), &parentTO)
	recTO := doInternalMultipart(t, baseTO.router, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds/scan", groupTO.ID, parentTO.ID), "t.jpg", "image/jpeg", jpg, "", cTO)
	if recTO.Code != http.StatusCreated {
		t.Fatalf("timeout fallback = %d: %s", recTO.Code, recTO.Body.String())
	}
	var respTO ScanRefundReceiptResponse
	_ = json.Unmarshal(recTO.Body.Bytes(), &respTO)
	if respTO.ParserMode != receipt.ModeAttachOnly || len(respTO.Warnings) == 0 {
		t.Fatalf("expected attach_only warning on timeout, got %+v", respTO)
	}

	// Soft-delete parent expense (without active refunds) -> refunds/scan returns 409.
	delRec := doInternalJSON(t, baseTO.router, "", http.MethodDelete, fmt.Sprintf("/api/groups/%s/expenses/%s", groupTO.ID, parentTO.ID), nil, cTO, nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete parent = %d: %s", delRec.Code, delRec.Body.String())
	}
	confRec := doInternalMultipart(t, baseTO.router, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds/scan", groupTO.ID, parentTO.ID), "r.jpg", "image/jpeg", jpg, "", cTO)
	if confRec.Code != http.StatusConflict {
		t.Fatalf("deleted parent scan = %d, want 409", confRec.Code)
	}
}

func TestRefundReceiptSecurityGCAndMCP(t *testing.T) {
	store, rootDir := newInternalTestStorage(t)
	h := newMCPTestHarnessWithConfigure(t, nil, nil, 0, func(_ *sql.DB, _ *sqlc.Queries, deps *Deps) {
		deps.Storage = store
	})
	ctx := context.Background()
	now := db.NowRFC3339()
	groupA := seedTestGroupForAttach(t, h.queries, "grp_a", "Group A", h.alex.ID, h.sam.ID, now)
	outsider := seedUserForAttach(t, h.queries, "u_outsider", "outsider@example.com", "Outsider", now)
	groupB := seedTestGroupForAttach(t, h.queries, "grp_b", "Group B", outsider.ID, "", now)
	alexCookie := signInternalSessionCookie(t, h.sessions, h.alex.ID)
	outsiderCookie := signInternalSessionCookie(t, h.sessions, outsider.ID)
	jpg := attachTestJPEG(t)

	// Upload in group A and group B.
	attA := uploadAttachOnly(t, h.router, groupA.ID, "a.jpg", "image/jpeg", jpg, alexCookie)
	attB := uploadAttachOnly(t, h.router, groupB.ID, "b.jpg", "image/jpeg", jpg, outsiderCookie)

	// Attach attB to a group B expense so it stays referenced during GC testing below.
	eBRec := doInternalJSON(t, h.router, "", http.MethodPost, "/api/groups/"+groupB.ID+"/expenses", map[string]any{
		"payee": "Store B", "description": "Buy B", "expense_date": "2026-12-10", "amount_minor": 1500,
		"paid_by_user_id": outsider.ID, "split_mode": "personal",
		"receipt_uris": []string{attB.ReceiptURI},
	}, outsiderCookie, nil)
	if eBRec.Code != http.StatusCreated {
		t.Fatalf("create group B expense = %d: %s", eBRec.Code, eBRec.Body.String())
	}

	// Create expense in group A with attA attached.
	eRec := doInternalJSON(t, h.router, "", http.MethodPost, "/api/groups/"+groupA.ID+"/expenses", map[string]any{
		"payee": "Store", "description": "Buy", "expense_date": "2026-12-10", "amount_minor": 3000,
		"paid_by_user_id": h.alex.ID, "split_mode": "equal",
		"participants": []string{h.alex.ID, h.sam.ID},
		"receipt_uris": []string{attA.ReceiptURI},
	}, alexCookie, nil)
	var exp ExpenseDetailDTO
	_ = json.Unmarshal(eRec.Body.Bytes(), &exp)

	// Cross-group URI -> 403, expense->refund reuse -> 409, unknown URI -> 422.
	for _, tc := range []struct {
		uri  string
		want int
	}{
		{attB.ReceiptURI, http.StatusForbidden},
		{attA.ReceiptURI, http.StatusConflict},
		{"local://does-not-exist.jpg", http.StatusUnprocessableEntity},
	} {
		rec := doInternalJSON(t, h.router, "", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupA.ID, exp.ID), map[string]any{
			"refund_date": "2026-12-11", "mode": "proportional", "amount_minor": 1000, "receipt_uri": tc.uri,
		}, alexCookie, nil)
		if rec.Code != tc.want {
			t.Fatalf("refund with uri %q = %d, want %d: %s", tc.uri, rec.Code, tc.want, rec.Body.String())
		}
	}

	// Valid refund receipt upload & attach.
	refAtt := uploadAttachOnly(t, h.router, groupA.ID, "ref.jpg", "image/jpeg", jpg, alexCookie)
	rfRec := doInternalJSON(t, h.router, "", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupA.ID, exp.ID), map[string]any{
		"description": "Refund Item", "refund_date": "2026-12-11", "mode": "proportional", "amount_minor": 1000,
		"receipt_uris": []string{refAtt.ReceiptURI},
	}, alexCookie, nil)
	if rfRec.Code != http.StatusCreated {
		t.Fatalf("create refund = %d: %s", rfRec.Code, rfRec.Body.String())
	}
	var rf RefundDTO
	_ = json.Unmarshal(rfRec.Body.Bytes(), &rf)

	// Refund -> expense and refund -> refund URI reuse -> 409.
	if rec := doInternalJSON(t, h.router, "", http.MethodPatch, "/api/groups/"+groupA.ID+"/expenses/"+exp.ID, map[string]any{
		"receipt_uris": []string{attA.ReceiptURI, refAtt.ReceiptURI},
	}, alexCookie, nil); rec.Code != http.StatusConflict {
		t.Fatalf("refund->expense reuse = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if rec := doInternalJSON(t, h.router, "", http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", groupA.ID, exp.ID), map[string]any{
		"refund_date": "2026-12-12", "mode": "proportional", "amount_minor": 500, "receipt_uri": refAtt.ReceiptURI,
	}, alexCookie, nil); rec.Code != http.StatusConflict {
		t.Fatalf("refund->refund reuse = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// GET /api/attachments/{id}: member 200, outsider 403.
	if rec := doInternalJSON(t, h.router, "", http.MethodGet, refAtt.PreviewURL, nil, alexCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("member GET refund attachment = %d, want 200", rec.Code)
	}
	if rec := doInternalJSON(t, h.router, "", http.MethodGet, refAtt.PreviewURL, nil, outsiderCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider GET refund attachment = %d, want 403", rec.Code)
	}

	// MCP tools expose has_receipt: true and NEVER leak receipt_uri / receipt_uris / receipt_attachments.
	detailRes, detailBody := h.callTool(t, h.alexToken, "get_expense_detail", map[string]any{
		"group_id": groupA.ID, "expense_id": exp.ID,
	})
	rawDetail := detailRes.Content[0].Text
	for _, forbidden := range []string{"receipt_uri", "receipt_uris", "receipt_attachments", refAtt.ReceiptURI, attA.ReceiptURI} {
		if strings.Contains(rawDetail, forbidden) {
			t.Fatalf("get_expense_detail leaked %q: %s", forbidden, rawDetail)
		}
	}
	refundsList, _ := detailBody["refunds"].([]any)
	if len(refundsList) != 1 || refundsList[0].(map[string]any)["has_receipt"] != true {
		t.Fatalf("expected refund has_receipt=true in get_expense_detail, got %+v", detailBody["refunds"])
	}

	actRes, _ := h.callTool(t, h.alexToken, "list_activity_events", map[string]any{"group_id": groupA.ID, "limit": 20})
	rawAct := actRes.Content[0].Text
	for _, forbidden := range []string{"receipt_uri", "receipt_uris", "receipt_attachments", refAtt.ReceiptURI} {
		if strings.Contains(rawAct, forbidden) {
			t.Fatalf("list_activity_events leaked %q: %s", forbidden, rawAct)
		}
	}

	updRes, updBody := h.callTool(t, h.alexToken, "update_refunds", map[string]any{
		"group_id": groupA.ID, "updates": []map[string]any{{"refund_id": rf.ID, "note": "Updated note"}},
	})
	rawUpd := updRes.Content[0].Text
	for _, forbidden := range []string{"receipt_uri", "receipt_uris", "receipt_attachments", refAtt.ReceiptURI} {
		if strings.Contains(rawUpd, forbidden) {
			t.Fatalf("update_refunds leaked %q: %s", forbidden, rawUpd)
		}
	}
	if results, _ := updBody["results"].([]any); len(results) != 1 || results[0].(map[string]any)["refund"].(map[string]any)["has_receipt"] != true {
		t.Fatalf("expected has_receipt=true in update_refunds, got %+v", updBody)
	}

	// Soft-delete refund: outsider STILL gets 403 (before soft-delete 404), member gets 404, restore -> 200.
	if rec := doInternalJSON(t, h.router, "", http.MethodDelete, fmt.Sprintf("/api/groups/%s/refunds/%s", groupA.ID, rf.ID), nil, alexCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete refund = %d", rec.Code)
	}
	if rec := doInternalJSON(t, h.router, "", http.MethodGet, refAtt.PreviewURL, nil, outsiderCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider GET soft-deleted refund attachment = %d, want 403", rec.Code)
	}
	if rec := doInternalJSON(t, h.router, "", http.MethodGet, refAtt.PreviewURL, nil, alexCookie, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("member GET soft-deleted refund attachment = %d, want 404", rec.Code)
	}

	// Orphan GC protects soft-deleted refund attachment (>24h old) and deletes unreferenced orphan (>24h old).
	gcNow := time.Now().UTC().Add(48 * time.Hour)
	oldTime := gcNow.Add(-30 * time.Hour)
	orphanID := "orphan_rf_gc.jpg"
	orphanURI, err := store.Put(ctx, orphanID, jpg)
	if err != nil {
		t.Fatalf("put orphan: %v", err)
	}
	_ = os.Chtimes(filepath.Join(rootDir, orphanID), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(rootDir, refAtt.AttachmentID), oldTime, oldTime)
	gcRes, err := RunAttachmentGC(ctx, h.srvDB, store, gcNow, DefaultAttachmentGCMinAge)
	if err != nil {
		t.Fatalf("RunAttachmentGC: %v", err)
	}
	if gcRes.DeletedFiles != 1 {
		t.Fatalf("GC deleted %d files, want 1", gcRes.DeletedFiles)
	}
	if _, err := store.Open(ctx, orphanURI); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected orphan deleted, got err=%v", err)
	}
	if rc, err := store.Open(ctx, refAtt.ReceiptURI); err != nil {
		t.Fatalf("expected soft-deleted refund attachment kept by GC, got err=%v", err)
	} else {
		_ = rc.Close()
	}

	// Restore refund -> member can load attachment again (200).
	if rec := doInternalJSON(t, h.router, "", http.MethodPost, fmt.Sprintf("/api/groups/%s/refunds/%s/restore", groupA.ID, rf.ID), nil, alexCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("restore refund = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doInternalJSON(t, h.router, "", http.MethodGet, refAtt.PreviewURL, nil, alexCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("restored member GET refund attachment = %d, want 200", rec.Code)
	}
}

func seedUserForAttach(t *testing.T, q *sqlc.Queries, id, email, name, createdAt string) sqlc.User {
	t.Helper()
	u, err := q.CreateUser(context.Background(), sqlc.CreateUserParams{ID: id, Email: email, Name: name, CreatedAt: createdAt})
	if err != nil {
		t.Fatalf("create user %s: %v", id, err)
	}
	return u
}

func seedTestGroupForAttach(t *testing.T, q *sqlc.Queries, id, name, u1, u2, createdAt string) sqlc.Group {
	t.Helper()
	ctx := context.Background()
	g, err := q.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID: id, Name: name, DefaultSplitMode: "equal", DefaultSplitConfigJson: "{}", SimplifyDebts: 1, CategoryIconsJson: "{}", CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	for _, uid := range []string{u1, u2} {
		if uid == "" {
			continue
		}
		if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{GroupID: id, UserID: uid, Role: "member", JoinedAt: createdAt}); err != nil {
			t.Fatalf("add member %s: %v", uid, err)
		}
	}
	return g
}
