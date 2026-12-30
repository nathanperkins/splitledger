package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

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
