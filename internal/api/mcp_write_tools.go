package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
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

// ---------------------------------------------------------------------------
// Shared write helpers
// ---------------------------------------------------------------------------

type mcpSplitEntry struct {
	Member  string          `json:"member"`
	Amount  json.RawMessage `json:"amount,omitempty"`
	Percent *float64        `json:"percent,omitempty"`
	Shares  *float64        `json:"shares,omitempty"`
}

type mcpExpenseItemEntry struct {
	ID             string          `json:"id,omitempty"`
	Name           string          `json:"name"`
	Amount         json.RawMessage `json:"amount"`
	Quantity       *int            `json:"quantity,omitempty"`
	AssignedTo     []string        `json:"assigned_to,omitempty"`
	Category       *string         `json:"category,omitempty"`
	AllocationMode *string         `json:"allocation_mode,omitempty"`
}

func isRawJSONSet(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

func validateMCPTextField(label, raw string, maxRunes int, allowNewlines bool) (string, error) {
	if allowNewlines {
		for _, r := range raw {
			if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
				return "", fmt.Errorf("%s must not contain control characters", label)
			}
		}
	} else if containsControlChar(raw) {
		return "", fmt.Errorf("%s must not contain control characters", label)
	}
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", fmt.Errorf("%s must be at most %d characters", label, maxRunes)
	}
	return trimmed, nil
}

// sumMCPItemizedTotal computes sum(item.AmountMinor) + taxMinor + tipMinor using big.Int.
// AmountMinor is always the line item total (never multiplied by Quantity).
func sumMCPItemizedTotal(items []ExpenseItemDTO, taxMinor, tipMinor int64) (int64, error) {
	total := new(big.Int)
	for _, it := range items {
		total.Add(total, big.NewInt(it.AmountMinor))
	}
	total.Add(total, big.NewInt(taxMinor))
	total.Add(total, big.NewInt(tipMinor))
	if !total.IsInt64() || total.Int64() > ledger.MaxLedgerAmountMinor {
		return 0, fmt.Errorf("itemized total exceeds maximum ledger amount %d", ledger.MaxLedgerAmountMinor)
	}
	return total.Int64(), nil
}

type mcpGroupCtx struct {
	callerID      string
	group         sqlc.Group
	groupCurrency string
	members       groupMembersData
}

func (s *server) loadMCPGroupContext(ctx context.Context, groupID string) (mcpGroupCtx, error) {
	var out mcpGroupCtx
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		out = mcpGroupCtx{
			callerID:      caller.ID,
			group:         group,
			groupCurrency: curr,
			members:       members,
		}
		return nil
	})
	return out, err
}

func (s *server) mcpWindowGuard(now time.Time, outsideWin **mcpWindowMeta) expenseWindowGuard {
	return func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, existing sqlc.Expense, spRows []sqlc.ExpenseSplit) error {
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(existing, spRows) {
			meta := win.Meta()
			*outsideWin = &meta
			return errMCPOutsideWindow
		}
		return nil
	}
}

func (s *server) checkMCPExpenseWindow(ctx context.Context, groupID, expenseID string, now time.Time) (mcpGroupCtx, sqlc.Expense, *mcpWindowMeta, error) {
	var (
		gctx       mcpGroupCtx
		exp        sqlc.Expense
		outsideWin *mcpWindowMeta
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		row, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      expenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		spRows, err := q.ListExpenseSplits(ctx, row.ID)
		if err != nil {
			return err
		}
		win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
		if err != nil {
			return err
		}
		if !win.IsExpenseVisible(row, spRows) {
			meta := win.Meta()
			outsideWin = &meta
			return nil
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		curr := strings.TrimSpace(group.Currency)
		if curr == "" {
			curr = ledger.DefaultCurrency
		}
		gctx = mcpGroupCtx{
			callerID:      caller.ID,
			group:         group,
			groupCurrency: curr,
			members:       members,
		}
		exp = row
		return nil
	})
	return gctx, exp, outsideWin, err
}

type parsedMCPSplits struct {
	participants []string
	exactMinor   map[string]int64
	percents     map[string]float64
	shares       map[string]float64
}

func parseMCPSplits(mode string, entries []mcpSplitEntry, members groupMembersData, amountCurrency, callerID string) (parsedMCPSplits, error) {
	var out parsedMCPSplits
	trimmedMode := strings.TrimSpace(mode)
	if len(entries) == 0 {
		if ledger.SplitMode(trimmedMode) == ledger.SplitEqual {
			out.participants = slices.Clone(members.IDs)
		}
		return out, nil
	}
	if len(entries) > maxMCPSplitEntries {
		return out, fmt.Errorf("at most %d split entries are allowed", maxMCPSplitEntries)
	}
	if trimmedMode == "" {
		return out, errors.New("split_mode is required when splits are provided")
	}

	switch ledger.SplitMode(trimmedMode) {
	case ledger.SplitEqual:
		seen := make(map[string]bool, len(entries))
		out.participants = make([]string, 0, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if seen[m.ID] {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			seen[m.ID] = true
			out.participants = append(out.participants, m.ID)
		}
	case ledger.SplitExact:
		out.exactMinor = make(map[string]int64, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if _, dup := out.exactMinor[m.ID]; dup {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			if !isRawJSONSet(sp.Amount) {
				return out, fmt.Errorf("splits entry for %q requires amount in exact mode", m.Name)
			}
			minor, _, err := parseMCPAmountRaw(sp.Amount, amountCurrency, true)
			if err != nil {
				return out, fmt.Errorf("split amount for %q: %w", m.Name, err)
			}
			out.exactMinor[m.ID] = minor
		}
	case ledger.SplitPercent:
		out.percents = make(map[string]float64, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if _, dup := out.percents[m.ID]; dup {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			if sp.Percent == nil {
				return out, fmt.Errorf("splits entry for %q requires percent in percent mode", m.Name)
			}
			out.percents[m.ID] = *sp.Percent
		}
	case ledger.SplitShares:
		out.shares = make(map[string]float64, len(entries))
		for _, sp := range entries {
			m, err := resolveMCPGroupMember(members, sp.Member, callerID)
			if err != nil {
				return out, err
			}
			if _, dup := out.shares[m.ID]; dup {
				return out, fmt.Errorf("duplicate member %q in splits", m.Name)
			}
			if sp.Shares == nil {
				return out, fmt.Errorf("splits entry for %q requires shares in shares mode", m.Name)
			}
			out.shares[m.ID] = *sp.Shares
		}
	case ledger.SplitItemized:
		return out, errors.New("itemized mode uses items[] (with assigned_to[]) rather than splits[]")
	case ledger.SplitPersonal:
		return out, errors.New("personal mode assigns 100% to paid_by and does not accept splits[]")
	default:
		return out, fmt.Errorf("invalid split_mode %q", trimmedMode)
	}
	return out, nil
}

func parseMCPItems(entries []mcpExpenseItemEntry, members groupMembersData, currency string, existingByID map[string]sqlc.ExpenseItem, callerID string) ([]ExpenseItemDTO, error) {
	if len(entries) > maxExpenseItems {
		return nil, fmt.Errorf("at most %d items are allowed per expense", maxExpenseItems)
	}
	out := make([]ExpenseItemDTO, 0, len(entries))
	for i, it := range entries {
		var itemID string
		if it.ID != "" {
			if containsControlChar(it.ID) {
				return nil, fmt.Errorf("items[%d].id must not contain control characters", i)
			}
			itemID = strings.TrimSpace(it.ID)
			if utf8.RuneCountInString(itemID) > maxMCPExpenseItemIDRunes {
				return nil, fmt.Errorf("items[%d].id must be at most %d characters", i, maxMCPExpenseItemIDRunes)
			}
		}
		if containsControlChar(it.Name) {
			return nil, fmt.Errorf("items[%d].name must not contain control characters", i)
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			return nil, fmt.Errorf("items[%d].name is required", i)
		}
		if utf8.RuneCountInString(name) > maxExpenseItemName {
			return nil, fmt.Errorf("items[%d].name must be at most %d characters", i, maxExpenseItemName)
		}
		allocMode := ledger.ItemAllocationAssigned
		if it.AllocationMode == nil {
			if itemID != "" && existingByID != nil {
				if prev, ok := existingByID[itemID]; ok {
					allocMode = ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(prev.AllocationMode)))
				}
			}
		} else {
			if containsControlChar(*it.AllocationMode) {
				return nil, fmt.Errorf("items[%d].allocation_mode must not contain control characters", i)
			}
			allocMode = ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(*it.AllocationMode)))
			if !allocMode.Valid() {
				return nil, fmt.Errorf("items[%d].allocation_mode must be \"assigned\" or \"proportional\"", i)
			}
		}
		if !isRawJSONSet(it.Amount) {
			return nil, fmt.Errorf("items[%d].amount is required", i)
		}
		var (
			amtMinor int64
			err      error
		)
		if allocMode == ledger.ItemAllocationProportional {
			amtMinor, _, err = parseMCPSignedAmountRaw(it.Amount, currency, true)
		} else {
			amtMinor, _, err = parseMCPAmountRaw(it.Amount, currency, true)
		}
		if err != nil {
			return nil, fmt.Errorf("items[%d].amount: %w", i, err)
		}
		qty := 1
		if it.Quantity != nil {
			if *it.Quantity < 1 || *it.Quantity > maxExpenseItemQty {
				return nil, fmt.Errorf("items[%d].quantity must be between 1 and %d", i, maxExpenseItemQty)
			}
			qty = *it.Quantity
		}
		if len(it.AssignedTo) > maxMCPSplitEntries {
			return nil, fmt.Errorf("items[%d].assigned_to must contain at most %d members", i, maxMCPSplitEntries)
		}
		assigned := make([]string, 0, len(it.AssignedTo))
		for _, ref := range it.AssignedTo {
			m, err := resolveMCPGroupMember(members, ref, callerID)
			if err != nil {
				return nil, fmt.Errorf("items[%d].assigned_to: %w", i, err)
			}
			assigned = append(assigned, m.ID)
		}
		var itemCat string
		if it.Category == nil {
			if itemID != "" && existingByID != nil {
				if prev, ok := existingByID[itemID]; ok {
					itemCat = prev.Category
				}
			}
		} else if *it.Category != "" {
			if containsControlChar(*it.Category) {
				return nil, fmt.Errorf("items[%d].category must not contain control characters", i)
			}
			itemCat = strings.Join(strings.Fields(*it.Category), " ")
			if utf8.RuneCountInString(itemCat) > ledger.MaxCategoryRunes {
				return nil, fmt.Errorf("items[%d].category must be at most %d characters", i, ledger.MaxCategoryRunes)
			}
		}
		if allocMode == ledger.ItemAllocationProportional && len(assigned) > 0 {
			return nil, fmt.Errorf("items[%d].assigned_to is not allowed for proportional items", i)
		}
		if allocMode == ledger.ItemAllocationProportional && amtMinor < 0 && strings.TrimSpace(itemCat) != "" {
			return nil, fmt.Errorf("items[%d].category is not allowed on negative proportional items", i)
		}
		out = append(out, ExpenseItemDTO{
			ID:              itemID,
			Name:            name,
			AmountMinor:     amtMinor,
			Quantity:        qty,
			AssignedUserIDs: assigned,
			Category:        itemCat,
			AllocationMode:  string(allocMode),
		})
	}
	return out, nil
}

func validateMCPPersonalItems(entries []mcpExpenseItemEntry) error {
	for i, it := range entries {
		if len(it.AssignedTo) > 0 {
			return fmt.Errorf("items[%d].assigned_to is not allowed for personal expenses", i)
		}
	}
	return nil
}

func (s *server) buildMCPExpenseWriteResponse(detail ExpenseDetailDTO, groupID, status string, memberNames map[string]string) map[string]any {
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
			"assigned_to_names": mcpAssignedUserNames(it.AssignedUserIDs, memberNames),
			"allocation_mode":   it.AllocationMode,
		}
		if it.Category != "" {
			entry["category"] = it.Category
		}
		items = append(items, entry)
	}

	payload := map[string]any{
		"status":             status,
		"id":                 detail.ID,
		"group_id":           detail.GroupID,
		"payee":              detail.Payee,
		"description":        detail.Description,
		"category":           detail.Category,
		"tags":               detail.Tags,
		"metadata":           nonNilMetadata(detail.Metadata),
		"expense_date":       detail.ExpenseDate,
		"amount_minor":       detail.AmountMinor,
		"currency":           detail.Currency,
		"amount_formatted":   formatMCPMoney(detail.AmountMinor, detail.Currency),
		"tax_minor":          detail.TaxMinor,
		"tax_formatted":      formatMCPMoney(detail.TaxMinor, detail.Currency),
		"tip_minor":          detail.TipMinor,
		"tip_formatted":      formatMCPMoney(detail.TipMinor, detail.Currency),
		"paid_by_user_id":    detail.PaidByUserID,
		"paid_by_name":       detail.PaidByName,
		"split_mode":         detail.SplitMode,
		"user_net_minor":     detail.UserNetMinor,
		"user_net_formatted": formatMCPSignedMoney(detail.UserNetMinor, detail.Currency),
		"settlement_status":  detail.SettlementStatus,
		"has_receipt":        detail.ReceiptURI != "",
		"splits":             splits,
		"items":              items,
		"url":                mcpExpenseURL(s.publicURL, groupID, detail.ID),
	}
	if len(detail.CategoryBreakdown) > 0 {
		payload["category_breakdown"] = formatMCPCategoryBreakdown(detail.CategoryBreakdown, detail.Currency)
	}
	if detail.DeletedAt != "" {
		payload["deleted_at"] = detail.DeletedAt
	}
	if detail.OpenAdjustment != nil {
		payload["open_adjustment"] = detail.OpenAdjustment
	}
	if len(detail.Adjustments) > 0 {
		payload["adjustments"] = detail.Adjustments
	}
	if detail.RecurringRuleID != "" {
		payload["recurring_rule_id"] = detail.RecurringRuleID
	}
	if detail.OriginalAmountMinor != nil && detail.OriginalCurrency != "" {
		payload["original_amount_minor"] = *detail.OriginalAmountMinor
		payload["original_currency"] = detail.OriginalCurrency
		payload["original_amount_formatted"] = formatMCPMoney(*detail.OriginalAmountMinor, detail.OriginalCurrency)
		payload["fx_rate"] = detail.FXRate
		payload["fx_rate_date"] = detail.FXRateDate
		payload["fx_source"] = detail.FXSource
	}
	return payload
}

// ---------------------------------------------------------------------------
// 1. add_expenses
// ---------------------------------------------------------------------------

type mcpAddExpenseItemInput struct {
	Payee       string                `json:"payee"`
	Amount      json.RawMessage       `json:"amount,omitempty"`
	Currency    string                `json:"currency,omitempty"`
	PaidBy      string                `json:"paid_by"`
	Description string                `json:"description,omitempty"`
	Date        string                `json:"date,omitempty"`
	SplitMode   string                `json:"split_mode,omitempty"`
	Splits      []mcpSplitEntry       `json:"splits,omitempty"`
	Tags        []string              `json:"tags,omitempty"`
	Metadata    map[string]string     `json:"metadata,omitempty"`
	Category    string                `json:"category,omitempty"`
	FXRate      string                `json:"fx_rate,omitempty"`
	FXRateDate  string                `json:"fx_rate_date,omitempty"`
	Items       []mcpExpenseItemEntry `json:"items,omitempty"`
	Tax         json.RawMessage       `json:"tax,omitempty"`
	Tip         json.RawMessage       `json:"tip,omitempty"`
	Force       *bool                 `json:"force,omitempty"`
}

type mcpAddExpensesInput struct {
	GroupID  string                   `json:"group_id"`
	Force    bool                     `json:"force,omitempty"`
	Expenses []mcpAddExpenseItemInput `json:"expenses"`
}

type mcpAddExpenseOutcome struct {
	status     string // "created", "possible_duplicate", "failed"
	payee      string
	expenseID  string
	expense    map[string]any
	matches    []map[string]any
	dupWinMeta *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

func (s *server) addMCPExpenseItem(ctx context.Context, gctx mcpGroupCtx, in mcpAddExpenseItemInput, force bool, now time.Time) mcpAddExpenseOutcome {
	payeeLabel := ""
	fail := func(code, msg string) mcpAddExpenseOutcome {
		return mcpAddExpenseOutcome{
			status:     "failed",
			payee:      payeeLabel,
			errCode:    code,
			errMessage: msg,
		}
	}

	payee, desc, err := validatePayeeAndDescription(in.Payee, in.Description)
	if err != nil {
		return fail("validation_error", err.Error())
	}
	payeeLabel = payee

	expDate := strings.TrimSpace(in.Date)
	if expDate == "" {
		expDate = now.Format("2006-01-02")
	} else {
		expDate, err = validateISODate(expDate)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	metadata, err := validateMetadata(in.Metadata)
	if err != nil {
		return fail("validation_error", err.Error())
	}

	inputCurr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		inputCurr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	paidByMember, err := resolveMCPGroupMember(gctx.members, in.PaidBy, gctx.callerID)
	if err != nil {
		return fail("validation_error", err.Error())
	}

	splitMode := strings.TrimSpace(in.SplitMode)
	hasTax := isRawJSONSet(in.Tax)
	hasTip := isRawJSONSet(in.Tip)
	hasItems := len(in.Items) > 0

	// Reject foreign-currency itemized/tax/tip/items BEFORE any FX lookup.
	if inputCurr != gctx.groupCurrency {
		if splitMode == string(ledger.SplitItemized) || hasItems || hasTax || hasTip {
			return fail(
				"validation_error",
				fmt.Sprintf("foreign-currency itemized expenses, items, tax, and tip are not supported; enter them in %s", gctx.groupCurrency),
			)
		}
	}

	var items []ExpenseItemDTO
	if hasItems {
		if splitMode == string(ledger.SplitPersonal) {
			if err := validateMCPPersonalItems(in.Items); err != nil {
				return fail("validation_error", err.Error())
			}
		}
		items, err = parseMCPItems(in.Items, gctx.members, inputCurr, nil, gctx.callerID)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	var taxMinor, tipMinor int64
	if hasTax {
		taxMinor, _, err = parseMCPAmountRaw(in.Tax, inputCurr, true)
		if err != nil {
			return fail("validation_error", "tax: "+err.Error())
		}
	}
	if hasTip {
		tipMinor, _, err = parseMCPAmountRaw(in.Tip, inputCurr, true)
		if err != nil {
			return fail("validation_error", "tip: "+err.Error())
		}
	}

	var amountMinor int64
	if isRawJSONSet(in.Amount) {
		allowZero := splitMode == string(ledger.SplitItemized) && len(items) > 0
		amountMinor, _, err = parseMCPAmountRaw(in.Amount, inputCurr, allowZero)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	} else if splitMode != string(ledger.SplitItemized) || len(items) == 0 {
		return fail("validation_error", "amount is required")
	}

	// Validate line-total sum with big.Int (AmountMinor is line total, NOT unit price)
	// before FX resolution or duplicate detection.
	if hasItems || hasTax || hasTip {
		itemizedSum, sumErr := sumMCPItemizedTotal(items, taxMinor, tipMinor)
		if sumErr != nil {
			return fail("validation_error", sumErr.Error())
		}
		if amountMinor == 0 && splitMode == string(ledger.SplitItemized) && len(items) > 0 {
			if itemizedSum <= 0 {
				return fail("validation_error", "itemized total must be greater than zero")
			}
		}
	}

	parsedSplits, err := parseMCPSplits(splitMode, in.Splits, gctx.members, inputCurr, gctx.callerID)
	if err != nil {
		return fail("validation_error", err.Error())
	}

	var fxRatePtr, fxRateDatePtr *string
	if r := strings.TrimSpace(in.FXRate); r != "" {
		fxRatePtr = &r
	}
	if d := strings.TrimSpace(in.FXRateDate); d != "" {
		fxRateDatePtr = &d
	}

	// Resolve FX rate strictly ONCE outside the SQLite write lock.
	fxRes, err := s.resolveFXInput(ctx, inputCurr, gctx.groupCurrency, expDate, amountMinor, fxRatePtr, fxRateDatePtr)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	// Run duplicate guard atomically inside the write transaction when force is not true.
	var (
		dupMatches []map[string]any
		dupWinMeta mcpWindowMeta
		dupHook    createExpenseHook
	)
	if !force {
		dupHook = func(ctx context.Context, q *sqlc.Queries, caller *sqlc.User, group sqlc.Group, members groupMembersData, canonicalTotal int64) error {
			win, err := s.loadMCPVisibilityWindowTx(ctx, q, group.ID, caller.ID, now)
			if err != nil {
				return err
			}
			dupWinMeta = win.Meta()
			matches, _, err := s.findDuplicateMatchesMCPTx(ctx, q, group.ID, members, win, payee, desc, expDate, canonicalTotal, "", gctx.groupCurrency)
			if err != nil {
				return err
			}
			if len(matches) > 0 {
				dupMatches = matches
				return errMCPPossibleDuplicate
			}
			return nil
		}
	}

	var createIn createExpenseInput
	createIn.GroupID = gctx.group.ID
	createIn.Body.Payee = payee
	createIn.Body.Description = desc
	createIn.Body.ExpenseDate = expDate
	createIn.Body.AmountMinor = amountMinor
	createIn.Body.Currency = &inputCurr
	createIn.Body.FXRate = fxRatePtr
	createIn.Body.FXRateDate = fxRateDatePtr
	createIn.Body.PaidByUserID = paidByMember.ID
	createIn.Body.SplitMode = splitMode
	createIn.Body.Participants = parsedSplits.participants
	createIn.Body.ExactMinor = parsedSplits.exactMinor
	createIn.Body.Percents = parsedSplits.percents
	createIn.Body.Shares = parsedSplits.shares
	createIn.Body.Tags = in.Tags
	createIn.Body.Metadata = metadata
	createIn.Body.Category = strings.TrimSpace(in.Category)
	createIn.Body.Items = items
	createIn.Body.TaxMinor = taxMinor
	createIn.Body.TipMinor = tipMinor

	out, err := s.createExpenseWithFX(ctx, &createIn, &fxRes, dupHook)
	if err != nil {
		if errors.Is(err, errMCPPossibleDuplicate) {
			meta := dupWinMeta
			return mcpAddExpenseOutcome{
				status:     "possible_duplicate",
				payee:      payee,
				matches:    dupMatches,
				dupWinMeta: &meta,
				errMessage: "Possible duplicate expense(s) found. No expense was created. Review the matches with the user and retry with force: true only if they confirm creating it.",
			}
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	payload := s.buildMCPExpenseWriteResponse(out.Body, gctx.group.ID, "created", gctx.members.Names)
	webURL, _ := payload["url"].(string)
	return mcpAddExpenseOutcome{
		status:    "created",
		payee:     out.Body.Payee,
		expenseID: out.Body.ID,
		expense:   payload,
		webURL:    webURL,
	}
}

func (s *server) mcpAddExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpAddExpensesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Expenses) == 0 {
		return mcpErrorResult("validation_error", "expenses must contain at least 1 item", nil)
	}
	if len(in.Expenses) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("expenses cannot exceed %d items", maxMCPBatchSize), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Expenses))
	var created, possibleDup, failed int

	for i, item := range in.Expenses {
		force := in.Force
		if item.Force != nil {
			force = *item.Force
		}
		outcome := s.addMCPExpenseItem(ctx, gctx, item, force, now)
		entry := map[string]any{
			"index":  i,
			"status": outcome.status,
			"payee":  outcome.payee,
		}
		switch outcome.status {
		case "created":
			created++
			entry["expense_id"] = outcome.expenseID
			entry["expense"] = outcome.expense
			if outcome.webURL != "" {
				entry["web_url"] = outcome.webURL
			}
		case "possible_duplicate":
			possibleDup++
			entry["message"] = outcome.errMessage
			entry["matches"] = outcome.matches
			if outcome.dupWinMeta != nil {
				entry["mcp_window"] = *outcome.dupWinMeta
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
			"total":              len(in.Expenses),
			"created":            created,
			"possible_duplicate": possibleDup,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:      "created",
		succeeded:         created,
		possibleDuplicate: possibleDup,
		failed:            failed,
		total:             len(in.Expenses),
	})
}

// ---------------------------------------------------------------------------
// 2. update_expenses
// ---------------------------------------------------------------------------

type mcpUpdateExpenseItemInput struct {
	ExpenseID       string                `json:"expense_id"`
	Payee           *string               `json:"payee,omitempty"`
	Description     *string               `json:"description,omitempty"`
	Date            *string               `json:"date,omitempty"`
	Amount          json.RawMessage       `json:"amount,omitempty"`
	Currency        *string               `json:"currency,omitempty"`
	PaidBy          *string               `json:"paid_by,omitempty"`
	UseDefaultSplit bool                  `json:"use_default_split,omitempty"`
	SplitMode       *string               `json:"split_mode,omitempty"`
	Splits          []mcpSplitEntry       `json:"splits,omitempty"`
	Tags            []string              `json:"tags,omitempty"`
	TagsAdd         []string              `json:"tags_add,omitempty"`
	TagsRemove      []string              `json:"tags_remove,omitempty"`
	Metadata        map[string]string     `json:"metadata,omitempty"`
	MetadataSet     map[string]string     `json:"metadata_set,omitempty"`
	MetadataRemove  []string              `json:"metadata_remove,omitempty"`
	Category        *string               `json:"category,omitempty"`
	FXRate          *string               `json:"fx_rate,omitempty"`
	FXRateDate      *string               `json:"fx_rate_date,omitempty"`
	Items           []mcpExpenseItemEntry `json:"items,omitempty"`
	Tax             json.RawMessage       `json:"tax,omitempty"`
	Tip             json.RawMessage       `json:"tip,omitempty"`
}

type mcpUpdateExpensesInput struct {
	GroupID string                      `json:"group_id"`
	Updates []mcpUpdateExpenseItemInput `json:"updates"`
}

type mcpUpdateExpenseOutcome struct {
	status     string // "updated", "outside_mcp_window", "failed"
	expenseID  string
	expense    map[string]any
	outsideWin *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

func (s *server) updateMCPExpenseItem(ctx context.Context, groupID string, in mcpUpdateExpenseItemInput, now time.Time) mcpUpdateExpenseOutcome {
	expenseID := strings.TrimSpace(in.ExpenseID)
	fail := func(code, msg string) mcpUpdateExpenseOutcome {
		return mcpUpdateExpenseOutcome{
			status:     "failed",
			expenseID:  expenseID,
			errCode:    code,
			errMessage: msg,
		}
	}
	outside := func(win mcpWindowMeta) mcpUpdateExpenseOutcome {
		return mcpUpdateExpenseOutcome{
			status:     "outside_mcp_window",
			expenseID:  expenseID,
			outsideWin: &win,
			errCode:    "outside_mcp_window",
			errMessage: mcpOutsideWindowMessage(win),
			webURL:     mcpExpenseURL(s.publicURL, groupID, expenseID),
		}
	}

	if containsControlChar(in.ExpenseID) {
		return fail("validation_error", "expense_id must not contain control characters")
	}
	if expenseID == "" {
		return fail("validation_error", "expense_id is required")
	}

	gctx, existing, outsideWin, err := s.checkMCPExpenseWindow(ctx, groupID, expenseID, now)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}
	if outsideWin != nil {
		return outside(*outsideWin)
	}

	if in.UseDefaultSplit && (in.SplitMode != nil || in.Splits != nil) {
		return fail("validation_error", "use_default_split cannot be combined with split_mode or splits")
	}

	hasTagsReplace := in.Tags != nil
	hasTagsIncremental := in.TagsAdd != nil || in.TagsRemove != nil
	if hasTagsReplace && hasTagsIncremental {
		return fail("validation_error", "tags cannot be combined with tags_add or tags_remove")
	}
	var tagsPatch *tagPatch
	if hasTagsIncremental {
		tagsPatch, err = validateTagPatch(in.TagsAdd, in.TagsRemove)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	hasMetadataReplace := in.Metadata != nil
	hasMetadataIncremental := in.MetadataSet != nil || in.MetadataRemove != nil
	if hasMetadataReplace && hasMetadataIncremental {
		return fail("validation_error", "metadata cannot be combined with metadata_set or metadata_remove")
	}
	var metaPatch *metadataPatch
	if hasMetadataIncremental {
		metaPatch, err = validateMetadataPatch(in.MetadataSet, in.MetadataRemove)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	var patchIn patchExpenseInput
	patchIn.GroupID = gctx.group.ID
	patchIn.ExpenseID = existing.ID
	patchIn.Body.Payee = in.Payee
	patchIn.Body.Description = in.Description
	patchIn.Body.ExpenseDate = in.Date
	patchIn.Body.Category = in.Category
	patchIn.Body.Tags = in.Tags
	if hasMetadataReplace {
		validatedMeta, err := validateMetadata(in.Metadata)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.Metadata = validatedMeta
	}
	patchIn.Body.FXRate = in.FXRate
	patchIn.Body.FXRateDate = in.FXRateDate

	// Determine currency for parsing amount/splits, matching prepareExpensePatchFX.
	amountCurr := gctx.groupCurrency
	if in.Currency != nil {
		c, err := ledger.ValidateSupportedCurrency(*in.Currency)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.Currency = &c
		amountCurr = c
	} else if (in.FXRate != nil && strings.TrimSpace(*in.FXRate) != "") || (in.FXRateDate != nil && strings.TrimSpace(*in.FXRateDate) != "" && !isRawJSONSet(in.Amount)) {
		if existing.OriginalCurrency.Valid && existing.OriginalCurrency.String != gctx.groupCurrency {
			amountCurr = existing.OriginalCurrency.String
		}
	}

	effectiveCurr := amountCurr
	if in.Currency == nil && existing.OriginalCurrency.Valid && strings.TrimSpace(existing.OriginalCurrency.String) != "" {
		effectiveCurr = strings.ToUpper(strings.TrimSpace(existing.OriginalCurrency.String))
	}

	effectiveSplitMode := existing.SplitMode
	if in.UseDefaultSplit {
		var cfgDTO DefaultSplitConfigDTO
		if raw := strings.TrimSpace(gctx.group.DefaultSplitConfigJson); raw != "" {
			if err := json.Unmarshal([]byte(raw), &cfgDTO); err != nil {
				return fail("internal_error", "failed to parse group default split config")
			}
		}
		sm := strings.TrimSpace(gctx.group.DefaultSplitMode)
		if sm == "" {
			sm = string(ledger.SplitEqual)
		}
		cfg := ledger.DefaultSplitConfig{
			Mode:         ledger.SplitMode(sm),
			Participants: cfgDTO.Participants,
			Percents:     cfgDTO.Percents,
			Shares:       cfgDTO.Shares,
		}
		if err := ledger.ValidateDefaultSplitConfig(cfg, gctx.members.IDs); err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.SplitMode = &sm
		effectiveSplitMode = sm
		switch cfg.Mode {
		case ledger.SplitEqual:
			if len(cfg.Participants) == 0 {
				patchIn.Body.Participants = slices.Clone(gctx.members.IDs)
			} else {
				patchIn.Body.Participants = slices.Clone(cfg.Participants)
			}
		case ledger.SplitPercent:
			patchIn.Body.Percents = cfg.Percents
		case ledger.SplitShares:
			patchIn.Body.Shares = cfg.Shares
		}
	} else if in.SplitMode != nil {
		sm := strings.TrimSpace(*in.SplitMode)
		patchIn.Body.SplitMode = &sm
		if sm != "" {
			effectiveSplitMode = sm
		}
	}

	hasTax := isRawJSONSet(in.Tax)
	hasTip := isRawJSONSet(in.Tip)
	hasItems := len(in.Items) > 0
	// Reject foreign-currency itemized/tax/tip/items BEFORE any FX lookup.
	if effectiveCurr != gctx.groupCurrency {
		if effectiveSplitMode == string(ledger.SplitItemized) || hasItems || hasTax || hasTip {
			return fail(
				"validation_error",
				fmt.Sprintf("foreign-currency itemized expenses, items, tax, and tip are not supported; enter them in %s", gctx.groupCurrency),
			)
		}
	}

	if in.PaidBy != nil {
		m, err := resolveMCPGroupMember(gctx.members, *in.PaidBy, gctx.callerID)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.PaidByUserID = &m.ID
	}

	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, amountCurr, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.AmountMinor = &minor
	}

	// Preserve distinction between omitted items (nil) and explicit clear ([]).
	if in.Items != nil {
		if effectiveSplitMode == string(ledger.SplitPersonal) && len(in.Items) > 0 {
			if err := validateMCPPersonalItems(in.Items); err != nil {
				return fail("validation_error", err.Error())
			}
		}
		var existingByID map[string]sqlc.ExpenseItem
		for _, it := range in.Items {
			if strings.TrimSpace(it.ID) != "" && (it.Category == nil || it.AllocationMode == nil) {
				existingByID = make(map[string]sqlc.ExpenseItem)
				if err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
					rows, err := q.ListExpenseItems(ctx, existing.ID)
					if err != nil {
						return err
					}
					for _, row := range rows {
						existingByID[row.ID] = row
					}
					return nil
				}); err != nil {
					return fail("internal_error", "failed to load existing line items")
				}
				break
			}
		}
		items, err := parseMCPItems(in.Items, gctx.members, gctx.groupCurrency, existingByID, gctx.callerID)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.Items = items
	}
	if hasTax {
		minor, _, err := parseMCPAmountRaw(in.Tax, gctx.groupCurrency, true)
		if err != nil {
			return fail("validation_error", "tax: "+err.Error())
		}
		patchIn.Body.TaxMinor = &minor
	}
	if hasTip {
		minor, _, err := parseMCPAmountRaw(in.Tip, gctx.groupCurrency, true)
		if err != nil {
			return fail("validation_error", "tip: "+err.Error())
		}
		patchIn.Body.TipMinor = &minor
	}

	if !in.UseDefaultSplit && (len(in.Splits) > 0 || (in.SplitMode != nil && ledger.SplitMode(strings.TrimSpace(*in.SplitMode)) == ledger.SplitEqual)) {
		parsedSplits, err := parseMCPSplits(effectiveSplitMode, in.Splits, gctx.members, amountCurr, gctx.callerID)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		patchIn.Body.Participants = parsedSplits.participants
		patchIn.Body.ExactMinor = parsedSplits.exactMinor
		patchIn.Body.Percents = parsedSplits.percents
		patchIn.Body.Shares = parsedSplits.shares
	}

	var txOutsideWin *mcpWindowMeta
	out, err := s.updateExpenseWithGuard(ctx, &patchIn, s.mcpWindowGuard(now, &txOutsideWin), metaPatch, tagsPatch)
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return outside(*txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	payload := s.buildMCPExpenseWriteResponse(out.Body, gctx.group.ID, "updated", gctx.members.Names)
	webURL, _ := payload["url"].(string)
	return mcpUpdateExpenseOutcome{
		status:    "updated",
		expenseID: out.Body.ID,
		expense:   payload,
		webURL:    webURL,
	}
}

func (s *server) mcpUpdateExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateExpensesInput) (*mcp.CallToolResult, any, error) {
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
		if containsControlChar(u.ExpenseID) {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].expense_id must not contain control characters", i), nil)
		}
		id := strings.TrimSpace(u.ExpenseID)
		if id == "" {
			return mcpErrorResult("validation_error", fmt.Sprintf("updates[%d].expense_id is required", i), nil)
		}
		if _, dup := seen[id]; dup {
			return mcpErrorResult("validation_error", fmt.Sprintf("duplicate expense_id %q in updates", id), nil)
		}
		seen[id] = struct{}{}
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Updates))
	var updated, outsideWindow, failed int

	for i, item := range in.Updates {
		outcome := s.updateMCPExpenseItem(ctx, gctx.group.ID, item, now)
		entry := map[string]any{
			"index":      i,
			"expense_id": outcome.expenseID,
			"status":     outcome.status,
		}
		switch outcome.status {
		case "updated":
			updated++
			entry["expense"] = outcome.expense
			if outcome.webURL != "" {
				entry["web_url"] = outcome.webURL
			}
		case "outside_mcp_window":
			outsideWindow++
			entry["error"] = "outside_mcp_window"
			entry["message"] = outcome.errMessage
			if outcome.webURL != "" {
				entry["web_url"] = outcome.webURL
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
			"total":              len(in.Updates),
			"updated":            updated,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "updated",
		succeeded:     updated,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(in.Updates),
	})
}

// ---------------------------------------------------------------------------
// 3. delete_expenses (soft delete only, array-based)
// ---------------------------------------------------------------------------

type mcpExpenseIDsInput struct {
	GroupID    string   `json:"group_id"`
	ExpenseIDs []string `json:"expense_ids"`
}

func normalizeMCPBatchExpenseIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("expense_ids must contain at least 1 expense ID")
	}
	if len(raw) > maxMCPBatchSize {
		return nil, fmt.Errorf("expense_ids cannot exceed %d items", maxMCPBatchSize)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if containsControlChar(item) {
			return nil, errors.New("expense_ids must not contain control characters")
		}
		id := strings.TrimSpace(item)
		if id == "" {
			return nil, errors.New("expense_ids must not contain blank IDs")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func (s *server) mcpDeleteExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpExpenseIDsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	expenseIDs, err := normalizeMCPBatchExpenseIDs(in.ExpenseIDs)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(expenseIDs))
	var deleted, outsideWindow, failed int

	for _, expenseID := range expenseIDs {
		var txOutsideWin *mcpWindowMeta
		out, err := s.deleteExpenseWithGuard(ctx, &expensePathInput{
			GroupID:   gctx.group.ID,
			ExpenseID: expenseID,
		}, s.mcpWindowGuard(now, &txOutsideWin))
		if err != nil {
			if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
				outsideWindow++
				entry := map[string]any{
					"expense_id": expenseID,
					"status":     "outside_mcp_window",
					"error":      "outside_mcp_window",
					"message":    mcpOutsideWindowMessage(*txOutsideWin),
					"mcp_window": *txOutsideWin,
				}
				if link := mcpExpenseURL(s.publicURL, gctx.group.ID, expenseID); link != "" {
					entry["web_url"] = link
				}
				results = append(results, entry)
				continue
			}
			failed++
			code, msg := mcpHumaErrorCodeAndMessage(err)
			results = append(results, map[string]any{
				"expense_id": expenseID,
				"status":     "failed",
				"error":      code,
				"message":    msg,
			})
			continue
		}
		deleted++
		payload := s.buildMCPExpenseWriteResponse(out.Body, gctx.group.ID, "deleted", gctx.members.Names)
		entry := map[string]any{
			"expense_id": expenseID,
			"status":     "deleted",
			"expense":    payload,
		}
		if webURL, ok := payload["url"].(string); ok && webURL != "" {
			entry["web_url"] = webURL
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":              len(expenseIDs),
			"deleted":            deleted,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "deleted",
		succeeded:     deleted,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(expenseIDs),
	})
}

// ---------------------------------------------------------------------------
// 4. restore_expenses (idempotent, array-based)
// ---------------------------------------------------------------------------

func (s *server) mcpRestoreExpenses(ctx context.Context, _ *mcp.CallToolRequest, in mcpExpenseIDsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	expenseIDs, err := normalizeMCPBatchExpenseIDs(in.ExpenseIDs)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(expenseIDs))
	var restored, alreadyActive, outsideWindow, failed int

	appendOutsideWindow := func(expenseID string, win mcpWindowMeta) {
		outsideWindow++
		entry := map[string]any{
			"expense_id": expenseID,
			"status":     "outside_mcp_window",
			"error":      "outside_mcp_window",
			"message":    mcpOutsideWindowMessage(win),
			"mcp_window": win,
		}
		if link := mcpExpenseURL(s.publicURL, gctx.group.ID, expenseID); link != "" {
			entry["web_url"] = link
		}
		results = append(results, entry)
	}

	for _, expenseID := range expenseIDs {
		var txOutsideWin *mcpWindowMeta
		out, err := s.restoreExpenseWithGuard(ctx, &expensePathInput{
			GroupID:   gctx.group.ID,
			ExpenseID: expenseID,
		}, s.mcpWindowGuard(now, &txOutsideWin))
		if err != nil {
			if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
				appendOutsideWindow(expenseID, *txOutsideWin)
				continue
			}
			var statusErr huma.StatusError
			if errors.As(err, &statusErr) && statusErr.GetStatus() == 409 {
				origErr := err
				// Treat already-active expense as a clean idempotent success, re-checking visibility atomically.
				var (
					detail             ExpenseDetailDTO
					fallbackOutsideWin *mcpWindowMeta
				)
				loadErr := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
					caller, group, err := s.requireGroupMemberTx(ctx, q, gctx.group.ID)
					if err != nil {
						return err
					}
					exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
						ID:      expenseID,
						GroupID: group.ID,
					})
					if err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							return huma.Error404NotFound("expense not found")
						}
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
						fallbackOutsideWin = &meta
						return errMCPOutsideWindow
					}
					if exp.DeletedAt.Valid {
						return origErr
					}
					d, dErr := s.loadExpenseDetailTx(ctx, q, group.ID, exp.ID, caller.ID)
					if dErr != nil {
						return dErr
					}
					detail = d
					return nil
				})
				if loadErr != nil {
					if errors.Is(loadErr, errMCPOutsideWindow) && fallbackOutsideWin != nil {
						appendOutsideWindow(expenseID, *fallbackOutsideWin)
						continue
					}
					var loadStatusErr huma.StatusError
					if errors.As(loadErr, &loadStatusErr) {
						failed++
						code, msg := mcpHumaErrorCodeAndMessage(loadErr)
						results = append(results, map[string]any{
							"expense_id": expenseID,
							"status":     "failed",
							"error":      code,
							"message":    msg,
						})
						continue
					}
					log.Printf("mcp restore_expenses fallback read failed: %v", loadErr)
					failed++
					results = append(results, map[string]any{
						"expense_id": expenseID,
						"status":     "failed",
						"error":      "internal_error",
						"message":    "expense is already active but failed to load details",
					})
					continue
				}
				alreadyActive++
				payload := s.buildMCPExpenseWriteResponse(detail, detail.GroupID, "already_active", gctx.members.Names)
				entry := map[string]any{
					"expense_id": expenseID,
					"status":     "already_active",
					"expense":    payload,
				}
				if webURL, ok := payload["url"].(string); ok && webURL != "" {
					entry["web_url"] = webURL
				}
				results = append(results, entry)
				continue
			}
			failed++
			code, msg := mcpHumaErrorCodeAndMessage(err)
			results = append(results, map[string]any{
				"expense_id": expenseID,
				"status":     "failed",
				"error":      code,
				"message":    msg,
			})
			continue
		}
		restored++
		payload := s.buildMCPExpenseWriteResponse(out.Body, out.Body.GroupID, "restored", gctx.members.Names)
		entry := map[string]any{
			"expense_id": expenseID,
			"status":     "restored",
			"expense":    payload,
		}
		if webURL, ok := payload["url"].(string); ok && webURL != "" {
			entry["web_url"] = webURL
		}
		results = append(results, entry)
	}

	return mcpBatchJSONResult(map[string]any{
		"group_id": gctx.group.ID,
		"results":  results,
		"summary": map[string]any{
			"total":              len(expenseIDs),
			"restored":           restored,
			"already_active":     alreadyActive,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "restored",
		succeeded:     restored + alreadyActive,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(expenseIDs),
	})
}

// ---------------------------------------------------------------------------
// 5. add_refunds (array-based, 1..25)
// ---------------------------------------------------------------------------

type mcpRefundItemEntry struct {
	ExpenseItemID string `json:"expense_item_id"`
	Quantity      *int   `json:"quantity,omitempty"`
}

type mcpRefundCustomCreditEntry struct {
	Member string          `json:"member"`
	Amount json.RawMessage `json:"amount"`
}

type mcpAddRefundItemInput struct {
	ExpenseID     string                       `json:"expense_id"`
	Mode          string                       `json:"mode"`
	Amount        json.RawMessage              `json:"amount,omitempty"`
	Currency      string                       `json:"currency,omitempty"`
	Date          string                       `json:"date,omitempty"`
	Description   string                       `json:"description,omitempty"`
	ReceivedBy    string                       `json:"received_by,omitempty"`
	Status        string                       `json:"status,omitempty"`
	Note          string                       `json:"note,omitempty"`
	Items         []mcpRefundItemEntry         `json:"items,omitempty"`
	CustomCredits []mcpRefundCustomCreditEntry `json:"custom_credits,omitempty"`
}

type mcpAddRefundsInput struct {
	GroupID string                  `json:"group_id"`
	Refunds []mcpAddRefundItemInput `json:"refunds"`
}

func (s *server) buildMCPRefundWriteResponse(rf RefundDTO, groupID string, members groupMembersData, status string) map[string]any {
	credits := mcpRefundCreditsList(rf.CreditedByUser, rf.Currency, members)
	payload := map[string]any{
		"status":              status,
		"id":                  rf.ID,
		"group_id":            rf.GroupID,
		"expense_id":          rf.ExpenseID,
		"expense_description": rf.ExpenseDescription,
		"description":         rf.Description,
		"refund_date":         rf.RefundDate,
		"amount_minor":        rf.AmountMinor,
		"currency":            rf.Currency,
		"amount_formatted":    formatMCPMoney(rf.AmountMinor, rf.Currency),
		"received_by_user_id": rf.ReceivedByUserID,
		"received_by_name":    rf.ReceivedByName,
		"mode":                rf.Mode,
		"refund_status":       rf.Status,
		"note":                rf.Note,
		"user_net_minor":      rf.UserNetMinor,
		"user_net_formatted":  formatMCPSignedMoney(rf.UserNetMinor, rf.Currency),
		"credits":             credits,
		"refunded_items":      rf.RefundedItems,
		"url":                 mcpExpenseURL(s.publicURL, groupID, rf.ExpenseID),
	}
	if rf.DeletedAt != "" {
		payload["deleted_at"] = rf.DeletedAt
	}
	return payload
}

type mcpAddRefundOutcome struct {
	status     string // "created", "outside_mcp_window", "failed"
	expenseID  string
	refundID   string
	refund     map[string]any
	outsideWin *mcpWindowMeta
	errCode    string
	errMessage string
	webURL     string
}

func (s *server) addMCPRefundItem(ctx context.Context, groupID string, in mcpAddRefundItemInput, now time.Time) mcpAddRefundOutcome {
	expenseID := strings.TrimSpace(in.ExpenseID)
	fail := func(code, msg string) mcpAddRefundOutcome {
		return mcpAddRefundOutcome{
			status:     "failed",
			expenseID:  expenseID,
			errCode:    code,
			errMessage: msg,
		}
	}
	outside := func(win mcpWindowMeta) mcpAddRefundOutcome {
		return mcpAddRefundOutcome{
			status:     "outside_mcp_window",
			expenseID:  expenseID,
			outsideWin: &win,
			errCode:    "outside_mcp_window",
			errMessage: mcpOutsideWindowMessage(win),
			webURL:     mcpExpenseURL(s.publicURL, groupID, expenseID),
		}
	}

	if containsControlChar(in.ExpenseID) {
		return fail("validation_error", "expense_id must not contain control characters")
	}
	if expenseID == "" {
		return fail("validation_error", "expense_id is required")
	}

	gctx, parent, outsideWin, err := s.checkMCPExpenseWindow(ctx, groupID, expenseID, now)
	if err != nil {
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}
	if outsideWin != nil {
		return outside(*outsideWin)
	}

	desc, err := validateMCPTextField("description", in.Description, maxMCPRefundDescRunes, false)
	if err != nil {
		return fail("validation_error", err.Error())
	}
	note, err := validateMCPTextField("note", in.Note, maxMCPNoteRunes, true)
	if err != nil {
		return fail("validation_error", err.Error())
	}

	curr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		curr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	refundDate := strings.TrimSpace(in.Date)
	if refundDate == "" {
		refundDate = now.Format("2006-01-02")
	} else {
		refundDate, err = validateISODate(refundDate)
		if err != nil {
			return fail("validation_error", err.Error())
		}
	}

	var amountMinorPtr *int64
	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, curr, false)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		amountMinorPtr = &minor
	}

	var receivedByID string
	if strings.TrimSpace(in.ReceivedBy) != "" {
		m, err := resolveMCPGroupMember(gctx.members, in.ReceivedBy, gctx.callerID)
		if err != nil {
			return fail("validation_error", err.Error())
		}
		receivedByID = m.ID
	}

	var items []RefundItemInputDTO
	if len(in.Items) > 0 {
		if len(in.Items) > maxExpenseItems {
			return fail("validation_error", fmt.Sprintf("at most %d items are allowed per refund", maxExpenseItems))
		}
		items = make([]RefundItemInputDTO, 0, len(in.Items))
		for i, it := range in.Items {
			if containsControlChar(it.ExpenseItemID) {
				return fail("validation_error", fmt.Sprintf("items[%d].expense_item_id must not contain control characters", i))
			}
			id := strings.TrimSpace(it.ExpenseItemID)
			if id == "" {
				return fail("validation_error", fmt.Sprintf("items[%d].expense_item_id is required", i))
			}
			qty := 1
			if it.Quantity != nil {
				if *it.Quantity < 1 || *it.Quantity > maxExpenseItemQty {
					return fail("validation_error", fmt.Sprintf("items[%d].quantity must be between 1 and %d", i, maxExpenseItemQty))
				}
				qty = *it.Quantity
			}
			items = append(items, RefundItemInputDTO{
				ExpenseItemID: id,
				Quantity:      qty,
			})
		}
	}

	var customCredits map[string]int64
	if len(in.CustomCredits) > 0 {
		if len(in.CustomCredits) > maxMCPSplitEntries {
			return fail("validation_error", fmt.Sprintf("at most %d custom_credits entries are allowed", maxMCPSplitEntries))
		}
		customCredits = make(map[string]int64, len(in.CustomCredits))
		for i, cc := range in.CustomCredits {
			m, err := resolveMCPGroupMember(gctx.members, cc.Member, gctx.callerID)
			if err != nil {
				return fail("validation_error", fmt.Sprintf("custom_credits[%d].member: %s", i, err.Error()))
			}
			if _, dup := customCredits[m.ID]; dup {
				return fail("validation_error", fmt.Sprintf("duplicate member %q in custom_credits", m.Name))
			}
			minor, _, err := parseMCPAmountRaw(cc.Amount, curr, true)
			if err != nil {
				return fail("validation_error", fmt.Sprintf("custom_credits[%d].amount: %s", i, err.Error()))
			}
			customCredits[m.ID] = minor
		}
	}

	var createIn createRefundInput
	createIn.GroupID = gctx.group.ID
	createIn.ExpenseID = parent.ID
	createIn.Body.Description = desc
	createIn.Body.RefundDate = refundDate
	createIn.Body.Mode = strings.TrimSpace(in.Mode)
	createIn.Body.Status = strings.TrimSpace(in.Status)
	createIn.Body.ReceivedByUserID = receivedByID
	createIn.Body.AmountMinor = amountMinorPtr
	createIn.Body.Currency = &curr
	createIn.Body.Items = items
	createIn.Body.CustomCredits = customCredits
	createIn.Body.Note = note

	var txOutsideWin *mcpWindowMeta
	out, err := s.createRefundWithGuard(ctx, &createIn, s.mcpWindowGuard(now, &txOutsideWin))
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) && txOutsideWin != nil {
			return outside(*txOutsideWin)
		}
		code, msg := mcpHumaErrorCodeAndMessage(err)
		return fail(code, msg)
	}

	payload := s.buildMCPRefundWriteResponse(out.Body, gctx.group.ID, gctx.members, "created")
	webURL, _ := payload["url"].(string)
	return mcpAddRefundOutcome{
		status:    "created",
		expenseID: out.Body.ExpenseID,
		refundID:  out.Body.ID,
		refund:    payload,
		webURL:    webURL,
	}
}

func (s *server) mcpAddRefunds(ctx context.Context, _ *mcp.CallToolRequest, in mcpAddRefundsInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	if len(in.Refunds) == 0 {
		return mcpErrorResult("validation_error", "refunds must contain at least 1 item", nil)
	}
	if len(in.Refunds) > maxMCPBatchSize {
		return mcpErrorResult("validation_error", fmt.Sprintf("refunds cannot exceed %d items", maxMCPBatchSize), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	now := time.Now().UTC()
	results := make([]map[string]any, 0, len(in.Refunds))
	var created, outsideWindow, failed int

	for i, item := range in.Refunds {
		outcome := s.addMCPRefundItem(ctx, gctx.group.ID, item, now)
		entry := map[string]any{
			"index":      i,
			"status":     outcome.status,
			"expense_id": outcome.expenseID,
		}
		switch outcome.status {
		case "created":
			created++
			entry["refund_id"] = outcome.refundID
			entry["refund"] = outcome.refund
			if outcome.webURL != "" {
				entry["url"] = outcome.webURL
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
			"total":              len(in.Refunds),
			"created":            created,
			"outside_mcp_window": outsideWindow,
			"failed":             failed,
		},
		"url": mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}, mcpBatchCounts{
		successLabel:  "created",
		succeeded:     created,
		outsideWindow: outsideWindow,
		failed:        failed,
		total:         len(in.Refunds),
	})
}

// ---------------------------------------------------------------------------
// 6. record_settlement
// ---------------------------------------------------------------------------

type mcpRecordSettlementInput struct {
	GroupID    string          `json:"group_id"`
	FromMember string          `json:"from_member"`
	ToMember   string          `json:"to_member"`
	Amount     json.RawMessage `json:"amount"`
	Currency   string          `json:"currency,omitempty"`
	Method     string          `json:"method,omitempty"`
	Date       string          `json:"date,omitempty"`
	Note       string          `json:"note,omitempty"`
	FXRate     string          `json:"fx_rate,omitempty"`
	FXRateDate string          `json:"fx_rate_date,omitempty"`
}

func (s *server) mcpRecordSettlement(ctx context.Context, _ *mcp.CallToolRequest, in mcpRecordSettlementInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	note, err := validateMCPTextField("note", in.Note, maxMCPNoteRunes, true)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	fromMember, err := resolveMCPGroupMember(gctx.members, in.FromMember, gctx.callerID)
	if err != nil {
		return mcpErrorResult("validation_error", "from_member: "+err.Error(), nil)
	}
	toMember, err := resolveMCPGroupMember(gctx.members, in.ToMember, gctx.callerID)
	if err != nil {
		return mcpErrorResult("validation_error", "to_member: "+err.Error(), nil)
	}

	inputCurr := gctx.groupCurrency
	if strings.TrimSpace(in.Currency) != "" {
		inputCurr, err = ledger.ValidateSupportedCurrency(in.Currency)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
	}

	amountMinor, _, err := parseMCPAmountRaw(in.Amount, inputCurr, false)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	settledDate := strings.TrimSpace(in.Date)
	if settledDate == "" {
		settledDate = time.Now().UTC().Format("2006-01-02")
	} else {
		settledDate, err = validateISODate(settledDate)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
	}

	method := strings.ToLower(strings.TrimSpace(in.Method))
	if method == "" {
		if gctx.groupCurrency == ledger.DefaultCurrency && inputCurr == ledger.DefaultCurrency {
			method = "venmo"
		} else {
			method = "bank"
		}
	}
	switch method {
	case "venmo", "zelle", "cash", "bank":
	default:
		return mcpErrorResult("validation_error", fmt.Sprintf("invalid method %q: must be one of venmo, zelle, cash, bank", method), nil)
	}

	var fxRatePtr, fxRateDatePtr *string
	if r := strings.TrimSpace(in.FXRate); r != "" {
		fxRatePtr = &r
	}
	if d := strings.TrimSpace(in.FXRateDate); d != "" {
		fxRateDatePtr = &d
	}

	var stIn createSettlementInput
	stIn.GroupID = gctx.group.ID
	stIn.Body.FromUserID = fromMember.ID
	stIn.Body.ToUserID = toMember.ID
	stIn.Body.AmountMinor = amountMinor
	stIn.Body.Currency = &inputCurr
	stIn.Body.FXRate = fxRatePtr
	stIn.Body.FXRateDate = fxRateDatePtr
	stIn.Body.Method = method
	stIn.Body.Note = note
	stIn.Body.SettledDate = settledDate

	out, err := s.handleCreateSettlement(ctx, &stIn)
	if err != nil {
		return mcpFromHumaError(err)
	}

	st := out.Body.Settlement
	balances := make([]map[string]any, 0, len(out.Body.Balances))
	for _, b := range out.Body.Balances {
		balances = append(balances, map[string]any{
			"user_id":           b.UserID,
			"name":              b.Name,
			"balance_minor":     b.BalanceMinor,
			"currency":          gctx.groupCurrency,
			"balance_formatted": formatMCPSignedMoney(b.BalanceMinor, gctx.groupCurrency),
		})
	}
	transfers := make([]map[string]any, 0, len(out.Body.SimplifiedTransfers))
	for _, tr := range out.Body.SimplifiedTransfers {
		transfers = append(transfers, map[string]any{
			"from_user_id":     tr.FromUserID,
			"from_name":        tr.FromName,
			"to_user_id":       tr.ToUserID,
			"to_name":          tr.ToName,
			"amount_minor":     tr.AmountMinor,
			"currency":         gctx.groupCurrency,
			"amount_formatted": formatMCPMoney(tr.AmountMinor, gctx.groupCurrency),
		})
	}
	checkpoints := make([]map[string]any, 0, len(out.Body.NewCheckpoints))
	for _, cp := range out.Body.NewCheckpoints {
		checkpoints = append(checkpoints, map[string]any{
			"id":           cp.ID,
			"user_id":      cp.UserID,
			"user_name":    gctx.members.Names[cp.UserID],
			"seq":          cp.Seq,
			"label":        cp.Label,
			"settled_date": cp.SettledDate,
		})
	}

	payload := map[string]any{
		"status":               "recorded",
		"id":                   st.ID,
		"group_id":             st.GroupID,
		"from_user_id":         st.FromUserID,
		"from_name":            st.FromName,
		"to_user_id":           st.ToUserID,
		"to_name":              st.ToName,
		"amount_minor":         st.AmountMinor,
		"currency":             st.Currency,
		"amount_formatted":     formatMCPMoney(st.AmountMinor, st.Currency),
		"method":               st.Method,
		"note":                 st.Note,
		"settled_date":         st.SettledDate,
		"new_checkpoints":      checkpoints,
		"balances":             balances,
		"simplified_transfers": transfers,
		"url":                  mcpGroupLedgerURL(s.publicURL, gctx.group.ID),
	}
	if st.OriginalAmountMinor != nil && st.OriginalCurrency != "" {
		payload["original_amount_minor"] = *st.OriginalAmountMinor
		payload["original_currency"] = st.OriginalCurrency
		payload["original_amount_formatted"] = formatMCPMoney(*st.OriginalAmountMinor, st.OriginalCurrency)
		payload["fx_rate"] = st.FXRate
		payload["fx_rate_date"] = st.FXRateDate
		payload["fx_source"] = st.FXSource
	}
	return mcpJSONResult(payload)
}

// ---------------------------------------------------------------------------
// 7. confirm_recurring_bill
// ---------------------------------------------------------------------------

type mcpConfirmRecurringBillInput struct {
	GroupID         string          `json:"group_id"`
	RuleID          string          `json:"rule_id"`
	ExpectedRunDate string          `json:"expected_run_date"`
	Amount          json.RawMessage `json:"amount,omitempty"`
	Date            string          `json:"date,omitempty"`
	PaidBy          string          `json:"paid_by,omitempty"`
	Note            string          `json:"note,omitempty"`
}

func (s *server) mcpConfirmRecurringBill(ctx context.Context, _ *mcp.CallToolRequest, in mcpConfirmRecurringBillInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	ruleID := strings.TrimSpace(in.RuleID)
	if groupID == "" || ruleID == "" {
		return mcpErrorResult("validation_error", "group_id and rule_id are required", nil)
	}
	expectedRunDate, err := validateISODate(in.ExpectedRunDate)
	if err != nil {
		return mcpErrorResult("validation_error", "expected_run_date is required (YYYY-MM-DD): "+err.Error(), nil)
	}

	gctx, err := s.loadMCPGroupContext(ctx, groupID)
	if err != nil {
		return mcpFromHumaError(err)
	}

	note, err := validateMCPTextField("note", in.Note, maxMCPNoteRunes, true)
	if err != nil {
		return mcpErrorResult("validation_error", err.Error(), nil)
	}

	var confirmIn confirmRecurringInput
	confirmIn.GroupID = gctx.group.ID
	confirmIn.RuleID = ruleID
	confirmIn.Body.ExpectedRunDate = expectedRunDate
	confirmIn.Body.Note = note

	if isRawJSONSet(in.Amount) {
		minor, _, err := parseMCPAmountRaw(in.Amount, gctx.groupCurrency, false)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		confirmIn.Body.AmountMinor = &minor
	}
	if strings.TrimSpace(in.Date) != "" {
		d, err := validateISODate(in.Date)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		confirmIn.Body.ExpenseDate = &d
	}
	if strings.TrimSpace(in.PaidBy) != "" {
		m, err := resolveMCPGroupMember(gctx.members, in.PaidBy, gctx.callerID)
		if err != nil {
			return mcpErrorResult("validation_error", "paid_by: "+err.Error(), nil)
		}
		confirmIn.Body.PaidByUserID = &m.ID
	}

	out, err := s.handleConfirmRecurring(ctx, &confirmIn)
	if err != nil {
		return mcpFromHumaError(err)
	}

	rule := out.Body.Rule
	return mcpJSONResult(map[string]any{
		"status":  "confirmed",
		"expense": s.buildMCPExpenseWriteResponse(out.Body.Expense, gctx.group.ID, "created", gctx.members.Names),
		"rule": map[string]any{
			"id":               rule.ID,
			"payee":            rule.Payee,
			"amount_minor":     rule.AmountMinor,
			"currency":         rule.Currency,
			"amount_formatted": formatMCPMoney(rule.AmountMinor, rule.Currency),
			"frequency":        rule.Frequency,
			"next_run_date":    rule.NextRunDate,
			"is_due":           rule.IsDue,
			"url":              mcpRecurringRuleURL(s.publicURL, gctx.group.ID, rule.ID),
		},
		"url": mcpExpenseURL(s.publicURL, gctx.group.ID, out.Body.Expense.ID),
	})
}

// ---------------------------------------------------------------------------
// 8. update_group_categories
// ---------------------------------------------------------------------------

type mcpUpdateGroupCategoriesInput struct {
	GroupID       string             `json:"group_id"`
	Categories    *[]string          `json:"categories,omitempty"`
	CategoryIcons *map[string]string `json:"category_icons,omitempty"`
	Add           *[]string          `json:"add,omitempty"`
	Remove        *[]string          `json:"remove,omitempty"`
}

func computeIncrementalCategories(current, add, remove []string) ([]string, error) {
	removeSet := make(map[string]struct{}, len(remove))
	for _, raw := range remove {
		if containsControlChar(raw) {
			return nil, errors.New("category name must not contain control characters")
		}
		cleaned := strings.Join(strings.Fields(raw), " ")
		if cleaned == "" {
			return nil, errors.New("category name must not be empty")
		}
		lower := strings.ToLower(cleaned)
		if lower == strings.ToLower(ledger.DefaultFallbackCategory) {
			continue
		}
		removeSet[lower] = struct{}{}
	}
	next := make([]string, 0, len(current)+len(add))
	for _, c := range current {
		if _, drop := removeSet[strings.ToLower(c)]; drop {
			continue
		}
		next = append(next, c)
	}
	for _, raw := range add {
		if containsControlChar(raw) {
			return nil, errors.New("category name must not contain control characters")
		}
		next = append(next, raw)
	}
	return ledger.NormalizeGroupCategories(next)
}

func (s *server) mcpUpdateGroupCategories(ctx context.Context, _ *mcp.CallToolRequest, in mcpUpdateGroupCategoriesInput) (*mcp.CallToolResult, any, error) {
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" {
		return mcpErrorResult("validation_error", "group_id is required", nil)
	}
	hasCategories := in.Categories != nil
	hasIncremental := in.Add != nil || in.Remove != nil
	hasIcons := in.CategoryIcons != nil
	if hasCategories && hasIncremental {
		return mcpErrorResult("validation_error", "provide either categories (full replacement list) or add/remove, not both", nil)
	}
	if !hasCategories && !hasIncremental && !hasIcons {
		return mcpErrorResult("validation_error", "provide categories, add/remove, or category_icons", nil)
	}

	var validatedIconInput map[string]string
	if hasIcons {
		normIcons, err := ledger.NormalizeCategoryIconMap(*in.CategoryIcons)
		if err != nil {
			return mcpErrorResult("validation_error", err.Error(), nil)
		}
		if !hasCategories && !hasIncremental && len(normIcons) == 0 {
			return mcpErrorResult("validation_error", "provide at least one entry in category_icons", nil)
		}
		validatedIconInput = normIcons
	}

	var (
		validatedFull      []string
		validatedFullIcons map[string]string
	)
	if hasCategories {
		if len(*in.Categories) == 0 {
			return mcpErrorResult("validation_error", "categories must not be empty; provide at least one category or use add/remove", nil)
		}
		if len(*in.Categories) > ledger.MaxGroupCategories {
			return mcpErrorResult("validation_error", fmt.Sprintf("at most %d categories are allowed per group", ledger.MaxGroupCategories), nil)
		}
		if hasIcons {
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(*in.Categories, validatedIconInput)
			if err != nil {
				return mcpErrorResult("validation_error", err.Error(), nil)
			}
			validatedFull = normCats
			validatedFullIcons = normIcons
		} else {
			normCats, err := ledger.NormalizeGroupCategories(*in.Categories)
			if err != nil {
				return mcpErrorResult("validation_error", err.Error(), nil)
			}
			validatedFull = normCats
		}
	}

	var addList, removeList []string
	if hasIncremental {
		if in.Add != nil {
			if len(*in.Add) > ledger.MaxGroupCategories {
				return mcpErrorResult("validation_error", fmt.Sprintf("at most %d categories may be added per call", ledger.MaxGroupCategories), nil)
			}
			addList = *in.Add
		}
		if in.Remove != nil {
			if len(*in.Remove) > ledger.MaxGroupCategories {
				return mcpErrorResult("validation_error", fmt.Sprintf("at most %d categories may be removed per call", ledger.MaxGroupCategories), nil)
			}
			removeList = *in.Remove
		}
		if len(addList) == 0 && len(removeList) == 0 && !hasIcons {
			return mcpErrorResult("validation_error", "provide at least one category in add or remove", nil)
		}
	}

	var (
		prevCats  []string
		prevIcons map[string]string
		newCats   []string
		newIcons  map[string]string
		changed   bool
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
		if err != nil {
			return err
		}
		prevCats = parseGroupCategoriesJSON(group.CategoriesJson)
		prevIcons = parseGroupCategoryIconsJSON(group.CategoryIconsJson, prevCats)

		switch {
		case hasCategories && hasIcons:
			newCats = validatedFull
			newIcons = validatedFullIcons
		case hasCategories:
			retainedIcons := make(map[string]string, len(validatedFull))
			for _, c := range validatedFull {
				if v, ok := prevIcons[c]; ok {
					retainedIcons[c] = v
				}
			}
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(validatedFull, retainedIcons)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newCats = normCats
			newIcons = normIcons
		case hasIncremental:
			computed, err := computeIncrementalCategories(prevCats, addList, removeList)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			merged := make(map[string]string, len(computed))
			for _, c := range computed {
				if v, ok := prevIcons[c]; ok {
					merged[c] = v
				}
			}
			for k, v := range validatedIconInput {
				resolved, err := ledger.ResolveCategory(k, computed)
				if err != nil {
					return huma.Error422UnprocessableEntity(err.Error())
				}
				merged[resolved] = v
			}
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(computed, merged)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newCats = normCats
			newIcons = normIcons
		default:
			merged := ledger.CloneCategoryIcons(prevIcons)
			for k, v := range validatedIconInput {
				resolved, err := ledger.ResolveCategory(k, prevCats)
				if err != nil {
					return huma.Error422UnprocessableEntity(err.Error())
				}
				merged[resolved] = v
			}
			normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(prevCats, merged)
			if err != nil {
				return huma.Error422UnprocessableEntity(err.Error())
			}
			newCats = normCats
			newIcons = normIcons
		}

		oldSimplify := group.SimplifyDebts == 1
		oldCurrency := strings.TrimSpace(group.Currency)
		if oldCurrency == "" {
			oldCurrency = ledger.DefaultCurrency
		}

		updated, didChange, body, err := s.applyGroupDetailsUpdateTx(
			ctx, conn, q, caller, group,
			group.Name, group.Icon, oldSimplify, oldCurrency, newCats, newIcons,
		)
		if err != nil {
			return err
		}
		changed = didChange
		actorID = caller.ID
		groupName = updated.Name
		pushBody = body
		newCats = parseGroupCategoriesJSON(updated.CategoriesJson)
		newIcons = parseGroupCategoryIconsJSON(updated.CategoryIconsJson, newCats)
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return mcpFromHumaError(err)
		}
		log.Printf("mcp update_group_categories failed: %v", err)
		return nil, nil, mcpTerminalJSONRPCError("internal_error", "failed to update group categories")
	}

	if changed {
		s.notifyGroupChanged(groupID)
	}
	if pushBody != "" {
		s.notifyGroup(ctx, groupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupSettingsURL(groupID),
			Tag:   "group-" + groupID,
		})
	}

	return mcpJSONResult(map[string]any{
		"group_id":                groupID,
		"categories":              newCats,
		"category_icons":          newIcons,
		"previous_categories":     prevCats,
		"previous_category_icons": prevIcons,
		"changed":                 changed,
		"url":                     mcpGroupSettingsURL(s.publicURL, groupID),
	})
}
