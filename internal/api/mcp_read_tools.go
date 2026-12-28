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
		Description: "Returns exact SplitLedger per-member net balances, suggested debt-simplifying transfers, group categories, mcp_window metadata, and recent open-cycle ledger items visible within the caller's MCP visibility window.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Optional max recent ledger items to return (default 25)."},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Meta:        mcpUIToolMeta(mcpUIBalanceSummaryURI),
		Annotations: mcpReadOnlyAnnotations("Get Group Summary"),
	}, s.mcpGetGroupSummary)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_expenses",
		Title:       "Search Expenses",
		Description: "Searches and filters a SplitLedger group's expenses and linked refunds within the caller's MCP visibility window. Returns matching items (including recurring_rule_id when linked) and an exact server-computed summary over all matched visible items (with by_payer reflecting gross expense amounts paid by each member).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":        map[string]any{"type": "string", "description": "Group identifier."},
				"query":           map[string]any{"type": "string", "description": "Optional search text matching payee, description, category, metadata, comments, or amount."},
				"tag":             map[string]any{"type": "string", "description": "Optional tag filter."},
				"category":        map[string]any{"type": "string", "description": "Optional category filter."},
				"date_from":       map[string]any{"type": "string", "description": "Optional inclusive start date (YYYY-MM-DD)."},
				"date_to":         map[string]any{"type": "string", "description": "Optional inclusive end date (YYYY-MM-DD)."},
				"payer":           map[string]any{"type": "string", "description": "Optional payer user_id, email, or unique display name."},
				"settled":         map[string]any{"type": "boolean", "description": "Optional filter: true for settled items only, false for open-cycle items only."},
				"include_refunds": map[string]any{"type": "boolean", "description": "Whether to include linked refunds (default true)."},
				"untagged":        map[string]any{"type": "boolean", "description": "Optional filter: true for items with no tags, false for items with at least one tag. Mutually exclusive with tag when true. On refunds, matches only when the parent expense is inside the MCP visibility window."},
				"has_receipt":     map[string]any{"type": "boolean", "description": "Optional filter: true for expenses with a receipt attached, false for expenses without a receipt. Refunds do not carry receipts and are excluded whenever has_receipt is set."},
				"refund_status":   map[string]any{"type": "string", "enum": []string{"pending", "confirmed"}, "description": "Optional filter: return matching refund items only with this status (\"pending\" or \"confirmed\"). Requires include_refunds to not be false."},
				"recurring":       map[string]any{"type": "boolean", "description": "Optional filter: true for items linked to a recurring bill rule, false for non-recurring items. On refunds, inherits the parent expense's recurring status only when the parent expense is inside the MCP visibility window."},
				"split_mode":      map[string]any{"type": "string", "enum": []string{"shared", "personal", "equal", "exact", "percent", "shares", "itemized"}, "description": "Optional split mode filter. \"personal\" matches personal expenses; \"shared\" matches all non-personal expenses; exact mode matches that split mode. On refunds, inherits the parent expense's split mode only when the parent expense is inside the MCP visibility window."},
				"sort_by":         map[string]any{"type": "string", "enum": []string{"date", "amount"}, "description": "Optional sort order (default \"date\", newest first; \"amount\" sorts highest group-currency amount first)."},
				"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Max items to return (default 25)."},
				"cursor":          map[string]any{"type": "string", "description": "Opaque pagination cursor from a previous call."},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Meta:        mcpUIToolMeta(mcpUISearchExpensesURI),
		Annotations: mcpReadOnlyAnnotations("Search Expenses"),
	}, s.mcpSearchExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_expense_detail",
		Title:       "Get Expense Detail",
		Description: "Returns full detail for one SplitLedger expense within the caller's MCP visibility window, including splits, optional itemized line items/tax/tip, linked refunds, comments, reactions, FX metadata, settlement status, adjustments, and edit history. Excludes raw receipt image bytes. Returns outside_mcp_window with a SplitLedger url if outside the visibility window.",
		Annotations: mcpReadOnlyAnnotations("Get Expense Detail"),
	}, s.mcpGetExpenseDetail)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_monthly_spending",
		Title:       "Get Monthly Spending",
		Description: "Returns unrestricted SplitLedger aggregated monthly spending totals (gross, confirmed refunds, net, pending refunds) broken down by category and tag for a single YYYY-MM month or an inclusive 1–12 month range (from_month..to_month). Optionally set involved_only=true to include only expenses involving the caller. Contains aggregate totals only — never individual line-item payees, descriptions, notes, or merchants.",
		Meta:        mcpUIToolMeta(mcpUIMonthlySpendingURI),
		Annotations: mcpReadOnlyAnnotations("Get Monthly Spending"),
	}, s.mcpGetMonthlySpending)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_recurring_bills",
		Title:       "List Recurring Bills",
		Description: "Lists active SplitLedger recurring bill rules for a group with due/upcoming status, schedule, usual payer, linked historical expense details filtered by the caller's MCP visibility window, and a 30/60/90-day upcoming_schedule projection (including has_truncated_rules/truncated_rule_ids if a long-overdue rule hits the 128-occurrence cap).",
		Meta:        mcpUIToolMeta(mcpUIRecurringBillsURI),
		Annotations: mcpReadOnlyAnnotations("List Recurring Bills"),
	}, s.mcpListRecurringBills)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "check_duplicate_expenses",
		Title:       "Check Duplicate Expenses",
		Description: "Checks 1 to 25 candidate expenses against existing SplitLedger expenses in one snapshot (ideal for receipts or statement reconciliation). Matches outside the caller's MCP visibility window are redacted to { outside_mcp_window: true }.",
		Meta:        mcpUIToolMeta(mcpUIDuplicateCheckURI),
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"candidates": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"date":               map[string]any{"type": "string", "description": "Candidate expense date (YYYY-MM-DD)."},
							"amount":             map[string]any{"type": []string{"string", "number"}, "description": "Candidate decimal amount (e.g. \"42.50\" for USD, \"1500\" for JPY). Never pre-multiply into cents."},
							"currency":           map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code (must match the group's primary currency)."},
							"payee":              map[string]any{"type": "string", "description": "Candidate payee or merchant name."},
							"description":        map[string]any{"type": "string", "description": "Optional candidate description or note."},
							"exclude_expense_id": map[string]any{"type": "string", "description": "Optional expense ID to exclude from duplicate matches."},
						},
						"required":             []string{"date", "amount"},
						"additionalProperties": false,
					},
					"description": "Candidate expenses to check for duplicates (1 to 25).",
				},
			},
			"required":             []string{"group_id", "candidates"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("Check Duplicate Expenses"),
	}, s.mcpCheckDuplicateExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_venmo_settle_link",
		Title:       "Get Venmo Settle Link",
		Description: "Generates a Venmo settle-up deep link for a USD SplitLedger group. Returns an error for non-USD groups (Venmo is USD-only). If amount is omitted, uses the caller's current balance owed to the recipient.",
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
// 3. search_expenses
// ---------------------------------------------------------------------------

type mcpSearchExpensesInput struct {
	GroupID        string `json:"group_id" jsonschema:"Group identifier."`
	Query          string `json:"query,omitempty" jsonschema:"Optional search text matching payee, description, category, metadata, comments, or amount."`
	Tag            string `json:"tag,omitempty" jsonschema:"Optional tag filter."`
	Category       string `json:"category,omitempty" jsonschema:"Optional category filter."`
	DateFrom       string `json:"date_from,omitempty" jsonschema:"Optional inclusive start date (YYYY-MM-DD)."`
	DateTo         string `json:"date_to,omitempty" jsonschema:"Optional inclusive end date (YYYY-MM-DD)."`
	Payer          string `json:"payer,omitempty" jsonschema:"Optional payer user_id, email, or unique display name."`
	Settled        *bool  `json:"settled,omitempty" jsonschema:"Optional filter: true for settled items only, false for open-cycle items only."`
	IncludeRefunds *bool  `json:"include_refunds,omitempty" jsonschema:"Whether to include linked refunds (default true)."`
	Untagged       *bool  `json:"untagged,omitempty" jsonschema:"Optional filter: true for items with no tags, false for items with at least one tag (mutually exclusive with tag when true)."`
	HasReceipt     *bool  `json:"has_receipt,omitempty" jsonschema:"Optional filter: true for expenses with receipts, false without (excludes refunds)."`
	RefundStatus   string `json:"refund_status,omitempty" jsonschema:"Optional filter: return matching refund items only (pending or confirmed)."`
	Recurring      *bool  `json:"recurring,omitempty" jsonschema:"Optional filter: true for recurring items, false for non-recurring items."`
	SplitMode      string `json:"split_mode,omitempty" jsonschema:"Optional filter: shared, personal, equal, exact, percent, shares, or itemized."`
	SortBy         string `json:"sort_by,omitempty" jsonschema:"Optional sort order: \"date\" (default, newest first) or \"amount\" (highest group-currency amount first)."`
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
	Untagged       *bool
	HasReceipt     *bool
	RefundStatus   string
	Recurring      *bool
	SplitMode      string
	SortBy         string
	Limit          int
	Cursor         *mcpCursorPayload
}

type mcpCategoryBreakdownEntry struct {
	Category        string `json:"category"`
	AmountMinor     int64  `json:"amount_minor"`
	AmountFormatted string `json:"amount_formatted"`
}

func formatMCPCategoryBreakdown(slices []ExpenseCategorySliceDTO, currency string) []mcpCategoryBreakdownEntry {
	if len(slices) == 0 {
		return nil
	}
	out := make([]mcpCategoryBreakdownEntry, len(slices))
	for i, sl := range slices {
		out[i] = mcpCategoryBreakdownEntry{
			Category:        sl.Category,
			AmountMinor:     sl.AmountMinor,
			AmountFormatted: formatMCPMoney(sl.AmountMinor, currency),
		}
	}
	return out
}

func (item mcpSearchItem) categorySlicesOrDefault() []ExpenseCategorySliceDTO {
	if len(item.CategoryBreakdown) > 0 {
		out := make([]ExpenseCategorySliceDTO, len(item.CategoryBreakdown))
		for i, sl := range item.CategoryBreakdown {
			out[i] = ExpenseCategorySliceDTO{Category: sl.Category, AmountMinor: sl.AmountMinor}
		}
		return out
	}
	cat := strings.TrimSpace(item.Category)
	if cat == "" {
		cat = ledger.DefaultFallbackCategory
	}
	return []ExpenseCategorySliceDTO{{Category: cat, AmountMinor: item.AmountMinor}}
}

type mcpSearchItem struct {
	ItemType                     string                      `json:"item_type"`
	ID                           string                      `json:"id"`
	ParentExpenseID              string                      `json:"parent_expense_id,omitempty"`
	Date                         string                      `json:"date"`
	Payee                        string                      `json:"payee,omitempty"`
	Description                  string                      `json:"description,omitempty"`
	Note                         string                      `json:"note,omitempty"`
	Title                        string                      `json:"title"`
	Category                     string                      `json:"category"`
	CategoryBreakdown            []mcpCategoryBreakdownEntry `json:"category_breakdown,omitempty"`
	Tags                         []string                    `json:"tags"`
	Metadata                     map[string]string           `json:"metadata"`
	AmountMinor                  int64                       `json:"amount_minor"`
	Currency                     string                      `json:"currency"`
	AmountFormatted              string                      `json:"amount_formatted"`
	OriginalAmountMinor          *int64                      `json:"original_amount_minor,omitempty"`
	OriginalCurrency             string                      `json:"original_currency,omitempty"`
	PaidByUserID                 string                      `json:"paid_by_user_id"`
	PaidByName                   string                      `json:"paid_by_name"`
	SplitMode                    string                      `json:"split_mode,omitempty"`
	Status                       string                      `json:"status,omitempty"`
	RefundStatus                 string                      `json:"refund_status,omitempty"`
	AgeDays                      *int                        `json:"age_days,omitempty"`
	HasReceipt                   *bool                       `json:"has_receipt,omitempty"`
	CommentCount                 *int                        `json:"comment_count,omitempty"`
	RefundCount                  *int                        `json:"refund_count,omitempty"`
	RecurringRuleID              string                      `json:"recurring_rule_id,omitempty"`
	UserNetMinor                 int64                       `json:"user_net_minor"`
	UserNetFormatted             string                      `json:"user_net_formatted"`
	Settled                      bool                        `json:"settled"`
	HasOpenAdjustment            bool                        `json:"has_open_adjustment,omitempty"`
	OpenAdjustmentDeltaMinor     int64                       `json:"open_adjustment_delta_minor,omitempty"`
	OpenAdjustmentDeltaFormatted string                      `json:"open_adjustment_delta_formatted,omitempty"`
	CreatedAt                    string                      `json:"created_at"`
	URL                          string                      `json:"url,omitempty"`
}

type mcpSearchCategorySummary struct {
	Category   string `json:"category"`
	Count      int    `json:"count"`
	TotalMinor int64  `json:"total_minor"`
	Total      string `json:"total"`
}

type mcpSearchPayerSummary struct {
	UserID     string `json:"user_id"`
	Name       string `json:"name"`
	Count      int    `json:"count"`
	TotalMinor int64  `json:"total_minor"`
	Total      string `json:"total"`
}

type mcpSearchSummary struct {
	MatchedCount             int                        `json:"matched_count"`
	ExpenseCount             int                        `json:"expense_count"`
	RefundCount              int                        `json:"refund_count"`
	Currency                 string                     `json:"currency"`
	GrossTotalMinor          int64                      `json:"gross_total_minor"`
	GrossTotal               string                     `json:"gross_total"`
	RefundsTotalMinor        int64                      `json:"refunds_total_minor"`
	RefundsTotal             string                     `json:"refunds_total"`
	PendingRefundsTotalMinor int64                      `json:"pending_refunds_total_minor"`
	PendingRefundsTotal      string                     `json:"pending_refunds_total"`
	NetTotalMinor            int64                      `json:"net_total_minor"`
	NetTotal                 string                     `json:"net_total"`
	ByCategory               []mcpSearchCategorySummary `json:"by_category"`
	ByPayer                  []mcpSearchPayerSummary    `json:"by_payer"`
}

func computeMCPSearchSummary(matched []mcpSearchItem, groupCurr, filterCategory string) mcpSearchSummary {
	var (
		expenseCount        int
		refundCount         int
		grossMinor          int64
		confirmedRefunds    int64
		pendingRefundsMinor int64
	)
	filterCat := strings.TrimSpace(filterCategory)

	type catEntry struct {
		category   string
		count      int
		totalMinor int64
	}
	type payerEntry struct {
		userID     string
		name       string
		count      int
		totalMinor int64
	}
	catMap := make(map[string]*catEntry)
	payerMap := make(map[string]*payerEntry)

	ensureCat := func(cat string) *catEntry {
		key := strings.ToLower(cat)
		e, ok := catMap[key]
		if !ok {
			e = &catEntry{category: cat}
			catMap[key] = e
		}
		return e
	}
	ensurePayer := func(userID, name string) *payerEntry {
		e, ok := payerMap[userID]
		if !ok {
			e = &payerEntry{userID: userID, name: name}
			payerMap[userID] = e
		}
		return e
	}

	for _, item := range matched {
		allSlices := item.categorySlicesOrDefault()
		var itemSlices []ExpenseCategorySliceDTO
		var matchedMinor int64
		if filterCat != "" {
			for _, sl := range allSlices {
				if matchesCategoryFilter(sl.Category, filterCat) {
					itemSlices = append(itemSlices, sl)
					matchedMinor += sl.AmountMinor
				}
			}
		} else {
			itemSlices = allSlices
			matchedMinor = item.AmountMinor
		}

		if item.ItemType == "expense" {
			expenseCount++
			grossMinor += matchedMinor
			for _, sl := range itemSlices {
				ce := ensureCat(sl.Category)
				ce.count++
				ce.totalMinor += sl.AmountMinor
			}

			pe := ensurePayer(item.PaidByUserID, item.PaidByName)
			pe.count++
			pe.totalMinor += matchedMinor
		} else if item.ItemType == "refund" {
			refundCount++
			if item.Status == string(ledger.RefundPending) {
				pendingRefundsMinor += matchedMinor
			} else {
				confirmedRefunds += matchedMinor
				for _, sl := range itemSlices {
					ce := ensureCat(sl.Category)
					ce.totalMinor -= sl.AmountMinor
				}
			}
		}
	}

	byCat := make([]mcpSearchCategorySummary, 0, len(catMap))
	for _, ce := range catMap {
		byCat = append(byCat, mcpSearchCategorySummary{
			Category:   ce.category,
			Count:      ce.count,
			TotalMinor: ce.totalMinor,
			Total:      formatMCPMoney(ce.totalMinor, groupCurr),
		})
	}
	slices.SortFunc(byCat, func(a, b mcpSearchCategorySummary) int {
		if a.TotalMinor != b.TotalMinor {
			if a.TotalMinor > b.TotalMinor {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category))
	})

	byPayer := make([]mcpSearchPayerSummary, 0, len(payerMap))
	for _, pe := range payerMap {
		byPayer = append(byPayer, mcpSearchPayerSummary{
			UserID:     pe.userID,
			Name:       pe.name,
			Count:      pe.count,
			TotalMinor: pe.totalMinor,
			Total:      formatMCPMoney(pe.totalMinor, groupCurr),
		})
	}
	slices.SortFunc(byPayer, func(a, b mcpSearchPayerSummary) int {
		if a.TotalMinor != b.TotalMinor {
			if a.TotalMinor > b.TotalMinor {
				return -1
			}
			return 1
		}
		if na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name); na != nb {
			return strings.Compare(na, nb)
		}
		return strings.Compare(a.UserID, b.UserID)
	})

	netMinor := grossMinor - confirmedRefunds
	return mcpSearchSummary{
		MatchedCount:             len(matched),
		ExpenseCount:             expenseCount,
		RefundCount:              refundCount,
		Currency:                 groupCurr,
		GrossTotalMinor:          grossMinor,
		GrossTotal:               formatMCPMoney(grossMinor, groupCurr),
		RefundsTotalMinor:        confirmedRefunds,
		RefundsTotal:             formatMCPMoney(confirmedRefunds, groupCurr),
		PendingRefundsTotalMinor: pendingRefundsMinor,
		PendingRefundsTotal:      formatMCPMoney(pendingRefundsMinor, groupCurr),
		NetTotalMinor:            netMinor,
		NetTotal:                 formatMCPMoney(netMinor, groupCurr),
		ByCategory:               byCat,
		ByPayer:                  byPayer,
	}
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

	sortBy := strings.ToLower(strings.TrimSpace(in.SortBy))
	if sortBy == "" {
		sortBy = "date"
	}
	if sortBy != "date" && sortBy != "amount" {
		return mcpErrorResult("validation_error", fmt.Sprintf("invalid sort_by %q: must be \"date\" or \"amount\"", in.SortBy), nil)
	}

	cursor, err := decodeMCPCursorForSort(in.Cursor, sortBy)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	includeRefunds := true
	if in.IncludeRefunds != nil {
		includeRefunds = *in.IncludeRefunds
	}

	if in.Untagged != nil && *in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return mcpErrorResult("validation_error", "untagged=true and tag cannot be used together", nil)
	}

	refundStatus := strings.ToLower(strings.TrimSpace(in.RefundStatus))
	if refundStatus != "" {
		if refundStatus != string(ledger.RefundPending) && refundStatus != string(ledger.RefundConfirmed) {
			return mcpErrorResult("validation_error", fmt.Sprintf("invalid refund_status %q: must be \"pending\" or \"confirmed\"", in.RefundStatus), nil)
		}
		if !includeRefunds {
			return mcpErrorResult("validation_error", "refund_status cannot be used when include_refunds is false", nil)
		}
		if in.HasReceipt != nil {
			return mcpErrorResult("validation_error", "refund_status cannot be used with has_receipt", nil)
		}
	}

	splitMode := strings.ToLower(strings.TrimSpace(in.SplitMode))
	if splitMode != "" {
		if _, ok := mcpValidSearchSplitModes[splitMode]; !ok {
			return mcpErrorResult("validation_error", fmt.Sprintf("invalid split_mode %q: must be one of shared, personal, equal, exact, percent, shares, itemized", in.SplitMode), nil)
		}
	}

	filter := mcpSearchExpenseFilter{
		Query:          strings.ToLower(strings.TrimSpace(in.Query)),
		Category:       strings.Join(strings.Fields(in.Category), " "),
		DateFrom:       dateFrom,
		DateTo:         dateTo,
		PayerRef:       strings.TrimSpace(in.Payer),
		Settled:        in.Settled,
		IncludeRefunds: includeRefunds,
		Untagged:       in.Untagged,
		HasReceipt:     in.HasReceipt,
		RefundStatus:   refundStatus,
		Recurring:      in.Recurring,
		SplitMode:      splitMode,
		SortBy:         sortBy,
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
		items, totalCount, summary, nextCursor, hasMore, win, err := s.searchGroupItemsMCPTx(ctx, q, group, caller.ID, filter, now)
		if err != nil {
			return err
		}
		payload = map[string]any{
			"group_id":    group.ID,
			"group_name":  group.Name,
			"sort_by":     filter.SortBy,
			"items":       items,
			"total_count": totalCount,
			"summary":     summary,
			"has_more":    hasMore,
			"next_cursor": nextCursor,
			"mcp_window":  win.Meta(),
			"url":         mcpGroupLedgerURL(s.publicURL, group.ID),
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
		log.Printf("mcp search_expenses failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to search expenses")
	}

	return mcpJSONResult(payload)
}

var errMCPValidation = errors.New("validation error")

var mcpValidSearchSplitModes = map[string]struct{}{
	"shared":   {},
	"personal": {},
	"equal":    {},
	"exact":    {},
	"percent":  {},
	"shares":   {},
	"itemized": {},
}

func matchesMCPSplitModeFilter(itemSplitMode, filterSplitMode string) bool {
	if filterSplitMode == "" {
		return true
	}
	switch filterSplitMode {
	case "personal":
		return itemSplitMode == "personal"
	case "shared":
		return itemSplitMode != "personal"
	default:
		return itemSplitMode == filterSplitMode
	}
}

func computePendingRefundAgeDays(refundDate string, now time.Time) *int {
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(refundDate))
	if err != nil {
		return nil
	}
	todayUTC := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	days := int(todayUTC.Sub(parsed) / (24 * time.Hour))
	if days < 0 {
		days = 0
	}
	return &days
}

// searchGroupItemsMCPTx is the dedicated filter + keyset pagination helper enforcing Section 7.6.
func (s *server) searchGroupItemsMCPTx(
	ctx context.Context,
	q *sqlc.Queries,
	group sqlc.Group,
	callerID string,
	f mcpSearchExpenseFilter,
	now time.Time,
) ([]mcpSearchItem, int, mcpSearchSummary, string, bool, *mcpVisibilityWindow, error) {
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	var payerID string
	if f.PayerRef != "" {
		m, err := resolveMCPGroupMember(members, f.PayerRef, callerID)
		if err != nil {
			return nil, 0, mcpSearchSummary{}, "", false, nil, fmt.Errorf("%w: %s", errMCPValidation, err.Error())
		}
		payerID = m.ID
	}

	dd, err := loadGroupDomainData(ctx, q, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	allItemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	itemsByExp := groupItemsByExpense(allItemRows)
	groupCatCanonical := make(map[string]string)
	for _, c := range parseGroupCategoriesJSON(group.CategoriesJson) {
		groupCatCanonical[strings.ToLower(c)] = c
	}
	canonicalCat := func(raw string) string {
		c := strings.TrimSpace(raw)
		if c == "" {
			c = ledger.DefaultFallbackCategory
		}
		if canon, ok := groupCatCanonical[strings.ToLower(c)]; ok {
			return canon
		}
		return c
	}
	win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, callerID, now)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}

	allComments, err := q.ListGroupComments(ctx, group.ID)
	if err != nil {
		return nil, 0, mcpSearchSummary{}, "", false, nil, err
	}
	commentsByExp := make(map[string][]string)
	for _, c := range allComments {
		commentsByExp[c.ExpenseID] = append(commentsByExp[c.ExpenseID], c.Body)
	}

	activeRefundCountByExp := make(map[string]int)
	for _, r := range dd.refundRows {
		if r.DeletedAt.Valid {
			continue
		}
		if (r.RefundDate != "" && r.RefundDate >= win.rollingCutoffDate) || !win.IsRefundSettledForCaller(r, nil) {
			activeRefundCountByExp[r.ExpenseID]++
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
		if f.RefundStatus != "" {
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
		hasReceipt := exp.ReceiptUri.Valid && strings.TrimSpace(exp.ReceiptUri.String) != ""
		if f.HasReceipt != nil && hasReceipt != *f.HasReceipt {
			continue
		}
		var recRuleID string
		if exp.RecurringRuleID.Valid {
			recRuleID = strings.TrimSpace(exp.RecurringRuleID.String)
		}
		if f.Recurring != nil && (recRuleID != "") != *f.Recurring {
			continue
		}
		if !matchesMCPSplitModeFilter(exp.SplitMode, f.SplitMode) {
			continue
		}
		cat := canonicalCat(exp.Category)
		expAlloc := allocateExpenseCategoriesWithLog(exp, itemsByExp[exp.ID], canonicalCat)
		if !matchesAnyCategorySlice(expAlloc, f.Category) {
			continue
		}
		tags := parseTagsJSON(exp.TagsJson)
		if f.Untagged != nil && (len(tags) == 0) != *f.Untagged {
			continue
		}
		if !matchesTagFilter(tags, f.Tag) {
			continue
		}
		metadata := parseMetadataJSON(exp.MetadataJson)
		if f.Query != "" {
			fields := append([]string{exp.Payee, exp.Description, cat}, commentsByExp[exp.ID]...)
			for sliceCat := range expAlloc {
				if !strings.EqualFold(sliceCat, cat) {
					fields = append(fields, sliceCat)
				}
			}
			for k, v := range metadata {
				fields = append(fields, k, v)
			}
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

		commentCnt := len(commentsByExp[exp.ID])
		refundCnt := activeRefundCountByExp[exp.ID]

		item := mcpSearchItem{
			ItemType:            "expense",
			ID:                  exp.ID,
			Date:                exp.ExpenseDate,
			Payee:               exp.Payee,
			Description:         exp.Description,
			Title:               expenseDisplayTitle(exp.Payee, exp.Description),
			Category:            cat,
			CategoryBreakdown:   formatMCPCategoryBreakdown(categorySlicesToDTO(expAlloc, cat), exp.Currency),
			Tags:                tags,
			Metadata:            metadata,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			AmountFormatted:     formatMCPMoney(exp.AmountMinor, exp.Currency),
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			PaidByUserID:        exp.PaidByUserID,
			PaidByName:          members.Names[exp.PaidByUserID],
			SplitMode:           exp.SplitMode,
			HasReceipt:          &hasReceipt,
			CommentCount:        &commentCnt,
			RefundCount:         &refundCnt,
			RecurringRuleID:     recRuleID,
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

	if f.IncludeRefunds && f.HasReceipt == nil {
		for _, r := range dd.refundRows {
			if r.DeletedAt.Valid {
				continue
			}
			if f.RefundStatus != "" && r.Status != f.RefundStatus {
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
			var parentExpID, parentPayee, parentDesc, cat, itemURL string
			var tags []string
			var rAlloc map[string]int64
			domR := refundModelToDomain(r)
			if parentVisible {
				parentExpID = r.ExpenseID
				parentPayee = parent.Payee
				parentDesc = parent.Description
				cat = canonicalCat(parent.Category)
				tags = parseTagsJSON(parent.TagsJson)
				itemURL = mcpExpenseURL(s.publicURL, group.ID, r.ExpenseID)
				rAlloc = ledger.AllocateRefundCategories(
					cat,
					parent.AmountMinor,
					expenseItemsSQLToDomain(itemsByExp[r.ExpenseID]),
					parent.TaxMinor,
					parent.TipMinor,
					domR,
					canonicalCat,
				)
			}
			if f.Category != "" && (!parentVisible || !matchesAnyCategorySlice(rAlloc, f.Category)) {
				continue
			}
			if f.Untagged != nil && (!parentVisible || (len(tags) == 0) != *f.Untagged) {
				continue
			}
			if f.Tag != "" && (!parentVisible || !matchesTagFilter(tags, f.Tag)) {
				continue
			}
			if f.Recurring != nil {
				if !parentVisible {
					continue
				}
				parentRec := parent.RecurringRuleID.Valid && strings.TrimSpace(parent.RecurringRuleID.String) != ""
				if parentRec != *f.Recurring {
					continue
				}
			}
			if f.SplitMode != "" {
				if !parentVisible || !matchesMCPSplitModeFilter(parent.SplitMode, f.SplitMode) {
					continue
				}
			}
			if f.Query != "" {
				fields := []string{r.Description, r.Note}
				if parentVisible {
					fields = append(fields, parentPayee, parentDesc, cat)
				}
				fields = appendAmountSearchCandidates(fields, r.AmountMinor, r.Currency)
				if !matchesQueryFilter(f.Query, fields...) {
					continue
				}
			}

			var userNet int64
			if domR.ReceivedByUserID == callerID || domR.CreditedByUser[callerID] != 0 {
				userNet = ledger.RefundUserNet(domR, callerID)
			}
			if tags == nil {
				tags = []string{}
			}
			var refBreakdown []mcpCategoryBreakdownEntry
			if parentVisible {
				refBreakdown = formatMCPCategoryBreakdown(categorySlicesToDTO(rAlloc, cat), r.Currency)
			}
			var ageDays *int
			if r.Status == string(ledger.RefundPending) {
				ageDays = computePendingRefundAgeDays(r.RefundDate, now)
			}
			matched = append(matched, mcpSearchItem{
				ItemType:          "refund",
				CategoryBreakdown: refBreakdown,
				ID:                r.ID,
				ParentExpenseID:   parentExpID,
				Date:              r.RefundDate,
				Payee:             parentPayee,
				Description:       r.Description,
				Note:              r.Note,
				Title:             r.Description,
				Category:          cat,
				Tags:              tags,
				Metadata:          map[string]string{},
				AmountMinor:       r.AmountMinor,
				Currency:          r.Currency,
				AmountFormatted:   formatMCPMoney(r.AmountMinor, r.Currency),
				PaidByUserID:      r.ReceivedByUserID,
				PaidByName:        members.Names[r.ReceivedByUserID],
				Status:            r.Status,
				RefundStatus:      r.Status,
				AgeDays:           ageDays,
				UserNetMinor:      userNet,
				UserNetFormatted:  formatMCPSignedMoney(userNet, r.Currency),
				Settled:           settled,
				CreatedAt:         r.CreatedAt,
				URL:               itemURL,
			})
		}
	}

	summary := computeMCPSearchSummary(matched, groupCurr, f.Category)

	if f.SortBy == "amount" {
		slices.SortFunc(matched, func(a, b mcpSearchItem) int {
			if a.AmountMinor != b.AmountMinor {
				if a.AmountMinor > b.AmountMinor {
					return -1
				}
				return 1
			}
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})
	} else {
		slices.SortFunc(matched, func(a, b mcpSearchItem) int {
			if a.Date != b.Date {
				return strings.Compare(b.Date, a.Date)
			}
			if a.CreatedAt != b.CreatedAt {
				return strings.Compare(b.CreatedAt, a.CreatedAt)
			}
			return strings.Compare(b.ID, a.ID)
		})
	}

	total := len(matched)
	start := 0
	if f.Cursor != nil {
		start = total
		for i, item := range matched {
			var cmp int
			if f.SortBy == "amount" {
				cmp = cmpMCPAmountKeyset(item.AmountMinor, item.Date, item.CreatedAt, item.ID, f.Cursor)
			} else {
				cmp = cmpMCPKeyset(item.Date, item.CreatedAt, item.ID, f.Cursor)
			}
			if cmp < 0 {
				start = i
				break
			}
		}
	}
	if start >= total {
		return []mcpSearchItem{}, total, summary, "", false, win, nil
	}
	end := start + f.Limit
	hasMore := false
	nextCursor := ""
	if end < total {
		hasMore = true
		last := matched[end-1]
		if f.SortBy == "amount" {
			nextCursor = encodeMCPAmountCursor(last.AmountMinor, last.Date, last.CreatedAt, last.ID)
		} else {
			nextCursor = encodeMCPCursor(last.Date, last.CreatedAt, last.ID)
		}
	} else {
		end = total
	}
	return matched[start:end], total, summary, nextCursor, hasMore, win, nil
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

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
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
			entry := map[string]any{
				"id":                it.ID,
				"name":              it.Name,
				"amount_minor":      it.AmountMinor,
				"amount_formatted":  formatMCPMoney(it.AmountMinor, detail.Currency),
				"quantity":          it.Quantity,
				"assigned_to":       it.AssignedUserIDs,
				"assigned_to_names": mcpAssignedUserNames(it.AssignedUserIDs, members.Names),
				"allocation_mode":   it.AllocationMode,
			}
			if it.Category != "" {
				entry["category"] = it.Category
			}
			items = append(items, entry)
		}

		refunds := make([]map[string]any, 0, len(detail.Refunds))
		for _, rf := range detail.Refunds {
			rfEntry := map[string]any{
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
				"credits":             mcpRefundCreditsList(rf.CreditedByUser, rf.Currency, members),
			}
			if rf.Status == string(ledger.RefundPending) {
				if ageDays := computePendingRefundAgeDays(rf.RefundDate, now); ageDays != nil {
					rfEntry["age_days"] = *ageDays
				}
			}
			refunds = append(refunds, rfEntry)
		}

		payload = map[string]any{
			"id":                        detail.ID,
			"group_id":                  detail.GroupID,
			"payee":                     detail.Payee,
			"description":               detail.Description,
			"icon":                      detail.Icon,
			"category":                  detail.Category,
			"tags":                      detail.Tags,
			"metadata":                  nonNilMetadata(detail.Metadata),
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
		if len(detail.CategoryBreakdown) > 0 {
			payload["category_breakdown"] = formatMCPCategoryBreakdown(detail.CategoryBreakdown, detail.Currency)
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
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to load expense detail")
	}
	if outsideWin != nil {
		return mcpOutsideWindowResult(s.publicURL, groupID, expenseID, *outsideWin)
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 5. get_monthly_spending (NO history limit — aggregates only)
// ---------------------------------------------------------------------------

const maxMCPMonthlySpendingRange = 12

type mcpGetMonthlySpendingInput struct {
	GroupID      string `json:"group_id" jsonschema:"Group identifier."`
	Month        string `json:"month,omitempty" jsonschema:"Single calendar month in YYYY-MM format (no history limit; mutually exclusive with from_month/to_month)."`
	FromMonth    string `json:"from_month,omitempty" jsonschema:"Inclusive start month in YYYY-MM format for a multi-month range (1 to 12 months; requires to_month; mutually exclusive with month)."`
	ToMonth      string `json:"to_month,omitempty" jsonschema:"Inclusive end month in YYYY-MM format for a multi-month range (1 to 12 months; requires from_month; mutually exclusive with month)."`
	Category     string `json:"category,omitempty" jsonschema:"Optional category filter."`
	Tag          string `json:"tag,omitempty" jsonschema:"Optional tag filter (mutually exclusive with untagged=true)."`
	Untagged     bool   `json:"untagged,omitempty" jsonschema:"Optional filter: when true, includes only expenses (and their linked refunds) with no tags (mutually exclusive with tag)."`
	InvolvedOnly bool   `json:"involved_only,omitempty" jsonschema:"Optional filter: when true, includes only expenses (and their linked refunds) where the signed-in caller is the payer or a split participant (default false, all group spending)."`
}

func formatMCPCategorySpending(rows []CategorySpendingDTO, curr string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, c := range rows {
		out = append(out, map[string]any{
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
	return out
}

func formatMCPTagSpending(rows []TagSpendingDTO, curr string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, tg := range rows {
		entry := map[string]any{
			"tag":                         tg.Tag,
			"gross_spend_minor":           tg.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(tg.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     tg.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(tg.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             tg.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(tg.NetSpendMinor, curr),
			"pending_refunds_minor":       tg.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(tg.PendingRefundsMinor, curr),
		}
		if tg.Untagged {
			entry["untagged"] = true
		}
		out = append(out, entry)
	}
	return out
}

func expandMCPMonthRange(fromMonth, toMonth string) ([]string, error) {
	fromValid, err := validateMonth(fromMonth)
	if err != nil {
		return nil, fmt.Errorf("from_month: %w", err)
	}
	toValid, err := validateMonth(toMonth)
	if err != nil {
		return nil, fmt.Errorf("to_month: %w", err)
	}
	if fromValid > toValid {
		return nil, errors.New("from_month must not be after to_month")
	}
	startTime, _ := time.Parse("2006-01", fromValid)
	endTime, _ := time.Parse("2006-01", toValid)
	months := make([]string, 0, maxMCPMonthlySpendingRange)
	for cur := startTime; !cur.After(endTime); cur = cur.AddDate(0, 1, 0) {
		months = append(months, cur.Format("2006-01"))
		if len(months) > maxMCPMonthlySpendingRange {
			return nil, fmt.Errorf("month range cannot exceed %d months", maxMCPMonthlySpendingRange)
		}
	}
	return months, nil
}

func (s *server) mcpGetMonthlySpending(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetMonthlySpendingInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if in.Untagged && strings.TrimSpace(in.Tag) != "" {
		return mcpErrorResult("validation_error", "tag and untagged=true cannot be combined", nil)
	}

	hasMonth := strings.TrimSpace(in.Month) != ""
	hasFrom := strings.TrimSpace(in.FromMonth) != ""
	hasTo := strings.TrimSpace(in.ToMonth) != ""
	if hasMonth && (hasFrom || hasTo) {
		return mcpErrorResult("validation_error", "provide either month or from_month/to_month, not both", nil)
	}
	if !hasMonth && !hasFrom && !hasTo {
		return mcpErrorResult("validation_error", "provide either month (YYYY-MM) or both from_month and to_month (YYYY-MM)", nil)
	}
	if hasFrom != hasTo {
		return mcpErrorResult("validation_error", "both from_month and to_month are required for a multi-month range", nil)
	}

	// Single-month mode: preserve 100% backwards-compatible response shape for monthly-spending.html.
	if hasMonth {
		_, group, err := s.requireGroupMember(ctx, groupID)
		if err != nil {
			return mcpFromHumaError(err)
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}

		res, err := s.handleGetSpending(ctx, &spendingInput{
			GroupID:      group.ID,
			Month:        in.Month,
			TrendMonths:  3,
			Category:     in.Category,
			Tag:          in.Tag,
			Untagged:     in.Untagged,
			InvolvedOnly: in.InvolvedOnly,
		})
		if err != nil {
			return mcpFromHumaError(err)
		}

		sum := res.Body
		return mcpJSONResult(map[string]any{
			"group_id":                    sum.GroupID,
			"group_name":                  group.Name,
			"month":                       sum.Month,
			"currency":                    curr,
			"active_category":             sum.ActiveCategory,
			"active_tag":                  sum.ActiveTag,
			"active_untagged":             sum.ActiveUntagged,
			"involved_only":               sum.InvolvedOnly,
			"available_categories":        sum.AvailableCategories,
			"available_tags":              sum.AvailableTags,
			"has_untagged":                sum.HasUntagged,
			"gross_spend_minor":           sum.GrossSpendMinor,
			"gross_spend_formatted":       formatMCPMoney(sum.GrossSpendMinor, curr),
			"confirmed_refunds_minor":     sum.ConfirmedRefundsMinor,
			"confirmed_refunds_formatted": formatMCPMoney(sum.ConfirmedRefundsMinor, curr),
			"net_spend_minor":             sum.NetSpendMinor,
			"net_spend_formatted":         formatMCPMoney(sum.NetSpendMinor, curr),
			"pending_refunds_minor":       sum.PendingRefundsMinor,
			"pending_refunds_formatted":   formatMCPMoney(sum.PendingRefundsMinor, curr),
			"by_category":                 formatMCPCategorySpending(sum.ByCategory, curr),
			"by_tag":                      formatMCPTagSpending(sum.ByTag, curr),
			"history_limit_applied":       false,
			"url":                         mcpSpendingURL(s.publicURL, group.ID, sum.Month, sum.InvolvedOnly, sum.ActiveUntagged),
		})
	}

	// Multi-month range mode (1..12 inclusive months, strictly aggregated totals only).
	monthList, err := expandMCPMonthRange(in.FromMonth, in.ToMonth)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	fromMonth := monthList[0]
	toMonth := monthList[len(monthList)-1]

	filterCategory := strings.Join(strings.Fields(in.Category), " ")
	filterTag := ""
	if strings.TrimSpace(in.Tag) != "" {
		if nt := ledger.NormalizeTags([]string{in.Tag}); len(nt) > 0 {
			filterTag = nt[0]
		}
	}

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		exps, err := q.ListGroupExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		itemRows, err := q.ListGroupExpenseItems(ctx, group.ID)
		if err != nil {
			return err
		}
		itemsByExp := groupItemsByExpense(itemRows)
		refunds, err := q.ListGroupRefunds(ctx, group.ID)
		if err != nil {
			return err
		}
		var involvement *spendingInvolvementFilter
		if in.InvolvedOnly {
			splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
			if err != nil {
				return err
			}
			involvement = &spendingInvolvementFilter{
				CallerID:  caller.ID,
				OwedByExp: buildOwedByExpense(splitRows),
			}
		}

		allMonthSet := make(map[string]struct{}, len(monthList))
		monthEntries := make([]map[string]any, 0, len(monthList))
		for _, ym := range monthList {
			allMonthSet[ym] = struct{}{}
			ms := computeSpendingSummaryFromRows(group, exps, itemsByExp, refunds, map[string]struct{}{ym: {}}, ym, filterCategory, filterTag, in.Untagged, involvement)
			monthEntries = append(monthEntries, map[string]any{
				"month":                       ym,
				"gross_spend_minor":           ms.GrossSpendMinor,
				"gross_spend_formatted":       formatMCPMoney(ms.GrossSpendMinor, curr),
				"gross_total":                 formatMCPMoney(ms.GrossSpendMinor, curr),
				"confirmed_refunds_minor":     ms.ConfirmedRefundsMinor,
				"confirmed_refunds_formatted": formatMCPMoney(ms.ConfirmedRefundsMinor, curr),
				"confirmed_refunds_total":     formatMCPMoney(ms.ConfirmedRefundsMinor, curr),
				"net_spend_minor":             ms.NetSpendMinor,
				"net_spend_formatted":         formatMCPMoney(ms.NetSpendMinor, curr),
				"net_total":                   formatMCPMoney(ms.NetSpendMinor, curr),
				"pending_refunds_minor":       ms.PendingRefundsMinor,
				"pending_refunds_formatted":   formatMCPMoney(ms.PendingRefundsMinor, curr),
				"pending_refunds_total":       formatMCPMoney(ms.PendingRefundsMinor, curr),
				"by_category":                 formatMCPCategorySpending(ms.ByCategory, curr),
				"by_tag":                      formatMCPTagSpending(ms.ByTag, curr),
			})
		}

		totalSum := computeSpendingSummaryFromRows(group, exps, itemsByExp, refunds, allMonthSet, fromMonth+".."+toMonth, filterCategory, filterTag, in.Untagged, involvement)
		payload = map[string]any{
			"group_id":             group.ID,
			"group_name":           group.Name,
			"currency":             curr,
			"from_month":           fromMonth,
			"to_month":             toMonth,
			"month_count":          len(monthList),
			"active_category":      totalSum.ActiveCategory,
			"active_tag":           totalSum.ActiveTag,
			"active_untagged":      totalSum.ActiveUntagged,
			"involved_only":        totalSum.InvolvedOnly,
			"available_categories": totalSum.AvailableCategories,
			"available_tags":       totalSum.AvailableTags,
			"has_untagged":         totalSum.HasUntagged,
			"months":               monthEntries,
			"totals": map[string]any{
				"gross_spend_minor":           totalSum.GrossSpendMinor,
				"gross_spend_formatted":       formatMCPMoney(totalSum.GrossSpendMinor, curr),
				"gross_total":                 formatMCPMoney(totalSum.GrossSpendMinor, curr),
				"confirmed_refunds_minor":     totalSum.ConfirmedRefundsMinor,
				"confirmed_refunds_formatted": formatMCPMoney(totalSum.ConfirmedRefundsMinor, curr),
				"confirmed_refunds_total":     formatMCPMoney(totalSum.ConfirmedRefundsMinor, curr),
				"net_spend_minor":             totalSum.NetSpendMinor,
				"net_spend_formatted":         formatMCPMoney(totalSum.NetSpendMinor, curr),
				"net_total":                   formatMCPMoney(totalSum.NetSpendMinor, curr),
				"pending_refunds_minor":       totalSum.PendingRefundsMinor,
				"pending_refunds_formatted":   formatMCPMoney(totalSum.PendingRefundsMinor, curr),
				"pending_refunds_total":       formatMCPMoney(totalSum.PendingRefundsMinor, curr),
				"by_category":                 formatMCPCategorySpending(totalSum.ByCategory, curr),
				"by_tag":                      formatMCPTagSpending(totalSum.ByTag, curr),
			},
			"history_limit_applied": false,
			"url":                   mcpSpendingURL(s.publicURL, group.ID, toMonth, totalSum.InvolvedOnly, totalSum.ActiveUntagged),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp get_monthly_spending range failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to load spending summary")
	}

	return mcpJSONResult(payload)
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

		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}

		activeDTOs := make([]RecurringRuleDTO, 0, len(rows))
		rules := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			if r.Active != 1 {
				continue
			}
			dto := recurringRuleToDTO(r, members.Names, asOf)
			dto.InstanceCount = counts[r.ID]
			activeDTOs = append(activeDTOs, dto)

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
			"group_id":          group.ID,
			"group_name":        group.Name,
			"as_of":             asOf,
			"rules":             rules,
			"upcoming_schedule": buildMCPRecurringUpcomingSchedule(activeDTOs, asOf, groupCurr),
			"mcp_window":        win.Meta(),
			"url":               mcpRecurringURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp list_recurring_bills failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to list recurring bills")
	}

	return mcpJSONResult(payload)
}

const maxRecurringScheduleIterations = 128

func buildMCPRecurringUpcomingSchedule(activeRules []RecurringRuleDTO, asOf, groupCurr string) map[string]any {
	asOfTime, err := time.Parse("2006-01-02", asOf)
	if err != nil {
		asOfTime = time.Now().UTC()
		asOf = asOfTime.Format("2006-01-02")
	}
	clampScheduleEnd := func(t time.Time, days int) string {
		d := t.AddDate(0, 0, days)
		if d.Year() > 9999 {
			return "9999-12-31"
		}
		return d.Format("2006-01-02")
	}
	end30 := clampScheduleEnd(asOfTime, 30)
	end60 := clampScheduleEnd(asOfTime, 60)
	end90 := clampScheduleEnd(asOfTime, 90)

	type occ struct {
		date            string
		ruleID          string
		payee           string
		description     string
		category        string
		paidByUserID    string
		paidByName      string
		amountMinor     int64
		currency        string
		amountFormatted string
		isDue           bool
	}

	occurrences := make([]occ, 0)
	var truncatedRuleIDs []string
	for _, dto := range activeRules {
		cur := strings.TrimSpace(dto.NextRunDate)
		parsed, err := time.Parse("2006-01-02", cur)
		if err != nil || parsed.Format("2006-01-02") != cur {
			continue
		}
		curr := strings.TrimSpace(dto.Currency)
		if curr == "" {
			curr = groupCurr
		}
		cat := strings.TrimSpace(dto.Category)
		if cat == "" {
			cat = ledger.DefaultFallbackCategory
		}
		iter := 0
		for ; iter < maxRecurringScheduleIterations && cur <= end90; iter++ {
			occurrences = append(occurrences, occ{
				date:            cur,
				ruleID:          dto.ID,
				payee:           dto.Payee,
				description:     dto.Description,
				category:        cat,
				paidByUserID:    dto.PaidByUserID,
				paidByName:      dto.PaidByName,
				amountMinor:     dto.AmountMinor,
				currency:        curr,
				amountFormatted: formatMCPMoney(dto.AmountMinor, curr),
				isDue:           cur <= asOf,
			})
			next, err := ledger.AdvanceRecurringDate(cur, dto.DayOfMonth, dto.Frequency)
			if err != nil || next <= cur {
				break
			}
			cur = next
		}
		if iter == maxRecurringScheduleIterations && cur <= end90 {
			truncatedRuleIDs = append(truncatedRuleIDs, dto.ID)
		}
	}
	slices.Sort(truncatedRuleIDs)

	slices.SortFunc(occurrences, func(a, b occ) int {
		if a.date != b.date {
			return strings.Compare(a.date, b.date)
		}
		if a.payee != b.payee {
			return strings.Compare(a.payee, b.payee)
		}
		return strings.Compare(a.ruleID, b.ruleID)
	})

	buildBucket := func(endDate string) map[string]any {
		type payerAgg struct {
			userID string
			name   string
			total  int64
			count  int
		}
		type catAgg struct {
			category string
			total    int64
			count    int
		}
		payers := make(map[string]*payerAgg)
		cats := make(map[string]*catAgg)
		var totalMinor int64
		var occCount int

		for _, o := range occurrences {
			if o.date > endDate {
				continue
			}
			occCount++
			totalMinor += o.amountMinor

			pa, ok := payers[o.paidByUserID]
			if !ok {
				pa = &payerAgg{userID: o.paidByUserID, name: o.paidByName}
				payers[o.paidByUserID] = pa
			}
			pa.total += o.amountMinor
			pa.count++

			ca, ok := cats[o.category]
			if !ok {
				ca = &catAgg{category: o.category}
				cats[o.category] = ca
			}
			ca.total += o.amountMinor
			ca.count++
		}

		payerList := make([]*payerAgg, 0, len(payers))
		for _, pa := range payers {
			payerList = append(payerList, pa)
		}
		slices.SortFunc(payerList, func(a, b *payerAgg) int {
			if a.total != b.total {
				if a.total > b.total {
					return -1
				}
				return 1
			}
			return strings.Compare(a.userID, b.userID)
		})
		byPayer := make([]map[string]any, 0, len(payerList))
		for _, pa := range payerList {
			byPayer = append(byPayer, map[string]any{
				"user_id":          pa.userID,
				"name":             pa.name,
				"total_minor":      pa.total,
				"total_formatted":  formatMCPMoney(pa.total, groupCurr),
				"occurrence_count": pa.count,
			})
		}

		catList := make([]*catAgg, 0, len(cats))
		for _, ca := range cats {
			catList = append(catList, ca)
		}
		slices.SortFunc(catList, func(a, b *catAgg) int {
			if a.total != b.total {
				if a.total > b.total {
					return -1
				}
				return 1
			}
			return strings.Compare(a.category, b.category)
		})
		byCategory := make([]map[string]any, 0, len(catList))
		for _, ca := range catList {
			byCategory = append(byCategory, map[string]any{
				"category":         ca.category,
				"total_minor":      ca.total,
				"total_formatted":  formatMCPMoney(ca.total, groupCurr),
				"occurrence_count": ca.count,
			})
		}

		return map[string]any{
			"end_date":         endDate,
			"occurrence_count": occCount,
			"total_minor":      totalMinor,
			"total_formatted":  formatMCPMoney(totalMinor, groupCurr),
			"by_payer":         byPayer,
			"by_category":      byCategory,
		}
	}

	occOut := make([]map[string]any, 0, len(occurrences))
	for _, o := range occurrences {
		occOut = append(occOut, map[string]any{
			"date":             o.date,
			"rule_id":          o.ruleID,
			"payee":            o.payee,
			"description":      o.description,
			"category":         o.category,
			"paid_by_user_id":  o.paidByUserID,
			"paid_by_name":     o.paidByName,
			"amount_minor":     o.amountMinor,
			"currency":         o.currency,
			"amount_formatted": o.amountFormatted,
			"is_due":           o.isDue,
		})
	}

	sched := map[string]any{
		"as_of":           asOf,
		"next_30_days":    buildBucket(end30),
		"next_60_days":    buildBucket(end60),
		"next_90_days":    buildBucket(end90),
		"occurrences_90d": occOut,
	}
	if len(truncatedRuleIDs) > 0 {
		sched["has_truncated_rules"] = true
		sched["truncated_rule_ids"] = truncatedRuleIDs
	}
	return sched
}

// ---------------------------------------------------------------------------
// 7. check_duplicate_expenses
// ---------------------------------------------------------------------------

type mcpDuplicateCandidateInput struct {
	Date             string          `json:"date"`
	Amount           json.RawMessage `json:"amount"`
	Currency         string          `json:"currency,omitempty"`
	Payee            string          `json:"payee,omitempty"`
	Description      string          `json:"description,omitempty"`
	ExcludeExpenseID string          `json:"exclude_expense_id,omitempty"`
}

type mcpCheckDuplicatesInput struct {
	GroupID    string                       `json:"group_id"`
	Candidates []mcpDuplicateCandidateInput `json:"candidates"`
}

func (s *server) mcpCheckDuplicateExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpCheckDuplicatesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Candidates) == 0 {
		return mcpErrorResult("validation_error", "candidates must contain at least 1 item", nil)
	}
	if len(in.Candidates) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("candidates cannot exceed %d items", maxMCPBatchSize), nil)
	}

	now := time.Now().UTC()
	var payload map[string]any
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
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
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		activeExps, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(activeExps))
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		visibleByID := make(map[string]bool, len(activeExps))
		activeExpByID := make(map[string]sqlc.Expense, len(activeExps))
		for _, ex := range activeExps {
			activeExpByID[ex.ID] = ex
			visibleByID[ex.ID] = win.IsExpenseVisible(ex, splitsByExp[ex.ID])
		}

		results := make([]map[string]any, 0, len(in.Candidates))
		var withMatches, withoutMatches, failed int

		for i, cand := range in.Candidates {
			failCandidate := func(msg string) {
				failed++
				results = append(results, map[string]any{
					"index":       i,
					"date":        strings.TrimSpace(cand.Date),
					"payee":       strings.TrimSpace(cand.Payee),
					"status":      "failed",
					"error":       "validation_error",
					"message":     msg,
					"has_matches": false,
					"matches":     []map[string]any{},
				})
			}

			payee, desc, err := validatePayeeAndDescription(cand.Payee, cand.Description)
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			expDate, err := validateISODate(cand.Date)
			if err != nil {
				failCandidate(err.Error())
				continue
			}
			curr := groupCurr
			if strings.TrimSpace(cand.Currency) != "" {
				c, err := ledger.ValidateSupportedCurrency(cand.Currency)
				if err != nil {
					failCandidate(err.Error())
					continue
				}
				curr = c
			}
			if curr != groupCurr {
				failCandidate(fmt.Sprintf("duplicate checks require the group's primary currency (%s), got %s", groupCurr, curr))
				continue
			}
			amountMinor, _, err := parseMCPAmountRaw(cand.Amount, curr, false)
			if err != nil {
				failCandidate(err.Error())
				continue
			}

			parsedDate, _ := time.Parse("2006-01-02", expDate)
			minDate := parsedDate.AddDate(0, 0, -ledger.DuplicateDateWindowDays).Format("2006-01-02")
			maxDate := parsedDate.AddDate(0, 0, ledger.DuplicateDateWindowDays).Format("2006-01-02")
			fingerprint := ledger.ExpenseFingerprint(expDate, amountMinor, expenseMatchKey(payee, desc))

			existing := make([]ledger.DuplicateExisting, 0)
			for _, ex := range activeExps {
				inDateWindow := ex.ExpenseDate >= minDate && ex.ExpenseDate <= maxDate
				sameFingerprint := ex.ImportFingerprint.Valid && ex.ImportFingerprint.String == fingerprint
				if !inDateWindow && !sameFingerprint {
					continue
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

			excludeID := strings.TrimSpace(cand.ExcludeExpenseID)
			matches := make([]map[string]any, 0, len(rawMatches))
			for _, m := range rawMatches {
				if !visibleByID[m.ExpenseID] {
					matches = append(matches, map[string]any{
						"outside_mcp_window": true,
					})
					continue
				}
				if excludeID != "" && m.ExpenseID == excludeID {
					continue
				}
				matches = append(matches, map[string]any{
					"expense_id":       m.ExpenseID,
					"payee":            m.Payee,
					"description":      m.Description,
					"metadata":         parseMetadataJSON(activeExpByID[m.ExpenseID].MetadataJson),
					"expense_date":     m.ExpenseDate,
					"amount_minor":     m.AmountMinor,
					"currency":         curr,
					"amount_formatted": formatMCPMoney(m.AmountMinor, curr),
					"paid_by_user_id":  m.PaidByUserID,
					"paid_by_name":     m.PaidByName,
					"reason":           m.Reason,
					"reason_label":     formatDuplicateReasonLabel(m.Reason, m.DayDiff),
					"day_diff":         m.DayDiff,
					"overlap_score":    m.OverlapScore,
					"url":              mcpExpenseURL(s.publicURL, group.ID, m.ExpenseID),
				})
			}

			hasMatch := len(matches) > 0
			if hasMatch {
				withMatches++
			} else {
				withoutMatches++
			}
			formattedAmt := formatMCPMoney(amountMinor, curr)
			entry := map[string]any{
				"index":            i,
				"date":             expDate,
				"amount":           formattedAmt,
				"amount_minor":     amountMinor,
				"currency":         curr,
				"amount_formatted": formattedAmt,
				"payee":            payee,
				"fingerprint":      fingerprint,
				"has_matches":      hasMatch,
				"matches":          matches,
			}
			if desc != "" {
				entry["description"] = desc
			}
			results = append(results, entry)
		}

		payload = map[string]any{
			"group_id":   group.ID,
			"mcp_window": win.Meta(),
			"results":    results,
			"summary": map[string]any{
				"total":           len(in.Candidates),
				"with_matches":    withMatches,
				"without_matches": withoutMatches,
				"failed":          failed,
			},
			"url": mcpGroupLedgerURL(s.publicURL, group.ID),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp check_duplicate_expenses failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to check duplicate expenses")
	}

	return mcpJSONResult(payload)
}

// findDuplicateMatchesMCPTx runs SplitLedger's duplicate detector and redacts
// any match outside the caller's Section 7.6 visibility window to { outside_mcp_window: true }.
// excludeID is applied only to visible in-window matches so callers cannot probe
// out-of-window expense existence via exclusion.
// Reused by add_expenses's built-in duplicate guard.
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
		fullExp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      exp.ID,
			GroupID: groupID,
		})
		if err != nil {
			return nil, "", err
		}
		out = append(out, map[string]any{
			"expense_id":       m.ExpenseID,
			"payee":            m.Payee,
			"description":      m.Description,
			"metadata":         parseMetadataJSON(fullExp.MetadataJson),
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
