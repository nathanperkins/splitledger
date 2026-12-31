package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

type validatedExpenseUpdate struct {
	members            groupMembersData
	existingSplits     []sqlc.ExpenseSplit
	existingItems      []sqlc.ExpenseItem
	existingCategory   string
	existingTags       []string
	existingMeta       map[string]string
	payee              string
	desc               string
	expDate            string
	icon               string
	category           string
	tags               []string
	metadata           map[string]string
	currency           string
	paidBy             string
	receiptURI         sql.NullString
	nextAttURIs        []string
	attachmentsChanged bool
	mode               string
	splitRes           ledger.SplitResult
	dtoItems           []ExpenseItemDTO
	taxMinor           int64
	tipMinor           int64
	itemsReplaced      bool
	nextFingerprint    sql.NullString
	isNoOp             bool
	receiptOnly        bool
	beforeState        expenseAuditState
}

func (s *server) validateExpenseUpdateTx(
	ctx context.Context,
	q *sqlc.Queries,
	group sqlc.Group,
	existing sqlc.Expense,
	fields expenseEditFieldsBody,
	fxUpdate *resolvedFX,
	metaPatch *metadataPatch,
	tagsPatch *tagPatch,
) (validatedExpenseUpdate, error) {
	if existing.DeletedAt.Valid {
		return validatedExpenseUpdate{}, huma.Error409Conflict("cannot edit a deleted expense")
	}

	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return validatedExpenseUpdate{}, err
	}
	existingSplits, err := q.ListExpenseSplits(ctx, existing.ID)
	if err != nil {
		return validatedExpenseUpdate{}, err
	}
	existingItems, err := q.ListExpenseItems(ctx, existing.ID)
	if err != nil {
		return validatedExpenseUpdate{}, err
	}

	rawPayee := existing.Payee
	if fields.Payee != nil {
		rawPayee = *fields.Payee
	}
	rawDesc := existing.Description
	if fields.Description != nil {
		rawDesc = *fields.Description
	}
	payee, desc, err := validatePayeeAndDescription(rawPayee, rawDesc)
	if err != nil {
		return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
	}

	expDate := existing.ExpenseDate
	if fields.ExpenseDate != nil {
		parsed, err := validateISODate(*fields.ExpenseDate)
		if err != nil {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
		}
		expDate = parsed
	}

	icon := existing.Icon
	if fields.Icon != nil {
		icon = strings.TrimSpace(*fields.Icon)
	}

	existingCategory := strings.TrimSpace(existing.Category)
	if existingCategory == "" {
		existingCategory = ledger.DefaultFallbackCategory
	}
	groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
	category, err := resolvePatchedCategory(fields.Category, existingCategory, groupCats)
	if err != nil {
		return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
	}

	existingTags := parseTagsJSON(existing.TagsJson)
	tags := existingTags
	if fields.Tags != nil {
		validatedTags, err := validateTags(fields.Tags)
		if err != nil {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
		}
		tags = validatedTags
	} else if tagsPatch != nil && (len(tagsPatch.add) > 0 || len(tagsPatch.remove) > 0) {
		mergedTags, err := applyTagPatch(tags, tagsPatch, "expense")
		if err != nil {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
		}
		tags = mergedTags
	}

	existingMeta := parseMetadataJSON(existing.MetadataJson)
	metadata := existingMeta
	if fields.Metadata != nil {
		validatedMeta, err := validateMetadata(fields.Metadata)
		if err != nil {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
		}
		metadata = validatedMeta
	} else if metaPatch != nil && (len(metaPatch.set) > 0 || len(metaPatch.remove) > 0) {
		mergedMeta, err := applyMetadataPatch(metadata, metaPatch)
		if err != nil {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
		}
		metadata = mergedMeta
	}

	currency, err := validateCurrencyPtr(fields.Currency, existing.Currency)
	if err != nil {
		return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
	}
	patchAmountMinor := fields.AmountMinor
	patchExactMinor := fields.ExactMinor
	if fxUpdate != nil {
		currency = fxUpdate.canonicalCurrency
		if fxUpdate.isForeign {
			effMode := existing.SplitMode
			if fields.SplitMode != nil && strings.TrimSpace(*fields.SplitMode) != "" {
				effMode = strings.TrimSpace(*fields.SplitMode)
			}
			if effMode == string(ledger.SplitItemized) {
				return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + fxUpdate.canonicalCurrency)
			}
			canon := fxUpdate.canonicalAmountMinor
			patchAmountMinor = &canon
			convertedExact, convErr := resolveExactSplitsForFX(patchExactMinor, *fxUpdate)
			if convErr != nil {
				return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(convErr.Error())
			}
			patchExactMinor = convertedExact
		}
	}

	paidBy := existing.PaidByUserID
	if fields.PaidByUserID != nil {
		p := strings.TrimSpace(*fields.PaidByUserID)
		if _, ok := members.Set[p]; !ok {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
		}
		paidBy = p
	}

	existingAttRows, err := q.ListExpenseAttachments(ctx, existing.ID)
	if err != nil {
		return validatedExpenseUpdate{}, err
	}
	existingAttURIs := make([]string, 0, len(existingAttRows))
	for _, r := range existingAttRows {
		existingAttURIs = append(existingAttURIs, r.AttachmentUri)
	}
	if len(existingAttURIs) == 0 && existing.ReceiptUri.Valid && strings.TrimSpace(existing.ReceiptUri.String) != "" {
		existingAttURIs = []string{strings.TrimSpace(existing.ReceiptUri.String)}
	}

	receiptURI := existing.ReceiptUri
	nextAttURIs := existingAttURIs
	attachmentsChanged := false
	if fields.ReceiptURIs != nil {
		resolved, err := resolveExpenseReceiptURIs("", fields.ReceiptURIs, true)
		if err != nil {
			return validatedExpenseUpdate{}, err
		}
		for _, u := range resolved {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, existing.ID); err != nil {
				return validatedExpenseUpdate{}, err
			}
		}
		nextAttURIs = resolved
		if len(resolved) == 0 {
			receiptURI = sql.NullString{}
		} else {
			receiptURI = sql.NullString{String: resolved[0], Valid: true}
		}
		attachmentsChanged = !slices.Equal(existingAttURIs, nextAttURIs)
	} else if fields.ReceiptURI != nil {
		rawURI := strings.TrimSpace(*fields.ReceiptURI)
		if rawURI == "" {
			receiptURI = sql.NullString{}
			nextAttURIs = nil
		} else {
			if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, rawURI, existing.ID); err != nil {
				return validatedExpenseUpdate{}, err
			}
			receiptURI = sql.NullString{String: rawURI, Valid: true}
			nextAttURIs = []string{rawURI}
		}
		attachmentsChanged = !slices.Equal(existingAttURIs, nextAttURIs)
	}

	mode, splitRes, dtoItems, taxMinor, tipMinor, itemsReplaced, err := computeSplitsForPatch(
		existing, existingSplits, existingItems, members, splitPatchParams{
			AmountMinor:  patchAmountMinor,
			PaidByUserID: fields.PaidByUserID,
			SplitMode:    fields.SplitMode,
			Participants: fields.Participants,
			ExactMinor:   patchExactMinor,
			Percents:     fields.Percents,
			Shares:       fields.Shares,
			Items:        fields.Items,
			TaxMinor:     fields.TaxMinor,
			TipMinor:     fields.TipMinor,
		},
	)
	if err != nil {
		return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
	}

	if itemsReplaced && len(dtoItems) > 0 {
		existingItemsByID := make(map[string]sqlc.ExpenseItem, len(existingItems))
		for _, it := range existingItems {
			existingItemsByID[it.ID] = it
		}
		dtoItems, err = normalizeExpenseItemCategories(dtoItems, existingItemsByID, category, groupCats)
		if err != nil {
			return validatedExpenseUpdate{}, huma.Error422UnprocessableEntity(err.Error())
		}
	}

	nextFingerprint := nullableFingerprint(expDate, splitRes.TotalMinor, expenseMatchKey(payee, desc))
	fxUnchanged := true
	if fxUpdate != nil {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxUpdate.dbColumns()
		fxUnchanged = currency == existing.Currency &&
			nullInt64Equal(existing.OriginalAmountMinor, origAmt) &&
			nullStringEqual(existing.OriginalCurrency, origCurr) &&
			nullStringEqual(existing.FxRate, fxRate) &&
			nullStringEqual(existing.FxRateDate, fxRateDate) &&
			existing.FxSource == fxSource
	}
	metaUnchanged := payee == existing.Payee &&
		desc == existing.Description &&
		icon == existing.Icon &&
		category == existingCategory &&
		stringSetsEqual(existingTags, tags) &&
		maps.Equal(existingMeta, metadata) &&
		expDate == existing.ExpenseDate &&
		splitRes.TotalMinor == existing.AmountMinor &&
		currency == existing.Currency &&
		fxUnchanged &&
		paidBy == existing.PaidByUserID &&
		mode == existing.SplitMode &&
		expenseSplitsEqual(existingSplits, splitRes.Shares) &&
		taxMinor == existing.TaxMinor &&
		tipMinor == existing.TipMinor &&
		(!itemsReplaced || expenseItemsEqual(existingItems, dtoItems)) &&
		nullStringEqual(existing.ImportFingerprint, nextFingerprint)
	receiptUnchanged := nullStringEqual(existing.ReceiptUri, receiptURI) && !attachmentsChanged
	isNoOp := metaUnchanged && receiptUnchanged
	receiptOnly := metaUnchanged && !receiptUnchanged

	if !isNoOp {
		// Protect active refunds against lowering expense total below the refunded sum,
		// and protect items-mode refunds against losing referenced items, lowering
		// quantity below already-refunded amounts, or switching away from itemized mode.
		switchingOffItemized := existing.SplitMode == string(ledger.SplitItemized) && mode != string(ledger.SplitItemized)
		amountChanged := splitRes.TotalMinor != existing.AmountMinor
		if switchingOffItemized || itemsReplaced || amountChanged {
			expRefunds, err := q.ListExpenseRefunds(ctx, sqlc.ListExpenseRefundsParams{
				GroupID:   group.ID,
				ExpenseID: existing.ID,
			})
			if err != nil {
				return validatedExpenseUpdate{}, err
			}
			if amountChanged {
				refundedBig := computeActiveRefundedBig(expRefunds, "")
				if big.NewInt(splitRes.TotalMinor).Cmp(refundedBig) < 0 {
					refundedLabel := refundedBig.String() + " minor units"
					if refundedBig.IsInt64() {
						refundedLabel = ledger.FormatMinorCurrency(refundedBig.Int64(), currency)
					}
					return validatedExpenseUpdate{}, huma.Error409Conflict(fmt.Sprintf(
						"cannot reduce expense amount to %s: %s is already refunded",
						ledger.FormatMinorCurrency(splitRes.TotalMinor, currency),
						refundedLabel,
					))
				}
			}
			if switchingOffItemized || itemsReplaced {
				hasActiveItemRefund := false
				priorItemQty := make(map[string]int)
				priorItemMinor := make(map[string]int64)
				for _, r := range expRefunds {
					if r.DeletedAt.Valid || r.Mode != string(ledger.RefundItems) {
						continue
					}
					hasActiveItemRefund = true
					for _, sel := range parseRefundItemsJSON(r.RefundedItemsJson) {
						priorItemQty[sel.ExpenseItemID] += sel.Quantity
						priorItemMinor[sel.ExpenseItemID] += sel.AmountMinor
					}
				}
				if hasActiveItemRefund {
					if switchingOffItemized {
						return validatedExpenseUpdate{}, huma.Error409Conflict("cannot switch split_mode away from itemized while active item refunds exist")
					}
					newItemByID := make(map[string]ExpenseItemDTO, len(dtoItems))
					for _, it := range dtoItems {
						newItemByID[it.ID] = it
					}
					for _, oldIt := range existingItems {
						refundedQty := priorItemQty[oldIt.ID]
						if refundedQty == 0 {
							continue
						}
						newIt, ok := newItemByID[oldIt.ID]
						if !ok {
							return validatedExpenseUpdate{}, huma.Error409Conflict(fmt.Sprintf("cannot delete item %q while %d unit(s) are refunded", oldIt.Name, refundedQty))
						}
						if ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(newIt.AllocationMode))) == ledger.ItemAllocationProportional {
							return validatedExpenseUpdate{}, huma.Error409Conflict(fmt.Sprintf("cannot change item %q to proportional while %d unit(s) are refunded", oldIt.Name, refundedQty))
						}
						if newIt.Quantity < refundedQty {
							return validatedExpenseUpdate{}, huma.Error409Conflict(fmt.Sprintf("cannot reduce quantity of %q to %d: %d unit(s) are already refunded", oldIt.Name, newIt.Quantity, refundedQty))
						}
						refundedMinor := priorItemMinor[oldIt.ID]
						if newIt.AmountMinor < refundedMinor && newIt.AmountMinor < oldIt.AmountMinor {
							return validatedExpenseUpdate{}, huma.Error409Conflict(fmt.Sprintf("cannot reduce amount of %q to %s: %s is already refunded", oldIt.Name, ledger.FormatMinorCurrency(newIt.AmountMinor, currency), ledger.FormatMinorCurrency(refundedMinor, currency)))
						}
					}
				}
			}
		}
	}

	beforeOwed := make(map[string]int64, len(existingSplits))
	for _, sp := range existingSplits {
		beforeOwed[sp.UserID] = sp.OwedMinor
	}
	beforeOrigAmt, beforeOrigCurr, beforeFXRate, beforeFXDate, beforeFXSrc := fxFieldsFromSQL(
		existing.OriginalAmountMinor, existing.OriginalCurrency, existing.FxRate, existing.FxRateDate, existing.FxSource,
	)
	beforeState := expenseAuditState{
		Payee:               existing.Payee,
		Description:         existing.Description,
		Icon:                existing.Icon,
		ExpenseDate:         existing.ExpenseDate,
		AmountMinor:         existing.AmountMinor,
		Currency:            existing.Currency,
		OriginalAmountMinor: beforeOrigAmt,
		OriginalCurrency:    beforeOrigCurr,
		FXRate:              beforeFXRate,
		FXRateDate:          beforeFXDate,
		FXSource:            beforeFXSrc,
		PaidByUserID:        existing.PaidByUserID,
		SplitMode:           existing.SplitMode,
		Splits:              beforeOwed,
		TaxMinor:            existing.TaxMinor,
		TipMinor:            existing.TipMinor,
		Items:               expenseItemsSQLToAudit(existingItems),
		Category:            existingCategory,
		Tags:                existingTags,
		Metadata:            existingMeta,
		ReceiptURI:          existing.ReceiptUri.String,
		ReceiptCount:        len(existingAttURIs),
	}

	return validatedExpenseUpdate{
		members:            members,
		existingSplits:     existingSplits,
		existingItems:      existingItems,
		existingCategory:   existingCategory,
		existingTags:       existingTags,
		existingMeta:       existingMeta,
		payee:              payee,
		desc:               desc,
		expDate:            expDate,
		icon:               icon,
		category:           category,
		tags:               tags,
		metadata:           metadata,
		currency:           currency,
		paidBy:             paidBy,
		receiptURI:         receiptURI,
		nextAttURIs:        nextAttURIs,
		attachmentsChanged: attachmentsChanged,
		mode:               mode,
		splitRes:           splitRes,
		dtoItems:           dtoItems,
		taxMinor:           taxMinor,
		tipMinor:           tipMinor,
		itemsReplaced:      itemsReplaced,
		nextFingerprint:    nextFingerprint,
		isNoOp:             isNoOp,
		receiptOnly:        receiptOnly,
		beforeState:        beforeState,
	}, nil
}

func (s *server) applyExpenseUpdateTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	existing sqlc.Expense,
	fields expenseEditFieldsBody,
	summarySuffix string,
	fxUpdate *resolvedFX,
	skipActivityLog bool,
	metaPatch *metadataPatch,
	tagsPatch *tagPatch,
) (expenseUpdateResult, error) {
	v, err := s.validateExpenseUpdateTx(ctx, q, group, existing, fields, fxUpdate, metaPatch, tagsPatch)
	if err != nil {
		return expenseUpdateResult{}, err
	}
	if v.isNoOp {
		detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, existing.ID, caller.ID)
		if err != nil {
			return expenseUpdateResult{}, err
		}
		return expenseUpdateResult{
			Detail:  detail,
			Updated: existing,
			NoOp:    true,
		}, nil
	}

	members := v.members
	payee, desc, expDate, icon, category := v.payee, v.desc, v.expDate, v.icon, v.category
	tags, metadata, currency, paidBy := v.tags, v.metadata, v.currency, v.paidBy
	receiptURI, nextAttURIs, attachmentsChanged := v.receiptURI, v.nextAttURIs, v.attachmentsChanged
	mode, splitRes, dtoItems, taxMinor, tipMinor, itemsReplaced := v.mode, v.splitRes, v.dtoItems, v.taxMinor, v.tipMinor, v.itemsReplaced
	nextFingerprint := v.nextFingerprint
	beforeItems := v.beforeState.Items
	beforeState := v.beforeState

	now := db.NowRFC3339()
	updated, err := q.UpdateExpense(ctx, sqlc.UpdateExpenseParams{
		Payee:             payee,
		Description:       desc,
		Icon:              icon,
		Category:          category,
		TagsJson:          marshalJSONString(tags, "[]"),
		MetadataJson:      marshalJSONString(metadata, "{}"),
		ExpenseDate:       expDate,
		AmountMinor:       splitRes.TotalMinor,
		Currency:          currency,
		PaidByUserID:      paidBy,
		SplitMode:         mode,
		TaxMinor:          taxMinor,
		TipMinor:          tipMinor,
		ReceiptUri:        receiptURI,
		ImportFingerprint: nextFingerprint,
		UpdatedAt:         now,
		ID:                existing.ID,
		GroupID:           group.ID,
	})
	if err != nil {
		if isSQLiteUniqueConstraintError(err) {
			return expenseUpdateResult{}, huma.Error409Conflict("receipt_uri is already attached to another expense")
		}
		return expenseUpdateResult{}, err
	}
	if attachmentsChanged {
		if err := syncExpenseAttachmentsTx(ctx, q, existing.ID, nextAttURIs, now); err != nil {
			return expenseUpdateResult{}, err
		}
	}
	if fxUpdate != nil {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxUpdate.dbColumns()
		updated, err = q.SetExpenseFX(ctx, sqlc.SetExpenseFXParams{
			Currency:            fxUpdate.canonicalCurrency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FxRate:              fxRate,
			FxRateDate:          fxRateDate,
			FxSource:            fxSource,
			UpdatedAt:           now,
			ID:                  existing.ID,
			GroupID:             group.ID,
		})
		if err != nil {
			return expenseUpdateResult{}, err
		}
	}

	if err := q.DeleteExpenseSplits(ctx, existing.ID); err != nil {
		return expenseUpdateResult{}, err
	}
	for _, sh := range splitRes.Shares {
		if err := q.InsertExpenseSplit(ctx, sqlc.InsertExpenseSplitParams{
			ID:         db.NewID(),
			ExpenseID:  existing.ID,
			UserID:     sh.UserID,
			OwedMinor:  sh.OwedMinor,
			ShareValue: sh.ShareValue,
		}); err != nil {
			return expenseUpdateResult{}, err
		}
	}

	if itemsReplaced {
		if err := q.DeleteExpenseItems(ctx, existing.ID); err != nil {
			return expenseUpdateResult{}, err
		}
		for _, it := range dtoItems {
			if err := q.InsertExpenseItem(ctx, sqlc.InsertExpenseItemParams{
				ID:                  it.ID,
				ExpenseID:           existing.ID,
				Name:                it.Name,
				AmountMinor:         it.AmountMinor,
				Quantity:            int64(it.Quantity),
				AssignedUserIdsJson: marshalJSONString(it.AssignedUserIDs, "[]"),
				Category:            it.Category,
				AllocationMode:      string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
			}); err != nil {
				return expenseUpdateResult{}, err
			}
		}
	}

	adjDelta, adjDetail, err := s.reconcileAdjustmentsTx(
		ctx, q, group.ID, updated, splitRes.OwedByUser, caller.ID, ledger.AdjustmentEdit, members.Names, now,
	)
	if err != nil {
		return expenseUpdateResult{}, err
	}

	afterOrigAmt, afterOrigCurr, afterFXRate, afterFXDate, afterFXSrc := fxFieldsFromSQL(
		updated.OriginalAmountMinor, updated.OriginalCurrency, updated.FxRate, updated.FxRateDate, updated.FxSource,
	)
	fxChanged := existing.OriginalAmountMinor != updated.OriginalAmountMinor ||
		existing.OriginalCurrency != updated.OriginalCurrency ||
		existing.FxRate != updated.FxRate ||
		existing.FxSource != updated.FxSource

	title := expenseDisplayTitle(payee, desc)
	summary := fmt.Sprintf("%s edited %s", caller.Name, title)
	if existing.AmountMinor != updated.AmountMinor {
		summary = fmt.Sprintf("%s edited %s (%s → %s)",
			caller.Name, title, ledger.FormatMinorCurrency(existing.AmountMinor, existing.Currency), ledger.FormatMinorCurrency(updated.AmountMinor, updated.Currency))
	}
	if fxChanged {
		if afterOrigAmt != nil && afterOrigCurr != "" {
			if afterFXRate != "" {
				summary += fmt.Sprintf(" [FX %s @ %s]", ledger.FormatMinorCurrency(*afterOrigAmt, afterOrigCurr), afterFXRate)
			} else {
				summary += fmt.Sprintf(" [FX %s]", ledger.FormatMinorCurrency(*afterOrigAmt, afterOrigCurr))
			}
		} else {
			summary += " [FX cleared]"
		}
	}
	if summarySuffix != "" {
		summary += summarySuffix
	}
	pushBody := summary
	if adjDelta != 0 || adjDetail != "" {
		pushBody = fmt.Sprintf("%s — post-settlement adjustment above the settlement line", summary)
	}
	afterItems := beforeItems
	if itemsReplaced {
		afterItems = expenseItemsDTOToAudit(dtoItems)
	}
	afterState := expenseAuditState{
		Payee:               updated.Payee,
		Description:         updated.Description,
		Icon:                updated.Icon,
		ExpenseDate:         updated.ExpenseDate,
		AmountMinor:         updated.AmountMinor,
		Currency:            updated.Currency,
		OriginalAmountMinor: afterOrigAmt,
		OriginalCurrency:    afterOrigCurr,
		FXRate:              afterFXRate,
		FXRateDate:          afterFXDate,
		FXSource:            afterFXSrc,
		PaidByUserID:        updated.PaidByUserID,
		SplitMode:           updated.SplitMode,
		Splits:              splitRes.OwedByUser,
		TaxMinor:            updated.TaxMinor,
		TipMinor:            updated.TipMinor,
		Items:               afterItems,
		Category:            updated.Category,
		Tags:                tags,
		Metadata:            metadata,
		ReceiptURI:          updated.ReceiptUri.String,
		ReceiptCount:        len(nextAttURIs),
		AdjDeltaMinor:       adjDelta,
		AdjDetail:           adjDetail,
	}
	if !skipActivityLog {
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    updated.ID,
			Action:      "edited",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return expenseUpdateResult{}, err
		}
	}

	detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, updated.ID, caller.ID)
	if err != nil {
		return expenseUpdateResult{}, err
	}
	return expenseUpdateResult{
		Detail:      detail,
		Updated:     updated,
		PushBody:    pushBody,
		ReceiptOnly: v.receiptOnly,
		AdjDelta:    adjDelta,
		AdjDetail:   adjDetail,
	}, nil
}

func (s *server) handleUpdateExpense(ctx context.Context, in *patchExpenseInput) (*expenseDetailOutput, error) {
	return s.updateExpenseWithGuard(ctx, in, nil, nil, nil)
}

func (s *server) updateExpenseWithGuard(ctx context.Context, in *patchExpenseInput, guard expenseWindowGuard, metaPatch *metadataPatch, tagsPatch *tagPatch) (*expenseDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	fxPrep, err := s.prepareExpensePatchFX(ctx, in.GroupID, in.ExpenseID, in.Body)
	if err != nil {
		return nil, err
	}

	var (
		res                 expenseUpdateResult
		actorID             string
		groupName           string
		previousExpenseDate string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name
		if fxPrep.fxUpdate != nil {
			txGroupCurr := strings.TrimSpace(group.Currency)
			if txGroupCurr == "" {
				txGroupCurr = ledger.DefaultCurrency
			}
			if txGroupCurr != fxPrep.expectedGroupCurr {
				return huma.Error409Conflict("group currency changed while updating expense; please retry")
			}
		}
		existing, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		previousExpenseDate = existing.ExpenseDate
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, existing.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, existing, spRows); err != nil {
				return err
			}
		}
		if fxPrep.usedExistingOrigAmt &&
			(existing.OriginalAmountMinor.Int64 != fxPrep.existingOrigAmt || existing.OriginalCurrency.String != fxPrep.existingOrigCurr) {
			return huma.Error409Conflict("expense original amount changed while updating; please retry")
		}
		if fxPrep.usedExistingExpDate && existing.ExpenseDate != fxPrep.existingExpDate {
			return huma.Error409Conflict("expense date changed while updating; please retry")
		}
		res, err = s.applyExpenseUpdateTx(ctx, q, caller, group, existing, in.Body, "", fxPrep.fxUpdate, false, metaPatch, tagsPatch)
		return err
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		return nil, mapTxError(err, "update expense failed", "failed to update expense")
	}

	if !res.NoOp {
		s.notifyGroupChanged(in.GroupID)
		if !res.ReceiptOnly {
			s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
				Title: groupName,
				Body:  res.PushBody,
				URL:   expenseURL(in.GroupID, res.Detail.ID),
				Tag:   "expense-" + res.Detail.ID,
			})
			s.checkAndNotifyBudgetThresholds(ctx, in.GroupID, res.Detail.ExpenseDate, previousExpenseDate)
		}
	}

	return &expenseDetailOutput{Body: res.Detail}, nil
}
