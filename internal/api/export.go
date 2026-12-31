package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

const (
	backupSchemaVersion     = 2
	maxExportRowsPerSection = 100_000
	maxExportBytes          = 50 << 20 // 50 MiB
)

// BackupExpenseDTO is the lossless JSON backup representation of an expense and its nested records.
type BackupExpenseDTO struct {
	ID                  string              `json:"id"`
	GroupID             string              `json:"group_id"`
	Payee               string              `json:"payee"`
	Description         string              `json:"description"`
	Icon                string              `json:"icon"`
	Category            string              `json:"category"`
	Tags                []string            `json:"tags"`
	Metadata            map[string]string   `json:"metadata"`
	ExpenseDate         string              `json:"expense_date"`
	AmountMinor         int64               `json:"amount_minor"`
	Currency            string              `json:"currency"`
	OriginalAmountMinor *int64              `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string              `json:"original_currency,omitempty"`
	FXRate              string              `json:"fx_rate,omitempty"`
	FXRateDate          string              `json:"fx_rate_date,omitempty"`
	FXSource            string              `json:"fx_source,omitempty"`
	PaidByUserID        string              `json:"paid_by_user_id"`
	PaidByName          string              `json:"paid_by_name"`
	SplitMode           string              `json:"split_mode"`
	TaxMinor            int64               `json:"tax_minor"`
	TipMinor            int64               `json:"tip_minor"`
	ReceiptURI          string              `json:"receipt_uri,omitempty"`
	ImportFingerprint   string              `json:"import_fingerprint,omitempty"`
	RecurringRuleID     string              `json:"recurring_rule_id,omitempty"`
	DeletedAt           string              `json:"deleted_at,omitempty"`
	CreatedBy           string              `json:"created_by"`
	CreatedAt           string              `json:"created_at"`
	UpdatedAt           string              `json:"updated_at"`
	Splits              []ExpenseSplitDTO   `json:"splits"`
	Items               []ExpenseItemDTO    `json:"items"`
	Comments            []ExpenseCommentDTO `json:"comments"`
	Reactions           []ReactionGroupDTO  `json:"reactions"`
}

// BackupReactionRowDTO preserves the exact raw reactions table row (including id and created_at).
type BackupReactionRowDTO struct {
	ID         string `json:"id"`
	GroupID    string `json:"group_id"`
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	UserID     string `json:"user_id"`
	UserName   string `json:"user_name"`
	Emoji      string `json:"emoji"`
	CreatedAt  string `json:"created_at"`
}

// SettlementUserCheckpointDTO preserves the exact settlement_user_checkpoints join row.
type SettlementUserCheckpointDTO struct {
	SettlementID     string `json:"settlement_id"`
	UserID           string `json:"user_id"`
	UserCheckpointID string `json:"user_checkpoint_id"`
}

// BackupExpenseSnapshotDTO is the lossless JSON backup representation of an expense_user_snapshots row.
type BackupExpenseSnapshotDTO struct {
	ID               string           `json:"id"`
	ExpenseID        string           `json:"expense_id"`
	UserCheckpointID string           `json:"user_checkpoint_id"`
	UserID           string           `json:"user_id"`
	Payee            string           `json:"payee"`
	Description      string           `json:"description"`
	Icon             string           `json:"icon"`
	Category         string           `json:"category"`
	ExpenseDate      string           `json:"expense_date"`
	TotalMinor       int64            `json:"total_minor"`
	PaidByUserID     string           `json:"paid_by_user_id"`
	OwedMinor        int64            `json:"owed_minor"`
	UserNetMinor     int64            `json:"user_net_minor"`
	Splits           map[string]int64 `json:"splits"`
	CreatedAt        string           `json:"created_at"`
}

// BackupRefundSnapshotDTO is the lossless JSON backup representation of a refund_user_snapshots row.
type BackupRefundSnapshotDTO struct {
	ID               string           `json:"id"`
	RefundID         string           `json:"refund_id"`
	ExpenseID        string           `json:"expense_id"`
	UserCheckpointID string           `json:"user_checkpoint_id"`
	UserID           string           `json:"user_id"`
	Description      string           `json:"description"`
	RefundDate       string           `json:"refund_date"`
	AmountMinor      int64            `json:"amount_minor"`
	ReceivedByUserID string           `json:"received_by_user_id"`
	CreditedMinor    int64            `json:"credited_minor"`
	UserNetMinor     int64            `json:"user_net_minor"`
	CreditedByUser   map[string]int64 `json:"credited_by_user"`
	CreatedAt        string           `json:"created_at"`
}

// BackupSnapshotsDTO groups both expense and refund user snapshots in the JSON backup.
type BackupSnapshotsDTO struct {
	ExpenseUserSnapshots []BackupExpenseSnapshotDTO `json:"expense_user_snapshots"`
	RefundUserSnapshots  []BackupRefundSnapshotDTO  `json:"refund_user_snapshots"`
}

// BackupRefundDTO is the group-neutral JSON backup representation of a refund record (omits caller_involved).
type BackupRefundDTO struct {
	ID                 string           `json:"id"`
	GroupID            string           `json:"group_id"`
	ExpenseID          string           `json:"expense_id"`
	ExpenseDescription string           `json:"expense_description"`
	Description        string           `json:"description"`
	RefundDate         string           `json:"refund_date"`
	AmountMinor        int64            `json:"amount_minor"`
	Currency           string           `json:"currency"`
	ReceivedByUserID   string           `json:"received_by_user_id"`
	ReceivedByName     string           `json:"received_by_name"`
	Mode               string           `json:"mode" enum:"full,items,proportional,custom"`
	RefundedItems      []RefundItemDTO  `json:"refunded_items"`
	CreditedByUser     map[string]int64 `json:"credited_by_user"`
	Status             string           `json:"status" enum:"pending,confirmed"`
	Note               string           `json:"note"`
	ReceiptURI         string           `json:"receipt_uri,omitempty"`
	UserNetMinor       int64            `json:"user_net_minor"`
	IsBackdated        bool             `json:"is_backdated"`
	IsSettled          bool             `json:"is_settled"`
	DeletedAt          string           `json:"deleted_at,omitempty"`
	CreatedBy          string           `json:"created_by"`
	CreatedAt          string           `json:"created_at"`
	UpdatedAt          string           `json:"updated_at"`
}

// BackupSettlementDTO is the group-neutral JSON backup representation of a settlement record (omits caller_involved and delta_minor).
type BackupSettlementDTO struct {
	ID                  string `json:"id"`
	GroupID             string `json:"group_id"`
	FromUserID          string `json:"from_user_id"`
	FromName            string `json:"from_name"`
	ToUserID            string `json:"to_user_id"`
	ToName              string `json:"to_name"`
	AmountMinor         int64  `json:"amount_minor"`
	Currency            string `json:"currency"`
	OriginalAmountMinor *int64 `json:"original_amount_minor,omitempty"`
	OriginalCurrency    string `json:"original_currency,omitempty"`
	FXRate              string `json:"fx_rate,omitempty"`
	FXRateDate          string `json:"fx_rate_date,omitempty"`
	FXSource            string `json:"fx_source,omitempty"`
	Method              string `json:"method" enum:"venmo,zelle,cash,bank"`
	Note                string `json:"note"`
	SettledDate         string `json:"settled_date"`
	CreatedBy           string `json:"created_by"`
	CreatedAt           string `json:"created_at"`
}

// GroupBackupExport is the complete, lossless point-in-time JSON backup for a group.
type GroupBackupExport struct {
	SchemaVersion             int                           `json:"schema_version"`
	ExportedAt                string                        `json:"exported_at"`
	Group                     GroupSummaryDTO               `json:"group"`
	Members                   []GroupMemberDTO              `json:"members"`
	Expenses                  []BackupExpenseDTO            `json:"expenses"`
	ReactionRows              []BackupReactionRowDTO        `json:"reaction_rows"`
	Refunds                   []BackupRefundDTO             `json:"refunds"`
	Settlements               []BackupSettlementDTO         `json:"settlements"`
	Checkpoints               []UserCheckpointDTO           `json:"checkpoints"`
	SettlementUserCheckpoints []SettlementUserCheckpointDTO `json:"settlement_user_checkpoints"`
	Snapshots                 BackupSnapshotsDTO            `json:"snapshots"`
	Adjustments               []AdjustmentDTO               `json:"adjustments"`
	RecurringRules            []RecurringRuleDTO            `json:"recurring_rules"`
	ActivityLogs              []ActivityLogDTO              `json:"activity_logs"`
}

func slugifyFilenamePart(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(lower); i++ {
		ch := lower[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "group"
	}
	if len(slug) > 48 {
		slug = strings.TrimRight(slug[:48], "-")
		if slug == "" {
			return "group"
		}
	}
	return slug
}

// neutralizeCSVText prevents spreadsheet formula injection (CSV/DDE injection)
// on free-text string columns without altering numeric/currency columns.
func neutralizeCSVText(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n', '\v', '\f':
		return "'" + s
	}
	trimmed := strings.TrimLeftFunc(s, unicode.IsSpace)
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + s
		}
	}
	return s
}

func formatDecimalDollars(cents int64) string {
	if cents < 0 {
		cents = -cents
		return fmt.Sprintf("-%d.%02d", cents/100, cents%100)
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func formatDecimalMinor(minor int64, currency string) string {
	if ledger.CurrencyMinorUnitExponent(currency) == 0 {
		return strconv.FormatInt(minor, 10)
	}
	return formatDecimalDollars(minor)
}

func writeProblemError(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"title":  http.StatusText(status),
		"status": status,
		"detail": detail,
	})
}

func writeExportStatusError(w http.ResponseWriter, err error, fallbackMsg string) {
	if statusErr, ok := asHumaStatusError(err); ok {
		writeProblemError(w, statusErr.GetStatus(), statusErr.Error())
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		writeProblemError(w, http.StatusRequestTimeout, "export request canceled or timed out")
		return
	}
	log.Printf("%s: %v", fallbackMsg, err)
	writeProblemError(w, http.StatusInternalServerError, fallbackMsg)
}

func checkExportSectionCap(section string, count int) error {
	if count > maxExportRowsPerSection {
		return huma.Error413RequestEntityTooLarge(fmt.Sprintf("export section %q exceeds maximum of %d rows", section, maxExportRowsPerSection))
	}
	return nil
}

type csvExportRow struct {
	date      string
	typeOrder int
	createdAt string
	id        string
	fields    []string
}

func (s *server) handleExportGroup(w http.ResponseWriter, r *http.Request) {
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie.
	w.Header().Set("X-Content-Type-Options", "nosniff")

	groupID := chi.URLParam(r, "groupId")
	if _, _, err := s.requireGroupMember(r.Context(), groupID); err != nil {
		writeExportStatusError(w, err, "failed to authorize export")
		return
	}

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format != "csv" && format != "json" {
		writeProblemError(w, http.StatusBadRequest, "invalid export format: expected csv or json")
		return
	}

	switch format {
	case "csv":
		var (
			buf  bytes.Buffer
			slug string
		)
		err := s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
			caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
			if err != nil {
				return err
			}
			slug = slugifyFilenamePart(group.Name)
			return s.writeCSVExportTx(ctx, q, caller, group, &buf)
		})
		if err != nil {
			writeExportStatusError(w, err, "failed to export CSV")
			return
		}
		if buf.Len() > maxExportBytes {
			writeProblemError(w, http.StatusRequestEntityTooLarge, "CSV export exceeds maximum allowed size")
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="splitledger-%s.csv"`, slug))
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(buf.Bytes()); err != nil {
			log.Printf("write CSV export failed: %v", err)
		}

	case "json":
		var (
			payload []byte
			slug    string
		)
		err := s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
			caller, group, err := s.requireGroupMemberTx(ctx, q, groupID)
			if err != nil {
				return err
			}
			slug = slugifyFilenamePart(group.Name)
			backup, err := s.buildJSONBackupTx(ctx, q, caller, group)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			b, err := json.Marshal(backup)
			if err != nil {
				return err
			}
			if len(b)+1 > maxExportBytes {
				return huma.Error413RequestEntityTooLarge("JSON backup export exceeds maximum allowed size")
			}
			payload = append(b, '\n')
			return nil
		})
		if err != nil {
			writeExportStatusError(w, err, "failed to export JSON backup")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="splitledger-%s-backup.json"`, slug))
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(payload); err != nil {
			log.Printf("write JSON export failed: %v", err)
		}
	}
}

func (s *server) writeCSVExportTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	buf *bytes.Buffer,
) error {
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return err
	}
	exps, err := q.ListGroupExpenses(ctx, group.ID)
	if err != nil {
		return err
	}
	if err := checkExportSectionCap("expenses", len(exps)); err != nil {
		return err
	}
	refunds, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return err
	}
	if err := checkExportSectionCap("refunds", len(refunds)); err != nil {
		return err
	}
	settlements, err := q.ListGroupSettlements(ctx, group.ID)
	if err != nil {
		return err
	}
	if err := checkExportSectionCap("settlements", len(settlements)); err != nil {
		return err
	}
	checkpoints, err := q.ListUserCheckpoints(ctx, sqlc.ListUserCheckpointsParams{
		GroupID: group.ID,
		UserID:  caller.ID,
	})
	if err != nil {
		return err
	}
	if err := checkExportSectionCap("checkpoints", len(checkpoints)); err != nil {
		return err
	}

	groupCurr := strings.TrimSpace(group.Currency)
	if groupCurr == "" {
		groupCurr = ledger.DefaultCurrency
	}

	expTagsByID := make(map[string]string, len(exps))
	expCategoryByID := make(map[string]string, len(exps))
	rows := make([]csvExportRow, 0, len(exps)+len(refunds)+len(settlements)+len(checkpoints))

	for i, exp := range exps {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		joinedTags := strings.Join(parseTagsJSON(exp.TagsJson), ",")
		expTagsByID[exp.ID] = joinedTags
		expCat := strings.TrimSpace(exp.Category)
		if expCat == "" {
			expCat = ledger.DefaultFallbackCategory
		}
		expCategoryByID[exp.ID] = expCat
		if exp.DeletedAt.Valid {
			continue
		}
		var origAmtMinorStr, origAmtStr, origCurrStr, fxRateStr, fxDateStr string
		if exp.OriginalAmountMinor.Valid && exp.OriginalCurrency.Valid {
			origAmtMinorStr = strconv.FormatInt(exp.OriginalAmountMinor.Int64, 10)
			origAmtStr = formatDecimalMinor(exp.OriginalAmountMinor.Int64, exp.OriginalCurrency.String)
			origCurrStr = exp.OriginalCurrency.String
		}
		if exp.FxRate.Valid {
			fxRateStr = exp.FxRate.String
		}
		if exp.FxRateDate.Valid {
			fxDateStr = exp.FxRateDate.String
		}
		rows = append(rows, csvExportRow{
			date:      exp.ExpenseDate,
			typeOrder: 1,
			createdAt: exp.CreatedAt,
			id:        exp.ID,
			fields: []string{
				"expense",
				exp.ExpenseDate,
				exp.ID,
				neutralizeCSVText(exp.Payee),
				neutralizeCSVText(exp.Description),
				neutralizeCSVText(expCat),
				neutralizeCSVText(joinedTags),
				strconv.FormatInt(exp.AmountMinor, 10),
				formatDecimalMinor(exp.AmountMinor, exp.Currency),
				exp.Currency,
				neutralizeCSVText(members.Names[exp.PaidByUserID]),
				"active",
				"",
				"",
				origAmtMinorStr,
				origAmtStr,
				origCurrStr,
				fxRateStr,
				fxDateStr,
				exp.FxSource,
			},
		})
	}

	for i, r := range refunds {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if r.DeletedAt.Valid {
			continue
		}
		rows = append(rows, csvExportRow{
			date:      r.RefundDate,
			typeOrder: 2,
			createdAt: r.CreatedAt,
			id:        r.ID,
			fields: []string{
				"refund",
				r.RefundDate,
				r.ID,
				"",
				neutralizeCSVText(r.Description),
				neutralizeCSVText(expCategoryByID[r.ExpenseID]),
				neutralizeCSVText(expTagsByID[r.ExpenseID]),
				strconv.FormatInt(r.AmountMinor, 10),
				formatDecimalMinor(r.AmountMinor, r.Currency),
				r.Currency,
				neutralizeCSVText(members.Names[r.ReceivedByUserID]),
				r.Status,
				r.ExpenseID,
				neutralizeCSVText(r.Note),
				"",
				"",
				"",
				"",
				"",
				"",
			},
		})
	}

	for i, st := range settlements {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		stCurr := strings.TrimSpace(st.Currency)
		if stCurr == "" {
			stCurr = groupCurr
		}
		var origAmtMinorStr, origAmtStr, origCurrStr, fxRateStr, fxDateStr string
		if st.OriginalAmountMinor.Valid && st.OriginalCurrency.Valid {
			origAmtMinorStr = strconv.FormatInt(st.OriginalAmountMinor.Int64, 10)
			origAmtStr = formatDecimalMinor(st.OriginalAmountMinor.Int64, st.OriginalCurrency.String)
			origCurrStr = st.OriginalCurrency.String
		}
		if st.FxRate.Valid {
			fxRateStr = st.FxRate.String
		}
		if st.FxRateDate.Valid {
			fxDateStr = st.FxRateDate.String
		}
		desc := fmt.Sprintf("%s paid %s (%s)", members.Names[st.FromUserID], members.Names[st.ToUserID], st.Method)
		rows = append(rows, csvExportRow{
			date:      st.SettledDate,
			typeOrder: 3,
			createdAt: st.CreatedAt,
			id:        st.ID,
			fields: []string{
				"settlement",
				st.SettledDate,
				st.ID,
				"",
				neutralizeCSVText(desc),
				"",
				"",
				strconv.FormatInt(st.AmountMinor, 10),
				formatDecimalMinor(st.AmountMinor, stCurr),
				stCurr,
				neutralizeCSVText(members.Names[st.FromUserID]),
				st.Method,
				"",
				neutralizeCSVText(st.Note),
				origAmtMinorStr,
				origAmtStr,
				origCurrStr,
				fxRateStr,
				fxDateStr,
				st.FxSource,
			},
		})
	}

	for i, cp := range checkpoints {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		label := checkpointLabel(int(cp.Seq))
		rows = append(rows, csvExportRow{
			date:      cp.SettledDate,
			typeOrder: 4,
			createdAt: cp.CreatedAt,
			id:        cp.ID,
			fields: []string{
				"settlement_line",
				cp.SettledDate,
				cp.ID,
				"",
				neutralizeCSVText(fmt.Sprintf("Settlement Line %s", label)),
				"",
				"",
				"0",
				formatDecimalMinor(0, groupCurr),
				groupCurr,
				neutralizeCSVText(caller.Name),
				label,
				cp.SettlementID,
				"",
				"",
				"",
				"",
				"",
				"",
				"",
			},
		})
	}

	slices.SortFunc(rows, func(a, b csvExportRow) int {
		if c := strings.Compare(a.date, b.date); c != 0 {
			return c
		}
		if a.typeOrder != b.typeOrder {
			if a.typeOrder < b.typeOrder {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.createdAt, b.createdAt); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})

	cw := csv.NewWriter(buf)
	if err := cw.Write([]string{
		"record_type",
		"date",
		"id",
		"payee",
		"description",
		"category",
		"tags",
		"amount_minor",
		"amount",
		"currency",
		"paid_or_received_by",
		"status",
		"linked_expense_id",
		"note",
		"original_amount_minor",
		"original_amount",
		"original_currency",
		"fx_rate",
		"fx_rate_date",
		"fx_source",
	}); err != nil {
		return err
	}
	for i, row := range rows {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			cw.Flush()
			if buf.Len() > maxExportBytes {
				return huma.Error413RequestEntityTooLarge("CSV export exceeds maximum allowed size")
			}
		}
		if err := cw.Write(row.fields); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func (s *server) buildJSONBackupTx(
	ctx context.Context,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
) (GroupBackupExport, error) {
	memberRows, err := q.ListGroupMembers(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	memberNames := make(map[string]string, len(memberRows))
	memberDTOs := make([]GroupMemberDTO, 0, len(memberRows))
	for _, m := range memberRows {
		memberNames[m.ID] = m.Name
		memberDTOs = append(memberDTOs, groupMemberFromRow(m))
	}

	exps, err := q.ListGroupExpenses(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("expenses", len(exps)); err != nil {
		return GroupBackupExport{}, err
	}
	allSplits, err := q.ListGroupExpenseSplits(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("expense_splits", len(allSplits)); err != nil {
		return GroupBackupExport{}, err
	}
	allItems, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("expense_items", len(allItems)); err != nil {
		return GroupBackupExport{}, err
	}
	allComments, err := q.ListGroupComments(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("comments", len(allComments)); err != nil {
		return GroupBackupExport{}, err
	}
	allReactions, err := q.ListGroupReactions(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("reactions", len(allReactions)); err != nil {
		return GroupBackupExport{}, err
	}
	refundRows, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("refunds", len(refundRows)); err != nil {
		return GroupBackupExport{}, err
	}
	refundSnapCountRows, err := q.ListRefundSnapshotCountsForGroup(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	settlementRows, err := q.ListGroupSettlements(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("settlements", len(settlementRows)); err != nil {
		return GroupBackupExport{}, err
	}
	cpRows, err := q.ListGroupCheckpoints(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("checkpoints", len(cpRows)); err != nil {
		return GroupBackupExport{}, err
	}
	sucRows, err := q.ListGroupSettlementUserCheckpoints(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("settlement_user_checkpoints", len(sucRows)); err != nil {
		return GroupBackupExport{}, err
	}
	expSnapRows, err := q.ListGroupExpenseSnapshots(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("expense_user_snapshots", len(expSnapRows)); err != nil {
		return GroupBackupExport{}, err
	}
	refSnapRows, err := q.ListGroupRefundSnapshots(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("refund_user_snapshots", len(refSnapRows)); err != nil {
		return GroupBackupExport{}, err
	}
	adjRows, err := q.ListGroupAdjustments(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("adjustments", len(adjRows)); err != nil {
		return GroupBackupExport{}, err
	}
	recurringRows, err := q.ListGroupRecurringRules(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("recurring_rules", len(recurringRows)); err != nil {
		return GroupBackupExport{}, err
	}
	actRows, err := q.ListGroupActivityLogs(ctx, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	if err := checkExportSectionCap("activity_logs", len(actRows)); err != nil {
		return GroupBackupExport{}, err
	}
	if err := ctx.Err(); err != nil {
		return GroupBackupExport{}, err
	}

	splitsByExp := make(map[string][]ExpenseSplitDTO, len(exps))
	for _, sp := range allSplits {
		splitsByExp[sp.ExpenseID] = append(splitsByExp[sp.ExpenseID], ExpenseSplitDTO{
			UserID:     sp.UserID,
			UserName:   memberNames[sp.UserID],
			OwedMinor:  sp.OwedMinor,
			ShareValue: sp.ShareValue,
		})
	}

	itemsByExp := make(map[string][]ExpenseItemDTO)
	itemNamesByExp := make(map[string]map[string]string)
	for _, it := range allItems {
		itemsByExp[it.ExpenseID] = append(itemsByExp[it.ExpenseID], ExpenseItemDTO{
			ID:              it.ID,
			Name:            it.Name,
			AmountMinor:     it.AmountMinor,
			Quantity:        int(it.Quantity),
			AssignedUserIDs: parseStringSliceJSON(it.AssignedUserIdsJson),
			Category:        it.Category,
			AllocationMode:  string(ledger.NormalizeItemAllocationMode(ledger.ItemAllocationMode(strings.TrimSpace(it.AllocationMode)))),
		})
		if itemNamesByExp[it.ExpenseID] == nil {
			itemNamesByExp[it.ExpenseID] = make(map[string]string)
		}
		itemNamesByExp[it.ExpenseID][it.ID] = it.Name
	}

	expReactions := make(map[string][]sqlc.Reaction)
	commentReactions := make(map[string][]sqlc.Reaction)
	rawReactionRows := make([]BackupReactionRowDTO, 0, len(allReactions))
	for _, r := range allReactions {
		rawReactionRows = append(rawReactionRows, BackupReactionRowDTO{
			ID:         r.ID,
			GroupID:    r.GroupID,
			EntityType: r.EntityType,
			EntityID:   r.EntityID,
			UserID:     r.UserID,
			UserName:   memberNames[r.UserID],
			Emoji:      r.Emoji,
			CreatedAt:  r.CreatedAt,
		})
		switch r.EntityType {
		case "expense":
			expReactions[r.EntityID] = append(expReactions[r.EntityID], r)
		case "comment":
			commentReactions[r.EntityID] = append(commentReactions[r.EntityID], r)
		}
	}

	commentsByExp := make(map[string][]ExpenseCommentDTO)
	for _, c := range allComments {
		commentsByExp[c.ExpenseID] = append(commentsByExp[c.ExpenseID], ExpenseCommentDTO{
			ID:        c.ID,
			ExpenseID: c.ExpenseID,
			UserID:    c.UserID,
			UserName:  memberNames[c.UserID],
			Body:      c.Body,
			CreatedAt: c.CreatedAt,
			Reactions: groupReactions(commentReactions[c.ID], memberNames, caller.ID),
		})
	}

	expByID := make(map[string]sqlc.Expense, len(exps))
	backupExps := make([]BackupExpenseDTO, 0, len(exps))
	for i, exp := range exps {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return GroupBackupExport{}, err
			}
		}
		expByID[exp.ID] = exp
		splits := splitsByExp[exp.ID]
		if splits == nil {
			splits = []ExpenseSplitDTO{}
		}
		items := itemsByExp[exp.ID]
		if items == nil {
			items = []ExpenseItemDTO{}
		}
		comments := commentsByExp[exp.ID]
		if comments == nil {
			comments = []ExpenseCommentDTO{}
		}
		var receiptURI, importFP, recurringRuleID, deletedAt string
		if exp.ReceiptUri.Valid {
			receiptURI = exp.ReceiptUri.String
		}
		if exp.ImportFingerprint.Valid {
			importFP = exp.ImportFingerprint.String
		}
		if exp.RecurringRuleID.Valid {
			recurringRuleID = exp.RecurringRuleID.String
		}
		if exp.DeletedAt.Valid {
			deletedAt = exp.DeletedAt.String
		}
		expCat := strings.TrimSpace(exp.Category)
		if expCat == "" {
			expCat = ledger.DefaultFallbackCategory
		}
		origAmt, origCurr, fxRate, fxRateDate, fxSource := fxFieldsFromSQL(
			exp.OriginalAmountMinor, exp.OriginalCurrency, exp.FxRate, exp.FxRateDate, exp.FxSource,
		)
		backupExps = append(backupExps, BackupExpenseDTO{
			ID:                  exp.ID,
			GroupID:             exp.GroupID,
			Payee:               exp.Payee,
			Description:         exp.Description,
			Icon:                exp.Icon,
			Category:            expCat,
			Tags:                parseTagsJSON(exp.TagsJson),
			Metadata:            parseMetadataJSON(exp.MetadataJson),
			ExpenseDate:         exp.ExpenseDate,
			AmountMinor:         exp.AmountMinor,
			Currency:            exp.Currency,
			OriginalAmountMinor: origAmt,
			OriginalCurrency:    origCurr,
			FXRate:              fxRate,
			FXRateDate:          fxRateDate,
			FXSource:            fxSource,
			PaidByUserID:        exp.PaidByUserID,
			PaidByName:          memberNames[exp.PaidByUserID],
			SplitMode:           exp.SplitMode,
			TaxMinor:            exp.TaxMinor,
			TipMinor:            exp.TipMinor,
			ReceiptURI:          receiptURI,
			ImportFingerprint:   importFP,
			RecurringRuleID:     recurringRuleID,
			DeletedAt:           deletedAt,
			CreatedBy:           exp.CreatedBy,
			CreatedAt:           exp.CreatedAt,
			UpdatedAt:           exp.UpdatedAt,
			Splits:              splits,
			Items:               items,
			Comments:            comments,
			Reactions:           groupReactions(expReactions[exp.ID], memberNames, caller.ID),
		})
	}

	settledRefundIDs := make(map[string]bool, len(refundSnapCountRows))
	for _, row := range refundSnapCountRows {
		if row.SnapshotCount > 0 {
			settledRefundIDs[row.RefundID] = true
		}
	}
	latestCallerCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	backupRefunds := make([]BackupRefundDTO, 0, len(refundRows))
	for _, r := range refundRows {
		parent := expByID[r.ExpenseID]
		dto := refundToDTO(
			r, expenseDisplayTitle(parent.Payee, parent.Description), itemNamesByExp[r.ExpenseID], memberNames, caller.ID, latestCallerCP, settledRefundIDs[r.ID],
		)
		backupRefunds = append(backupRefunds, BackupRefundDTO{
			ID:                 dto.ID,
			GroupID:            dto.GroupID,
			ExpenseID:          dto.ExpenseID,
			ExpenseDescription: dto.ExpenseDescription,
			Description:        dto.Description,
			RefundDate:         dto.RefundDate,
			AmountMinor:        dto.AmountMinor,
			Currency:           dto.Currency,
			ReceivedByUserID:   dto.ReceivedByUserID,
			ReceivedByName:     dto.ReceivedByName,
			Mode:               dto.Mode,
			RefundedItems:      dto.RefundedItems,
			CreditedByUser:     dto.CreditedByUser,
			Status:             dto.Status,
			Note:               dto.Note,
			ReceiptURI:         dto.ReceiptURI,
			UserNetMinor:       dto.UserNetMinor,
			IsBackdated:        dto.IsBackdated,
			IsSettled:          dto.IsSettled,
			DeletedAt:          dto.DeletedAt,
			CreatedBy:          dto.CreatedBy,
			CreatedAt:          dto.CreatedAt,
			UpdatedAt:          dto.UpdatedAt,
		})
	}

	backupSettlements := make([]BackupSettlementDTO, 0, len(settlementRows))
	for _, st := range settlementRows {
		dto := settlementToDTO(st, memberNames, caller.ID)
		backupSettlements = append(backupSettlements, BackupSettlementDTO{
			ID:                  dto.ID,
			GroupID:             dto.GroupID,
			FromUserID:          dto.FromUserID,
			FromName:            dto.FromName,
			ToUserID:            dto.ToUserID,
			ToName:              dto.ToName,
			AmountMinor:         dto.AmountMinor,
			Currency:            dto.Currency,
			OriginalAmountMinor: dto.OriginalAmountMinor,
			OriginalCurrency:    dto.OriginalCurrency,
			FXRate:              dto.FXRate,
			FXRateDate:          dto.FXRateDate,
			FXSource:            dto.FXSource,
			Method:              dto.Method,
			Note:                dto.Note,
			SettledDate:         dto.SettledDate,
			CreatedBy:           dto.CreatedBy,
			CreatedAt:           dto.CreatedAt,
		})
	}

	cpByID := make(map[string]sqlc.UserCheckpoint, len(cpRows))
	backupCPs := make([]UserCheckpointDTO, 0, len(cpRows))
	for _, cp := range cpRows {
		cpByID[cp.ID] = cp
		backupCPs = append(backupCPs, checkpointToDTO(cp))
	}

	backupSUCs := make([]SettlementUserCheckpointDTO, 0, len(sucRows))
	for _, suc := range sucRows {
		backupSUCs = append(backupSUCs, SettlementUserCheckpointDTO{
			SettlementID:     suc.SettlementID,
			UserID:           suc.UserID,
			UserCheckpointID: suc.UserCheckpointID,
		})
	}

	expSnaps := make([]BackupExpenseSnapshotDTO, 0, len(expSnapRows))
	for i, sn := range expSnapRows {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return GroupBackupExport{}, err
			}
		}
		snapCat := strings.TrimSpace(sn.Category)
		if snapCat == "" {
			snapCat = ledger.DefaultFallbackCategory
		}
		expSnaps = append(expSnaps, BackupExpenseSnapshotDTO{
			ID:               sn.ID,
			ExpenseID:        sn.ExpenseID,
			UserCheckpointID: sn.UserCheckpointID,
			UserID:           sn.UserID,
			Payee:            sn.Payee,
			Description:      sn.Description,
			Icon:             sn.Icon,
			Category:         snapCat,
			ExpenseDate:      sn.ExpenseDate,
			TotalMinor:       sn.TotalMinor,
			PaidByUserID:     sn.PaidByUserID,
			OwedMinor:        sn.OwedMinor,
			UserNetMinor:     sn.UserNetMinor,
			Splits:           parseSplitsJSON(sn.SplitsJson),
			CreatedAt:        sn.CreatedAt,
		})
	}

	refSnaps := make([]BackupRefundSnapshotDTO, 0, len(refSnapRows))
	for _, rs := range refSnapRows {
		refSnaps = append(refSnaps, BackupRefundSnapshotDTO{
			ID:               rs.ID,
			RefundID:         rs.RefundID,
			ExpenseID:        rs.ExpenseID,
			UserCheckpointID: rs.UserCheckpointID,
			UserID:           rs.UserID,
			Description:      rs.Description,
			RefundDate:       rs.RefundDate,
			AmountMinor:      rs.AmountMinor,
			ReceivedByUserID: rs.ReceivedByUserID,
			CreditedMinor:    rs.CreditedMinor,
			UserNetMinor:     rs.UserNetMinor,
			CreditedByUser:   parseSplitsJSON(rs.SplitsJson),
			CreatedAt:        rs.CreatedAt,
		})
	}

	backupAdjs := make([]AdjustmentDTO, 0, len(adjRows))
	for _, adj := range adjRows {
		backupAdjs = append(backupAdjs, adjustmentToDTO(adj, expByID[adj.ExpenseID], cpByID, memberNames))
	}

	asOf := time.Now().UTC().Format("2006-01-02")
	recurringCounts, err := loadRecurringInstanceCountsTx(ctx, q, group.ID)
	if err != nil {
		return GroupBackupExport{}, err
	}
	backupRecurring := make([]RecurringRuleDTO, 0, len(recurringRows))
	for _, rr := range recurringRows {
		dto := recurringRuleToDTO(rr, memberNames, asOf)
		dto.InstanceCount = recurringCounts[rr.ID]
		backupRecurring = append(backupRecurring, dto)
	}

	backupActs := make([]ActivityLogDTO, 0, len(actRows))
	for i, a := range actRows {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return GroupBackupExport{}, err
			}
		}
		var beforeStr, afterStr string
		if a.BeforeJson.Valid {
			beforeStr = a.BeforeJson.String
		}
		if a.AfterJson.Valid {
			afterStr = a.AfterJson.String
		}
		backupActs = append(backupActs, ActivityLogDTO{
			ID:              a.ID,
			GroupID:         a.GroupID,
			EntityType:      a.EntityType,
			EntityID:        a.EntityID,
			Action:          a.Action,
			ActorUserID:     a.ActorUserID,
			ActorName:       memberNames[a.ActorUserID],
			Source:          nullStringValue(a.Source),
			OAuthClientName: nullStringValue(a.OauthClientName),
			Summary:         a.Summary,
			BeforeJSON:      beforeStr,
			AfterJSON:       afterStr,
			CanRestore:      false,
			CreatedAt:       a.CreatedAt,
		})
	}

	return GroupBackupExport{
		SchemaVersion:             backupSchemaVersion,
		ExportedAt:                db.NowRFC3339(),
		Group:                     groupSummaryFromModel(group),
		Members:                   memberDTOs,
		Expenses:                  backupExps,
		ReactionRows:              rawReactionRows,
		Refunds:                   backupRefunds,
		Settlements:               backupSettlements,
		Checkpoints:               backupCPs,
		SettlementUserCheckpoints: backupSUCs,
		Snapshots: BackupSnapshotsDTO{
			ExpenseUserSnapshots: expSnaps,
			RefundUserSnapshots:  refSnaps,
		},
		Adjustments:    backupAdjs,
		RecurringRules: backupRecurring,
		ActivityLogs:   backupActs,
	}, nil
}

// SpendingExportFiltersDTO records the resolved period and filters applied to a scoped spending export.
type SpendingExportFiltersDTO struct {
	Period       string `json:"period"`
	PeriodLabel  string `json:"period_label"`
	FromDate     string `json:"from_date,omitempty"`
	ToDate       string `json:"to_date,omitempty"`
	Scope        string `json:"scope"`
	Category     string `json:"category,omitempty"`
	Tag          string `json:"tag,omitempty"`
	Untagged     bool   `json:"untagged"`
	InvolvedOnly bool   `json:"involved_only"`
}

// SpendingExportSummaryDTO summarizes aggregate totals and breakdowns for a scoped spending export.
type SpendingExportSummaryDTO struct {
	GrossSpendMinor       int64                 `json:"gross_spend_minor"`
	ConfirmedRefundsMinor int64                 `json:"confirmed_refunds_minor"`
	NetSpendMinor         int64                 `json:"net_spend_minor"`
	PendingRefundsMinor   int64                 `json:"pending_refunds_minor"`
	ByCategory            []CategorySpendingDTO `json:"by_category"`
	ByTag                 []TagSpendingDTO      `json:"by_tag"`
}

// SpendingReportExport is the scoped spending JSON report matching the active Spending tab range and filters.
type SpendingReportExport struct {
	ExportedAt string                   `json:"exported_at"`
	GroupID    string                   `json:"group_id"`
	GroupName  string                   `json:"group_name"`
	Currency   string                   `json:"currency"`
	Filters    SpendingExportFiltersDTO `json:"filters"`
	Summary    SpendingExportSummaryDTO `json:"summary"`
	Items      []SpendingItemDTO        `json:"items"`
}

func parseOptionalBoolQueryParam(raw, name string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "false", "0":
		return false, nil
	case "true", "1":
		return true, nil
	default:
		return false, huma.Error400BadRequest(fmt.Sprintf("invalid %s value %q: expected true or false", name, raw))
	}
}

func sanitizeAttachmentFilename(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			b.WriteByte(ch)
		}
	}
	cleaned := strings.Trim(b.String(), ".")
	if cleaned == "" {
		return "splitledger-export"
	}
	return cleaned
}

func buildSpendingExportFilename(groupName string, period ResolvedSpendingPeriod, scope SpendingScope, format string) string {
	slug := slugifyFilenamePart(groupName)
	periodSlug := period.Key
	if period.Period == SpendingPeriodAllTime {
		periodSlug = "all-time"
	}
	scopeSuffix := ""
	if scope == SpendingScopeMyShare {
		scopeSuffix = "-my-share"
	}
	if format == "json" {
		return sanitizeAttachmentFilename(fmt.Sprintf("splitledger-%s-%s%s-spending.json", slug, periodSlug, scopeSuffix))
	}
	return sanitizeAttachmentFilename(fmt.Sprintf("splitledger-%s-%s%s.csv", slug, periodSlug, scopeSuffix))
}

func (s *server) handleExportSpending(w http.ResponseWriter, r *http.Request) {
	// authCacheHeadersMiddleware already sets Cache-Control: private, no-store and Vary: Cookie.
	w.Header().Set("X-Content-Type-Options", "nosniff")

	groupID := chi.URLParam(r, "groupId")
	if _, _, err := s.requireGroupMember(r.Context(), groupID); err != nil {
		writeExportStatusError(w, err, "failed to authorize spending export")
		return
	}

	qs := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(qs.Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		writeProblemError(w, http.StatusBadRequest, "invalid export format: expected csv or json")
		return
	}

	now := time.Now().UTC()
	period, err := parseSpendingPeriod(qs.Get("period"), qs.Get("month"), qs.Get("quarter"), qs.Get("year"), now)
	if err != nil {
		writeExportStatusError(w, err, "invalid spending period")
		return
	}
	scope, err := parseSpendingScope(qs.Get("scope"))
	if err != nil {
		writeExportStatusError(w, err, "invalid spending scope")
		return
	}
	untagged, err := parseOptionalBoolQueryParam(qs.Get("untagged"), "untagged")
	if err != nil {
		writeExportStatusError(w, err, "invalid untagged parameter")
		return
	}
	involvedOnly, err := parseOptionalBoolQueryParam(qs.Get("involved_only"), "involved_only")
	if err != nil {
		writeExportStatusError(w, err, "invalid involved_only parameter")
		return
	}
	rawTag := qs.Get("tag")
	if untagged && strings.TrimSpace(rawTag) != "" {
		writeProblemError(w, http.StatusUnprocessableEntity, "tag and untagged=true cannot be combined")
		return
	}

	filterCategory, filterTag := normalizeSpendingFilters(qs.Get("category"), rawTag)
	effectiveInvolvedOnly := involvedOnly && scope == SpendingScopeGroup
	needSplits := scope == SpendingScopeMyShare || effectiveInvolvedOnly

	var (
		group      sqlc.Group
		summary    SpendingSummaryDTO
		exps       []sqlc.Expense
		refunds    []sqlc.Refund
		groupCurr  string
		filename   string
		csvBuf     bytes.Buffer
		jsonOutput []byte
	)

	err = s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		var callerID string
		var itemsByExp map[string][]sqlc.ExpenseItem
		var owedByExp map[string]map[string]int64
		var involvement *spendingInvolvementFilter
		var txErr error
		callerID, group, exps, itemsByExp, refunds, owedByExp, involvement, txErr = s.loadSpendingRowsForScopeTx(
			ctx, q, groupID, needSplits, effectiveInvolvedOnly,
		)
		if txErr != nil {
			return txErr
		}
		if err := checkExportSectionCap("expenses", len(exps)); err != nil {
			return err
		}
		if err := checkExportSectionCap("refunds", len(refunds)); err != nil {
			return err
		}
		itemCount := 0
		for _, expItems := range itemsByExp {
			itemCount += len(expItems)
		}
		if err := checkExportSectionCap("expense_items", itemCount); err != nil {
			return err
		}
		splitCount := 0
		for _, byUser := range owedByExp {
			splitCount += len(byUser)
		}
		if err := checkExportSectionCap("expense_splits", splitCount); err != nil {
			return err
		}
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		groupCurr = strings.TrimSpace(group.Currency)
		if groupCurr == "" {
			groupCurr = ledger.DefaultCurrency
		}
		filename = buildSpendingExportFilename(group.Name, period, scope, format)

		summary = aggregateSpendingFromRows(group, exps, itemsByExp, refunds, SpendingAggregationOptions{
			Period:         period,
			Scope:          scope,
			CallerID:       callerID,
			OwedByExp:      owedByExp,
			Involvement:    involvement,
			FilterCategory: filterCategory,
			FilterTag:      filterTag,
			FilterUntagged: untagged,
			IncludeItems:   true,
			IncludeTrends:  false,
			Now:            now,
			MemberNames:    members.Names,
		})

		if format == "csv" {
			return writeSpendingCSVExport(ctx, summary.Items, exps, refunds, groupCurr, &csvBuf)
		}

		items := summary.Items
		if items == nil {
			items = []SpendingItemDTO{}
		}
		byCategory := summary.ByCategory
		if byCategory == nil {
			byCategory = []CategorySpendingDTO{}
		}
		byTag := summary.ByTag
		if byTag == nil {
			byTag = []TagSpendingDTO{}
		}
		report := SpendingReportExport{
			ExportedAt: db.NowRFC3339(),
			GroupID:    group.ID,
			GroupName:  group.Name,
			Currency:   groupCurr,
			Filters: SpendingExportFiltersDTO{
				Period:       summary.Period,
				PeriodLabel:  summary.PeriodLabel,
				FromDate:     summary.FromDate,
				ToDate:       summary.ToDate,
				Scope:        summary.Scope,
				Category:     summary.ActiveCategory,
				Tag:          summary.ActiveTag,
				Untagged:     summary.ActiveUntagged,
				InvolvedOnly: summary.InvolvedOnly,
			},
			Summary: SpendingExportSummaryDTO{
				GrossSpendMinor:       summary.GrossSpendMinor,
				ConfirmedRefundsMinor: summary.ConfirmedRefundsMinor,
				NetSpendMinor:         summary.NetSpendMinor,
				PendingRefundsMinor:   summary.PendingRefundsMinor,
				ByCategory:            byCategory,
				ByTag:                 byTag,
			},
			Items: items,
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := json.Marshal(report)
		if err != nil {
			return err
		}
		if len(b)+1 > maxExportBytes {
			return huma.Error413RequestEntityTooLarge("spending JSON export exceeds maximum allowed size")
		}
		jsonOutput = append(b, '\n')
		return nil
	})
	if err != nil {
		writeExportStatusError(w, err, "failed to export spending report")
		return
	}

	if format == "csv" {
		if csvBuf.Len() > maxExportBytes {
			writeProblemError(w, http.StatusRequestEntityTooLarge, "spending CSV export exceeds maximum allowed size")
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(csvBuf.Bytes()); err != nil {
			log.Printf("write spending CSV export failed: %v", err)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(jsonOutput); err != nil {
		log.Printf("write spending JSON export failed: %v", err)
	}
}

func formatCategoryBreakdownCSV(slices []ExpenseCategorySliceDTO, currency string) string {
	if len(slices) == 0 {
		return ""
	}
	parts := make([]string, 0, len(slices))
	for _, sl := range slices {
		parts = append(parts, fmt.Sprintf("%s: %s", sl.Category, formatDecimalMinor(sl.AmountMinor, currency)))
	}
	return strings.Join(parts, "; ")
}

func writeSpendingCSVExport(
	ctx context.Context,
	items []SpendingItemDTO,
	exps []sqlc.Expense,
	refunds []sqlc.Refund,
	groupCurr string,
	buf *bytes.Buffer,
) error {
	expByID := make(map[string]sqlc.Expense, len(exps))
	for _, exp := range exps {
		expByID[exp.ID] = exp
	}
	refundByID := make(map[string]sqlc.Refund, len(refunds))
	for _, ref := range refunds {
		refundByID[ref.ID] = ref
	}

	cw := csv.NewWriter(buf)
	if err := cw.Write([]string{
		"record_type",
		"date",
		"id",
		"payee",
		"description",
		"category",
		"category_breakdown",
		"tags",
		"amount_minor",
		"amount",
		"total_amount_minor",
		"total_amount",
		"currency",
		"paid_or_received_by",
		"status",
		"linked_expense_id",
		"note",
		"original_amount_minor",
		"original_amount",
		"original_currency",
		"fx_rate",
		"fx_rate_date",
		"fx_source",
	}); err != nil {
		return err
	}

	for i, item := range items {
		if i%512 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			cw.Flush()
			if buf.Len() > maxExportBytes {
				return huma.Error413RequestEntityTooLarge("spending CSV export exceeds maximum allowed size")
			}
		}

		curr := strings.TrimSpace(item.Currency)
		if curr == "" {
			curr = groupCurr
		}
		effectiveMinor := item.AmountMinor
		if item.FilteredCategoryMinor > 0 {
			effectiveMinor = item.FilteredCategoryMinor
		}
		totalMinor := item.AmountMinor
		if item.TotalAmountMinor != nil {
			totalMinor = *item.TotalAmountMinor
		}

		var status, linkedExpenseID, note string
		var origAmtMinorStr, origAmtStr, origCurrStr, fxRateStr, fxDateStr, fxSourceStr string
		if item.Kind == "refund" {
			status = item.RefundStatus
			linkedExpenseID = item.ExpenseID
			if ref, ok := refundByID[item.ID]; ok {
				note = ref.Note
			}
		} else {
			status = "active"
			if exp, ok := expByID[item.ID]; ok {
				if exp.OriginalAmountMinor.Valid && exp.OriginalCurrency.Valid {
					origAmtMinorStr = strconv.FormatInt(exp.OriginalAmountMinor.Int64, 10)
					origAmtStr = formatDecimalMinor(exp.OriginalAmountMinor.Int64, exp.OriginalCurrency.String)
					origCurrStr = exp.OriginalCurrency.String
				}
				if exp.FxRate.Valid {
					fxRateStr = exp.FxRate.String
				}
				if exp.FxRateDate.Valid {
					fxDateStr = exp.FxRateDate.String
				}
				fxSourceStr = exp.FxSource
			}
		}

		joinedTags := strings.Join(item.Tags, ",")
		breakdown := formatCategoryBreakdownCSV(item.CategoryBreakdown, curr)

		if err := cw.Write([]string{
			item.Kind,
			neutralizeCSVText(item.Date),
			neutralizeCSVText(item.ID),
			neutralizeCSVText(item.Payee),
			neutralizeCSVText(item.Description),
			neutralizeCSVText(item.Category),
			neutralizeCSVText(breakdown),
			neutralizeCSVText(joinedTags),
			strconv.FormatInt(effectiveMinor, 10),
			formatDecimalMinor(effectiveMinor, curr),
			strconv.FormatInt(totalMinor, 10),
			formatDecimalMinor(totalMinor, curr),
			curr,
			neutralizeCSVText(item.PaidByName),
			status,
			neutralizeCSVText(linkedExpenseID),
			neutralizeCSVText(note),
			origAmtMinorStr,
			origAmtStr,
			origCurrStr,
			neutralizeCSVText(fxRateStr),
			neutralizeCSVText(fxDateStr),
			fxSourceStr,
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
