package api

import (
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	maxMCPSplitEntries       = 50
	maxMCPRefundDescRunes    = 200
	maxMCPNoteRunes          = 500
	maxMCPExpenseItemIDRunes = 128
	maxMCPBatchSize          = 25
)

var (
	errMCPPossibleDuplicate = errors.New("possible duplicate expense")
	errMCPOutsideWindow     = errors.New("expense outside mcp visibility window")
)

func mcpWriteDestructiveAnnotations(title string) *mcp.ToolAnnotations {
	destructive := true
	openWorld := false
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: &destructive,
		IdempotentHint:  false,
		OpenWorldHint:   &openWorld,
	}
}

func mcpRestoreAnnotations(title string) *mcp.ToolAnnotations {
	destructive := false
	openWorld := false
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: &destructive,
		IdempotentHint:  true,
		OpenWorldHint:   &openWorld,
	}
}

func mcpSplitItemSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Split entry. For equal mode, pass {\"member\": \"...\"} only. For exact/percent/shares modes, include amount/percent/shares respectively.",
		"properties": map[string]any{
			"member":  map[string]any{"type": "string", "description": "Group member user_id, email, or unique display name."},
			"amount":  map[string]any{"type": []string{"string", "number"}, "description": "Decimal amount for exact split mode (e.g. \"12.50\")."},
			"percent": map[string]any{"type": "number", "description": "Percentage (0-100) for percent split mode."},
			"shares":  map[string]any{"type": "number", "description": "Positive share weight for shares split mode."},
		},
		"required":             []string{"member"},
		"additionalProperties": false,
	}
}

func mcpExpenseItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":              map[string]any{"type": "string", "description": "Optional existing line item ID (preserve when updating an expense with active items-mode refunds)."},
			"name":            map[string]any{"type": "string", "description": "Line item name."},
			"amount":          map[string]any{"type": []string{"string", "number"}, "description": "Line item total decimal amount (NOT unit price; e.g. \"10.00\" for 2x$5.00). May be negative (e.g. \"-10.00\", \"-$10.00\", \"-¥500\") ONLY when allocation_mode is \"proportional\" (with no category or assigned_to)."},
			"quantity":        map[string]any{"type": "integer", "minimum": 1, "description": "Quantity (defaults to 1)."},
			"assigned_to":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Group members (user_id, email, or unique display name) sharing this item (omit for personal expenses)."},
			"category":        map[string]any{"type": "string", "description": "Optional per-item category override matching the group's configured categories (on update, omit to preserve the item's existing category, or pass \"\" to clear and inherit the parent expense category; must be empty on negative proportional items)."},
			"allocation_mode": map[string]any{"type": "string", "enum": []string{"assigned", "proportional"}, "description": "Optional allocation mode (defaults to \"assigned\"). Use \"proportional\" for fees, shipping, CRV, or negative coupons/discounts allocated proportionally across assigned items (omit assigned_to; omit category on negative items; on update, omit to preserve existing mode)."},
		},
		"required":             []string{"name", "amount"},
		"additionalProperties": false,
	}
}

func mcpMetadataSchema(description string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": map[string]any{"type": "string"},
		"maxProperties":        maxMetadataEntries,
		"description":          description,
	}
}

func mcpAddExpenseItemProperties() map[string]any {
	return map[string]any{
		"payee":        map[string]any{"type": "string", "description": "Merchant or payee name."},
		"amount":       map[string]any{"type": []string{"string", "number"}, "description": "Total decimal amount (e.g. \"42.50\" for USD, \"1500\" for JPY). Optional only for itemized mode when items[] are provided."},
		"currency":     map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code. Defaults to the group's primary currency."},
		"paid_by":      map[string]any{"type": "string", "description": "Payer user_id, email, unique display name, or \"me\"/\"self\" for the caller."},
		"description":  map[string]any{"type": "string", "description": "Optional expense description or note."},
		"date":         map[string]any{"type": "string", "description": "Optional ISO calendar date (YYYY-MM-DD). Defaults to server UTC today."},
		"split_mode":   map[string]any{"type": "string", "enum": []string{"equal", "exact", "percent", "shares", "itemized", "personal"}, "description": "Optional split mode. Omit BOTH split_mode and splits to apply the group's default split rule. Passing \"equal\" with omitted splits[] splits equally among all group members; \"exact\", \"percent\", or \"shares\" require splits[]. Use \"personal\" for an unsplit expense owed 100% by paid_by (optional receipt items[], tax, and tip are allowed without assigned_to)."},
		"splits":       map[string]any{"type": "array", "items": mcpSplitItemSchema(), "description": "Optional explicit split allocations. Requires split_mode; omit both split_mode and splits to use the group's default split rule. For equal mode, omit splits[] for all group members or pass [{\"member\": \"...\"}] for a subset."},
		"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional freeform tags."},
		"metadata":     mcpMetadataSchema("Optional string key/value metadata (up to 30 entries; keys max 64 bytes, values max 500 bytes, e.g. {\"order_id\": \"114-...\"})."),
		"category":     map[string]any{"type": "string", "description": "Optional category matching one of the group's configured categories. When omitted, auto-suggests from group history or falls back to \"Other\"."},
		"fx_rate":      map[string]any{"type": "string", "description": "Optional manual FX rate override (1 input currency = rate group currency)."},
		"fx_rate_date": map[string]any{"type": "string", "description": "Optional ISO date (YYYY-MM-DD) for manual FX rate."},
		"items":        map[string]any{"type": "array", "items": mcpExpenseItemSchema(), "description": "Optional receipt line items (group currency only; amount is line total, not unit price; must sum with tax/tip to total; omit assigned_to for personal expenses)."},
		"tax":          map[string]any{"type": []string{"string", "number"}, "description": "Optional decimal tax amount (group currency only)."},
		"tip":          map[string]any{"type": []string{"string", "number"}, "description": "Optional decimal tip amount (group currency only)."},
		"force":        map[string]any{"type": "boolean", "description": "Set true only after user confirms creating a likely duplicate expense."},
	}
}

func mcpUpdateExpenseItemProperties() map[string]any {
	return map[string]any{
		"expense_id":        map[string]any{"type": "string", "description": "Expense identifier."},
		"payee":             map[string]any{"type": "string", "description": "Optional updated payee name."},
		"description":       map[string]any{"type": "string", "description": "Optional updated description."},
		"date":              map[string]any{"type": "string", "description": "Optional updated ISO date (YYYY-MM-DD)."},
		"amount":            map[string]any{"type": []string{"string", "number"}, "description": "Optional updated decimal amount."},
		"currency":          map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code."},
		"paid_by":           map[string]any{"type": "string", "description": "Optional updated payer user_id, email, unique display name, or \"me\"/\"self\" for the caller."},
		"use_default_split": map[string]any{"type": "boolean", "description": "Set true to reset this expense to the group's configured default split rule. Mutually exclusive with split_mode and splits."},
		"split_mode":        map[string]any{"type": "string", "enum": []string{"equal", "exact", "percent", "shares", "itemized", "personal"}, "description": "Optional updated split mode. Omit BOTH split_mode and splits to preserve the existing split, or pass use_default_split: true to reset to the group's default split. Switching to \"equal\" with omitted splits[] splits equally among all group members; \"exact\", \"percent\", or \"shares\" require splits[]. Use \"personal\" for an unsplit expense owed 100% by paid_by (optional receipt items[], tax, and tip are allowed without assigned_to)."},
		"splits":            map[string]any{"type": "array", "items": mcpSplitItemSchema(), "description": "Optional updated split allocations. Omit both split_mode and splits to preserve the existing split; for equal mode, omit splits[] for all group members or pass [{\"member\": \"...\"}] for a subset; required when switching split_mode to exact, percent, or shares."},
		"tags":              map[string]any{"type": "array", "maxItems": maxTagsPerExpense, "items": map[string]any{"type": "string"}, "description": "Optional full replacement tags list (mutually exclusive with tags_add/tags_remove). Pass [] to clear all tags (omit to preserve existing tags)."},
		"tags_add":          map[string]any{"type": "array", "maxItems": maxTagsPerExpense, "items": map[string]any{"type": "string"}, "description": "Optional tags to add (MERGE semantics: normalized, deduplicated, mutually exclusive with tags; applied after tags_remove when both are passed). Up to 20 total tags per expense."},
		"tags_remove":       map[string]any{"type": "array", "maxItems": maxTagsPerExpense, "items": map[string]any{"type": "string"}, "description": "Optional tags to remove (MERGE semantics: normalized, leaves other tags intact, mutually exclusive with tags; applied before tags_add when both are passed)."},
		"metadata":          mcpMetadataSchema("Optional full replacement metadata map (mutually exclusive with metadata_set/metadata_remove). Pass {} to clear ALL metadata including keys such as imported_at (omit to preserve existing). Up to 30 entries; keys max 64 bytes, values max 500 bytes."),
		"metadata_set":      mcpMetadataSchema("Optional metadata keys to set or overwrite (MERGE semantics: merged atomically into existing metadata, preserving untouched keys; mutually exclusive with metadata). Up to 30 total entries per expense."),
		"metadata_remove":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": maxMetadataEntries, "description": "Optional metadata keys to remove (MERGE semantics: leaves other keys intact; mutually exclusive with metadata and cannot overlap with metadata_set)."},
		"category":          map[string]any{"type": "string", "description": "Optional updated category matching the group's configured categories."},
		"fx_rate":           map[string]any{"type": "string", "description": "Optional manual FX rate override."},
		"fx_rate_date":      map[string]any{"type": "string", "description": "Optional ISO date (YYYY-MM-DD) for manual FX rate."},
		"items":             map[string]any{"type": "array", "items": mcpExpenseItemSchema(), "description": "Optional replacement line items (pass [] to clear optional items; preserve id on existing items when active items-mode refunds exist; omit assigned_to for personal expenses)."},
		"tax":               map[string]any{"type": []string{"string", "number"}, "description": "Optional updated decimal tax amount."},
		"tip":               map[string]any{"type": []string{"string", "number"}, "description": "Optional updated decimal tip amount."},
	}
}

func (s *server) registerMCPWriteTools(srv *mcp.Server, hasRead bool) {
	var expenseUIMeta mcp.Meta
	if hasRead {
		expenseUIMeta = mcpUIToolMeta(mcpUIExpenseConfirmationURI)
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "add_expenses",
		Title:       "Add Expenses",
		Description: "Creates 1 to 25 shared SplitLedger expenses in one group atomically per item with built-in duplicate detection (returns status \"possible_duplicate\" unless force is true; when 0 items are created due to duplicates or errors, isError is true and nothing was saved). Omit both split_mode and splits to apply the group's default split rule; pass split_mode: \"equal\" without splits[] to split equally among all members, or pass splits[] for exact/percent/shares or a subset. Supports optional string key/value metadata. Items/tax/tip require group currency.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"force":    map[string]any{"type": "boolean", "description": "Optional default duplicate override for items in this call (overridden by per-item force if explicitly provided)."},
				"expenses": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type":                 "object",
						"properties":           mcpAddExpenseItemProperties(),
						"required":             []string{"payee", "paid_by"},
						"additionalProperties": false,
					},
					"description": "Expenses to create (1 to 25).",
				},
			},
			"required":             []string{"group_id", "expenses"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Add Expenses"),
		Meta:        expenseUIMeta,
	}, s.mcpAddExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_expenses",
		Title:       "Update Expenses",
		Description: "Updates 1 to 25 SplitLedger expenses within the caller's MCP visibility window (atomic per item; unique expense_id values required). Omit both split_mode and splits to preserve each expense's existing split; pass use_default_split: true to reset to the group's default split rule; switching split_mode to \"equal\" with omitted splits[] splits equally among all members, while exact/percent/shares require splits[]. Collection updates: field (tags/metadata/items/splits) replaces the full value ([]/{} clears); tags_add/tags_remove and metadata_set/metadata_remove merge incrementally and are mutually exclusive with their full-replace field. Preserve item.id when active items-mode refunds exist. Supports post-settlement adjustments. Out-of-window items return outside_mcp_window with a SplitLedger web_url.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"updates": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type":                 "object",
						"properties":           mcpUpdateExpenseItemProperties(),
						"required":             []string{"expense_id"},
						"additionalProperties": false,
					},
					"description": "Expense updates to apply (1 to 25 unique expense_id values).",
				},
			},
			"required":             []string{"group_id", "updates"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Update Expenses"),
		Meta:        expenseUIMeta,
	}, s.mcpUpdateExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_expenses",
		Title:       "Delete Expenses",
		Description: "Soft-deletes 1 to 25 SplitLedger expenses within the caller's MCP visibility window (recoverable via restore_expenses; hard delete is never performed). Duplicate IDs are deduplicated in order. Returns per-item status including outside_mcp_window with a SplitLedger web_url for any out-of-window expense.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"expense_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"minItems":    1,
					"maxItems":    maxMCPBatchSize,
					"description": "Expense identifiers to soft-delete (1 to 25; duplicate IDs are deduplicated in order).",
				},
			},
			"required":             []string{"group_id", "expense_ids"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Delete Expenses"),
	}, s.mcpDeleteExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "restore_expenses",
		Title:       "Restore Expenses",
		Description: "Restores 1 to 25 soft-deleted SplitLedger expenses within the caller's MCP visibility window. Duplicate IDs are deduplicated in order. Idempotent: already-active expenses return status \"already_active\" without error. Returns per-item web_url (and url on expense).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"expense_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"minItems":    1,
					"maxItems":    maxMCPBatchSize,
					"description": "Expense identifiers to restore (1 to 25; duplicate IDs are deduplicated in order).",
				},
			},
			"required":             []string{"group_id", "expense_ids"},
			"additionalProperties": false,
		},
		Annotations: mcpRestoreAnnotations("Restore Expenses"),
	}, s.mcpRestoreExpenses)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "add_refunds",
		Title:       "Add Refunds",
		Description: "Creates 1 to 25 linked SplitLedger refunds (full, proportional, custom, or items mode) against existing expenses within the caller's MCP visibility window. Each refund runs independently in its own atomic transaction. Supports pending or confirmed status and non-payer recipient resolution.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"refunds": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxMCPBatchSize,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"expense_id":  map[string]any{"type": "string", "description": "Parent expense identifier."},
							"mode":        map[string]any{"type": "string", "enum": []string{"full", "items", "proportional", "custom"}, "description": "Refund split mode."},
							"amount":      map[string]any{"type": []string{"string", "number"}, "description": "Optional decimal refund amount (required for proportional/custom modes; optional for full/items modes)."},
							"currency":    map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code (must match group primary currency)."},
							"date":        map[string]any{"type": "string", "description": "Optional ISO refund date (YYYY-MM-DD). Defaults to server UTC today."},
							"description": map[string]any{"type": "string", "description": "Optional refund description (max 200 characters)."},
							"received_by": map[string]any{"type": "string", "description": "Optional member (user_id, email, or unique display name) receiving the refund. Defaults to parent expense payer."},
							"status":      map[string]any{"type": "string", "enum": []string{"pending", "confirmed"}, "description": "Refund status (defaults to confirmed)."},
							"note":        map[string]any{"type": "string", "description": "Optional refund note (max 500 characters)."},
							"items": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"expense_item_id": map[string]any{"type": "string", "description": "Parent expense line item ID."},
										"quantity":        map[string]any{"type": "integer", "minimum": 1, "description": "Quantity being refunded (defaults to 1)."},
									},
									"required":             []string{"expense_item_id"},
									"additionalProperties": false,
								},
								"description": "Selected parent line items for items mode.",
							},
							"custom_credits": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"member": map[string]any{"type": "string", "description": "Group member user_id, email, or unique display name."},
										"amount": map[string]any{"type": []string{"string", "number"}, "description": "Decimal credit amount for this member."},
									},
									"required":             []string{"member", "amount"},
									"additionalProperties": false,
								},
								"description": "Explicit per-member credit amounts for custom mode.",
							},
						},
						"required":             []string{"expense_id", "mode"},
						"additionalProperties": false,
					},
					"description": "Refunds to create (1 to 25).",
				},
			},
			"required":             []string{"group_id", "refunds"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Add Refunds"),
		Meta:        expenseUIMeta,
	}, s.mcpAddRefunds)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "record_settlement",
		Title:       "Record Settlement",
		Description: "Records a partial or full SplitLedger settlement payment between two group members, advancing settlement checkpoints cleanly when balances reach zero.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":     map[string]any{"type": "string", "description": "Group identifier."},
				"from_member":  map[string]any{"type": "string", "description": "Sender user_id, email, or unique display name."},
				"to_member":    map[string]any{"type": "string", "description": "Recipient user_id, email, or unique display name."},
				"amount":       map[string]any{"type": []string{"string", "number"}, "description": "Decimal settlement amount (e.g. \"25.00\" for USD, \"3000\" for JPY)."},
				"currency":     map[string]any{"type": "string", "enum": []string{"USD", "JPY"}, "description": "Optional ISO currency code. Defaults to the group's primary currency."},
				"method":       map[string]any{"type": "string", "enum": []string{"venmo", "zelle", "cash", "bank"}, "description": "Payment method (defaults to \"venmo\" for USD groups, \"bank\" otherwise)."},
				"date":         map[string]any{"type": "string", "description": "Optional ISO settlement date (YYYY-MM-DD). Defaults to server UTC today."},
				"note":         map[string]any{"type": "string", "description": "Optional settlement note (max 500 characters)."},
				"fx_rate":      map[string]any{"type": "string", "description": "Optional manual FX rate override."},
				"fx_rate_date": map[string]any{"type": "string", "description": "Optional ISO date (YYYY-MM-DD) for manual FX rate."},
			},
			"required":             []string{"group_id", "from_member", "to_member", "amount"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Record Settlement"),
	}, s.mcpRecordSettlement)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "confirm_recurring_bill",
		Title:       "Confirm Recurring Bill",
		Description: "Confirms a due SplitLedger recurring bill occurrence and creates the linked expense, inheriting the rule's split, category, and tags. Requires expected_run_date (YYYY-MM-DD) matching next_run_date to prevent double-confirming a cycle.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id":          map[string]any{"type": "string", "description": "Group identifier."},
				"rule_id":           map[string]any{"type": "string", "description": "Recurring rule identifier."},
				"expected_run_date": map[string]any{"type": "string", "description": "Required YYYY-MM-DD idempotency guard matching the rule's current next_run_date."},
				"amount":            map[string]any{"type": []string{"string", "number"}, "description": "Optional decimal amount override for this occurrence."},
				"date":              map[string]any{"type": "string", "description": "Optional expense date override (YYYY-MM-DD). Defaults to the rule's next_run_date."},
				"paid_by":           map[string]any{"type": "string", "description": "Optional payer override (user_id, email, or unique display name)."},
				"note":              map[string]any{"type": "string", "description": "Optional note recorded as an initial comment (max 500 characters)."},
			},
			"required":             []string{"group_id", "rule_id", "expected_run_date"},
			"additionalProperties": false,
		},
		Annotations: mcpWriteDestructiveAnnotations("Confirm Recurring Bill"),
	}, s.mcpConfirmRecurringBill)

	catAnnotations := mcpWriteDestructiveAnnotations("Update Group Categories")
	catAnnotations.IdempotentHint = true
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_group_categories",
		Title:       "Update Group Categories",
		Description: "Updates a SplitLedger group's allowed category picker list and required default emoji icons. Provide either categories (full ordered replacement list) OR incremental add/remove lists (not both), or category_icons alone to update icons for existing categories. Every category must have a non-empty emoji icon (no silent auto-defaulting on add or replacement). \"Other\" is always preserved. Existing expenses retain their current category string.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_id": map[string]any{"type": "string", "description": "Group identifier."},
				"categories": map[string]any{
					"type":        "array",
					"maxItems":    ledger.MaxGroupCategories,
					"items":       map[string]any{"type": "string"},
					"description": "Full ordered replacement category list (mutually exclusive with add/remove; \"Other\" is always preserved). Every category must have a non-empty emoji in category_icons (existing icons are preserved only when category_icons is omitted and no new categories are added).",
				},
				"category_icons": map[string]any{
					"type":                 "object",
					"maxProperties":        ledger.MaxGroupCategories,
					"additionalProperties": map[string]any{"type": "string"},
					"description":          "Mapping of category name to non-empty emoji icon (max 32 characters; supports ZWJ sequences). Required for every category when replacing categories (including Other), required for every newly added category in add, and may be passed alone to update icons on existing categories.",
				},
				"add": map[string]any{
					"type":        "array",
					"maxItems":    ledger.MaxGroupCategories,
					"items":       map[string]any{"type": "string"},
					"description": "Categories to append if not already present (case-insensitive check; mutually exclusive with categories; applied after remove when both are passed). Named add (rather than categories_add) for backward compatibility. Every new category requires a non-empty emoji in category_icons.",
				},
				"remove": map[string]any{
					"type":        "array",
					"maxItems":    ledger.MaxGroupCategories,
					"items":       map[string]any{"type": "string"},
					"description": "Categories to remove (case-insensitive; \"Other\" is always preserved; mutually exclusive with categories; applied before add when both are passed). Named remove (rather than categories_remove) for backward compatibility.",
				},
			},
			"required":             []string{"group_id"},
			"additionalProperties": false,
		},
		Annotations: catAnnotations,
	}, s.mcpUpdateGroupCategories)
}
