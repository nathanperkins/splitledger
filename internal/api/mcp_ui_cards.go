package api

import (
	"context"
	_ "embed"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpUIAppMIMEType = "text/html;profile=mcp-app"

	mcpUIBalanceSummaryURI      = "ui://splitledger/balance-summary.html"
	mcpUIExpenseConfirmationURI = "ui://splitledger/expense-confirmation.html"
	mcpUIMonthlySpendingURI     = "ui://splitledger/monthly-spending.html"
	mcpUISearchExpensesURI      = "ui://splitledger/search-expenses.html"
	mcpUIRecurringBillsURI      = "ui://splitledger/recurring-bills.html"
	mcpUIDuplicateCheckURI      = "ui://splitledger/duplicate-check.html"
)

//go:embed mcp_ui/balance-summary.html
var mcpUIBalanceSummaryHTML string

//go:embed mcp_ui/expense-confirmation.html
var mcpUIExpenseConfirmationHTML string

//go:embed mcp_ui/monthly-spending.html
var mcpUIMonthlySpendingHTML string

//go:embed mcp_ui/search-expenses.html
var mcpUISearchExpensesHTML string

//go:embed mcp_ui/recurring-bills.html
var mcpUIRecurringBillsHTML string

//go:embed mcp_ui/duplicate-check.html
var mcpUIDuplicateCheckHTML string

type mcpUICardSpec struct {
	URI         string
	Name        string
	Title       string
	Description string
	HTML        string
}

func mcpUICardSpecs() []mcpUICardSpec {
	return []mcpUICardSpec{
		{
			URI:         mcpUIBalanceSummaryURI,
			Name:        "balance-summary",
			Title:       "SplitLedger Balance Summary",
			Description: "Self-contained interactive balance summary card for get_group_summary results.",
			HTML:        mcpUIBalanceSummaryHTML,
		},
		{
			URI:         mcpUIExpenseConfirmationURI,
			Name:        "expense-confirmation",
			Title:       "SplitLedger Expense Confirmation",
			Description: "Self-contained confirmation and duplicate-warning card for add_expenses, update_expenses, and add_refunds results.",
			HTML:        mcpUIExpenseConfirmationHTML,
		},
		{
			URI:         mcpUIMonthlySpendingURI,
			Name:        "monthly-spending",
			Title:       "SplitLedger Monthly Spending",
			Description: "Self-contained monthly spending category and tag chart card for get_monthly_spending results.",
			HTML:        mcpUIMonthlySpendingHTML,
		},
		{
			URI:         mcpUISearchExpensesURI,
			Name:        "search-expenses",
			Title:       "SplitLedger Expense Search",
			Description: "Self-contained audit and ledger card for search_expenses results with server-computed summary rollups.",
			HTML:        mcpUISearchExpensesHTML,
		},
		{
			URI:         mcpUIRecurringBillsURI,
			Name:        "recurring-bills",
			Title:       "SplitLedger Recurring Bills",
			Description: "Self-contained due, upcoming, and stopped schedule card for list_recurring_bills results.",
			HTML:        mcpUIRecurringBillsHTML,
		},
		{
			URI:         mcpUIDuplicateCheckURI,
			Name:        "duplicate-check",
			Title:       "SplitLedger Duplicate Check",
			Description: "Self-contained statement reconciliation and duplicate comparison card for check_duplicate_expenses results.",
			HTML:        mcpUIDuplicateCheckHTML,
		},
	}
}

func mcpUIToolMeta(resourceURI string) mcp.Meta {
	return mcp.Meta{
		"ui": map[string]any{
			"resourceUri": resourceURI,
		},
	}
}

// registerMCPUICards registers all static MCP Apps UI templates on srv.
// These resources contain zero user data and are registered for every
// authenticated caller holding the ledger:read scope.
func (s *server) registerMCPUICards(srv *mcp.Server) {
	for _, card := range mcpUICardSpecs() {
		c := card
		srv.AddResource(&mcp.Resource{
			URI:         c.URI,
			Name:        c.Name,
			Title:       c.Title,
			Description: c.Description,
			MIMEType:    mcpUIAppMIMEType,
			Size:        int64(len(c.HTML)),
		}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{
				Contents: []*mcp.ResourceContents{
					{
						URI:      c.URI,
						MIMEType: mcpUIAppMIMEType,
						Text:     c.HTML,
					},
				},
			}, nil
		})
	}
}
