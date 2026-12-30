package api

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"strings"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

func settlementToDTO(st sqlc.Settlement, names map[string]string, callerID string) SettlementDTO {
	origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
		st.OriginalAmountMinor, st.OriginalCurrency, st.FxRate, st.FxRateDate, st.FxSource,
	)
	currency := strings.TrimSpace(st.Currency)
	if currency == "" {
		currency = ledger.DefaultCurrency
	}
	var deltaMinor int64
	callerInvolved := false
	if callerID != "" {
		if st.FromUserID == callerID {
			callerInvolved = true
			deltaMinor = st.AmountMinor
		} else if st.ToUserID == callerID {
			callerInvolved = true
			deltaMinor = -st.AmountMinor
		}
	}
	return SettlementDTO{
		ID:                  st.ID,
		GroupID:             st.GroupID,
		FromUserID:          st.FromUserID,
		FromName:            names[st.FromUserID],
		ToUserID:            st.ToUserID,
		ToName:              names[st.ToUserID],
		AmountMinor:         st.AmountMinor,
		Currency:            currency,
		OriginalAmountMinor: origAmt,
		OriginalCurrency:    origCurr,
		FXRate:              fxRate,
		FXRateDate:          fxRateDate,
		FXSource:            fxSource,
		Method:              st.Method,
		Note:                st.Note,
		SettledDate:         st.SettledDate,
		CallerInvolved:      callerInvolved,
		DeltaMinor:          deltaMinor,
		CreatedBy:           st.CreatedBy,
		CreatedAt:           st.CreatedAt,
	}
}

func expenseActualParticipants(dom ledger.Expense) []string {
	seen := make(map[string]struct{}, len(dom.OwedByUser)+1)
	out := make([]string, 0, len(dom.OwedByUser)+1)
	if dom.PaidByUserID != "" {
		seen[dom.PaidByUserID] = struct{}{}
		out = append(out, dom.PaidByUserID)
	}
	for uid, owed := range dom.OwedByUser {
		if owed == 0 {
			continue
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	return out
}

func refundActualParticipants(dom ledger.Refund) []string {
	seen := make(map[string]struct{}, len(dom.CreditedByUser)+1)
	out := make([]string, 0, len(dom.CreditedByUser)+1)
	if dom.ReceivedByUserID != "" {
		seen[dom.ReceivedByUserID] = struct{}{}
		out = append(out, dom.ReceivedByUserID)
	}
	for uid, cred := range dom.CreditedByUser {
		if cred == 0 {
			continue
		}
		if _, ok := seen[uid]; !ok {
			seen[uid] = struct{}{}
			out = append(out, uid)
		}
	}
	return out
}

func isLaterSnapshotCP(cp, bestCP sqlc.UserCheckpoint, createdAt, bestCreatedAt, id, bestID string) bool {
	if cp.SettledDate != bestCP.SettledDate {
		return cp.SettledDate > bestCP.SettledDate
	}
	if cp.Seq != bestCP.Seq {
		return cp.Seq > bestCP.Seq
	}
	if createdAt != bestCreatedAt {
		return createdAt > bestCreatedAt
	}
	return id > bestID
}

func latestSettledExpSnapshot(
	participants []string,
	snapsByUser map[string]sqlc.ExpenseUserSnapshot,
	cpByID map[string]sqlc.UserCheckpoint,
) (sqlc.ExpenseUserSnapshot, sqlc.UserCheckpoint, bool) {
	if len(participants) == 0 || len(snapsByUser) == 0 {
		return sqlc.ExpenseUserSnapshot{}, sqlc.UserCheckpoint{}, false
	}
	var best sqlc.ExpenseUserSnapshot
	var bestCP sqlc.UserCheckpoint
	have := false
	for _, uid := range participants {
		sn, ok := snapsByUser[uid]
		if !ok {
			return sqlc.ExpenseUserSnapshot{}, sqlc.UserCheckpoint{}, false
		}
		cp := cpByID[sn.UserCheckpointID]
		if !have || isLaterSnapshotCP(cp, bestCP, sn.CreatedAt, best.CreatedAt, sn.ID, best.ID) {
			best = sn
			bestCP = cp
			have = true
		}
	}
	return best, bestCP, have
}

func latestSettledRefundSnapshot(
	participants []string,
	snapsByUser map[string]sqlc.RefundUserSnapshot,
	cpByID map[string]sqlc.UserCheckpoint,
) (sqlc.RefundUserSnapshot, sqlc.UserCheckpoint, bool) {
	if len(participants) == 0 || len(snapsByUser) == 0 {
		return sqlc.RefundUserSnapshot{}, sqlc.UserCheckpoint{}, false
	}
	var best sqlc.RefundUserSnapshot
	var bestCP sqlc.UserCheckpoint
	have := false
	for _, uid := range participants {
		rs, ok := snapsByUser[uid]
		if !ok {
			return sqlc.RefundUserSnapshot{}, sqlc.UserCheckpoint{}, false
		}
		cp := cpByID[rs.UserCheckpointID]
		if !have || isLaterSnapshotCP(cp, bestCP, rs.CreatedAt, best.CreatedAt, rs.ID, best.ID) {
			best = rs
			bestCP = cp
			have = true
		}
	}
	return best, bestCP, have
}

func buildBalanceAndTransferDTOs(members groupMembersData, balances map[string]int64) ([]MemberBalanceDTO, []TransferSuggestionDTO) {
	balDTOs := make([]MemberBalanceDTO, 0, len(members.IDs))
	for _, id := range members.IDs {
		m := members.ByID[id]
		balDTOs = append(balDTOs, MemberBalanceDTO{
			UserID:       m.ID,
			Name:         m.Name,
			Email:        m.Email,
			VenmoHandle:  m.VenmoHandle,
			BalanceMinor: balances[m.ID],
		})
	}
	rawTransfers := ledger.SimplifyDebts(balances)
	transferDTOs := make([]TransferSuggestionDTO, 0, len(rawTransfers))
	for _, tr := range rawTransfers {
		transferDTOs = append(transferDTOs, TransferSuggestionDTO{
			FromUserID:    tr.FromUserID,
			FromName:      members.Names[tr.FromUserID],
			ToUserID:      tr.ToUserID,
			ToName:        members.Names[tr.ToUserID],
			ToVenmoHandle: members.ByID[tr.ToUserID].VenmoHandle,
			AmountMinor:   tr.AmountMinor,
		})
	}
	return balDTOs, transferDTOs
}

func matchesTagFilter(tags []string, normTag string) bool {
	if normTag == "" {
		return true
	}
	return slices.Contains(tags, normTag)
}

func matchesCategoryFilter(itemCategory, filterCategory string) bool {
	if filterCategory == "" {
		return true
	}
	cat := strings.TrimSpace(itemCategory)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	return strings.EqualFold(cat, filterCategory)
}

func matchesQueryFilter(qLower string, fields ...string) bool {
	if qLower == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), qLower) {
			return true
		}
	}
	return false
}

// appendAmountSearchCandidates appends formatted magnitude strings for amountMinor
// in currency so Ledger search matches natural queries with or without currency symbols,
// commas, or decimals (e.g. "$4,250.00", "4250.00", "4,250.00", "$4250.00", "¥5,000", "5000", "¥5000").
func appendAmountSearchCandidates(dst []string, amountMinor int64, currency string) []string {
	if amountMinor < 0 {
		if amountMinor == math.MinInt64 {
			return dst
		}
		amountMinor = -amountMinor
	}
	grouped := ledger.FormatMinorCurrencyGrouped(amountMinor, currency)
	plain := formatDecimalMinor(amountMinor, currency)
	dst = append(dst, grouped, plain)
	if groupedNoSym := strings.TrimLeft(grouped, "$¥"); groupedNoSym != plain {
		dst = append(dst, groupedNoSym)
	}
	if strings.Contains(grouped, ",") {
		dst = append(dst, strings.ReplaceAll(grouped, ",", ""))
	}
	return dst
}

func appendOptionalFXAmountCandidates(dst []string, origAmt sql.NullInt64, origCurr sql.NullString) []string {
	if !origAmt.Valid || origAmt.Int64 == 0 {
		return dst
	}
	curr := strings.TrimSpace(origCurr.String)
	if !origCurr.Valid || curr == "" {
		curr = ledger.DefaultCurrency
	}
	return appendAmountSearchCandidates(dst, origAmt.Int64, curr)
}

func matchesSettlementQuery(
	qLower, fromName, toName, method, note string,
	amountMinor int64,
	currency string,
	origAmt sql.NullInt64,
	origCurr sql.NullString,
) bool {
	if qLower == "" {
		return true
	}
	stCurrency := strings.TrimSpace(currency)
	if stCurrency == "" {
		stCurrency = ledger.DefaultCurrency
	}
	fields := make([]string, 0, 12)
	fields = append(fields, fromName, toName, method, note)
	fields = appendAmountSearchCandidates(fields, amountMinor, stCurrency)
	fields = appendOptionalFXAmountCandidates(fields, origAmt, origCurr)
	return matchesQueryFilter(qLower, fields...)
}

func (s *server) handleGetLedger(ctx context.Context, in *getLedgerInput) (*getLedgerOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	var out *getLedgerOutput
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		res, err := s.loadLedgerTx(ctx, q, caller, group, in)
		if err != nil {
			return err
		}
		out = res
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get ledger failed", "failed to load ledger")
	}
	return out, nil
}

func firstNonEmpty(primary, fallback string) string {
	if s := strings.TrimSpace(primary); s != "" {
		return s
	}
	return fallback
}

func resolveSettledExpenseMeta(sn sqlc.ExpenseUserSnapshot, exp sqlc.Expense, hasLive bool) (payee, description, icon, expenseDate string) {
	if hasLive {
		return exp.Payee, exp.Description, exp.Icon, firstNonEmpty(exp.ExpenseDate, sn.ExpenseDate)
	}
	return sn.Payee, sn.Description, sn.Icon, sn.ExpenseDate
}

func resolveSettledRefundMeta(rs sqlc.RefundUserSnapshot, ref sqlc.Refund, hasLive bool) (description, refundDate string) {
	if hasLive {
		return firstNonEmpty(ref.Description, rs.Description), firstNonEmpty(ref.RefundDate, rs.RefundDate)
	}
	return rs.Description, rs.RefundDate
}
