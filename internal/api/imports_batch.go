package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const maxImportBatchPreviewItems = 50

type importBatchItemDTO struct {
	EntityType  string `json:"entity_type"`
	ID          string `json:"id"`
	ExpenseID   string `json:"expense_id,omitempty"`
	Action      string `json:"action,omitempty"`
	Title       string `json:"title"`
	Date        string `json:"date"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

type importBatchAuditState struct {
	DraftID          string               `json:"draft_id"`
	Source           string               `json:"source"`
	FilenameHint     string               `json:"filename_hint,omitempty"`
	ExpenseCount     int                  `json:"expense_count"`
	ReplacedCount    int                  `json:"replaced_count"`
	RefundCount      int                  `json:"refund_count"`
	SettlementCount  int                  `json:"settlement_count"`
	TotalItems       int                  `json:"total_items"`
	TotalAmountMinor int64                `json:"total_amount_minor"`
	Currency         string               `json:"currency"`
	DateMin          string               `json:"date_min,omitempty"`
	DateMax          string               `json:"date_max,omitempty"`
	Items            []importBatchItemDTO `json:"items"`
	ItemsTruncated   bool                 `json:"items_truncated,omitempty"`
}

func buildImportBatchAuditState(
	draft sqlc.ImportDraft,
	groupCurrency string,
	committedExpenses []ExpenseDetailDTO,
	replacedExpenses []ExpenseDetailDTO,
	committedRefunds []RefundDTO,
	committedSettlements []SettlementDTO,
) importBatchAuditState {
	total := len(committedExpenses) + len(replacedExpenses) + len(committedRefunds) + len(committedSettlements)
	allItems := make([]importBatchItemDTO, 0, total)
	var dateMin, dateMax string
	trackDate := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		if dateMin == "" || d < dateMin {
			dateMin = d
		}
		if dateMax == "" || d > dateMax {
			dateMax = d
		}
	}

	var expenseTotal, refundTotal, settlementTotal int64
	for _, exp := range committedExpenses {
		trackDate(exp.ExpenseDate)
		expenseTotal += exp.AmountMinor
		curr := strings.TrimSpace(exp.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "expense",
			ID:          exp.ID,
			Title:       expenseDisplayTitle(exp.Payee, exp.Description),
			Date:        exp.ExpenseDate,
			AmountMinor: exp.AmountMinor,
			Currency:    curr,
		})
	}
	for _, exp := range replacedExpenses {
		trackDate(exp.ExpenseDate)
		expenseTotal += exp.AmountMinor
		curr := strings.TrimSpace(exp.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "expense",
			ID:          exp.ID,
			Action:      "replaced",
			Title:       expenseDisplayTitle(exp.Payee, exp.Description),
			Date:        exp.ExpenseDate,
			AmountMinor: exp.AmountMinor,
			Currency:    curr,
		})
	}
	for _, ref := range committedRefunds {
		trackDate(ref.RefundDate)
		refundTotal += ref.AmountMinor
		curr := strings.TrimSpace(ref.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		title := strings.TrimSpace(ref.Description)
		if title == "" {
			if ref.ExpenseDescription != "" {
				title = "Refund: " + ref.ExpenseDescription
			} else {
				title = "Refund"
			}
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "refund",
			ID:          ref.ID,
			ExpenseID:   ref.ExpenseID,
			Title:       title,
			Date:        ref.RefundDate,
			AmountMinor: ref.AmountMinor,
			Currency:    curr,
		})
	}
	for _, st := range committedSettlements {
		trackDate(st.SettledDate)
		settlementTotal += st.AmountMinor
		curr := strings.TrimSpace(st.Currency)
		if curr == "" {
			curr = groupCurrency
		}
		allItems = append(allItems, importBatchItemDTO{
			EntityType:  "settlement",
			ID:          st.ID,
			Title:       fmt.Sprintf("%s paid %s (%s)", st.FromName, st.ToName, st.Method),
			Date:        st.SettledDate,
			AmountMinor: st.AmountMinor,
			Currency:    curr,
		})
	}

	// Sort newest-first so the bounded preview surfaces the most recent imported items.
	slices.SortFunc(allItems, func(a, b importBatchItemDTO) int {
		if a.Date != b.Date {
			return strings.Compare(b.Date, a.Date)
		}
		if a.Title != b.Title {
			return strings.Compare(a.Title, b.Title)
		}
		return strings.Compare(a.ID, b.ID)
	})

	truncated := len(allItems) > maxImportBatchPreviewItems
	preview := allItems
	if truncated {
		preview = allItems[:maxImportBatchPreviewItems]
	}

	totalAmount := expenseTotal
	if len(committedExpenses)+len(replacedExpenses) == 0 {
		if len(committedRefunds) > 0 {
			totalAmount = refundTotal
		} else {
			totalAmount = settlementTotal
		}
	}

	return importBatchAuditState{
		DraftID:          draft.ID,
		Source:           draft.Source,
		FilenameHint:     draft.FilenameHint,
		ExpenseCount:     len(committedExpenses),
		ReplacedCount:    len(replacedExpenses),
		RefundCount:      len(committedRefunds),
		SettlementCount:  len(committedSettlements),
		TotalItems:       total,
		TotalAmountMinor: totalAmount,
		Currency:         groupCurrency,
		DateMin:          dateMin,
		DateMax:          dateMax,
		Items:            preview,
		ItemsTruncated:   truncated,
	}
}

func formatImportBatchSummary(actorName string, st importBatchAuditState) string {
	actor := strings.TrimSpace(actorName)
	if actor == "" {
		actor = "Member"
	}
	sourceLabel := formatImportSourceLabel(st.Source)
	dateRange := formatImportDateRange(st.DateMin, st.DateMax)
	suffix := " from " + sourceLabel
	if dateRange != "" {
		suffix += " (" + dateRange + ")"
	}

	if st.ReplacedCount > 0 && st.ExpenseCount == 0 && st.RefundCount == 0 && st.SettlementCount == 0 {
		noun := "expenses"
		if st.ReplacedCount == 1 {
			noun = "expense"
		}
		return fmt.Sprintf("%s updated %s %s%s", actor, formatIntWithCommas(st.ReplacedCount), noun, suffix)
	}

	var parts []string
	if st.ExpenseCount > 0 {
		noun := "expenses"
		if st.ExpenseCount == 1 {
			noun = "expense"
		}
		if st.ReplacedCount > 0 {
			noun = "new " + noun
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.ExpenseCount), noun))
	}
	if st.ReplacedCount > 0 {
		noun := "updated expenses"
		if st.ReplacedCount == 1 {
			noun = "updated expense"
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.ReplacedCount), noun))
	}
	if st.SettlementCount > 0 {
		noun := "settlements"
		if st.SettlementCount == 1 {
			noun = "settlement"
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.SettlementCount), noun))
	}
	if st.RefundCount > 0 {
		noun := "refunds"
		if st.RefundCount == 1 {
			noun = "refund"
		}
		parts = append(parts, fmt.Sprintf("%s %s", formatIntWithCommas(st.RefundCount), noun))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%s imported items%s", actor, suffix)
	}
	return fmt.Sprintf("%s imported %s%s", actor, joinHumanParts(parts), suffix)
}

func formatImportSourceLabel(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "splitwise":
		return "Splitwise JSON"
	case "usaa":
		return "USAA"
	case "citi":
		return "Citi"
	case "usbank":
		return "U.S. Bank"
	case "bilt":
		return "Bilt"
	case "pdf":
		return "PDF statement"
	case "generic", "":
		return "statement"
	default:
		return source
	}
}

func formatImportDateRange(dateMin, dateMax string) string {
	tMin, errMin := time.Parse("2006-01-02", strings.TrimSpace(dateMin))
	tMax, errMax := time.Parse("2006-01-02", strings.TrimSpace(dateMax))
	if errMin != nil && errMax != nil {
		return ""
	}
	if errMin != nil {
		return tMax.Format("Jan 2006")
	}
	if errMax != nil {
		return tMin.Format("Jan 2006")
	}
	minLabel := tMin.Format("Jan 2006")
	maxLabel := tMax.Format("Jan 2006")
	if minLabel == maxLabel {
		return minLabel
	}
	return minLabel + " – " + maxLabel
}

func formatIntWithCommas(n int) string {
	neg := n < 0
	s := strconv.Itoa(n)
	if neg {
		s = s[1:]
	}
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + (len(s)-1)/3 + 1)
	if neg {
		b.WriteByte('-')
	}
	lead := len(s) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(s[:lead])
	for i := lead; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func joinHumanParts(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
	}
}

const (
	defaultImportBatchItemsLimit = 50
	maxImportBatchItemsLimit     = 200
)

// ImportBatchItemPageDTO represents one committed row from an import batch joined with live status.
type ImportBatchItemPageDTO struct {
	EntityType  string `json:"entity_type"`
	ID          string `json:"id"`
	ExpenseID   string `json:"expense_id,omitempty"`
	Action      string `json:"action,omitempty"`
	Title       string `json:"title"`
	Date        string `json:"date"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Status      string `json:"status" enum:"live,deleted,missing"`
	Deleted     bool   `json:"deleted"`
}

type listImportBatchItemsInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	DraftID string `path:"draftId" doc:"Import batch draft identifier"`
	Limit   int    `query:"limit" doc:"Max items per page (default 50, min 1, max 200)"`
	Offset  int    `query:"offset" doc:"Zero-based offset (default 0)"`
}

type listImportBatchItemsOutput struct {
	Body struct {
		Items      []ImportBatchItemPageDTO `json:"items"`
		TotalCount int                      `json:"total_count"`
		Offset     int                      `json:"offset"`
		Limit      int                      `json:"limit"`
		HasMore    bool                     `json:"has_more"`
	}
}

func (s *server) handleListImportBatchItems(ctx context.Context, in *listImportBatchItemsInput) (*listImportBatchItemsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	limit := in.Limit
	if limit == 0 {
		limit = defaultImportBatchItemsLimit
	} else if limit < 0 || limit > maxImportBatchItemsLimit {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("limit must be between 1 and %d", maxImportBatchItemsLimit))
	}
	offset := in.Offset
	if offset < 0 {
		return nil, huma.Error422UnprocessableEntity("offset must be non-negative")
	}

	var (
		items      []ImportBatchItemPageDTO
		totalCount int
	)
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		draft, err := q.GetImportDraftByID(ctx, in.DraftID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("import batch not found")
			}
			return err
		}
		if draft.TargetGroupID != group.ID {
			return huma.Error404NotFound("import batch not found")
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		groupCurr := strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}

		count, err := q.CountCommittedImportBatchItems(ctx, draft.ID)
		if err != nil {
			return err
		}
		totalCount = int(count)

		rows, err := q.ListCommittedImportBatchItems(ctx, sqlc.ListCommittedImportBatchItemsParams{
			GroupID:    group.ID,
			DraftID:    draft.ID,
			LimitRows:  int64(limit),
			OffsetRows: int64(offset),
		})
		if err != nil {
			return err
		}

		items = make([]ImportBatchItemPageDTO, 0, len(rows))
		for _, r := range rows {
			curr := firstNonEmpty(r.Currency, groupCurr)
			dto := ImportBatchItemPageDTO{
				Title:       expenseDisplayTitle(r.Payee, r.Description),
				Date:        r.RowDate,
				AmountMinor: r.AmountMinor,
				Currency:    curr,
				Status:      "missing",
			}

			switch {
			case r.IsSettlement == 1 || r.CommittedSettlementID.Valid:
				dto.EntityType = "settlement"
				fromID := r.PaidByUserID
				toID := ""
				if r.SettlementToUserID.Valid {
					toID = r.SettlementToUserID.String
				}
				method := strings.TrimSpace(r.SettlementMethod)
				if r.LiveSettlementID.Valid {
					dto.ID = r.LiveSettlementID.String
					dto.Status = "live"
					if r.LiveSettlementFromUserID.Valid {
						fromID = r.LiveSettlementFromUserID.String
					}
					if r.LiveSettlementToUserID.Valid {
						toID = r.LiveSettlementToUserID.String
					}
					if r.LiveSettlementMethod.Valid && strings.TrimSpace(r.LiveSettlementMethod.String) != "" {
						method = strings.TrimSpace(r.LiveSettlementMethod.String)
					}
					if r.LiveSettlementDate.Valid && r.LiveSettlementDate.String != "" {
						dto.Date = r.LiveSettlementDate.String
					}
					if r.LiveSettlementAmountMinor.Valid {
						dto.AmountMinor = r.LiveSettlementAmountMinor.Int64
					}
					if r.LiveSettlementCurrency.Valid && strings.TrimSpace(r.LiveSettlementCurrency.String) != "" {
						dto.Currency = strings.TrimSpace(r.LiveSettlementCurrency.String)
					}
				} else if r.CommittedSettlementID.Valid {
					dto.ID = r.CommittedSettlementID.String
				}
				fromName := memberDisplayName(members.Names, fromID)
				toName := memberDisplayName(members.Names, toID)
				if method == "" {
					method = "bank"
				}
				dto.Title = fmt.Sprintf("%s paid %s (%s)", fromName, toName, method)

			case r.IsRefund == 1 || r.CommittedRefundID.Valid:
				dto.EntityType = "refund"
				refTitle := strings.TrimSpace(r.Description)
				if refTitle == "" {
					refTitle = "Refund"
				}
				dto.Title = refTitle
				if r.LiveRefundID.Valid {
					dto.ID = r.LiveRefundID.String
					if r.LiveRefundExpenseID.Valid {
						dto.ExpenseID = r.LiveRefundExpenseID.String
					}
					if r.LiveRefundDescription.Valid && strings.TrimSpace(r.LiveRefundDescription.String) != "" {
						dto.Title = strings.TrimSpace(r.LiveRefundDescription.String)
					}
					if r.LiveRefundDate.Valid && r.LiveRefundDate.String != "" {
						dto.Date = r.LiveRefundDate.String
					}
					if r.LiveRefundAmountMinor.Valid {
						dto.AmountMinor = r.LiveRefundAmountMinor.Int64
					}
					if r.LiveRefundCurrency.Valid && strings.TrimSpace(r.LiveRefundCurrency.String) != "" {
						dto.Currency = strings.TrimSpace(r.LiveRefundCurrency.String)
					}
					if r.LiveRefundDeletedAt.Valid {
						dto.Status = "deleted"
						dto.Deleted = true
					} else {
						dto.Status = "live"
					}
				} else if r.CommittedRefundID.Valid {
					dto.ID = r.CommittedRefundID.String
				}

			default:
				dto.EntityType = "expense"
				if r.ReplaceExisting == 1 {
					dto.Action = "replaced"
				}
				if r.LiveExpenseID.Valid {
					dto.ID = r.LiveExpenseID.String
					dto.ExpenseID = r.LiveExpenseID.String
					payee := r.Payee
					desc := r.Description
					if r.LiveExpensePayee.Valid {
						payee = r.LiveExpensePayee.String
					}
					if r.LiveExpenseDescription.Valid {
						desc = r.LiveExpenseDescription.String
					}
					dto.Title = expenseDisplayTitle(payee, desc)
					if r.LiveExpenseDate.Valid && r.LiveExpenseDate.String != "" {
						dto.Date = r.LiveExpenseDate.String
					}
					if r.LiveExpenseAmountMinor.Valid {
						dto.AmountMinor = r.LiveExpenseAmountMinor.Int64
					}
					if r.LiveExpenseCurrency.Valid && strings.TrimSpace(r.LiveExpenseCurrency.String) != "" {
						dto.Currency = strings.TrimSpace(r.LiveExpenseCurrency.String)
					}
					if r.LiveExpenseDeletedAt.Valid {
						dto.Status = "deleted"
						dto.Deleted = true
					} else {
						dto.Status = "live"
					}
				} else if r.CommittedExpenseID.Valid {
					dto.ID = r.CommittedExpenseID.String
					dto.ExpenseID = r.CommittedExpenseID.String
				}
			}

			items = append(items, dto)
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "list import batch items failed", "failed to load import batch items")
	}

	out := &listImportBatchItemsOutput{}
	out.Body.Items = items
	out.Body.TotalCount = totalCount
	out.Body.Offset = offset
	out.Body.Limit = limit
	out.Body.HasMore = offset+len(items) < totalCount
	return out, nil
}
