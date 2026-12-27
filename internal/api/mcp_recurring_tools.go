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

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const maxMCPRecurringQueryRunes = 120

func mcpWriteIdempotentDestructiveAnnotations(title string) *mcp.ToolAnnotations {
	destructive := true
	openWorld := false
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: &destructive,
		IdempotentHint:  true,
		OpenWorldHint:   &openWorld,
	}
}

func mcpRecurringSplitModeSchema(desc string) map[string]any {
	return map[string]any{
		"type":        "string",
		"enum":        []string{"default", "equal", "exact", "percent", "shares", "personal"},
		"description": desc,
	}
}

func mcpRecurringFrequencySchema(desc string) map[string]any {
	return map[string]any{
		"type":        "string",
		"enum":        []string{"weekly", "biweekly", "monthly", "quarterly", "yearly"},
		"description": desc,
	}
}

func (s *server) registerMCPRecurringReadTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_recurring_bill",
		Title:       "Get Recurring Bill",
		Description: "Returns full details for one active or stopped SplitLedger recurring bill rule along with its linked in-window expense instances and cost trend statistics computed strictly over visible in-window instances. Out-of-window linked expenses are never leaked and are counted in hidden_out_of_window_count.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"rule_id":  map[string]any{"type": "string", "description": "Recurring bill rule identifier."},
				"as_of":    map[string]any{"type": "string", "description": "Optional ISO date (YYYY-MM-DD) used to evaluate due status (defaults to server UTC today)."},
			},
			"required":             []string{"group_id", "rule_id"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("Get Recurring Bill"),
	}, s.mcpGetRecurringBill)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_linkable_recurring_expenses",
		Title:       "List Linkable Recurring Expenses",
		Description: "Returns up to 50 non-deleted in-window expenses in a group not currently linked to the given recurring bill rule, ranked by payee/description similarity so past charges can be linked with link_expenses_to_recurring_bill. Strictly excludes out-of-window expenses and reports their query-independent count in hidden_out_of_window_count.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"rule_id":  map[string]any{"type": "string", "description": "Recurring bill rule identifier."},
				"query":    map[string]any{"type": "string", "description": "Optional case-insensitive filter matching payee, description, date, or amount (max 120 characters)."},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": maxLinkableExpenses, "description": "Max linkable expenses to return (default 50, max 50)."},
			},
			"required":             []string{"group_id", "rule_id"},
			"additionalProperties": false,
		},
		Annotations: mcpReadOnlyAnnotations("List Linkable Recurring Expenses"),
	}, s.mcpListLinkableRecurringExpenses)
}

func (s *server) registerMCPRecurringWriteTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_recurring_bills",
		Title:       "Create Recurring Bills",
		Description: "Creates 1 to 25 new SplitLedger recurring bill rules (weekly, biweekly, monthly, quarterly, or yearly) in one group, running each rule in its own independent atomic transaction. Pass decimal amounts (e.g. \"80.00\" USD, \"9000\" JPY); never pre-multiply to minor units. Leave icon empty to inherit the category's default icon. Optionally pass link_expense_ids per bill to atomically link existing in-window expenses within that rule's transaction (rolls back only that rule if any expense fails validation or mcp_window). Rejects the entire call upfront if any link_expense_id appears in more than one bill in the batch.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"bills": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"payee":         map[string]any{"type": "string", "description": "Payee or merchant name (payee or description is required, max 120 characters)."},
							"description":   map[string]any{"type": "string", "description": "Optional recurring bill description (payee or description is required, max 200 characters)."},
							"icon":          map[string]any{"type": "string", "description": "Optional emoji icon override (max 32 characters; omit or leave empty to inherit category default)."},
							"category":      map[string]any{"type": "string", "description": "Optional category matching one of the group's configured categories (auto-suggested if omitted)."},
							"tags":          map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "string"}, "description": "Optional freeform tags."},
							"amount":        map[string]any{"type": []string{"string", "number"}, "description": "Expected recurring bill decimal amount (e.g. \"80.00\" USD, \"9000\" JPY). Never pre-multiply to minor units."},
							"currency":      map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code (must match group primary currency; defaults to group currency)."},
							"paid_by":       map[string]any{"type": "string", "description": "Usual payer user_id, email, unique display name, or \"me\"/\"self\" for the caller."},
							"split_mode":    mcpRecurringSplitModeSchema("Optional split mode (defaults to \"default\", applying the group's default split rule)."),
							"splits":        map[string]any{"type": "array", "items": mcpSplitItemSchema(), "description": "Optional explicit split allocations for equal, exact, percent, or shares split_mode (for equal, omit splits[] to split equally among all group members, or pass [{\"member\": \"...\"}] for a subset)."},
							"frequency":     mcpRecurringFrequencySchema("Optional recurrence cadence (defaults to \"monthly\")."),
							"day_of_month":  map[string]any{"type": "integer", "minimum": 1, "maximum": 31, "description": "Optional anchor day of month (1..31) for monthly/quarterly/yearly rules (defaults to day of next_run_date)."},
							"next_run_date": map[string]any{"type": "string", "description": "Next due ISO date (YYYY-MM-DD)."},
							"link_expense_ids": map[string]any{
								"type":        "array",
								"minItems":    1,
								"maxItems":    maxBulkLinkExpenses,
								"items":       map[string]any{"type": "string"},
								"description": "Optional existing in-window expense IDs to link atomically when creating the rule (max 200; duplicates within one bill are deduplicated in order; overlapping IDs across bills are rejected).",
							},
						},
						"required":             []string{"amount", "paid_by", "next_run_date"},
						"additionalProperties": false,
					},
					"description": "Recurring bill rules to create (1 to 25).",
				},
			},
			"required":             []string{"group_id", "bills"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Create Recurring Bills"),
	}, s.mcpCreateRecurringBills)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_recurring_bills",
		Title:       "Update Recurring Bills",
		Description: "Partially updates 1 to 25 active SplitLedger recurring bill rules (unique rule_id values required; independent atomic transaction per rule) without retroactively changing previously posted expenses. Pass tags to replace ([] clears) or tags_add/tags_remove to merge incrementally (mutually exclusive), or icon: \"\" to clear an emoji override and inherit the category default. Stopped rules fail with conflict without affecting sibling updates.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"updates": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"rule_id":       map[string]any{"type": "string", "description": "Recurring bill rule identifier."},
							"payee":         map[string]any{"type": "string", "description": "Optional updated payee name (max 120 characters)."},
							"description":   map[string]any{"type": "string", "description": "Optional updated description (max 200 characters)."},
							"icon":          map[string]any{"type": "string", "description": "Optional updated emoji icon override (max 32 characters; pass \"\" to clear and inherit category default)."},
							"category":      map[string]any{"type": "string", "description": "Optional updated category matching the group's configured categories."},
							"tags":          map[string]any{"type": "array", "maxItems": maxTagsPerExpense, "items": map[string]any{"type": "string"}, "description": "Optional full replacement tags list (mutually exclusive with tags_add/tags_remove). Pass [] to clear tags; omit to preserve existing."},
							"tags_add":      map[string]any{"type": "array", "maxItems": maxTagsPerExpense, "items": map[string]any{"type": "string"}, "description": "Optional tags to add (MERGE semantics: normalized, deduplicated, mutually exclusive with tags; applied after tags_remove when both are passed). Up to 20 total tags per recurring rule."},
							"tags_remove":   map[string]any{"type": "array", "maxItems": maxTagsPerExpense, "items": map[string]any{"type": "string"}, "description": "Optional tags to remove (MERGE semantics: normalized, leaves other tags intact, mutually exclusive with tags; applied before tags_add when both are passed)."},
							"amount":        map[string]any{"type": []string{"string", "number"}, "description": "Optional updated decimal bill amount (never pre-multiply to minor units)."},
							"currency":      map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code (must match group primary currency)."},
							"paid_by":       map[string]any{"type": "string", "description": "Optional updated usual payer user_id, email, unique display name, or \"me\"/\"self\" for the caller."},
							"split_mode":    mcpRecurringSplitModeSchema("Optional updated split mode."),
							"splits":        map[string]any{"type": "array", "items": mcpSplitItemSchema(), "description": "Optional updated split allocations for equal, exact, percent, or shares split_mode (for equal, omit splits[] to split equally among all group members, or pass [{\"member\": \"...\"}] for a subset)."},
							"frequency":     mcpRecurringFrequencySchema("Optional updated recurrence cadence."),
							"day_of_month":  map[string]any{"type": "integer", "minimum": 1, "maximum": 31, "description": "Optional updated anchor day of month (1..31)."},
							"next_run_date": map[string]any{"type": "string", "description": "Optional updated next due ISO date (YYYY-MM-DD)."},
						},
						"required":             []string{"rule_id"},
						"additionalProperties": false,
					},
					"description": "Recurring bill updates to apply (1 to 25 unique rule_id values).",
				},
			},
			"required":             []string{"group_id", "updates"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteIdempotentDestructiveAnnotations("Update Recurring Bills"),
	}, s.mcpUpdateRecurringBills)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "stop_recurring_bills",
		Title:       "Stop Recurring Bills",
		Description: "Stops (deactivates) 1 to 25 active SplitLedger recurring bill rules (unique rule_ids required; independent atomic transaction per rule) so they no longer surface future due suggestions while preserving linked historical expenses. Already-stopped rules fail with conflict without affecting sibling rules.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"rule_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"minItems":    1,
					"maxItems":    maxMCPBatchSize,
					"description": "Recurring bill rule identifiers to stop (1 to 25 unique rule_id values).",
				},
			},
			"required":             []string{"group_id", "rule_ids"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Stop Recurring Bills"),
	}, s.mcpStopRecurringBills)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "link_expenses_to_recurring_bill",
		Title:       "Link Expenses to Recurring Bill",
		Description: "Atomically links 1 to 200 existing non-deleted in-window expenses to a SplitLedger recurring bill rule without affecting balances or settlement checkpoints. All requested expense IDs must belong to the group and lie inside the caller's MCP visibility window before any row is mutated; already-linked expenses are idempotent no-ops.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"rule_id":  map[string]any{"type": "string", "description": "Recurring bill rule identifier."},
				"expense_ids": map[string]any{
					"type":        "array",
					"minItems":    1,
					"maxItems":    maxBulkLinkExpenses,
					"items":       map[string]any{"type": "string"},
					"description": "Existing in-window expense IDs to link atomically (1 to 200; duplicates deduplicated in order).",
				},
			},
			"required":             []string{"group_id", "rule_id", "expense_ids"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteIdempotentDestructiveAnnotations("Link Expenses to Recurring Bill"),
	}, s.mcpLinkExpensesToRecurringBill)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "unlink_expenses_from_recurring_bill",
		Title:       "Unlink Expenses from Recurring Bill",
		Description: "Atomically unlinks 1 to 200 in-window expenses from a SplitLedger recurring bill rule without deleting the expenses or affecting balances. All requested expense IDs must belong to the group and lie inside the caller's MCP visibility window before any row is mutated; expenses already unlinked or linked to a different rule are idempotent no-ops.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"rule_id":  map[string]any{"type": "string", "description": "Recurring bill rule identifier."},
				"expense_ids": map[string]any{
					"type":        "array",
					"minItems":    1,
					"maxItems":    maxBulkLinkExpenses,
					"items":       map[string]any{"type": "string"},
					"description": "Existing in-window expense IDs to unlink atomically (1 to 200; duplicates deduplicated in order).",
				},
			},
			"required":             []string{"group_id", "rule_id", "expense_ids"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteIdempotentDestructiveAnnotations("Unlink Expenses from Recurring Bill"),
	}, s.mcpUnlinkExpensesFromRecurringBill)
}

func (s *server) formatMCPRecurringRule(rule RecurringRuleDTO, categoryIcons map[string]string) map[string]any {
	status := "upcoming"
	if !rule.Active {
		status = "stopped"
	} else if rule.IsDue {
		status = "due"
	}
	tags := rule.Tags
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"id":               rule.ID,
		"group_id":         rule.GroupID,
		"payee":            rule.Payee,
		"description":      rule.Description,
		"icon":             rule.Icon,
		"resolved_icon":    ledger.ResolveCategoryIcon(rule.Icon, rule.Category, categoryIcons),
		"category":         rule.Category,
		"tags":             tags,
		"amount_minor":     rule.AmountMinor,
		"currency":         rule.Currency,
		"amount_formatted": formatMCPMoney(rule.AmountMinor, rule.Currency),
		"paid_by_user_id":  rule.PaidByUserID,
		"paid_by_name":     rule.PaidByName,
		"split_mode":       rule.SplitMode,
		"split_config":     rule.SplitConfig,
		"frequency":        rule.Frequency,
		"day_of_month":     rule.DayOfMonth,
		"next_run_date":    rule.NextRunDate,
		"active":           rule.Active,
		"is_due":           rule.IsDue,
		"status":           status,
		"instance_count":   rule.InstanceCount,
		"created_by":       rule.CreatedBy,
		"created_at":       rule.CreatedAt,
		"updated_at":       rule.UpdatedAt,
		"url":              mcpRecurringRuleURL(s.publicURL, rule.GroupID, rule.ID),
	}
}

func validateMCPBulkExpenseIDs(raw []string) ([]string, error) {
	for _, item := range raw {
		if containsControlChar(item) {
			return nil, errors.New("expense_ids must not contain control characters")
		}
	}
	return normalizeBulkExpenseIDs(raw)
}

func groupCategoryIconsMap(group sqlc.Group) map[string]string {
	cats := parseGroupCategoriesJSON(group.CategoriesJson)
	return parseGroupCategoryIconsJSON(group.CategoryIconsJson, cats)
}

func mcpRecurringOutsideWindowResult(publicURL, groupID, action string, win mcpWindowMeta) (*mcp.CallToolResult, any, error) {
	msg := fmt.Sprintf(
		"One or more expenses to %s are outside your MCP visibility window (settled and older than %d days, before %s). Open SplitLedger directly to review older expenses.",
		action,
		win.HistoryDays,
		win.RollingCutoffDate,
	)
	return mcpOutsideWindowLedgerResult(publicURL, groupID, msg, win)
}

// ---------------------------------------------------------------------------
// Read: get_recurring_bill
// ---------------------------------------------------------------------------

type mcpGetRecurringBillInput struct {
	GroupID string `json:"group_id"`
	RuleID  string `json:"rule_id"`
	AsOf    string `json:"as_of,omitempty"`
}

func (s *server) mcpGetRecurringBill(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetRecurringBillInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	if containsControlChar(in.RuleID) {
		return mcpErrorResult("validation_error", "rule_id must not contain control characters", nil)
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
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      ruleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		expRows, err := q.ListRecurringRuleExpenses(ctx, sqlc.ListRecurringRuleExpensesParams{
			GroupID:         group.ID,
			RecurringRuleID: sql.NullString{String: rule.ID, Valid: true},
		})
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(expRows))
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}

		catIcons := groupCategoryIconsMap(group)
		visibleDTOs := make([]RecurringInstanceDTO, 0, len(expRows))
		visibleLinked := make([]map[string]any, 0, len(expRows))
		hiddenCount := 0
		for _, exp := range expRows {
			spRows := splitsByExp[exp.ID]
			settled := win.IsExpenseSettledForCaller(exp, spRows)
			if !win.IsExpenseVisible(exp, spRows) {
				hiddenCount++
				continue
			}
			domExp := expenseModelToDomain(exp, spRows)
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			netMinor := ledger.ExpenseUserNet(domExp, caller.ID)
			dtoInst := RecurringInstanceDTO{
				ID:           exp.ID,
				Payee:        exp.Payee,
				Description:  exp.Description,
				Icon:         exp.Icon,
				Category:     cat,
				ExpenseDate:  exp.ExpenseDate,
				AmountMinor:  exp.AmountMinor,
				Currency:     exp.Currency,
				PaidByUserID: exp.PaidByUserID,
				PaidByName:   members.Names[exp.PaidByUserID],
				SplitMode:    exp.SplitMode,
				UserNetMinor: netMinor,
				IsSettled:    settled,
			}
			visibleDTOs = append(visibleDTOs, dtoInst)
			visibleLinked = append(visibleLinked, map[string]any{
				"id":                 exp.ID,
				"payee":              exp.Payee,
				"description":        exp.Description,
				"icon":               exp.Icon,
				"resolved_icon":      ledger.ResolveCategoryIcon(exp.Icon, cat, catIcons),
				"category":           cat,
				"expense_date":       exp.ExpenseDate,
				"amount_minor":       exp.AmountMinor,
				"currency":           exp.Currency,
				"amount_formatted":   formatMCPMoney(exp.AmountMinor, exp.Currency),
				"paid_by_user_id":    exp.PaidByUserID,
				"paid_by_name":       members.Names[exp.PaidByUserID],
				"split_mode":         exp.SplitMode,
				"user_net_minor":     netMinor,
				"user_net_formatted": formatMCPSignedMoney(netMinor, exp.Currency),
				"settled":            settled,
				"url":                mcpExpenseURL(s.publicURL, group.ID, exp.ID),
			})
		}

		// Compute stats strictly from visible in-window instances so out-of-window amounts never leak.
		stats := computeRecurringStats(visibleDTOs)
		statsScope := "all"
		if hiddenCount > 0 {
			statsScope = "mcp_window"
		}

		ruleDTO := recurringRuleToDTO(rule, members.Names, asOf)
		ruleDTO.InstanceCount = len(expRows)
		ruleURL := mcpRecurringRuleURL(s.publicURL, group.ID, rule.ID)
		statsMap := map[string]any{
			"scope":                 statsScope,
			"instance_count":        stats.InstanceCount,
			"total_minor":           stats.TotalMinor,
			"total_formatted":       formatMCPMoney(stats.TotalMinor, rule.Currency),
			"average_minor":         stats.AverageMinor,
			"average_formatted":     formatMCPMoney(stats.AverageMinor, rule.Currency),
			"min_minor":             stats.MinMinor,
			"min_formatted":         formatMCPMoney(stats.MinMinor, rule.Currency),
			"max_minor":             stats.MaxMinor,
			"max_formatted":         formatMCPMoney(stats.MaxMinor, rule.Currency),
			"latest_minor":          stats.LatestMinor,
			"latest_formatted":      formatMCPMoney(stats.LatestMinor, rule.Currency),
			"latest_date":           stats.LatestDate,
			"previous_minor":        stats.PreviousMinor,
			"previous_formatted":    formatMCPMoney(stats.PreviousMinor, rule.Currency),
			"delta_from_prev_minor": stats.DeltaFromPrevMinor,
			"has_previous":          stats.HasPrevious,
		}
		payload = map[string]any{
			"group_id":                   group.ID,
			"group_name":                 group.Name,
			"as_of":                      asOf,
			"rule":                       s.formatMCPRecurringRule(ruleDTO, catIcons),
			"linked_expenses":            visibleLinked,
			"stats":                      statsMap,
			"hidden_out_of_window_count": hiddenCount,
			"mcp_window":                 win.Meta(),
			"url":                        ruleURL,
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp get_recurring_bill failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to load recurring bill")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// Read: list_linkable_recurring_expenses
// ---------------------------------------------------------------------------

type mcpListLinkableRecurringExpensesInput struct {
	GroupID string `json:"group_id"`
	RuleID  string `json:"rule_id"`
	Query   string `json:"query,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

func (s *server) mcpListLinkableRecurringExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpListLinkableRecurringExpensesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	if containsControlChar(in.RuleID) {
		return mcpErrorResult("validation_error", "rule_id must not contain control characters", nil)
	}
	query, err := validateMCPTextField("query", in.Query, maxMCPRecurringQueryRunes, false)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = maxLinkableExpenses
	} else if limit > maxLinkableExpenses {
		limit = maxLinkableExpenses
	}
	qLower := strings.ToLower(query)
	now := time.Now().UTC()

	var payload map[string]any
	err = s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		rule, err := q.GetRecurringRuleInGroup(ctx, sqlc.GetRecurringRuleInGroupParams{
			ID:      ruleID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("recurring bill not found")
			}
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rules, err := q.ListGroupRecurringRules(ctx, group.ID)
		if err != nil {
			return err
		}
		ruleTitles := make(map[string]string, len(rules))
		for _, r := range rules {
			ruleTitles[r.ID] = expenseDisplayTitle(r.Payee, r.Description)
		}
		exps, err := q.ListGroupActiveExpenses(ctx, group.ID)
		if err != nil {
			return err
		}
		splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
		if err != nil {
			return err
		}
		splitsByExp := make(map[string][]sqlc.ExpenseSplit, len(exps))
		for _, sp := range splitRows {
			splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], sp)
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		catIcons := groupCategoryIconsMap(group)

		type scoredCandidate struct {
			item          map[string]any
			score         int
			alreadyLinked bool
			origIndex     int
		}
		candidates := make([]scoredCandidate, 0, len(exps))
		hiddenCount := 0
		for i, exp := range exps {
			if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String == rule.ID {
				continue
			}
			// Check visibility BEFORE query matching so hiddenCount never acts as a search oracle.
			if !win.IsExpenseVisible(exp, splitsByExp[exp.ID]) {
				hiddenCount++
				continue
			}
			if qLower != "" {
				amtFormatted := ledger.FormatMinorCurrency(exp.AmountMinor, exp.Currency)
				amtDecimal := formatDecimalMinor(exp.AmountMinor, exp.Currency)
				if !matchesQueryFilter(qLower, exp.Payee, exp.Description, exp.ExpenseDate, amtFormatted, amtDecimal) {
					continue
				}
			}
			cat := strings.TrimSpace(exp.Category)
			if cat == "" {
				cat = ledger.DefaultFallbackCategory
			}
			var curRuleID, curRuleTitle string
			if exp.RecurringRuleID.Valid && exp.RecurringRuleID.String != "" {
				curRuleID = exp.RecurringRuleID.String
				curRuleTitle = ruleTitles[curRuleID]
			}
			score := scoreLinkableExpenseMatch(rule.Payee, rule.Description, exp.Payee, exp.Description)
			item := map[string]any{
				"id":               exp.ID,
				"payee":            exp.Payee,
				"description":      exp.Description,
				"icon":             exp.Icon,
				"resolved_icon":    ledger.ResolveCategoryIcon(exp.Icon, cat, catIcons),
				"category":         cat,
				"expense_date":     exp.ExpenseDate,
				"amount_minor":     exp.AmountMinor,
				"currency":         exp.Currency,
				"amount_formatted": formatMCPMoney(exp.AmountMinor, exp.Currency),
				"paid_by_user_id":  exp.PaidByUserID,
				"paid_by_name":     members.Names[exp.PaidByUserID],
				"match_score":      score,
				"url":              mcpExpenseURL(s.publicURL, group.ID, exp.ID),
			}
			if curRuleID != "" {
				item["current_recurring_rule_id"] = curRuleID
				item["current_recurring_rule_title"] = curRuleTitle
			}
			candidates = append(candidates, scoredCandidate{
				item:          item,
				score:         score,
				alreadyLinked: curRuleID != "",
				origIndex:     i,
			})
		}
		slices.SortFunc(candidates, func(a, b scoredCandidate) int {
			if a.score != b.score {
				return b.score - a.score
			}
			if a.alreadyLinked != b.alreadyLinked {
				if a.alreadyLinked {
					return 1
				}
				return -1
			}
			return a.origIndex - b.origIndex
		})

		totalCount := len(candidates)
		n := min(totalCount, limit)
		items := make([]map[string]any, 0, n)
		for _, c := range candidates[:n] {
			items = append(items, c.item)
		}
		hasMore := totalCount > limit
		payload = map[string]any{
			"group_id":                   group.ID,
			"rule_id":                    rule.ID,
			"expenses":                   items,
			"total_count":                totalCount,
			"has_more":                   hasMore,
			"truncated":                  hasMore,
			"hidden_out_of_window_count": hiddenCount,
			"mcp_window":                 win.Meta(),
			"url":                        mcpRecurringRuleURL(s.publicURL, group.ID, rule.ID),
		}
		return nil
	})
	if err != nil {
		var statusErr interface{ GetStatus() int }
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp list_linkable_recurring_expenses failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to list linkable recurring expenses")
	}

	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// Write: create_recurring_bills (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpCreateRecurringBillItemInput struct {
	Payee          string          `json:"payee,omitempty"`
	Description    string          `json:"description,omitempty"`
	Icon           string          `json:"icon,omitempty"`
	Category       string          `json:"category,omitempty"`
	Tags           []string        `json:"tags,omitempty"`
	Amount         json.RawMessage `json:"amount"`
	Currency       string          `json:"currency,omitempty"`
	PaidBy         string          `json:"paid_by"`
	SplitMode      string          `json:"split_mode,omitempty"`
	Splits         []mcpSplitEntry `json:"splits,omitempty"`
	Frequency      string          `json:"frequency,omitempty"`
	DayOfMonth     *int            `json:"day_of_month,omitempty"`
	NextRunDate    string          `json:"next_run_date"`
	LinkExpenseIDs []string        `json:"link_expense_ids,omitempty"`
}

type mcpCreateRecurringBillsInput struct {
	GroupID string                            `json:"group_id"`
	Bills   []mcpCreateRecurringBillItemInput `json:"bills"`
}

type mcpCreateRecurringBillOutcome struct {
	status          string // "created", "outside_mcp_window", "failed"
	ruleID          string
	rule            map[string]any
	webURL          string
	hasLinks        bool
	linkedCount     int
	reassignedCount int
	linkedIDs       []string
	outsideWin      *mcpWindowMeta
	errCode         string
	errMessage      string
}

func (s *server) createMCPRecurringBillItem(ctx context.Context, gctx mcpGroupCtx, catIcons map[string]string, in mcpCreateRecurringBillItemInput, now time.Time) mcpCreateRecurringBillOutcome {
	fail := func(code, msg string) mcpCreateRecurringBillOutcome {
		return mcpCreateRecurringBillOutcome{
			status:     "failed",
			errCode:    code,
			errMessage: msg,
		}
	}

	payee, err := validateMCPTextField("payee", in.Payee, maxPayeeRunes, false)
	if err != nil {
		return fail("validation_error", err.Error())
	}
	desc, err := validateMCPTextField("description", in.Description, maxDescriptionRunes, false)
	if err != nil {
		return fail("validation_error", err.Error())
	}
	icon, err := validateMCPTextField("icon", in.Icon, ledger.MaxCategoryIconRunes, false)
	if err != nil {
		return fail("validation_error", err.Error())
	}
	category, err := validateMCPTextField("category", in.Category, ledger.MaxCategoryRunes, false)
	if err != nil {
		return fail("validation_error", err.Error())
	}
	for _, tag := range in.Tags {
		if containsControlChar(tag) {
			return fail("validation_error", "tags must not contain control characters")
		}
	}
	if !isRawJSONSet(in.Amount) {
		return fail("validation_error", "amount is required")
	}
	if strings.TrimSpace(in.PaidBy) == "" {
		return fail("validation_error", "paid_by is required")
	}
	nextRunDate, err := validateISODate(in.NextRunDate)
	if err != nil {
		return fail("validation_error", "next_run_date: "+err.Error())
	}

	var linkIDs []string
	if in.LinkExpenseIDs != nil {
		linkIDs, err = validateMCPBulkExpenseIDs(in.LinkExpenseIDs)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	curr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		curr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		if curr != gctx.groupCurrency {
			return fail("validation_error", fmt.Sprintf("recurring rule currency must match group primary currency (%s)", gctx.groupCurrency))
		}
	}

	amountMinor, _, err := parseMCPAmountRaw(in.Amount, curr, false)
	if err != nil {
		return fail("validation_error", err.Error())
	}

	paidByMember, err := resolveMCPGroupMember(gctx.members, in.PaidBy, gctx.callerID)
	if err != nil {
		return fail("validation_error", "paid_by: "+err.Error())
	}

	splitMode := strings.TrimSpace(in.SplitMode)
	var parsedSplits parsedMCPSplits
	if splitMode == "" || splitMode == "default" {
		if len(in.Splits) > 0 {
			return fail("validation_error", "splits cannot be provided when split_mode is omitted or \"default\"")
		}
		splitMode = "default"
	} else {
		parsedSplits, err = parseMCPSplits(splitMode, in.Splits, gctx.members, curr, gctx.callerID)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	var createIn createRecurringInput
	createIn.GroupID = gctx.group.ID
	createIn.Body.Payee = payee
	createIn.Body.Description = desc
	createIn.Body.Icon = icon
	createIn.Body.Category = category
	createIn.Body.Tags = in.Tags
	createIn.Body.AmountMinor = amountMinor
	createIn.Body.Currency = &curr
	createIn.Body.PaidByUserID = paidByMember.ID
	createIn.Body.SplitMode = splitMode
	createIn.Body.Participants = parsedSplits.participants
	createIn.Body.ExactMinor = parsedSplits.exactMinor
	createIn.Body.Percents = parsedSplits.percents
	createIn.Body.Shares = parsedSplits.shares
	createIn.Body.Frequency = strings.TrimSpace(in.Frequency)
	if in.DayOfMonth != nil {
		if *in.DayOfMonth < 1 || *in.DayOfMonth > 31 {
			return fail("validation_error", "day_of_month must be between 1 and 31")
		}
		createIn.Body.DayOfMonth = *in.DayOfMonth
	}
	createIn.Body.NextRunDate = nextRunDate

	var (
		guard        expenseWindowGuard
		txOutsideWin *mcpWindowMeta
	)
	if len(linkIDs) > 0 {
		guard = s.mcpWindowGuard(now, &txOutsideWin)
	}
	out, linkedIDs, reassignedCount, err := s.createRecurringWithLinks(ctx, &createIn, linkIDs, guard)
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			win := *txOutsideWin
			return mcpCreateRecurringBillOutcome{
				status:     "outside_mcp_window",
				outsideWin: &win,
				errCode:    "outside_mcp_window",
				errMessage: fmt.Sprintf(
					"One or more expenses to link are outside your MCP visibility window (settled and older than %d days, before %s). Open SplitLedger directly to review older expenses.",
					win.HistoryDays,
					win.RollingCutoffDate,
				),
				webURL: mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
			}
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	ruleMap := s.formatMCPRecurringRule(out.Body, catIcons)
	ruleURL := mcpRecurringRuleURL(s.publicURL, gctx.group.ID, out.Body.ID)
	outcome := mcpCreateRecurringBillOutcome{
		status: "created",
		ruleID: out.Body.ID,
		rule:   ruleMap,
		webURL: ruleURL,
	}
	if len(linkIDs) > 0 {
		if linkedIDs == nil {
			linkedIDs = []string{}
		}
		outcome.hasLinks = true
		outcome.linkedCount = len(linkedIDs)
		outcome.reassignedCount = reassignedCount
		outcome.linkedIDs = linkedIDs
	}
	return outcome
}

func (s *server) mcpCreateRecurringBills(ctx context.Context, _ *mcp.CallToolRequest, in mcpCreateRecurringBillsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Bills) == 0 {
		return mcpErrorResult("validation_error", "bills must contain at least 1 item", nil)
	}
	if len(in.Bills) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("bills cannot exceed %d items", maxMCPBatchSize), nil)
	}

	// Reject overlapping link_expense_ids across bills upfront before mutating any row.
	seenLinkOwner := make(map[string]int)
	for i, bill := range in.Bills {
		seenInBill := make(map[string]struct{}, len(bill.LinkExpenseIDs))
		for _, rawID := range bill.LinkExpenseIDs {
			if containsControlChar(rawID) {
				continue
			}
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			if _, dupSame := seenInBill[id]; dupSame {
				continue
			}
			if prevIdx, dupOther := seenLinkOwner[id]; dupOther {
				return mcpErrorResult("validation_error", fmt.Sprintf("duplicate link_expense_id %q across bills[%d] and bills[%d]", id, prevIdx, i), nil)
			}
			seenInBill[id] = struct{}{}
			seenLinkOwner[id] = i
		}
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	catIcons := groupCategoryIconsMap(gctx.group)
	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Bills))
	var created, outsideWindow, failed int

	for i, item := range in.Bills {
		outcome := s.createMCPRecurringBillItem(ctx, gctx, catIcons, item, now)
		entry := map[string]any{
			"index":  i,
			"status": outcome.status,
		}
		switch outcome.status {
		case "created":
			created++
			entry["rule_id"] = outcome.ruleID
			entry["rule"] = outcome.rule
			if outcome.webURL != "" {
				entry["url"] = outcome.webURL
			}
			if outcome.hasLinks {
				entry["linked_count"] = outcome.linkedCount
				entry["reassigned_count"] = outcome.reassignedCount
				entry["linked_ids"] = outcome.linkedIDs
			}
		case "outside_mcp_window":
			outsideWindow++
			entry["error"] = "outside_mcp_window"
			entry["message"] = outcome.errMessage
			if outcome.webURL != "" {
				entry["url"] = outcome.webURL
			}
			if outcome.outsideWin != nil {
				entry["mcp_window"] = *outcome.outsideWin
			}
		default:
			failed++
			entry["error"] = outcome.errCode
			entry["message"] = outcome.errMessage
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":              len(in.Bills),
			"created":            created,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpRecurringURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "created",
		succeeded:     created,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(in.Bills),
	})
}

// ---------------------------------------------------------------------------
// Write: update_recurring_bills (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpUpdateRecurringBillItemInput struct {
	RuleID      string          `json:"rule_id"`
	Payee       *string         `json:"payee,omitempty"`
	Description *string         `json:"description,omitempty"`
	Icon        *string         `json:"icon,omitempty"`
	Category    *string         `json:"category,omitempty"`
	Tags        *[]string       `json:"tags,omitempty"`
	TagsAdd     []string        `json:"tags_add,omitempty"`
	TagsRemove  []string        `json:"tags_remove,omitempty"`
	Amount      json.RawMessage `json:"amount,omitempty"`
	Currency    *string         `json:"currency,omitempty"`
	PaidBy      *string         `json:"paid_by,omitempty"`
	SplitMode   *string         `json:"split_mode,omitempty"`
	Splits      []mcpSplitEntry `json:"splits,omitempty"`
	Frequency   *string         `json:"frequency,omitempty"`
	DayOfMonth  *int            `json:"day_of_month,omitempty"`
	NextRunDate *string         `json:"next_run_date,omitempty"`
}

type mcpUpdateRecurringBillsInput struct {
	GroupID string                            `json:"group_id"`
	Updates []mcpUpdateRecurringBillItemInput `json:"updates"`
}

type mcpUpdateRecurringBillOutcome struct {
	status     string // "updated", "failed"
	ruleID     string
	rule       map[string]any
	webURL     string
	errCode    string
	errMessage string
}

func (s *server) updateMCPRecurringBillItem(ctx context.Context, gctx mcpGroupCtx, catIcons map[string]string, in mcpUpdateRecurringBillItemInput) mcpUpdateRecurringBillOutcome {
	ruleID := strings.TrimSpace(in.RuleID)
	fail := func(code, msg string) mcpUpdateRecurringBillOutcome {
		return mcpUpdateRecurringBillOutcome{
			status:     "failed",
			ruleID:     ruleID,
			errCode:    code,
			errMessage: msg,
		}
	}

	if containsControlChar(in.RuleID) {
		return fail("validation_error", "rule_id must not contain control characters")
	}
	if ruleID == "" {
		return fail("validation_error", "rule_id is required")
	}

	var updateIn updateRecurringInput
	updateIn.GroupID = gctx.group.ID
	updateIn.RuleID = ruleID

	if in.Payee != nil {
		v, err := validateMCPTextField("payee", *in.Payee, maxPayeeRunes, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		updateIn.Body.Payee = &v
	}
	if in.Description != nil {
		v, err := validateMCPTextField("description", *in.Description, maxDescriptionRunes, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		updateIn.Body.Description = &v
	}
	if in.Icon != nil {
		v, err := validateMCPTextField("icon", *in.Icon, ledger.MaxCategoryIconRunes, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		updateIn.Body.Icon = &v
	}
	if in.Category != nil {
		v, err := validateMCPTextField("category", *in.Category, ledger.MaxCategoryRunes, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		updateIn.Body.Category = &v
	}
	hasTagsReplace := in.Tags != nil
	hasTagsIncremental := in.TagsAdd != nil || in.TagsRemove != nil
	if hasTagsReplace && hasTagsIncremental {
		return fail("validation_error", "tags cannot be combined with tags_add or tags_remove")
	}
	var tagsPatch *tagPatch
	if hasTagsIncremental {
		var err error
		tagsPatch, err = validateTagPatch(in.TagsAdd, in.TagsRemove)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}
	if in.Tags != nil {
		for _, tag := range *in.Tags {
			if containsControlChar(tag) {
				return fail("validation_error", "tags must not contain control characters")
			}
		}
		tagsCopy := *in.Tags
		if tagsCopy == nil {
			tagsCopy = []string{}
		}
		updateIn.Body.Tags = tagsCopy
	}
	if in.Frequency != nil {
		f := strings.TrimSpace(*in.Frequency)
		updateIn.Body.Frequency = &f
	}
	if in.DayOfMonth != nil {
		if *in.DayOfMonth < 1 || *in.DayOfMonth > 31 {
			return fail("validation_error", "day_of_month must be between 1 and 31")
		}
		updateIn.Body.DayOfMonth = in.DayOfMonth
	}
	if in.NextRunDate != nil {
		d, err := validateISODate(*in.NextRunDate)
		if err != nil {
			return fail("validation_error", "next_run_date: "+err.Error())
		}
		updateIn.Body.NextRunDate = &d
	}

	curr := gctx.groupCurrency
	if in.Currency != nil {
		var err error
		curr, err = ledger.ValidateSupportedCurrency(*in.Currency)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		if curr != gctx.groupCurrency {
			return fail("validation_error", fmt.Sprintf("recurring rule currency must match group primary currency (%s)", gctx.groupCurrency))
		}
		updateIn.Body.Currency = &curr
	}
	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, curr, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		updateIn.Body.AmountMinor = &minor
	}
	if in.PaidBy != nil {
		m, err := resolveMCPGroupMember(gctx.members, *in.PaidBy, gctx.callerID)
		if err != nil {
			return fail("validation_error", "paid_by: "+err.Error())
		}
		updateIn.Body.PaidByUserID = &m.ID
	}

	if in.SplitMode != nil {
		sm := strings.TrimSpace(*in.SplitMode)
		updateIn.Body.SplitMode = &sm
		if sm == "default" {
			if len(in.Splits) > 0 {
				return fail("validation_error", "splits cannot be provided when split_mode is \"default\"")
			}
		} else {
			parsedSplits, err := parseMCPSplits(sm, in.Splits, gctx.members, curr, gctx.callerID)
			if err != nil {
				return fail("validation_error", err.Error())
			}
			updateIn.Body.Participants = parsedSplits.participants
			updateIn.Body.ExactMinor = parsedSplits.exactMinor
			updateIn.Body.Percents = parsedSplits.percents
			updateIn.Body.Shares = parsedSplits.shares
		}
	} else if len(in.Splits) > 0 {
		return fail("validation_error", "split_mode is required when splits are provided")
	}

	out, err := s.updateRecurringRuleWithTagPatch(ctx, &updateIn, tagsPatch)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	return mcpUpdateRecurringBillOutcome{
		status: "updated",
		ruleID: out.Body.Rule.ID,
		rule:   s.formatMCPRecurringRule(out.Body.Rule, catIcons),
		webURL: mcpRecurringRuleURL(s.publicURL, gctx.group.ID, out.Body.Rule.ID),
	}
}

func (s *server) mcpUpdateRecurringBills(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateRecurringBillsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Updates) == 0 {
		return mcpErrorResult("validation_error", "updates must contain at least 1 item", nil)
	}
	if len(in.Updates) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("updates cannot exceed %d items", maxMCPBatchSize), nil)
	}

	seen := make(map[string]struct{}, len(in.Updates))
	for i, u := range in.Updates {
		if containsControlChar(u.RuleID) {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].rule_id must not contain control characters", i), nil)
		}
		id := strings.TrimSpace(u.RuleID)
		if id == "" {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].rule_id is required", i), nil)
		}
		if _, dup := seen[id]; dup {
			return mcpErrorResult("validation_error", fmt.Sprintf("duplicate rule_id %q in updates", id), nil)
		}
		seen[id] = struct{}{}
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	catIcons := groupCategoryIconsMap(gctx.group)
	results := make([]map[string]any, 0, len(in.Updates))
	var updated, failed int

	for i, item := range in.Updates {
		outcome := s.updateMCPRecurringBillItem(ctx, gctx, catIcons, item)
		entry := map[string]any{
			"index":   i,
			"rule_id": outcome.ruleID,
			"status":  outcome.status,
		}
		if outcome.status == "updated" {
			updated++
			entry["rule"] = outcome.rule
			if outcome.webURL != "" {
				entry["url"] = outcome.webURL
			}
		} else {
			failed++
			entry["error"] = outcome.errCode
			entry["message"] = outcome.errMessage
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":   len(in.Updates),
			"updated": updated,
			"failed":  failed,
		},
		"url": mcpRecurringURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel: "updated",
		succeeded:    updated,
		failed:       failed,
		total:        len(in.Updates),
	})
}

// ---------------------------------------------------------------------------
// Write: stop_recurring_bills (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpStopRecurringBillsInput struct {
	GroupID string   `json:"group_id"`
	RuleIDs []string `json:"rule_ids"`
}

func validateUniqueMCPRecurringRuleIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("rule_ids must contain at least 1 rule ID")
	}
	if len(raw) > maxMCPBatchSize {
		return nil, fmt.Errorf("rule_ids cannot exceed %d items", maxMCPBatchSize)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if containsControlChar(item) {
			return nil, errors.New("rule_ids must not contain control characters")
		}
		id := strings.TrimSpace(item)
		if id == "" {
			return nil, errors.New("rule_ids must not contain blank IDs")
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("duplicate rule_id %q in rule_ids", id)
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func (s *server) mcpStopRecurringBills(ctx context.Context, _ *mcp.CallToolRequest, in mcpStopRecurringBillsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	ruleIDs, err := validateUniqueMCPRecurringRuleIDs(in.RuleIDs)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	catIcons := groupCategoryIconsMap(gctx.group)
	results := make([]map[string]any, 0, len(ruleIDs))
	var stopped, failed int

	for i, ruleID := range ruleIDs {
		out, err := s.handleStopRecurring(ctx, &recurringPathInput{
			GroupID: gctx.group.ID,
			RuleID:  ruleID,
		})
		if err != nil {
			failed++
			code, msg := mcpHumaErrorCodeAndMessage(err)
			results = append(results, map[string]any{
				"index":   i,
				"rule_id": ruleID,
				"status":  "failed",
				"error":   code,
				"message": msg,
			})
			continue
		}
		stopped++
		ruleMap := s.formatMCPRecurringRule(out.Body.Rule, catIcons)
		ruleURL := mcpRecurringRuleURL(s.publicURL, gctx.group.ID, out.Body.Rule.ID)
		entry := map[string]any{
			"index":   i,
			"rule_id": out.Body.Rule.ID,
			"status":  "stopped",
			"rule":    ruleMap,
		}
		if ruleURL != "" {
			entry["url"] = ruleURL
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":   len(ruleIDs),
			"stopped": stopped,
			"failed":  failed,
		},
		"url": mcpRecurringURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel: "stopped",
		succeeded:    stopped,
		failed:       failed,
		total:        len(ruleIDs),
	})
}

// ---------------------------------------------------------------------------
// Write: link_expenses_to_recurring_bill / unlink_expenses_from_recurring_bill
// ---------------------------------------------------------------------------

type mcpRecurringExpenseIDsInput struct {
	GroupID    string   `json:"group_id"`
	RuleID     string   `json:"rule_id"`
	ExpenseIDs []string `json:"expense_ids"`
}

func (s *server) mcpLinkExpensesToRecurringBill(ctx context.Context, _ *mcp.CallToolRequest, in mcpRecurringExpenseIDsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	if containsControlChar(in.RuleID) {
		return mcpErrorResult("validation_error", "rule_id must not contain control characters", nil)
	}
	expenseIDs, err := validateMCPBulkExpenseIDs(in.ExpenseIDs)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	var bulkIn bulkAttachExpensesToRecurringInput
	bulkIn.GroupID = gctx.group.ID
	bulkIn.RuleID = ruleID
	bulkIn.Body.ExpenseIDs = expenseIDs

	now := time.Now().UTC()
	var txOutsideWin *mcpWindowMeta
	out, err := s.bulkAttachExpensesToRecurringWithGuard(ctx, &bulkIn, s.mcpWindowGuard(now, &txOutsideWin))
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return mcpRecurringOutsideWindowResult(s.publicURL, gctx.group.ID, "link", *txOutsideWin)
		}
		return mcpFromHumaError(err)
	}

	linkedIDs := out.Body.LinkedIDs
	if linkedIDs == nil {
		linkedIDs = []string{}
	}
	catIcons := groupCategoryIconsMap(gctx.group)
	ruleURL := mcpRecurringRuleURL(s.publicURL, gctx.group.ID, out.Body.Rule.ID)
	return mcpJSONResult(map[string]any{
		"status":           "linked",
		"rule":             s.formatMCPRecurringRule(out.Body.Rule, catIcons),
		"linked_count":     out.Body.LinkedCount,
		"reassigned_count": out.Body.ReassignedCount,
		"linked_ids":       linkedIDs,
		"url":              ruleURL,
	})
}

func (s *server) mcpUnlinkExpensesFromRecurringBill(ctx context.Context, _ *mcp.CallToolRequest, in mcpRecurringExpenseIDsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	if containsControlChar(in.RuleID) {
		return mcpErrorResult("validation_error", "rule_id must not contain control characters", nil)
	}
	expenseIDs, err := validateMCPBulkExpenseIDs(in.ExpenseIDs)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	var bulkIn bulkDetachExpensesFromRecurringInput
	bulkIn.GroupID = gctx.group.ID
	bulkIn.RuleID = ruleID
	bulkIn.Body.ExpenseIDs = expenseIDs

	now := time.Now().UTC()
	var txOutsideWin *mcpWindowMeta
	out, err := s.bulkDetachExpensesFromRecurringWithGuard(ctx, &bulkIn, s.mcpWindowGuard(now, &txOutsideWin))
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return mcpRecurringOutsideWindowResult(s.publicURL, gctx.group.ID, "unlink", *txOutsideWin)
		}
		return mcpFromHumaError(err)
	}

	unlinkedIDs := out.Body.UnlinkedIDs
	if unlinkedIDs == nil {
		unlinkedIDs = []string{}
	}
	catIcons := groupCategoryIconsMap(gctx.group)
	ruleURL := mcpRecurringRuleURL(s.publicURL, gctx.group.ID, out.Body.Rule.ID)
	return mcpJSONResult(map[string]any{
		"status":         "unlinked",
		"rule":           s.formatMCPRecurringRule(out.Body.Rule, catIcons),
		"unlinked_count": out.Body.UnlinkedCount,
		"unlinked_ids":   unlinkedIDs,
		"url":            ruleURL,
	})
}
