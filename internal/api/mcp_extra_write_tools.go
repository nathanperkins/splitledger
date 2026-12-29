package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

const maxMCPCommentRunes = 2000

func (s *server) registerMCPExtraWriteTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_refunds",
		Title:       "Update Refunds",
		Description: "Updates 1 to 25 existing SplitLedger refunds in a single group within the caller's MCP visibility window (checked against each refund's parent expense). Rejects duplicate refund_id entries in the same call. Supports updating status (pending/confirmed), description, date, note, and decimal amount (for unsnapshotted proportional or custom refunds with custom_credits).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"updates": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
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
						},
						"required":             []string{"refund_id"},
						"additionalProperties": false,
					},
					"description": "Refund updates to apply (1 to 25 unique refund_id values).",
				},
			},
			"required":             []string{"group_id", "updates"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Update Refunds"),
	}, s.mcpUpdateRefunds)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_refunds",
		Title:       "Delete Refunds",
		Description: "Soft-deletes 1 to 25 unsnapshotted SplitLedger refunds within the caller's MCP visibility window (checked against each refund's parent expense). Duplicate IDs are deduplicated in order. Returns per-item status including outside_mcp_window with a SplitLedger url for any out-of-window refund.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"refund_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"minItems":    1,
					"maxItems":    maxMCPBatchSize,
					"description": "Refund identifiers to soft-delete (1 to 25; duplicate IDs are deduplicated in order).",
				},
			},
			"required":             []string{"group_id", "refund_ids"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Delete Refunds"),
	}, s.mcpDeleteRefunds)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_settlement",
		Title:       "Delete Settlement",
		Description: "Undoes a recent or open-cycle SplitLedger settlement (and any latest settlement checkpoints it stamped), restoring member balances cleanly. Rejects older historical checkpoints outside the caller's MCP visibility window with outside_mcp_window.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":      map[string]any{"type": "string", "description": "Group identifier."},
				"settlement_id": map[string]any{"type": "string", "description": "Settlement identifier (from record_settlement or get_group_summary) or user checkpoint identifier to undo."},
			},
			"required":             []string{"group_id", "settlement_id"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Delete Settlement"),
	}, s.mcpDeleteSettlement)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "skip_recurring_bill",
		Title:       "Skip Recurring Bill",
		Description: "Skips the current occurrence of an active SplitLedger recurring bill rule and advances next_run_date to the following cycle. Pass optional expected_run_date (YYYY-MM-DD) as an idempotency guard matching the rule's current next_run_date.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":          map[string]any{"type": "string", "description": "Group identifier."},
				"rule_id":           map[string]any{"type": "string", "description": "Recurring bill rule identifier."},
				"expected_run_date": map[string]any{"type": "string", "description": "Optional YYYY-MM-DD idempotency guard matching the rule's current next_run_date."},
			},
			"required":             []string{"group_id", "rule_id"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Skip Recurring Bill"),
	}, s.mcpSkipRecurringBill)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "add_comments",
		Title:       "Add Comments",
		Description: "Adds 1 to 25 comments onto active SplitLedger expenses in a single group within the caller's MCP visibility window. Each comment runs independently in its own atomic transaction.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"comments": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"expense_id": map[string]any{"type": "string", "description": "Target expense identifier."},
							"body":       map[string]any{"type": "string", "description": "Comment text (non-empty, max 2000 characters)."},
						},
						"required":             []string{"expense_id", "body"},
						"additionalProperties": false,
					},
					"description": "Comments to add (1 to 25).",
				},
			},
			"required":             []string{"group_id", "comments"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Add Comments"),
	}, s.mcpAddComments)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "merge_tags",
		Title:       "Merge Tags",
		Description: "Renames a single tag or merges multiple source tags into target_tag group-wide across all active (non-deleted) expenses and, by default, active recurring bill rules. Does not modify amounts, splits, dates, checkpoints, settlements, categories, metadata, or recurring links. Returns aggregate counts only (zero expense IDs, payees, descriptions, or dates).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"source_tags": map[string]any{
					"type":        "array",
					"minItems":    1,
					"maxItems":    maxMCPBatchSize,
					"items":       map[string]any{"type": "string"},
					"description": "1 to 25 source tags to rename or merge into target_tag (1 tag = rename, N tags = merge).",
				},
				"target_tag": map[string]any{
					"type":        "string",
					"description": "Destination tag to replace source_tags with.",
				},
				"include_recurring": map[string]any{
					"type":        "boolean",
					"default":     true,
					"description": "Whether to also update active recurring bill rules (default true).",
				},
			},
			"required":             []string{"group_id", "source_tags", "target_tag"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteIdempotentDestructiveAnnotations("Merge Tags"),
	}, s.mcpMergeTags)
}

func (s *server) mcpRefundWindowGuard(now time.Time, outsideWin **mcpWindowMeta) refundWindowGuard {
	return func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, existing sqlc.Refund, parent sqlc.Expense, spRows []sqlc.ExpenseSplit) error {
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(parent, spRows) || !win.IsRefundVisible(existing, nil) {
			meta := win.Meta()
			*outsideWin = &meta
			return errMCPOutsideWindow
		}
		return nil
	}
}

// ---------------------------------------------------------------------------
// 9. update_refunds (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpUpdateRefundItemInput struct {
	RefundID      string                       `json:"refund_id"`
	Status        *string                      `json:"status,omitempty"`
	Description   *string                      `json:"description,omitempty"`
	Date          *string                      `json:"date,omitempty"`
	Note          *string                      `json:"note,omitempty"`
	Amount        json.RawMessage              `json:"amount,omitempty"`
	CustomCredits []mcpRefundCustomCreditEntry `json:"custom_credits,omitempty"`
}

type mcpUpdateRefundsInput struct {
	GroupID string                     `json:"group_id"`
	Updates []mcpUpdateRefundItemInput `json:"updates"`
}

type mcpUpdateRefundOutcome struct {
	status     string // "updated", "outside_mcp_window", "failed"
	refundID   string
	expenseID  string
	refund     map[string]any
	outsideWin *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

func (s *server) updateMCPRefundItem(ctx context.Context, gctx mcpGroupCtx, in mcpUpdateRefundItemInput, now time.Time) mcpUpdateRefundOutcome {
	refundID := strings.TrimSpace(in.RefundID)
	fail := func(code, msg string) mcpUpdateRefundOutcome {
		return mcpUpdateRefundOutcome{
			status:     "failed",
			refundID:   refundID,
			errCode:    code,
			errMessage: msg,
		}
	}
	outside := func(win mcpWindowMeta) mcpUpdateRefundOutcome {
		return mcpUpdateRefundOutcome{
			status:     "outside_mcp_window",
			refundID:   refundID,
			outsideWin: &win,
			errCode:    "outside_mcp_window",
			errMessage: mcpOutsideWindowMessage(win),
			webURL:     mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
		}
	}

	if containsControlChar(in.RefundID) {
		return fail("validation_error", "refund_id must not contain control characters")
	}
	if refundID == "" {
		return fail("validation_error", "refund_id is required")
	}

	var descPtr *string
	if in.Description != nil {
		d, err := validateMCPTextField("description", *in.Description, maxMCPRefundDescRunes, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		if d == "" {
			return fail("validation_error", "description must not be empty")
		}
		descPtr = &d
	}
	var notePtr *string
	if in.Note != nil {
		n, err := validateMCPTextField("note", *in.Note, maxMCPNoteRunes, true)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		notePtr = &n
	}
	var datePtr *string
	if in.Date != nil {
		d, err := validateISODate(*in.Date)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		datePtr = &d
	}
	var statusPtr *string
	if in.Status != nil {
		st := strings.TrimSpace(*in.Status)
		if !ledger.RefundStatus(st).Valid() {
			return fail("validation_error", "invalid refund status: must be pending or confirmed")
		}
		statusPtr = &st
	}

	hasAmount := isRawJSONSet(in.Amount)
	hasCustomCredits := len(in.CustomCredits) > 0

	// Fast path: metadata/status-only update delegates directly to refunds.go.
	if !hasAmount && !hasCustomCredits {
		var patchIn patchRefundInput
		patchIn.GroupID = gctx.group.ID
		patchIn.RefundID = refundID
		patchIn.Body.Status = statusPtr
		patchIn.Body.Description = descPtr
		patchIn.Body.RefundDate = datePtr
		patchIn.Body.Note = notePtr

		var txOutsideWin *mcpWindowMeta
		out, err := s.updateRefundWithGuard(ctx, &patchIn, s.mcpRefundWindowGuard(now, &txOutsideWin))
		if err != nil {
			if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
				return outside(*txOutsideWin)
			}
			code, msg := mcpHumaErrorCodeAndMessage(err)
			return fail(code, msg)
		}
		payload := s.buildMCPRefundWriteResponse(out.Body, gctx.group.ID, gctx.members, "updated")
		webURL, _ := payload["url"].(string)
		return mcpUpdateRefundOutcome{
			status:    "updated",
			refundID:  out.Body.ID,
			expenseID: out.Body.ExpenseID,
			refund:    payload,
			webURL:    webURL,
		}
	}

	// Amount/credits update path: parse decimal values strictly, then update atomically with window guard.
	var (
		parsedAmountMinor int64
		customCredits     map[string]int64
	)
	if hasAmount {
		minor, _, err := parseMCPAmountRaw(in.Amount, gctx.groupCurrency, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		parsedAmountMinor = minor
	}
	if hasCustomCredits {
		if len(in.CustomCredits) > maxMCPSplitEntries {
			return fail("validation_error", fmt.Sprintf("at most %d custom_credits entries are allowed", maxMCPSplitEntries))
		}
		customCredits = make(map[string]int64, len(in.CustomCredits))
		for i, cc := range in.CustomCredits {
			m, err := resolveMCPGroupMember(gctx.members, cc.Member, gctx.callerID)
			if err != nil {
				return fail("validation_error", fmt.Sprintf("custom_credits[%d].member: %s", i, err.Error()))
			}
			if _, dup := customCredits[m.ID]; dup {
				return fail("validation_error", fmt.Sprintf("duplicate member %q in custom_credits", m.Name))
			}
			minor, _, err := parseMCPAmountRaw(cc.Amount, gctx.groupCurrency, true)
			if err != nil {
				return fail("validation_error", fmt.Sprintf("custom_credits[%d].amount: %s", i, err.Error()))
			}
			customCredits[m.ID] = minor
		}
	}

	var (
		dto          RefundDTO
		txOutsideWin *mcpWindowMeta
		actorID      string
		groupName    string
		pushBody     string
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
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
		guard := s.mcpRefundWindowGuard(now, &txOutsideWin)
		if err := guard(ctx, q, caller, group, existing, parent, splitRows); err != nil {
			return err
		}
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted refund")
		}
		snapCount, err := q.CountRefundSnapshots(ctx, existing.ID)
		if err != nil {
			return err
		}
		if snapCount > 0 {
			return huma.Error409Conflict("cannot change amount of a settled refund")
		}

		mode := ledger.RefundMode(existing.Mode)
		if mode != ledger.RefundProportional && mode != ledger.RefundCustom {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("amount cannot be edited directly on %q mode refunds; delete and re-add the refund instead", existing.Mode))
		}
		if mode == ledger.RefundCustom && !hasCustomCredits {
			return huma.Error422UnprocessableEntity("custom_credits is required when updating amount on a custom-mode refund")
		}
		if mode == ledger.RefundProportional && hasCustomCredits {
			return huma.Error422UnprocessableEntity("custom_credits is only supported for custom-mode refunds")
		}

		status := existing.Status
		if statusPtr != nil {
			if existing.Status == string(ledger.RefundPending) && *statusPtr == string(ledger.RefundConfirmed) && parent.DeletedAt.Valid {
				return huma.Error409Conflict("cannot confirm a refund on a deleted expense")
			}
			status = *statusPtr
		}
		desc := existing.Description
		if descPtr != nil {
			desc = *descPtr
		}
		refundDate := existing.RefundDate
		if datePtr != nil {
			refundDate = *datePtr
		}
		note := existing.Note
		if notePtr != nil {
			note = *notePtr
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		parentOwed := make(map[string]int64, len(splitRows))
		for _, sp := range splitRows {
			parentOwed[sp.UserID] = sp.OwedMinor
		}
		expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
			GroupID:   group.ID,
			ExpenseID: parent.ID,
		})
		if err != nil {
			return err
		}
		remainingMinor := computeRemainingRefundableMinor(parent.AmountMinor, expRefunds, existing.ID)

		reqAmt := existing.AmountMinor
		if hasAmount {
			reqAmt = parsedAmountMinor
		} else if hasCustomCredits {
			total := new(big.Int)
			for _, v := range customCredits {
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
			MaxRefundableMinor: &remainingMinor,
			CustomCredits:      customCredits,
			AllowedMembers:     members.Set,
		})
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		nowTS := db.NowRFC3339()
		splitsJSON := marshalJSONString(splitRes.CreditedByUser, "{}")
		res, err := conn.ExecContext(ctx, `
UPDATE refunds
SET status = ?,
    description = ?,
    refund_date = ?,
    note = ?,
    amount_minor = ?,
    splits_json = ?,
    updated_at = ?
WHERE id = ? AND group_id = ? AND deleted_at IS NULL`,
			status, desc, refundDate, note, splitRes.AmountMinor, splitsJSON, nowTS, existing.ID, group.ID)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return huma.Error409Conflict("cannot edit a deleted refund")
		}

		updated, err := q.GetRefundInGroup(ctx, sqlc.GetRefundInGroupParams{
			ID:      existing.ID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}

		itemRows, err := q.ListExpenseItems(ctx, parent.ID)
		if err != nil {
			return err
		}
		itemNames := make(map[string]string, len(itemRows))
		for _, it := range itemRows {
			itemNames[it.ID] = it.Name
		}

		parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
		action := "refund_updated"
		summary := fmt.Sprintf("%s updated refund %s (%s)", caller.Name, updated.Description, ledger.FormatMinorCurrency(updated.AmountMinor, updated.Currency))
		if existing.Status == string(ledger.RefundPending) && updated.Status == string(ledger.RefundConfirmed) {
			action = "refund_confirmed"
			summary = fmt.Sprintf("%s confirmed %s refund", caller.Name, ledger.FormatMinorCurrency(updated.AmountMinor, updated.Currency))
			if parentTitle != "" {
				summary += " on " + parentTitle
			}
			pushBody = summary
		}
		beforeState := buildRefundAuditState(existing, parseSplitsJSON(existing.SplitsJson))
		afterState := buildRefundAuditState(updated, splitRes.CreditedByUser)
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      action,
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   nowTS,
		}); err != nil {
			return err
		}

		latestCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
		if err != nil {
			return err
		}
		dto = refundToDTO(updated, parentTitle, itemNames, members.Names, caller.ID, latestCP, false)
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return outside(*txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	s.notifyGroupChanged(gctx.group.ID)
	if pushBody != "" {
		s.notifyGroup(ctx, gctx.group.ID, actorID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   expenseURL(gctx.group.ID, dto.ExpenseID),
			Tag:   "refund-" + dto.ID,
		})
	}

	payload := s.buildMCPRefundWriteResponse(dto, gctx.group.ID, gctx.members, "updated")
	webURL, _ := payload["url"].(string)
	return mcpUpdateRefundOutcome{
		status:    "updated",
		refundID:  dto.ID,
		expenseID: dto.ExpenseID,
		refund:    payload,
		webURL:    webURL,
	}
}

func (s *server) mcpUpdateRefunds(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateRefundsInput) (*mcp.CallToolResult, any, error) {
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
		if containsControlChar(u.RefundID) {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].refund_id must not contain control characters", i), nil)
		}
		id := strings.TrimSpace(u.RefundID)
		if id == "" {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].refund_id is required", i), nil)
		}
		if _, dup := seen[id]; dup {
			return mcpErrorResult("validation_error", fmt.Sprintf("duplicate refund_id %q in updates", id), nil)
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
		outcome := s.updateMCPRefundItem(ctx, gctx, item, now)
		entry := map[string]any{
			"index":     i,
			"refund_id": outcome.refundID,
			"status":    outcome.status,
		}
		switch outcome.status {
		case "updated":
			updated++
			entry["expense_id"] = outcome.expenseID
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

// ---------------------------------------------------------------------------
// 10. delete_refunds (soft delete only, array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpRefundIDsInput struct {
	GroupID   string   `json:"group_id"`
	RefundIDs []string `json:"refund_ids"`
}

func normalizeMCPBatchRefundIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("refund_ids must contain at least 1 refund ID")
	}
	if len(raw) > maxMCPBatchSize {
		return nil, fmt.Errorf("refund_ids cannot exceed %d items", maxMCPBatchSize)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if containsControlChar(item) {
			return nil, errors.New("refund_ids must not contain control characters")
		}
		id := strings.TrimSpace(item)
		if id == "" {
			return nil, errors.New("refund_ids must not contain blank IDs")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func (s *server) mcpDeleteRefunds(ctx context.Context, _ *mcp.CallToolRequest, in mcpRefundIDsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	refundIDs, err := normalizeMCPBatchRefundIDs(in.RefundIDs)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(refundIDs))
	var deleted, outsideWindow, failed int

	for i, refundID := range refundIDs {
		var txOutsideWin *mcpWindowMeta
		out, err := s.deleteRefundWithGuard(ctx, &refundPathInput{
			GroupID:  gctx.group.ID,
			RefundID: refundID,
		}, s.mcpRefundWindowGuard(now, &txOutsideWin))
		if err != nil {
			if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
				outsideWindow++
				link := mcpGroupLedgerURL(s.publicURL, gctx.group.ID)
				entry := map[string]any{
					"index":      i,
					"refund_id":  refundID,
					"status":     "outside_mcp_window",
					"error":      "outside_mcp_window",
					"message":    mcpOutsideWindowMessage(*txOutsideWin),
					"mcp_window": *txOutsideWin,
				}
				if link != "" {
					entry["url"] = link
				}
				results = append(results, entry)
				continue
			}
			failed++
			code, msg := mcpHumaErrorCodeAndMessage(err)
			results = append(results, map[string]any{
				"index":     i,
				"refund_id": refundID,
				"status":    "failed",
				"error":     code,
				"message":   msg,
			})
			continue
		}
		deleted++
		payload := s.buildMCPRefundWriteResponse(out.Body, gctx.group.ID, gctx.members, "deleted")
		entry := map[string]any{
			"index":      i,
			"refund_id":  refundID,
			"expense_id": out.Body.ExpenseID,
			"status":     "deleted",
			"refund":     payload,
		}
		if webURL, ok := payload["url"].(string); ok && webURL != "" {
			entry["url"] = webURL
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":              len(refundIDs),
			"deleted":            deleted,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "deleted",
		succeeded:     deleted,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(refundIDs),
	})
}

// ---------------------------------------------------------------------------
// 11. delete_settlement
// ---------------------------------------------------------------------------

type mcpDeleteSettlementInput struct {
	GroupID      string `json:"group_id"`
	SettlementID string `json:"settlement_id"`
}

func (s *server) mcpDeleteSettlement(ctx context.Context, _ *mcp.CallToolRequest, in mcpDeleteSettlementInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	targetID := strings.TrimSpace(in.SettlementID)
	if groupID == "" || targetID == "" {
		return mcpErrorResult("validation_error", "group_id and settlement_id are required", nil)
	}
	if containsControlChar(in.SettlementID) {
		return mcpErrorResult("validation_error", "settlement_id must not contain control characters", nil)
	}

	now := time.Now().UTC()
	var (
		outsideWin *mcpWindowMeta
		payload    map[string]any
		actorID    string
		groupName  string
		resolvedID string
		pushBody   string
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}

		// Resolve targetID as either a settlement ID or a user_checkpoint ID in this group.
		stRows, err := q.ListGroupSettlements(ctx, group.ID)
		if err != nil {
			return err
		}
		var targetSt sqlc.Settlement
		found := false
		for _, st := range stRows {
			if st.ID == targetID {
				targetSt = st
				found = true
				break
			}
		}
		if !found {
			if cp, cpErr := q.GetUserCheckpointInGroup(ctx, sqlc.GetUserCheckpointInGroupParams{
				ID:      targetID,
				GroupID: group.ID,
			}); cpErr == nil {
				for _, st := range stRows {
					if st.ID == cp.SettlementID {
						targetSt = st
						found = true
						break
					}
				}
			}
		}
		if !found {
			return huma.Error404NotFound("settlement not found")
		}
		resolvedID = targetSt.ID

		// Enforce Section 7.6 mcp_window BEFORE checking conflicts or returning details:
		// allow deleting if settlement date/created_at is within rolling window, unsettled,
		// OR is the caller's latest checkpoint defining the open-cycle boundary.
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		inWindow := win.IsSettlementVisible(targetSt) ||
			(len(targetSt.CreatedAt) >= 10 && targetSt.CreatedAt[:10] >= win.rollingCutoffDate) ||
			(win.callerLatestCP != nil && targetSt.ID == win.callerLatestCP.SettlementID)
		if !inWindow {
			meta := win.Meta()
			outsideWin = &meta
			return errMCPOutsideWindow
		}

		// Find all user_checkpoints stamped by this settlement.
		allGroupCPs, err := q.ListGroupCheckpoints(ctx, group.ID)
		if err != nil {
			return err
		}
		var stampedCPs []sqlc.UserCheckpoint
		stampedCPSet := make(map[string]struct{})
		maxSeqByUser := make(map[string]int64)
		for _, cp := range allGroupCPs {
			if cp.Seq > maxSeqByUser[cp.UserID] {
				maxSeqByUser[cp.UserID] = cp.Seq
			}
			if cp.SettlementID == targetSt.ID {
				stampedCPs = append(stampedCPs, cp)
				stampedCPSet[cp.ID] = struct{}{}
			}
		}

		// Verify this settlement was not already closed by a later settlement's checkpoint.
		sucRows, err := q.ListSettlementUserCheckpointsBySettlement(ctx, targetSt.ID)
		if err != nil {
			return err
		}
		for _, suc := range sucRows {
			if _, own := stampedCPSet[suc.UserCheckpointID]; !own {
				return huma.Error409Conflict("cannot undo a settlement already closed by a later settlement checkpoint; undo the latest settlement first")
			}
		}

		// Verify every checkpoint stamped by this settlement is still the latest checkpoint for its user.
		for _, cp := range stampedCPs {
			if cp.Seq < maxSeqByUser[cp.UserID] {
				return huma.Error409Conflict("cannot undo an older settlement after a newer settlement checkpoint has been recorded; undo the latest settlement first")
			}
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		// Collect any expenses that had open adjustments anchored to checkpoints being removed.
		touchedExpIDs := make(map[string]struct{})
		nowTS := db.NowRFC3339()

		for _, cp := range stampedCPs {
			adjRows, err := conn.QueryContext(ctx, `SELECT expense_id FROM adjustments WHERE baseline_checkpoint_id = ?`, cp.ID)
			if err != nil {
				return err
			}
			for adjRows.Next() {
				var eid string
				if scanErr := adjRows.Scan(&eid); scanErr != nil {
					_ = adjRows.Close()
					return scanErr
				}
				touchedExpIDs[eid] = struct{}{}
			}
			if err := adjRows.Err(); err != nil {
				_ = adjRows.Close()
				return err
			}
			_ = adjRows.Close()

			if _, err := conn.ExecContext(ctx, `DELETE FROM adjustments WHERE baseline_checkpoint_id = ? AND settled_checkpoint_id IS NULL`, cp.ID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `UPDATE adjustments SET settled_checkpoint_id = NULL, updated_at = ? WHERE settled_checkpoint_id = ?`, nowTS, cp.ID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM expense_user_snapshots WHERE user_checkpoint_id = ?`, cp.ID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM refund_user_snapshots WHERE user_checkpoint_id = ?`, cp.ID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM settlement_user_checkpoints WHERE user_checkpoint_id = ?`, cp.ID); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM user_checkpoints WHERE id = ?`, cp.ID); err != nil {
				return err
			}
		}

		if _, err := conn.ExecContext(ctx, `DELETE FROM settlement_user_checkpoints WHERE settlement_id = ?`, targetSt.ID); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM settlements WHERE id = ? AND group_id = ?`, targetSt.ID, group.ID); err != nil {
			return err
		}

		// Reconcile adjustments for any expense whose post-settlement adjustment was anchored on a removed checkpoint
		// in case an earlier checkpoint still holds a snapshot for that expense.
		for eid := range touchedExpIDs {
			exp, expErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
				ID:      eid,
				GroupID: group.ID,
			})
			if expErr != nil {
				if errors.Is(expErr, sql.ErrNoRows) {
					continue
				}
				return expErr
			}
			spRows, spErr := q.ListExpenseSplits(ctx, exp.ID)
			if spErr != nil {
				return spErr
			}
			owedByUser := make(map[string]int64, len(spRows))
			for _, sp := range spRows {
				owedByUser[sp.UserID] = sp.OwedMinor
			}
			kind := ledger.AdjustmentEdit
			if exp.DeletedAt.Valid {
				kind = ledger.AdjustmentReversal
			}
			if _, _, recErr := s.reconcileAdjustmentsTx(ctx, q, group.ID, exp, owedByUser, caller.ID, kind, members.Names, nowTS); recErr != nil {
				return recErr
			}
		}

		dd, err := loadGroupDomainData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
		balDTOs, transferDTOs := buildBalanceAndTransferDTOs(members, balances)

		slices.SortFunc(stampedCPs, func(a, b sqlc.UserCheckpoint) int {
			if a.UserID != b.UserID {
				return strings.Compare(a.UserID, b.UserID)
			}
			return int(a.Seq - b.Seq)
		})
		removedCPs := make([]map[string]any, 0, len(stampedCPs))
		cpLabels := make([]string, 0, len(stampedCPs))
		for _, cp := range stampedCPs {
			label := checkpointLabel(int(cp.Seq))
			cpLabels = append(cpLabels, fmt.Sprintf("%s: %s", memberDisplayName(members.Names, cp.UserID), label))
			removedCPs = append(removedCPs, map[string]any{
				"id":           cp.ID,
				"user_id":      cp.UserID,
				"user_name":    members.Names[cp.UserID],
				"seq":          int(cp.Seq),
				"label":        label,
				"settled_date": cp.SettledDate,
			})
		}

		stCurr := strings.TrimSpace(targetSt.Currency)
		if stCurr == "" {
			stCurr = groupCurr
		}
		summary := fmt.Sprintf("%s undid %s settlement from %s to %s",
			caller.Name, ledger.FormatMinorCurrency(targetSt.AmountMinor, stCurr), members.Names[targetSt.FromUserID], members.Names[targetSt.ToUserID])
		pushBody = summary
		auditBefore := map[string]any{
			"settlement_id": targetSt.ID,
			"from_user_id":  targetSt.FromUserID,
			"from_name":     members.Names[targetSt.FromUserID],
			"to_user_id":    targetSt.ToUserID,
			"to_name":       members.Names[targetSt.ToUserID],
			"amount_minor":  targetSt.AmountMinor,
			"currency":      stCurr,
			"method":        targetSt.Method,
			"settled_date":  targetSt.SettledDate,
			"note":          targetSt.Note,
			"checkpoints":   cpLabels,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "settlement",
			EntityID:    targetSt.ID,
			Action:      "settlement_deleted",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(auditBefore, "{}"), Valid: true},
			AfterJson:   sql.NullString{},
			CreatedAt:   nowTS,
		}); err != nil {
			return err
		}

		balItems := make([]map[string]any, 0, len(balDTOs))
		for _, b := range balDTOs {
			balItems = append(balItems, map[string]any{
				"user_id":           b.UserID,
				"name":              b.Name,
				"balance_minor":     b.BalanceMinor,
				"currency":          groupCurr,
				"balance_formatted": formatMCPSignedMoney(b.BalanceMinor, groupCurr),
			})
		}
		transfers := make([]map[string]any, 0, len(transferDTOs))
		for _, tr := range transferDTOs {
			transfers = append(transfers, map[string]any{
				"from_user_id":     tr.FromUserID,
				"from_name":        tr.FromName,
				"to_user_id":       tr.ToUserID,
				"to_name":          tr.ToName,
				"amount_minor":     tr.AmountMinor,
				"currency":         groupCurr,
				"amount_formatted": formatMCPMoney(tr.AmountMinor, groupCurr),
			})
		}

		payload = map[string]any{
			"status":               "deleted",
			"id":                   targetSt.ID,
			"group_id":             group.ID,
			"from_user_id":         targetSt.FromUserID,
			"from_name":            members.Names[targetSt.FromUserID],
			"to_user_id":           targetSt.ToUserID,
			"to_name":              members.Names[targetSt.ToUserID],
			"amount_minor":         targetSt.AmountMinor,
			"currency":             stCurr,
			"amount_formatted":     formatMCPMoney(targetSt.AmountMinor, stCurr),
			"method":               targetSt.Method,
			"settled_date":         targetSt.SettledDate,
			"removed_checkpoints":  removedCPs,
			"balances":             balItems,
			"simplified_transfers": transfers,
			"url":                  mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && outsideWin != nil {
			msg := fmt.Sprintf(
				"This settlement is outside your MCP visibility window (historical checkpoint older than %d days, before %s). Open SplitLedger directly to review history.",
				outsideWin.HistoryDays,
				outsideWin.RollingCutoffDate,
			)
			return mcpOutsideWindowLedgerResult(s.publicURL, groupID, msg, *outsideWin)
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp delete_settlement failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to delete settlement")
	}

	s.notifyGroupChanged(groupID)
	if pushBody != "" {
		s.notifyGroupImmediate(ctx, groupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupLedgerURL(groupID),
			Tag:   "settlement-undo-" + resolvedID,
		})
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 12. skip_recurring_bill
// ---------------------------------------------------------------------------

type mcpSkipRecurringBillInput struct {
	GroupID         string `json:"group_id"`
	RuleID          string `json:"rule_id"`
	ExpectedRunDate string `json:"expected_run_date,omitempty"`
}

func (s *server) mcpSkipRecurringBill(ctx context.Context, _ *mcp.CallToolRequest, in mcpSkipRecurringBillInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	if containsControlChar(in.RuleID) {
		return mcpErrorResult("validation_error", "rule_id must not contain control characters", nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	expectedRunDate := strings.TrimSpace(in.ExpectedRunDate)
	if expectedRunDate != "" {
		expectedRunDate, err = validateISODate(expectedRunDate)
		if err != nil {
			return mcpErrorResult("validation_error", "expected_run_date: "+err.Error(), nil)
		}
	} else {
		// Resolve the rule's current next_run_date when caller omits expected_run_date.
		err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
			if _, _, mErr := s.requireGroupMemberTx(ctx, q, gctx.group.ID); mErr != nil {
				return mErr
			}
			rule, rErr := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
				ID:      ruleID,
				GroupID: gctx.group.ID,
			})
			if rErr != nil {
				if errors.Is(rErr, sql.ErrNoRows) {
					return huma.Error404NotFound("recurring bill not found")
				}
				return rErr
			}
			if rule.Active != 1 {
				return huma.Error409Conflict("recurring bill is no longer active")
			}
			expectedRunDate = rule.NextRunDate
			return nil
		})
		if err != nil {
			return mcpFromHumaError(err)
		}
	}

	var skipIn skipRecurringInput
	skipIn.GroupID = gctx.group.ID
	skipIn.RuleID = ruleID
	skipIn.Body.ExpectedRunDate = expectedRunDate

	out, err := s.handleSkipRecurring(ctx, &skipIn)
	if err != nil {
		return mcpFromHumaError(err)
	}

	rule := out.Body.Rule
	ruleURL := mcpRecurringRuleURL(s.publicURL, gctx.group.ID, rule.ID)
	return mcpJSONResult(map[string]any{
		"status":           "skipped",
		"skipped_run_date": expectedRunDate,
		"rule": map[string]any{
			"id":               rule.ID,
			"group_id":         rule.GroupID,
			"payee":            rule.Payee,
			"description":      rule.Description,
			"amount_minor":     rule.AmountMinor,
			"currency":         rule.Currency,
			"amount_formatted": formatMCPMoney(rule.AmountMinor, rule.Currency),
			"frequency":        rule.Frequency,
			"next_run_date":    rule.NextRunDate,
			"is_due":           rule.IsDue,
			"url":              ruleURL,
		},
		"url": ruleURL,
	})
}

// ---------------------------------------------------------------------------
// 13. add_comments (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpAddCommentItemInput struct {
	ExpenseID string `json:"expense_id"`
	Body      string `json:"body"`
}

type mcpAddCommentsInput struct {
	GroupID  string                   `json:"group_id"`
	Comments []mcpAddCommentItemInput `json:"comments"`
}

func (s *server) mcpAddComments(ctx context.Context, _ *mcp.CallToolRequest, in mcpAddCommentsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Comments) == 0 {
		return mcpErrorResult("validation_error", "comments must contain at least 1 item", nil)
	}
	if len(in.Comments) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("comments cannot exceed %d items", maxMCPBatchSize), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Comments))
	var created, outsideWindow, failed int

	for i, item := range in.Comments {
		expenseID := strings.TrimSpace(item.ExpenseID)
		failItem := func(code, msg string) {
			failed++
			results = append(results, map[string]any{
				"index":      i,
				"expense_id": expenseID,
				"status":     "failed",
				"error":      code,
				"message":    msg,
			})
		}

		if containsControlChar(item.ExpenseID) {
			failItem("validation_error", "expense_id must not contain control characters")
			continue
		}
		if expenseID == "" {
			failItem("validation_error", "expense_id is required")
			continue
		}
		body, err := validateMCPTextField("body", item.Body, maxMCPCommentRunes, true)
		if err != nil {
			failItem("validation_error", err.Error())
			continue
		}
		if body == "" {
			failItem("validation_error", "comment body must not be empty")
			continue
		}

		var commentIn createCommentInput
		commentIn.GroupID = gctx.group.ID
		commentIn.ExpenseID = expenseID
		commentIn.Body.Body = body

		var txOutsideWin *mcpWindowMeta
		out, err := s.createCommentWithGuard(ctx, &commentIn, s.mcpWindowGuard(now, &txOutsideWin))
		if err != nil {
			if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
				outsideWindow++
				entry := map[string]any{
					"index":      i,
					"expense_id": expenseID,
					"status":     "outside_mcp_window",
					"error":      "outside_mcp_window",
					"message":    mcpOutsideWindowMessage(*txOutsideWin),
					"mcp_window": *txOutsideWin,
				}
				if link := mcpExpenseURL(s.publicURL, gctx.group.ID, expenseID); link != "" {
					entry["url"] = link
				}
				results = append(results, entry)
				continue
			}
			code, msg := mcpHumaErrorCodeAndMessage(err)
			failItem(code, msg)
			continue
		}

		created++
		c := out.Body
		expURL := mcpExpenseURL(s.publicURL, gctx.group.ID, c.ExpenseID)
		entry := map[string]any{
			"index":      i,
			"expense_id": c.ExpenseID,
			"comment_id": c.ID,
			"status":     "created",
			"comment": map[string]any{
				"id":         c.ID,
				"expense_id": c.ExpenseID,
				"user_id":    c.UserID,
				"user_name":  c.UserName,
				"body":       c.Body,
				"created_at": c.CreatedAt,
				"url":        expURL,
			},
		}
		if expURL != "" {
			entry["url"] = expURL
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":              len(in.Comments),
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
		total:         len(in.Comments),
	})
}

// ---------------------------------------------------------------------------
// 14. merge_tags (group-wide atomic rename/merge, aggregate counts only)
// ---------------------------------------------------------------------------

type mcpMergeTagsInput struct {
	GroupID          string   `json:"group_id"`
	SourceTags       []string `json:"source_tags"`
	TargetTag        string   `json:"target_tag"`
	IncludeRecurring *bool    `json:"include_recurring,omitempty"`
}

// rewriteMergedTags replaces any tag normalizing to a key in sourceSet with targetTag,
// then re-normalizes and deduplicates all tags on matched rows so they remain canonical.
// Returns changed=false when no source tag matched or when the normalized result matches
// existing verbatim.
func rewriteMergedTags(existing []string, sourceSet map[string]struct{}, targetTag string) ([]string, bool) {
	matched := false
	replaced := make([]string, 0, len(existing))
	for _, raw := range existing {
		norm := ledger.NormalizeTags([]string{raw})
		if len(norm) == 1 {
			if _, isSource := sourceSet[norm[0]]; isSource {
				matched = true
				replaced = append(replaced, targetTag)
				continue
			}
		}
		replaced = append(replaced, raw)
	}
	if !matched {
		return nil, false
	}
	next := ledger.NormalizeTags(replaced)
	if slices.Equal(existing, next) {
		return nil, false
	}
	return next, true
}

func formatMergeTagsSummary(sourceTags []string, targetTag string, updatedExpenses, updatedRecurring int) string {
	expLabel := "expenses"
	if updatedExpenses == 1 {
		expLabel = "expense"
	}
	ruleLabel := "recurring rules"
	if updatedRecurring == 1 {
		ruleLabel = "recurring rule"
	}
	var counts string
	switch {
	case updatedExpenses > 0 && updatedRecurring > 0:
		counts = fmt.Sprintf("%d %s, %d %s", updatedExpenses, expLabel, updatedRecurring, ruleLabel)
	case updatedExpenses > 0:
		counts = fmt.Sprintf("%d %s", updatedExpenses, expLabel)
	default:
		counts = fmt.Sprintf("%d %s", updatedRecurring, ruleLabel)
	}
	if len(sourceTags) == 1 {
		return fmt.Sprintf("Renamed tag #%s to #%s (%s)", sourceTags[0], targetTag, counts)
	}
	formatted := make([]string, len(sourceTags))
	for i, t := range sourceTags {
		formatted[i] = "#" + t
	}
	return fmt.Sprintf("Merged tags %s into #%s (%s)", strings.Join(formatted, ", "), targetTag, counts)
}

func (s *server) mcpMergeTags(ctx context.Context, _ *mcp.CallToolRequest, in mcpMergeTagsInput) (*mcp.CallToolResult, any, error) {
	if containsControlChar(in.GroupID) {
		return mcpErrorResult("validation_error", "group_id must not contain control characters", nil)
	}
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.SourceTags) == 0 {
		return mcpErrorResult("validation_error", "source_tags must contain at least 1 tag", nil)
	}
	if len(in.SourceTags) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("source_tags cannot exceed %d items", maxMCPBatchSize), nil)
	}
	if containsControlChar(in.TargetTag) {
		return mcpErrorResult("validation_error", "target_tag must not contain control characters", nil)
	}
	for _, raw := range in.SourceTags {
		if containsControlChar(raw) {
			return mcpErrorResult("validation_error", "source_tags must not contain control characters", nil)
		}
	}

	targetNorm := ledger.NormalizeTags([]string{in.TargetTag})
	if len(targetNorm) != 1 {
		return mcpErrorResult("validation_error", "target_tag must be a non-empty valid tag", nil)
	}
	targetTag := targetNorm[0]
	if len(targetTag) > maxTagLength {
		return mcpErrorResult("validation_error", fmt.Sprintf("target_tag exceeds maximum length of %d bytes", maxTagLength), nil)
	}

	sourceNorm := ledger.NormalizeTags(in.SourceTags)
	sourceTags := make([]string, 0, len(sourceNorm))
	sourceSet := make(map[string]struct{}, len(sourceNorm))
	for _, tag := range sourceNorm {
		if tag == targetTag {
			continue
		}
		if len(tag) > maxTagLength {
			return mcpErrorResult("validation_error", fmt.Sprintf("source tag exceeds maximum length of %d bytes", maxTagLength), nil)
		}
		sourceTags = append(sourceTags, tag)
		sourceSet[tag] = struct{}{}
	}
	if len(sourceTags) == 0 {
		return mcpErrorResult("validation_error", "source_tags must contain at least one distinct tag different from target_tag", nil)
	}

	includeRecurring := true
	if in.IncludeRecurring != nil {
		includeRecurring = *in.IncludeRecurring
	}

	var (
		groupName             string
		updatedExpenses       int
		updatedRecurringRules int
	)

	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		groupName = group.Name
		nowTS := db.NowRFC3339()

		// Group-wide update across all non-deleted expenses: only tags_json and updated_at change.
		// Never leak expense IDs, payees, descriptions, or dates in responses or activity_logs.
		expenses, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		for _, exp := range expenses {
			existingTags := parseTagsJSON(exp.TagsJson)
			nextTags, changed := rewriteMergedTags(existingTags, sourceSet, targetTag)
			if !changed {
				continue
			}
			if len(nextTags) > maxTagsPerExpense {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d tags are allowed per expense", maxTagsPerExpense))
			}
			if _, err := q.BulkUpdateExpenseMetadata(ctx, sqlc.BulkUpdateExpenseMetadataParams{
				Category:        exp.Category,
				TagsJson:        marshalJSONString(nextTags, "[]"),
				MetadataJson:    exp.MetadataJson,
				RecurringRuleID: exp.RecurringRuleID,
				UpdatedAt:       nowTS,
				ID:              exp.ID,
				GroupID:         group.ID,
			}); err != nil {
				return err
			}
			updatedExpenses++
		}

		if includeRecurring {
			rules, err := q.ListGroupRecurringRules(ctx, group.ID)
			if err != nil {
				return err
			}
			for _, r := range rules {
				if r.Active != 1 {
					continue
				}
				existingTags := parseTagsJSON(r.TagsJson)
				nextTags, changed := rewriteMergedTags(existingTags, sourceSet, targetTag)
				if !changed {
					continue
				}
				if len(nextTags) > maxTagsPerExpense {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d tags are allowed per recurring rule", maxTagsPerExpense))
				}
				if _, err := q.UpdateRecurringRule(ctx, sqlc.UpdateRecurringRuleParams{
					Payee:           r.Payee,
					Description:     r.Description,
					Icon:            r.Icon,
					Category:        r.Category,
					TagsJson:        marshalJSONString(nextTags, "[]"),
					AmountMinor:     r.AmountMinor,
					Currency:        r.Currency,
					PaidByUserID:    r.PaidByUserID,
					SplitMode:       r.SplitMode,
					SplitConfigJson: r.SplitConfigJson,
					Frequency:       r.Frequency,
					DayOfMonth:      r.DayOfMonth,
					NextRunDate:     r.NextRunDate,
					UpdatedAt:       nowTS,
					ID:              r.ID,
					GroupID:         group.ID,
				}); err != nil {
					return err
				}
				updatedRecurringRules++
			}
		}

		if updatedExpenses > 0 || updatedRecurringRules > 0 {
			afterState := map[string]any{
				"source_tags":             sourceTags,
				"target_tag":              targetTag,
				"updated_expenses":        updatedExpenses,
				"updated_recurring_rules": updatedRecurringRules,
			}
			if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "group",
				EntityID:    group.ID,
				Action:      "tags_merged",
				ActorUserID: caller.ID,
				Summary:     formatMergeTagsSummary(sourceTags, targetTag, updatedExpenses, updatedRecurringRules),
				AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
				CreatedAt:   nowTS,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp merge_tags failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to merge tags")
	}

	status := "ok"
	if updatedExpenses == 0 && updatedRecurringRules == 0 {
		status = "no_op"
	} else {
		s.notifyGroupChanged(groupID)
	}
	return mcpJSONResult(map[string]any{
		"status":                  status,
		"group_id":                groupID,
		"group_name":              groupName,
		"source_tags":             sourceTags,
		"target_tag":              targetTag,
		"updated_expenses":        updatedExpenses,
		"updated_recurring_rules": updatedRecurringRules,
		"scope":                   "group_wide",
		"url":                     mcpGroupLedgerURL(s.publicURL, groupID),
	})
}
