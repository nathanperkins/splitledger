package api

import (
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
		Description: "Lists all SplitLedger groups the signed-in user belongs to, including group ID, name, primary currency, default split rule, categories, category icons, member roster, and web URL.",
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
				"group_id":           map[string]any{"type": "string", "description": "Group identifier."},
				"query":              map[string]any{"type": "string", "description": "Optional search text matching payee, description, category, metadata, comments, or amount."},
				"tag":                map[string]any{"type": "string", "description": "Optional tag filter."},
				"category":           map[string]any{"type": "string", "description": "Optional category filter."},
				"date_from":          map[string]any{"type": "string", "description": "Optional inclusive start date (YYYY-MM-DD)."},
				"date_to":            map[string]any{"type": "string", "description": "Optional inclusive end date (YYYY-MM-DD)."},
				"payer":              map[string]any{"type": "string", "description": "Optional payer user_id, email, or unique display name."},
				"settled":            map[string]any{"type": "boolean", "description": "Optional filter: true for settled items only, false for open-cycle items only."},
				"include_refunds":    map[string]any{"type": "boolean", "description": "Whether to include linked refunds (default true)."},
				"untagged":           map[string]any{"type": "boolean", "description": "Optional filter: true for items with no tags, false for items with at least one tag. Mutually exclusive with tag when true. On refunds, matches only when the parent expense is inside the MCP visibility window."},
				"exclude_categories": map[string]any{"type": "array", "maxItems": maxSpendingCategoryFilters, "items": map[string]any{"type": "string", "maxLength": maxSpendingCategoryFilterLen}, "description": "Optional list of categories to exclude (case-insensitive; slice-aware on mixed-category receipts). On refunds, matches only when the parent expense is inside the MCP visibility window."},
				"exclude_tags":       map[string]any{"type": "array", "maxItems": maxSpendingTagFilters, "items": map[string]any{"type": "string", "maxLength": maxSpendingTagFilterLen}, "description": "Optional list of tags to exclude (AND-NOT). On refunds, matches only when the parent expense is inside the MCP visibility window."},
				"exclude_untagged":   map[string]any{"type": "boolean", "description": "Optional filter: when true, excludes items with no tags. On refunds, matches only when the parent expense is inside the MCP visibility window."},
				"has_receipt":        map[string]any{"type": "boolean", "description": "Optional filter: true for expenses with a receipt attached, false for expenses without a receipt. Refunds do not carry receipts and are excluded whenever has_receipt is set."},
				"refund_status":      map[string]any{"type": "string", "enum": []string{"pending", "confirmed"}, "description": "Optional filter: return matching refund items only with this status (\"pending\" or \"confirmed\"). Requires include_refunds to not be false."},
				"recurring":          map[string]any{"type": "boolean", "description": "Optional filter: true for items linked to a recurring bill rule, false for non-recurring items. On refunds, inherits the parent expense's recurring status only when the parent expense is inside the MCP visibility window."},
				"split_mode":         map[string]any{"type": "string", "enum": []string{"shared", "personal", "equal", "exact", "percent", "shares", "itemized"}, "description": "Optional split mode filter. \"personal\" matches personal expenses (split_mode=personal or exactly one member with non-zero owed_minor, regardless of payer); \"shared\" matches all other expenses; exact mode matches that stored split mode. On refunds, inherits the parent expense's split mode and sole-ower status only when the parent expense is inside the MCP visibility window."},
				"sort_by":            map[string]any{"type": "string", "enum": []string{"date", "amount"}, "description": "Optional sort order (default \"date\", newest first; \"amount\" sorts highest group-currency amount first)."},
				"limit":              map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Max items to return (default 25)."},
				"cursor":             map[string]any{"type": "string", "description": "Opaque pagination cursor from a previous call."},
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
		Description: "Returns unrestricted SplitLedger aggregated monthly spending totals (gross, confirmed refunds, net, pending refunds) broken down by category and tag for a single YYYY-MM month or an inclusive 1–12 month range (from_month..to_month). Supports optional categories (array, takes precedence over legacy category), tags (array, OR union, takes precedence over legacy tag), untagged (combinable with tag/tags via OR union), exclude_categories (slice-aware), exclude_tags, exclude_untagged, involved_only, and shared_only (excludes personal expenses: split_mode=personal or exactly one member with non-zero owed_minor, regardless of payer, and their linked refunds) filters. Contains aggregate totals only — never individual line-item payees, descriptions, notes, or merchants.",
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
		Description: "Checks 1 to 25 candidate debits or refunds against existing SplitLedger expenses, refunds (including pending refunds within -3 to +60 days and date-independent order_id matches on existing refunds), FX originals, order/external IDs, and active recurring bill rules in one snapshot (ideal for receipts or statement reconciliation). Matches outside the caller's MCP visibility window are redacted to { outside_mcp_window: true }.",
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
							"kind":               map[string]any{"type": "string", "enum": []string{"debit", "refund"}, "description": "Optional candidate kind: \"debit\" (default) for charges, or \"refund\" for credits/returns seeking existing refunds and eligible parent expenses."},
							"date":               map[string]any{"type": "string", "description": "Candidate expense or refund date (YYYY-MM-DD)."},
							"amount":             map[string]any{"type": []string{"string", "number"}, "description": "Candidate decimal amount (e.g. \"42.50\" for USD, \"1500\" for JPY). Never pre-multiply into cents."},
							"currency":           map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code. Debit candidates may use any supported currency (matched against original_amount_minor/original_currency and order_id); refund candidates must match the group's primary currency."},
							"payee":              map[string]any{"type": "string", "description": "Candidate payee or merchant name."},
							"description":        map[string]any{"type": "string", "description": "Optional candidate description or note."},
							"order_id":           map[string]any{"type": "string", "maxLength": maxMCPRefIDRunes, "description": "Optional merchant order ID matched case-insensitively against expense metadata keys order_id, external_id, or statement_ref."},
							"external_id":        map[string]any{"type": "string", "maxLength": maxMCPRefIDRunes, "description": "Optional external statement/transaction ID matched case-insensitively against expense metadata keys order_id, external_id, or statement_ref."},
							"exclude_expense_id": map[string]any{"type": "string", "description": "Optional in-window expense ID to exclude from duplicate or refund-parent matches (never filters out-of-window entries)."},
						},
						"required":             []string{"date", "amount"},
						"additionalProperties": false,
					},
					"description": "Candidate debits or refunds to check for reconciliation matches (1 to 25).",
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

	previewAnnotations := mcpReadOnlyAnnotations("Preview Mutations")
	previewOpenWorld := true
	previewAnnotations.OpenWorldHint = &previewOpenWorld
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "preview_mutations",
		Title:       "Preview Mutations",
		Description: "Read-only dry-run validator for 1 to 25 combined add_expenses, update_expenses, add_refunds, and/or update_refunds operations. Computes exact splits, category allocation, read-only FX conversion (without writing fx_rates cache rows), duplicate warnings (force is ignored so duplicates are always reported; out-of-window matches are redacted), update diffs, post-settlement adjustment flags, and refund credits/remaining caps (each add_refunds/update_refunds item validates independently against the current committed refundable balance) without mutating the ledger. Out-of-window update/refund targets return outside_mcp_window with zero field leakage.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"add_expenses": map[string]any{
					"type":     "array",
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type":                 "object",
						"properties":           mcpAddExpenseItemProperties(),
						"required":             []string{"payee", "paid_by"},
						"additionalProperties": false,
					},
					"description": "Candidate expenses to validate and preview (combined total across all arrays: 1 to 25).",
				},
				"update_expenses": map[string]any{
					"type":     "array",
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type":                 "object",
						"properties":           mcpUpdateExpenseItemProperties(),
						"required":             []string{"expense_id"},
						"additionalProperties": false,
					},
					"description": "Candidate expense updates to validate and preview (unique expense_id values; combined total across all arrays: 1 to 25).",
				},
				"add_refunds": map[string]any{
					"type":     "array",
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type":                 "object",
						"properties":           mcpAddRefundItemProperties(),
						"required":             []string{"expense_id", "mode"},
						"additionalProperties": false,
					},
					"description": "Candidate refunds to validate and preview (combined total across all arrays: 1 to 25).",
				},
				"update_refunds": map[string]any{
					"type":     "array",
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type":                 "object",
						"properties":           mcpUpdateRefundItemProperties(),
						"required":             []string{"refund_id"},
						"additionalProperties": false,
					},
					"description": "Candidate refund updates to validate and preview (unique refund_id values; combined total across all arrays: 1 to 25).",
				},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Annotations: previewAnnotations,
	}, s.mcpPreviewMutations)
}

var errMCPValidation = errors.New("validation error")
