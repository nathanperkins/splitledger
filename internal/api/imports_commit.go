package api

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

func (s *server) handleCommitImportDraft(ctx context.Context, in *importDraftPathInput) (*commitImportDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var (
		resp      CommitImportDraftResponse
		groupID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		// Re-verify caller is still a member of the target group inside the write transaction.
		txCaller, group, txErr := s.requireGroupMemberTx(ctx, q, draft.TargetGroupID)
		if txErr != nil {
			return txErr
		}
		groupID = group.ID
		groupName = group.Name

		members, txErr := loadGroupMembersData(ctx, q, group.ID)
		if txErr != nil {
			return txErr
		}
		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}

		var selected []sqlc.ImportDraftRow
		for _, r := range rows {
			if r.Selected == 1 && !r.CommittedAt.Valid {
				selected = append(selected, r)
			}
		}
		if len(selected) == 0 {
			return huma.Error422UnprocessableEntity("no selected uncommitted rows to commit")
		}

		now := db.NowRFC3339()

		// Add any stub users referenced by selected rows to group_members atomically at commit time.
		draftStubIDs, txErr := loadDraftStubIDsFromRowsTx(ctx, q, selected)
		if txErr != nil {
			return txErr
		}
		if len(draftStubIDs) > 0 {
			for _, stubID := range draftStubIDs {
				if txErr := q.EnsureGroupMember(ctx, sqlc.EnsureGroupMemberParams{
					GroupID:  group.ID,
					UserID:   stubID,
					Role:     "member",
					JoinedAt: now,
				}); txErr != nil {
					return txErr
				}
			}
			members, txErr = loadGroupMembersData(ctx, q, group.ID)
			if txErr != nil {
				return txErr
			}
		}

		activeExps, txErr := q.ListGroupActiveExpenses(ctx, group.ID)
		if txErr != nil {
			return txErr
		}
		merchantHistory := buildMerchantHistory(activeExps)

		latestCP, txErr := s.loadLatestCheckpointDTO(ctx, q, group.ID, txCaller.ID)
		if txErr != nil {
			return txErr
		}

		committedExpenses := make([]ExpenseDetailDTO, 0)
		replacedExpenses := make([]ExpenseDetailDTO, 0)
		committedRefunds := make([]RefundDTO, 0)
		committedSettlements := make([]SettlementDTO, 0)
		seenReplaceTargets := make(map[string]bool)
		hasSettlements := false

		// Reject multiple selected rows targeting the exact same expense for replacement.
		for _, row := range selected {
			if row.IsSettlement == 1 {
				hasSettlements = true
				continue
			}
			if row.IsRefund == 1 || row.ReplaceExisting != 1 {
				continue
			}
			targetID := strings.TrimSpace(row.ReplaceExpenseID.String)
			if targetID == "" {
				continue
			}
			if seenReplaceTargets[targetID] {
				return huma.Error422UnprocessableEntity("multiple selected rows cannot replace the same expense in one commit")
			}
			seenReplaceTargets[targetID] = true
		}

		// Commit replacements first. When settlements are present, commit opening-balance
		// carry-forward rows first, then remaining rows chronologically by source_created_at ASC
		// when all non-opening rows provide it (falling back to row_date ASC, is_settlement ASC,
		// is_refund ASC, row_index ASC for bank CSVs or mixed drafts) so historical settlement
		// lines stamp checkpoints accurately.
		orderedSelected := make([]sqlc.ImportDraftRow, 0, len(selected))
		if hasSettlements {
			type commitSortEntry struct {
				row       sqlc.ImportDraftRow
				isOpening bool
			}
			var rest []commitSortEntry
			allHaveSourceCreatedAt := true
			for _, row := range selected {
				if row.IsRefund == 0 && row.IsSettlement == 0 && row.ReplaceExisting == 1 {
					orderedSelected = append(orderedSelected, row)
					continue
				}
				meta := parseMetadataJSON(row.MetadataJson)
				isOpening := meta["splitwise_opening_balance"] == "true"
				if !isOpening && (!row.SourceCreatedAt.Valid || strings.TrimSpace(row.SourceCreatedAt.String) == "") {
					allHaveSourceCreatedAt = false
				}
				rest = append(rest, commitSortEntry{
					row:       row,
					isOpening: isOpening,
				})
			}
			slices.SortFunc(rest, func(a, b commitSortEntry) int {
				if a.isOpening != b.isOpening {
					if a.isOpening {
						return -1
					}
					return 1
				}
				if allHaveSourceCreatedAt && !a.isOpening {
					ca := strings.TrimSpace(a.row.SourceCreatedAt.String)
					cb := strings.TrimSpace(b.row.SourceCreatedAt.String)
					if ca != cb {
						return strings.Compare(ca, cb)
					}
				}
				if a.row.RowDate != b.row.RowDate {
					return strings.Compare(a.row.RowDate, b.row.RowDate)
				}
				if a.row.IsSettlement != b.row.IsSettlement {
					if a.row.IsSettlement < b.row.IsSettlement {
						return -1
					}
					return 1
				}
				if a.row.IsRefund != b.row.IsRefund {
					if a.row.IsRefund < b.row.IsRefund {
						return -1
					}
					return 1
				}
				if a.row.RowIndex < b.row.RowIndex {
					return -1
				}
				if a.row.RowIndex > b.row.RowIndex {
					return 1
				}
				return 0
			})
			for _, entry := range rest {
				orderedSelected = append(orderedSelected, entry.row)
			}
		} else {
			for _, row := range selected {
				if row.IsRefund == 0 && row.ReplaceExisting == 1 {
					orderedSelected = append(orderedSelected, row)
				}
			}
			for _, row := range selected {
				if row.IsRefund == 0 && row.ReplaceExisting != 1 {
					orderedSelected = append(orderedSelected, row)
				}
			}
			for _, row := range selected {
				if row.IsRefund == 1 {
					orderedSelected = append(orderedSelected, row)
				}
			}
		}

		isBatch := len(orderedSelected) >= 2
		for _, row := range orderedSelected {
			switch {
			case row.IsSettlement == 1:
				stDTO, txErr := s.commitImportSettlementRowTx(ctx, q, draft, row, txCaller, group, members, now, isBatch)
				if txErr != nil {
					return txErr
				}
				committedSettlements = append(committedSettlements, stDTO)
			case row.IsRefund == 1:
				refDTO, txErr := s.commitImportRefundRowTx(ctx, q, draft, row, txCaller, group, members, latestCP, now, isBatch)
				if txErr != nil {
					return txErr
				}
				committedRefunds = append(committedRefunds, refDTO)
			default:
				expDTO, replaced, txErr := s.commitImportExpenseRowTx(ctx, q, draft, row, txCaller, group, members, merchantHistory, now, isBatch)
				if txErr != nil {
					return txErr
				}
				if replaced {
					replacedExpenses = append(replacedExpenses, expDTO)
				} else {
					committedExpenses = append(committedExpenses, expDTO)
				}
			}
		}

		if isBatch {
			groupCurr := strings.TrimSpace(group.Currency)
			if groupCurr == "" {
				groupCurr = ledger.DefaultCurrency
			}
			batchState := buildImportBatchAuditState(draft, groupCurr, committedExpenses, replacedExpenses, committedRefunds, committedSettlements)
			batchSummary := formatImportBatchSummary(txCaller.Name, batchState)
			if _, txErr := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
				ID:          db.NewID(),
				GroupID:     group.ID,
				EntityType:  "import_batch",
				EntityID:    draft.ID,
				Action:      "imported",
				ActorUserID: txCaller.ID,
				Summary:     batchSummary,
				BeforeJson:  sql.NullString{},
				AfterJson:   sql.NullString{String: marshalJSONString(batchState, "{}"), Valid: true},
				CreatedAt:   now,
			}); txErr != nil {
				return txErr
			}
		}

		if txErr := q.TouchImportDraftUpdatedAt(ctx, sqlc.TouchImportDraftUpdatedAtParams{
			UpdatedAt: now,
			ID:        draft.ID,
		}); txErr != nil {
			return txErr
		}
		draft.UpdatedAt = now

		if len(replacedExpenses) > 0 {
			activeExps, txErr = q.ListGroupActiveExpenses(ctx, group.ID)
			if txErr != nil {
				return txErr
			}
		}

		updatedRows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		updatedDraftDTO := buildImportDraftDTO(draft, updatedRows, activeExps)
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, group.ID, draft.ID)
		if txErr != nil {
			return txErr
		}
		updatedDraftDTO.PendingStubs = pendingStubs
		remaining, txErr := q.CountUncommittedImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}

		pushBody = formatImportCommitPushBody(txCaller.Name, len(committedExpenses), len(replacedExpenses), len(committedRefunds), len(committedSettlements))
		resp = CommitImportDraftResponse{
			Draft:                updatedDraftDTO,
			CommittedExpenses:    committedExpenses,
			ReplacedExpenses:     replacedExpenses,
			CommittedRefunds:     committedRefunds,
			CommittedSettlements: committedSettlements,
			RemainingUncommitted: int(remaining),
			Cleared:              remaining == 0,
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "commit import draft failed", "failed to commit import draft")
	}

	s.notifyGroupChanged(groupID)
	// Send exactly one summary partner push notification after the write transaction commits.
	if pushBody != "" {
		s.notifyGroup(ctx, groupID, caller.ID, push.Message{
			Title: groupName,
			Body:  pushBody,
			URL:   groupActivityURL(groupID),
			Tag:   "import-" + in.DraftID,
		})
		s.checkAndNotifyBudgetThresholds(ctx, groupID)
	}

	return &commitImportDraftOutput{Body: resp}, nil
}

func resolvedFXFromDraftRow(row sqlc.ImportDraftRow, groupCurrency string) (resolvedFX, error) {
	canonCurr := strings.TrimSpace(row.Currency)
	if canonCurr == "" {
		canonCurr = groupCurrency
	}
	if canonCurr == "" {
		canonCurr = ledger.DefaultCurrency
	}
	if strings.TrimSpace(row.Currency) != "" && groupCurrency != "" && canonCurr != groupCurrency {
		return resolvedFX{}, huma.Error409Conflict(fmt.Sprintf("import draft row currency (%s) does not match group primary currency (%s)", canonCurr, groupCurrency))
	}
	if !row.OriginalAmountMinor.Valid || !row.OriginalCurrency.Valid || row.OriginalCurrency.String == canonCurr {
		return resolvedFX{
			isForeign:            false,
			canonicalCurrency:    canonCurr,
			canonicalAmountMinor: row.AmountMinor,
			fxSource:             "",
		}, nil
	}
	fxRate := strings.TrimSpace(row.FxRate.String)
	fxDate := strings.TrimSpace(row.FxRateDate.String)
	if !row.FxRate.Valid || fxRate == "" || !row.FxRateDate.Valid || fxDate == "" {
		return resolvedFX{}, huma.Error422UnprocessableEntity("foreign-currency import draft row is missing fx_rate or fx_rate_date")
	}
	fxSrc := strings.TrimSpace(row.FxSource)
	if fxSrc != "manual" && fxSrc != "frankfurter_v2" {
		return resolvedFX{}, huma.Error422UnprocessableEntity(fmt.Sprintf("foreign-currency import draft row has invalid fx_source %q", row.FxSource))
	}
	return resolvedFX{
		isForeign:            true,
		canonicalCurrency:    canonCurr,
		canonicalAmountMinor: row.AmountMinor,
		originalAmountMinor:  row.OriginalAmountMinor.Int64,
		originalCurrency:     row.OriginalCurrency.String,
		fxRate:               fxRate,
		fxRateDate:           fxDate,
		fxSource:             fxSrc,
	}, nil
}

func importRowTimestamps(row sqlc.ImportDraftRow, fallbackNow string) (createdAt, updatedAt string, hasSource bool) {
	createdAt = strings.TrimSpace(row.SourceCreatedAt.String)
	if !row.SourceCreatedAt.Valid || createdAt == "" {
		return fallbackNow, fallbackNow, false
	}
	updatedAt = strings.TrimSpace(row.SourceUpdatedAt.String)
	if !row.SourceUpdatedAt.Valid || updatedAt == "" {
		updatedAt = createdAt
	}
	return createdAt, updatedAt, true
}

func formatImportCommitPushBody(actorName string, expenseCount, replacedCount, refundCount, settlementCount int) string {
	if replacedCount == 0 {
		var parts []string
		if expenseCount == 1 {
			parts = append(parts, "1 expense")
		} else if expenseCount > 1 {
			parts = append(parts, fmt.Sprintf("%d expenses", expenseCount))
		}
		if refundCount == 1 {
			parts = append(parts, "1 refund")
		} else if refundCount > 1 {
			parts = append(parts, fmt.Sprintf("%d refunds", refundCount))
		}
		if settlementCount == 1 {
			parts = append(parts, "1 settlement")
		} else if settlementCount > 1 {
			parts = append(parts, fmt.Sprintf("%d settlements", settlementCount))
		}
		if len(parts) == 0 {
			return ""
		}
		if settlementCount == 0 {
			return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, " and "))
		}
		return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, ", "))
	}
	if expenseCount == 0 && refundCount == 0 && settlementCount == 0 {
		noun := "expense"
		if replacedCount > 1 {
			noun = "expenses"
		}
		return fmt.Sprintf("%s updated %d %s from statement", actorName, replacedCount, noun)
	}
	var parts []string
	if expenseCount == 1 {
		parts = append(parts, "1 new expense")
	} else if expenseCount > 1 {
		parts = append(parts, fmt.Sprintf("%d new expenses", expenseCount))
	}
	if replacedCount == 1 {
		parts = append(parts, "1 updated expense")
	} else if replacedCount > 1 {
		parts = append(parts, fmt.Sprintf("%d updated expenses", replacedCount))
	}
	if refundCount == 1 {
		parts = append(parts, "1 refund")
	} else if refundCount > 1 {
		parts = append(parts, fmt.Sprintf("%d refunds", refundCount))
	}
	if settlementCount == 1 {
		parts = append(parts, "1 settlement")
	} else if settlementCount > 1 {
		parts = append(parts, fmt.Sprintf("%d settlements", settlementCount))
	}
	return fmt.Sprintf("%s imported %s from statement", actorName, strings.Join(parts, ", "))
}
