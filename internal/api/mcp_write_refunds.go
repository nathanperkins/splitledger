package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 5. add_refunds (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpRefundItemEntry struct {
	ExpenseItemID string `json:"expense_item_id"`
	Quantity      *int   `json:"quantity,omitempty"`
}

type mcpRefundCustomCreditEntry struct {
	Member string          `json:"member"`
	Amount json.RawMessage `json:"amount"`
}

type mcpAddRefundItemInput struct {
	ExpenseID     string                       `json:"expense_id"`
	Mode          string                       `json:"mode"`
	Amount        json.RawMessage              `json:"amount,omitempty"`
	Currency      string                       `json:"currency,omitempty"`
	Date          string                       `json:"date,omitempty"`
	Description   string                       `json:"description,omitempty"`
	ReceivedBy    string                       `json:"received_by,omitempty"`
	Status        string                       `json:"status,omitempty"`
	Note          string                       `json:"note,omitempty"`
	Items         []mcpRefundItemEntry         `json:"items,omitempty"`
	CustomCredits []mcpRefundCustomCreditEntry `json:"custom_credits,omitempty"`
}

type mcpAddRefundsInput struct {
	GroupID string                  `json:"group_id"`
	Refunds []mcpAddRefundItemInput `json:"refunds"`
}

func (s *server) buildMCPRefundWriteResponse(rf RefundDTO, groupID string, members groupMembersData, status string) map[string]any {
	credits := mcpRefundCreditsList(rf.CreditedByUser, rf.Currency, members)
	payload := map[string]any{
		"status":              status,
		"id":                  rf.ID,
		"group_id":            rf.GroupID,
		"expense_id":          rf.ExpenseID,
		"expense_description": rf.ExpenseDescription,
		"description":         rf.Description,
		"refund_date":         rf.RefundDate,
		"amount_minor":        rf.AmountMinor,
		"currency":            rf.Currency,
		"amount_formatted":    formatMCPMoney(rf.AmountMinor, rf.Currency),
		"received_by_user_id": rf.ReceivedByUserID,
		"received_by_name":    rf.ReceivedByName,
		"mode":                rf.Mode,
		"refund_status":       rf.Status,
		"note":                rf.Note,
		"user_net_minor":      rf.UserNetMinor,
		"user_net_formatted":  formatMCPSignedMoney(rf.UserNetMinor, rf.Currency),
		"has_receipt":         rf.ReceiptURI != "" || len(rf.ReceiptAttachments) > 0,
		"credits":             credits,
		"refunded_items":      rf.RefundedItems,
		"url":                 mcpExpenseURL(s.publicURL, groupID, rf.ExpenseID),
	}
	if rf.DeletedAt != "" {
		payload["deleted_at"] = rf.DeletedAt
	}
	return payload
}

type mcpAddRefundOutcome struct {
	status     string // "created", "outside_mcp_window", "failed"
	expenseID  string
	refundID   string
	refund     map[string]any
	outsideWin *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

func prepareMCPAddRefundInput(gctx mcpGroupCtx, parentID string, in mcpAddRefundItemInput, now time.Time) (createRefundInput, string, error) {
	desc, err := validateMCPTextField("description", in.Description, maxMCPRefundDescRunes, false)
	if err != nil {
		return createRefundInput{}, "", err
	}
	note, err := validateMCPTextField("note", in.Note, maxMCPNoteRunes, true)
	if err != nil {
		return createRefundInput{}, "", err
	}

	curr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		curr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return createRefundInput{}, "", err
		}
	}

	refundDate := strings.TrimSpace(in.Date)
	if refundDate == "" {
		refundDate = now.Format("2006-01-02")
	} else {
		refundDate, err = validateISODate(refundDate)
		if err != nil {
			return createRefundInput{}, "", err
		}
	}

	var amountMinorPtr *int64
	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, curr, false)
		if err != nil {
			return createRefundInput{}, "", err
		}
		amountMinorPtr = &minor
	}

	var receivedByID string
	if strings.TrimSpace(in.ReceivedBy) != "" {
		m, err := resolveMCPGroupMember(gctx.members, in.ReceivedBy, gctx.callerID)
		if err != nil {
			return createRefundInput{}, "", err
		}
		receivedByID = m.ID
	}

	var items []RefundItemInputDTO
	if len(in.Items) > 0 {
		if len(in.Items) > maxExpenseItems {
			return createRefundInput{}, "", fmt.Errorf("at most %d items are allowed per refund", maxExpenseItems)
		}
		items = make([]RefundItemInputDTO, 0, len(in.Items))
		for i, it := range in.Items {
			if containsControlChar(it.ExpenseItemID) {
				return createRefundInput{}, "", fmt.Errorf("items[%d].expense_item_id must not contain control characters", i)
			}
			id := strings.TrimSpace(it.ExpenseItemID)
			if id == "" {
				return createRefundInput{}, "", fmt.Errorf("items[%d].expense_item_id is required", i)
			}
			qty := 1
			if it.Quantity != nil {
				if *it.Quantity < 1 || *it.Quantity > maxExpenseItemQty {
					return createRefundInput{}, "", fmt.Errorf("items[%d].quantity must be between 1 and %d", i, maxExpenseItemQty)
				}
				qty = *it.Quantity
			}
			items = append(items, RefundItemInputDTO{
				ExpenseItemID: id,
				Quantity:      qty,
			})
		}
	}

	var customCredits map[string]int64
	if len(in.CustomCredits) > 0 {
		if len(in.CustomCredits) > maxMCPSplitEntries {
			return createRefundInput{}, "", fmt.Errorf("at most %d custom_credits entries are allowed", maxMCPSplitEntries)
		}
		customCredits = make(map[string]int64, len(in.CustomCredits))
		for i, cc := range in.CustomCredits {
			m, err := resolveMCPGroupMember(gctx.members, cc.Member, gctx.callerID)
			if err != nil {
				return createRefundInput{}, "", fmt.Errorf("custom_credits[%d].member: %s", i, err.Error())
			}
			if _, dup := customCredits[m.ID]; dup {
				return createRefundInput{}, "", fmt.Errorf("duplicate member %q in custom_credits", m.Name)
			}
			minor, _, err := parseMCPAmountRaw(cc.Amount, curr, true)
			if err != nil {
				return createRefundInput{}, "", fmt.Errorf("custom_credits[%d].amount: %s", i, err.Error())
			}
			customCredits[m.ID] = minor
		}
	}

	var createIn createRefundInput
	createIn.GroupID = gctx.group.ID
	createIn.ExpenseID = parentID
	createIn.Body.Description = desc
	createIn.Body.RefundDate = refundDate
	createIn.Body.Mode = strings.TrimSpace(in.Mode)
	createIn.Body.Status = strings.TrimSpace(in.Status)
	createIn.Body.ReceivedByUserID = receivedByID
	createIn.Body.AmountMinor = amountMinorPtr
	createIn.Body.Currency = &curr
	createIn.Body.Items = items
	createIn.Body.CustomCredits = customCredits
	createIn.Body.Note = note
	return createIn, curr, nil
}

func (s *server) addMCPRefundItem(ctx context.Context, groupID string, in mcpAddRefundItemInput, now time.Time) mcpAddRefundOutcome {
	expenseID := strings.TrimSpace(in.ExpenseID)
	fail := func(code, msg string) mcpAddRefundOutcome {
		return mcpAddRefundOutcome{
			status:     "failed",
			expenseID:  expenseID,
			errCode:    code,
			errMessage: msg,
		}
	}
	outside := func(win mcpWindowMeta) mcpAddRefundOutcome {
		return mcpAddRefundOutcome{
			status:     "outside_mcp_window",
			expenseID:  expenseID,
			outsideWin: &win,
			errCode:    "outside_mcp_window",
			errMessage: mcpOutsideWindowMessage(win),
			webURL:     mcpExpenseURL(s.publicURL, groupID, expenseID),
		}
	}

	if containsControlChar(in.ExpenseID) {
		return fail("validation_error", "expense_id must not contain control characters")
	}
	if expenseID == "" {
		return fail("validation_error", "expense_id is required")
	}

	gctx, parent, outsideWin, err := s.checkMCPExpenseWindow(ctx, groupID, expenseID, now)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}
	if outsideWin != nil {
		return outside(*outsideWin)
	}

	createIn, _, err := prepareMCPAddRefundInput(gctx, parent.ID, in, now)
	if err != nil {
		return fail("validation_error", err.Error())
	}

	var txOutsideWin *mcpWindowMeta
	out, err := s.createRefundWithGuard(ctx, &createIn, s.mcpWindowGuard(now, &txOutsideWin))
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return outside(*txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	payload := s.buildMCPRefundWriteResponse(out.Body, gctx.group.ID, gctx.members, "created")
	webURL, _ := payload["url"].(string)
	return mcpAddRefundOutcome{
		status:    "created",
		expenseID: out.Body.ExpenseID,
		refundID:  out.Body.ID,
		refund:    payload,
		webURL:    webURL,
	}
}

func (s *server) mcpAddRefunds(ctx context.Context, _ *mcp.CallToolRequest, in mcpAddRefundsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Refunds) == 0 {
		return mcpErrorResult("validation_error", "refunds must contain at least 1 item", nil)
	}
	if len(in.Refunds) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("refunds cannot exceed %d items", maxMCPBatchSize), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Refunds))
	var created, outsideWindow, failed int

	for i, item := range in.Refunds {
		outcome := s.addMCPRefundItem(ctx, gctx.group.ID, item, now)
		entry := map[string]any{
			"index":      i,
			"status":     outcome.status,
			"expense_id": outcome.expenseID,
		}
		switch outcome.status {
		case "created":
			created++
			entry["refund_id"] = outcome.refundID
			entry["refund"] = outcome.refund
			if outcome.webURL != "" {
				entry["url"] = outcome.webURL
			}
		case "outside_mcp_window":
			outsideWindow++
			entry["error"] = "outside_mcp_window"
			entry["message"] = outcome.errMessage
			if outcome.webURL != "" {
				entry["url"] = outcome.webURL
			}
			if outcome.outsideWin != nil {
				entry["mcp_window"] = *outcome.outsideWin
			}
		default:
			failed++
			entry["error"] = outcome.errCode
			entry["message"] = outcome.errMessage
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":              len(in.Refunds),
			"created":            created,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "created",
		succeeded:     created,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(in.Refunds),
	})
}
