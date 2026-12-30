package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/statement"
)

func (s *server) handleUpdateImportDraftRow(ctx context.Context, in *patchImportDraftRowInput) (*importDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var dto ImportDraftDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		// Re-verify caller is still a member of target_group_id before mutating or referencing group data.
		_, grp, txErr := s.requireGroupMemberTx(ctx, q, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}
		row, txErr := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{
			ID:      in.RowID,
			DraftID: draft.ID,
		})
		if txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return huma.Error404NotFound("import draft row not found")
			}
			return txErr
		}
		if row.CommittedAt.Valid {
			return huma.Error409Conflict("cannot edit a committed import draft row")
		}

		members, txErr := loadDraftAllowedMembersTx(ctx, q, draft.TargetGroupID, draft.ID)
		if txErr != nil {
			return txErr
		}
		activeExps, txErr := q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}

		rowDate := row.RowDate
		if in.Body.RowDate != nil {
			parsedDate, vErr := validateISODate(*in.Body.RowDate)
			if vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
			rowDate = parsedDate
		}

		rawPayee := row.Payee
		if in.Body.Payee != nil {
			rawPayee = strings.ToValidUTF8(*in.Body.Payee, "")
		}
		rawDesc := row.Description
		if in.Body.Description != nil {
			rawDesc = strings.ToValidUTF8(*in.Body.Description, "")
		}
		payee, desc, mdErr := validatePayeeAndDescription(rawPayee, rawDesc)
		if mdErr != nil {
			return huma.Error422UnprocessableEntity(mdErr.Error())
		}

		amountMinor := row.AmountMinor
		if in.Body.AmountMinor != nil {
			if *in.Body.AmountMinor <= 0 || *in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
				return huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
			}
			amountMinor = *in.Body.AmountMinor
		}

		wasRefund := row.IsRefund == 1
		isRefund := wasRefund
		if in.Body.IsRefund != nil {
			isRefund = *in.Body.IsRefund
		}

		wasSettlement := row.IsSettlement == 1
		isSettlement := wasSettlement
		if in.Body.IsSettlement != nil {
			isSettlement = *in.Body.IsSettlement
		}
		if isRefund && isSettlement {
			return huma.Error422UnprocessableEntity("a draft row cannot be both a refund and a settlement")
		}

		note := row.Note
		if in.Body.Note != nil {
			note = strings.TrimSpace(strings.ToValidUTF8(*in.Body.Note, ""))
			if len([]rune(note)) > statement.MaxNoteRunes {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("note must be at most %d characters", statement.MaxNoteRunes))
			}
		}

		category, catErr := resolvePatchedCategory(in.Body.Category, row.Category, parseGroupCategoriesJSON(grp.CategoriesJson))
		if catErr != nil {
			return huma.Error422UnprocessableEntity(catErr.Error())
		}

		tags := parseStringSliceJSON(row.TagsJson)
		if in.Body.Tags != nil {
			normTags, vErr := validateTags(in.Body.Tags)
			if vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
			tags = normTags
		}

		metadata := parseMetadataJSON(row.MetadataJson)
		if in.Body.Metadata != nil {
			normMeta, vErr := validateMetadata(in.Body.Metadata)
			if vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
			metadata = normMeta
		}

		paidBy := row.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
			if _, ok := members.Set[paidBy]; !ok {
				return huma.Error422UnprocessableEntity("paid_by_user_id must be a member of the target group")
			}
		}

		settlementTo := row.SettlementToUserID
		settlementMethod := row.SettlementMethod
		if in.Body.SettlementToUserID != nil {
			target := strings.TrimSpace(*in.Body.SettlementToUserID)
			if target == "" {
				settlementTo = sql.NullString{}
			} else {
				if _, ok := members.Set[target]; !ok {
					return huma.Error422UnprocessableEntity("settlement_to_user_id must be a member of the target group")
				}
				settlementTo = sql.NullString{String: target, Valid: true}
			}
		}
		if in.Body.SettlementMethod != nil {
			m := strings.TrimSpace(*in.Body.SettlementMethod)
			switch m {
			case "", "venmo", "zelle", "cash", "bank":
				settlementMethod = m
			default:
				return huma.Error422UnprocessableEntity("invalid settlement_method")
			}
		}
		if isSettlement {
			if !settlementTo.Valid || strings.TrimSpace(settlementTo.String) == "" {
				return huma.Error422UnprocessableEntity("settlement_to_user_id is required for settlement rows")
			}
			if settlementTo.String == paidBy {
				return huma.Error422UnprocessableEntity("paid_by_user_id and settlement_to_user_id must differ")
			}
			if settlementMethod == "" {
				settlementMethod = "bank"
			}
		} else {
			settlementTo = sql.NullString{}
			settlementMethod = ""
		}

		splitMode := row.SplitMode
		splitCfg := parseImportSplitConfig(row.SplitConfigJson)
		if isSettlement {
			splitMode = "default"
			splitCfg = ImportSplitConfig{}
		} else {
			if in.Body.SplitMode != nil {
				splitMode = strings.TrimSpace(*in.Body.SplitMode)
				switch splitMode {
				case "default", "equal", "exact", "percent", "shares", "personal":
				default:
					return huma.Error422UnprocessableEntity("invalid split_mode")
				}
				if splitMode == "default" || splitMode == "personal" {
					if in.Body.SplitConfig != nil && !in.Body.SplitConfig.isEmpty() {
						return huma.Error422UnprocessableEntity(fmt.Sprintf("split_config must be empty when split_mode is '%s'", splitMode))
					}
					splitCfg = ImportSplitConfig{}
				}
			}
			if in.Body.SplitConfig != nil {
				if (splitMode == "default" || splitMode == "personal") && !in.Body.SplitConfig.isEmpty() {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("split_config must be empty when split_mode is '%s'", splitMode))
				}
				splitCfg = pruneImportSplitConfig(splitMode, *in.Body.SplitConfig)
			} else if splitMode != "default" {
				splitCfg = pruneImportSplitConfig(splitMode, splitCfg)
			}
		}

		if !isSettlement && splitMode != "default" && (in.Body.SplitMode != nil || in.Body.SplitConfig != nil || in.Body.AmountMinor != nil || in.Body.PaidByUserID != nil) {
			if _, vErr := ledger.ComputeSplits(ledger.SplitInput{
				Mode:           ledger.SplitMode(splitMode),
				AmountMinor:    amountMinor,
				PaidByUserID:   paidBy,
				Participants:   splitCfg.Participants,
				ExactMinor:     splitCfg.ExactMinor,
				Percents:       splitCfg.Percents,
				Shares:         splitCfg.Shares,
				AllowedMembers: members.Set,
			}); vErr != nil {
				return huma.Error422UnprocessableEntity(vErr.Error())
			}
		}

		suggestedParent := row.SuggestedParentExpenseID
		if in.Body.SuggestedParentExpenseID != nil {
			parentID := strings.TrimSpace(*in.Body.SuggestedParentExpenseID)
			if parentID == "" {
				suggestedParent = sql.NullString{}
			} else {
				if !isRefund {
					return huma.Error422UnprocessableEntity("suggested_parent_expense_id can only be set on refund rows")
				}
				parentExp, pErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
					ID:      parentID,
					GroupID: draft.TargetGroupID,
				})
				if pErr != nil {
					if errors.Is(pErr, sql.ErrNoRows) {
						return huma.Error422UnprocessableEntity("suggested_parent_expense_id not found in target group")
					}
					return pErr
				}
				if parentExp.DeletedAt.Valid {
					return huma.Error422UnprocessableEntity("suggested_parent_expense_id refers to a deleted expense")
				}
				suggestedParent = sql.NullString{String: parentExp.ID, Valid: true}
			}
		}

		selectedInt := row.Selected
		if in.Body.Selected != nil {
			if *in.Body.Selected {
				selectedInt = 1
			} else {
				selectedInt = 0
			}
		}

		isRefundInt := int64(0)
		if isRefund {
			isRefundInt = 1
		}
		isSettlementInt := int64(0)
		if isSettlement {
			isSettlementInt = 1
		}

		fp := row.Fingerprint
		dupExpID := row.DuplicateOfExpenseID
		dupReason := row.DuplicateReason
		matchInputsChanged := in.Body.RowDate != nil || in.Body.Payee != nil || in.Body.Description != nil ||
			in.Body.AmountMinor != nil || in.Body.IsRefund != nil || in.Body.IsSettlement != nil ||
			in.Body.PaidByUserID != nil || in.Body.SettlementToUserID != nil || in.Body.SettlementMethod != nil
		if matchInputsChanged {
			if isSettlement {
				suggestedParent = sql.NullString{}
				dupExpID = sql.NullString{}
				dupReason = ""
				fp = ledger.ExpenseFingerprint(rowDate, amountMinor, fmt.Sprintf("settlement:%s:%s:%s", paidBy, settlementTo.String, settlementMethod))
				existingSts, stErr := q.ListGroupSettlements(ctx, draft.TargetGroupID)
				if stErr != nil {
					return stErr
				}
				for _, st := range existingSts {
					if st.FromUserID == paidBy && st.ToUserID == settlementTo.String && st.AmountMinor == amountMinor && st.SettledDate == rowDate {
						dupReason = duplicateReasonExistingSettlement
						break
					}
				}
			} else {
				fp = ledger.ExpenseFingerprint(rowDate, amountMinor, expenseMatchKey(payee, desc))
				existing := buildDuplicateExistingList(activeExps, members.Names)
				if isRefund {
					dupExpID = sql.NullString{}
					dupReason = ""
					if !wasRefund && in.Body.SuggestedParentExpenseID == nil && !suggestedParent.Valid {
						if match := ledger.SuggestRefundParent(ledger.RefundCandidate{
							Payee:       payee,
							Description: desc,
							RefundDate:  rowDate,
							AmountMinor: amountMinor,
						}, existing); match != nil {
							suggestedParent = sql.NullString{String: match.ExpenseID, Valid: true}
						}
					}
				} else {
					suggestedParent = sql.NullString{}
					matches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
						Payee:       payee,
						Description: desc,
						ExpenseDate: rowDate,
						AmountMinor: amountMinor,
						Fingerprint: fp,
					}, existing)
					if len(matches) > 0 {
						dupExpID = sql.NullString{String: matches[0].ExpenseID, Valid: true}
						dupReason = matches[0].Reason
					} else {
						dupExpID = sql.NullString{}
						dupReason = ""
					}
				}
			}
		}

		replaceExisting := row.ReplaceExisting == 1
		replaceExpenseID := row.ReplaceExpenseID
		clearedExplicitly := false
		validatedReplaceID := ""
		if in.Body.ReplaceExpenseID != nil {
			targetID := strings.TrimSpace(*in.Body.ReplaceExpenseID)
			if targetID == "" {
				replaceExpenseID = sql.NullString{}
				clearedExplicitly = true
			} else {
				if isRefund || isSettlement {
					return huma.Error422UnprocessableEntity("replace_expense_id can only be set on expense rows")
				}
				targetExp, tErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
					ID:      targetID,
					GroupID: draft.TargetGroupID,
				})
				if tErr != nil {
					if errors.Is(tErr, sql.ErrNoRows) {
						return huma.Error422UnprocessableEntity("replace_expense_id not found in target group")
					}
					return tErr
				}
				if targetExp.DeletedAt.Valid {
					return huma.Error422UnprocessableEntity("replace_expense_id refers to a deleted expense")
				}
				replaceExpenseID = sql.NullString{String: targetExp.ID, Valid: true}
				validatedReplaceID = targetExp.ID
			}
		}
		if in.Body.ReplaceExisting != nil {
			if *in.Body.ReplaceExisting && (isRefund || isSettlement) {
				return huma.Error422UnprocessableEntity("replace_existing can only be enabled on expense rows")
			}
			replaceExisting = *in.Body.ReplaceExisting
		}
		if isRefund || isSettlement || !replaceExisting {
			replaceExisting = false
			replaceExpenseID = sql.NullString{}
		} else {
			if !replaceExpenseID.Valid && !clearedExplicitly && dupExpID.Valid {
				replaceExpenseID = dupExpID
			}
			if !replaceExpenseID.Valid {
				return huma.Error422UnprocessableEntity("replace_expense_id is required when replace_existing is true")
			}
			if ((in.Body.ReplaceExisting != nil && *in.Body.ReplaceExisting) || in.Body.ReplaceExpenseID != nil) &&
				replaceExpenseID.String != validatedReplaceID {
				targetExp, tErr := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
					ID:      replaceExpenseID.String,
					GroupID: draft.TargetGroupID,
				})
				if tErr != nil {
					if errors.Is(tErr, sql.ErrNoRows) {
						return huma.Error422UnprocessableEntity("replace_expense_id not found in target group")
					}
					return tErr
				}
				if targetExp.DeletedAt.Valid {
					return huma.Error422UnprocessableEntity("replace_expense_id refers to a deleted expense")
				}
			}
		}

		replaceExistingInt := int64(0)
		if replaceExisting {
			replaceExistingInt = 1
		}

		if _, txErr := q.UpdateImportDraftRow(ctx, sqlc.UpdateImportDraftRowParams{
			RowDate:                  rowDate,
			Payee:                    payee,
			Description:              desc,
			AmountMinor:              amountMinor,
			IsRefund:                 isRefundInt,
			IsSettlement:             isSettlementInt,
			SettlementToUserID:       settlementTo,
			SettlementMethod:         settlementMethod,
			Note:                     note,
			Category:                 category,
			TagsJson:                 marshalJSONString(tags, "[]"),
			MetadataJson:             marshalJSONString(metadata, "{}"),
			PaidByUserID:             paidBy,
			SplitMode:                splitMode,
			SplitConfigJson:          marshalJSONString(splitCfg, "{}"),
			Fingerprint:              fp,
			DuplicateOfExpenseID:     dupExpID,
			DuplicateReason:          dupReason,
			ReplaceExisting:          replaceExistingInt,
			ReplaceExpenseID:         replaceExpenseID,
			SuggestedParentExpenseID: suggestedParent,
			Selected:                 selectedInt,
			ID:                       row.ID,
			DraftID:                  draft.ID,
		}); txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return huma.Error409Conflict("cannot edit a committed import draft row")
			}
			return txErr
		}
		if amountMinor != row.AmountMinor && (row.OriginalAmountMinor.Valid || row.FxSource != "") {
			rowCurr := strings.TrimSpace(row.Currency)
			if rowCurr == "" {
				rowCurr = ledger.DefaultCurrency
			}
			if _, txErr := q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
				Currency: rowCurr,
				FxSource: "",
				ID:       row.ID,
				DraftID:  draft.ID,
			}); txErr != nil {
				if errors.Is(txErr, sql.ErrNoRows) {
					return huma.Error409Conflict("cannot edit a committed import draft row")
				}
				return txErr
			}
		}

		now := db.NowRFC3339()
		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, draft.TargetGroupID, draft.ID)
		if txErr != nil {
			return txErr
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
		dto.PendingStubs = pendingStubs
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "update import draft row failed", "failed to update import draft row")
	}
	return &importDraftOutput{Body: dto}, nil
}

func (s *server) handleDeleteImportDraftRow(ctx context.Context, in *importDraftRowPathInput) (*importDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var dto ImportDraftDTO
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		// Re-verify caller is still a member of target_group_id before mutating rows.
		if _, _, txErr := s.requireGroupMemberTx(ctx, q, draft.TargetGroupID); txErr != nil {
			return txErr
		}
		row, txErr := q.GetImportDraftRow(ctx, sqlc.GetImportDraftRowParams{
			ID:      in.RowID,
			DraftID: draft.ID,
		})
		if txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return huma.Error404NotFound("import draft row not found")
			}
			return txErr
		}
		if row.CommittedAt.Valid {
			return huma.Error409Conflict("cannot delete a committed import draft row")
		}
		stubIDs, txErr := loadDraftStubIDsFromRowsTx(ctx, q, []sqlc.ImportDraftRow{row})
		if txErr != nil {
			return txErr
		}
		deleted, txErr := q.DeleteUncommittedImportDraftRow(ctx, sqlc.DeleteUncommittedImportDraftRowParams{
			ID:      row.ID,
			DraftID: draft.ID,
		})
		if txErr != nil {
			return txErr
		}
		if deleted == 0 {
			return huma.Error409Conflict("cannot delete a committed import draft row")
		}
		if len(stubIDs) > 0 {
			if txErr := q.DeleteOrphanStubUsers(ctx, stubIDs); txErr != nil {
				return txErr
			}
		}
		now := db.NowRFC3339()
		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		activeExps, txErr := q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, draft.TargetGroupID, draft.ID)
		if txErr != nil {
			return txErr
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
		dto.PendingStubs = pendingStubs
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "delete import draft row failed", "failed to delete import draft row")
	}
	return &importDraftOutput{Body: dto}, nil
}
