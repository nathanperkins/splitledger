package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// 1. list_groups
// ---------------------------------------------------------------------------

type mcpListGroupsInput struct{}

type mcpGroupMemberSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	VenmoHandle string `json:"venmo_handle,omitempty"`
	IsStub      bool   `json:"is_stub"`
	Role        string `json:"role"`
}

type mcpDefaultSplit struct {
	Mode   string                `json:"mode"`
	Config DefaultSplitConfigDTO `json:"config"`
}

type mcpGroupItem struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	Icon            string                  `json:"icon,omitempty"`
	PrimaryCurrency string                  `json:"primary_currency"`
	DefaultSplit    mcpDefaultSplit         `json:"default_split"`
	SimplifyDebts   bool                    `json:"simplify_debts"`
	Categories      []string                `json:"categories"`
	Members         []mcpGroupMemberSummary `json:"members"`
	URL             string                  `json:"url,omitempty"`
}

func (s *server) mcpListGroups(ctx context.Context, _ *mcp.CallToolRequest, _ mcpListGroupsInput) (*mcp.CallToolResult, any, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return mcpErrorResult("unauthorized", "authentication required", nil)
	}
	if s.deps.Queries == nil {
		return nil, nil, mcpTerminalJSONRPCError("service_unavailable", "database unavailable")
	}

	var items []mcpGroupItem
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		groups, err := q.ListGroupsForUser(ctx, user.ID)
		if err != nil {
			return err
		}
		items = make([]mcpGroupItem, 0, len(groups))
		for _, g := range groups {
			summary := groupSummaryFromModel(g)
			memberRows, err := q.ListGroupMembers(ctx, g.ID)
			if err != nil {
				return err
			}
			members := make([]mcpGroupMemberSummary, 0, len(memberRows))
			for _, m := range memberRows {
				members = append(members, mcpGroupMemberSummary{
					ID:          m.ID,
					Name:        m.Name,
					Email:       m.Email,
					VenmoHandle: m.VenmoHandle,
					IsStub:      m.IsStub == 1,
					Role:        m.Role,
				})
			}
			items = append(items, mcpGroupItem{
				ID:              summary.ID,
				Name:            summary.Name,
				Icon:            summary.Icon,
				PrimaryCurrency: summary.Currency,
				DefaultSplit: mcpDefaultSplit{
					Mode:   summary.DefaultSplitMode,
					Config: summary.DefaultSplitConfig,
				},
				SimplifyDebts: summary.SimplifyDebts,
				Categories:    summary.Categories,
				Members:       members,
				URL:           mcpGroupLedgerURL(s.publicURL, summary.ID),
			})
		}
		return nil
	})
	if err != nil {
		log.Printf("mcp list_groups failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to list groups")
	}

	return mcpJSONResult(map[string]any{
		"groups": items,
	})
}

// ---------------------------------------------------------------------------
// 2. get_group_summary
// ---------------------------------------------------------------------------

type mcpGetGroupSummaryInput struct {
	GroupID string `json:"group_id" jsonschema:"Group identifier."`
	Limit   int    `json:"limit,omitempty" jsonschema:"Optional max recent ledger items to return (default 25, max 100)."`
}

type mcpMemberBalanceItem struct {
	UserID           string `json:"user_id"`
	Name             string `json:"name"`
	Email            string `json:"email"`
	VenmoHandle      string `json:"venmo_handle,omitempty"`
	BalanceMinor     int64  `json:"balance_minor"`
	Currency         string `json:"currency"`
	BalanceFormatted string `json:"balance_formatted"`
}

type mcpTransferItem struct {
	FromUserID      string `json:"from_user_id"`
	FromName        string `json:"from_name"`
	ToUserID        string `json:"to_user_id"`
	ToName          string `json:"to_name"`
	ToVenmoHandle   string `json:"to_venmo_handle,omitempty"`
	AmountMinor     int64  `json:"amount_minor"`
	Currency        string `json:"currency"`
	AmountFormatted string `json:"amount_formatted"`
}

type mcpSummaryLedgerItem struct {
	ItemType                     string   `json:"item_type"`
	ID                           string   `json:"id"`
	ParentExpenseID              string   `json:"parent_expense_id,omitempty"`
	Date                         string   `json:"date"`
	Title                        string   `json:"title"`
	Payee                        string   `json:"payee,omitempty"`
	Description                  string   `json:"description,omitempty"`
	Category                     string   `json:"category,omitempty"`
	Tags                         []string `json:"tags,omitempty"`
	AmountMinor                  int64    `json:"amount_minor"`
	Currency                     string   `json:"currency"`
	AmountFormatted              string   `json:"amount_formatted"`
	UserNetMinor                 int64    `json:"user_net_minor"`
	UserNetFormatted             string   `json:"user_net_formatted"`
	PaidByUserID                 string   `json:"paid_by_user_id,omitempty"`
	PaidByName                   string   `json:"paid_by_name,omitempty"`
	FromUserID                   string   `json:"from_user_id,omitempty"`
	FromName                     string   `json:"from_name,omitempty"`
	ToUserID                     string   `json:"to_user_id,omitempty"`
	ToName                       string   `json:"to_name,omitempty"`
	Status                       string   `json:"status,omitempty"`
	AgeDays                      *int     `json:"age_days,omitempty"`
	Settled                      bool     `json:"settled"`
	HasOpenAdjustment            bool     `json:"has_open_adjustment,omitempty"`
	OpenAdjustmentDeltaMinor     int64    `json:"open_adjustment_delta_minor,omitempty"`
	OpenAdjustmentDeltaFormatted string   `json:"open_adjustment_delta_formatted,omitempty"`
	CreatedAt                    string   `json:"created_at,omitempty"`
	URL                          string   `json:"url,omitempty"`
}

func (s *server) mcpGetGroupSummary(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetGroupSummaryInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	limit := normalizeMCPLimit(in.Limit)
	now := time.Now().UTC()

	var payload map[string]any
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		dd, err := loadGroupDomainData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}

		balances := ledger.ComputeLifetimeBalancesWithRefunds(members.IDs, dd.domainExps, dd.domainRefunds, dd.domainSts)
		balDTOs, transferDTOs := buildBalanceAndTransferDTOs(members, balances)

		balItems := make([]mcpMemberBalanceItem, 0, len(balDTOs))
		var yourBalance int64
		for _, b := range balDTOs {
			if b.UserID == caller.ID {
				yourBalance = b.BalanceMinor
			}
			balItems = append(balItems, mcpMemberBalanceItem{
				UserID:           b.UserID,
				Name:             b.Name,
				Email:            b.Email,
				VenmoHandle:      b.VenmoHandle,
				BalanceMinor:     b.BalanceMinor,
				Currency:         curr,
				BalanceFormatted: formatMCPSignedMoney(b.BalanceMinor, curr),
			})
		}

		transfers := make([]mcpTransferItem, 0, len(transferDTOs))
		for _, tr := range transferDTOs {
			transfers = append(transfers, mcpTransferItem{
				FromUserID:      tr.FromUserID,
				FromName:        tr.FromName,
				ToUserID:        tr.ToUserID,
				ToName:          tr.ToName,
				ToVenmoHandle:   tr.ToVenmoHandle,
				AmountMinor:     tr.AmountMinor,
				Currency:        curr,
				AmountFormatted: formatMCPMoney(tr.AmountMinor, curr),
			})
		}

		// Collect open-cycle + rolling-window items for caller (always enforcing Section 7.6).
		type expVisState struct {
			visible bool
			settled bool
		}
		recent := make([]mcpSummaryLedgerItem, 0)
		expByID := make(map[string]sqlc.Expense, len(dd.expRows))
		expStateByID := make(map[string]expVisState, len(dd.expRows))
		for _, exp := range dd.expRows {
			expByID[exp.ID] = exp
			if exp.DeletedAt.Valid {
				expStateByID[exp.ID] = expVisState{visible: false, settled: false}
				continue
			}
			spRows := dd.splitsByExp[exp.ID]
			settled := win.IsExpenseSettledForCaller(exp, spRows)
			visible := (exp.ExpenseDate != "" && exp.ExpenseDate >= win.rollingCutoffDate) || !settled
			expStateByID[exp.ID] = expVisState{visible: visible, settled: settled}
			if !visible {
				continue
			}
			dom := expenseModelToDomain(exp, spRows)
			var userNet int64
			if dom.PaidByUserID == caller.ID || dom.OwedByUser[caller.ID] != 0 {
				userNet = ledger.ExpenseUserNet(dom, caller.ID)
			}
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			item := mcpSummaryLedgerItem{
				ItemType:         "expense",
				ID:               exp.ID,
				Date:             exp.ExpenseDate,
				Title:            expenseDisplayTitle(exp.Payee, exp.Description),
				Payee:            exp.Payee,
				Description:      exp.Description,
				Category:         cat,
				Tags:             parseTagsJSON(exp.TagsJson),
				AmountMinor:      exp.AmountMinor,
				Currency:         exp.Currency,
				AmountFormatted:  formatMCPMoney(exp.AmountMinor, exp.Currency),
				UserNetMinor:     userNet,
				UserNetFormatted: formatMCPSignedMoney(userNet, exp.Currency),
				PaidByUserID:     exp.PaidByUserID,
				PaidByName:       members.Names[exp.PaidByUserID],
				Settled:          settled,
				CreatedAt:        exp.CreatedAt,
				URL:              mcpExpenseURL(s.publicURL, group.ID, exp.ID),
			}
			if win.callerOpenAdjExpIDs[exp.ID] {
				delta := win.callerOpenAdjDeltaByExp[exp.ID]
				item.HasOpenAdjustment = true
				item.OpenAdjustmentDeltaMinor = delta
				item.OpenAdjustmentDeltaFormatted = formatMCPSignedMoney(delta, curr)
			}
			recent = append(recent, item)
		}

		for _, r := range dd.refundRows {
			if r.DeletedAt.Valid {
				continue
			}
			settled := win.IsRefundSettledForCaller(r, nil)
			visible := (r.RefundDate != "" && r.RefundDate >= win.rollingCutoffDate) || !settled
			if !visible {
				continue
			}
			domR := refundModelToDomain(r)
			var userNet int64
			if domR.ReceivedByUserID == caller.ID || domR.CreditedByUser[caller.ID] != 0 {
				userNet = ledger.RefundUserNet(domR, caller.ID)
			}
			parent, hasParent := expByID[r.ExpenseID]
			parentVisible := hasParent && !parent.DeletedAt.Valid && expStateByID[r.ExpenseID].visible
			var parentExpID, cat, payee, itemURL string
			var tags []string
			if parentVisible {
				parentExpID = r.ExpenseID
				payee = parent.Payee
				cat = strings.TrimSpace(parent.Category)
				if cat == "" {
					cat = ledger.DefaultFallbackCategory
				}
				tags = parseTagsJSON(parent.TagsJson)
				itemURL = mcpExpenseURL(s.publicURL, group.ID, r.ExpenseID)
			}
			var ageDays *int
			if r.Status == string(ledger.RefundPending) {
				ageDays = computePendingRefundAgeDays(r.RefundDate, now)
			}
			recent = append(recent, mcpSummaryLedgerItem{
				ItemType:         "refund",
				ID:               r.ID,
				ParentExpenseID:  parentExpID,
				Date:             r.RefundDate,
				Title:            r.Description,
				Payee:            payee,
				Description:      r.Description,
				Category:         cat,
				Tags:             tags,
				AmountMinor:      r.AmountMinor,
				Currency:         r.Currency,
				AmountFormatted:  formatMCPMoney(r.AmountMinor, r.Currency),
				UserNetMinor:     userNet,
				UserNetFormatted: formatMCPSignedMoney(userNet, r.Currency),
				PaidByUserID:     r.ReceivedByUserID,
				PaidByName:       members.Names[r.ReceivedByUserID],
				Status:           r.Status,
				AgeDays:          ageDays,
				Settled:          settled,
				CreatedAt:        r.CreatedAt,
				URL:              itemURL,
			})
		}

		// Include open post-settlement adjustment cards (always above settlement line).
		openAdjRows, err := q.ListOpenAdjustmentsForUser(ctx, sqlc.ListOpenAdjustmentsForUserParams{
			GroupID:        group.ID,
			AffectedUserID: caller.ID,
		})
		if err != nil {
			return err
		}
		adjItems := make([]map[string]any, 0, len(openAdjRows))
		for _, adj := range openAdjRows {
			adjItems = append(adjItems, map[string]any{
				"id":              adj.ID,
				"expense_id":      adj.ExpenseID,
				"kind":            adj.Kind,
				"summary":         adj.Summary,
				"delta_minor":     adj.DeltaMinor,
				"currency":        curr,
				"delta_formatted": formatMCPSignedMoney(adj.DeltaMinor, curr),
				"created_at":      adj.CreatedAt,
				"url":             mcpExpenseURL(s.publicURL, group.ID, adj.ExpenseID),
			})
		}

		// Include open/unsettled settlements regardless of age and settled ones within the rolling window.
		for _, st := range dd.stRows {
			settled := win.IsSettlementSettledForCaller(st)
			visible := (st.SettledDate != "" && st.SettledDate >= win.rollingCutoffDate) || !settled
			if !visible {
				continue
			}
			recent = append(recent, mcpSummaryLedgerItem{
				ItemType:        "settlement",
				ID:              st.ID,
				Date:            st.SettledDate,
				Title:           fmt.Sprintf("%s paid %s (%s)", members.Names[st.FromUserID], members.Names[st.ToUserID], st.Method),
				Description:     st.Note,
				AmountMinor:     st.AmountMinor,
				Currency:        st.Currency,
				AmountFormatted: formatMCPMoney(st.AmountMinor, st.Currency),
				FromUserID:      st.FromUserID,
				FromName:        members.Names[st.FromUserID],
				ToUserID:        st.ToUserID,
				ToName:          members.Names[st.ToUserID],
				Status:          st.Method,
				Settled:         settled,
				CreatedAt:       st.CreatedAt,
				URL:             mcpGroupLedgerURL(s.publicURL, group.ID),
			})
		}

		slices.SortFunc(recent, func(a, b mcpSummaryLedgerItem) int {
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})

		totalRecent := len(recent)
		hasMore := false
		if len(recent) > limit {
			recent = recent[:limit]
			hasMore = true
		}

		groupCats := parseGroupCategoriesJSON(group.CategoriesJson)
		payload = map[string]any{
			"group_id":                 group.ID,
			"group_name":               group.Name,
			"primary_currency":         curr,
			"simplify_debts":           group.SimplifyDebts == 1,
			"categories":               groupCats,
			"category_icons":           parseGroupCategoryIconsJSON(group.CategoryIconsJson, groupCats),
			"your_balance_minor":       yourBalance,
			"your_balance_formatted":   formatMCPSignedMoney(yourBalance, curr),
			"open_cycle_net_minor":     yourBalance,
			"open_cycle_net_formatted": formatMCPSignedMoney(yourBalance, curr),
			"balances":                 balItems,
			"suggested_transfers":      transfers,
			"open_adjustments":         adjItems,
			"recent_items":             recent,
			"recent_total_count":       totalRecent,
			"has_more":                 hasMore,
			"mcp_window":               win.Meta(),
			"url":                      mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp get_group_summary failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to load group summary")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 8. get_venmo_settle_link
// ---------------------------------------------------------------------------

type mcpGetVenmoSettleLinkInput struct {
	GroupID  string          `json:"group_id"`
	ToMember string          `json:"to_member"`
	Amount   json.RawMessage `json:"amount,omitempty"`
	Note     string          `json:"note,omitempty"`
}

func (s *server) mcpGetVenmoSettleLink(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetVenmoSettleLinkInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	toRef := strings.TrimSpace(in.ToMember)
	if groupID == "" || toRef == "" {
		return mcpErrorResult("validation_error", "group_id and to_member are required", nil)
	}

	var (
		groupCurr string
		toUser    sqlc.ListGroupMembersRow
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		groupCurr = strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}
		if groupCurr != ledger.DefaultCurrency {
			return fmt.Errorf("%w: Venmo settle links are only supported for USD groups (this group uses %s)", errMCPValidation, groupCurr)
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		resolved, err := resolveMCPGroupMember(members, toRef, caller.ID)
		if err != nil {
			return fmt.Errorf("%w: %s", errMCPValidation, err.Error())
		}
		toUser = resolved
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPValidation) {
			return mcpErrorResult("validation_error", strings.TrimPrefix(err.Error(), errMCPValidation.Error()+": "), nil)
		}
		return mcpFromHumaError(err)
	}

	var amountMinor int64
	if trimmed := strings.TrimSpace(string(in.Amount)); trimmed != "" && trimmed != "null" {
		parsed, _, err := parseMCPAmountRaw(in.Amount, ledger.DefaultCurrency, false)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		amountMinor = parsed
	}

	res, err := s.handleGetVenmoLink(ctx, &venmoLinkInput{
		GroupID:     groupID,
		ToUserID:    toUser.ID,
		AmountMinor: amountMinor,
		Note:        in.Note,
	})
	if err != nil {
		return mcpFromHumaError(err)
	}

	b := res.Body
	return mcpJSONResult(map[string]any{
		"group_id":          groupID,
		"recipient_user_id": toUser.ID,
		"recipient_name":    b.RecipientName,
		"handle":            b.Handle,
		"amount_minor":      b.AmountMinor,
		"currency":          ledger.DefaultCurrency,
		"amount_formatted":  formatMCPMoney(b.AmountMinor, ledger.DefaultCurrency),
		"note":              b.Note,
		"mobile_deep_link":  b.MobileDeepLink,
		"desktop_url":       b.DesktopURL,
		"url":               mcpGroupLedgerURL(s.publicURL, groupID),
	})
}
