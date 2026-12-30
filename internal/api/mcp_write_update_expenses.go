package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 2. update_expenses
// ---------------------------------------------------------------------------

type mcpUpdateExpenseItemInput struct {
	ExpenseID       string                `json:"expense_id"`
	Payee           *string               `json:"payee,omitempty"`
	Description     *string               `json:"description,omitempty"`
	Date            *string               `json:"date,omitempty"`
	Amount          json.RawMessage       `json:"amount,omitempty"`
	Currency        *string               `json:"currency,omitempty"`
	PaidBy          *string               `json:"paid_by,omitempty"`
	UseDefaultSplit bool                  `json:"use_default_split,omitempty"`
	SplitMode       *string               `json:"split_mode,omitempty"`
	Splits          []mcpSplitEntry       `json:"splits,omitempty"`
	Tags            []string              `json:"tags,omitempty"`
	TagsAdd         []string              `json:"tags_add,omitempty"`
	TagsRemove      []string              `json:"tags_remove,omitempty"`
	Metadata        map[string]string     `json:"metadata,omitempty"`
	MetadataSet     map[string]string     `json:"metadata_set,omitempty"`
	MetadataRemove  []string              `json:"metadata_remove,omitempty"`
	Category        *string               `json:"category,omitempty"`
	FXRate          *string               `json:"fx_rate,omitempty"`
	FXRateDate      *string               `json:"fx_rate_date,omitempty"`
	Items           []mcpExpenseItemEntry `json:"items,omitempty"`
	Tax             json.RawMessage       `json:"tax,omitempty"`
	Tip             json.RawMessage       `json:"tip,omitempty"`
}

type mcpUpdateExpensesInput struct {
	GroupID string                      `json:"group_id"`
	Updates []mcpUpdateExpenseItemInput `json:"updates"`
}

type mcpUpdateExpenseOutcome struct {
	status     string // "updated", "outside_mcp_window", "failed"
	expenseID  string
	expense    map[string]any
	outsideWin *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

func (s *server) prepareMCPUpdateExpensePatch(ctx context.Context, gctx mcpGroupCtx, existing sqlc.Expense, in mcpUpdateExpenseItemInput, guard expenseWindowGuard) (patchExpenseInput, *metadataPatch, *tagPatch, string, error) {
	if in.UseDefaultSplit && (in.SplitMode != nil || in.Splits != nil) {
		return patchExpenseInput{}, nil, nil, "validation_error", errors.New("use_default_split cannot be combined with split_mode or splits")
	}

	hasTagsReplace := in.Tags != nil
	hasTagsIncremental := in.TagsAdd != nil || in.TagsRemove != nil
	if hasTagsReplace && hasTagsIncremental {
		return patchExpenseInput{}, nil, nil, "validation_error", errors.New("tags cannot be combined with tags_add or tags_remove")
	}
	var (
		tagsPatch *tagPatch
		err       error
	)
	if hasTagsIncremental {
		tagsPatch, err = validateTagPatch(in.TagsAdd, in.TagsRemove)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
	}

	hasMetadataReplace := in.Metadata != nil
	hasMetadataIncremental := in.MetadataSet != nil || in.MetadataRemove != nil
	if hasMetadataReplace && hasMetadataIncremental {
		return patchExpenseInput{}, nil, nil, "validation_error", errors.New("metadata cannot be combined with metadata_set or metadata_remove")
	}
	var metaPatch *metadataPatch
	if hasMetadataIncremental {
		metaPatch, err = validateMetadataPatch(in.MetadataSet, in.MetadataRemove)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
	}

	var patchIn patchExpenseInput
	patchIn.GroupID = gctx.group.ID
	patchIn.ExpenseID = existing.ID
	patchIn.Body.Payee = in.Payee
	patchIn.Body.Description = in.Description
	patchIn.Body.ExpenseDate = in.Date
	patchIn.Body.Category = in.Category
	patchIn.Body.Tags = in.Tags
	if hasMetadataReplace {
		validatedMeta, err := validateMetadata(in.Metadata)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.Metadata = validatedMeta
	}
	patchIn.Body.FXRate = in.FXRate
	patchIn.Body.FXRateDate = in.FXRateDate

	// Determine currency for parsing amount/splits, matching prepareExpensePatchFX.
	amountCurr := gctx.groupCurrency
	if in.Currency != nil {
		c, err := ledger.ValidateSupportedCurrency(*in.Currency)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.Currency = &c
		amountCurr = c
	} else if (in.FXRate != nil && strings.TrimSpace(*in.FXRate) != "") || (in.FXRateDate != nil && strings.TrimSpace(*in.FXRateDate) != "" && !isRawJSONSet(in.Amount)) {
		if existing.OriginalCurrency.Valid && existing.OriginalCurrency.String != gctx.groupCurrency {
			amountCurr = existing.OriginalCurrency.String
		}
	}

	effectiveCurr := amountCurr
	if in.Currency == nil && existing.OriginalCurrency.Valid && strings.TrimSpace(existing.OriginalCurrency.String) != "" {
		effectiveCurr = strings.ToUpper(strings.TrimSpace(existing.OriginalCurrency.String))
	}

	effectiveSplitMode := existing.SplitMode
	if in.UseDefaultSplit {
		var cfgDTO DefaultSplitConfigDTO
		if raw := strings.TrimSpace(gctx.group.DefaultSplitConfigJson); raw != "" {
			if err := json.Unmarshal([]byte(raw), &cfgDTO); err != nil {
				return patchExpenseInput{}, nil, nil, "internal_error", errors.New("failed to parse group default split config")
			}
		}
		sm := strings.TrimSpace(gctx.group.DefaultSplitMode)
		if sm == "" {
			sm = string(ledger.SplitEqual)
		}
		cfg := ledger.DefaultSplitConfig{
			Mode:         ledger.SplitMode(sm),
			Participants: cfgDTO.Participants,
			Percents:     cfgDTO.Percents,
			Shares:       cfgDTO.Shares,
		}
		if err := ledger.ValidateDefaultSplitConfig(cfg, gctx.members.IDs); err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.SplitMode = &sm
		effectiveSplitMode = sm
		switch cfg.Mode {
		case ledger.SplitEqual:
			if len(cfg.Participants) == 0 {
				patchIn.Body.Participants = slices.Clone(gctx.members.IDs)
			} else {
				patchIn.Body.Participants = slices.Clone(cfg.Participants)
			}
		case ledger.SplitPercent:
			patchIn.Body.Percents = cfg.Percents
		case ledger.SplitShares:
			patchIn.Body.Shares = cfg.Shares
		default:
			return patchExpenseInput{}, nil, nil, "validation_error", fmt.Errorf("unsupported default split mode %q", cfg.Mode)
		}
	} else if in.SplitMode != nil {
		sm := strings.TrimSpace(*in.SplitMode)
		patchIn.Body.SplitMode = &sm
		if sm != "" {
			effectiveSplitMode = sm
		}
	}

	hasTax := isRawJSONSet(in.Tax)
	hasTip := isRawJSONSet(in.Tip)
	hasItems := len(in.Items) > 0
	// Reject foreign-currency itemized/tax/tip/items BEFORE any FX lookup.
	if effectiveCurr != gctx.groupCurrency {
		if effectiveSplitMode == string(ledger.SplitItemized) || hasItems || hasTax || hasTip {
			return patchExpenseInput{}, nil, nil, "validation_error", fmt.Errorf("foreign-currency itemized expenses, items, tax, and tip are not supported; enter them in %s", gctx.groupCurrency)
		}
	}

	if in.PaidBy != nil {
		m, err := resolveMCPGroupMember(gctx.members, *in.PaidBy, gctx.callerID)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.PaidByUserID = &m.ID
	}

	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, amountCurr, false)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.AmountMinor = &minor
	}

	// Preserve distinction between omitted items (nil) and explicit clear ([]).
	if in.Items != nil {
		if effectiveSplitMode == string(ledger.SplitPersonal) && len(in.Items) > 0 {
			if err := validateMCPPersonalItems(in.Items); err != nil {
				return patchExpenseInput{}, nil, nil, "validation_error", err
			}
		}
		var existingByID map[string]sqlc.ExpenseItem
		for _, it := range in.Items {
			if strings.TrimSpace(it.ID) != "" && (it.Category == nil || it.AllocationMode == nil) {
				existingByID = make(map[string]sqlc.ExpenseItem)
				if err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
					caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
					if err != nil {
						return err
					}
					row, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: existing.ID, GroupID: group.ID})
					if err != nil {
						return err
					}
					if guard != nil {
						spRows, err := q.ListExpenseSplits(ctx, row.ID)
						if err != nil {
							return err
						}
						if err := guard(ctx, q, caller, group, row, spRows); err != nil {
							return err
						}
					}
					rows, err := q.ListExpenseItems(ctx, row.ID)
					if err != nil {
						return err
					}
					for _, itemRow := range rows {
						existingByID[itemRow.ID] = itemRow
					}
					return nil
				}); err != nil {
					if errors.Is(err, errMCPOutsideWindow) {
						return patchExpenseInput{}, nil, nil, "outside_mcp_window", err
					}
					return patchExpenseInput{}, nil, nil, "internal_error", errors.New("failed to load existing line items")
				}
				break
			}
		}
		items, err := parseMCPItems(in.Items, gctx.members, gctx.groupCurrency, existingByID, gctx.callerID)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.Items = items
	}
	if hasTax {
		minor, _, err := parseMCPAmountRaw(in.Tax, gctx.groupCurrency, true)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", fmt.Errorf("tax: %w", err)
		}
		patchIn.Body.TaxMinor = &minor
	}
	if hasTip {
		minor, _, err := parseMCPAmountRaw(in.Tip, gctx.groupCurrency, true)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", fmt.Errorf("tip: %w", err)
		}
		patchIn.Body.TipMinor = &minor
	}

	if !in.UseDefaultSplit && (len(in.Splits) > 0 || (in.SplitMode != nil && ledger.SplitMode(strings.TrimSpace(*in.SplitMode)) == ledger.SplitEqual)) {
		parsedSplits, err := parseMCPSplits(effectiveSplitMode, in.Splits, gctx.members, amountCurr, gctx.callerID)
		if err != nil {
			return patchExpenseInput{}, nil, nil, "validation_error", err
		}
		patchIn.Body.Participants = parsedSplits.participants
		patchIn.Body.ExactMinor = parsedSplits.exactMinor
		patchIn.Body.Percents = parsedSplits.percents
		patchIn.Body.Shares = parsedSplits.shares
	}

	return patchIn, metaPatch, tagsPatch, "", nil
}

func (s *server) updateMCPExpenseItem(ctx context.Context, groupID string, in mcpUpdateExpenseItemInput, now time.Time) mcpUpdateExpenseOutcome {
	expenseID := strings.TrimSpace(in.ExpenseID)
	fail := func(code, msg string) mcpUpdateExpenseOutcome {
		return mcpUpdateExpenseOutcome{
			status:     "failed",
			expenseID:  expenseID,
			errCode:    code,
			errMessage: msg,
		}
	}
	outside := func(win mcpWindowMeta) mcpUpdateExpenseOutcome {
		return mcpUpdateExpenseOutcome{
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

	gctx, existing, outsideWin, err := s.checkMCPExpenseWindow(ctx, groupID, expenseID, now)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}
	if outsideWin != nil {
		return outside(*outsideWin)
	}

	var txOutsideWin *mcpWindowMeta
	patchIn, metaPatch, tagsPatch, errCode, err := s.prepareMCPUpdateExpensePatch(ctx, gctx, existing, in, s.mcpWindowGuard(now, &txOutsideWin))
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return outside(*txOutsideWin)
		}
		return fail(errCode, err.Error())
	}

	out, err := s.updateExpenseWithGuard(ctx, &patchIn, s.mcpWindowGuard(now, &txOutsideWin), metaPatch, tagsPatch)
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return outside(*txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	payload := s.buildMCPExpenseWriteResponse(out.Body, gctx.group.ID, "updated", gctx.members.Names)
	webURL, _ := payload["url"].(string)
	return mcpUpdateExpenseOutcome{
		status:    "updated",
		expenseID: out.Body.ID,
		expense:   payload,
		webURL:    webURL,
	}
}

func (s *server) mcpUpdateExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateExpensesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Updates) == 0 {
		return mcpErrorResult("validation_error", "updates must contain at least 1 item", nil)
	}
	if len(in.Updates) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("updates cannot exceed %d items", maxMCPBatchSize), nil)
	}

	seen := make(map[string]struct{}, len(in.Updates))
	for i, u := range in.Updates {
		if containsControlChar(u.ExpenseID) {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].expense_id must not contain control characters", i), nil)
		}
		id := strings.TrimSpace(u.ExpenseID)
		if id == "" {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].expense_id is required", i), nil)
		}
		if _, dup := seen[id]; dup {
			return mcpErrorResult("validation_error", fmt.Sprintf("duplicate expense_id %q in updates", id), nil)
		}
		seen[id] = struct{}{}
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Updates))
	var updated, outsideWindow, failed int

	for i, item := range in.Updates {
		outcome := s.updateMCPExpenseItem(ctx, gctx.group.ID, item, now)
		entry := map[string]any{
			"index":      i,
			"expense_id": outcome.expenseID,
			"status":     outcome.status,
		}
		switch outcome.status {
		case "updated":
			updated++
			entry["expense"] = outcome.expense
			if outcome.webURL != "" {
				entry["web_url"] = outcome.webURL
			}
		case "outside_mcp_window":
			outsideWindow++
			entry["error"] = "outside_mcp_window"
			entry["message"] = outcome.errMessage
			if outcome.webURL != "" {
				entry["web_url"] = outcome.webURL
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
			"total":              len(in.Updates),
			"updated":            updated,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "updated",
		succeeded:     updated,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(in.Updates),
	})
}
