package api

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func buildDuplicateExistingList(activeExps []sqlc.Expense, memberNames map[string]string) []ledger.DuplicateExisting {
	existing := make([]ledger.DuplicateExisting, 0, len(activeExps))
	for _, ex := range activeExps {
		existing = append(existing, ledger.DuplicateExisting{
			ExpenseID:         ex.ID,
			Payee:             ex.Payee,
			Description:       ex.Description,
			ExpenseDate:       ex.ExpenseDate,
			AmountMinor:       ex.AmountMinor,
			PaidByUserID:      ex.PaidByUserID,
			PaidByName:        memberNames[ex.PaidByUserID],
			ImportFingerprint: ex.ImportFingerprint.String,
		})
	}
	return existing
}

const duplicateReasonExistingSettlement = "existing_settlement"

func loadDraftStubIDsFromRowsTx(ctx context.Context, q *sqlc.Queries, rows []sqlc.ImportDraftRow) ([]string, error) {
	seen := make(map[string]bool)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" {
			seen[id] = true
		}
	}
	for _, r := range rows {
		add(r.PaidByUserID)
		if r.SettlementToUserID.Valid {
			add(r.SettlementToUserID.String)
		}
		if r.SplitMode != "default" {
			cfg := parseImportSplitConfig(r.SplitConfigJson)
			for _, uid := range cfg.Participants {
				add(uid)
			}
			for uid := range cfg.ExactMinor {
				add(uid)
			}
			for uid := range cfg.Percents {
				add(uid)
			}
			for uid := range cfg.Shares {
				add(uid)
			}
		}
	}
	var stubIDs []string
	for id := range seen {
		u, err := q.GetUserByID(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if u.IsStub == 1 {
			stubIDs = append(stubIDs, u.ID)
		}
	}
	slices.Sort(stubIDs)
	return stubIDs, nil
}

func loadDraftAllowedMembersTx(ctx context.Context, q *sqlc.Queries, groupID, draftID string) (groupMembersData, error) {
	members, err := loadGroupMembersData(ctx, q, groupID)
	if err != nil {
		return groupMembersData{}, err
	}
	rows, err := q.ListImportDraftRows(ctx, draftID)
	if err != nil {
		return groupMembersData{}, err
	}
	stubIDs, err := loadDraftStubIDsFromRowsTx(ctx, q, rows)
	if err != nil {
		return groupMembersData{}, err
	}
	for _, stubID := range stubIDs {
		if _, exists := members.Set[stubID]; exists {
			continue
		}
		u, uErr := q.GetUserByID(ctx, stubID)
		if uErr != nil {
			if errors.Is(uErr, sql.ErrNoRows) {
				continue
			}
			return groupMembersData{}, uErr
		}
		members.IDs = append(members.IDs, u.ID)
		members.Set[u.ID] = struct{}{}
		members.Names[u.ID] = u.Name
		members.ByID[u.ID] = sqlc.ListGroupMembersRow{
			ID:          u.ID,
			Email:       u.Email,
			Name:        u.Name,
			AvatarUrl:   u.AvatarUrl,
			AvatarEmoji: u.AvatarEmoji,
			AvatarColor: u.AvatarColor,
			AvatarUri:   u.AvatarUri,
			VenmoHandle: u.VenmoHandle,
			IsStub:      u.IsStub,
			Role:        "member",
			JoinedAt:    u.CreatedAt,
		}
	}
	return members, nil
}

func loadDraftPendingStubsTx(ctx context.Context, q *sqlc.Queries, groupID, draftID string) ([]UserDTO, error) {
	rows, err := q.ListImportDraftRows(ctx, draftID)
	if err != nil {
		return nil, err
	}
	stubIDs, err := loadDraftStubIDsFromRowsTx(ctx, q, rows)
	if err != nil || len(stubIDs) == 0 {
		return nil, err
	}
	members, err := loadGroupMembersData(ctx, q, groupID)
	if err != nil {
		return nil, err
	}
	var out []UserDTO
	for _, id := range stubIDs {
		if _, inGroup := members.Set[id]; inGroup {
			continue
		}
		u, uErr := q.GetUserByID(ctx, id)
		if uErr != nil {
			if errors.Is(uErr, sql.ErrNoRows) {
				continue
			}
			return nil, uErr
		}
		if u.IsStub == 1 {
			out = append(out, userToDTO(u))
		}
	}
	return out, nil
}

// buildImportDraftDTO maps persisted draft rows to DTOs. When activeExps is nil
// (e.g. caller is no longer a group member), live duplicate/parent references are omitted.
func buildImportDraftDTO(draft sqlc.ImportDraft, rowModels []sqlc.ImportDraftRow, activeExps []sqlc.Expense) ImportDraftDTO {
	var expByID map[string]sqlc.Expense
	if activeExps != nil {
		expByID = make(map[string]sqlc.Expense, len(activeExps))
		for _, ex := range activeExps {
			expByID[ex.ID] = ex
		}
	}

	rows := make([]ImportDraftRowDTO, 0, len(rowModels))
	var uncommitted, committed, selected, duplicates int
	for _, rm := range rowModels {
		dupID := ""
		dupDesc := ""
		dupReason := ""
		dupLabel := ""
		if rm.IsSettlement == 1 && rm.DuplicateReason == duplicateReasonExistingSettlement {
			dupReason = rm.DuplicateReason
			dupLabel = "Matches existing settlement"
		} else if expByID != nil && rm.DuplicateOfExpenseID.Valid {
			if ex, ok := expByID[rm.DuplicateOfExpenseID.String]; ok {
				dupID = ex.ID
				dupDesc = expenseDisplayTitle(ex.Payee, ex.Description)
				dupReason = rm.DuplicateReason
				if dupReason == ledger.DuplicateReasonExactFingerprint {
					dupLabel = formatDuplicateReasonLabel(dupReason, 0)
				} else if dupReason != "" {
					if dayDiff, ok := isoDateDayDiff(rm.RowDate, ex.ExpenseDate); ok {
						dupLabel = formatDuplicateReasonLabel(dupReason, dayDiff)
					} else {
						dupLabel = "Possible duplicate"
					}
				}
			}
		}

		replaceID := ""
		replaceDesc := ""
		if expByID != nil && rm.ReplaceExpenseID.Valid {
			replaceID = rm.ReplaceExpenseID.String
			if ex, ok := expByID[replaceID]; ok {
				replaceDesc = expenseDisplayTitle(ex.Payee, ex.Description)
			}
		}

		parentID := ""
		parentDesc := ""
		if expByID != nil && rm.SuggestedParentExpenseID.Valid {
			if ex, ok := expByID[rm.SuggestedParentExpenseID.String]; ok {
				parentID = ex.ID
				parentDesc = expenseDisplayTitle(ex.Payee, ex.Description)
			}
		}

		if rm.CommittedAt.Valid {
			committed++
		} else {
			uncommitted++
			if rm.Selected == 1 {
				selected++
			}
			if dupID != "" || dupReason == duplicateReasonExistingSettlement {
				duplicates++
			}
		}

		tags := parseStringSliceJSON(rm.TagsJson)
		if tags == nil {
			tags = []string{}
		}
		rowCat := strings.TrimSpace(rm.Category)
		if rowCat == "" {
			rowCat = ledger.DefaultFallbackCategory
		}

		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
			rm.OriginalAmountMinor, rm.OriginalCurrency, rm.FxRate, rm.FxRateDate, rm.FxSource,
		)
		rowCurr := strings.TrimSpace(rm.Currency)
		if rowCurr == "" {
			rowCurr = ledger.DefaultCurrency
		}

		rows = append(rows, ImportDraftRowDTO{
			ID:                       rm.ID,
			DraftID:                  rm.DraftID,
			RowIndex:                 int(rm.RowIndex),
			RowDate:                  rm.RowDate,
			Payee:                    rm.Payee,
			Description:              rm.Description,
			AmountMinor:              rm.AmountMinor,
			Currency:                 rowCurr,
			OriginalAmountMinor:      origAmt,
			OriginalCurrency:         origCurr,
			FXRate:                   fxRate,
			FXRateDate:               fxRateDate,
			FXSource:                 fxSource,
			IsRefund:                 rm.IsRefund == 1,
			IsSettlement:             rm.IsSettlement == 1,
			SettlementToUserID:       rm.SettlementToUserID.String,
			SettlementMethod:         rm.SettlementMethod,
			Note:                     rm.Note,
			Category:                 rowCat,
			Tags:                     tags,
			Metadata:                 parseMetadataJSON(rm.MetadataJson),
			PaidByUserID:             rm.PaidByUserID,
			SplitMode:                rm.SplitMode,
			SplitConfig:              parseImportSplitConfig(rm.SplitConfigJson),
			Fingerprint:              rm.Fingerprint,
			DuplicateOfExpenseID:     dupID,
			DuplicateOfDescription:   dupDesc,
			DuplicateReason:          dupReason,
			DuplicateReasonLabel:     dupLabel,
			ReplaceExisting:          rm.ReplaceExisting == 1,
			ReplaceExpenseID:         replaceID,
			ReplaceExpenseDesc:       replaceDesc,
			SuggestedParentExpenseID: parentID,
			SuggestedParentDesc:      parentDesc,
			Selected:                 rm.Selected == 1,
			CommittedAt:              rm.CommittedAt.String,
			CommittedExpenseID:       rm.CommittedExpenseID.String,
			CommittedRefundID:        rm.CommittedRefundID.String,
			CommittedSettlementID:    rm.CommittedSettlementID.String,
		})
	}

	warnings := parseStringSliceJSON(draft.WarningsJson)
	if warnings == nil {
		warnings = []string{}
	}

	return ImportDraftDTO{
		ID:              draft.ID,
		OwnerUserID:     draft.OwnerUserID,
		TargetGroupID:   draft.TargetGroupID,
		Source:          draft.Source,
		ParserMode:      draft.ParserMode,
		FilenameHint:    draft.FilenameHint,
		Warnings:        warnings,
		TotalRows:       len(rows),
		UncommittedRows: uncommitted,
		CommittedRows:   committed,
		SelectedRows:    selected,
		DuplicateRows:   duplicates,
		CreatedAt:       draft.CreatedAt,
		UpdatedAt:       draft.UpdatedAt,
		Rows:            rows,
	}
}
