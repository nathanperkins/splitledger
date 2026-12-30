package api

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

type createSettlementTxResult struct {
	Settlement          SettlementDTO
	NewCheckpoints      []UserCheckpointDTO
	Balances            []MemberBalanceDTO
	SimplifiedTransfers []TransferSuggestionDTO
	PushBody            string
}

func (s *server) createSettlementTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	members groupMembersData,
	fromID, toID string,
	amountMinor int64,
	method, note, settledDate, createdAt, now string,
	fxRes *resolvedFX,
	skipActivityLog bool,
) (createSettlementTxResult, error) {
	st, err := q.CreateSettlement(ctx, sqlc.CreateSettlementParams{
		ID:          db.NewID(),
		GroupID:     group.ID,
		FromUserID:  fromID,
		ToUserID:    toID,
		AmountMinor: amountMinor,
		Method:      method,
		Note:        note,
		SettledDate: settledDate,
		CreatedBy:   caller.ID,
		CreatedAt:   firstNonEmpty(createdAt, now),
	})
	if err != nil {
		return createSettlementTxResult{}, err
	}
	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}
	if fxRes != nil {
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxRes.dbColumns()
		st, err = q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
			Currency:            fxRes.canonicalCurrency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FxRate:              fxRate,
			FxRateDate:          fxRateDate,
			FxSource:            fxSource,
			ID:                  st.ID,
			GroupID:             group.ID,
		})
		if err != nil {
			return createSettlementTxResult{}, err
		}
	} else if groupCurr != st.Currency {
		st, err = q.SetSettlementFX(ctx, sqlc.SetSettlementFXParams{
			Currency: groupCurr,
			FxSource: "",
			ID:       st.ID,
			GroupID:  group.ID,
		})
		if err != nil {
			return createSettlementTxResult{}, err
		}
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		return createSettlementTxResult{}, err
	}
	balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
	balDTOs, transferDTOs := buildBalanceAndTransferDTOs(members, balances)

	createdSt := settlementToDTO(st, members.Names, caller.ID)

	involved := []string{fromID, toID}
	slices.Sort(involved)

	newCheckpoints := []UserCheckpointDTO{}
	for _, uid := range involved {
		if balances[uid] != 0 {
			continue
		}
		cp, err := s.stampCheckpointTx(ctx, q, group.ID, uid, st.ID, settledDate, now)
		if err != nil {
			return createSettlementTxResult{}, err
		}
		stCopy := createdSt
		cpDTO := checkpointToDTO(cp)
		cpDTO.Settlement = &stCopy
		newCheckpoints = append(newCheckpoints, cpDTO)
	}

	summary := fmt.Sprintf("%s paid %s %s via %s",
		members.Names[fromID], members.Names[toID], ledger.FormatMinorCurrency(st.AmountMinor, st.Currency), st.Method)
	pushBody := summary
	if len(newCheckpoints) > 0 {
		pushBody = fmt.Sprintf("%s — Settlement Line checkpoint stamped", summary)
	}
	sortedCheckpoints := slices.Clone(newCheckpoints)
	slices.SortFunc(sortedCheckpoints, func(a, b UserCheckpointDTO) int {
		na := strings.ToLower(memberDisplayName(members.Names, a.UserID))
		nb := strings.ToLower(memberDisplayName(members.Names, b.UserID))
		if na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	var cpLabels []string
	for _, cp := range sortedCheckpoints {
		cpLabels = append(cpLabels, fmt.Sprintf("%s: %s", memberDisplayName(members.Names, cp.UserID), cp.Label))
	}
	auditAfter := struct {
		SettlementID string   `json:"settlement_id"`
		FromUserID   string   `json:"from_user_id"`
		FromName     string   `json:"from_name"`
		ToUserID     string   `json:"to_user_id"`
		ToName       string   `json:"to_name"`
		AmountMinor  int64    `json:"amount_minor"`
		Method       string   `json:"method"`
		SettledDate  string   `json:"settled_date"`
		Note         string   `json:"note,omitempty"`
		Checkpoints  []string `json:"checkpoints,omitempty"`
	}{
		SettlementID: st.ID,
		FromUserID:   st.FromUserID,
		FromName:     members.Names[st.FromUserID],
		ToUserID:     st.ToUserID,
		ToName:       members.Names[st.ToUserID],
		AmountMinor:  st.AmountMinor,
		Method:       st.Method,
		SettledDate:  st.SettledDate,
		Note:         st.Note,
		Checkpoints:  cpLabels,
	}
	if !skipActivityLog {
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "settlement",
			EntityID:    st.ID,
			Action:      "settled",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{String: marshalJSONString(auditAfter, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return createSettlementTxResult{}, err
		}
	}
	return createSettlementTxResult{
		Settlement:          createdSt,
		NewCheckpoints:      newCheckpoints,
		Balances:            balDTOs,
		SimplifiedTransfers: transferDTOs,
		PushBody:            pushBody,
	}, nil
}

func (s *server) handleCreateSettlement(ctx context.Context, in *createSettlementInput) (*createSettlementOutput, error) {
	_, preGroup, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}

	fromID := strings.TrimSpace(in.Body.FromUserID)
	toID := strings.TrimSpace(in.Body.ToUserID)
	if fromID == toID {
		return nil, huma.Error422UnprocessableEntity("from_user_id and to_user_id must differ")
	}
	if in.Body.AmountMinor <= 0 || in.Body.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be positive and within ledger bounds")
	}
	settledDate, err := validateISODate(in.Body.SettledDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	groupCurrency := strings.TrimSpace(preGroup.Currency)
	if groupCurrency == "" {
		groupCurrency = ledger.DefaultCurrency
	}
	inputCurrency, err := validateCurrencyPtr(in.Body.Currency, groupCurrency)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	method := strings.TrimSpace(in.Body.Method)
	if method == "venmo" && (groupCurrency != ledger.DefaultCurrency || inputCurrency != ledger.DefaultCurrency) {
		return nil, huma.Error422UnprocessableEntity("Venmo settlements are only supported in USD for USD groups")
	}
	note := strings.TrimSpace(in.Body.Note)

	// Resolve FX rate strictly BEFORE opening SQLite write lock.
	fxRes, err := s.resolveFXInput(ctx, inputCurrency, groupCurrency, settledDate, in.Body.AmountMinor, in.Body.FXRate, in.Body.FXRateDate)
	if err != nil {
		return nil, err
	}

	var (
		res       createSettlementTxResult
		actorID   string
		groupName string
	)
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		txGroupCurr := strings.TrimSpace(group.Currency)
		if txGroupCurr == "" {
			txGroupCurr = ledger.DefaultCurrency
		}
		if txGroupCurr != fxRes.canonicalCurrency {
			return huma.Error409Conflict("group currency changed while recording settlement; please retry")
		}
		if method == "venmo" && (txGroupCurr != ledger.DefaultCurrency || inputCurrency != ledger.DefaultCurrency) {
			return huma.Error422UnprocessableEntity("Venmo settlements are only supported in USD for USD groups")
		}
		actorID = caller.ID
		groupName = group.Name
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		if _, ok := members.Set[fromID]; !ok {
			return huma.Error422UnprocessableEntity("from_user_id must be a group member")
		}
		if _, ok := members.Set[toID]; !ok {
			return huma.Error422UnprocessableEntity("to_user_id must be a group member")
		}

		now := db.NowRFC3339()
		res, err = s.createSettlementTx(ctx, q, caller, group, members, fromID, toID, fxRes.canonicalAmountMinor, method, note, settledDate, now, now, &fxRes, false)
		return err
	})
	if err != nil {
		return nil, mapTxError(err, "create settlement failed", "failed to record settlement")
	}

	s.notifyGroupChanged(in.GroupID)
	settlementMsg := push.Message{
		Title: groupName,
		Body:  res.PushBody,
		URL:   groupLedgerURL(in.GroupID),
		Tag:   "settlement-" + res.Settlement.ID,
	}
	if len(res.NewCheckpoints) > 0 {
		// Checkpoint detail endpoints are strictly owner-only (403 for other members),
		// so resolve each recipient's URL to their own newly closed checkpoint or the ledger.
		cpByUser := make(map[string]string, len(res.NewCheckpoints))
		for _, cp := range res.NewCheckpoints {
			cpByUser[cp.UserID] = cp.ID
		}
		s.notifyGroupWithURLImmediate(ctx, in.GroupID, actorID, settlementMsg, func(userID string) string {
			if cpID, ok := cpByUser[userID]; ok {
				return settlementURL(in.GroupID, cpID)
			}
			return groupLedgerURL(in.GroupID)
		})
	} else {
		s.notifyGroupImmediate(ctx, in.GroupID, actorID, settlementMsg)
	}

	out := &createSettlementOutput{}
	out.Body.Settlement, out.Body.NewCheckpoints = res.Settlement, res.NewCheckpoints
	out.Body.Balances, out.Body.SimplifiedTransfers = res.Balances, res.SimplifiedTransfers
	return out, nil
}

func computePairwiseOwed(callerID, toUserID string, exps []ledger.Expense, refunds []ledger.Refund, sts []ledger.Settlement) int64 {
	var net int64 // positive means caller owes toUser
	for _, exp := range exps {
		if exp.Deleted {
			continue
		}
		switch exp.PaidByUserID {
		case toUserID:
			net += exp.OwedByUser[callerID]
		case callerID:
			net -= exp.OwedByUser[toUserID]
		}
	}
	for _, r := range refunds {
		if r.Deleted || r.Status == ledger.RefundPending {
			continue
		}
		switch r.ReceivedByUserID {
		case toUserID:
			net -= r.CreditedByUser[callerID]
		case callerID:
			net += r.CreditedByUser[toUserID]
		}
	}
	for _, st := range sts {
		if st.FromUserID == callerID && st.ToUserID == toUserID {
			net -= st.AmountMinor
		} else if st.FromUserID == toUserID && st.ToUserID == callerID {
			net += st.AmountMinor
		}
	}
	return net
}

func (s *server) handleGetVenmoLink(ctx context.Context, in *venmoLinkInput) (*venmoLinkOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	toUserID := strings.TrimSpace(in.ToUserID)
	if toUserID == "" {
		return nil, huma.Error422UnprocessableEntity("to_user_id is required")
	}
	if in.AmountMinor < 0 || in.AmountMinor > ledger.MaxLedgerAmountMinor {
		return nil, huma.Error422UnprocessableEntity("amount_minor must be non-negative and within ledger bounds")
	}

	out := &venmoLinkOutput{}
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}
		if groupCurr != ledger.DefaultCurrency {
			return huma.Error422UnprocessableEntity("Venmo deep links are only supported for USD groups")
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		toUser, ok := members.ByID[toUserID]
		if !ok {
			return huma.Error422UnprocessableEntity("to_user_id must be a group member")
		}
		if strings.TrimSpace(toUser.VenmoHandle) == "" {
			return huma.Error422UnprocessableEntity("recipient has no Venmo handle configured")
		}

		amountMinor := in.AmountMinor
		if amountMinor == 0 {
			dd, err := loadGroupDomainData(ctx, q, group.ID)
			if err != nil {
				return err
			}
			if group.SimplifyDebts == 1 {
				balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
				for _, tr := range ledger.SimplifyDebts(balances) {
					if tr.FromUserID == caller.ID && tr.ToUserID == toUserID {
						amountMinor = tr.AmountMinor
						break
					}
				}
			} else {
				amountMinor = computePairwiseOwed(caller.ID, toUserID, dd.domainExps, dd.domainRefunds, dd.domainSts)
			}
			if amountMinor <= 0 {
				return huma.Error422UnprocessableEntity("no balance owed to this member")
			}
		}

		links, err := ledger.BuildVenmoLinks(toUser.VenmoHandle, amountMinor, in.Note)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		out.Body.Handle = links.Handle
		out.Body.RecipientName = toUser.Name
		out.Body.AmountMinor = amountMinor
		out.Body.AmountFormatted = links.AmountFormatted
		out.Body.Note = links.Note
		out.Body.MobileDeepLink = links.MobileDeepLink
		out.Body.DesktopURL = links.DesktopURL
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get venmo link failed", "failed to generate Venmo link")
	}
	return out, nil
}
