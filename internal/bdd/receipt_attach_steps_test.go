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
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

type receiptAttachState struct {
	refundsByDesc    map[string]string
	lastRefundScan   *api.ScanRefundReceiptResponse
	baselineBalances map[string]int64
}

func registerReceiptAttachSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	st := &receiptAttachState{
		refundsByDesc: make(map[string]string),
	}

	ctx.Step(`^"([^"]+)" creates an equal expense "([^"]+)" of "([^"]+)" paid by "([^"]+)" without a receipt$`, func(actor, desc, amt, payer string) error {
		return st.createEqualExpense(sc, actor, desc, amt, payer)
	})
	ctx.Step(`^"([^"]+)" attaches receipt photo "([^"]+)" to "([^"]+)" without Gemini extraction$`, func(actor, filename, desc string) error {
		return st.attachToExpense(sc, actor, filename, desc, false)
	})
	ctx.Step(`^"([^"]+)" adds receipt photo "([^"]+)" to "([^"]+)" without Gemini extraction$`, func(actor, filename, desc string) error {
		return st.attachToExpense(sc, actor, filename, desc, true)
	})
	ctx.Step(`^the expense "([^"]+)" lists (\d+) receipt_attachment(?:s)? with amount "([^"]+)"$`, func(desc string, count int, amt string) error {
		return st.assertExpenseReceiptCount(sc, desc, count, amt)
	})
	ctx.Step(`^the expense "([^"]+)" lists (\d+) receipt_attachments$`, func(desc string, count int) error {
		return st.assertExpenseReceiptCount(sc, desc, count, "")
	})
	ctx.Step(`^"([^"]+)" removes the first receipt from "([^"]+)"$`, func(actor, desc string) error {
		return st.removeFirstExpenseReceipt(sc, actor, desc)
	})
	ctx.Step(`^the expense "([^"]+)" lists (\d+) receipt_attachment and group balances are unchanged$`, func(desc string, count int) error {
		if err := st.assertExpenseReceiptCount(sc, desc, count, ""); err != nil {
			return err
		}
		return st.assertBalancesMatchBaseline(sc)
	})
	ctx.Step(`^"([^"]+)" creates an itemized expense "([^"]+)" of "([^"]+)" paid by "([^"]+)" with tax "([^"]+)" and items:$`, func(actor, desc, amt, payer, tax string, tbl *godog.Table) error {
		return st.createItemizedExpense(sc, actor, desc, amt, payer, tax, tbl)
	})
	ctx.Step(`^"([^"]+)" scans return receipt "([^"]+)" for expense "([^"]+)"$`, func(actor, filename, desc string) error {
		return st.scanRefundReceipt(sc, actor, filename, desc)
	})
	ctx.Step(`^the refund scan parser mode is "([^"]+)" and returns (\d+) attachment$`, func(mode string, count int) error {
		if st.lastRefundScan == nil {
			return fmt.Errorf("no refund scan recorded")
		}
		if st.lastRefundScan.ParserMode != mode {
			return fmt.Errorf("parser_mode = %q, want %q", st.lastRefundScan.ParserMode, mode)
		}
		if len(st.lastRefundScan.Attachments) != count {
			return fmt.Errorf("attachments len = %d, want %d", len(st.lastRefundScan.Attachments), count)
		}
		if st.lastRefundScan.SuggestedMode == "" || st.lastRefundScan.AmountMinor <= 0 || st.lastRefundScan.SuggestedDescription == "" {
			return fmt.Errorf("expected pre-filled scan fields, got mode=%q amt=%d desc=%q", st.lastRefundScan.SuggestedMode, st.lastRefundScan.AmountMinor, st.lastRefundScan.SuggestedDescription)
		}
		return nil
	})
	ctx.Step(`^"([^"]+)" creates a refund on "([^"]+)" using the scanned refund receipt$`, func(actor, expDesc string) error {
		return st.createRefundFromScan(sc, actor, expDesc)
	})
	ctx.Step(`^the saved refund lists (\d+) receipt_attachment and the receipt binary loads for group members$`, func(count int) error {
		if sc.lastRefund == nil {
			return fmt.Errorf("no refund recorded")
		}
		if len(sc.lastRefund.ReceiptAttachments) != count {
			return fmt.Errorf("refund receipt_attachments = %d, want %d", len(sc.lastRefund.ReceiptAttachments), count)
		}
		return st.assertAttachmentLoads(sc, sc.activeUserID, sc.lastRefund.ReceiptAttachments[0].PreviewURL)
	})
	ctx.Step(`^"([^"]+)" logs a confirmed proportional refund "([^"]+)" of "([^"]+)" on "([^"]+)" without a receipt$`, func(actor, refDesc, amt, expDesc string) error {
		return st.createProportionalRefund(sc, actor, refDesc, amt, expDesc)
	})
	ctx.Step(`^"([^"]+)" attaches receipt photo "([^"]+)" to refund "([^"]+)" without Gemini extraction$`, func(actor, filename, refDesc string) error {
		return st.attachToRefund(sc, actor, filename, refDesc, false)
	})
	ctx.Step(`^"([^"]+)" adds receipt photo "([^"]+)" to refund "([^"]+)" without Gemini extraction$`, func(actor, filename, refDesc string) error {
		return st.attachToRefund(sc, actor, filename, refDesc, true)
	})
	ctx.Step(`^the refund "([^"]+)" lists (\d+) receipt_attachment(?:s)?$`, func(refDesc string, count int) error {
		return st.assertRefundReceiptCount(sc, refDesc, count, false)
	})
	ctx.Step(`^the refund "([^"]+)" lists (\d+) receipt_attachments while settled$`, func(refDesc string, count int) error {
		return st.assertRefundReceiptCount(sc, refDesc, count, true)
	})
	ctx.Step(`^"([^"]+)" removes the first receipt from refund "([^"]+)"$`, func(actor, refDesc string) error {
		return st.removeFirstRefundReceipt(sc, actor, refDesc)
	})
	ctx.Step(`^"([^"]+)" settles up "([^"]+)" with "([^"]+)"$`, func(fromName, amtRaw, toName string) error {
		if err := st.settleUp(sc, fromName, amtRaw, toName); err != nil {
			return err
		}
		return st.snapshotBalances(sc, sc.activeUserID)
	})
	ctx.Step(`^the refund "([^"]+)" lists (\d+) receipt_attachment and the refund remains settled$`, func(refDesc string, count int) error {
		if err := st.assertRefundReceiptCount(sc, refDesc, count, true); err != nil {
			return err
		}
		return st.assertBalancesMatchBaseline(sc)
	})
}

func (st *receiptAttachState) doJSON(sc *scenarioContext, method, path, asUserID string, body any, out any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, sc.server.URL+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	sc.lastStatus = resp.StatusCode
	sc.lastBody = raw
	if out != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, raw, err
		}
	}
	return resp.StatusCode, raw, nil
}

func (st *receiptAttachState) snapshotBalances(sc *scenarioContext, asUserID string) error {
	var ledger api.LedgerResponse
	code, raw, err := st.doJSON(sc, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", sc.activeGroup), asUserID, nil, &ledger)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("load ledger failed (%d): %s %v", code, string(raw), err)
	}
	st.baselineBalances = make(map[string]int64, len(ledger.Balances))
	for _, b := range ledger.Balances {
		st.baselineBalances[b.UserID] = b.BalanceMinor
	}
	return nil
}

func (st *receiptAttachState) assertBalancesMatchBaseline(sc *scenarioContext) error {
	var ledger api.LedgerResponse
	code, raw, err := st.doJSON(sc, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", sc.activeGroup), sc.activeUserID, nil, &ledger)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("load ledger failed (%d): %s %v", code, string(raw), err)
	}
	for _, b := range ledger.Balances {
		if want := st.baselineBalances[b.UserID]; b.BalanceMinor != want {
			return fmt.Errorf("user %s balance = %d, want %d", b.UserID, b.BalanceMinor, want)
		}
	}
	return nil
}

func (st *receiptAttachState) createEqualExpense(sc *scenarioContext, actorName, desc, amtRaw, payerName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	amtMinor, err := parseDollarMinor(amtRaw)
	if err != nil {
		return err
	}
	rows, err := sc.queries.ListGroupMembers(context.Background(), sc.activeGroup)
	if err != nil {
		return fmt.Errorf("list group members: %w", err)
	}
	ids := make([]string, 0, len(rows))
	for _, m := range rows {
		ids = append(ids, m.ID)
	}
	var created api.ExpenseDetailDTO
	code, raw, err := st.doJSON(sc, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), actor.ID, map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-10",
		"amount_minor":    amtMinor,
		"paid_by_user_id": payer.ID,
		"split_mode":      "equal",
		"participants":    ids,
	}, &created)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create expense failed (%d): %s %v", code, string(raw), err)
	}
	sc.expensesByDesc[desc] = created.ID
	sc.lastExpense = &created
	return st.snapshotBalances(sc, actor.ID)
}

func (st *receiptAttachState) settleUp(sc *scenarioContext, fromName, amtRaw, toName string) error {
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	amtMinor, err := parseDollarMinor(amtRaw)
	if err != nil {
		return err
	}
	code, raw, err := st.doJSON(sc, http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", sc.activeGroup), from.ID, map[string]any{
		"from_user_id": from.ID,
		"to_user_id":   to.ID,
		"amount_minor": amtMinor,
		"settled_date": "2026-12-12",
		"method":       "venmo",
	}, nil)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("settle up failed (%d): %s %v", code, string(raw), err)
	}
	return nil
}

func (st *receiptAttachState) createItemizedExpense(sc *scenarioContext, actorName, desc, amtRaw, payerName, taxRaw string, tbl *godog.Table) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	payer, err := sc.userByName(payerName)
	if err != nil {
		return err
	}
	amtMinor, err := parseDollarMinor(amtRaw)
	if err != nil {
		return err
	}
	taxMinor, err := parseDollarMinor(taxRaw)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(tbl.Rows)-1)
	for _, row := range tbl.Rows[1:] {
		price, err := parseDollarMinor(row.Cells[1].Value)
		if err != nil {
			return err
		}
		var qty int
		if _, err := fmt.Sscanf(strings.TrimSpace(row.Cells[2].Value), "%d", &qty); err != nil {
			return err
		}
		assigned := []string{}
		for _, part := range strings.Split(row.Cells[3].Value, ",") {
			u, err := sc.userByName(strings.TrimSpace(part))
			if err != nil {
				return err
			}
			assigned = append(assigned, u.ID)
		}
		items = append(items, map[string]any{
			"name":              strings.TrimSpace(row.Cells[0].Value),
			"amount_minor":      price,
			"quantity":          qty,
			"assigned_user_ids": assigned,
		})
	}
	var created api.ExpenseDetailDTO
	code, raw, err := st.doJSON(sc, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), actor.ID, map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-10",
		"amount_minor":    amtMinor,
		"tax_minor":       taxMinor,
		"tip_minor":       0,
		"paid_by_user_id": payer.ID,
		"split_mode":      "itemized",
		"items":           items,
	}, &created)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create itemized expense failed (%d): %s %v", code, string(raw), err)
	}
	sc.expensesByDesc[desc] = created.ID
	sc.lastExpense = &created
	return nil
}

func (st *receiptAttachState) getExpense(sc *scenarioContext, asUserID, expID string) (api.ExpenseDetailDTO, error) {
	var detail api.ExpenseDetailDTO
	code, raw, err := st.doJSON(sc, http.MethodGet, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), asUserID, nil, &detail)
	if err != nil || code != http.StatusOK {
		return detail, fmt.Errorf("get expense failed (%d): %s %v", code, string(raw), err)
	}
	return detail, nil
}

func (st *receiptAttachState) attachToExpense(sc *scenarioContext, actorName, filename, desc string, appendMode bool) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	scan, err := sc.uploadReceiptAPI(actor.ID, filename, bddSampleJPEG, "false")
	if err != nil {
		return err
	}
	if scan.ParserMode != "attach_only" {
		return fmt.Errorf("expected attach_only parser mode, got %q", scan.ParserMode)
	}
	uris := []string{scan.ReceiptURI}
	if appendMode {
		cur, err := st.getExpense(sc, actor.ID, expID)
		if err != nil {
			return err
		}
		existing := make([]string, 0, len(cur.ReceiptAttachments)+1)
		for _, a := range cur.ReceiptAttachments {
			existing = append(existing, a.ReceiptURI)
		}
		uris = append(existing, scan.ReceiptURI)
	}
	var updated api.ExpenseDetailDTO
	code, raw, err := st.doJSON(sc, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), actor.ID, map[string]any{
		"receipt_uris": uris,
	}, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("patch expense receipts failed (%d): %s %v", code, string(raw), err)
	}
	sc.lastExpense = &updated
	return nil
}

func (st *receiptAttachState) removeFirstExpenseReceipt(sc *scenarioContext, actorName, desc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[desc]
	cur, err := st.getExpense(sc, actor.ID, expID)
	if err != nil {
		return err
	}
	if len(cur.ReceiptAttachments) == 0 {
		return fmt.Errorf("expense %q has no receipts to remove", desc)
	}
	rem := make([]string, 0, len(cur.ReceiptAttachments)-1)
	for _, a := range cur.ReceiptAttachments[1:] {
		rem = append(rem, a.ReceiptURI)
	}
	var updated api.ExpenseDetailDTO
	code, raw, err := st.doJSON(sc, http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), actor.ID, map[string]any{
		"receipt_uris": rem,
	}, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("remove expense receipt failed (%d): %s %v", code, string(raw), err)
	}
	sc.lastExpense = &updated
	return nil
}

func (st *receiptAttachState) assertExpenseReceiptCount(sc *scenarioContext, desc string, count int, wantAmt string) error {
	expID := sc.expensesByDesc[desc]
	cur, err := st.getExpense(sc, sc.activeUserID, expID)
	if err != nil {
		return err
	}
	if len(cur.ReceiptAttachments) != count {
		return fmt.Errorf("expense %q receipt_attachments = %d, want %d", desc, len(cur.ReceiptAttachments), count)
	}
	if wantAmt != "" {
		wantMinor, err := parseDollarMinor(wantAmt)
		if err != nil {
			return err
		}
		if cur.AmountMinor != wantMinor {
			return fmt.Errorf("expense %q amount_minor = %d, want %d", desc, cur.AmountMinor, wantMinor)
		}
	}
	return nil
}

func (st *receiptAttachState) scanRefundReceipt(sc *scenarioContext, actorName, filename, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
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
	req, err := http.NewRequest(http.MethodPost, sc.server.URL+fmt.Sprintf("/api/groups/%s/expenses/%s/refunds/scan", sc.activeGroup, expID), &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c, err := sc.cookieFor(actor.ID)
	if err != nil {
		return err
	}
	req.AddCookie(c)
	resp, err := sc.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("refunds/scan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var out api.ScanRefundReceiptResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	st.lastRefundScan = &out
	return nil
}

func (st *receiptAttachState) createRefundFromScan(sc *scenarioContext, actorName, expDesc string) error {
	if st.lastRefundScan == nil {
		return fmt.Errorf("no refund scan available")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	scan := st.lastRefundScan
	body := map[string]any{
		"refund_date":  scan.RefundDate,
		"description":  scan.SuggestedDescription,
		"note":         scan.Note,
		"mode":         scan.SuggestedMode,
		"receipt_uri":  scan.ReceiptURI,
		"receipt_uris": []string{scan.ReceiptURI},
	}
	if scan.RefundDate == "" {
		body["refund_date"] = "2026-12-12"
	}
	if scan.SuggestedMode == "items" && len(scan.MatchedItems) > 0 {
		items := make([]map[string]any, 0, len(scan.MatchedItems))
		for _, m := range scan.MatchedItems {
			items = append(items, map[string]any{"expense_item_id": m.ExpenseItemID, "quantity": m.Quantity})
		}
		body["items"] = items
	} else {
		body["mode"] = "proportional"
		amt := scan.AmountMinor
		if amt <= 0 {
			amt = 1000
		}
		body["amount_minor"] = amt
	}
	var created api.RefundDTO
	code, raw, err := st.doJSON(sc, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", sc.activeGroup, expID), actor.ID, body, &created)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create refund from scan failed (%d): %s %v", code, string(raw), err)
	}
	sc.lastRefund = &created
	st.refundsByDesc[created.Description] = created.ID
	return nil
}

func (st *receiptAttachState) createProportionalRefund(sc *scenarioContext, actorName, refDesc, amtRaw, expDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	expID := sc.expensesByDesc[expDesc]
	amtMinor, err := parseDollarMinor(amtRaw)
	if err != nil {
		return err
	}
	var created api.RefundDTO
	code, raw, err := st.doJSON(sc, http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses/%s/refunds", sc.activeGroup, expID), actor.ID, map[string]any{
		"description":  refDesc,
		"refund_date":  "2026-12-11",
		"mode":         "proportional",
		"amount_minor": amtMinor,
		"status":       "confirmed",
	}, &created)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("create refund failed (%d): %s %v", code, string(raw), err)
	}
	sc.lastRefund = &created
	st.refundsByDesc[refDesc] = created.ID
	return nil
}

func (st *receiptAttachState) findRefund(sc *scenarioContext, asUserID, refID string) (api.RefundDTO, error) {
	var ledger api.LedgerResponse
	code, raw, err := st.doJSON(sc, http.MethodGet, fmt.Sprintf("/api/groups/%s/ledger", sc.activeGroup), asUserID, nil, &ledger)
	if err != nil || code != http.StatusOK {
		return api.RefundDTO{}, fmt.Errorf("load ledger failed (%d): %s %v", code, string(raw), err)
	}
	for _, r := range ledger.OpenRefunds {
		if r.ID == refID {
			return r, nil
		}
	}
	if sc.lastExpense != nil {
		detail, err := st.getExpense(sc, asUserID, sc.lastExpense.ID)
		if err == nil {
			for _, r := range detail.Refunds {
				if r.ID == refID {
					return r, nil
				}
			}
		}
	}
	return api.RefundDTO{}, fmt.Errorf("refund %q not found", refID)
}

func (st *receiptAttachState) attachToRefund(sc *scenarioContext, actorName, filename, refDesc string, appendMode bool) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	refID := st.refundsByDesc[refDesc]
	scan, err := sc.uploadReceiptAPI(actor.ID, filename, bddSampleJPEG, "false")
	if err != nil {
		return err
	}
	uris := []string{scan.ReceiptURI}
	if appendMode {
		cur, err := st.findRefund(sc, actor.ID, refID)
		if err != nil {
			return err
		}
		existing := make([]string, 0, len(cur.ReceiptAttachments)+1)
		for _, a := range cur.ReceiptAttachments {
			existing = append(existing, a.ReceiptURI)
		}
		uris = append(existing, scan.ReceiptURI)
	}
	var updated api.RefundDTO
	code, raw, err := st.doJSON(sc, http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", sc.activeGroup, refID), actor.ID, map[string]any{
		"receipt_uris": uris,
	}, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("patch refund receipts failed (%d): %s %v", code, string(raw), err)
	}
	sc.lastRefund = &updated
	return nil
}

func (st *receiptAttachState) removeFirstRefundReceipt(sc *scenarioContext, actorName, refDesc string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	refID := st.refundsByDesc[refDesc]
	cur, err := st.findRefund(sc, actor.ID, refID)
	if err != nil {
		return err
	}
	rem := make([]string, 0, len(cur.ReceiptAttachments)-1)
	for _, a := range cur.ReceiptAttachments[1:] {
		rem = append(rem, a.ReceiptURI)
	}
	var updated api.RefundDTO
	code, raw, err := st.doJSON(sc, http.MethodPatch, fmt.Sprintf("/api/groups/%s/refunds/%s", sc.activeGroup, refID), actor.ID, map[string]any{
		"receipt_uris": rem,
	}, &updated)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("remove refund receipt failed (%d): %s %v", code, string(raw), err)
	}
	sc.lastRefund = &updated
	return nil
}

func (st *receiptAttachState) assertRefundReceiptCount(sc *scenarioContext, refDesc string, count int, wantSettled bool) error {
	refID := st.refundsByDesc[refDesc]
	cur, err := st.findRefund(sc, sc.activeUserID, refID)
	if err != nil {
		return err
	}
	if len(cur.ReceiptAttachments) != count {
		return fmt.Errorf("refund %q receipt_attachments = %d, want %d", refDesc, len(cur.ReceiptAttachments), count)
	}
	if wantSettled && !cur.IsSettled {
		return fmt.Errorf("refund %q expected to remain settled", refDesc)
	}
	return nil
}

func (st *receiptAttachState) assertAttachmentLoads(sc *scenarioContext, asUserID, previewURL string) error {
	req, err := http.NewRequest(http.MethodGet, sc.server.URL+previewURL, nil)
	if err != nil {
		return err
	}
	c, err := sc.cookieFor(asUserID)
	if err != nil {
		return err
	}
	req.AddCookie(c)
	resp, err := sc.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s = %d, want 200", previewURL, resp.StatusCode)
	}
	return nil
}
