package api

import (
	"context"
	"database/sql"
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

func mcpReadOnlyAnnotations(title string) *mcp.ToolAnnotations {
	destructive := false
	openWorld := false
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    true,
		DestructiveHint: &destructive,
		IdempotentHint:  true,
		OpenWorldHint:   &openWorld,
	}
}

func (s *server) registerMCPReadTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_groups",
		Title:       "List Groups",
		Description: "Lists all SplitLedger groups the signed-in user belongs to, including group ID, name, primary currency, default split rule, categories, member roster, and web URL.",
		Annotations: mcpReadOnlyAnnotations("List Groups"),
	}, s.mcpListGroups)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_group_summary",
		Title:       "Get Group Summary",
		Description: "Returns exact per-member net balances, suggested debt-simplifying transfers, group categories, mcp_window metadata, and recent open-cycle ledger items visible within the caller's MCP visibility window (default limit 25, max 100).",
		Meta:        mcpUIToolMeta(mcpUIBalanceSummaryURI),
		Annotations: mcpReadOnlyAnnotations("Get Group Summary"),
	}, s.mcpGetGroupSummary)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_expenses",
		Title:       "Search Expenses",
		Description: "Searches and filters a group's expenses and linked refunds strictly within the caller's MCP visibility window (rolling history days or open cycle). Supports query text or amount, tag, category, date_from/date_to (YYYY-MM-DD), payer (user_id, name, or email), settled status, and cursor pagination.",
		Annotations: mcpReadOnlyAnnotations("Search Expenses"),
	}, s.mcpSearchExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_expense_detail",
		Title:       "Get Expense Detail",
		Description: "Returns full detail for one expense within the caller's MCP visibility window, including splits, optional itemized line items/tax/tip, linked refunds, comments, reactions, FX metadata, settlement status, adjustments, and chronological edit history. Excludes raw receipt image bytes. Returns outside_mcp_window with a web link if outside the visibility window.",
		Annotations: mcpReadOnlyAnnotations("Get Expense Detail"),
	}, s.mcpGetExpenseDetail)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_monthly_spending",
		Title:       "Get Monthly Spending",
		Description: "Returns unrestricted aggregated monthly spending totals (gross, confirmed refunds, net, pending refunds) broken down by category and tag for any YYYY-MM month. Contains aggregate totals only — never individual line-item payees, descriptions, notes, or merchants.",
		Meta:        mcpUIToolMeta(mcpUIMonthlySpendingURI),
		Annotations: mcpReadOnlyAnnotations("Get Monthly Spending"),
	}, s.mcpGetMonthlySpending)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_recurring_bills",
		Title:       "List Recurring Bills",
		Description: "Lists active recurring bill rules for a group with due/upcoming status, schedule, usual payer, and linked historical expense details filtered by the caller's MCP visibility window.",
		Annotations: mcpReadOnlyAnnotations("List Recurring Bills"),
	}, s.mcpListRecurringBills)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "check_duplicate_expenses",
		Title:       "Check Duplicate Expenses",
		Description: "Checks for possible duplicate expenses matching a candidate date (YYYY-MM-DD), decimal amount, currency, payee, and optional description. Matches outside the caller's MCP visibility window are redacted to { outside_mcp_window: true }.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":           map[string]any{"type": "string", "description": "Group identifier."},
				"date":               map[string]any{"type": "string", "description": "Candidate expense date (YYYY-MM-DD)."},
				"amount":             map[string]any{"type": []string{"string", "number"}, "description": "Candidate decimal amount (e.g. \"42.50\" for USD, \"1500\" for JPY). Never pre-multiply into cents."},
				"currency":           map[string]any{"type": "string", "description": "Optional ISO currency code (USD or JPY). Defaults to the group's primary currency."},
				"payee":              map[string]any{"type": "string", "description": "Candidate payee or merchant name."},
				"description":        map[string]any{"type": "string", "description": "Optional candidate description or note."},
				"exclude_expense_id": map[string]any{"type": "string", "description": "Optional expense ID to exclude from duplicate matches."},
			},
			"required":             []string{"group_id", "date", "amount"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("Check Duplicate Expenses"),
	}, s.mcpCheckDuplicateExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_venmo_settle_link",
		Title:       "Get Venmo Settle Link",
		Description: "Generates a Venmo settle-up deep link for a USD group. Returns an error for non-USD groups (Venmo is USD-only). If amount is omitted, uses the caller's current balance owed to the recipient.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":  map[string]any{"type": "string", "description": "Group identifier."},
				"to_member": map[string]any{"type": "string", "description": "Recipient user_id, email, or unique display name within the group."},
				"amount":    map[string]any{"type": []string{"string", "number"}, "description": "Optional USD decimal amount (e.g. \"25.00\"). Defaults to the amount currently owed to the recipient."},
				"note":      map[string]any{"type": "string", "description": "Optional Venmo payment note."},
			},
			"required":             []string{"group_id", "to_member"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("Get Venmo Settle Link"),
	}, s.mcpGetVenmoSettleLink)
}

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
		return mcpErrorResult("service_unavailable", "database unavailable", nil)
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
		return mcpErrorResult("internal_error", "failed to list groups", nil)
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
			var cat, payee, itemURL string
			var tags []string
			if parentVisible {
				payee = parent.Payee
				cat = strings.TrimSpace(parent.Category)
				if cat == "" {
					cat = ledger.DefaultFallbackCategory
				}
				tags = parseTagsJSON(parent.TagsJson)
				itemURL = mcpExpenseURL(s.publicURL, group.ID, r.ExpenseID)
			}
			recent = append(recent, mcpSummaryLedgerItem{
				ItemType:         "refund",
				ID:               r.ID,
				ParentExpenseID:  r.ExpenseID,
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

		payload = map[string]any{
			"group_id":                 group.ID,
			"group_name":               group.Name,
			"primary_currency":         curr,
			"simplify_debts":           group.SimplifyDebts == 1,
			"categories":               parseGroupCategoriesJSON(group.CategoriesJson),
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
		return mcpErrorResult("internal_error", "failed to load group summary", nil)
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 3. search_expenses
// ---------------------------------------------------------------------------

type mcpSearchExpensesInput struct {
	GroupID        string `json:"group_id" jsonschema:"Group identifier."`
	Query          string `json:"query,omitempty" jsonschema:"Optional search text matching payee, description, category, comments, or amount."`
	Tag            string `json:"tag,omitempty" jsonschema:"Optional tag filter."`
	Category       string `json:"category,omitempty" jsonschema:"Optional category filter."`
	DateFrom       string `json:"date_from,omitempty" jsonschema:"Optional inclusive start date (YYYY-MM-DD)."`
	DateTo         string `json:"date_to,omitempty" jsonschema:"Optional inclusive end date (YYYY-MM-DD)."`
	Payer          string `json:"payer,omitempty" jsonschema:"Optional payer user_id, email, or unique display name."`
	Settled        *bool  `json:"settled,omitempty" jsonschema:"Optional filter: true for settled items only, false for open-cycle items only."`
	IncludeRefunds *bool  `json:"include_refunds,omitempty" jsonschema:"Whether to include linked refunds (default true)."`
	Limit          int    `json:"limit,omitempty" jsonschema:"Max items to return (default 25, max 100)."`
	Cursor         string `json:"cursor,omitempty" jsonschema:"Opaque pagination cursor from a previous call."`
}

type mcpSearchExpenseFilter struct {
	Query          string
	Tag            string
	Category       string
	DateFrom       string
	DateTo         string
	PayerRef       string
	Settled        *bool
	IncludeRefunds bool
	Limit          int
	Cursor         *mcpCursorPayload
}

type mcpSearchItem struct {
	ItemType                     string   `json:"item_type"`
	ID                           string   `json:"id"`
	ParentExpenseID              string   `json:"parent_expense_id,omitempty"`
	Date                         string   `json:"date"`
	Payee                        string   `json:"payee,omitempty"`
	Description                  string   `json:"description,omitempty"`
	Title                        string   `json:"title"`
	Category                     string   `json:"category"`
	Tags                         []string `json:"tags"`
	AmountMinor                  int64    `json:"amount_minor"`
	Currency                     string   `json:"currency"`
	AmountFormatted              string   `json:"amount_formatted"`
	OriginalAmountMinor          *int64   `json:"original_amount_minor,omitempty"`
	OriginalCurrency             string   `json:"original_currency,omitempty"`
	PaidByUserID                 string   `json:"paid_by_user_id"`
	PaidByName                   string   `json:"paid_by_name"`
	SplitMode                    string   `json:"split_mode,omitempty"`
	Status                       string   `json:"status,omitempty"`
	UserNetMinor                 int64    `json:"user_net_minor"`
	UserNetFormatted             string   `json:"user_net_formatted"`
	Settled                      bool     `json:"settled"`
	HasOpenAdjustment            bool     `json:"has_open_adjustment,omitempty"`
	OpenAdjustmentDeltaMinor     int64    `json:"open_adjustment_delta_minor,omitempty"`
	OpenAdjustmentDeltaFormatted string   `json:"open_adjustment_delta_formatted,omitempty"`
	CreatedAt                    string   `json:"created_at"`
	URL                          string   `json:"url,omitempty"`
}

func (s *server) mcpSearchExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchExpensesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	var dateFrom, dateTo string
	if strings.TrimSpace(in.DateFrom) != "" {
		d, err := validateISODate(in.DateFrom)
		if err != nil {
			return mcpErrorResult("validation_error", "date_from: "+err.Error(), nil)
		}
		dateFrom = d
	}
	if strings.TrimSpace(in.DateTo) != "" {
		d, err := validateISODate(in.DateTo)
		if err != nil {
			return mcpErrorResult("validation_error", "date_to: "+err.Error(), nil)
		}
		dateTo = d
	}
	if dateFrom != "" && dateTo != "" && dateFrom > dateTo {
		return mcpErrorResult("validation_error", "date_from must not be after date_to", nil)
	}
	cursor, err := decodeMCPCursor(in.Cursor)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	includeRefunds := true
	if in.IncludeRefunds != nil {
		includeRefunds = *in.IncludeRefunds
	}

	filter := mcpSearchExpenseFilter{
		Query:          strings.ToLower(strings.TrimSpace(in.Query)),
		Category:       strings.Join(strings.Fields(in.Category), " "),
		DateFrom:       dateFrom,
		DateTo:         dateTo,
		PayerRef:       strings.TrimSpace(in.Payer),
		Settled:        in.Settled,
		IncludeRefunds: includeRefunds,
		Limit:          normalizeMCPLimit(in.Limit),
		Cursor:         cursor,
	}
	if strings.TrimSpace(in.Tag) != "" {
		if nt := ledger.NormalizeTags([]string{in.Tag}); len(nt) > 0 {
			filter.Tag = nt[0]
		}
	}

	now := time.Now().UTC()
	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		items, totalCount, nextCursor, hasMore, win, err := s.searchGroupItemsMCPTx(ctx, q, group, caller.ID, filter, now)
		if err != nil {
			return err
		}
		payload = map[string]any{
			"group_id":    group.ID,
			"group_name":  group.Name,
			"items":       items,
			"total_count": totalCount,
			"has_more":    hasMore,
			"next_cursor": nextCursor,
			"mcp_window":  win.Meta(),
			"url":         mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPValidation) {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp search_expenses failed: %v", err)
		return mcpErrorResult("internal_error", "failed to search expenses", nil)
	}

	return mcpJSONResult(payload)
}

var errMCPValidation = errors.New("validation error")

// searchGroupItemsMCPTx is the dedicated filter + keyset pagination helper enforcing Section 7.6.
func (s *server) searchGroupItemsMCPTx(
	ctx context.Context,
	q *sqlc.Queries,
	group sqlc.Group,
	callerID string,
	f mcpSearchExpenseFilter,
	now time.Time,
) ([]mcpSearchItem, int, string, bool, *mcpVisibilityWindow, error) {
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return nil, 0, "", false, nil, err
	}
	var payerID string
	if f.PayerRef != "" {
		m, err := resolveMCPGroupMember(members, f.PayerRef)
		if err != nil {
			return nil, 0, "", false, nil, fmt.Errorf("%w: %s", errMCPValidation, err.Error())
		}
		payerID = m.ID
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		return nil, 0, "", false, nil, err
	}
	win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, callerID, now)
	if err != nil {
		return nil, 0, "", false, nil, err
	}

	var commentsByExp map[string][]string
	if f.Query != "" {
		allComments, err := q.ListGroupComments(ctx, group.ID)
		if err != nil {
			return nil, 0, "", false, nil, err
		}
		commentsByExp = make(map[string][]string)
		for _, c := range allComments {
			commentsByExp[c.ExpenseID] = append(commentsByExp[c.ExpenseID], c.Body)
		}
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}

	type expVisState struct {
		visible bool
		settled bool
	}
	expByID := make(map[string]sqlc.Expense, len(dd.expRows))
	expStateByID := make(map[string]expVisState, len(dd.expRows))
	matched := make([]mcpSearchItem, 0)

	for _, exp := range dd.expRows {
		expByID[exp.ID] = exp
		if exp.DeletedAt.Valid {
			expStateByID[exp.ID] = expVisState{visible: false, settled: false}
			continue
		}
		spRows := dd.splitsByExp[exp.ID]
		// Strictly enforce Section 7.6 visibility window once per expense before matching or returning.
		settled := win.IsExpenseSettledForCaller(exp, spRows)
		visible := (exp.ExpenseDate != "" && exp.ExpenseDate >= win.rollingCutoffDate) || !settled
		expStateByID[exp.ID] = expVisState{visible: visible, settled: settled}
		if !visible {
			continue
		}
		if f.Settled != nil && settled != *f.Settled {
			continue
		}
		if payerID != "" && exp.PaidByUserID != payerID {
			continue
		}
		if f.DateFrom != "" && exp.ExpenseDate < f.DateFrom {
			continue
		}
		if f.DateTo != "" && exp.ExpenseDate > f.DateTo {
			continue
		}
		cat := strings.TrimSpace(exp.Category)
		if cat == "" {
			cat = ledger.DefaultFallbackCategory
		}
		if !matchesCategoryFilter(cat, f.Category) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if !matchesTagFilter(tags, f.Tag) {
			continue
		}
		if f.Query != "" {
			fields := append([]string{exp.Payee, exp.Description, cat}, commentsByExp[exp.ID]...)
			fields = appendAmountSearchCandidates(fields, exp.AmountMinor, exp.Currency)
			fields = appendOptionalFXAmountCandidates(fields, exp.OriginalAmountMinor, exp.OriginalCurrency)
			if !matchesQueryFilter(f.Query, fields...) {
				continue
			}
		}

		dom := expenseModelToDomain(exp, spRows)
		var userNet int64
		if dom.PaidByUserID == callerID || dom.OwedByUser[callerID] != 0 {
			userNet = ledger.ExpenseUserNet(dom, callerID)
		}
		var origAmt *int64
		var origCurr string
		if exp.OriginalAmountMinor.Valid {
			v := exp.OriginalAmountMinor.Int64
			origAmt = &v
		}
		if exp.OriginalCurrency.Valid {
			origCurr = exp.OriginalCurrency.String
		}

		item := mcpSearchItem{
			ItemType:            "expense",
			ID:                  exp.ID,
			Date:                exp.ExpenseDate,
			Payee:               exp.Payee,
			Description:         exp.Description,
			Title:               expenseDisplayTitle(exp.Payee, exp.Description),
			Category:            cat,
			Tags:                tags,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			AmountFormatted:     formatMCPMoney(exp.AmountMinor, exp.Currency),
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			PaidByUserID:        exp.PaidByUserID,
			PaidByName:          members.Names[exp.PaidByUserID],
			SplitMode:           exp.SplitMode,
			UserNetMinor:        userNet,
			UserNetFormatted:    formatMCPSignedMoney(userNet, exp.Currency),
			Settled:             settled,
			CreatedAt:           exp.CreatedAt,
			URL:                 mcpExpenseURL(s.publicURL, group.ID, exp.ID),
		}
		if win.callerOpenAdjExpIDs[exp.ID] {
			delta := win.callerOpenAdjDeltaByExp[exp.ID]
			item.HasOpenAdjustment = true
			item.OpenAdjustmentDeltaMinor = delta
			item.OpenAdjustmentDeltaFormatted = formatMCPSignedMoney(delta, groupCurr)
		}
		matched = append(matched, item)
	}

	if f.IncludeRefunds {
		for _, r := range dd.refundRows {
			if r.DeletedAt.Valid {
				continue
			}
			settled := win.IsRefundSettledForCaller(r, nil)
			visible := (r.RefundDate != "" && r.RefundDate >= win.rollingCutoffDate) || !settled
			if !visible {
				continue
			}
			if f.Settled != nil && settled != *f.Settled {
				continue
			}
			if payerID != "" && r.ReceivedByUserID != payerID {
				continue
			}
			if f.DateFrom != "" && r.RefundDate < f.DateFrom {
				continue
			}
			if f.DateTo != "" && r.RefundDate > f.DateTo {
				continue
			}

			// Never read, filter, or return fields from an out-of-window or deleted parent expense.
			parent, hasParent := expByID[r.ExpenseID]
			parentVisible := hasParent && !parent.DeletedAt.Valid && expStateByID[r.ExpenseID].visible
			var parentPayee, parentDesc, cat, itemURL string
			var tags []string
			if parentVisible {
				parentPayee = parent.Payee
				parentDesc = parent.Description
				cat = strings.TrimSpace(parent.Category)
				if cat == "" {
					cat = ledger.DefaultFallbackCategory
				}
				tags = parseTagsJSON(parent.TagsJson)
				itemURL = mcpExpenseURL(s.publicURL, group.ID, r.ExpenseID)
			}
			if f.Category != "" && (!parentVisible || !matchesCategoryFilter(cat, f.Category)) {
				continue
			}
			if f.Tag != "" && (!parentVisible || !matchesTagFilter(tags, f.Tag)) {
				continue
			}
			if f.Query != "" {
				fields := []string{r.Description}
				if parentVisible {
					fields = append(fields, parentPayee, parentDesc, cat)
				}
				fields = appendAmountSearchCandidates(fields, r.AmountMinor, r.Currency)
				if !matchesQueryFilter(f.Query, fields...) {
					continue
				}
			}

			domR := refundModelToDomain(r)
			var userNet int64
			if domR.ReceivedByUserID == callerID || domR.CreditedByUser[callerID] != 0 {
				userNet = ledger.RefundUserNet(domR, callerID)
			}
			if tags == nil {
				tags = []string{}
			}
			matched = append(matched, mcpSearchItem{
				ItemType:         "refund",
				ID:               r.ID,
				ParentExpenseID:  r.ExpenseID,
				Date:             r.RefundDate,
				Payee:            parentPayee,
				Description:      r.Description,
				Title:            r.Description,
				Category:         cat,
				Tags:             tags,
				AmountMinor:      r.AmountMinor,
				Currency:         r.Currency,
				AmountFormatted:  formatMCPMoney(r.AmountMinor, r.Currency),
				PaidByUserID:     r.ReceivedByUserID,
				PaidByName:       members.Names[r.ReceivedByUserID],
				Status:           r.Status,
				UserNetMinor:     userNet,
				UserNetFormatted: formatMCPSignedMoney(userNet, r.Currency),
				Settled:          settled,
				CreatedAt:        r.CreatedAt,
				URL:              itemURL,
			})
		}
	}

	slices.SortFunc(matched, func(a, b mcpSearchItem) int {
		if a.Date != b.Date {
			return strings.Compare(b.Date, a.Date)
		}
		if a.CreatedAt != b.CreatedAt {
			return strings.Compare(b.CreatedAt, a.CreatedAt)
		}
		return strings.Compare(b.ID, a.ID)
	})

	total := len(matched)
	start := 0
	if f.Cursor != nil {
		start = total
		for i, item := range matched {
			if cmpMCPKeyset(item.Date, item.CreatedAt, item.ID, f.Cursor) < 0 {
				start = i
				break
			}
		}
	}
	if start >= total {
		return []mcpSearchItem{}, total, "", false, win, nil
	}
	end := start + f.Limit
	hasMore := false
	nextCursor := ""
	if end < total {
		hasMore = true
		last := matched[end-1]
		nextCursor = encodeMCPCursor(last.Date, last.CreatedAt, last.ID)
	} else {
		end = total
	}
	return matched[start:end], total, nextCursor, hasMore, win, nil
}

// ---------------------------------------------------------------------------
// 4. get_expense_detail
// ---------------------------------------------------------------------------

type mcpGetExpenseDetailInput struct {
	GroupID   string `json:"group_id" jsonschema:"Group identifier."`
	ExpenseID string `json:"expense_id" jsonschema:"Expense identifier."`
}

func (s *server) mcpGetExpenseDetail(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetExpenseDetailInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	expenseID := strings.TrimSpace(in.ExpenseID)
	if groupID == "" || expenseID == "" {
		return mcpErrorResult("validation_error", "group_id and expense_id are required", nil)
	}
	now := time.Now().UTC()

	var (
		outsideWin *mcpWindowMeta
		payload    map[string]any
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: group.ID,
		})
		if err != nil {
			return err
		}
		spRows, err := q.ListExpenseSplits(ctx, exp.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(exp, spRows) {
			meta := win.Meta()
			outsideWin = &meta
			return nil
		}

		detail, err := s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
		if err != nil {
			return err
		}

		splits := make([]map[string]any, 0, len(detail.Splits))
		for _, sp := range detail.Splits {
			splits = append(splits, map[string]any{
				"user_id":        sp.UserID,
				"user_name":      sp.UserName,
				"owed_minor":     sp.OwedMinor,
				"owed_formatted": formatMCPMoney(sp.OwedMinor, detail.Currency),
				"share_value":    sp.ShareValue,
			})
		}

		items := make([]map[string]any, 0, len(detail.Items))
		for _, it := range detail.Items {
			items = append(items, map[string]any{
				"id":               it.ID,
				"name":             it.Name,
				"amount_minor":     it.AmountMinor,
				"amount_formatted": formatMCPMoney(it.AmountMinor, detail.Currency),
				"quantity":         it.Quantity,
				"assigned_to":      it.AssignedUserIDs,
			})
		}

		refunds := make([]map[string]any, 0, len(detail.Refunds))
		for _, rf := range detail.Refunds {
			refunds = append(refunds, map[string]any{
				"id":                  rf.ID,
				"description":         rf.Description,
				"refund_date":         rf.RefundDate,
				"amount_minor":        rf.AmountMinor,
				"currency":            rf.Currency,
				"amount_formatted":    formatMCPMoney(rf.AmountMinor, rf.Currency),
				"received_by_user_id": rf.ReceivedByUserID,
				"received_by_name":    rf.ReceivedByName,
				"status":              rf.Status,
				"mode":                rf.Mode,
				"user_net_minor":      rf.UserNetMinor,
				"user_net_formatted":  formatMCPSignedMoney(rf.UserNetMinor, rf.Currency),
				"credited_by_user":    rf.CreditedByUser,
			})
		}

		payload = map[string]any{
			"id":                        detail.ID,
			"group_id":                  detail.GroupID,
			"payee":                     detail.Payee,
			"description":               detail.Description,
			"icon":                      detail.Icon,
			"category":                  detail.Category,
			"tags":                      detail.Tags,
			"expense_date":              detail.ExpenseDate,
			"amount_minor":              detail.AmountMinor,
			"currency":                  detail.Currency,
			"amount_formatted":          formatMCPMoney(detail.AmountMinor, detail.Currency),
			"tax_minor":                 detail.TaxMinor,
			"tax_formatted":             formatMCPMoney(detail.TaxMinor, detail.Currency),
			"tip_minor":                 detail.TipMinor,
			"tip_formatted":             formatMCPMoney(detail.TipMinor, detail.Currency),
			"paid_by_user_id":           detail.PaidByUserID,
			"paid_by_name":              detail.PaidByName,
			"split_mode":                detail.SplitMode,
			"user_net_minor":            detail.UserNetMinor,
			"user_net_formatted":        formatMCPSignedMoney(detail.UserNetMinor, detail.Currency),
			"caller_is_participant":     detail.CallerIsParticipant,
			"settlement_status":         detail.SettlementStatus,
			"settled_participant_names": detail.SettledParticipantNames,
			"open_participant_names":    detail.OpenParticipantNames,
			"deleted_at":                detail.DeletedAt,
			"has_receipt":               detail.ReceiptURI != "",
			"splits":                    splits,
			"items":                     items,
			"refunds":                   refunds,
			"comments":                  detail.Comments,
			"reactions":                 detail.Reactions,
			"adjustments":               detail.Adjustments,
			"open_adjustment":           detail.OpenAdjustment,
			"history":                   sanitizeMCPHistory(detail.History),
			"recurring_rule_id":         detail.RecurringRuleID,
			"created_at":                detail.CreatedAt,
			"updated_at":                detail.UpdatedAt,
			"mcp_window":                win.Meta(),
			"url":                       mcpExpenseURL(s.publicURL, group.ID, detail.ID),
		}
		if detail.OriginalAmountMinor != nil && detail.OriginalCurrency != "" {
			payload["original_amount_minor"] = *detail.OriginalAmountMinor
			payload["original_currency"] = detail.OriginalCurrency
			payload["original_amount_formatted"] = formatMCPMoney(*detail.OriginalAmountMinor, detail.OriginalCurrency)
			payload["fx_rate"] = detail.FXRate
			payload["fx_rate_date"] = detail.FXRateDate
			payload["fx_source"] = detail.FXSource
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return mcpErrorResult("not_found", "expense not found", nil)
		}
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp get_expense_detail failed: %v", err)
		return mcpErrorResult("internal_error", "failed to load expense detail", nil)
	}
	if outsideWin != nil {
		return mcpOutsideWindowResult(s.publicURL, groupID, expenseID, *outsideWin)
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 5. get_monthly_spending (NO history limit — aggregates only)
// ---------------------------------------------------------------------------

type mcpGetMonthlySpendingInput struct {
	GroupID  string `json:"group_id" jsonschema:"Group identifier."`
	Month    string `json:"month" jsonschema:"Calendar month in YYYY-MM format (no history limit; returns aggregated totals only)."`
	Category string `json:"category,omitempty" jsonschema:"Optional category filter."`
	Tag      string `json:"tag,omitempty" jsonschema:"Optional tag filter."`
}

func (s *server) mcpGetMonthlySpending(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetMonthlySpendingInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}

	_, group, err := s.requireGroupMember(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}
	curr := strings.TrimSpace(group.Currency)
	if curr == "" {
		curr = ledger.DefaultCurrency
	}

	res, err := s.handleGetSpending(ctx, &spendingInput{
		GroupID:  group.ID,
		Month:    in.Month,
		Category: in.Category,
		Tag:      in.Tag,
	})
	if err != nil {
		return mcpFromHumaError(err)
	}

	sum := res.Body
	byCategory := make([]map[string]any, 0, len(sum.ByCategory))
	for _, c := range sum.ByCategory {
		byCategory = append(byCategory, map[string]any{
			"category":                    c.Category,
			"gross_spend_minor":           c.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(c.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     c.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(c.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             c.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(c.NetSpendMinor, curr),
			"pending_refunds_minor":       c.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(c.PendingRefundsMinor, curr),
		})
	}

	byTag := make([]map[string]any, 0, len(sum.ByTag))
	for _, tg := range sum.ByTag {
		byTag = append(byTag, map[string]any{
			"tag":                         tg.Tag,
			"gross_spend_minor":           tg.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(tg.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     tg.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(tg.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             tg.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(tg.NetSpendMinor, curr),
			"pending_refunds_minor":       tg.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(tg.PendingRefundsMinor, curr),
		})
	}

	return mcpJSONResult(map[string]any{
		"group_id":                    sum.GroupID,
		"group_name":                  group.Name,
		"month":                       sum.Month,
		"currency":                    curr,
		"active_category":             sum.ActiveCategory,
		"active_tag":                  sum.ActiveTag,
		"available_categories":        sum.AvailableCategories,
		"available_tags":              sum.AvailableTags,
		"gross_spend_minor":           sum.GrossSpendMinor,
		"gross_spend_formatted":       formatMCPMoney(sum.GrossSpendMinor, curr),
		"confirmed_refunds_minor":     sum.ConfirmedRefundsMinor,
		"confirmed_refunds_formatted": formatMCPMoney(sum.ConfirmedRefundsMinor, curr),
		"net_spend_minor":             sum.NetSpendMinor,
		"net_spend_formatted":         formatMCPMoney(sum.NetSpendMinor, curr),
		"pending_refunds_minor":       sum.PendingRefundsMinor,
		"pending_refunds_formatted":   formatMCPMoney(sum.PendingRefundsMinor, curr),
		"by_category":                 byCategory,
		"by_tag":                      byTag,
		"history_limit_applied":       false,
		"url":                         mcpSpendingURL(s.publicURL, group.ID, sum.Month),
	})
}

// ---------------------------------------------------------------------------
// 6. list_recurring_bills
// ---------------------------------------------------------------------------

type mcpListRecurringBillsInput struct {
	GroupID string `json:"group_id" jsonschema:"Group identifier."`
	AsOf    string `json:"as_of,omitempty" jsonschema:"Optional YYYY-MM-DD date to evaluate due status (defaults to server UTC today)."`
}

func (s *server) mcpListRecurringBills(ctx context.Context, _ *mcp.CallToolRequest, in mcpListRecurringBillsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	asOf, err := resolveAsOfDate(in.AsOf)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	now := time.Now().UTC()

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		counts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit)
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		allExps, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		expsByRule := make(map[string][]sqlc.Expense)
		for _, exp := range allExps {
			if exp.DeletedAt.Valid || !exp.RecurringRuleID.Valid || exp.RecurringRuleID.String == "" {
				continue
			}
			expsByRule[exp.RecurringRuleID.String] = append(expsByRule[exp.RecurringRuleID.String], exp)
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}

		rules := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			if r.Active != 1 {
				continue
			}
			dto := recurringRuleToDTO(r, members.Names, asOf)
			dto.InstanceCount = counts[r.ID]

			visibleLinked := make([]map[string]any, 0)
			hiddenCount := 0
			for _, exp := range expsByRule[r.ID] {
				spRows := splitsByExp[exp.ID]
				settled := win.IsExpenseSettledForCaller(exp, spRows)
				visible := (exp.ExpenseDate != "" && exp.ExpenseDate >= win.rollingCutoffDate) || !settled
				if !visible {
					hiddenCount++
					continue
				}
				visibleLinked = append(visibleLinked, map[string]any{
					"id":               exp.ID,
					"expense_date":     exp.ExpenseDate,
					"payee":            exp.Payee,
					"amount_minor":     exp.AmountMinor,
					"currency":         exp.Currency,
					"amount_formatted": formatMCPMoney(exp.AmountMinor, exp.Currency),
					"settled":          settled,
					"url":              mcpExpenseURL(s.publicURL, group.ID, exp.ID),
				})
			}

			status := "upcoming"
			if dto.IsDue {
				status = "due"
			}
			rules = append(rules, map[string]any{
				"id":                       dto.ID,
				"group_id":                 dto.GroupID,
				"payee":                    dto.Payee,
				"description":              dto.Description,
				"category":                 dto.Category,
				"tags":                     dto.Tags,
				"amount_minor":             dto.AmountMinor,
				"currency":                 dto.Currency,
				"amount_formatted":         formatMCPMoney(dto.AmountMinor, dto.Currency),
				"paid_by_user_id":          dto.PaidByUserID,
				"paid_by_name":             dto.PaidByName,
				"split_mode":               dto.SplitMode,
				"frequency":                dto.Frequency,
				"day_of_month":             dto.DayOfMonth,
				"next_run_date":            dto.NextRunDate,
				"is_due":                   dto.IsDue,
				"status":                   status,
				"instance_count":           dto.InstanceCount,
				"linked_expenses":          visibleLinked,
				"older_hidden_match_count": hiddenCount,
				"url":                      mcpRecurringRuleURL(s.publicURL, group.ID, dto.ID),
			})
		}

		payload = map[string]any{
			"group_id":   group.ID,
			"group_name": group.Name,
			"as_of":      asOf,
			"rules":      rules,
			"mcp_window": win.Meta(),
			"url":        mcpRecurringURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp list_recurring_bills failed: %v", err)
		return mcpErrorResult("internal_error", "failed to list recurring bills", nil)
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 7. check_duplicate_expenses
// ---------------------------------------------------------------------------

type mcpCheckDuplicatesInput struct {
	GroupID          string          `json:"group_id"`
	Date             string          `json:"date"`
	Amount           json.RawMessage `json:"amount"`
	Currency         string          `json:"currency,omitempty"`
	Payee            string          `json:"payee,omitempty"`
	Description      string          `json:"description,omitempty"`
	ExcludeExpenseID string          `json:"exclude_expense_id,omitempty"`
}

func (s *server) mcpCheckDuplicateExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpCheckDuplicatesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	payee, desc, err := validatePayeeAndDescription(in.Payee, in.Description)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	expDate, err := validateISODate(in.Date)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	now := time.Now().UTC()
	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		if err := checkRateLimit(s.dupCheckLimiter, caller.ID, "too many duplicate checks"); err != nil {
			return err
		}
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}
		curr := groupCurr
		if strings.TrimSpace(in.Currency) != "" {
			c, err := ledger.ValidateSupportedCurrency(in.Currency)
			if err != nil {
				return fmt.Errorf("%w: %s", errMCPValidation, err.Error())
			}
			curr = c
		}
		if curr != groupCurr {
			return fmt.Errorf("%w: duplicate checks require the group's primary currency (%s), got %s", errMCPValidation, groupCurr, curr)
		}
		amountMinor, _, err := parseMCPAmountRaw(in.Amount, curr, false)
		if err != nil {
			return fmt.Errorf("%w: %s", errMCPValidation, err.Error())
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		matches, fingerprint, err := s.findDuplicateMatchesMCPTx(ctx, q, group.ID, members, win, payee, desc, expDate, amountMinor, strings.TrimSpace(in.ExcludeExpenseID), curr)
		if err != nil {
			return err
		}
		payload = map[string]any{
			"group_id":         group.ID,
			"fingerprint":      fingerprint,
			"amount_minor":     amountMinor,
			"currency":         curr,
			"amount_formatted": formatMCPMoney(amountMinor, curr),
			"matches":          matches,
			"has_duplicates":   len(matches) > 0,
			"mcp_window":       win.Meta(),
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPValidation) {
			return mcpErrorResult("validation_error", strings.TrimPrefix(err.Error(), errMCPValidation.Error()+": "), nil)
		}
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp check_duplicate_expenses failed: %v", err)
		return mcpErrorResult("internal_error", "failed to check duplicate expenses", nil)
	}

	return mcpJSONResult(payload)
}

// findDuplicateMatchesMCPTx runs SplitLedger's duplicate detector and redacts
// any match outside the caller's Section 7.6 visibility window to { outside_mcp_window: true }.
// excludeID is applied only to visible in-window matches so callers cannot probe
// out-of-window expense existence via exclusion.
// Reused by PR 4's add_expense duplicate guard.
func (s *server) findDuplicateMatchesMCPTx(
	ctx context.Context,
	q *sqlc.Queries,
	groupID string,
	members groupMembersData,
	win *mcpVisibilityWindow,
	payee, desc, expDate string,
	amountMinor int64,
	excludeID string,
	currency string,
) ([]map[string]any, string, error) {
	parsedDate, err := time.Parse("2006-01-02", expDate)
	if err != nil {
		return nil, "", err
	}
	minDate := parsedDate.AddDate(0, 0, -ledger.DuplicateDateWindowDays).Format("2006-01-02")
	maxDate := parsedDate.AddDate(0, 0, ledger.DuplicateDateWindowDays).Format("2006-01-02")
	fingerprint := ledger.ExpenseFingerprint(expDate, amountMinor, expenseMatchKey(payee, desc))

	candidates, err := q.ListDuplicateCandidateExpenses(ctx, sqlc.ListDuplicateCandidateExpensesParams{
		GroupID:     groupID,
		Fingerprint: fingerprint,
		MinDate:     minDate,
		MaxDate:     maxDate,
	})
	if err != nil {
		return nil, "", err
	}
	candidateByID := make(map[string]sqlc.Expense, len(candidates))
	existing := make([]ledger.DuplicateExisting, 0, len(candidates))
	for _, ex := range candidates {
		candidateByID[ex.ID] = sqlc.Expense{
			ID:           ex.ID,
			GroupID:      groupID,
			Payee:        ex.Payee,
			Description:  ex.Description,
			ExpenseDate:  ex.ExpenseDate,
			AmountMinor:  ex.AmountMinor,
			PaidByUserID: ex.PaidByUserID,
		}
		existing = append(existing, ledger.DuplicateExisting{
			ExpenseID:         ex.ID,
			Payee:             ex.Payee,
			Description:       ex.Description,
			ExpenseDate:       ex.ExpenseDate,
			AmountMinor:       ex.AmountMinor,
			PaidByUserID:      ex.PaidByUserID,
			PaidByName:        members.Names[ex.PaidByUserID],
			ImportFingerprint: ex.ImportFingerprint.String,
		})
	}

	rawMatches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
		Payee:       payee,
		Description: desc,
		ExpenseDate: expDate,
		AmountMinor: amountMinor,
		Fingerprint: fingerprint,
	}, existing)
	if len(rawMatches) > maxDuplicateMatches {
		rawMatches = rawMatches[:maxDuplicateMatches]
	}

	out := make([]map[string]any, 0, len(rawMatches))
	for _, m := range rawMatches {
		exp := candidateByID[m.ExpenseID]
		spRows, err := q.ListExpenseSplits(ctx, exp.ID)
		if err != nil {
			return nil, "", err
		}
		if !win.IsExpenseVisible(exp, spRows) {
			out = append(out, map[string]any{
				"outside_mcp_window": true,
			})
			continue
		}
		if excludeID != "" && m.ExpenseID == excludeID {
			continue
		}
		out = append(out, map[string]any{
			"expense_id":       m.ExpenseID,
			"payee":            m.Payee,
			"description":      m.Description,
			"expense_date":     m.ExpenseDate,
			"amount_minor":     m.AmountMinor,
			"currency":         currency,
			"amount_formatted": formatMCPMoney(m.AmountMinor, currency),
			"paid_by_user_id":  m.PaidByUserID,
			"paid_by_name":     m.PaidByName,
			"reason":           m.Reason,
			"reason_label":     formatDuplicateReasonLabel(m.Reason, m.DayDiff),
			"day_diff":         m.DayDiff,
			"overlap_score":    m.OverlapScore,
			"url":              mcpExpenseURL(s.publicURL, groupID, m.ExpenseID),
		})
	}
	return out, fingerprint, nil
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
		_, group, err := s.requireGroupMemberTx(ctx, q, groupID)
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
		resolved, err := resolveMCPGroupMember(members, toRef)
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
