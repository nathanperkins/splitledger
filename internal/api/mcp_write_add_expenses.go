package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 1. add_expenses
// ---------------------------------------------------------------------------

type mcpAddExpenseItemInput struct {
	Payee       string                `json:"payee"`
	Amount      json.RawMessage       `json:"amount,omitempty"`
	Currency    string                `json:"currency,omitempty"`
	PaidBy      string                `json:"paid_by"`
	Description string                `json:"description,omitempty"`
	Date        string                `json:"date,omitempty"`
	SplitMode   string                `json:"split_mode,omitempty"`
	Splits      []mcpSplitEntry       `json:"splits,omitempty"`
	Tags        []string              `json:"tags,omitempty"`
	Metadata    map[string]string     `json:"metadata,omitempty"`
	Category    string                `json:"category,omitempty"`
	FXRate      string                `json:"fx_rate,omitempty"`
	FXRateDate  string                `json:"fx_rate_date,omitempty"`
	Items       []mcpExpenseItemEntry `json:"items,omitempty"`
	Tax         json.RawMessage       `json:"tax,omitempty"`
	Tip         json.RawMessage       `json:"tip,omitempty"`
	Force       *bool                 `json:"force,omitempty"`
}

type mcpAddExpensesInput struct {
	GroupID  string                   `json:"group_id"`
	Force    bool                     `json:"force,omitempty"`
	Expenses []mcpAddExpenseItemInput `json:"expenses"`
}

type mcpAddExpenseOutcome struct {
	status     string // "created", "possible_duplicate", "failed"
	payee      string
	expenseID  string
	expense    map[string]any
	matches    []map[string]any
	dupWinMeta *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

type parsedMCPAddExpense struct {
	payee         string
	desc          string
	expDate       string
	metadata      map[string]string
	inputCurr     string
	paidByMember  sqlc.ListGroupMembersRow
	splitMode     string
	items         []ExpenseItemDTO
	taxMinor      int64
	tipMinor      int64
	amountMinor   int64
	parsedSplits  parsedMCPSplits
	fxRatePtr     *string
	fxRateDatePtr *string
}

func parseMCPAddExpenseFields(gctx mcpGroupCtx, in mcpAddExpenseItemInput, now time.Time) (parsedMCPAddExpense, string, error) {
	payee, desc, err := validatePayeeAndDescription(in.Payee, in.Description)
	if err != nil {
		return parsedMCPAddExpense{}, "", err
	}

	expDate := strings.TrimSpace(in.Date)
	if expDate == "" {
		expDate = now.Format("2006-01-02")
	} else {
		expDate, err = validateISODate(expDate)
		if err != nil {
			return parsedMCPAddExpense{}, payee, err
		}
	}

	metadata, err := validateMetadata(in.Metadata)
	if err != nil {
		return parsedMCPAddExpense{}, payee, err
	}

	inputCurr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		inputCurr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return parsedMCPAddExpense{}, payee, err
		}
	}

	paidByMember, err := resolveMCPGroupMember(gctx.members, in.PaidBy, gctx.callerID)
	if err != nil {
		return parsedMCPAddExpense{}, payee, err
	}

	splitMode := strings.TrimSpace(in.SplitMode)
	hasTax := isRawJSONSet(in.Tax)
	hasTip := isRawJSONSet(in.Tip)
	hasItems := len(in.Items) > 0

	// Reject foreign-currency itemized/tax/tip/items BEFORE any FX lookup.
	if inputCurr != gctx.groupCurrency {
		if splitMode == string(ledger.SplitItemized) || hasItems || hasTax || hasTip {
			return parsedMCPAddExpense{}, payee, fmt.Errorf("foreign-currency itemized expenses, items, tax, and tip are not supported; enter them in %s", gctx.groupCurrency)
		}
	}

	var items []ExpenseItemDTO
	if hasItems {
		if splitMode == string(ledger.SplitPersonal) {
			if err := validateMCPPersonalItems(in.Items); err != nil {
				return parsedMCPAddExpense{}, payee, err
			}
		}
		items, err = parseMCPItems(in.Items, gctx.members, inputCurr, nil, gctx.callerID)
		if err != nil {
			return parsedMCPAddExpense{}, payee, err
		}
	}

	var taxMinor, tipMinor int64
	if hasTax {
		taxMinor, _, err = parseMCPAmountRaw(in.Tax, inputCurr, true)
		if err != nil {
			return parsedMCPAddExpense{}, payee, fmt.Errorf("tax: %w", err)
		}
	}
	if hasTip {
		tipMinor, _, err = parseMCPAmountRaw(in.Tip, inputCurr, true)
		if err != nil {
			return parsedMCPAddExpense{}, payee, fmt.Errorf("tip: %w", err)
		}
	}

	var amountMinor int64
	if isRawJSONSet(in.Amount) {
		allowZero := splitMode == string(ledger.SplitItemized) && len(items) > 0
		amountMinor, _, err = parseMCPAmountRaw(in.Amount, inputCurr, allowZero)
		if err != nil {
			return parsedMCPAddExpense{}, payee, err
		}
	} else if splitMode != string(ledger.SplitItemized) || len(items) == 0 {
		return parsedMCPAddExpense{}, payee, errors.New("amount is required")
	}

	// Validate line-total sum with big.Int (AmountMinor is line total, NOT unit price)
	// before FX resolution or duplicate detection.
	if hasItems || hasTax || hasTip {
		itemizedSum, sumErr := sumMCPItemizedTotal(items, taxMinor, tipMinor)
		if sumErr != nil {
			return parsedMCPAddExpense{}, payee, sumErr
		}
		if amountMinor == 0 && splitMode == string(ledger.SplitItemized) && len(items) > 0 {
			if itemizedSum <= 0 {
				return parsedMCPAddExpense{}, payee, errors.New("itemized total must be greater than zero")
			}
		}
	}

	parsedSplits, err := parseMCPSplits(splitMode, in.Splits, gctx.members, inputCurr, gctx.callerID)
	if err != nil {
		return parsedMCPAddExpense{}, payee, err
	}

	var fxRatePtr, fxRateDatePtr *string
	if r := strings.TrimSpace(in.FXRate); r != "" {
		fxRatePtr = &r
	}
	if d := strings.TrimSpace(in.FXRateDate); d != "" {
		fxRateDatePtr = &d
	}

	return parsedMCPAddExpense{
		payee:         payee,
		desc:          desc,
		expDate:       expDate,
		metadata:      metadata,
		inputCurr:     inputCurr,
		paidByMember:  paidByMember,
		splitMode:     splitMode,
		items:         items,
		taxMinor:      taxMinor,
		tipMinor:      tipMinor,
		amountMinor:   amountMinor,
		parsedSplits:  parsedSplits,
		fxRatePtr:     fxRatePtr,
		fxRateDatePtr: fxRateDatePtr,
	}, payee, nil
}

func (s *server) addMCPExpenseItem(ctx context.Context, gctx mcpGroupCtx, in mcpAddExpenseItemInput, force bool, now time.Time) mcpAddExpenseOutcome {
	payeeLabel := ""
	fail := func(code, msg string) mcpAddExpenseOutcome {
		return mcpAddExpenseOutcome{
			status:     "failed",
			payee:      payeeLabel,
			errCode:    code,
			errMessage: msg,
		}
	}

	parsed, pLabel, err := parseMCPAddExpenseFields(gctx, in, now)
	payeeLabel = pLabel
	if err != nil {
		return fail("validation_error", err.Error())
	}
	payee, desc, expDate, metadata := parsed.payee, parsed.desc, parsed.expDate, parsed.metadata
	inputCurr, paidByMember, splitMode := parsed.inputCurr, parsed.paidByMember, parsed.splitMode
	items, taxMinor, tipMinor, amountMinor := parsed.items, parsed.taxMinor, parsed.tipMinor, parsed.amountMinor
	parsedSplits, fxRatePtr, fxRateDatePtr := parsed.parsedSplits, parsed.fxRatePtr, parsed.fxRateDatePtr

	// Resolve FX rate strictly ONCE outside the SQLite write lock.
	fxRes, err := s.resolveFXInput(ctx, inputCurr, gctx.groupCurrency, expDate, amountMinor, fxRatePtr, fxRateDatePtr)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	// Run duplicate guard atomically inside the write transaction when force is not true.
	var (
		dupMatches []map[string]any
		dupWinMeta mcpWindowMeta
		dupHook    createExpenseHook
	)
	if !force {
		dupHook = func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, members groupMembersData, canonicalTotal int64) error {
			win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
			if err != nil {
				return err
			}
			dupWinMeta = win.Meta()
			matches, _, err := s.findDuplicateMatchesMCPTx(ctx, q, group.ID, members, win, payee, desc, expDate, canonicalTotal, "", gctx.groupCurrency)
			if err != nil {
				return err
			}
			if len(matches) > 0 {
				dupMatches = matches
				return errMCPPossibleDuplicate
			}
			return nil
		}
	}

	var createIn createExpenseInput
	createIn.GroupID = gctx.group.ID
	createIn.Body.Payee = payee
	createIn.Body.Description = desc
	createIn.Body.ExpenseDate = expDate
	createIn.Body.AmountMinor = amountMinor
	createIn.Body.Currency = &inputCurr
	createIn.Body.FXRate = fxRatePtr
	createIn.Body.FXRateDate = fxRateDatePtr
	createIn.Body.PaidByUserID = paidByMember.ID
	createIn.Body.SplitMode = splitMode
	createIn.Body.Participants = parsedSplits.participants
	createIn.Body.ExactMinor = parsedSplits.exactMinor
	createIn.Body.Percents = parsedSplits.percents
	createIn.Body.Shares = parsedSplits.shares
	createIn.Body.Tags = in.Tags
	createIn.Body.Metadata = metadata
	createIn.Body.Category = strings.TrimSpace(in.Category)
	createIn.Body.Items = items
	createIn.Body.TaxMinor = taxMinor
	createIn.Body.TipMinor = tipMinor

	out, err := s.createExpenseWithFX(ctx, &createIn, &fxRes, dupHook)
	if err != nil {
		if errors.Is(err, errMCPPossibleDuplicate) {
			meta := dupWinMeta
			return mcpAddExpenseOutcome{
				status:     "possible_duplicate",
				payee:      payee,
				matches:    dupMatches,
				dupWinMeta: &meta,
				errMessage: "Possible duplicate expense(s) found. No expense was created. Review the matches with the user and retry with force: true only if they confirm creating it.",
			}
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	payload := s.buildMCPExpenseWriteResponse(out.Body, gctx.group.ID, "created", gctx.members.Names)
	webURL, _ := payload["url"].(string)
	return mcpAddExpenseOutcome{
		status:    "created",
		payee:     out.Body.Payee,
		expenseID: out.Body.ID,
		expense:   payload,
		webURL:    webURL,
	}
}

func (s *server) mcpAddExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpAddExpensesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Expenses) == 0 {
		return mcpErrorResult("validation_error", "expenses must contain at least 1 item", nil)
	}
	if len(in.Expenses) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("expenses cannot exceed %d items", maxMCPBatchSize), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Expenses))
	var created, possibleDup, failed int

	for i, item := range in.Expenses {
		force := in.Force
		if item.Force != nil {
			force = *item.Force
		}
		outcome := s.addMCPExpenseItem(ctx, gctx, item, force, now)
		entry := map[string]any{
			"index":  i,
			"status": outcome.status,
			"payee":  outcome.payee,
		}
		switch outcome.status {
		case "created":
			created++
			entry["expense_id"] = outcome.expenseID
			entry["expense"] = outcome.expense
			if outcome.webURL != "" {
				entry["web_url"] = outcome.webURL
			}
		case "possible_duplicate":
			possibleDup++
			entry["message"] = outcome.errMessage
			entry["matches"] = outcome.matches
			if outcome.dupWinMeta != nil {
				entry["mcp_window"] = *outcome.dupWinMeta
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
			"total":              len(in.Expenses),
			"created":            created,
			"possible_duplicate": possibleDup,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:      "created",
		succeeded:         created,
		possibleDuplicate: possibleDup,
		failed:            failed,
		total:             len(in.Expenses),
	})
}
