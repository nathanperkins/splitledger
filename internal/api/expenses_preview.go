package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type expensePatchFXPrep struct {
	fxUpdate            *resolvedFX
	expectedGroupCurr   string
	usedExistingOrigAmt bool
	existingOrigAmt     int64
	existingOrigCurr    string
	usedExistingExpDate bool
	existingExpDate     string
}

func (s *server) prepareExpensePatchFX(
	ctx context.Context,
	groupID string,
	expenseID string,
	fields expenseEditFieldsBody,
) (expensePatchFXPrep, error) {
	return s.prepareExpensePatchFXMode(ctx, groupID, expenseID, fields, false, nil, nil)
}

func (s *server) prepareExpensePatchFXReadOnly(
	ctx context.Context,
	groupID string,
	expenseID string,
	fields expenseEditFieldsBody,
	guard expenseWindowGuard,
	memo fxRateMemo,
) (expensePatchFXPrep, error) {
	return s.prepareExpensePatchFXMode(ctx, groupID, expenseID, fields, true, guard, memo)
}

func (s *server) prepareExpensePatchFXMode(
	ctx context.Context,
	groupID string,
	expenseID string,
	fields expenseEditFieldsBody,
	readOnly bool,
	guard expenseWindowGuard,
	memo fxRateMemo,
) (expensePatchFXPrep, error) {
	touchesFX := fields.Currency != nil || fields.AmountMinor != nil || fields.FXRate != nil || fields.FXRateDate != nil
	if !touchesFX {
		return expensePatchFXPrep{}, nil
	}

	// Validate explicit currency syntax up front (e.g. rejects "EUR" or "   ").
	if fields.Currency != nil {
		if _, err := ledger.ValidateSupportedCurrency(*fields.Currency); err != nil {
			return expensePatchFXPrep{}, huma.Error422UnprocessableEntity(err.Error())
		}
	}

	var (
		group    sqlc.Group
		existing sqlc.Expense
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, g, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: g.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			spRows, err := q.ListExpenseSplits(ctx, exp.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, g, exp, spRows); err != nil {
				return err
			}
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted expense")
		}
		group = g
		existing = exp
		return nil
	})
	if err != nil {
		return expensePatchFXPrep{}, err
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}

	effDate := existing.ExpenseDate
	usedExistingExpDate := fields.ExpenseDate == nil
	if fields.ExpenseDate != nil {
		parsed, err := validateISODate(*fields.ExpenseDate)
		if err != nil {
			return expensePatchFXPrep{}, huma.Error422UnprocessableEntity(err.Error())
		}
		effDate = parsed
	}

	var inputCurr string
	switch {
	case fields.Currency != nil:
		inputCurr, _ = ledger.ValidateSupportedCurrency(*fields.Currency)
	case (fields.FXRate != nil && strings.TrimSpace(*fields.FXRate) != "") || (fields.FXRateDate != nil && strings.TrimSpace(*fields.FXRateDate) != "" && fields.AmountMinor == nil):
		if existing.OriginalCurrency.Valid && existing.OriginalCurrency.String != groupCurr {
			inputCurr = existing.OriginalCurrency.String
		} else {
			inputCurr = groupCurr
		}
	default:
		// Editing amount_minor without specifying currency edits the canonical group-currency amount
		// and clears any stale FX metadata.
		inputCurr = groupCurr
	}

	var (
		origAmt             int64
		usedExistingOrigAmt bool
	)
	if inputCurr != groupCurr {
		if fields.AmountMinor != nil {
			origAmt = *fields.AmountMinor
		} else if existing.OriginalCurrency.Valid && existing.OriginalCurrency.String == inputCurr && existing.OriginalAmountMinor.Valid {
			origAmt = existing.OriginalAmountMinor.Int64
			usedExistingOrigAmt = true
		} else {
			return expensePatchFXPrep{}, huma.Error422UnprocessableEntity("amount_minor is required when changing expense currency to " + inputCurr)
		}
	} else if fields.AmountMinor != nil {
		origAmt = *fields.AmountMinor
	}

	manualRate := fields.FXRate
	if manualRate == nil && inputCurr != groupCurr && fields.Currency == nil && fields.AmountMinor == nil && fields.FXRateDate != nil &&
		existing.OriginalCurrency.Valid && existing.OriginalCurrency.String == inputCurr && existing.FxSource == fx.SourceManual && existing.FxRate.Valid {
		r := existing.FxRate.String
		manualRate = &r
	}

	fxRes, err := s.resolveFXInputMode(ctx, inputCurr, groupCurr, effDate, origAmt, manualRate, fields.FXRateDate, readOnly, memo)
	if err != nil {
		return expensePatchFXPrep{}, err
	}
	return expensePatchFXPrep{
		fxUpdate:            &fxRes,
		expectedGroupCurr:   groupCurr,
		usedExistingOrigAmt: usedExistingOrigAmt,
		existingOrigAmt:     existing.OriginalAmountMinor.Int64,
		existingOrigCurr:    existing.OriginalCurrency.String,
		usedExistingExpDate: usedExistingExpDate && fxRes.isForeign,
		existingExpDate:     existing.ExpenseDate,
	}, nil
}

func (s *server) handlePreviewEditExpense(ctx context.Context, in *patchExpenseInput) (*editPreviewOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	fxPrep, err := s.prepareExpensePatchFX(ctx, in.GroupID, in.ExpenseID, in.Body)
	if err != nil {
		return nil, err
	}

	var resp EditPreviewResponse
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		if fxPrep.fxUpdate != nil {
			txGroupCurr := strings.TrimSpace(group.Currency)
			if txGroupCurr == "" {
				txGroupCurr = ledger.DefaultCurrency
			}
			if txGroupCurr != fxPrep.expectedGroupCurr {
				return huma.Error409Conflict("group currency changed while previewing edit; please retry")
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
		if existing.DeletedAt.Valid {
			return huma.Error409Conflict("cannot edit a deleted expense")
		}

		mergedPayee := existing.Payee
		if in.Body.Payee != nil {
			mergedPayee = *in.Body.Payee
		}
		mergedDesc := existing.Description
		if in.Body.Description != nil {
			mergedDesc = *in.Body.Description
		}
		if _, _, err := validatePayeeAndDescription(mergedPayee, mergedDesc); err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		if in.Body.ExpenseDate != nil {
			if _, err := validateISODate(*in.Body.ExpenseDate); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if _, err := validateCurrencyPtr(in.Body.Currency, existing.Currency); err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		if in.Body.Category != nil {
			if _, err := resolvePatchedCategory(in.Body.Category, existing.Category, parseGroupCategoriesJSON(group.CategoriesJson)); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if in.Body.Tags != nil {
			if _, err := validateTags(in.Body.Tags); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if in.Body.Metadata != nil {
			if _, err := validateMetadata(in.Body.Metadata); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}
		if in.Body.ReceiptURIs != nil {
			previewURIs, err := resolveExpenseReceiptURIs("", in.Body.ReceiptURIs, true)
			if err != nil {
				return err
			}
			for _, u := range previewURIs {
				if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, u, existing.ID); err != nil {
					return err
				}
			}
		} else if in.Body.ReceiptURI != nil {
			if rawURI := strings.TrimSpace(*in.Body.ReceiptURI); rawURI != "" {
				if err := verifyReceiptURIForGroupTx(ctx, q, group.ID, rawURI, existing.ID); err != nil {
					return err
				}
			}
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		paidBy := existing.PaidByUserID
		if in.Body.PaidByUserID != nil {
			paidBy = strings.TrimSpace(*in.Body.PaidByUserID)
			if _, ok := members.Set[paidBy]; !ok {
				return huma.Error422UnprocessableEntity("paid_by_user_id must be a group member")
			}
		}

		existingSplits, err := q.ListExpenseSplits(ctx, existing.ID)
		if err != nil {
			return err
		}
		existingItems, err := q.ListExpenseItems(ctx, existing.ID)
		if err != nil {
			return err
		}

		patchAmountMinor := in.Body.AmountMinor
		patchExactMinor := in.Body.ExactMinor
		if fxPrep.fxUpdate != nil && fxPrep.fxUpdate.isForeign {
			effMode := existing.SplitMode
			if in.Body.SplitMode != nil && strings.TrimSpace(*in.Body.SplitMode) != "" {
				effMode = strings.TrimSpace(*in.Body.SplitMode)
			}
			if effMode == string(ledger.SplitItemized) {
				return huma.Error422UnprocessableEntity("foreign-currency itemized expenses are not supported; enter line items in " + fxPrep.fxUpdate.canonicalCurrency)
			}
			canon := fxPrep.fxUpdate.canonicalAmountMinor
			patchAmountMinor = &canon
			convertedExact, convErr := resolveExactSplitsForFX(patchExactMinor, *fxPrep.fxUpdate)
			if convErr != nil {
				return huma.Error422UnprocessableEntity(convErr.Error())
			}
			patchExactMinor = convertedExact
		}

		_, splitRes, dtoItems, _, _, itemsReplaced, err := computeSplitsForPatch(existing, existingSplits, existingItems, members, splitPatchParams{
			AmountMinor:  patchAmountMinor,
			PaidByUserID: in.Body.PaidByUserID,
			SplitMode:    in.Body.SplitMode,
			Participants: in.Body.Participants,
			ExactMinor:   patchExactMinor,
			Percents:     in.Body.Percents,
			Shares:       in.Body.Shares,
			Items:        in.Body.Items,
			TaxMinor:     in.Body.TaxMinor,
			TipMinor:     in.Body.TipMinor,
		})
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}
		if itemsReplaced && len(dtoItems) > 0 {
			groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
			parentCat, err := resolvePatchedCategory(in.Body.Category, existing.Category, groupCats)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			existingItemsByID := make(map[string]sqlc.ExpenseItem, len(existingItems))
			for _, it := range existingItems {
				existingItemsByID[it.ID] = it
			}
			if _, err := normalizeExpenseItemCategories(dtoItems, existingItemsByID, parentCat, groupCats); err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
		}

		updatedSplitsDTO := make([]ExpenseSplitDTO, 0, len(splitRes.Shares))
		for _, sh := range splitRes.Shares {
			updatedSplitsDTO = append(updatedSplitsDTO, ExpenseSplitDTO{
				UserID:     sh.UserID,
				UserName:   members.Names[sh.UserID],
				OwedMinor:  sh.OwedMinor,
				ShareValue: sh.ShareValue,
			})
		}

		snaps, err := q.ListLatestSnapshotsForExpense(ctx, sqlc.ListLatestSnapshotsForExpenseParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return err
		}
		openAdjs, err := q.ListOpenAdjustmentsForExpense(ctx, sqlc.ListOpenAdjustmentsForExpenseParams{
			GroupID:   group.ID,
			ExpenseID: existing.ID,
		})
		if err != nil {
			return err
		}
		hasOpenAdj := make(map[string]bool, len(openAdjs))
		for _, adj := range openAdjs {
			hasOpenAdj[adj.AffectedUserID] = true
		}

		previewExp := ledger.Expense{
			ID:           existing.ID,
			AmountMinor:  splitRes.TotalMinor,
			PaidByUserID: paidBy,
			OwedByUser:   splitRes.OwedByUser,
			Deleted:      false,
		}

		previews := []EditPreviewDTO{}
		var callerPreview *EditPreviewDTO
		for _, snap := range snaps {
			updatedNet := ledger.ExpenseUserNet(previewExp, snap.UserID)
			delta := updatedNet - snap.UserNetMinor
			if delta == 0 && !hasOpenAdj[snap.UserID] {
				continue
			}
			dto := EditPreviewDTO{
				AffectedUserID:             snap.UserID,
				AffectedUserName:           members.Names[snap.UserID],
				BaselineCheckpointID:       snap.UserCheckpointID,
				BaselineCheckpointLabel:    checkpointLabel(int(snap.CheckpointSeq)),
				BaselineSettledDate:        snap.CheckpointSettledDate,
				AlreadySettledTotalMinor:   snap.TotalMinor,
				AlreadySettledUserNetMinor: snap.UserNetMinor,
				UpdatedTotalMinor:          splitRes.TotalMinor,
				UpdatedUserNetMinor:        updatedNet,
				WillSettleNextDeltaMinor:   delta,
				CreatesOrUpdatesAdjustment: delta != 0,
				RemovesExistingAdjustment:  delta == 0 && hasOpenAdj[snap.UserID],
			}
			previews = append(previews, dto)
			if snap.UserID == caller.ID {
				cp := dto
				callerPreview = &cp
			}
		}

		resp = EditPreviewResponse{
			UpdatedAmountMinor: splitRes.TotalMinor,
			UpdatedSplits:      updatedSplitsDTO,
			Previews:           previews,
			CallerPreview:      callerPreview,
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "preview edit failed", "failed to preview edit")
	}

	return &editPreviewOutput{Body: resp}, nil
}

type expenseUpdateResult struct {
	Detail      ExpenseDetailDTO
	Updated     sqlc.Expense
	PushBody    string
	NoOp        bool
	ReceiptOnly bool
	AdjDelta    int64
	AdjDetail   string
}

func nullInt64Equal(a, b sql.NullInt64) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Int64 == b.Int64)
}

func nullStringEqual(a, b sql.NullString) bool {
	return a.Valid == b.Valid && (!a.Valid || a.String == b.String)
}

func stringSetsEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	sa = slices.Compact(sa)
	sb = slices.Compact(sb)
	return slices.Equal(sa, sb)
}

func expenseSplitsEqual(existing []sqlc.ExpenseSplit, next []ledger.SplitShare) bool {
	if len(existing) != len(next) {
		return false
	}
	byUser := make(map[string]sqlc.ExpenseSplit, len(existing))
	for _, sp := range existing {
		byUser[sp.UserID] = sp
	}
	if len(byUser) != len(existing) {
		return false
	}
	for _, sh := range next {
		prev, ok := byUser[sh.UserID]
		if !ok || prev.OwedMinor != sh.OwedMinor || prev.ShareValue != sh.ShareValue {
			return false
		}
	}
	return true
}

func expenseItemsEqual(existing []sqlc.ExpenseItem, next []ExpenseItemDTO) bool {
	if len(existing) != len(next) {
		return false
	}
	for i := range existing {
		oldIt := existing[i]
		newIt := next[i]
		oldMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(oldIt.AllocationMode)))
		newMode := ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(newIt.AllocationMode)))
		if oldIt.ID != newIt.ID ||
			oldIt.Name != newIt.Name ||
			oldIt.AmountMinor != newIt.AmountMinor ||
			int(oldIt.Quantity) != newIt.Quantity ||
			strings.TrimSpace(oldIt.Category) != strings.TrimSpace(newIt.Category) ||
			oldMode != newMode ||
			!stringSetsEqual(parseStringSliceJSON(oldIt.AssignedUserIdsJson), newIt.AssignedUserIDs) {
			return false
		}
	}
	return true
}

type metadataPatch struct {
	set    map[string]string
	remove []string
}

func nonNilMetadata(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func validateMetadataPatch(rawSet map[string]string, rawRemove []string) (*metadataPatch, error) {
	var set map[string]string
	if len(rawSet) > 0 {
		validated, err := validateMetadata(rawSet)
		if err != nil {
			return nil, err
		}
		set = validated
	}
	remove, err := normalizeBulkMetadataRemoveKeys(rawRemove)
	if err != nil {
		return nil, err
	}
	if len(set) > 0 && len(remove) > 0 {
		var overlap []string
		for _, k := range remove {
			if _, dup := set[k]; dup {
				overlap = append(overlap, k)
			}
		}
		if len(overlap) > 0 {
			slices.Sort(overlap)
			return nil, fmt.Errorf("metadata keys cannot be both set and removed: %s", strings.Join(overlap, ", "))
		}
	}
	if len(set) == 0 && len(remove) == 0 {
		return nil, nil
	}
	return &metadataPatch{
		set:    set,
		remove: remove,
	}, nil
}

func applyMetadataPatch(existing map[string]string, patch *metadataPatch) (map[string]string, error) {
	if patch == nil || (len(patch.set) == 0 && len(patch.remove) == 0) {
		return nonNilMetadata(existing), nil
	}
	cloned := make(map[string]string, len(existing)+len(patch.set))
	maps.Copy(cloned, existing)
	for _, k := range patch.remove {
		delete(cloned, k)
	}
	maps.Copy(cloned, patch.set)
	if len(cloned) > maxMetadataEntries {
		return nil, fmt.Errorf("at most %d metadata entries are allowed per expense", maxMetadataEntries)
	}
	return cloned, nil
}

type tagPatch struct {
	add    []string
	remove []string
}

func validateTagPatch(rawAdd, rawRemove []string) (*tagPatch, error) {
	add, err := normalizeBulkTagList(rawAdd, "tags_add")
	if err != nil {
		return nil, err
	}
	remove, err := normalizeBulkTagList(rawRemove, "tags_remove")
	if err != nil {
		return nil, err
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil, nil
	}
	return &tagPatch{
		add:    add,
		remove: remove,
	}, nil
}

func applyTagPatch(existing []string, patch *tagPatch, limitLabel string) ([]string, error) {
	if patch == nil || (len(patch.add) == 0 && len(patch.remove) == 0) {
		return ledger.NormalizeTags(existing), nil
	}
	next := ledger.NormalizeTags(existing)
	if len(patch.remove) > 0 {
		removeSet := make(map[string]struct{}, len(patch.remove))
		for _, t := range patch.remove {
			removeSet[t] = struct{}{}
		}
		filtered := make([]string, 0, len(next))
		for _, t := range next {
			if _, rm := removeSet[t]; !rm {
				filtered = append(filtered, t)
			}
		}
		next = filtered
	}
	if len(patch.add) > 0 {
		next = append(next, patch.add...)
	}
	next = ledger.NormalizeTags(next)
	if next == nil {
		next = []string{}
	}
	if len(next) > maxTagsPerExpense {
		return nil, fmt.Errorf("at most %d tags are allowed per %s", maxTagsPerExpense, limitLabel)
	}
	return next, nil
}
