package bdd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/receipt"
)

var bddSampleJPEG []byte

func init() {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 252, G: 250, B: 245, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		panic(err)
	}
	bddSampleJPEG = buf.Bytes()
}

type bddStubExtractor struct {
	res receipt.ExtractionResult
	err error
}

func (b bddStubExtractor) Extract(_ context.Context, _ receipt.ExtractRequest) (receipt.ExtractionResult, error) {
	return b.res, b.err
}

type receiptItemDraft struct {
	name            string
	amountMinor     int64
	quantity        int
	assignedUserIDs []string
}

func registerReceiptSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^a group "([^"]*)" with members "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)
	ctx.Step(`^"GEMINI_API_KEY" is not configured$`, sc.givenGeminiNotConfigured)
	ctx.Step(`^"GEMINI_API_KEY" is configured and "GEMINI_MODEL" defaults to "([^"]+)"$`, sc.givenGeminiConfigured)
	ctx.Step(`^Gemini returns items summing to "([^"]+)", tax "([^"]+)", tip "([^"]+)", printed total "([^"]+)", and suggested tags "([^"]+)"$`, sc.givenGeminiReturns)
	ctx.Step(`^"([^"]+)" uploads a receipt photo "([^"]+)" without Gemini opt-in$`, sc.whenUserUploadsReceiptAttachOnly)
	ctx.Step(`^"([^"]+)" uploads a receipt photo "([^"]+)" with Gemini opt-in$`, sc.whenUserUploadsReceipt)
	ctx.Step(`^"([^"]+)" uploads a receipt photo "([^"]+)"(?: in the Scan Receipt modal)?$`, sc.whenUserUploadsReceipt)
	ctx.Step(`^the uploaded image is saved via StorageAdapter with a scheme URI like "local://<id>\.jpg"$`, sc.thenUploadedImageSavedLocalJPEG)
	ctx.Step(`^the UI loads the preview through the authenticated "/api/attachments/<id>" endpoint$`, sc.thenPreviewLoadsAuthenticated)
	ctx.Step(`^the parser mode is marked "attach_only" with no extracted line items$`, sc.thenParserModeAttachOnly)
	ctx.Step(`^the parser mode is marked "([^"]+)" with a clear banner explaining mock data is shown$`, sc.thenParserModeMockBanner)
	ctx.Step(`^extracted line items, tax, tip, and suggested tags appear in an editable tap-to-assign list$`, sc.thenExtractedFieldsPresent)
	ctx.Step(`^the parsed result includes parser mode "([^"]+)" and suggested tags "([^"]+)"$`, sc.thenParsedModeAndTags)
	ctx.Step(`^a warning banner notifies the user of the "([^"]+)" difference from the printed total$`, sc.thenWarningMismatchAmount)
	ctx.Step(`^"([^"]+)" assigns extracted receipt items:$`, sc.whenUserAssignsReceiptItems)
	ctx.Step(`^saves the receipt as an expense paid by "([^"]+)"$`, sc.whenSavesReceiptExpense)
	ctx.Step(`^the saved expense total is "([^"]+)" with its receipt_uri attached$`, sc.thenSavedExpenseTotalAndReceipt)
	ctx.Step(`^"([^"]+)" owes "([^"]+)" \(\$([0-9.]+) subtotal \+ \$([0-9.]+) tax\) and "([^"]+)" owes "([^"]+)" \(\$([0-9.]+) subtotal \+ \$([0-9.]+) tax\)$`, sc.thenTwoUsersOweExactWithSubtotals)
	ctx.Step(`^opening the expense later preserves the original line items and receipt image for editing$`, sc.thenReopenPreservesItemsAndImage)
	ctx.Step(`^"([^"]+)" saves an equal split expense of "([^"]+)" paid by "([^"]+)" with tax "([^"]+)", tip "([^"]+)", and stored line items:$`, sc.whenSavesEqualExpenseWithStoredItems)
	ctx.Step(`^"([^"]+)" logs an items refund for "([^"]+)" quantity (\d+)$`, sc.whenLogsItemsRefundByName)
	ctx.Step(`^the refund amount is "([^"]+)" credited "([^"]+)" to "([^"]+)" and "([^"]+)" to "([^"]+)"$`, sc.thenRefundCreditedAmounts)
	ctx.Step(`^"([^"]+)" saves a personal receipt expense of "([^"]+)" paid by "([^"]+)" with tax "([^"]+)", tip "([^"]+)", and unassigned items:$`, sc.whenSavePersonalReceiptWithItems)
	ctx.Step(`^the saved personal receipt expense keeps (\d+) stored items and tax "([^"]+)" with "([^"]+)" balance impact$`, sc.thenPersonalReceiptVerified)
	ctx.Step(`^"([^"]+)" attempts to save a personal receipt expense with an assigned line item$`, sc.whenAttemptPersonalReceiptAssignedItem)
	ctx.Step(`^the receipt expense request is rejected with HTTP (\d+)$`, sc.thenReceiptRequestRejectedHTTP)
	ctx.Step(`^Gemini returns proportional receipt items with a negative coupon carrying category "([^"]+)"$`, sc.givenGeminiProportionalWithNegativeCoupon)
	ctx.Step(`^the scanned negative proportional coupon has its category stripped to ""$`, sc.thenScannedNegCouponCategoryStripped)
	ctx.Step(`^"([^"]+)" saves the scanned proportional receipt as an itemized expense$`, sc.whenSaveScannedProportionalReceipt)
	ctx.Step(`^the saved expense total is "([^"]+)" with Alex owing "([^"]+)" and Sam owing "([^"]+)"$`, sc.thenSavedExpenseTotalAndAlexSamOwed)
	ctx.Step(`^"([^"]+)" attempts to save an equal expense of "([^"]+)" with tax "([^"]+)" and stored items totaling "([^"]+)"$`, sc.whenAttemptEqualReceiptTotalMismatch)
	ctx.Step(`^"([^"]+)" adds a negative proportional discount of "([^"]+)" so items plus tax match "([^"]+)"$`, sc.whenAddNegDiscountSoEqualReceiptMatches)
	ctx.Step(`^the equal expense saves with status (\d+) and preserves (\d+) stored items$`, sc.thenEqualExpenseSavedWithItems)
	ctx.Step(`^"([^"]+)" uploads a receipt PDF "([^"]+)"$`, sc.whenUserUploadsReceiptPDF)
	ctx.Step(`^the uploaded PDF is saved with content type "([^"]+)" and a "\.pdf" URI$`, sc.thenUploadedPDFSaved)
	ctx.Step(`^the parsed result includes parser mode "([^"]+)" and (\d+) attachment in attachments$`, sc.thenParsedModeAndAttachmentCount)
	ctx.Step(`^"([^"]+)" uploads 2 receipt photos "([^"]+)" and "([^"]+)" together$`, sc.whenUserUploadsTwoReceiptPhotos)
	ctx.Step(`^the scan returns (\d+) attachments in order$`, sc.thenScanReturnsAttachmentsCount)
	ctx.Step(`^"([^"]+)" saves the multi-page receipt as an expense paid by "([^"]+)"$`, sc.whenUserSavesMultiPageReceipt)
	ctx.Step(`^the expense detail lists (\d+) receipt_attachments in order$`, sc.thenExpenseDetailListsReceiptAttachments)
	ctx.Step(`^"([^"]+)" generates a receipt intake token$`, sc.whenUserGeneratesIntakeToken)
	ctx.Step(`^the intake token cannot access "([^"]+)"$`, sc.thenIntakeTokenRejectedAt)
	ctx.Step(`^"([^"]+)" stages receipt photo "([^"]+)" with the intake token$`, sc.whenUserStagesReceiptWithToken)
	ctx.Step(`^the staged intake returns an open_url containing "([^"]+)"$`, sc.thenStagedIntakeHasOpenURL)
	ctx.Step(`^"([^"]+)" scans the staged intake into group "([^"]+)"$`, sc.whenUserScansStagedIntake)
	ctx.Step(`^fetching the consumed staged intake returns HTTP (\d+)$`, sc.thenFetchingConsumedIntakeReturnsHTTP)
}

func (sc *scenarioContext) uploadReceiptAPI(asUserID, filename string, data []byte, allowGemini string) (*api.ScanReceiptResponse, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if allowGemini != "" {
		if err := mw.WriteField("allow_gemini", allowGemini); err != nil {
			return nil, err
		}
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	hdr.Set("Content-Type", "image/jpeg")
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, sc.server.URL+fmt.Sprintf("/api/groups/%s/receipts/scan", sc.activeGroup), &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c, err := sc.cookieFor(asUserID)
	if err != nil {
		return nil, err
	}
	req.AddCookie(c)

	resp, err := sc.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	sc.lastStatus = resp.StatusCode
	sc.lastBody = body
	sc.lastResp = resp
	if resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("POST receipts/scan failed (%d): %s", resp.StatusCode, string(body))
	}
	var out api.ScanReceiptResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode ScanReceiptResponse: %w", err)
	}
	sc.lastScan = &out
	return &out, nil
}

func (sc *scenarioContext) givenGeminiNotConfigured() error {
	// Ensure a non-member exists before Then assertions so Then performs zero DB mutations.
	if _, err := sc.ensureUser("", "Jordan", "", ""); err != nil {
		return err
	}
	sc.receiptExtractor = receipt.NewScanner("", "")
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) givenGeminiConfigured(defaultModel string) error {
	s := receipt.NewScanner("test-configured-key", "")
	if s.Model() != defaultModel {
		return fmt.Errorf("default GEMINI_MODEL = %q, want %q", s.Model(), defaultModel)
	}
	sc.configuredGeminiModel = s.Model()
	return nil
}

func (sc *scenarioContext) givenGeminiReturns(itemsSumStr, taxStr, tipStr, printedTotalStr, tagsCSV string) error {
	itemsSum, err := parseDollarMinor(itemsSumStr)
	if err != nil {
		return err
	}
	taxMinor, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	tipMinor, err := parseDollarMinor(tipStr)
	if err != nil {
		return err
	}
	printedTotal, err := parseDollarMinor(printedTotalStr)
	if err != nil {
		return err
	}
	tags := strings.Split(tagsCSV, ",")
	for i := range tags {
		tags[i] = strings.TrimSpace(tags[i])
	}
	sc.receiptExtractor = bddStubExtractor{
		res: receipt.ExtractionResult{
			Merchant:      "Ramen Shop",
			Date:          "2026-12-20",
			Icon:          "🍽️",
			SuggestedTags: tags,
			Items: []receipt.LineItem{
				{Name: "Ramen Dinner", AmountMinor: itemsSum, Quantity: 1},
			},
			TaxMinor:   taxMinor,
			TipMinor:   tipMinor,
			TotalMinor: printedTotal,
			ParserMode: receipt.ModeGemini,
		},
	}
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) restartRouterKeepingState() error {
	// Rebuild only the httptest router handler so existing users/groups/cookies remain intact.
	if sc.server != nil {
		sc.server.Close()
	}
	router, _ := api.NewRouter(api.Deps{
		DB:                  sc.sqlDB,
		Queries:             sc.queries,
		Sessions:            sc.sessions,
		OAuth:               auth.OAuthConfig{},
		AllowedEmails:       sc.allowedEmails,
		AdminEmails:         sc.adminEmails,
		Storage:             sc.store,
		Receipts:            sc.receiptExtractor,
		StatementPDF:        sc.statementPDFSpy,
		Push:                sc.pushSvc,
		FXService:           sc.fxService,
		Quota:               sc.fxQuota,
		ReconciliationGuard: sc.reconciliationGuard,
		Env:                 sc.env,
		DevAuth:             true,
		MCPEnabled:          sc.mcpEnabled,
		PublicURL:           sc.publicURL,
		MCPHistoryDays:      sc.mcpHistoryDays,
		MCPIconURL:          sc.mcpIconURL,
	})
	if sc.spaDistDir != "" {
		api.MountSPA(router, sc.spaDistDir)
	}
	sc.server = newHTTPTestServer(router)
	return nil
}

func (sc *scenarioContext) whenUserUploadsReceiptAttachOnly(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	_, err = sc.uploadReceiptAPI(u.ID, filename, bddSampleJPEG, "false")
	return err
}

func (sc *scenarioContext) whenUserUploadsReceipt(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	_, err = sc.uploadReceiptAPI(u.ID, filename, bddSampleJPEG, "")
	return err
}

func (sc *scenarioContext) thenParserModeAttachOnly() error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	if sc.lastScan.ParserMode != receipt.ModeAttachOnly {
		return fmt.Errorf("parser_mode = %q, want %q", sc.lastScan.ParserMode, receipt.ModeAttachOnly)
	}
	if len(sc.lastScan.Items) != 0 {
		return fmt.Errorf("expected 0 extracted items for attach_only, got %d", len(sc.lastScan.Items))
	}
	return nil
}

func (sc *scenarioContext) thenUploadedImageSavedLocalJPEG() error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	if !strings.HasPrefix(sc.lastScan.ReceiptURI, "local://") || !strings.HasSuffix(sc.lastScan.ReceiptURI, ".jpg") {
		return fmt.Errorf("receipt_uri = %q, want local://<id>.jpg", sc.lastScan.ReceiptURI)
	}
	rc, err := sc.store.Open(context.Background(), sc.lastScan.ReceiptURI)
	if err != nil {
		return fmt.Errorf("open stored receipt %q: %w", sc.lastScan.ReceiptURI, err)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, bddSampleJPEG) {
		return fmt.Errorf("stored bytes mismatch")
	}
	return nil
}

func (sc *scenarioContext) thenPreviewLoadsAuthenticated() error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	wantPrefix := "/api/attachments/" + sc.lastScan.AttachmentID
	if sc.lastScan.PreviewURL != wantPrefix {
		return fmt.Errorf("preview_url = %q, want %q", sc.lastScan.PreviewURL, wantPrefix)
	}
	unauthCode, _, unauthResp, err := sc.do(http.MethodGet, sc.lastScan.PreviewURL, nil, "")
	if err != nil {
		return err
	}
	if unauthCode != http.StatusUnauthorized {
		return fmt.Errorf("unauthenticated preview = %d, want 401", unauthCode)
	}
	if unauthResp.Header.Get("Cache-Control") != "private, no-store" {
		return fmt.Errorf("unauth Cache-Control = %q, want private, no-store", unauthResp.Header.Get("Cache-Control"))
	}

	jordan, err := sc.userByName("Jordan")
	if err != nil {
		return err
	}
	nonMemberCode, _, nonMemberResp, err := sc.do(http.MethodGet, sc.lastScan.PreviewURL, nil, jordan.ID)
	if err != nil {
		return err
	}
	if nonMemberCode != http.StatusForbidden {
		return fmt.Errorf("non-member preview = %d, want 403", nonMemberCode)
	}
	if nonMemberResp.Header.Get("Cache-Control") != "private, no-store" {
		return fmt.Errorf("non-member Cache-Control = %q, want private, no-store", nonMemberResp.Header.Get("Cache-Control"))
	}

	memberCode, body, resp, err := sc.do(http.MethodGet, sc.lastScan.PreviewURL, nil, sc.activeUserID)
	if err != nil {
		return err
	}
	if memberCode != http.StatusOK {
		return fmt.Errorf("member preview = %d, want 200", memberCode)
	}
	if resp.Header.Get("Content-Type") != "image/jpeg" {
		return fmt.Errorf("member Content-Type = %q, want image/jpeg", resp.Header.Get("Content-Type"))
	}
	if resp.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		return fmt.Errorf("member CSP = %q, want default-src 'none'; sandbox", resp.Header.Get("Content-Security-Policy"))
	}
	if resp.Header.Get("Cache-Control") != "private, no-store" {
		return fmt.Errorf("member Cache-Control = %q, want private, no-store", resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		return fmt.Errorf("missing nosniff header on preview")
	}
	if !bytes.Equal(body, bddSampleJPEG) {
		return fmt.Errorf("preview bytes mismatch")
	}
	return nil
}

func (sc *scenarioContext) thenParserModeMockBanner(mode string) error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	if sc.lastScan.ParserMode != mode {
		return fmt.Errorf("parser_mode = %q, want %q", sc.lastScan.ParserMode, mode)
	}
	for _, w := range sc.lastScan.Warnings {
		if strings.Contains(strings.ToLower(w), "mock") {
			return nil
		}
	}
	return fmt.Errorf("expected mock warning banner in %v", sc.lastScan.Warnings)
}

func (sc *scenarioContext) thenExtractedFieldsPresent() error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	if strings.TrimSpace(sc.lastScan.Merchant) == "" {
		return fmt.Errorf("expected non-empty merchant")
	}
	if strings.TrimSpace(sc.lastScan.Date) == "" {
		return fmt.Errorf("expected non-empty date")
	}
	if len(sc.lastScan.Items) == 0 {
		return fmt.Errorf("expected non-empty extracted items")
	}
	for i, it := range sc.lastScan.Items {
		if strings.TrimSpace(it.Name) == "" || it.AmountMinor < 0 || it.Quantity < 1 {
			return fmt.Errorf("invalid extracted item %d: %+v", i, it)
		}
	}
	if sc.lastScan.TaxMinor < 0 || sc.lastScan.TipMinor < 0 {
		return fmt.Errorf("invalid tax/tip: %+v", sc.lastScan)
	}
	if len(sc.lastScan.SuggestedTags) == 0 {
		return fmt.Errorf("expected non-empty suggested tags")
	}
	return nil
}

func (sc *scenarioContext) thenParsedModeAndTags(mode, tagsCSV string) error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	if sc.lastScan.ParserMode != mode {
		return fmt.Errorf("parser_mode = %q, want %q", sc.lastScan.ParserMode, mode)
	}
	for _, want := range strings.Split(tagsCSV, ",") {
		tag := strings.TrimSpace(want)
		if !slices.Contains(sc.lastScan.SuggestedTags, tag) {
			return fmt.Errorf("suggested_tags %v missing %q", sc.lastScan.SuggestedTags, tag)
		}
	}
	return nil
}

func (sc *scenarioContext) thenWarningMismatchAmount(amount string) error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response recorded")
	}
	for _, w := range sc.lastScan.Warnings {
		if strings.Contains(w, amount) && strings.Contains(strings.ToLower(w), "printed total") {
			return nil
		}
	}
	return fmt.Errorf("expected mismatch warning with %q in %v", amount, sc.lastScan.Warnings)
}

func (sc *scenarioContext) whenUserAssignsReceiptItems(userName string, table *godog.Table) error {
	if _, err := sc.userByName(userName); err != nil {
		return err
	}
	if len(table.Rows) < 2 {
		return fmt.Errorf("receipt items table requires header and at least one row")
	}
	items := make([]receiptItemDraft, 0, len(table.Rows)-1)
	for _, row := range table.Rows[1:] {
		name := strings.TrimSpace(row.Cells[0].Value)
		priceMinor, err := parseDollarMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		var assignees []string
		for _, n := range parseCSVNames(row.Cells[2].Value) {
			u, err := sc.userByName(n)
			if err != nil {
				return err
			}
			assignees = append(assignees, u.ID)
		}
		items = append(items, receiptItemDraft{
			name:            name,
			amountMinor:     priceMinor,
			quantity:        1,
			assignedUserIDs: assignees,
		})
	}
	sc.receiptDraftItems = items
	sc.receiptDraftActive = true
	return nil
}

func (sc *scenarioContext) whenSavesReceiptExpense(payerName string) error {
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	if sc.lastScan == nil {
		if _, err := sc.uploadReceiptAPI(payer.ID, "target-receipt.jpg", bddSampleJPEG, ""); err != nil {
			return err
		}
	}
	dtoItems := make([]map[string]any, 0, len(sc.receiptDraftItems))
	for _, it := range sc.receiptDraftItems {
		dtoItems = append(dtoItems, map[string]any{
			"name":              it.name,
			"amount_minor":      it.amountMinor,
			"quantity":          it.quantity,
			"assigned_user_ids": it.assignedUserIDs,
		})
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     sc.lastScan.Merchant,
		"expense_date":    sc.lastScan.Date,
		"tags":            sc.lastScan.SuggestedTags,
		"paid_by_user_id": payer.ID,
		"split_mode":      "itemized",
		"tax_minor":       sc.receiptDraftTax,
		"tip_minor":       sc.receiptDraftTip,
		"receipt_uri":     sc.lastScan.ReceiptURI,
		"items":           dtoItems,
	}, sc.activeUserID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create receipt expense failed (%d): %s", code, string(body))
	}
	sc.lastExpense = &detail
	return nil
}

func (sc *scenarioContext) thenSavedExpenseTotalAndReceipt(totalStr string) error {
	want, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	if sc.lastExpense == nil || sc.lastScan == nil {
		return fmt.Errorf("missing saved expense or scan")
	}
	if sc.lastExpense.AmountMinor != want {
		return fmt.Errorf("expense amount_minor = %d, want %d", sc.lastExpense.AmountMinor, want)
	}
	if sc.lastExpense.ReceiptURI != sc.lastScan.ReceiptURI {
		return fmt.Errorf("expense receipt_uri = %q, want %q", sc.lastExpense.ReceiptURI, sc.lastScan.ReceiptURI)
	}
	return nil
}

func (sc *scenarioContext) thenTwoUsersOweExactWithSubtotals(
	name1, amt1Str, sub1Str, _ string,
	name2, amt2Str, sub2Str, _ string,
) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("missing saved expense")
	}
	u1, err := sc.userByName(name1)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(name2)
	if err != nil {
		return err
	}
	want1, err := parseDollarMinor(amt1Str)
	if err != nil {
		return err
	}
	want2, err := parseDollarMinor(amt2Str)
	if err != nil {
		return err
	}
	wantSub1, err := parseDollarMinor(sub1Str)
	if err != nil {
		return err
	}
	wantSub2, err := parseDollarMinor(sub2Str)
	if err != nil {
		return err
	}

	splitByUser := make(map[string]api.ExpenseSplitDTO, len(sc.lastExpense.Splits))
	for _, sp := range sc.lastExpense.Splits {
		splitByUser[sp.UserID] = sp
	}
	if splitByUser[u1.ID].OwedMinor != want1 || splitByUser[u2.ID].OwedMinor != want2 {
		return fmt.Errorf("splits = %s:%d %s:%d, want %d %d", name1, splitByUser[u1.ID].OwedMinor, name2, splitByUser[u2.ID].OwedMinor, want1, want2)
	}
	// In itemized mode, ledger stores pre-tax subtotal in share_value.
	if int64(math.Round(splitByUser[u1.ID].ShareValue)) != wantSub1 || int64(math.Round(splitByUser[u2.ID].ShareValue)) != wantSub2 {
		return fmt.Errorf("subtotals (share_value) = %s:%.0f %s:%.0f, want %d %d",
			name1, splitByUser[u1.ID].ShareValue, name2, splitByUser[u2.ID].ShareValue, wantSub1, wantSub2)
	}
	return nil
}

func (sc *scenarioContext) thenReopenPreservesItemsAndImage() error {
	if sc.lastExpense == nil || sc.lastScan == nil {
		return fmt.Errorf("missing saved expense or scan")
	}
	reopened, err := sc.getExpense(sc.activeGroup, sc.lastExpense.ID, sc.activeUserID)
	if err != nil {
		return err
	}
	if len(reopened.Items) != len(sc.receiptDraftItems) {
		return fmt.Errorf("reopened items len = %d, want %d", len(reopened.Items), len(sc.receiptDraftItems))
	}
	for i, want := range sc.receiptDraftItems {
		got := reopened.Items[i]
		gotAssignees := slices.Clone(got.AssignedUserIDs)
		wantAssignees := slices.Clone(want.assignedUserIDs)
		slices.Sort(gotAssignees)
		slices.Sort(wantAssignees)
		if got.Name != want.name || got.AmountMinor != want.amountMinor || got.Quantity != want.quantity || !slices.Equal(gotAssignees, wantAssignees) {
			return fmt.Errorf("item %d mismatch: got %+v, want name=%q cents=%d qty=%d assignees=%v",
				i, got, want.name, want.amountMinor, want.quantity, want.assignedUserIDs)
		}
	}
	if reopened.ReceiptURI != sc.lastScan.ReceiptURI {
		return fmt.Errorf("reopened receipt_uri = %q, want %q", reopened.ReceiptURI, sc.lastScan.ReceiptURI)
	}
	id := strings.TrimPrefix(reopened.ReceiptURI, "local://")
	code, body, _, err := sc.do(http.MethodGet, "/api/attachments/"+id, nil, sc.activeUserID)
	if err != nil {
		return err
	}
	if code != http.StatusOK || !bytes.Equal(body, bddSampleJPEG) {
		return fmt.Errorf("reopened receipt image fetch failed (%d, len=%d)", code, len(body))
	}
	return nil
}

func (sc *scenarioContext) whenSavesEqualExpenseWithStoredItems(actorName, totalStr, paidByName, taxStr, tipStr string, table *godog.Table) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	paidBy, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	totalMinor, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	taxMinor, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	tipMinor, err := parseDollarMinor(tipStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(table.Rows)-1)
	for _, row := range table.Rows[1:] {
		name := strings.TrimSpace(row.Cells[0].Value)
		amt, parseErr := parseDollarMinor(row.Cells[1].Value)
		if parseErr != nil {
			return parseErr
		}
		var qty int
		if _, err := fmt.Sscanf(strings.TrimSpace(row.Cells[2].Value), "%d", &qty); err != nil {
			return err
		}
		items = append(items, map[string]any{
			"name":         name,
			"amount_minor": amt,
			"quantity":     qty,
		})
	}
	alex, err := sc.userByName("Alex")
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"payee":           "Target",
		"expense_date":    "2026-12-20",
		"amount_minor":    totalMinor,
		"paid_by_user_id": paidBy.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tax_minor":       taxMinor,
		"tip_minor":       tipMinor,
		"items":           items,
	}, actor.ID)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create equal expense with stored items failed (%d): %s", code, string(body))
	}
	var out api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}
	sc.lastExpense = &out
	return nil
}

func (sc *scenarioContext) whenLogsItemsRefundByName(actorName, itemName string, qty int) error {
	if sc.lastExpense == nil {
		return fmt.Errorf("no saved expense")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var itemID string
	for _, it := range sc.lastExpense.Items {
		if it.Name == itemName {
			itemID = it.ID
			break
		}
	}
	if itemID == "" {
		return fmt.Errorf("item %q not found on expense %s", itemName, sc.lastExpense.ID)
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", sc.activeGroup, sc.lastExpense.ID), map[string]any{
		"refund_date": "2026-12-21",
		"mode":        "items",
		"status":      "confirmed",
		"items": []map[string]any{
			{"expense_item_id": itemID, "quantity": qty},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create items refund failed (%d): %s", code, string(body))
	}
	var out api.RefundDTO
	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}
	sc.lastRefund = &out
	return nil
}

func (sc *scenarioContext) thenRefundCreditedAmounts(totalStr, amt1Str, name1, amt2Str, name2 string) error {
	if sc.lastRefund == nil {
		return fmt.Errorf("no refund recorded")
	}
	wantTotal, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	want1, err := parseDollarMinor(amt1Str)
	if err != nil {
		return err
	}
	want2, err := parseDollarMinor(amt2Str)
	if err != nil {
		return err
	}
	u1, err := sc.userByName(name1)
	if err != nil {
		return err
	}
	u2, err := sc.userByName(name2)
	if err != nil {
		return err
	}
	if sc.lastRefund.AmountMinor != wantTotal {
		return fmt.Errorf("refund amount_minor = %d, want %d", sc.lastRefund.AmountMinor, wantTotal)
	}
	if sc.lastRefund.CreditedByUser[u1.ID] != want1 || sc.lastRefund.CreditedByUser[u2.ID] != want2 {
		return fmt.Errorf("refund credited = %v, want %s=%d %s=%d", sc.lastRefund.CreditedByUser, name1, want1, name2, want2)
	}
	return nil
}

func (sc *scenarioContext) whenSavePersonalReceiptWithItems(actorName, totalStr, payerName, taxStr, tipStr string, tbl *godog.Table) error {
	sc.allowSeedOwed = false
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	total, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	tax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	tip, err := parseDollarMinor(tipStr)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		price, err := parseDollarMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		qty := 1
		fmt.Sscanf(strings.TrimSpace(row.Cells[2].Value), "%d", &qty)
		items = append(items, map[string]any{
			"name":              strings.TrimSpace(row.Cells[0].Value),
			"amount_minor":      price,
			"quantity":          qty,
			"assigned_user_ids": []string{},
		})
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Personal Receipt",
		"expense_date":    "2026-12-20",
		"amount_minor":    total,
		"paid_by_user_id": payer.ID,
		"split_mode":      "personal",
		"tax_minor":       tax,
		"tip_minor":       tip,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("save personal receipt failed (%d): %s %v", code, string(body), err)
	}
	sc.lastExpense = &detail
	sc.expensesByDesc["Personal Receipt"] = detail.ID
	return nil
}

func (sc *scenarioContext) thenPersonalReceiptVerified(wantItems int, taxStr, impactStr string) error {
	wantTax, err := parseDollarMinor(taxStr)
	if err != nil {
		return err
	}
	wantImpact, err := parseDollarMinor(impactStr)
	if err != nil {
		return err
	}
	if sc.lastExpense == nil {
		return fmt.Errorf("no saved personal expense")
	}
	if len(sc.lastExpense.Items) != wantItems || sc.lastExpense.TaxMinor != wantTax {
		return fmt.Errorf("expected %d items and tax %d, got %d items and tax %d", wantItems, wantTax, len(sc.lastExpense.Items), sc.lastExpense.TaxMinor)
	}
	ledgerResp, err := sc.getLedger(sc.activeGroup, sc.activeUserID, false, "", "")
	if err != nil {
		return err
	}
	for _, mb := range ledgerResp.Balances {
		if mb.BalanceMinor != wantImpact {
			return fmt.Errorf("expected balance %d for %s, got %d", wantImpact, mb.Name, mb.BalanceMinor)
		}
	}
	return nil
}

func (sc *scenarioContext) whenAttemptPersonalReceiptAssignedItem(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Bad Personal Receipt",
		"expense_date":    "2026-12-20",
		"amount_minor":    1000,
		"paid_by_user_id": actor.ID,
		"split_mode":      "personal",
		"items": []map[string]any{
			{"name": "Item", "amount_minor": 1000, "quantity": 1, "assigned_user_ids": []string{actor.ID}},
		},
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) thenReceiptRequestRejectedHTTP(want int) error {
	if sc.lastStatus != want {
		return fmt.Errorf("expected HTTP %d, got %d: %s", want, sc.lastStatus, string(sc.lastBody))
	}
	return nil
}

func (sc *scenarioContext) givenGeminiProportionalWithNegativeCoupon(cat string) error {
	sc.receiptExtractor = bddStubExtractor{
		res: receipt.ExtractionResult{
			Merchant:   "Outdoor Co",
			Date:       "2026-12-20",
			ParserMode: receipt.ModeGemini,
			TaxMinor:   500,
			TotalMinor: 9500,
			Items: []receipt.LineItem{
				{Name: "Jacket", AmountMinor: 6000, Quantity: 1, AllocationMode: "assigned"},
				{Name: "Boots", AmountMinor: 4000, Quantity: 1, AllocationMode: "assigned"},
				{Name: "Shipping", AmountMinor: 500, Quantity: 1, AllocationMode: "proportional"},
				{Name: "Coupon", AmountMinor: -1500, Quantity: 1, AllocationMode: "proportional", Category: cat},
			},
		},
	}
	return sc.restartRouterKeepingState()
}

func (sc *scenarioContext) thenScannedNegCouponCategoryStripped() error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan response")
	}
	for _, it := range sc.lastScan.Items {
		if it.Name == "Coupon" {
			if it.Category != "" {
				return fmt.Errorf("expected coupon category stripped to \"\", got %q", it.Category)
			}
			if it.AllocationMode != "proportional" {
				return fmt.Errorf("expected coupon allocation_mode \"proportional\", got %q", it.AllocationMode)
			}
			return nil
		}
	}
	return fmt.Errorf("coupon item not found in scan result: %+v", sc.lastScan.Items)
}

func (sc *scenarioContext) whenSaveScannedProportionalReceipt(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(sc.lastScan.Items))
	for _, it := range sc.lastScan.Items {
		assigned := []string{}
		if it.Name == "Jacket" {
			assigned = []string{actor.ID}
		} else if it.Name == "Boots" {
			assigned = []string{sam.ID}
		}
		m := map[string]any{
			"name":              it.Name,
			"amount_minor":      it.AmountMinor,
			"quantity":          it.Quantity,
			"assigned_user_ids": assigned,
			"category":          it.Category,
		}
		if it.AllocationMode != "" {
			m["allocation_mode"] = it.AllocationMode
		}
		items = append(items, m)
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"payee":           sc.lastScan.Merchant,
		"description":     "Scanned Prop Receipt",
		"expense_date":    "2026-12-20",
		"amount_minor":    sc.lastScan.TotalMinor,
		"paid_by_user_id": actor.ID,
		"split_mode":      "itemized",
		"tax_minor":       sc.lastScan.TaxMinor,
		"tip_minor":       sc.lastScan.TipMinor,
		"receipt_uri":     sc.lastScan.ReceiptURI,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("save scanned proportional receipt failed (%d): %s %v", code, string(body), err)
	}
	sc.lastExpense = &detail
	return nil
}

func (sc *scenarioContext) thenSavedExpenseTotalAndAlexSamOwed(totalStr, alexStr, samStr string) error {
	wantTotal, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	wantAlex, err := parseDollarMinor(alexStr)
	if err != nil {
		return err
	}
	wantSam, err := parseDollarMinor(samStr)
	if err != nil {
		return err
	}
	alex, _ := sc.userByName("Alex")
	sam, _ := sc.userByName("Sam")
	if sc.lastExpense.AmountMinor != wantTotal {
		return fmt.Errorf("expected total %d, got %d", wantTotal, sc.lastExpense.AmountMinor)
	}
	got := map[string]int64{}
	for _, sp := range sc.lastExpense.Splits {
		got[sp.UserID] = sp.OwedMinor
	}
	if got[alex.ID] != wantAlex || got[sam.ID] != wantSam {
		return fmt.Errorf("expected Alex=%d Sam=%d, got %v", wantAlex, wantSam, got)
	}
	return nil
}

func (sc *scenarioContext) whenAttemptEqualReceiptTotalMismatch(actorName, totalStr, taxStr, itemsSumStr string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	total, _ := parseDollarMinor(totalStr)
	tax, _ := parseDollarMinor(taxStr)
	itemsSum, _ := parseDollarMinor(itemsSumStr)
	half := itemsSum / 2
	items := []map[string]any{
		{"name": "Item A", "amount_minor": half, "quantity": 1, "assigned_user_ids": []string{}},
		{"name": "Item B", "amount_minor": itemsSum - half, "quantity": 1, "assigned_user_ids": []string{}},
	}
	sc.lastStoredItems = items
	sc.lastReceiptTaxMinor = tax
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Mismatch Equal Receipt",
		"expense_date":    "2026-12-20",
		"amount_minor":    total,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
		"tax_minor":       tax,
		"items":           items,
	}, actor.ID)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	return nil
}

func (sc *scenarioContext) whenAddNegDiscountSoEqualReceiptMatches(actorName, discStr, totalStr string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	disc, err := sc.parseOptionalSignedMinor(discStr)
	if err != nil {
		return err
	}
	total, err := parseDollarMinor(totalStr)
	if err != nil {
		return err
	}
	items := append(append([]map[string]any{}, sc.lastStoredItems...), map[string]any{
		"name":              "Coupon",
		"amount_minor":      disc,
		"quantity":          1,
		"allocation_mode":   "proportional",
		"assigned_user_ids": []string{},
	})
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Balanced Equal Receipt",
		"expense_date":    "2026-12-20",
		"amount_minor":    total,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    sc.allActiveGroupUserIDs(),
		"tax_minor":       sc.lastReceiptTaxMinor,
		"items":           items,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	sc.lastStatus, sc.lastBody = code, body
	if code == http.StatusCreated {
		sc.lastExpense = &detail
	}
	return nil
}

func (sc *scenarioContext) thenEqualExpenseSavedWithItems(wantStatus, wantCount int) error {
	if sc.lastStatus != wantStatus {
		return fmt.Errorf("expected HTTP %d, got %d: %s", wantStatus, sc.lastStatus, string(sc.lastBody))
	}
	if sc.lastExpense == nil || len(sc.lastExpense.Items) != wantCount {
		return fmt.Errorf("expected %d stored items, got %+v", wantCount, sc.lastExpense)
	}
	return nil
}

func (sc *scenarioContext) uploadReceiptFilesAPI(asUserID string, files []struct {
	name string
	ct   string
	data []byte
}) (*api.ScanReceiptResponse, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, f.name))
		hdr.Set("Content-Type", f.ct)
		part, err := mw.CreatePart(hdr)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(f.data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, sc.server.URL+fmt.Sprintf("/api/groups/%s/receipts/scan", sc.activeGroup), &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c, err := sc.cookieFor(asUserID)
	if err != nil {
		return nil, err
	}
	req.AddCookie(c)
	resp, err := sc.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	sc.lastStatus, sc.lastBody, sc.lastResp = resp.StatusCode, body, resp
	if resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("POST receipts/scan failed (%d): %s", resp.StatusCode, string(body))
	}
	var out api.ScanReceiptResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	sc.lastScan = &out
	return &out, nil
}

func (sc *scenarioContext) whenUserUploadsReceiptPDF(userName, filename string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	pdf := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	_, err = sc.uploadReceiptFilesAPI(u.ID, []struct {
		name string
		ct   string
		data []byte
	}{{name: filename, ct: "application/pdf", data: pdf}})
	return err
}

func (sc *scenarioContext) thenUploadedPDFSaved(wantCT string) error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan recorded")
	}
	if sc.lastScan.ContentType != wantCT || !strings.HasSuffix(sc.lastScan.ReceiptURI, ".pdf") {
		return fmt.Errorf("unexpected PDF scan metadata: ct=%q uri=%q", sc.lastScan.ContentType, sc.lastScan.ReceiptURI)
	}
	return nil
}

func (sc *scenarioContext) thenParsedModeAndAttachmentCount(wantMode string, wantCount int) error {
	if sc.lastScan == nil {
		return fmt.Errorf("no scan recorded")
	}
	if sc.lastScan.ParserMode != wantMode || len(sc.lastScan.Attachments) != wantCount {
		return fmt.Errorf("got mode=%q attachments=%d, want mode=%q count=%d", sc.lastScan.ParserMode, len(sc.lastScan.Attachments), wantMode, wantCount)
	}
	return nil
}

func (sc *scenarioContext) whenUserUploadsTwoReceiptPhotos(userName, f1, f2 string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	_, err = sc.uploadReceiptFilesAPI(u.ID, []struct {
		name string
		ct   string
		data []byte
	}{
		{name: f1, ct: "image/jpeg", data: bddSampleJPEG},
		{name: f2, ct: "image/jpeg", data: bddSampleJPEG},
	})
	return err
}

func (sc *scenarioContext) thenScanReturnsAttachmentsCount(wantCount int) error {
	if sc.lastScan == nil || len(sc.lastScan.Attachments) != wantCount {
		return fmt.Errorf("expected %d attachments in scan, got %+v", wantCount, sc.lastScan)
	}
	if sc.lastScan.ReceiptURI != sc.lastScan.Attachments[0].ReceiptURI {
		return fmt.Errorf("primary receipt_uri %q != attachments[0] %q", sc.lastScan.ReceiptURI, sc.lastScan.Attachments[0].ReceiptURI)
	}
	return nil
}

func (sc *scenarioContext) whenUserSavesMultiPageReceipt(actorName, paidByName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(paidByName)
	if err != nil {
		return err
	}
	sam, err := sc.userByName("Sam")
	if err != nil {
		return err
	}
	uris := make([]string, 0, len(sc.lastScan.Attachments))
	for _, a := range sc.lastScan.Attachments {
		uris = append(uris, a.ReceiptURI)
	}
	var detail api.ExpenseDetailDTO
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     "Multi-page receipt",
		"expense_date":    "2026-12-28",
		"amount_minor":    4400,
		"paid_by_user_id": payer.ID,
		"split_mode":      "equal",
		"participants":    []string{payer.ID, sam.ID},
		"receipt_uri":     sc.lastScan.ReceiptURI,
		"receipt_uris":    uris,
	}, actor.ID, &detail)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create multi-page expense = %d: %s", code, string(body))
	}
	sc.lastExpense = &detail
	return nil
}

func (sc *scenarioContext) thenExpenseDetailListsReceiptAttachments(wantCount int) error {
	if sc.lastExpense == nil || len(sc.lastExpense.ReceiptAttachments) != wantCount {
		return fmt.Errorf("expected %d receipt_attachments, got %+v", wantCount, sc.lastExpense)
	}
	for i, a := range sc.lastScan.Attachments {
		if sc.lastExpense.ReceiptAttachments[i].ReceiptURI != a.ReceiptURI {
			return fmt.Errorf("page %d mismatch: got %q want %q", i, sc.lastExpense.ReceiptAttachments[i].ReceiptURI, a.ReceiptURI)
		}
	}
	return nil
}

func (sc *scenarioContext) whenUserGeneratesIntakeToken(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	var out api.ReceiptIntakeTokenCreatedDTO
	code, body, err := sc.doJSON(http.MethodPost, "/api/users/me/receipt-intake-token", nil, u.ID, &out)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("POST receipt-intake-token = %d: %s", code, string(body))
	}
	sc.lastIntakeToken = out.Token
	return nil
}

func (sc *scenarioContext) thenIntakeTokenRejectedAt(path string) error {
	req, err := http.NewRequest(http.MethodGet, sc.server.URL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+sc.lastIntakeToken)
	resp, err := sc.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("expected intake token GET %s -> 401, got %d", path, resp.StatusCode)
	}
	return nil
}

func (sc *scenarioContext) whenUserStagesReceiptWithToken(userName, filename string) error {
	if _, err := sc.userByName(userName); err != nil {
		return err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, filename))
	hdr.Set("Content-Type", "image/jpeg")
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return err
	}
	if _, err := part.Write(bddSampleJPEG); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, sc.server.URL+"/api/receipt-intake", &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+sc.lastIntakeToken)
	resp, err := sc.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("POST /api/receipt-intake = %d: %s", resp.StatusCode, string(body))
	}
	var out api.ReceiptIntakeUploadResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}
	sc.lastIntakeID = out.IntakeID
	sc.lastIntakeOpenURL = out.OpenURL
	return nil
}

func (sc *scenarioContext) thenStagedIntakeHasOpenURL(substr string) error {
	if !strings.Contains(sc.lastIntakeOpenURL, substr) {
		return fmt.Errorf("open_url %q missing %q", sc.lastIntakeOpenURL, substr)
	}
	return nil
}

func (sc *scenarioContext) whenUserScansStagedIntake(userName, groupName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	gid := sc.activeGroup
	if strings.TrimSpace(groupName) != "" {
		if resolved, ok := sc.groupsByName[groupName]; ok && resolved != "" {
			gid = resolved
		}
	}
	var out api.ScanReceiptResponse
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/receipts/scan-intake/%s", gid, sc.lastIntakeID), map[string]any{}, u.ID, &out)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("scan-intake = %d: %s", code, string(body))
	}
	sc.lastScan = &out
	return nil
}

func (sc *scenarioContext) thenFetchingConsumedIntakeReturnsHTTP(wantStatus int) error {
	actorID := sc.activeUserID
	if actorID == "" {
		actor, err := sc.userByName("Alex")
		if err != nil {
			return err
		}
		actorID = actor.ID
	}
	code, body, _, err := sc.do(http.MethodGet, "/api/receipt-intake/"+sc.lastIntakeID, nil, actorID)
	if err != nil {
		return err
	}
	if code != wantStatus {
		return fmt.Errorf("GET consumed intake = %d, want %d (body=%s)", code, wantStatus, string(body))
	}
	return nil
}
