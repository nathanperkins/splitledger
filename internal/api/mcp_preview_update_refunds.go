package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func mcpUpdateRefundItemProperties() map[string]any {
	return map[string]any{
		"refund_id":   map[string]any{"type": "string", "description": "Refund identifier."},
		"status":      map[string]any{"type": "string", "enum": []string{"pending", "confirmed"}, "description": "Optional updated refund status."},
		"description": map[string]any{"type": "string", "description": "Optional updated refund description (max 200 characters)."},
		"date":        map[string]any{"type": "string", "description": "Optional updated ISO refund date (YYYY-MM-DD)."},
		"note":        map[string]any{"type": "string", "description": "Optional updated refund note (max 500 characters)."},
		"amount":      map[string]any{"type": []string{"string", "number"}, "description": "Optional updated decimal refund amount (e.g. \"15.00\" for USD, \"1500\" for JPY; supported for unsnapshotted proportional or custom refunds). Never pre-multiply into cents."},
		"custom_credits": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"member": map[string]any{"type": "string", "description": "Group member user_id, email, or unique display name."},
					"amount": map[string]any{"type": []string{"string", "number"}, "description": "Decimal credit amount for this member."},
				},
				"required":             []string{"member", "amount"},
				"additionalProperties": false,
			},
			"description": "Explicit per-member credit amounts when updating amount on a custom-mode refund.",
		},
	}
}

func validatePreviewUpdateRefundIDs(items []mcpUpdateRefundItemInput) error {
	seen := make(map[string]struct{}, len(items))
	for i, u := range items {
		if containsControlChar(u.RefundID) {
			return fmt.Errorf("update_refunds[%d].refund_id must not contain control characters", i)
		}
		id := strings.TrimSpace(u.RefundID)
		if id == "" {
			return fmt.Errorf("update_refunds[%d].refund_id is required", i)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("duplicate refund_id %q in update_refunds", id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

type parsedMCPUpdateRefundPatch struct {
	descPtr           *string
	notePtr           *string
	datePtr           *string
	statusPtr         *string
	hasAmount         bool
	hasCustomCredits  bool
	parsedAmountMinor int64
	customCredits     map[string]int64
}

func parseMCPUpdateRefundPatch(
	in mcpUpdateRefundItemInput,
	members groupMembersData,
	callerID, groupCurr string,
) (parsedMCPUpdateRefundPatch, error) {
	var p parsedMCPUpdateRefundPatch
	if in.Description != nil {
		d, err := validateMCPTextField("description", *in.Description, maxMCPRefundDescRunes, false)
		if err != nil {
			return p, err
		}
		if d == "" {
			return p, errors.New("description must not be empty")
		}
		p.descPtr = &d
	}
	if in.Note != nil {
		n, err := validateMCPTextField("note", *in.Note, maxMCPNoteRunes, true)
		if err != nil {
			return p, err
		}
		p.notePtr = &n
	}
	if in.Date != nil {
		d, err := validateISODate(*in.Date)
		if err != nil {
			return p, err
		}
		p.datePtr = &d
	}
	if in.Status != nil {
		st := strings.TrimSpace(*in.Status)
		if !ledger.RefundStatus(st).Valid() {
			return p, errors.New("invalid refund status: must be pending or confirmed")
		}
		p.statusPtr = &st
	}

	p.hasAmount = isRawJSONSet(in.Amount)
	p.hasCustomCredits = len(in.CustomCredits) > 0
	if p.hasAmount {
		minor, _, err := parseMCPAmountRaw(in.Amount, groupCurr, false)
		if err != nil {
			return p, err
		}
		p.parsedAmountMinor = minor
	}
	if p.hasCustomCredits {
		if len(in.CustomCredits) > maxMCPSplitEntries {
			return p, fmt.Errorf("at most %d custom_credits entries are allowed", maxMCPSplitEntries)
		}
		p.customCredits = make(map[string]int64, len(in.CustomCredits))
		for i, cc := range in.CustomCredits {
			m, err := resolveMCPGroupMember(members, cc.Member, callerID)
			if err != nil {
				return p, fmt.Errorf("custom_credits[%d].member: %s", i, err.Error())
			}
			if _, dup := p.customCredits[m.ID]; dup {
				return p, fmt.Errorf("duplicate member %q in custom_credits", m.Name)
			}
			minor, _, err := parseMCPAmountRaw(cc.Amount, groupCurr, true)
			if err != nil {
				return p, fmt.Errorf("custom_credits[%d].amount: %s", i, err.Error())
			}
			p.customCredits[m.ID] = minor
		}
	}
	return p, nil
}

func buildRefundPreviewDiff(
	existing sqlc.Refund,
	newStatus, newDesc, newDate, newNote string,
	newAmountMinor int64,
	beforeCredits, newCredits map[string]int64,
	currency string,
	members groupMembersData,
) map[string]any {
	diff := make(map[string]any)
	setField := func(name string, before, after any) {
		diff[name] = map[string]any{"before": before, "after": after}
	}
	if newStatus != existing.Status {
		setField("status", existing.Status, newStatus)
	}
	if newDesc != existing.Description {
		setField("description", existing.Description, newDesc)
	}
	if newDate != existing.RefundDate {
		setField("date", existing.RefundDate, newDate)
	}
	if newNote != existing.Note {
		setField("note", existing.Note, newNote)
	}
	if newAmountMinor != existing.AmountMinor {
		setField("amount_minor", existing.AmountMinor, newAmountMinor)
		setField("amount_formatted", formatMCPMoney(existing.AmountMinor, currency), formatMCPMoney(newAmountMinor, currency))
	}
	if !maps.Equal(beforeCredits, newCredits) {
		setField("credits", mcpRefundCreditsList(beforeCredits, currency, members), mcpRefundCreditsList(newCredits, currency, members))
	}
	return diff
}

func (s *server) previewMCPUpdateRefundItem(
	ctx context.Context,
	gctx mcpGroupCtx,
	index int,
	in mcpUpdateRefundItemInput,
	now time.Time,
) map[string]any {
	refundID := strings.TrimSpace(in.RefundID)
	if containsControlChar(in.RefundID) {
		return previewInvalidEntry(index, map[string]any{"refund_id": refundID}, "validation_error", "refund_id must not contain control characters")
	}
	if refundID == "" {
		return previewInvalidEntry(index, nil, "validation_error", "refund_id is required")
	}

	var (
		txOutsideWin *mcpWindowMeta
		parentID     string
		status       string
		diff         map[string]any
		computed     map[string]any
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
		if err != nil {
			return err
		}
		existing, err := q.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{
			ID:      refundID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("refund not found")
			}
			return err
		}
		parent, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      existing.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}
		splitRows, err := q.ListExpenseSplits(ctx, parent.ID)
		if err != nil {
			return err
		}
		// Enforce Section 7.6 window guard before any field validation, conflict checks, or diffing.
		guard := s.mcpRefundWindowGuard(now, &txOutsideWin)
		if err := guard(ctx, q, caller, group, existing, parent, splitRows); err != nil {
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		groupCurr := firstNonEmpty(strings.TrimSpace(group.Currency), ledger.DefaultCurrency)
		patch, err := parseMCPUpdateRefundPatch(in, members, caller.ID, groupCurr)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted refund")
		}
		snapCount, err := q.CountRefundSnapshots(ctx, existing.ID)
		if err != nil {
			return err
		}
		if (patch.hasAmount || patch.hasCustomCredits) && snapCount > 0 {
			return huma.Error409Conflict("cannot change amount of a settled refund")
		}
		if patch.statusPtr != nil && *patch.statusPtr != existing.Status && snapCount > 0 {
			return huma.Error409Conflict("cannot change status of a settled refund")
		}

		mode := ledger.RefundMode(existing.Mode)
		if patch.hasAmount || patch.hasCustomCredits {
			if mode != ledger.RefundProportional && mode != ledger.RefundCustom {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("amount cannot be edited directly on %q mode refunds; delete and re-add the refund instead", existing.Mode))
			}
			if mode == ledger.RefundCustom && !patch.hasCustomCredits {
				return huma.Error422UnprocessableEntity("custom_credits is required when updating amount on a custom-mode refund")
			}
			if mode == ledger.RefundProportional && patch.hasCustomCredits {
				return huma.Error422UnprocessableEntity("custom_credits is only supported for custom-mode refunds")
			}
		}

		newStatus := existing.Status
		if patch.statusPtr != nil {
			if existing.Status == string(ledger.RefundPending) && *patch.statusPtr == string(ledger.RefundConfirmed) && parent.DeletedAt.Valid {
				return huma.Error409Conflict("cannot confirm a refund on a deleted expense")
			}
			newStatus = *patch.statusPtr
		}
		newDesc := existing.Description
		if patch.descPtr != nil {
			newDesc = *patch.descPtr
		}
		newDate := existing.RefundDate
		if patch.datePtr != nil {
			newDate = *patch.datePtr
		}
		newNote := existing.Note
		if patch.notePtr != nil {
			newNote = *patch.notePtr
		}

		expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: parent.ID,
		})
		if err != nil {
			return err
		}
		remainingBefore := computeRemainingRefundableMinor(parent.AmountMinor, expRefunds, existing.ID)
		beforeCredits := parseSplitsJSON(existing.SplitsJson)
		newAmountMinor := existing.AmountMinor
		newCredits := beforeCredits

		if patch.hasAmount || patch.hasCustomCredits {
			parentOwed := make(map[string]int64, len(splitRows))
			for _, sp := range splitRows {
				parentOwed[sp.UserID] = sp.OwedMinor
			}
			reqAmt := existing.AmountMinor
			if patch.hasAmount {
				reqAmt = patch.parsedAmountMinor
			} else if patch.hasCustomCredits {
				total := new(big.Int)
				for _, v := range patch.customCredits {
					total.Add(total, big.NewInt(v))
				}
				if !total.IsInt64() || total.Int64() > ledger.MaxLedgerAmountMinor {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("custom_credits total exceeds maximum ledger amount %d", ledger.MaxLedgerAmountMinor))
				}
				reqAmt = total.Int64()
			}
			splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
				Mode:               mode,
				ParentSplitMode:    ledger.SplitMode(parent.SplitMode),
				ParentAmountMinor:  parent.AmountMinor,
				ParentOwedByUser:   parentOwed,
				AmountMinor:        reqAmt,
				MaxRefundableMinor: &remainingBefore,
				CustomCredits:      patch.customCredits,
				AllowedMembers:     members.Set,
			})
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newAmountMinor = splitRes.AmountMinor
			newCredits = splitRes.CreditedByUser
		}

		remainingAfter := max(int64(0), remainingBefore-newAmountMinor)
		curr := firstNonEmpty(strings.TrimSpace(existing.Currency), groupCurr)
		diff = buildRefundPreviewDiff(existing, newStatus, newDesc, newDate, newNote, newAmountMinor, beforeCredits, newCredits, curr, members)
		status = "valid"
		if len(diff) == 0 {
			status = "no_op"
		}
		parentID = parent.ID

		userNet := ledger.RefundUserNet(ledger.Refund{
			ExpenseID:        parent.ID,
			AmountMinor:      newAmountMinor,
			Currency:         curr,
			ReceivedByUserID: existing.ReceivedByUserID,
			Mode:             mode,
			Status:           ledger.RefundStatus(newStatus),
			CreditedByUser:   newCredits,
		}, caller.ID)
		computed = map[string]any{
			"refund_status":                         newStatus,
			"refund_date":                           newDate,
			"description":                           newDesc,
			"note":                                  newNote,
			"amount_minor":                          newAmountMinor,
			"currency":                              curr,
			"amount_formatted":                      formatMCPMoney(newAmountMinor, curr),
			"mode":                                  existing.Mode,
			"received_by_user_id":                   existing.ReceivedByUserID,
			"received_by_name":                      members.Names[existing.ReceivedByUserID],
			"user_net_minor":                        userNet,
			"user_net_formatted":                    formatMCPSignedMoney(userNet, curr),
			"credits":                               mcpRefundCreditsList(newCredits, curr, members),
			"remaining_refundable_before_minor":     remainingBefore,
			"remaining_refundable_before_formatted": formatMCPMoney(remainingBefore, curr),
			"remaining_refundable_after_minor":      remainingAfter,
			"remaining_refundable_after_formatted":  formatMCPMoney(remainingAfter, curr),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return map[string]any{
				"index":      index,
				"refund_id":  refundID,
				"status":     "outside_mcp_window",
				"error":      "outside_mcp_window",
				"message":    mcpOutsideWindowMessage(*txOutsideWin),
				"mcp_window": *txOutsideWin,
				"url":        mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
			}
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return previewInvalidEntry(index, map[string]any{"refund_id": refundID}, code, msg)
	}

	return map[string]any{
		"index":      index,
		"refund_id":  refundID,
		"expense_id": parentID,
		"status":     status,
		"diff":       diff,
		"computed":   computed,
		"url":        mcpExpenseURL(s.publicURL, gctx.group.ID, parentID),
	}
}
