package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/storage"
)

type expenseDetailRaw struct {
	exp               sqlc.Expense
	members           groupMembersData
	splitRows         []sqlc.ExpenseSplit
	itemRows          []sqlc.ExpenseItem
	commentRows       []sqlc.ExpenseComment
	groupReactionRows []sqlc.Reaction
	allSnaps          []sqlc.ListSnapshotsForExpenseRow
	allAdjs           []sqlc.Adjustment
	expRefundRows     []sqlc.Refund
	refundSnaps       []sqlc.ListRefundSnapshotsForExpenseRow
	cpRows            []sqlc.UserCheckpoint
	actRows           []sqlc.ActivityLog
}

func loadExpenseDetailRawTx(ctx context.Context, q *sqlc.Queries, groupID, expenseID string) (expenseDetailRaw, error) {
	var raw expenseDetailRaw
	var err error
	if raw.exp, err = q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{ID: expenseID, GroupID: groupID}); err != nil {
		return raw, err
	}
	if raw.members, err = loadGroupMembersData(ctx, q, groupID); err != nil {
		return raw, err
	}
	if raw.splitRows, err = q.ListExpenseSplits(ctx, expenseID); err != nil {
		return raw, err
	}
	if raw.itemRows, err = q.ListExpenseItems(ctx, expenseID); err != nil {
		return raw, err
	}
	if raw.commentRows, err = q.ListExpenseComments(ctx, expenseID); err != nil {
		return raw, err
	}
	if raw.groupReactionRows, err = q.ListGroupReactions(ctx, groupID); err != nil {
		return raw, err
	}
	if raw.allSnaps, err = q.ListSnapshotsForExpense(ctx, sqlc.ListSnapshotsForExpenseParams{GroupID: groupID, ExpenseID: expenseID}); err != nil {
		return raw, err
	}
	if raw.allAdjs, err = q.ListAdjustmentsForExpense(ctx, sqlc.ListAdjustmentsForExpenseParams{GroupID: groupID, ExpenseID: expenseID}); err != nil {
		return raw, err
	}
	if raw.expRefundRows, err = q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{GroupID: groupID, ExpenseID: expenseID}); err != nil {
		return raw, err
	}
	if raw.refundSnaps, err = q.ListRefundSnapshotsForExpense(ctx, sqlc.ListRefundSnapshotsForExpenseParams{GroupID: groupID, ExpenseID: expenseID}); err != nil {
		return raw, err
	}
	if raw.cpRows, err = q.ListGroupCheckpoints(ctx, groupID); err != nil {
		return raw, err
	}
	if raw.actRows, err = q.ListEntityActivityLogs(ctx, sqlc.ListEntityActivityLogsParams{GroupID: groupID, EntityType: "expense", EntityID: expenseID}); err != nil {
		return raw, err
	}
	return raw, nil
}

type expenseSplitsAndItems struct {
	splits          []ExpenseSplitDTO
	items           []ExpenseItemDTO
	itemNames       map[string]string
	refundableItems []RefundableItemDTO
	owedByUser      map[string]int64
	participantIDs  map[string]struct{}
}

func buildExpenseSplitsAndItems(raw expenseDetailRaw) expenseSplitsAndItems {
	splits := make([]ExpenseSplitDTO, 0, len(raw.splitRows))
	owedByUser := make(map[string]int64, len(raw.splitRows))
	for _, sp := range raw.splitRows {
		splits = append(splits, ExpenseSplitDTO{
			UserID:     sp.UserID,
			UserName:   raw.members.Names[sp.UserID],
			OwedMinor:  sp.OwedMinor,
			ShareValue: sp.ShareValue,
		})
		owedByUser[sp.UserID] = sp.OwedMinor
	}

	items := make([]ExpenseItemDTO, 0, len(raw.itemRows))
	itemNames := make(map[string]string, len(raw.itemRows))
	for _, it := range raw.itemRows {
		items = append(items, ExpenseItemDTO{
			ID:              it.ID,
			Name:            it.Name,
			AmountMinor:     it.AmountMinor,
			Quantity:        int(it.Quantity),
			Category:        it.Category,
			AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson),
			AllocationMode:  string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
		})
		itemNames[it.ID] = it.Name
	}

	priorQty := computePriorRefundedQuantities(raw.expRefundRows, "", raw.itemRows)
	refundableItems := make([]RefundableItemDTO, 0, len(items))
	for _, it := range items {
		if it.AllocationMode != string(ledger.ItemAllocationAssigned) || it.AmountMinor <= 0 {
			continue
		}
		refundedQty := priorQty[it.ID]
		remaining := it.Quantity - refundedQty
		if remaining < 0 {
			remaining = 0
		}
		refundableItems = append(refundableItems, RefundableItemDTO{
			ExpenseItemID:     it.ID,
			Name:              it.Name,
			AmountMinor:       it.AmountMinor,
			Quantity:          it.Quantity,
			RefundedQuantity:  refundedQty,
			RemainingQuantity: remaining,
			AssignedUserIDs:   it.AssignedUserIDs,
		})
	}

	participantIDs := make(map[string]struct{}, len(raw.splitRows)+1)
	if raw.exp.PaidByUserID != "" {
		participantIDs[raw.exp.PaidByUserID] = struct{}{}
	}
	for uid, owed := range owedByUser {
		if owed > 0 {
			participantIDs[uid] = struct{}{}
		}
	}

	return expenseSplitsAndItems{
		splits:          splits,
		items:           items,
		itemNames:       itemNames,
		refundableItems: refundableItems,
		owedByUser:      owedByUser,
		participantIDs:  participantIDs,
	}
}

func buildExpenseReactionsAndComments(expenseID, callerID string, raw expenseDetailRaw) ([]sqlc.Reaction, []ExpenseCommentDTO) {
	var expReactionsRaw []sqlc.Reaction
	commentReactionsRaw := make(map[string][]sqlc.Reaction)
	for _, r := range raw.groupReactionRows {
		switch r.EntityType {
		case "expense":
			if r.EntityID == expenseID {
				expReactionsRaw = append(expReactionsRaw, r)
			}
		case "comment":
			commentReactionsRaw[r.EntityID] = append(commentReactionsRaw[r.EntityID], r)
		}
	}
	comments := make([]ExpenseCommentDTO, 0, len(raw.commentRows))
	for _, c := range raw.commentRows {
		comments = append(comments, ExpenseCommentDTO{
			ID:        c.ID,
			ExpenseID: c.ExpenseID,
			UserID:    c.UserID,
			UserName:  raw.members.Names[c.UserID],
			Body:      c.Body,
			CreatedAt: c.CreatedAt,
			Reactions: groupReactions(commentReactionsRaw[c.ID], raw.members.Names, callerID),
		})
	}
	return expReactionsRaw, comments
}

func expenseMemberName(names map[string]string, userID string) string {
	if name := strings.TrimSpace(names[userID]); name != "" {
		return name
	}
	return "Member"
}

func expenseBulkTitle(itemTitle, parentTitle string) string {
	if t := strings.TrimSpace(itemTitle); t != "" {
		return t
	}
	if t := strings.TrimSpace(parentTitle); t != "" {
		return t
	}
	return "expense"
}

func buildExpenseSnapshotHistory(raw expenseDetailRaw, callerID string, participantIDs map[string]struct{}, callerIsParticipant bool) (*ExpenseSnapshotDTO, map[string]struct{}, []HistoryEntryDTO) {
	var latestCallerSnap *ExpenseSnapshotDTO
	settledUsers := make(map[string]struct{}, len(participantIDs))
	history := make([]HistoryEntryDTO, 0, len(raw.actRows)+len(raw.allSnaps))
	for _, sn := range raw.allSnaps {
		if _, isParticipant := participantIDs[sn.UserID]; isParticipant {
			settledUsers[sn.UserID] = struct{}{}
		} else if !callerIsParticipant {
			continue
		}
		if sn.UserID != callerID {
			if !callerIsParticipant {
				if _, isParticipant := participantIDs[sn.UserID]; isParticipant {
					actorName := expenseMemberName(raw.members.Names, sn.UserID)
					cpLbl := checkpointLabel(int(sn.CheckpointSeq))
					settledText := fmt.Sprintf("%s settled in checkpoint %s on %s at %s",
						actorName, cpLbl, sn.CheckpointSettledDate, ledger.FormatMinorCurrency(sn.TotalMinor, raw.exp.Currency))
					history = append(history, HistoryEntryDTO{
						ID:              sn.ID,
						Event:           "settled",
						Summary:         settledText,
						Detail:          settledText,
						ActorUserID:     sn.UserID,
						ActorName:       actorName,
						CheckpointLabel: cpLbl,
						CreatedAt:       sn.CreatedAt,
					})
				}
			}
			continue
		}
		snapCat := strings.TrimSpace(sn.Category)
		if snapCat == "" {
			snapCat = strings.TrimSpace(raw.exp.Category)
		}
		if snapCat == "" {
			snapCat = ledger.DefaultFallbackCategory
		}
		dto := ExpenseSnapshotDTO{
			ID:                    sn.ID,
			ExpenseID:             sn.ExpenseID,
			UserCheckpointID:      sn.UserCheckpointID,
			CheckpointSeq:         int(sn.CheckpointSeq),
			CheckpointLabel:       checkpointLabel(int(sn.CheckpointSeq)),
			CheckpointSettledDate: sn.CheckpointSettledDate,
			UserID:                sn.UserID,
			Payee:                 sn.Payee,
			Description:           sn.Description,
			Icon:                  sn.Icon,
			Category:              snapCat,
			ExpenseDate:           sn.ExpenseDate,
			TotalMinor:            sn.TotalMinor,
			PaidByUserID:          sn.PaidByUserID,
			PaidByName:            raw.members.Names[sn.PaidByUserID],
			OwedMinor:             sn.OwedMinor,
			UserNetMinor:          sn.UserNetMinor,
			Splits:                parseSplitsJSON(sn.SplitsJson),
			CreatedAt:             sn.CreatedAt,
		}
		snapCopy := dto
		latestCallerSnap = &snapCopy

		settledText := fmt.Sprintf("Settled in checkpoint %s on %s at %s",
			dto.CheckpointLabel, dto.CheckpointSettledDate, ledger.FormatMinorCurrency(dto.TotalMinor, raw.exp.Currency))
		history = append(history, HistoryEntryDTO{
			ID:              sn.ID,
			Event:           "settled",
			Summary:         settledText,
			Detail:          settledText,
			ActorUserID:     callerID,
			ActorName:       raw.members.Names[callerID],
			CheckpointLabel: dto.CheckpointLabel,
			CreatedAt:       sn.CreatedAt,
		})
	}
	return latestCallerSnap, settledUsers, history
}

func buildExpenseAdjustmentsAndStatus(raw expenseDetailRaw, callerID string, participantIDs, settledUsers map[string]struct{}, cpByID map[string]sqlc.UserCheckpoint) ([]AdjustmentDTO, *AdjustmentDTO, string, []string, []string) {
	adjs := make([]AdjustmentDTO, 0, len(raw.allAdjs))
	var openCallerAdj *AdjustmentDTO
	for _, adj := range raw.allAdjs {
		dto := adjustmentToDTO(adj, raw.exp, cpByID, raw.members.Names)
		adjs = append(adjs, dto)
		if !adj.SettledCheckpointID.Valid {
			delete(settledUsers, adj.AffectedUserID)
			if adj.AffectedUserID == callerID {
				adjCopy := dto
				openCallerAdj = &adjCopy
			}
		}
	}

	settledNames := make([]string, 0, len(settledUsers))
	openNames := make([]string, 0, len(participantIDs)-len(settledUsers))
	for uid := range participantIDs {
		name := expenseMemberName(raw.members.Names, uid)
		if _, settled := settledUsers[uid]; settled {
			settledNames = append(settledNames, name)
		} else {
			openNames = append(openNames, name)
		}
	}
	compareNames := func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	}
	slices.SortFunc(settledNames, compareNames)
	slices.SortFunc(openNames, compareNames)

	settlementStatus := "open"
	if len(participantIDs) > 0 && len(settledNames) == len(participantIDs) {
		settlementStatus = "settled"
	} else if len(settledNames) > 0 {
		settlementStatus = "partially_settled"
	}
	if len(settledNames) == 0 {
		settledNames = nil
	}
	if len(openNames) == 0 {
		openNames = nil
	}
	return adjs, openCallerAdj, settlementStatus, settledNames, openNames
}

type activityHistoryScan struct {
	hasCreatedLog          bool
	seenRefundCreatedIDs   map[string]bool
	earliestEditBeforeJSON string
}

func appendExpenseActivityHistory(raw expenseDetailRaw, history []HistoryEntryDTO) ([]HistoryEntryDTO, activityHistoryScan) {
	scan := activityHistoryScan{seenRefundCreatedIDs: make(map[string]bool)}
	var earliestEditCreatedAt, earliestEditID string
	for _, a := range raw.actRows {
		beforeStr := ""
		if a.BeforeJson.Valid {
			beforeStr = a.BeforeJson.String
		}
		afterStr := ""
		if a.AfterJson.Valid {
			afterStr = a.AfterJson.String
		}
		detail := a.Summary
		switch a.Action {
		case "created":
			scan.hasCreatedLog = true
			if afterStr != "" {
				var st expenseAuditState
				if json.Unmarshal([]byte(afterStr), &st) == nil && st.ExpenseDate != "" && st.AmountMinor > 0 {
					detail = fmt.Sprintf("Created on %s at %s", st.ExpenseDate, ledger.FormatMinorCurrency(st.AmountMinor, raw.exp.Currency))
				}
			}
		case "edited":
			if beforeStr != "" {
				if scan.earliestEditBeforeJSON == "" ||
					a.CreatedAt < earliestEditCreatedAt ||
					(a.CreatedAt == earliestEditCreatedAt && a.ID < earliestEditID) {
					earliestEditCreatedAt = a.CreatedAt
					earliestEditID = a.ID
					scan.earliestEditBeforeJSON = beforeStr
				}
			}
			if beforeStr != "" && afterStr != "" {
				var before, after expenseAuditState
				if json.Unmarshal([]byte(beforeStr), &before) == nil && json.Unmarshal([]byte(afterStr), &after) == nil {
					if after.AdjDetail != "" {
						detail = after.AdjDetail
					} else if before.AmountMinor != after.AmountMinor {
						detail = fmt.Sprintf("Edited from %s to %s", ledger.FormatMinorCurrency(before.AmountMinor, raw.exp.Currency), ledger.FormatMinorCurrency(after.AmountMinor, raw.exp.Currency))
					} else if !maps.Equal(before.Metadata, after.Metadata) {
						detail = "Updated metadata"
					}
				}
			}
		}
		summary := a.Summary
		switch a.Action {
		case "refund_created", "refund_confirmed", "refund_converted":
			parentTitle := expenseDisplayTitle(raw.exp.Payee, raw.exp.Description)
			if strings.HasSuffix(summary, " refund on ") {
				summary = strings.TrimSpace(summary)
				if parentTitle != "" {
					summary += " " + parentTitle
				} else {
					summary = strings.TrimSuffix(summary, " on")
				}
			}
			if afterStr != "" {
				var rs struct {
					refundAuditState
					SourceExpenseID string `json:"source_expense_id,omitempty"`
					IsSettled       bool   `json:"is_settled,omitempty"`
					UsedMinimalForm bool   `json:"used_minimal_form,omitempty"`
				}
				if json.Unmarshal([]byte(afterStr), &rs) == nil {
					if (a.Action == "refund_created" || a.Action == "refund_converted") && rs.RefundID != "" {
						scan.seenRefundCreatedIDs[rs.RefundID] = true
					}
					if rs.AmountMinor > 0 {
						label := "Refund"
						if a.Action == "refund_converted" {
							label = "Converted refund"
						} else if rs.Status == string(ledger.RefundPending) {
							label = "Pending refund"
						} else if a.Action == "refund_confirmed" {
							label = "Confirmed refund"
						}
						refundDesc := strings.TrimSpace(rs.Description)
						if refundDesc == "" || refundDesc == "Refund:" {
							if parentTitle != "" {
								refundDesc = "Refund: " + parentTitle
							} else {
								refundDesc = ""
							}
						}
						if refundDesc != "" {
							detail = fmt.Sprintf("%s of %s on %s (%s)",
								label, ledger.FormatMinorCurrency(rs.AmountMinor, raw.exp.Currency), rs.RefundDate, refundDesc)
						} else {
							detail = fmt.Sprintf("%s of %s on %s",
								label, ledger.FormatMinorCurrency(rs.AmountMinor, raw.exp.Currency), rs.RefundDate)
						}
						if a.Action == "refund_converted" {
							if rs.IsSettled {
								detail += " · historical snapshots swapped in place"
							}
							if rs.UsedMinimalForm {
								detail += " · minimal net-transfer form"
							}
						}
					}
				}
			}
		}
		history = append(history, HistoryEntryDTO{
			ID:          a.ID,
			Event:       a.Action,
			Summary:     summary,
			Detail:      detail,
			ActorUserID: a.ActorUserID,
			ActorName:   raw.members.Names[a.ActorUserID],
			BeforeJSON:  beforeStr,
			AfterJSON:   afterStr,
			CreatedAt:   a.CreatedAt,
		})
	}
	return history, scan
}

func appendSynthesizedImportHistory(raw expenseDetailRaw, parts expenseSplitsAndItems, expCategory, parentTitle string, origAmt *int64, origCurr, fxRate, fxRateDate, fxSource string, expTags []string, expMeta map[string]string, scan activityHistoryScan, history []HistoryEntryDTO) []HistoryEntryDTO {
	exp := raw.exp
	// Synthesize per-item imported history entries when a multi-row import batch skipped
	// individual activity_logs rows to avoid flooding the group activity feed.
	if !scan.hasCreatedLog {
		actorName := expenseMemberName(raw.members.Names, exp.CreatedBy)
		auditState := expenseAuditState{
			Payee: exp.Payee, Description: exp.Description, Icon: exp.Icon, ExpenseDate: exp.ExpenseDate,
			AmountMinor: exp.AmountMinor, Currency: exp.Currency,
			OriginalAmountMinor: origAmt, OriginalCurrency: origCurr, FXRate: fxRate, FXRateDate: fxRateDate, FXSource: fxSource,
			PaidByUserID: exp.PaidByUserID, SplitMode: exp.SplitMode, Splits: parts.owedByUser,
			Category: expCategory, Tags: expTags, Metadata: expMeta, ReceiptURI: exp.ReceiptUri.String,
		}
		if scan.earliestEditBeforeJSON != "" {
			var beforeState expenseAuditState
			if json.Unmarshal([]byte(scan.earliestEditBeforeJSON), &beforeState) == nil &&
				(beforeState.AmountMinor > 0 || strings.TrimSpace(beforeState.ExpenseDate) != "") {
				if strings.TrimSpace(beforeState.Currency) == "" {
					beforeState.Currency = exp.Currency
				}
				if strings.TrimSpace(beforeState.ExpenseDate) == "" {
					beforeState.ExpenseDate = exp.ExpenseDate
				}
				beforeState.Deleted = false
				beforeState.AdjDeltaMinor = 0
				beforeState.AdjDetail = ""
				auditState = beforeState
			}
		}
		importedTitle := expenseDisplayTitle(auditState.Payee, auditState.Description)
		if importedTitle == "" {
			importedTitle = "expense"
		}
		amtFormatted := ledger.FormatMinorCurrencyGrouped(auditState.AmountMinor, auditState.Currency)
		history = append(history, HistoryEntryDTO{
			ID:          "imported-" + exp.ID,
			Event:       "created",
			Summary:     fmt.Sprintf("%s imported %s (%s)", actorName, importedTitle, amtFormatted),
			Detail:      fmt.Sprintf("Imported on %s at %s", auditState.ExpenseDate, amtFormatted),
			ActorUserID: exp.CreatedBy,
			ActorName:   actorName,
			AfterJSON:   marshalJSONString(auditState, "{}"),
			CreatedAt:   exp.CreatedAt,
		})
	}

	for _, r := range raw.expRefundRows {
		if scan.seenRefundCreatedIDs[r.ID] {
			continue
		}
		actorName := expenseMemberName(raw.members.Names, r.CreatedBy)
		amtFormatted := ledger.FormatMinorCurrencyGrouped(r.AmountMinor, r.Currency)
		summary := fmt.Sprintf("%s imported a %s refund on %s", actorName, amtFormatted, parentTitle)
		if parentTitle == "" {
			summary = fmt.Sprintf("%s imported a %s refund", actorName, amtFormatted)
		}
		refundDesc := strings.TrimSpace(r.Description)
		if refundDesc == "" || refundDesc == "Refund:" {
			if parentTitle != "" {
				refundDesc = "Refund: " + parentTitle
			} else {
				refundDesc = ""
			}
		}
		detail := fmt.Sprintf("Refund of %s on %s", amtFormatted, r.RefundDate)
		if refundDesc != "" {
			detail = fmt.Sprintf("Refund of %s on %s (%s)", amtFormatted, r.RefundDate, refundDesc)
		}
		auditAfter := buildRefundAuditState(r, parseSplitsJSON(r.SplitsJson))
		auditAfter.Deleted = false
		history = append(history, HistoryEntryDTO{
			ID:          "imported-refund-" + r.ID,
			Event:       "refund_created",
			Summary:     summary,
			Detail:      detail,
			ActorUserID: r.CreatedBy,
			ActorName:   actorName,
			AfterJSON:   marshalJSONString(auditAfter, "{}"),
			CreatedAt:   r.CreatedAt,
		})
	}
	return history
}

func appendBulkRecurringHistory(ctx context.Context, q *sqlc.Queries, groupID, expenseID, parentTitle string, names map[string]string, history []HistoryEntryDTO) ([]HistoryEntryDTO, error) {
	bulkRecurringRows, err := q.ListGroupRecurringBulkActivityLogs(ctx, groupID)
	if err != nil {
		return nil, err
	}
	for _, a := range bulkRecurringRows {
		if !a.AfterJson.Valid || !strings.Contains(a.AfterJson.String, expenseID) {
			continue
		}
		var bs recurringBulkLinkAuditState
		if json.Unmarshal([]byte(a.AfterJson.String), &bs) != nil {
			continue
		}
		var matched *recurringBulkLinkItem
		for i := range bs.Expenses {
			if bs.Expenses[i].ExpenseID == expenseID {
				matched = &bs.Expenses[i]
				break
			}
		}
		if matched == nil {
			continue
		}
		actorName := expenseMemberName(names, a.ActorUserID)
		ruleTitle := strings.TrimSpace(bs.RecurringRuleTitle)
		if ruleTitle == "" {
			ruleTitle = "recurring bill"
		}
		expTitle := expenseBulkTitle(matched.Title, parentTitle)
		if a.Action == "recurring_unlinked" {
			beforeAudit := recurringLinkAuditState{ExpenseID: expenseID, RecurringRuleID: bs.RecurringRuleID, RecurringRuleTitle: bs.RecurringRuleTitle}
			afterAudit := recurringLinkAuditState{ExpenseID: expenseID, PreviousRecurringRule: bs.RecurringRuleID}
			history = append(history, HistoryEntryDTO{
				ID:          "bulk-unlink-" + a.ID + "-" + expenseID,
				Event:       "recurring_unlinked",
				Summary:     fmt.Sprintf("%s unlinked %s from recurring %s", actorName, expTitle, ruleTitle),
				Detail:      fmt.Sprintf("Unlinked from %s (bulk unlink of %d expenses)", ruleTitle, bs.Count),
				ActorUserID: a.ActorUserID,
				ActorName:   actorName,
				BeforeJSON:  marshalJSONString(beforeAudit, "{}"),
				AfterJSON:   marshalJSONString(afterAudit, "{}"),
				CreatedAt:   a.CreatedAt,
			})
			continue
		}
		detail := fmt.Sprintf("Linked to %s (bulk link of %d expenses)", ruleTitle, bs.Count)
		if matched.PreviousRecurringRuleID != "" {
			prevLabel := strings.TrimSpace(matched.PreviousRecurringRuleTitle)
			if prevLabel == "" {
				prevLabel = "another rule"
			}
			detail = fmt.Sprintf("Reassigned from %s to %s (bulk link of %d expenses)", prevLabel, ruleTitle, bs.Count)
		}
		beforeAudit := recurringLinkAuditState{ExpenseID: expenseID, RecurringRuleID: matched.PreviousRecurringRuleID, RecurringRuleTitle: matched.PreviousRecurringRuleTitle}
		afterAudit := recurringLinkAuditState{ExpenseID: expenseID, RecurringRuleID: bs.RecurringRuleID, RecurringRuleTitle: bs.RecurringRuleTitle, PreviousRecurringRule: matched.PreviousRecurringRuleID}
		history = append(history, HistoryEntryDTO{
			ID:          "bulk-link-" + a.ID + "-" + expenseID,
			Event:       "recurring_linked",
			Summary:     fmt.Sprintf("%s linked %s to recurring %s", actorName, expTitle, ruleTitle),
			Detail:      detail,
			ActorUserID: a.ActorUserID,
			ActorName:   actorName,
			BeforeJSON:  marshalJSONString(beforeAudit, "{}"),
			AfterJSON:   marshalJSONString(afterAudit, "{}"),
			CreatedAt:   a.CreatedAt,
		})
	}
	return history, nil
}

func appendBulkEditHistory(ctx context.Context, q *sqlc.Queries, groupID, expenseID, parentTitle string, names map[string]string, history []HistoryEntryDTO) ([]HistoryEntryDTO, error) {
	bulkEditRows, err := q.ListGroupBulkEditActivityLogs(ctx, groupID)
	if err != nil {
		return nil, err
	}
	for _, a := range bulkEditRows {
		if !a.AfterJson.Valid || !strings.Contains(a.AfterJson.String, expenseID) {
			continue
		}
		var bs bulkEditAuditState
		if json.Unmarshal([]byte(a.AfterJson.String), &bs) != nil {
			continue
		}
		var matched *bulkEditExpenseItem
		for i := range bs.Expenses {
			if bs.Expenses[i].ExpenseID == expenseID {
				matched = &bs.Expenses[i]
				break
			}
		}
		if matched == nil {
			continue
		}
		actorName := expenseMemberName(names, a.ActorUserID)
		expTitle := expenseBulkTitle(matched.Title, parentTitle)
		changesSummary := strings.TrimSpace(bs.ChangesSummary)
		if changesSummary == "" {
			changesSummary = "Updated metadata"
		}
		history = append(history, HistoryEntryDTO{
			ID:          "bulk-edit-" + a.ID + "-" + expenseID,
			Event:       "edited",
			Summary:     fmt.Sprintf("%s edited %s", actorName, expTitle),
			Detail:      fmt.Sprintf("%s (bulk edit of %d expenses)", changesSummary, bs.Count),
			ActorUserID: a.ActorUserID,
			ActorName:   actorName,
			CreatedAt:   a.CreatedAt,
		})
	}
	return history, nil
}

func loadExpenseReceiptAttachments(ctx context.Context, q *sqlc.Queries, expenseID, receiptURI string) ([]ReceiptAttachmentDTO, error) {
	attRows, err := q.ListExpenseAttachments(ctx, expenseID)
	if err != nil {
		return nil, err
	}
	receiptAttachments := make([]ReceiptAttachmentDTO, 0, len(attRows))
	for _, row := range attRows {
		attID := row.AttachmentID
		if attID == "" {
			if parsedID, parseErr := storage.ParseLocalURI(row.AttachmentUri); parseErr == nil {
				attID = parsedID
			}
		}
		if attID == "" {
			continue
		}
		ct := row.ContentType
		if ct == "" {
			ct = storage.ContentTypeForExt(attID)
		}
		receiptAttachments = append(receiptAttachments, ReceiptAttachmentDTO{
			AttachmentID: attID, ReceiptURI: row.AttachmentUri, PreviewURL: "/api/attachments/" + attID,
			ContentType: ct, SizeBytes: row.SizeBytes,
		})
	}
	if len(receiptAttachments) == 0 && receiptURI != "" {
		if attID, parseErr := storage.ParseLocalURI(receiptURI); parseErr == nil {
			receiptAttachments = append(receiptAttachments, ReceiptAttachmentDTO{
				AttachmentID: attID, ReceiptURI: receiptURI, PreviewURL: "/api/attachments/" + attID,
				ContentType: storage.ContentTypeForExt(attID),
			})
		}
	}
	return receiptAttachments, nil
}

func (s *server) loadExpenseDetailTx(ctx context.Context, q *sqlc.Queries, groupID, expenseID, callerID string) (ExpenseDetailDTO, error) {
	raw, err := loadExpenseDetailRawTx(ctx, q, groupID, expenseID)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}
	exp := raw.exp

	cpByID := make(map[string]sqlc.UserCheckpoint, len(raw.cpRows))
	for _, cp := range raw.cpRows {
		cpByID[cp.ID] = cp
	}
	var latestCallerCP *UserCheckpointDTO
	for _, cp := range raw.cpRows {
		if cp.UserID != callerID {
			continue
		}
		dto := checkpointToDTO(cp)
		latestCallerCP = &dto
		break
	}
	settledRefundIDs := make(map[string]bool, len(raw.refundSnaps))
	for _, rs := range raw.refundSnaps {
		settledRefundIDs[rs.RefundID] = true
	}

	parts := buildExpenseSplitsAndItems(raw)
	parentTitle := expenseDisplayTitle(exp.Payee, exp.Description)
	refunds := make([]RefundDTO, 0, len(raw.expRefundRows))
	for _, r := range raw.expRefundRows {
		if r.DeletedAt.Valid {
			continue
		}
		refunds = append(refunds, refundToDTO(r, parentTitle, parts.itemNames, raw.members.Names, callerID, latestCallerCP, settledRefundIDs[r.ID]))
	}

	expReactionsRaw, comments := buildExpenseReactionsAndComments(expenseID, callerID, raw)
	_, callerIsParticipant := parts.participantIDs[callerID]

	latestCallerSnap, settledUsers, history := buildExpenseSnapshotHistory(raw, callerID, parts.participantIDs, callerIsParticipant)
	adjs, openCallerAdj, settlementStatus, settledNames, openNames := buildExpenseAdjustmentsAndStatus(raw, callerID, parts.participantIDs, settledUsers, cpByID)
	history, scan := appendExpenseActivityHistory(raw, history)

	expCategory := strings.TrimSpace(exp.Category)
	if expCategory == "" {
		expCategory = ledger.DefaultFallbackCategory
	}
	origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
		exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
	)
	expTags := parseTagsJSON(exp.TagsJson)
	expMeta := parseMetadataJSON(exp.MetadataJson)

	history = appendSynthesizedImportHistory(raw, parts, expCategory, parentTitle, origAmt, origCurr, fxRate, fxRateDate, fxSource, expTags, expMeta, scan, history)
	if history, err = appendBulkRecurringHistory(ctx, q, groupID, expenseID, parentTitle, raw.members.Names, history); err != nil {
		return ExpenseDetailDTO{}, err
	}
	if history, err = appendBulkEditHistory(ctx, q, groupID, expenseID, parentTitle, raw.members.Names, history); err != nil {
		return ExpenseDetailDTO{}, err
	}

	slices.SortFunc(history, func(a, b HistoryEntryDTO) int {
		if c := strings.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		pa, pb := eventSortPriority(a.Event), eventSortPriority(b.Event)
		if pa < pb {
			return -1
		}
		if pa > pb {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	domExp := expenseModelToDomain(exp, raw.splitRows)
	var receiptURI, deletedAt, recurringRuleID string
	if exp.ReceiptUri.Valid {
		receiptURI = exp.ReceiptUri.String
	}
	if exp.DeletedAt.Valid {
		deletedAt = exp.DeletedAt.String
	}
	if exp.RecurringRuleID.Valid {
		recurringRuleID = exp.RecurringRuleID.String
	}

	receiptAttachments, err := loadExpenseReceiptAttachments(ctx, q, exp.ID, receiptURI)
	if err != nil {
		return ExpenseDetailDTO{}, err
	}

	var canonicalCat func(string) string
	if grp, err := q.GetGroupByID(ctx, groupID); err == nil {
		canonicalCat = makeCanonicalCategoryFn(parseGroupCategoriesJSON(grp.CategoriesJson))
	}
	catAlloc := allocateExpenseCategoriesWithLog(exp, raw.itemRows, canonicalCat)
	categoryBreakdown := categorySlicesToDTO(catAlloc, expCategory)

	return ExpenseDetailDTO{
		ID: exp.ID, GroupID: exp.GroupID, Payee: exp.Payee, Description: exp.Description, Icon: exp.Icon,
		Category: expCategory, CategoryBreakdown: categoryBreakdown,
		Tags: parseTagsJSON(exp.TagsJson), Metadata: parseMetadataJSON(exp.MetadataJson),
		ExpenseDate: exp.ExpenseDate, AmountMinor: exp.AmountMinor, Currency: exp.Currency,
		OriginalAmountMinor: origAmt, OriginalCurrency: origCurr, FXRate: fxRate, FXRateDate: fxRateDate, FXSource: fxSource,
		PaidByUserID: exp.PaidByUserID, PaidByName: raw.members.Names[exp.PaidByUserID], SplitMode: exp.SplitMode,
		TaxMinor: exp.TaxMinor, TipMinor: exp.TipMinor,
		ReceiptURI: receiptURI, ReceiptAttachments: receiptAttachments, DeletedAt: deletedAt,
		CreatedBy: exp.CreatedBy, CreatedAt: exp.CreatedAt, UpdatedAt: exp.UpdatedAt,
		UserNetMinor: ledger.ExpenseUserNet(domExp, callerID),
		Splits:       parts.splits, Items: parts.items, Comments: comments,
		Reactions:      groupReactions(expReactionsRaw, raw.members.Names, callerID),
		LatestSnapshot: latestCallerSnap, CallerIsParticipant: callerIsParticipant,
		SettlementStatus: settlementStatus, SettledParticipantNames: settledNames, OpenParticipantNames: openNames,
		OpenAdjustment: openCallerAdj, Adjustments: adjs,
		Refunds: refunds, RefundableItems: parts.refundableItems,
		History: history, RecurringRuleID: recurringRuleID,
	}, nil
}
