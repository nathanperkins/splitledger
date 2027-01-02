package api

import (
	"context"
	"database/sql"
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
// 4. get_expense_detail
// ---------------------------------------------------------------------------

type mcpGetExpenseDetailInput struct {
	GroupID   string `json:"group_id" jsonschema:"Group identifier."`
	ExpenseID string `json:"expense_id" jsonschema:"Expense identifier."`
}

func (s *server) mcpGetExpenseDetail(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetExpenseDetailInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	expenseID := strings.TrimSpace(in.ExpenseID)
	if groupID == "" || expenseID == "" {
		return mcpErrorResult("validation_error", "group_id and expense_id are required", nil)
	}
	now := time.Now().UTC()

	var (
		outsideWin *mcpWindowMeta
		payload    map[string]any
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}
		spRows, err := q.ListExpenseSplits(ctx, exp.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(exp, spRows) {
			meta := win.Meta()
			outsideWin = &meta
			return nil
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
		if err != nil {
			return err
		}

		splits := make([]map[string]any, 0, len(detail.Splits))
		for _, sp := range detail.Splits {
			splits = append(splits, map[string]any{
				"user_id":        sp.UserID,
				"user_name":      sp.UserName,
				"owed_minor":     sp.OwedMinor,
				"owed_formatted": formatMCPMoney(sp.OwedMinor, detail.Currency),
				"share_value":    sp.ShareValue,
			})
		}

		items := make([]map[string]any, 0, len(detail.Items))
		for _, it := range detail.Items {
			entry := map[string]any{
				"id":                it.ID,
				"name":              it.Name,
				"amount_minor":      it.AmountMinor,
				"amount_formatted":  formatMCPMoney(it.AmountMinor, detail.Currency),
				"quantity":          it.Quantity,
				"assigned_to":       it.AssignedUserIDs,
				"assigned_to_names": mcpAssignedUserNames(it.AssignedUserIDs, members.Names),
				"allocation_mode":   it.AllocationMode,
			}
			if it.Category != "" {
				entry["category"] = it.Category
			}
			items = append(items, entry)
		}

		refunds := make([]map[string]any, 0, len(detail.Refunds))
		for _, rf := range detail.Refunds {
			rfEntry := map[string]any{
				"id":                  rf.ID,
				"description":         rf.Description,
				"refund_date":         rf.RefundDate,
				"amount_minor":        rf.AmountMinor,
				"currency":            rf.Currency,
				"amount_formatted":    formatMCPMoney(rf.AmountMinor, rf.Currency),
				"received_by_user_id": rf.ReceivedByUserID,
				"received_by_name":    rf.ReceivedByName,
				"status":              rf.Status,
				"mode":                rf.Mode,
				"user_net_minor":      rf.UserNetMinor,
				"user_net_formatted":  formatMCPSignedMoney(rf.UserNetMinor, rf.Currency),
				"has_receipt":         rf.ReceiptURI != "" || len(rf.ReceiptAttachments) > 0,
				"credited_by_user":    rf.CreditedByUser,
				"credits":             mcpRefundCreditsList(rf.CreditedByUser, rf.Currency, members),
			}
			if rf.Status == string(ledger.RefundPending) {
				if ageDays := computePendingRefundAgeDays(rf.RefundDate, now); ageDays != nil {
					rfEntry["age_days"] = *ageDays
				}
			}
			refunds = append(refunds, rfEntry)
		}

		payload = map[string]any{
			"id":                        detail.ID,
			"group_id":                  detail.GroupID,
			"payee":                     detail.Payee,
			"description":               detail.Description,
			"icon":                      detail.Icon,
			"category":                  detail.Category,
			"tags":                      detail.Tags,
			"metadata":                  nonNilMetadata(detail.Metadata),
			"expense_date":              detail.ExpenseDate,
			"amount_minor":              detail.AmountMinor,
			"currency":                  detail.Currency,
			"amount_formatted":          formatMCPMoney(detail.AmountMinor, detail.Currency),
			"tax_minor":                 detail.TaxMinor,
			"tax_formatted":             formatMCPMoney(detail.TaxMinor, detail.Currency),
			"tip_minor":                 detail.TipMinor,
			"tip_formatted":             formatMCPMoney(detail.TipMinor, detail.Currency),
			"paid_by_user_id":           detail.PaidByUserID,
			"paid_by_name":              detail.PaidByName,
			"split_mode":                detail.SplitMode,
			"user_net_minor":            detail.UserNetMinor,
			"user_net_formatted":        formatMCPSignedMoney(detail.UserNetMinor, detail.Currency),
			"caller_is_participant":     detail.CallerIsParticipant,
			"settlement_status":         detail.SettlementStatus,
			"settled_participant_names": detail.SettledParticipantNames,
			"open_participant_names":    detail.OpenParticipantNames,
			"deleted_at":                detail.DeletedAt,
			"has_receipt":               detail.ReceiptURI != "" || len(detail.ReceiptAttachments) > 0,
			"splits":                    splits,
			"items":                     items,
			"refunds":                   refunds,
			"comments":                  detail.Comments,
			"reactions":                 detail.Reactions,
			"adjustments":               detail.Adjustments,
			"open_adjustment":           detail.OpenAdjustment,
			"history":                   sanitizeMCPHistory(detail.History),
			"recurring_rule_id":         detail.RecurringRuleID,
			"created_at":                detail.CreatedAt,
			"updated_at":                detail.UpdatedAt,
			"mcp_window":                win.Meta(),
			"url":                       mcpExpenseURL(s.publicURL, group.ID, detail.ID),
		}
		if len(detail.CategoryBreakdown) > 0 {
			payload["category_breakdown"] = formatMCPCategoryBreakdown(detail.CategoryBreakdown, detail.Currency)
		}
		if detail.OriginalAmountMinor != nil && detail.OriginalCurrency != "" {
			payload["original_amount_minor"] = *detail.OriginalAmountMinor
			payload["original_currency"] = detail.OriginalCurrency
			payload["original_amount_formatted"] = formatMCPMoney(*detail.OriginalAmountMinor, detail.OriginalCurrency)
			payload["fx_rate"] = detail.FXRate
			payload["fx_rate_date"] = detail.FXRateDate
			payload["fx_source"] = detail.FXSource
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return mcpErrorResult("not_found", "expense not found", nil)
		}
		return mapMCPTxError(err, "mcp get_expense_detail failed", "failed to load expense detail")
	}
	if outsideWin != nil {
		return mcpOutsideWindowResult(s.publicURL, groupID, expenseID, *outsideWin)
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 7. check_duplicate_expenses
// ---------------------------------------------------------------------------

type mcpDuplicateCandidateInput struct {
	Kind             string          `json:"kind,omitempty"`
	Date             string          `json:"date"`
	Amount           json.RawMessage `json:"amount"`
	Currency         string          `json:"currency,omitempty"`
	Payee            string          `json:"payee,omitempty"`
	Description      string          `json:"description,omitempty"`
	OrderID          string          `json:"order_id,omitempty"`
	ExternalID       string          `json:"external_id,omitempty"`
	ExcludeExpenseID string          `json:"exclude_expense_id,omitempty"`
}

type mcpCheckDuplicatesInput struct {
	GroupID    string                       `json:"group_id"`
	Candidates []mcpDuplicateCandidateInput `json:"candidates"`
}

func (s *server) mcpCheckDuplicateExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpCheckDuplicatesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Candidates) == 0 {
		return mcpErrorResult("validation_error", "candidates must contain at least 1 item", nil)
	}
	if len(in.Candidates) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("candidates cannot exceed %d items", maxMCPBatchSize), nil)
	}

	now := time.Now().UTC()
	var payload map[string]any
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		if err := checkRateLimit(s.dupCheckLimiter, caller.ID, "too many duplicate checks"); err != nil {
			return err
		}
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		rctx, err := s.loadMCPReconcileContextTx(ctx, q, group, groupCurr, members, win, now)
		if err != nil {
			return err
		}

		results := make([]map[string]any, 0, len(in.Candidates))
		var withMatches, withoutMatches, failed int

		for i, cand := range in.Candidates {
			kindNorm := strings.ToLower(strings.TrimSpace(cand.Kind))
			if kindNorm != mcpDuplicateKindRefund {
				kindNorm = mcpDuplicateKindDebit
			}
			failCandidate := func(msg string) {
				failed++
				results = append(results, map[string]any{
					"index":       i,
					"kind":        kindNorm,
					"date":        strings.TrimSpace(cand.Date),
					"payee":       strings.TrimSpace(cand.Payee),
					"status":      "failed",
					"error":       "validation_error",
					"message":     msg,
					"has_matches": false,
					"matches":     []map[string]any{},
				})
			}

			kind, err := validateMCPDuplicateKind(cand.Kind)
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			kindNorm = kind
			orderID, err := validateMCPRefID(cand.OrderID, "order_id")
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			externalID, err := validateMCPRefID(cand.ExternalID, "external_id")
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			payee, desc, err := validatePayeeAndDescription(cand.Payee, cand.Description)
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			expDate, err := validateISODate(cand.Date)
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			curr := groupCurr
			if strings.TrimSpace(cand.Currency) != "" {
				c, err := ledger.ValidateSupportedCurrency(cand.Currency)
				if err != nil {
					failCandidate(err.Error())
					continue
				}
				curr = c
			}
			if kind == mcpDuplicateKindRefund && curr != groupCurr {
				failCandidate(fmt.Sprintf("refund checks require the group's primary currency (%s), got %s", groupCurr, curr))
				continue
			}
			amountMinor, _, err := parseMCPAmountRaw(cand.Amount, curr, false)
			if err != nil {
				failCandidate(err.Error())
				continue
			}

			excludeID := strings.TrimSpace(cand.ExcludeExpenseID)
			formattedAmt := formatMCPMoney(amountMinor, curr)
			entry := map[string]any{
				"index":                           i,
				"kind":                            kind,
				"date":                            expDate,
				"amount":                          formattedAmt,
				"amount_minor":                    amountMinor,
				"currency":                        curr,
				"amount_formatted":                formattedAmt,
				"payee":                           payee,
				"candidate_before_rolling_cutoff": expDate < win.rollingCutoffDate,
			}
			if desc != "" {
				entry["description"] = desc
			}

			var hasMatch bool
			if kind == mcpDuplicateKindRefund {
				existingRefundMatches, refundParentCandidates := rctx.evaluateRefund(
					payee, desc, expDate, curr, amountMinor, orderID, externalID, excludeID,
				)
				entry["matches"] = []map[string]any{}
				entry["existing_refund_matches"] = existingRefundMatches
				entry["refund_parent_candidates"] = refundParentCandidates
				hasMatch = len(existingRefundMatches) > 0 || len(refundParentCandidates) > 0
			} else {
				matches, fingerprint, recurringHints := rctx.evaluateDebit(
					payee, desc, expDate, curr, amountMinor, orderID, externalID, excludeID,
				)
				if fingerprint != "" {
					entry["fingerprint"] = fingerprint
				}
				entry["matches"] = matches
				if len(recurringHints) > 0 {
					entry["recurring_hints"] = recurringHints
				}
				hasMatch = len(matches) > 0
			}

			entry["has_matches"] = hasMatch
			if hasMatch {
				withMatches++
			} else {
				withoutMatches++
			}
			results = append(results, entry)
		}

		payload = map[string]any{
			"group_id":   group.ID,
			"mcp_window": win.Meta(),
			"results":    results,
			"summary": map[string]any{
				"total":           len(in.Candidates),
				"with_matches":    withMatches,
				"without_matches": withoutMatches,
				"failed":          failed,
			},
			"url": mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		return mapMCPTxError(err, "mcp check_duplicate_expenses failed", "failed to check duplicate expenses")
	}

	return mcpJSONResult(payload)
}

// findDuplicateMatchesMCPTx runs SplitLedger's duplicate detector and redacts
// any match outside the caller's Section 7.6 visibility window to { outside_mcp_window: true }.
// excludeID is applied only to visible in-window matches so callers cannot probe
// out-of-window expense existence via exclusion.
// Reused by add_expenses's built-in duplicate guard.
func (s *server) findDuplicateMatchesMCPTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	members groupMembersData,
	win *mcpVisibilityWindow,
	payee, desc, expDate string,
	amountMinor int64,
	excludeID string,
	currency string,
) ([]map[string]any, string, error) {
	parsedDate, err := time.Parse("2006-01-02", expDate)
	if err != nil {
		return nil, "", err
	}
	minDate := parsedDate.AddDate(0, 0, -ledger.DuplicateDateWindowDays).Format("2006-01-02")
	maxDate := parsedDate.AddDate(0, 0, ledger.DuplicateDateWindowDays).Format("2006-01-02")
	fingerprint := ledger.ExpenseFingerprint(expDate, amountMinor, expenseMatchKey(payee, desc))

	candidates, err := q.ListDuplicateCandidateExpenses(ctx, sqlc.ListDuplicateCandidateExpensesParams{
		GroupID:     groupID,
		Fingerprint: fingerprint,
		MinDate:     minDate,
		MaxDate:     maxDate,
	})
	if err != nil {
		return nil, "", err
	}
	candidateByID := make(map[string]sqlc.Expense, len(candidates))
	existing := make([]ledger.DuplicateExisting, 0, len(candidates))
	for _, ex := range candidates {
		candidateByID[ex.ID] = sqlc.Expense{
			ID:           ex.ID,
			GroupID:      groupID,
			Payee:        ex.Payee,
			Description:  ex.Description,
			ExpenseDate:  ex.ExpenseDate,
			AmountMinor:  ex.AmountMinor,
			PaidByUserID: ex.PaidByUserID,
		}
		existing = append(existing, ledger.DuplicateExisting{
			ExpenseID:         ex.ID,
			Payee:             ex.Payee,
			Description:       ex.Description,
			ExpenseDate:       ex.ExpenseDate,
			AmountMinor:       ex.AmountMinor,
			PaidByUserID:      ex.PaidByUserID,
			PaidByName:        members.Names[ex.PaidByUserID],
			ImportFingerprint: ex.ImportFingerprint.String,
		})
	}

	rawMatches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
		Payee:       payee,
		Description: desc,
		ExpenseDate: expDate,
		AmountMinor: amountMinor,
		Fingerprint: fingerprint,
	}, existing)
	if len(rawMatches) > maxDuplicateMatches {
		rawMatches = rawMatches[:maxDuplicateMatches]
	}

	out := make([]map[string]any, 0, len(rawMatches))
	for _, m := range rawMatches {
		exp := candidateByID[m.ExpenseID]
		spRows, err := q.ListExpenseSplits(ctx, exp.ID)
		if err != nil {
			return nil, "", err
		}
		if !win.IsExpenseVisible(exp, spRows) {
			out = append(out, map[string]any{
				"outside_mcp_window": true,
			})
			continue
		}
		if excludeID != "" && m.ExpenseID == excludeID {
			continue
		}
		fullExp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      exp.ID,
			GroupID: groupID,
		})
		if err != nil {
			return nil, "", err
		}
		out = append(out, map[string]any{
			"expense_id":       m.ExpenseID,
			"payee":            m.Payee,
			"description":      m.Description,
			"metadata":         parseMetadataJSON(fullExp.MetadataJson),
			"expense_date":     m.ExpenseDate,
			"amount_minor":     m.AmountMinor,
			"currency":         currency,
			"amount_formatted": formatMCPMoney(m.AmountMinor, currency),
			"paid_by_user_id":  m.PaidByUserID,
			"paid_by_name":     m.PaidByName,
			"reason":           m.Reason,
			"reason_label":     formatDuplicateReasonLabel(m.Reason, m.DayDiff),
			"day_diff":         m.DayDiff,
			"overlap_score":    m.OverlapScore,
			"url":              mcpExpenseURL(s.publicURL, groupID, m.ExpenseID),
		})
	}
	return out, fingerprint, nil
}
