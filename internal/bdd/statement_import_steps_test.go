package bdd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/statement"
)

type bddStatementPDFSpy struct {
	calls    atomic.Int32
	model    string
	mu       sync.Mutex
	lastData []byte
	res      statement.ParseResult
	err      error
}

func (s *bddStatementPDFSpy) Extract(_ context.Context, req statement.PDFExtractRequest) (statement.ParseResult, error) {
	s.calls.Add(1)
	s.mu.Lock()
	s.lastData = append([]byte(nil), req.Data...)
	s.mu.Unlock()
	return s.res, s.err
}

func (s *bddStatementPDFSpy) receivedData() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.lastData...)
}

func registerStatementImportSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^a group "([^"]*)" with members "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)
	ctx.Step(`^"([^"]*)" default split is "([^"]*)"$`, sc.givenGroupDefaultSplitSimple)
	ctx.Step(`^"([^"]*)" already has an expense "([^"]*)" on "([^"]*)" for "([^"]*)" tagged "([^"]*)"$`, sc.givenUserAlreadyHasExpense)

	ctx.Step(`^"([^"]*)" uploads a statement file "([^"]*)" for parsing$`, sc.whenUploadsStatementFile)
	ctx.Step(`^the parse response succeeds with normalized candidate rows$`, sc.thenParseSucceedsWithRows)
	ctx.Step(`^zero raw statement files exist in the attachment storage or database blobs$`, sc.thenZeroRawStatementFiles)
	ctx.Step(`^"([^"]*)" uploads a PDF statement "([^"]*)" with Gemini opt-in disabled$`, sc.whenUploadsLocalPDFOptInDisabled)
	ctx.Step(`^zero raw PDF files exist on disk or in storage$`, sc.thenZeroRawStatementFiles)

	ctx.Step(`^"([^"]*)" uploads a "([^"]*)" CSV containing a purchase, a merchant refund, and an autopay payment$`, sc.whenUploadsBankCSV)
	ctx.Step(`^the detected source is "([^"]*)"$`, sc.thenDetectedSourceIs)
	ctx.Step(`^the autopay/bill-payment row is excluded$`, sc.thenAutopayExcluded)
	ctx.Step(`^the purchase row has is_refund "([^"]*)" and the refund row has is_refund "([^"]*)"$`, sc.thenPurchaseAndRefundFlags)

	ctx.Step(`^"([^"]*)" uploads an unstructured PDF statement "([^"]*)"$`, sc.whenUploadsUnstructuredPDFAuto)
	ctx.Step(`^"([^"]*)" uploads an unstructured PDF statement "([^"]*)" with Gemini opt-in unchecked$`, sc.whenUploadsUnstructuredPDFOptInOff)
	ctx.Step(`^the backend does NOT send the PDF bytes to Gemini$`, sc.thenBackendDidNotCallGeminiPDF)
	ctx.Step(`^informs the user they can opt in per upload to use transient Gemini extraction$`, sc.thenInformsOptInRetry)
	ctx.Step(`^"([^"]*)" re-uploads "([^"]*)" with the explicit per-upload Gemini opt-in toggle enabled$`, sc.whenReuploadsUnstructuredPDFOptInOn)
	ctx.Step(`^the backend sends the PDF bytes transiently in memory to "([^"]*)"$`, sc.thenBackendSentPDFToGeminiModel)
	ctx.Step(`^still discards the raw PDF bytes immediately after returning candidate rows$`, sc.thenZeroRawStatementFiles)

	ctx.Step(`^"([^"]*)" uploads a Citi CSV containing:$`, sc.whenUploadsCitiCSVTable)
	ctx.Step(`^"([^"]*)" is flagged as a possible duplicate of "([^"]*)" and defaulted unchecked$`, sc.thenRowFlaggedDuplicateUnchecked)
	ctx.Step(`^"([^"]*)" is flagged as a refund suggesting parent expense "([^"]*)"$`, sc.thenRowFlaggedRefundParent)
	ctx.Step(`^"([^"]*)" is defaulted checked as a new expense using the "([^"]*)" default split$`, sc.thenRowDefaultedCheckedDefaultSplit)
	ctx.Step(`^"([^"]*)" omits duplicate auto-suggested tag "([^"]*)" under category "([^"]*)"$`, sc.thenRowOmitsDuplicateTagUnderCategory)

	ctx.Step(`^"([^"]*)" parses "([^"]*)" creating private draft "([^"]*)"$`, sc.givenUserParsesCreatingDraft)
	ctx.Step(`^"([^"]*)" attempts to list or open draft "([^"]*)"$`, sc.whenUserAttemptsListOrOpenDraft)
	ctx.Step(`^the request is rejected with HTTP 403 Forbidden$`, sc.thenRejectedWith403)
	ctx.Step(`^"([^"]*)" reloads the browser and returns days later$`, sc.whenUserReloadsLater)
	ctx.Step(`^draft "([^"]*)" is still available with all edits intact \(no automatic expiration\)$`, sc.thenDraftStillAvailable)

	ctx.Step(`^"([^"]*)" has private draft "([^"]*)" containing "([^"]*)" \(\$([0-9.]+)\) and refund "([^"]*)" \(\$([0-9.]+)\)$`, sc.givenUserHasDraftWithTwoRows)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" description to "([^"]*)" and tags to "([^"]*)" inside the draft$`, sc.whenUserEditsDraftRowDescAndTags)
	ctx.Step(`^links "([^"]*)" to parent expense "([^"]*)"$`, sc.whenUserLinksRefundRowToParent)
	ctx.Step(`^clicks "Commit Selected"$`, sc.whenUserClicksCommitSelected)
	ctx.Step(`^"([^"]*)" \(\$([0-9.]+)\) is added above the settlement line tagged "([^"]*)"$`, sc.thenExpenseAddedAboveLineTagged)
	ctx.Step(`^a confirmed "\$([0-9.]+)" linked refund on "([^"]*)" is added above the settlement line$`, sc.thenConfirmedRefundAboveLine)
	ctx.Step(`^draft "([^"]*)" marks those rows committed \(or clears when all rows are committed or discarded\)$`, sc.thenDraftMarksRowsCommitted)

	ctx.Step(`^"([^"]*)" has private draft "([^"]*)" containing "([^"]*)" \(\$([0-9.]+)\)$`, sc.givenUserHasDraftWithOneRow)
	ctx.Step(`^"([^"]*)" adds metadata pairs "([^"]*)"="([^"]*)" and "([^"]*)"="([^"]*)" to "([^"]*)" in draft "([^"]*)"$`, sc.whenUserAddsDraftRowMetadataPairs)
	ctx.Step(`^reloads the browser$`, sc.whenReloadsDraftBrowser)
	ctx.Step(`^"([^"]*)" in draft "([^"]*)" still displays metadata pairs "([^"]*)"="([^"]*)" and "([^"]*)"="([^"]*)"$`, sc.thenDraftRowStillDisplaysMetadataPairs)
	ctx.Step(`^"([^"]*)" clicks "Commit Selected"$`, sc.whenActorClicksCommitSelected)
	ctx.Step(`^the committed "([^"]*)" expense includes metadata "([^"]*)"="([^"]*)" and "([^"]*)"="([^"]*)"$`, sc.thenCommittedExpenseIncludesMetadataPairs)

	ctx.Step(`^"([^"]*)" inspects and parses a synthetic Splitwise JSON export with a placeholder member "([^"]*)" and an opening balance cutoff$`, sc.whenInspectsAndParsesSplitwiseJSON)
	ctx.Step(`^the Splitwise draft includes an opening balance carry-forward expense and an inverted settlement payment$`, sc.thenSplitwiseDraftHasOpeningAndInvertedSettlement)
	ctx.Step(`^placeholder member "([^"]*)" is not yet in "([^"]*)" before commit$`, sc.thenPlaceholderNotInGroupYet)
	ctx.Step(`^placeholder member "([^"]*)" is enrolled in "([^"]*)" as a non-loginable member$`, sc.thenPlaceholderEnrolledAsStub)
	ctx.Step(`^the committed Splitwise settlement and expense are persisted chronologically with notes$`, sc.thenSplitwiseCommittedChronologicallyWithNotes)
	ctx.Step(`^"([^"]*)" edits "([^"]*)" category to "([^"]*)" and split_mode to "([^"]*)" inside draft "([^"]*)"$`, sc.whenUserEditsDraftRowCatAndSplitMode)
	ctx.Step(`^the committed "([^"]*)" expense has category "([^"]*)", split_mode "([^"]*)", and "([^"]*)" balance impact on "([^"]*)"$`, sc.thenCommittedExpenseCatSplitAndImpact)
	ctx.Step(`^GET import-batches items for draft "([^"]*)" returns (\d+) committed entries with live entity IDs$`, sc.thenImportBatchItemsReturnsEntries)
}

func (sc *scenarioContext) givenGroupDefaultSplitSimple(groupName, mode string) error {
	groupID, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	code, body, _, err := sc.do(http.MethodPatch, "/api/groups/"+groupID+"/default-split", map[string]any{
		"default_split_mode":   mode,
		"default_split_config": map[string]any{},
	}, sc.activeUserID)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("set default split failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) givenUserAlreadyHasExpense(userName, desc, date, amountStr, tagsCSV string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	cents, err := parseDollarMinor(amountStr)
	if err != nil {
		return err
	}
	var tags []string
	for _, t := range strings.Split(tagsCSV, ",") {
		if tr := strings.TrimSpace(t); tr != "" {
			tags = append(tags, tr)
		}
	}
	var created api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    date,
		"amount_minor":    cents,
		"paid_by_user_id": u.ID,
		"tags":            tags,
	}, u.ID, &created)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("seed expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.expensesByDesc[desc] = created.ID
	return nil
}

func (sc *scenarioContext) uploadStatementAPI(asUserID, filename string, data []byte, allowGemini string) (int, []byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	hdr.Set("Content-Type", "application/octet-stream")
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return 0, nil, err
	}
	if _, err := part.Write(data); err != nil {
		return 0, nil, err
	}
	if allowGemini != "" {
		if err := mw.WriteField("allow_gemini_pdf", allowGemini); err != nil {
			return 0, nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return 0, nil, err
	}

	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/groups/%s/imports/parse", sc.server.URL, sc.activeGroup), &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c, err := sc.cookieFor(asUserID)
	if err != nil {
		return 0, nil, err
	}
	req.AddCookie(c)

	resp, err := sc.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	sc.lastStatus = resp.StatusCode
	sc.lastBody = body
	sc.lastResp = resp
	if resp.StatusCode == http.StatusCreated {
		var draft api.ImportDraftDTO
		if err := json.Unmarshal(body, &draft); err != nil {
			return resp.StatusCode, body, fmt.Errorf("decode ImportDraftDTO: %w", err)
		}
		sc.lastImportDraft = &draft
	}
	return resp.StatusCode, body, nil
}

func sampleCitiCSV() []byte {
	return []byte("Status,Date,Description,Debit,Credit\n" +
		"Cleared,2026-12-22,BLUE BOTTLE COFFEE,14.75,\n" +
		"Cleared,2026-12-19,TRADER JOE'S #122,,-18.00\n" +
		"Cleared,2026-12-23,AUTOPAY PAYMENT - THANK YOU,,-500.00\n")
}

func sampleLocalPDF() []byte {
	return []byte("%PDF-1.4\n1 0 obj\n<< /Length 56 >>\nstream\nBT (2026-12-20 BLUE BOTTLE COFFEE 14.75) Tj ET\nendstream\nendobj\n%%EOF\n")
}

func sampleUnstructuredPDF() []byte {
	return []byte("%PDF-1.4\n1 0 obj\n<< /Length 34 >>\nstream\nBT (Scanned image only) Tj ET\nendstream\nendobj\n%%EOF\n")
}

func (sc *scenarioContext) whenUploadsStatementFile(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, err := sc.uploadStatementAPI(u.ID, filename, sampleCitiCSV(), "")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("upload %s failed (%d): %s", filename, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenParseSucceedsWithRows() error {
	if sc.lastStatus != http.StatusCreated || sc.lastImportDraft == nil {
		return fmt.Errorf("expected 201 parse response, got %d (%s)", sc.lastStatus, string(sc.lastBody))
	}
	if len(sc.lastImportDraft.Rows) == 0 {
		return fmt.Errorf("expected candidate rows in draft")
	}
	return nil
}

func (sc *scenarioContext) thenZeroRawStatementFiles() error {
	entries, err := os.ReadDir(sc.tempDir)
	if err != nil {
		return fmt.Errorf("read storage dir: %w", err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("expected 0 files in attachment storage dir, found %d", len(entries))
	}
	var count int
	if err := sc.sqlDB.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&count); err != nil {
		return fmt.Errorf("count attachments: %w", err)
	}
	if count != 0 {
		return fmt.Errorf("expected 0 rows in attachments table, found %d", count)
	}
	// Verify raw CSV/PDF file markers are never persisted in import draft tables.
	var leaked int
	if err := sc.sqlDB.QueryRow(`
		SELECT COUNT(*) FROM import_drafts
		WHERE warnings_json LIKE '%AUTOPAY PAYMENT%' OR warnings_json LIKE '%PDF-1.4%' OR warnings_json LIKE '%Scanned image only%'
	`).Scan(&leaked); err != nil {
		return fmt.Errorf("check import_drafts for raw bytes: %w", err)
	}
	if leaked != 0 {
		return fmt.Errorf("raw statement content leaked into import_drafts")
	}
	if err := sc.sqlDB.QueryRow(`
		SELECT COUNT(*) FROM import_draft_rows
		WHERE description LIKE '%AUTOPAY PAYMENT%' OR description LIKE '%PDF-1.4%' OR description LIKE '%Scanned image only%'
	`).Scan(&leaked); err != nil {
		return fmt.Errorf("check import_draft_rows for raw bytes: %w", err)
	}
	if leaked != 0 {
		return fmt.Errorf("raw statement content leaked into import_draft_rows")
	}
	return nil
}

func (sc *scenarioContext) whenUploadsLocalPDFOptInDisabled(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, err := sc.uploadStatementAPI(u.ID, filename, sampleLocalPDF(), "false")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("upload local PDF %s failed (%d): %s", filename, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUploadsBankCSV(userName, source string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	var csv string
	switch source {
	case "usaa":
		csv = "Date,Description,Original Description,Category,Amount,Status\n" +
			"2026-12-21,SAFEWAY #100,SAFEWAY #100,Groceries,-42.50,Posted\n" +
			"2026-12-22,TRADER JOE'S #122,TRADER JOE'S #122,Groceries,18.00,Posted\n" +
			"2026-12-23,AUTOPAY PAYMENT - THANK YOU,AUTOPAY PAYMENT - THANK YOU,Payment,500.00,Posted\n"
	case "citi":
		csv = "Status,Date,Description,Debit,Credit\n" +
			"Cleared,2026-12-21,SAFEWAY #100,42.50,\n" +
			"Cleared,2026-12-22,TRADER JOE'S #122,,-18.00\n" +
			"Cleared,2026-12-23,ONLINE PAYMENT - THANK YOU,,-500.00\n"
	case "usbank":
		csv = "Date,Transaction,Name,Memo,Amount\n" +
			"12/21/2026,DEBIT,SAFEWAY #100,GROCERY,-42.50\n" +
			"12/22/2026,CREDIT,TRADER JOE'S #122,REFUND,18.00\n" +
			"12/23/2026,CREDIT,PAYMENT RECEIVED,AUTOPAY,500.00\n"
	case "bilt":
		csv = "Transaction Date,Post Date,Description,Category,Type,Amount\n" +
			"12/21/2026,12/22/2026,SAFEWAY #100,Groceries,Sale,-42.50\n" +
			"12/22/2026,12/23/2026,TRADER JOE'S #122,Groceries,Return,18.00\n" +
			"12/23/2026,12/23/2026,PAYMENT - THANK YOU,Payment,Payment,500.00\n"
	case "splitwise":
		csv = "Date,Description,Category,Cost,Currency\n" +
			"2026-12-21,SAFEWAY #100,Groceries,42.50,USD\n" +
			"2026-12-22,TRADER JOE'S #122,Groceries,-18.00,USD\n" +
			"2026-12-23,Total balance,,0.00,USD\n"
	default:
		return fmt.Errorf("unknown CSV source %q", source)
	}
	code, body, err := sc.uploadStatementAPI(u.ID, source+".csv", []byte(csv), "")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("upload %s CSV failed (%d): %s", source, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenDetectedSourceIs(want string) error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no draft parsed")
	}
	if sc.lastImportDraft.Source != want {
		return fmt.Errorf("source = %q, want %q", sc.lastImportDraft.Source, want)
	}
	return nil
}

func (sc *scenarioContext) thenAutopayExcluded() error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no draft parsed")
	}
	if len(sc.lastImportDraft.Rows) != 2 {
		return fmt.Errorf("expected 2 rows (autopay excluded), got %d: %+v", len(sc.lastImportDraft.Rows), sc.lastImportDraft.Rows)
	}
	for _, r := range sc.lastImportDraft.Rows {
		low := strings.ToLower(r.Description)
		if strings.Contains(low, "autopay") || strings.Contains(low, "payment received") || strings.Contains(low, "total balance") {
			return fmt.Errorf("autopay row leaked into draft: %+v", r)
		}
	}
	return nil
}

func (sc *scenarioContext) thenPurchaseAndRefundFlags(purchaseFlag, refundFlag string) error {
	if sc.lastImportDraft == nil || len(sc.lastImportDraft.Rows) < 2 {
		return fmt.Errorf("expected at least 2 draft rows")
	}
	gotPurchase := fmt.Sprintf("%t", sc.lastImportDraft.Rows[0].IsRefund)
	gotRefund := fmt.Sprintf("%t", sc.lastImportDraft.Rows[1].IsRefund)
	if gotPurchase != purchaseFlag || gotRefund != refundFlag {
		return fmt.Errorf("is_refund flags = (%s, %s), want (%s, %s)", gotPurchase, gotRefund, purchaseFlag, refundFlag)
	}
	return nil
}

func (sc *scenarioContext) whenUploadsUnstructuredPDFAuto(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, err := sc.uploadStatementAPI(u.ID, filename, sampleUnstructuredPDF(), "")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("auto fallback PDF upload failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUploadsUnstructuredPDFOptInOff(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	_, _, err = sc.uploadStatementAPI(u.ID, filename, sampleUnstructuredPDF(), "false")
	return err
}

func (sc *scenarioContext) thenBackendDidNotCallGeminiPDF() error {
	if sc.statementPDFSpy == nil {
		return fmt.Errorf("missing statementPDFSpy")
	}
	if sc.statementPDFSpy.calls.Load() != 0 {
		return fmt.Errorf("expected 0 Gemini PDF calls, got %d", sc.statementPDFSpy.calls.Load())
	}
	if sc.lastStatus != http.StatusUnprocessableEntity {
		return fmt.Errorf("expected 422 status, got %d (%s)", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) thenInformsOptInRetry() error {
	low := strings.ToLower(string(sc.lastBody))
	if !strings.Contains(low, "gemini") || !strings.Contains(low, "pdf_local_extraction_failed") {
		return fmt.Errorf("expected opt-in retry guidance in %s", string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenReuploadsUnstructuredPDFOptInOn(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, err := sc.uploadStatementAPI(u.ID, filename, sampleUnstructuredPDF(), "true")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("opt-in re-upload failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) thenBackendSentPDFToGeminiModel(wantModel string) error {
	if sc.statementPDFSpy == nil {
		return fmt.Errorf("missing statementPDFSpy")
	}
	if sc.statementPDFSpy.calls.Load() != 1 {
		return fmt.Errorf("expected 1 Gemini PDF call, got %d", sc.statementPDFSpy.calls.Load())
	}
	if !bytes.Equal(sc.statementPDFSpy.receivedData(), sampleUnstructuredPDF()) {
		return fmt.Errorf("expected uploaded PDF bytes to be sent to extractor transiently in memory")
	}
	if sc.statementPDFSpy.model != wantModel {
		return fmt.Errorf("model = %q, want %q", sc.statementPDFSpy.model, wantModel)
	}
	if sc.lastImportDraft == nil || sc.lastImportDraft.ParserMode != statement.ModeGeminiPDF {
		return fmt.Errorf("expected gemini_pdf parser mode, got %+v", sc.lastImportDraft)
	}
	return nil
}

func (sc *scenarioContext) whenUploadsCitiCSVTable(userName string, table *godog.Table) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	var buf strings.Builder
	for _, row := range table.Rows {
		cells := make([]string, len(row.Cells))
		for i, c := range row.Cells {
			cells[i] = strings.TrimSpace(c.Value)
		}
		buf.WriteString(strings.Join(cells, ","))
		buf.WriteByte('\n')
	}
	code, body, err := sc.uploadStatementAPI(u.ID, "citi.csv", []byte(buf.String()), "")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("upload Citi CSV table failed (%d): %s", code, string(body))
	}
	return nil
}

func (sc *scenarioContext) findDraftRowByDesc(desc string) (*api.ImportDraftRowDTO, error) {
	if sc.lastImportDraft == nil {
		return nil, fmt.Errorf("no active import draft")
	}
	for i := range sc.lastImportDraft.Rows {
		if sc.lastImportDraft.Rows[i].Description == desc {
			return &sc.lastImportDraft.Rows[i], nil
		}
	}
	return nil, fmt.Errorf("row %q not found in draft %+v", desc, sc.lastImportDraft.Rows)
}

func (sc *scenarioContext) thenRowFlaggedDuplicateUnchecked(rowDesc, existingDesc string) error {
	row, err := sc.findDraftRowByDesc(rowDesc)
	if err != nil {
		return err
	}
	if row.DuplicateOfDescription != existingDesc {
		return fmt.Errorf("row %q duplicate_of_description = %q, want %q", rowDesc, row.DuplicateOfDescription, existingDesc)
	}
	if row.Selected {
		return fmt.Errorf("expected duplicate row %q to default unchecked", rowDesc)
	}
	return nil
}

func (sc *scenarioContext) thenRowFlaggedRefundParent(rowDesc, parentDesc string) error {
	row, err := sc.findDraftRowByDesc(rowDesc)
	if err != nil {
		return err
	}
	if !row.IsRefund {
		return fmt.Errorf("expected row %q to be flagged is_refund=true", rowDesc)
	}
	if row.SuggestedParentDesc != parentDesc {
		return fmt.Errorf("row %q suggested_parent_description = %q, want %q", rowDesc, row.SuggestedParentDesc, parentDesc)
	}
	return nil
}

func (sc *scenarioContext) thenRowDefaultedCheckedDefaultSplit(rowDesc, groupName string) error {
	row, err := sc.findDraftRowByDesc(rowDesc)
	if err != nil {
		return err
	}
	groupID, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	if sc.lastImportDraft.TargetGroupID != groupID {
		return fmt.Errorf("draft target_group_id = %q, want %q", sc.lastImportDraft.TargetGroupID, groupID)
	}
	if row.IsRefund || !row.Selected || row.SplitMode != "default" {
		return fmt.Errorf("expected row %q to be selected expense using default split, got %+v", rowDesc, row)
	}
	var grpDetail api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/groups/"+groupID, nil, sc.activeUserID, &grpDetail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("fetch group %q failed (%d): %s %v", groupName, code, string(body), err)
	}
	if grpDetail.DefaultSplitMode != "equal" {
		return fmt.Errorf("expected group %q default_split_mode=equal, got %q", groupName, grpDetail.DefaultSplitMode)
	}
	return nil
}

func (sc *scenarioContext) thenRowOmitsDuplicateTagUnderCategory(rowDesc, tag, category string) error {
	row, err := sc.findDraftRowByDesc(rowDesc)
	if err != nil {
		return err
	}
	if row.Category != category {
		return fmt.Errorf("row %q category = %q, want %q", rowDesc, row.Category, category)
	}
	if slices.Contains(row.Tags, tag) {
		return fmt.Errorf("row %q tags %v should omit duplicate category tag %q", rowDesc, row.Tags, tag)
	}
	return nil
}

func (sc *scenarioContext) givenUserParsesCreatingDraft(userName, filename, alias string) error {
	if err := sc.whenUploadsStatementFile(userName, filename); err != nil {
		return err
	}
	sc.draftsByAlias[alias] = sc.lastImportDraft.ID
	sc.activeUserID = sc.lastImportDraft.OwnerUserID
	return nil
}

func (sc *scenarioContext) whenUserAttemptsListOrOpenDraft(userName, alias string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	draftID := sc.draftsByAlias[alias]
	var listRes struct {
		Drafts []api.ImportDraftSummaryDTO `json:"drafts"`
	}
	listCode, listBody, err := sc.doJSON(http.MethodGet, "/api/import-drafts?group_id="+sc.activeGroup, nil, u.ID, &listRes)
	if err != nil {
		return err
	}
	if listCode != http.StatusOK || len(listRes.Drafts) != 0 {
		return fmt.Errorf("expected empty draft list for %s, got (%d) %s", userName, listCode, string(listBody))
	}
	if sc.lastImportDraft != nil && len(sc.lastImportDraft.Rows) > 0 {
		rowID := sc.lastImportDraft.Rows[0].ID
		for _, tc := range []struct {
			method string
			path   string
			body   any
		}{
			{http.MethodPatch, "/api/import-drafts/" + draftID + "/rows/" + rowID, map[string]any{"description": "Hack"}},
			{http.MethodDelete, "/api/import-drafts/" + draftID + "/rows/" + rowID, nil},
			{http.MethodPost, "/api/import-drafts/" + draftID + "/commit", nil},
			{http.MethodDelete, "/api/import-drafts/" + draftID, nil},
		} {
			code, _, _, err := sc.do(tc.method, tc.path, tc.body, u.ID)
			if err != nil {
				return err
			}
			if code != http.StatusForbidden {
				return fmt.Errorf("expected 403 for %s %s %s, got %d", userName, tc.method, tc.path, code)
			}
		}
	}
	_, _, _, err = sc.do(http.MethodGet, "/api/import-drafts/"+draftID, nil, u.ID)
	return err
}

func (sc *scenarioContext) thenRejectedWith403() error {
	if sc.lastStatus != http.StatusForbidden {
		return fmt.Errorf("expected 403 Forbidden, got %d (%s)", sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) whenUserReloadsLater(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sc.activeUserID = u.ID
	if sc.lastImportDraft != nil && len(sc.lastImportDraft.Rows) > 0 {
		// Make an edit and backdate timestamps in When (never in Then) to verify persistence with no expiration.
		row := sc.lastImportDraft.Rows[0]
		var updated api.ImportDraftDTO
		code, body, err := sc.doJSON(http.MethodPatch, "/api/import-drafts/"+row.DraftID+"/rows/"+row.ID, map[string]any{
			"description": "Persisted Edited Coffee",
		}, u.ID, &updated)
		if err != nil || code != http.StatusOK {
			return fmt.Errorf("edit draft row before reload failed (%d): %s %v", code, string(body), err)
		}
		sc.lastImportDraft = &updated
		if _, err := sc.sqlDB.Exec(`
			UPDATE import_drafts
			SET created_at = '2020-01-01T00:00:00.000000000Z',
			    updated_at = '2020-01-01T00:00:00.000000000Z'
			WHERE id = ?
		`, sc.lastImportDraft.ID); err != nil {
			return fmt.Errorf("backdate draft timestamps: %w", err)
		}
	}
	return nil
}

func (sc *scenarioContext) thenDraftStillAvailable(alias string) error {
	draftID := sc.draftsByAlias[alias]
	var draft api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/import-drafts/"+draftID, nil, sc.activeUserID, &draft)
	if err != nil {
		return err
	}
	if code != http.StatusOK || draft.ID != draftID || len(draft.Rows) == 0 {
		return fmt.Errorf("draft %s not available (%d): %s", alias, code, string(body))
	}
	if draft.Rows[0].Description != "Persisted Edited Coffee" {
		return fmt.Errorf("expected persisted edit intact, got %q", draft.Rows[0].Description)
	}
	return nil
}

func (sc *scenarioContext) givenUserHasDraftWithTwoRows(userName, alias, desc1, amt1Str, desc2, amt2Str string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	csv := fmt.Sprintf("date,description,debit,credit\n2026-12-22,%s,%s,\n2026-12-19,%s,,%s\n", desc1, amt1Str, desc2, amt2Str)
	code, body, err := sc.uploadStatementAPI(u.ID, "d1.csv", []byte(csv), "")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create draft %s failed (%d): %s", alias, code, string(body))
	}
	sc.draftsByAlias[alias] = sc.lastImportDraft.ID
	sc.activeUserID = u.ID

	// Clear suggested parent on the refund row so the subsequent "links ..." step truly tests linking an unlinked refund.
	refRow, err := sc.findDraftRowByDesc(desc2)
	if err != nil {
		return err
	}
	var updated api.ImportDraftDTO
	pCode, pBody, err := sc.doJSON(http.MethodPatch, "/api/import-drafts/"+refRow.DraftID+"/rows/"+refRow.ID, map[string]any{
		"suggested_parent_expense_id": "",
		"selected":                    false,
	}, u.ID, &updated)
	if err != nil || pCode != http.StatusOK {
		return fmt.Errorf("clear refund link failed (%d): %s %v", pCode, string(pBody), err)
	}
	sc.lastImportDraft = &updated
	return nil
}

func (sc *scenarioContext) whenUserEditsDraftRowDescAndTags(userName, rowDesc, newDesc, tagsCSV string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	row, err := sc.findDraftRowByDesc(rowDesc)
	if err != nil {
		return err
	}
	var tags []string
	for _, t := range strings.Split(tagsCSV, ",") {
		if tr := strings.TrimSpace(t); tr != "" {
			tags = append(tags, tr)
		}
	}
	var updated api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodPatch, "/api/import-drafts/"+row.DraftID+"/rows/"+row.ID, map[string]any{
		"description": newDesc,
		"tags":        tags,
	}, u.ID, &updated)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("edit draft row failed (%d): %s", code, string(body))
	}
	sc.lastImportDraft = &updated
	return nil
}

func (sc *scenarioContext) whenUserLinksRefundRowToParent(rowDesc, parentDesc string) error {
	row, err := sc.findDraftRowByDesc(rowDesc)
	if err != nil {
		return err
	}
	parentID, ok := sc.expensesByDesc[parentDesc]
	if !ok {
		return fmt.Errorf("unknown parent expense %q", parentDesc)
	}
	var updated api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodPatch, "/api/import-drafts/"+row.DraftID+"/rows/"+row.ID, map[string]any{
		"suggested_parent_expense_id": parentID,
		"selected":                    true,
	}, sc.activeUserID, &updated)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("link refund row failed (%d): %s", code, string(body))
	}
	sc.lastImportDraft = &updated
	return nil
}

func (sc *scenarioContext) whenUserClicksCommitSelected() error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active import draft")
	}
	var out api.CommitImportDraftResponse
	code, body, err := sc.doJSON(http.MethodPost, "/api/import-drafts/"+sc.lastImportDraft.ID+"/commit", nil, sc.activeUserID, &out)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("commit draft failed (%d): %s", code, string(body))
	}
	sc.lastCommitResp = &out
	sc.lastImportDraft = &out.Draft
	return nil
}

func (sc *scenarioContext) thenExpenseAddedAboveLineTagged(desc, amtStr, tagsCSV string) error {
	cents, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	ledgerResp, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, exp := range ledgerResp.OpenExpenses {
		if exp.Description == desc {
			if exp.AmountMinor != cents {
				return fmt.Errorf("expense %q amount_minor = %d, want %d", desc, exp.AmountMinor, cents)
			}
			for _, want := range strings.Split(tagsCSV, ",") {
				tag := strings.TrimSpace(want)
				if !slices.Contains(exp.Tags, tag) {
					return fmt.Errorf("expense %q tags %v missing %q", desc, exp.Tags, tag)
				}
			}
			return nil
		}
	}
	return fmt.Errorf("expense %q not found in open cycle", desc)
}

func (sc *scenarioContext) thenConfirmedRefundAboveLine(amtStr, parentDesc string) error {
	cents, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	ledgerResp, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, ref := range ledgerResp.OpenRefunds {
		if ref.ExpenseDescription == parentDesc {
			if ref.AmountMinor != cents || ref.Status != "confirmed" {
				return fmt.Errorf("refund unexpected: %+v", ref)
			}
			return nil
		}
	}
	return fmt.Errorf("confirmed refund on %q not found in open cycle", parentDesc)
}

func (sc *scenarioContext) thenDraftMarksRowsCommitted(alias string) error {
	draftID := sc.draftsByAlias[alias]
	var draft api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/import-drafts/"+draftID, nil, sc.activeUserID, &draft)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("reload draft %s failed (%d): %s", alias, code, string(body))
	}
	for _, r := range draft.Rows {
		if r.CommittedAt == "" {
			return fmt.Errorf("row %q not marked committed: %+v", r.Description, r)
		}
		if r.IsRefund && r.CommittedRefundID == "" {
			return fmt.Errorf("refund row %q missing committed_refund_id", r.Description)
		}
		if !r.IsRefund && r.CommittedExpenseID == "" {
			return fmt.Errorf("expense row %q missing committed_expense_id", r.Description)
		}
	}
	if draft.UncommittedRows != 0 {
		return fmt.Errorf("expected 0 uncommitted rows, got %d", draft.UncommittedRows)
	}
	return nil
}

func (sc *scenarioContext) givenUserHasDraftWithOneRow(userName, alias, desc, amtStr string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sc.activeUserID = u.ID
	csv := fmt.Sprintf("Date,Description,Amount\n2026-12-22,%s,-%s\n", desc, amtStr)
	code, body, err := sc.uploadStatementAPI(u.ID, "draft-meta.csv", []byte(csv), "")
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("upload draft %s failed (%d): %s", alias, code, string(body))
	}
	var draft api.ImportDraftDTO
	if err := json.Unmarshal(body, &draft); err != nil {
		return fmt.Errorf("decode draft %s: %w", alias, err)
	}
	sc.lastImportDraft = &draft
	sc.draftsByAlias[alias] = draft.ID
	return nil
}

func (sc *scenarioContext) whenUserAddsDraftRowMetadataPairs(userName, k1, v1, k2, v2, desc, alias string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sc.activeUserID = u.ID
	draftID := sc.draftsByAlias[alias]
	var draft api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/import-drafts/"+draftID, nil, u.ID, &draft)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("get draft %s failed (%d): %s", alias, code, string(body))
	}
	var targetRowID string
	for _, r := range draft.Rows {
		if r.Description == desc {
			targetRowID = r.ID
			break
		}
	}
	if targetRowID == "" {
		return fmt.Errorf("row %q not found in draft %s", desc, alias)
	}
	var updated api.ImportDraftDTO
	code, body, err = sc.doJSON(http.MethodPatch, "/api/import-drafts/"+draftID+"/rows/"+targetRowID, map[string]any{
		"metadata": map[string]string{k1: v1, k2: v2},
	}, u.ID, &updated)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("patch draft row metadata failed (%d): %s", code, string(body))
	}
	sc.lastImportDraft = &updated
	return nil
}

func (sc *scenarioContext) whenReloadsDraftBrowser() error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active draft to reload")
	}
	var reloaded api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/import-drafts/"+sc.lastImportDraft.ID, nil, sc.activeUserID, &reloaded)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("reload draft failed (%d): %s", code, string(body))
	}
	sc.lastImportDraft = &reloaded
	return nil
}

func (sc *scenarioContext) thenDraftRowStillDisplaysMetadataPairs(desc, alias, k1, v1, k2, v2 string) error {
	draftID := sc.draftsByAlias[alias]
	var draft api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/import-drafts/"+draftID, nil, sc.activeUserID, &draft)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("get draft %s failed (%d): %s", alias, code, string(body))
	}
	for _, r := range draft.Rows {
		if r.Description == desc {
			if len(r.Metadata) != 2 || r.Metadata[k1] != v1 || r.Metadata[k2] != v2 {
				return fmt.Errorf("row %q metadata = %+v, want %s=%q %s=%q", desc, r.Metadata, k1, v1, k2, v2)
			}
			return nil
		}
	}
	return fmt.Errorf("row %q not found in draft %s", desc, alias)
}

func (sc *scenarioContext) whenActorClicksCommitSelected(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sc.activeUserID = u.ID
	return sc.whenUserClicksCommitSelected()
}

func (sc *scenarioContext) thenCommittedExpenseIncludesMetadataPairs(desc, k1, v1, k2, v2 string) error {
	if sc.lastCommitResp == nil {
		return fmt.Errorf("no commit response recorded")
	}
	for _, exp := range sc.lastCommitResp.CommittedExpenses {
		if exp.Description == desc {
			if len(exp.Metadata) != 2 || exp.Metadata[k1] != v1 || exp.Metadata[k2] != v2 {
				return fmt.Errorf("committed expense %q metadata = %+v, want %s=%q %s=%q", desc, exp.Metadata, k1, v1, k2, v2)
			}
			return nil
		}
	}
	return fmt.Errorf("committed expense %q not found in commit response", desc)
}

func (sc *scenarioContext) postSplitwiseMultipart(asUserID, endpoint, filename string, data []byte, fields map[string]string) (int, []byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	hdr.Set("Content-Type", "application/json")
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return 0, nil, err
	}
	if _, err := part.Write(data); err != nil {
		return 0, nil, err
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return 0, nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return 0, nil, err
	}

	req, err := http.NewRequest(http.MethodPost, sc.server.URL+endpoint, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	if asUserID != "" {
		c, err := sc.cookieFor(asUserID)
		if err != nil {
			return 0, nil, err
		}
		req.AddCookie(c)
	}
	resp, err := sc.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func (sc *scenarioContext) whenInspectsAndParsesSplitwiseJSON(userName, stubName string) error {
	actor, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	sc.activeUserID = actor.ID

	payload := map[string]any{
		"user": map[string]any{
			"id":         101,
			"first_name": actor.Name,
			"last_name":  "",
			"email":      actor.Email,
		},
		"groups": []map[string]any{
			{
				"id":   555,
				"name": "Household Export",
				"members": []map[string]any{
					{"id": 101, "first_name": actor.Name, "last_name": "", "email": actor.Email},
					{"id": 102, "first_name": sam.Name, "last_name": "", "email": sam.Email},
					{"id": 103, "first_name": stubName, "last_name": "", "email": "jordan-external@example.test"},
				},
			},
		},
		"friends": []map[string]any{},
		"expenses": []map[string]any{
			// Pre-cutoff expense (< 2026-12-01): Sam owes Alex $25.00
			{
				"id":            1001,
				"group_id":      555,
				"description":   "Pre-cutoff utilities",
				"details":       "November bill",
				"payment":       false,
				"cost":          "50.00",
				"currency_code": "USD",
				"date":          "2026-11-20T12:00:00Z",
				"deleted_at":    nil,
				"category":      map[string]any{"id": 5, "name": "Utilities"},
				"repayments":    []map[string]any{{"from": 102, "to": 101, "amount": "25.00"}},
				"users": []map[string]any{
					{"user_id": 101, "paid_share": "50.00", "owed_share": "25.00"},
					{"user_id": 102, "paid_share": "0.00", "owed_share": "25.00"},
				},
			},
			// Post-cutoff 3-person expense involving stub user Jordan
			{
				"id":            1002,
				"group_id":      555,
				"description":   "Group Pizza Night",
				"details":       "Shared dinner after move-in",
				"payment":       false,
				"cost":          "90.00",
				"currency_code": "USD",
				"date":          "2026-12-05T19:00:00Z",
				"deleted_at":    nil,
				"category":      map[string]any{"id": 13, "name": "Dining out"},
				"repayments": []map[string]any{
					{"from": 102, "to": 101, "amount": "30.00"},
					{"from": 103, "to": 101, "amount": "30.00"},
				},
				"users": []map[string]any{
					{"user_id": 101, "paid_share": "90.00", "owed_share": "30.00"},
					{"user_id": 102, "paid_share": "0.00", "owed_share": "30.00"},
					{"user_id": 103, "paid_share": "0.00", "owed_share": "30.00"},
				},
			},
			// Splitwise payment: true encodes debt reversal {from: Alex(101), to: Sam(102)}
			// which means Sam actually paid Alex $25.00 via Venmo.
			{
				"id":                 1003,
				"group_id":           555,
				"description":        "Payment",
				"details":            "November balance settled",
				"payment":            true,
				"cost":               "25.00",
				"currency_code":      "USD",
				"date":               "2026-12-10T10:00:00Z",
				"deleted_at":         nil,
				"transaction_method": "venmo",
				"transaction_id":     "TX-VENMO-900",
				"category":           map[string]any{"id": 0, "name": "General"},
				"repayments":         []map[string]any{{"from": 101, "to": 102, "amount": "25.00"}},
				"users": []map[string]any{
					{"user_id": 102, "paid_share": "25.00", "owed_share": "0.00"},
					{"user_id": 101, "paid_share": "0.00", "owed_share": "25.00"},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	inspectCode, inspectBody, err := sc.postSplitwiseMultipart(
		actor.ID,
		"/api/groups/"+sc.activeGroup+"/imports/splitwise/inspect",
		"export.json",
		raw,
		nil,
	)
	if err != nil {
		return err
	}
	if inspectCode != http.StatusOK {
		return fmt.Errorf("splitwise inspect failed (%d): %s", inspectCode, string(inspectBody))
	}
	var inspected api.SplitwiseInspectResponse
	if err := json.Unmarshal(inspectBody, &inspected); err != nil {
		return fmt.Errorf("decode splitwise inspect: %w", err)
	}
	if len(inspected.Groups) != 1 || inspected.Groups[0].LatestSettlementDate != "2026-12-10" {
		return fmt.Errorf("unexpected inspect groups: %+v", inspected.Groups)
	}

	mappings, err := json.Marshal(map[string]api.SplitwiseMemberMappingAction{
		"101": {Action: "map", UserID: actor.ID},
		"102": {Action: "map", UserID: sam.ID},
		"103": {Action: "create_stub", Name: stubName},
	})
	if err != nil {
		return err
	}

	parseCode, parseBody, err := sc.postSplitwiseMultipart(
		actor.ID,
		"/api/groups/"+sc.activeGroup+"/imports/splitwise/parse",
		"export.json",
		raw,
		map[string]string{
			"splitwise_group_id":      "555",
			"member_mappings_json":    string(mappings),
			"date_from":               "2026-12-01",
			"include_settlements":     "true",
			"include_opening_balance": "true",
		},
	)
	if err != nil {
		return err
	}
	if parseCode != http.StatusCreated {
		return fmt.Errorf("splitwise parse failed (%d): %s", parseCode, string(parseBody))
	}
	var parsed api.SplitwiseParseResponse
	if err := json.Unmarshal(parseBody, &parsed); err != nil {
		return fmt.Errorf("decode splitwise parse: %w", err)
	}
	sc.lastImportDraft = &parsed.Draft
	return nil
}

func (sc *scenarioContext) thenSplitwiseDraftHasOpeningAndInvertedSettlement() error {
	if sc.lastImportDraft == nil {
		return fmt.Errorf("no active Splitwise draft")
	}
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	var hasOpening, hasSettlement bool
	for _, r := range sc.lastImportDraft.Rows {
		if r.Metadata["splitwise_opening_balance"] == "true" && r.AmountMinor == 2500 && r.RowDate == "2026-12-01" {
			hasOpening = true
		}
		if r.IsSettlement {
			if r.PaidByUserID != sam.ID || r.SettlementToUserID != alex.ID {
				return fmt.Errorf("settlement direction not inverted: paid_by=%s to=%s (want %s -> %s)",
					r.PaidByUserID, r.SettlementToUserID, sam.ID, alex.ID)
			}
			if r.SettlementMethod != "venmo" || r.AmountMinor != 2500 {
				return fmt.Errorf("unexpected settlement row: %+v", r)
			}
			hasSettlement = true
		}
	}
	if !hasOpening {
		return fmt.Errorf("missing opening balance carry-forward row in draft: %+v", sc.lastImportDraft.Rows)
	}
	if !hasSettlement {
		return fmt.Errorf("missing inverted settlement row in draft: %+v", sc.lastImportDraft.Rows)
	}
	return nil
}

func (sc *scenarioContext) thenPlaceholderNotInGroupYet(stubName, groupName string) error {
	groupID, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	var detail api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/groups/"+groupID, nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get group %s failed (%d): %s %v", groupName, code, string(body), err)
	}
	for _, m := range detail.Members {
		if m.Name == stubName {
			return fmt.Errorf("placeholder member %q should not be in group %q before commit", stubName, groupName)
		}
	}
	return nil
}

func (sc *scenarioContext) thenPlaceholderEnrolledAsStub(stubName, groupName string) error {
	groupID, ok := sc.groupsByName[groupName]
	if !ok {
		return fmt.Errorf("unknown group %q", groupName)
	}
	var detail api.GroupDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, "/api/groups/"+groupID, nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get group %s failed (%d): %s %v", groupName, code, string(body), err)
	}
	var stubID string
	for _, m := range detail.Members {
		if m.Name == stubName {
			if !m.IsStub {
				return fmt.Errorf("member %q in %q expected is_stub=true", stubName, groupName)
			}
			stubID = m.ID
			break
		}
	}
	if stubID == "" {
		return fmt.Errorf("placeholder member %q not enrolled in group %q after commit", stubName, groupName)
	}
	swCode, swBody, _, err := sc.do(http.MethodPost, "/api/auth/dev-switch", map[string]any{"user_id": stubID}, "")
	if err != nil {
		return err
	}
	if swCode != http.StatusForbidden {
		return fmt.Errorf("expected dev switch to stub user to return 403, got %d: %s", swCode, string(swBody))
	}
	return nil
}

func (sc *scenarioContext) thenSplitwiseCommittedChronologicallyWithNotes() error {
	if sc.lastCommitResp == nil {
		return fmt.Errorf("no commit response recorded")
	}
	if len(sc.lastCommitResp.CommittedSettlements) != 1 {
		return fmt.Errorf("expected 1 committed settlement, got %d", len(sc.lastCommitResp.CommittedSettlements))
	}
	s := sc.lastCommitResp.CommittedSettlements[0]
	if s.Note != "November balance settled" || s.Method != "venmo" || s.AmountMinor != 2500 {
		return fmt.Errorf("unexpected committed settlement: %+v", s)
	}
	var foundPizza bool
	for _, e := range sc.lastCommitResp.CommittedExpenses {
		if e.Description == "Group Pizza Night" {
			foundPizza = true
			var detail api.ExpenseDetailDTO
			code, body, err := sc.doJSON(http.MethodGet, "/api/groups/"+sc.activeGroup+"/expenses/"+e.ID, nil, sc.activeUserID, &detail)
			if err != nil || code != http.StatusOK {
				return fmt.Errorf("get committed expense failed (%d): %s %v", code, string(body), err)
			}
			var foundNote bool
			for _, c := range detail.Comments {
				if strings.Contains(c.Body, "Shared dinner after move-in") {
					foundNote = true
					break
				}
			}
			if !foundNote {
				return fmt.Errorf("expected initial note comment on Group Pizza Night, got %+v", detail.Comments)
			}
		}
	}
	if !foundPizza {
		return fmt.Errorf("Group Pizza Night not found in committed expenses: %+v", sc.lastCommitResp.CommittedExpenses)
	}
	return nil
}

func (sc *scenarioContext) whenUserEditsDraftRowCatAndSplitMode(actorName, desc, category, splitMode, alias string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	draftID := sc.draftsByAlias[alias]
	var draft api.ImportDraftDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/import-drafts/%s", draftID), nil, actor.ID, &draft)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get draft %q failed (%d): %s %v", alias, code, string(body), err)
	}
	var rowID string
	for _, r := range draft.Rows {
		if strings.Contains(strings.ToUpper(r.Description), strings.ToUpper(desc)) || strings.Contains(strings.ToUpper(r.Payee), strings.ToUpper(desc)) {
			rowID = r.ID
			break
		}
	}
	if rowID == "" {
		return fmt.Errorf("row %q not found in draft %q", desc, alias)
	}
	code, body, _, err = sc.do(http.MethodPatch, fmt.Sprintf("/api/import-drafts/%s/rows/%s", draftID, rowID), map[string]any{
		"category":   category,
		"split_mode": splitMode,
		"selected":   true,
	}, actor.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("patch draft row failed (%d): %s %v", code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) thenCommittedExpenseCatSplitAndImpact(desc, category, splitMode, impactStr, partnerName string) error {
	wantImpact, err := parseDollarMinor(impactStr)
	if err != nil {
		return err
	}
	partner, err := sc.userByName(partnerName)
	if err != nil {
		return err
	}
	if sc.lastCommitResp == nil {
		return fmt.Errorf("no commit response")
	}
	var expID string
	for _, e := range sc.lastCommitResp.CommittedExpenses {
		if strings.Contains(strings.ToUpper(e.Description), strings.ToUpper(desc)) || strings.Contains(strings.ToUpper(e.Payee), strings.ToUpper(desc)) {
			expID = e.ID
			break
		}
	}
	if expID == "" {
		return fmt.Errorf("committed expense %q not found: %+v", desc, sc.lastCommitResp.CommittedExpenses)
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), nil, sc.activeUserID, &detail)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get committed expense failed (%d): %s %v", code, string(body), err)
	}
	if detail.Category != category || detail.SplitMode != splitMode {
		return fmt.Errorf("expected category=%q split_mode=%q, got category=%q split_mode=%q", category, splitMode, detail.Category, detail.SplitMode)
	}
	found := false
	for _, sp := range detail.Splits {
		if sp.UserID == partner.ID {
			found = true
			if sp.OwedMinor != wantImpact {
				return fmt.Errorf("expected %s split %d, got %d", partnerName, wantImpact, sp.OwedMinor)
			}
		}
	}
	if !found && (wantImpact != 0 || detail.SplitMode != "personal") {
		return fmt.Errorf("expected split row for %s (wantImpact=%d, split_mode=%q), got splits=%+v", partnerName, wantImpact, detail.SplitMode, detail.Splits)
	}
	return nil
}

func (sc *scenarioContext) thenImportBatchItemsReturnsEntries(alias string, wantCount int) error {
	draftID := sc.draftsByAlias[alias]
	var page struct {
		Items []api.ImportBatchItemPageDTO `json:"items"`
	}
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/import-batches/%s/items", sc.activeGroup, draftID), nil, sc.activeUserID, &page)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET import-batches items failed (%d): %s %v", code, string(body), err)
	}
	if len(page.Items) != wantCount {
		return fmt.Errorf("expected %d committed batch items, got %d (%+v)", wantCount, len(page.Items), page.Items)
	}
	for _, it := range page.Items {
		if it.ID == "" || it.Status != "live" {
			return fmt.Errorf("expected live committed entry with ID, got %+v", it)
		}
	}
	return nil
}
