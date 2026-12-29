package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	maxRefundNoteRunes                  = 500
	defaultConvertCandidateLimit        = 25
	maxConvertCandidateLimit            = 50
	convertedToRefundMetadataKey        = "converted_to_refund_id"
	convertedToParentExpenseMetadataKey = "converted_to_parent_expense_id"
)

var refundKeywordPatterns = []struct {
	label string
	re    *regexp.Regexp
}{
	{"cash back", regexp.MustCompile(`\bcash\s+back\b`)},
	{"money back", regexp.MustCompile(`\bmoney\s+back\b`)},
	{"refund", regexp.MustCompile(`\brefund(?:s|ed|ing)?\b`)},
	{"return", regexp.MustCompile(`\breturn(?:s|ed|ing)?\b`)},
	{"credit", regexp.MustCompile(`\bcredit(?:s|ed)?\b`)},
	{"cashback", regexp.MustCompile(`\bcashback\b`)},
	{"reimburse", regexp.MustCompile(`\breimburs(?:e|ed|es|ing|ement|ements)?\b`)},
	{"rebate", regexp.MustCompile(`\brebate(?:s)?\b`)},
	{"reversal", regexp.MustCompile(`\breversal(?:s)?\b`)},
	{"chargeback", regexp.MustCompile(`\bchargeback(?:s)?\b`)},
	{"cancel", regexp.MustCompile(`\bcancel(?:s|ed|led|ing|ling|lation|lations)?\b`)},
	{"void", regexp.MustCompile(`\bvoid(?:s|ed|ing)?\b`)},
	{"adjustment", regexp.MustCompile(`\badjustment(?:s)?\b`)},
}

var convertStopwords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "from": {}, "with": {},
	"inc": {}, "llc": {}, "ltd": {}, "corp": {}, "co": {},
	"us": {}, "of": {}, "at": {}, "in": {}, "on": {}, "to": {},
	"by": {}, "or": {}, "an": {}, "a": {},
}

// ConvertRefundCandidateDTO describes one ranked parent-expense candidate for converting a reverse expense into a linked refund.
type ConvertRefundCandidateDTO struct {
	ExpenseID                string   `json:"expense_id"`
	Payee                    string   `json:"payee"`
	Description              string   `json:"description"`
	Category                 string   `json:"category"`
	ExpenseDate              string   `json:"expense_date"`
	PaidByUserID             string   `json:"paid_by_user_id"`
	PaidByName               string   `json:"paid_by_name"`
	AmountMinor              int64    `json:"amount_minor"`
	RemainingRefundableMinor int64    `json:"remaining_refundable_minor"`
	Eligible                 bool     `json:"eligible"`
	IneligibleReason         string   `json:"ineligible_reason,omitempty"`
	ProposedAmountMinor      int64    `json:"proposed_amount_minor"`
	ProposedMode             string   `json:"proposed_mode" enum:"full,proportional,custom"`
	UsedMinimalForm          bool     `json:"used_minimal_form"`
	Warnings                 []string `json:"warnings"`
	Confidence               string   `json:"confidence" enum:"high,medium,low,none"`
	Signals                  []string `json:"signals"`
}

// ConvertRefundCandidatesResponse returns base eligibility of the reverse expense along with ranked parent candidates.
type ConvertRefundCandidatesResponse struct {
	ReverseExpenseID         string                      `json:"reverse_expense_id"`
	ReverseExpenseEligible   bool                        `json:"reverse_expense_eligible"`
	ReverseIneligibleReasons []string                    `json:"reverse_ineligible_reasons"`
	IsSettled                bool                        `json:"is_settled"`
	SnapshotCount            int                         `json:"snapshot_count"`
	ProposedReceivedByUserID string                      `json:"proposed_received_by_user_id"`
	ProposedReceivedByName   string                      `json:"proposed_received_by_name"`
	DefaultNote              string                      `json:"default_note"`
	Candidates               []ConvertRefundCandidateDTO `json:"candidates"`
}

// ConvertExpenseToRefundResponse returns either a dry-run preview or the committed refund conversion result.
type ConvertExpenseToRefundResponse struct {
	DryRun               bool             `json:"dry_run"`
	RefundID             string           `json:"refund_id"`
	Refund               *RefundDTO       `json:"refund,omitempty"`
	ParentExpenseID      string           `json:"parent_expense_id"`
	ConvertedExpenseID   string           `json:"converted_expense_id"`
	AmountMinor          int64            `json:"amount_minor"`
	Currency             string           `json:"currency"`
	Mode                 string           `json:"mode" enum:"full,proportional,custom"`
	ReceivedByUserID     string           `json:"received_by_user_id"`
	ReceivedByName       string           `json:"received_by_name"`
	CreditedByUser       map[string]int64 `json:"credited_by_user"`
	UseMinimalForm       bool             `json:"use_minimal_form"`
	UsedMinimalForm      bool             `json:"used_minimal_form"`
	MinimalFormAvailable bool             `json:"minimal_form_available"`
	MinimalFormRequired  bool             `json:"minimal_form_required"`
	IsSettled            bool             `json:"is_settled"`
	SnapshotCount        int              `json:"snapshot_count"`
	CheckpointIDs        []string         `json:"checkpoint_ids"`
	Note                 string           `json:"note"`
	Warnings             []string         `json:"warnings"`
}

type listConvertToRefundCandidatesInput struct {
	GroupID       string `path:"groupId" doc:"Group identifier"`
	ExpenseID     string `path:"expenseId" doc:"Reverse expense identifier to convert"`
	Query         string `query:"q" maxLength:"200" doc:"Optional search text matching payee, description, category, date, or amount"`
	OppositePayer bool   `query:"opposite_payer" default:"true" doc:"When true, only return candidates paid by a different member than the reverse expense"`
	Limit         int    `query:"limit" default:"25" minimum:"1" maximum:"50" doc:"Maximum number of candidates to return (1-50, default 25)"`
}

type listConvertToRefundCandidatesOutput struct {
	Body ConvertRefundCandidatesResponse
}

type convertExpenseToRefundInput struct {
	GroupID   string `path:"groupId" doc:"Group identifier"`
	ExpenseID string `path:"expenseId" doc:"Reverse expense identifier to convert"`
	Body      struct {
		ParentExpenseID string `json:"parent_expense_id" minLength:"1" maxLength:"128" doc:"Active parent expense ID to attach the converted refund to"`
		UseMinimalForm  bool   `json:"use_minimal_form,omitempty" doc:"When true, convert using minimal net transfer amount instead of gross expense amount"`
		Note            string `json:"note,omitempty" maxLength:"500" doc:"Optional note override (max 500 characters; defaults to auto-built note preserving Splitwise ID, FX metadata, and comments)"`
		DryRun          bool   `json:"dry_run,omitempty" doc:"When true, validate and preview the conversion without modifying the database"`
	}
}

type convertExpenseToRefundOutput struct {
	Body ConvertExpenseToRefundResponse
}

type refundConvertedAuditState struct {
	RefundID         string           `json:"refund_id"`
	SourceExpenseID  string           `json:"source_expense_id"`
	ExpenseID        string           `json:"expense_id"`
	Description      string           `json:"description"`
	RefundDate       string           `json:"refund_date"`
	AmountMinor      int64            `json:"amount_minor"`
	ReceivedByUserID string           `json:"received_by_user_id"`
	Mode             string           `json:"mode"`
	Status           string           `json:"status"`
	CreditedByUser   map[string]int64 `json:"credited_by_user"`
	IsSettled        bool             `json:"is_settled"`
	UsedMinimalForm  bool             `json:"used_minimal_form"`
}

type convertGroupState struct {
	group                 sqlc.Group
	currency              string
	members               groupMembersData
	expenses              []sqlc.Expense
	expensesByID          map[string]sqlc.Expense
	owedByExpense         map[string]map[string]int64
	refunds               []sqlc.Refund
	refundCreditedByID    map[string]map[string]int64
	activeRefundsByParent map[string][]sqlc.Refund
	settlements           []sqlc.Settlement
	snapshotsByExpense    map[string][]sqlc.ExpenseUserSnapshot
	checkpointsByID       map[string]convertCheckpointRef
	adjCountByExpense     map[string]int
	revComments           []sqlc.ExpenseComment
}

type convertCheckpointRef struct {
	id      string
	groupID string
	userID  string
}

type convertCheckpointUserKey struct {
	checkpointID string
	userID       string
}

type convertNetAnalysis struct {
	netByUser map[string]int64
	debtors   []string
	posByUser map[string]int64
	debtMinor int64
}

type conversionProposal struct {
	eligible                 bool
	reverseEligible          bool
	reverseIneligibleReasons []string
	blockingReasons          []string
	blockingStatus           int
	isSettled                bool
	snapshotCount            int
	checkpointIDs            []string
	proposedAmountMinor      int64
	proposedReceivedByUserID string
	proposedReceivedByName   string
	proposedMode             ledger.RefundMode
	proposedCreditedByUser   map[string]int64
	useMinimalForm           bool
	usedMinimalForm          bool
	minimalFormAvailable     bool
	minimalFormRequired      bool
	note                     string
	warnings                 []string
	parentRemainingMinor     int64
	dayDiff                  *int
}

func (s *server) registerConvertRefundRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-convert-to-refund-candidates",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}/convert-to-refund/candidates",
		Summary:     "List candidate parent expenses for refund conversion",
		Description: "Evaluates a reverse expense's eligibility and returns ranked active same-currency parent expense candidates with remaining refundable capacity.",
		Tags:        []string{"Refunds"},
	}, s.handleListConvertToRefundCandidates)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "convert-expense-to-refund",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}/convert-to-refund",
		Summary:     "Convert reverse expense to linked refund",
		Description: "Converts a standalone reverse expense into a confirmed linked refund on a parent expense. Swaps historical snapshots in place for settled expenses with zero balance impact and emits zero adjustments. Supports dry_run preview.",
		Tags:        []string{"Refunds"},
	}, s.handleConvertExpenseToRefund)
}

func (s *server) handleListConvertToRefundCandidates(ctx context.Context, in *listConvertToRefundCandidatesInput) (*listConvertToRefundCandidatesOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	limit := in.Limit
	if limit <= 0 {
		limit = defaultConvertCandidateLimit
	}
	if limit > maxConvertCandidateLimit {
		limit = maxConvertCandidateLimit
	}

	var resp ConvertRefundCandidatesResponse
	err := s.runReadConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		st, err := loadConvertGroupState(ctx, conn, q, group, in.ExpenseID)
		if err != nil {
			return err
		}
		rev, ok := st.expensesByID[in.ExpenseID]
		if !ok {
			return huma.Error404NotFound("expense not found")
		}

		rc := precomputeReverseContext(st, rev, "")
		base := deriveConversionProposalWithBase(st, rev, rc, nil, false)
		candidates := buildConvertCandidates(st, rev, rc, base, in.Query, in.OppositePayer, limit)
		resp = ConvertRefundCandidatesResponse{
			ReverseExpenseID:         rev.ID,
			ReverseExpenseEligible:   base.reverseEligible,
			ReverseIneligibleReasons: nonNilSlice(base.reverseIneligibleReasons),
			IsSettled:                base.isSettled,
			SnapshotCount:            base.snapshotCount,
			ProposedReceivedByUserID: base.proposedReceivedByUserID,
			ProposedReceivedByName:   base.proposedReceivedByName,
			DefaultNote:              base.note,
			Candidates:               candidates,
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("list convert-to-refund candidates failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load conversion candidates")
	}

	return &listConvertToRefundCandidatesOutput{Body: resp}, nil
}

func (s *server) handleConvertExpenseToRefund(ctx context.Context, in *convertExpenseToRefundInput) (*convertExpenseToRefundOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	parentID := strings.TrimSpace(in.Body.ParentExpenseID)
	if parentID == "" {
		return nil, huma.Error422UnprocessableEntity("parent_expense_id is required")
	}
	noteOverride := strings.TrimSpace(in.Body.Note)
	if utf8.RuneCountInString(noteOverride) > maxRefundNoteRunes {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("note must be at most %d characters", maxRefundNoteRunes))
	}

	if in.Body.DryRun {
		var resp ConvertExpenseToRefundResponse
		err := s.runReadConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
			_, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
			if err != nil {
				return err
			}
			st, err := loadConvertGroupState(ctx, conn, q, group, in.ExpenseID)
			if err != nil {
				return err
			}
			rev, ok := st.expensesByID[in.ExpenseID]
			if !ok {
				return huma.Error404NotFound("expense not found")
			}
			parent, ok := st.expensesByID[parentID]
			if !ok {
				return huma.Error404NotFound("parent expense not found")
			}
			prop, err := validateConversionProposal(st, rev, parent, in.Body.UseMinimalForm, noteOverride)
			if err != nil {
				return err
			}
			resp = ConvertExpenseToRefundResponse{
				DryRun:               true,
				RefundID:             "",
				ParentExpenseID:      parent.ID,
				ConvertedExpenseID:   rev.ID,
				AmountMinor:          prop.proposedAmountMinor,
				Currency:             st.currency,
				Mode:                 string(prop.proposedMode),
				ReceivedByUserID:     prop.proposedReceivedByUserID,
				ReceivedByName:       prop.proposedReceivedByName,
				CreditedByUser:       nonNilInt64Map(prop.proposedCreditedByUser),
				UseMinimalForm:       in.Body.UseMinimalForm,
				UsedMinimalForm:      prop.usedMinimalForm,
				MinimalFormAvailable: prop.minimalFormAvailable,
				MinimalFormRequired:  prop.minimalFormRequired,
				IsSettled:            prop.isSettled,
				SnapshotCount:        prop.snapshotCount,
				CheckpointIDs:        nonNilSlice(prop.checkpointIDs),
				Note:                 prop.note,
				Warnings:             nonNilSlice(prop.warnings),
			}
			return nil
		})
		if err != nil {
			var statusErr huma.StatusError
			if errors.As(err, &statusErr) {
				return nil, err
			}
			log.Printf("convert-to-refund dry run failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to preview refund conversion")
		}
		return &convertExpenseToRefundOutput{Body: resp}, nil
	}

	var (
		resp      ConvertExpenseToRefundResponse
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		groupName = group.Name

		st, err := loadConvertGroupState(ctx, conn, q, group, in.ExpenseID)
		if err != nil {
			return err
		}
		rev, ok := st.expensesByID[in.ExpenseID]
		if !ok {
			return huma.Error404NotFound("expense not found")
		}
		parent, ok := st.expensesByID[parentID]
		if !ok {
			return huma.Error404NotFound("parent expense not found")
		}

		prop, err := validateConversionProposal(st, rev, parent, in.Body.UseMinimalForm, noteOverride)
		if err != nil {
			return err
		}

		// Capture BEFORE invariants inside the write transaction.
		beforeBalances := computeConvertGroupBalances(st)
		beforeCPSums, err := queryCheckpointNetSums(ctx, conn, group.ID)
		if err != nil {
			return err
		}
		beforeAdjTotal, err := queryGroupAdjustmentCount(ctx, conn, group.ID)
		if err != nil {
			return err
		}

		refundID := db.NewID()
		refundDesc := convertRefundDescription(rev)
		splitsJSON := marshalJSONString(prop.proposedCreditedByUser, "{}")
		created, err := q.CreateRefund(ctx, sqlc.CreateRefundParams{
			ID:                refundID,
			GroupID:           group.ID,
			ExpenseID:         parent.ID,
			Description:       refundDesc,
			RefundDate:        rev.ExpenseDate,
			AmountMinor:       prop.proposedAmountMinor,
			Currency:          st.currency,
			ReceivedByUserID:  prop.proposedReceivedByUserID,
			Mode:              string(prop.proposedMode),
			RefundedItemsJson: "[]",
			SplitsJson:        splitsJSON,
			Status:            string(ledger.RefundConfirmed),
			Note:              prop.note,
			DeletedAt:         sql.NullString{},
			CreatedBy:         rev.CreatedBy,
			CreatedAt:         rev.CreatedAt,
			UpdatedAt:         rev.UpdatedAt,
		})
		if err != nil {
			return fmt.Errorf("insert converted refund: %w", err)
		}

		snaps := st.snapshotsByExpense[rev.ID]
		if len(snaps) > 0 {
			domR := refundModelToDomain(created)
			for _, sn := range snaps {
				// Match stampCheckpointTx inclusion rule exactly.
				if domR.ReceivedByUserID != sn.UserID && domR.CreditedByUser[sn.UserID] == 0 {
					continue
				}
				if _, err := q.CreateRefundUserSnapshot(ctx, sqlc.CreateRefundUserSnapshotParams{
					ID:               db.NewID(),
					RefundID:         created.ID,
					ExpenseID:        parent.ID,
					UserCheckpointID: sn.UserCheckpointID,
					UserID:           sn.UserID,
					Description:      created.Description,
					RefundDate:       created.RefundDate,
					AmountMinor:      created.AmountMinor,
					ReceivedByUserID: created.ReceivedByUserID,
					CreditedMinor:    domR.CreditedByUser[sn.UserID],
					UserNetMinor:     ledger.RefundUserNet(domR, sn.UserID),
					SplitsJson:       splitsJSON,
					CreatedAt:        sn.CreatedAt,
				}); err != nil {
					return fmt.Errorf("insert refund_user_snapshot cp=%s user=%s: %w", sn.UserCheckpointID, sn.UserID, err)
				}
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM expense_user_snapshots WHERE expense_id = ?`, rev.ID); err != nil {
				return fmt.Errorf("delete expense_user_snapshots: %w", err)
			}
		}

		now := db.NowRFC3339()
		updatedMetaJSON, err := stampConvertedToRefundMetadata(rev.MetadataJson, created.ID, parent.ID)
		if err != nil {
			return fmt.Errorf("stamp conversion metadata: %w", err)
		}
		res, err := conn.ExecContext(ctx, `
			UPDATE expenses
			SET metadata_json = ?, deleted_at = ?, updated_at = ?
			WHERE id = ? AND group_id = ? AND deleted_at IS NULL
		`, updatedMetaJSON, now, now, rev.ID, group.ID)
		if err != nil {
			return fmt.Errorf("soft-delete reverse expense: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("rows affected for reverse expense: %w", err)
		}
		if affected != 1 {
			return huma.Error409Conflict("reverse expense was already modified or deleted")
		}

		revTitle := expenseDisplayTitle(rev.Payee, rev.Description)
		parentTitle := expenseDisplayTitle(parent.Payee, parent.Description)
		summary := fmt.Sprintf("%s converted %s to a %s refund",
			caller.Name, revTitle, ledger.FormatMinorCurrency(created.AmountMinor, created.Currency))
		if parentTitle != "" {
			summary += " on " + parentTitle
		}
		pushBody = summary

		beforeAudit := map[string]any{
			"source_expense_id": rev.ID,
			"payee":             rev.Payee,
			"description":       rev.Description,
			"expense_date":      rev.ExpenseDate,
			"amount_minor":      rev.AmountMinor,
			"paid_by_user_id":   rev.PaidByUserID,
			"splits":            st.owedByExpense[rev.ID],
			"is_settled":        prop.isSettled,
		}
		afterAudit := refundConvertedAuditState{
			RefundID:         created.ID,
			SourceExpenseID:  rev.ID,
			ExpenseID:        parent.ID,
			Description:      created.Description,
			RefundDate:       created.RefundDate,
			AmountMinor:      created.AmountMinor,
			ReceivedByUserID: created.ReceivedByUserID,
			Mode:             created.Mode,
			Status:           created.Status,
			CreditedByUser:   nonNilInt64Map(prop.proposedCreditedByUser),
			IsSettled:        prop.isSettled,
			UsedMinimalForm:  prop.usedMinimalForm,
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    parent.ID,
			Action:      "refund_converted",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeAudit, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterAudit, "{}"), Valid: true},
			CreatedAt:   now,
		}); err != nil {
			return fmt.Errorf("record refund_converted activity log: %w", err)
		}

		// Capture AFTER invariants and assert exact bit-for-bit equality + zero FK violations.
		afterState, err := loadConvertGroupState(ctx, conn, q, group, rev.ID)
		if err != nil {
			return fmt.Errorf("reload group state after conversion: %w", err)
		}
		afterBalances := computeConvertGroupBalances(afterState)
		if err := assertConvertBalancesEqual(beforeBalances, afterBalances, st.currency); err != nil {
			return fmt.Errorf("lifetime balance invariance failed: %w", err)
		}
		afterCPSums, err := queryCheckpointNetSums(ctx, conn, group.ID)
		if err != nil {
			return err
		}
		if err := assertConvertCheckpointSumsEqual(beforeCPSums, afterCPSums, st.currency); err != nil {
			return fmt.Errorf("checkpoint net sum invariance failed: %w", err)
		}
		afterAdjTotal, err := queryGroupAdjustmentCount(ctx, conn, group.ID)
		if err != nil {
			return err
		}
		if afterAdjTotal != beforeAdjTotal {
			return fmt.Errorf("unexpected adjustment rows created: before=%d after=%d", beforeAdjTotal, afterAdjTotal)
		}
		if err := checkConvertForeignKeys(ctx, conn); err != nil {
			return fmt.Errorf("foreign key check failed: %w", err)
		}

		parentItems, err := q.ListExpenseItems(ctx, parent.ID)
		if err != nil {
			return err
		}
		itemNames := make(map[string]string, len(parentItems))
		for _, it := range parentItems {
			itemNames[it.ID] = it.Name
		}
		latestCP, err := s.loadLatestCheckpointDTO(ctx, q, group.ID, caller.ID)
		if err != nil {
			return err
		}
		refundDTO := refundToDTO(created, parentTitle, itemNames, st.members.Names, caller.ID, latestCP, prop.isSettled)
		resp = ConvertExpenseToRefundResponse{
			DryRun:               false,
			RefundID:             created.ID,
			Refund:               &refundDTO,
			ParentExpenseID:      parent.ID,
			ConvertedExpenseID:   rev.ID,
			AmountMinor:          created.AmountMinor,
			Currency:             created.Currency,
			Mode:                 created.Mode,
			ReceivedByUserID:     created.ReceivedByUserID,
			ReceivedByName:       st.members.Names[created.ReceivedByUserID],
			CreditedByUser:       nonNilInt64Map(prop.proposedCreditedByUser),
			UseMinimalForm:       in.Body.UseMinimalForm,
			UsedMinimalForm:      prop.usedMinimalForm,
			MinimalFormAvailable: prop.minimalFormAvailable,
			MinimalFormRequired:  prop.minimalFormRequired,
			IsSettled:            prop.isSettled,
			SnapshotCount:        prop.snapshotCount,
			CheckpointIDs:        nonNilSlice(prop.checkpointIDs),
			Note:                 created.Note,
			Warnings:             nonNilSlice(prop.warnings),
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("convert expense to refund failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to convert expense to refund")
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
		Title: groupName,
		Body:  pushBody,
		URL:   expenseURL(in.GroupID, resp.ParentExpenseID),
		Tag:   "refund-" + resp.RefundID,
	})

	return &convertExpenseToRefundOutput{Body: resp}, nil
}

func loadConvertGroupState(ctx context.Context, conn *sql.Conn, q *sqlc.Queries, group sqlc.Group, revID string) (*convertGroupState, error) {
	currency := strings.TrimSpace(group.Currency)
	if currency == "" {
		currency = ledger.DefaultCurrency
	}
	members, err := loadGroupMembersData(ctx, q, group.ID)
	if err != nil {
		return nil, err
	}
	expRows, err := q.ListGroupExpenses(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	splitRows, err := q.ListGroupExpenseSplits(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	expByID := make(map[string]sqlc.Expense, len(expRows))
	owedByExp := make(map[string]map[string]int64, len(expRows))
	for _, e := range expRows {
		expByID[e.ID] = e
		owedByExp[e.ID] = make(map[string]int64)
	}
	for _, sp := range splitRows {
		if m, ok := owedByExp[sp.ExpenseID]; ok {
			m[sp.UserID] = sp.OwedMinor
		}
	}

	refundRows, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	refundCreditedByID := make(map[string]map[string]int64, len(refundRows))
	activeRefundsByParent := make(map[string][]sqlc.Refund)
	for _, r := range refundRows {
		credited, err := parseSplitsJSONStrict(r.SplitsJson)
		if err != nil {
			return nil, fmt.Errorf("parse splits_json for refund %s: %w", r.ID, err)
		}
		refundCreditedByID[r.ID] = credited
		if !r.DeletedAt.Valid {
			activeRefundsByParent[r.ExpenseID] = append(activeRefundsByParent[r.ExpenseID], r)
		}
	}

	stRows, err := q.ListGroupSettlements(ctx, group.ID)
	if err != nil {
		return nil, err
	}

	cpRows, err := conn.QueryContext(ctx, `SELECT id, group_id, user_id FROM user_checkpoints WHERE group_id = ? ORDER BY id ASC`, group.ID)
	if err != nil {
		return nil, fmt.Errorf("load user checkpoints: %w", err)
	}
	checkpointsByID := make(map[string]convertCheckpointRef)
	for cpRows.Next() {
		var cp convertCheckpointRef
		if err := cpRows.Scan(&cp.id, &cp.groupID, &cp.userID); err != nil {
			_ = cpRows.Close()
			return nil, fmt.Errorf("scan user checkpoint: %w", err)
		}
		checkpointsByID[cp.id] = cp
	}
	if err := cpRows.Err(); err != nil {
		_ = cpRows.Close()
		return nil, err
	}
	_ = cpRows.Close()

	snapRows, err := q.ListGroupExpenseSnapshots(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	snapshotsByExpense := make(map[string][]sqlc.ExpenseUserSnapshot)
	for _, sn := range snapRows {
		snapshotsByExpense[sn.ExpenseID] = append(snapshotsByExpense[sn.ExpenseID], sn)
	}
	for eid := range snapshotsByExpense {
		slices.SortFunc(snapshotsByExpense[eid], func(a, b sqlc.ExpenseUserSnapshot) int {
			if a.UserCheckpointID != b.UserCheckpointID {
				return strings.Compare(a.UserCheckpointID, b.UserCheckpointID)
			}
			if a.UserID != b.UserID {
				return strings.Compare(a.UserID, b.UserID)
			}
			return strings.Compare(a.ID, b.ID)
		})
	}

	adjRows, err := q.ListGroupAdjustments(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	adjCountByExpense := make(map[string]int)
	for _, a := range adjRows {
		adjCountByExpense[a.ExpenseID]++
	}

	var revComments []sqlc.ExpenseComment
	if _, ok := expByID[revID]; ok {
		revComments, err = q.ListExpenseComments(ctx, revID)
		if err != nil {
			return nil, err
		}
	}

	return &convertGroupState{
		group:                 group,
		currency:              currency,
		members:               members,
		expenses:              expRows,
		expensesByID:          expByID,
		owedByExpense:         owedByExp,
		refunds:               refundRows,
		refundCreditedByID:    refundCreditedByID,
		activeRefundsByParent: activeRefundsByParent,
		settlements:           stRows,
		snapshotsByExpense:    snapshotsByExpense,
		checkpointsByID:       checkpointsByID,
		adjCountByExpense:     adjCountByExpense,
		revComments:           revComments,
	}, nil
}

func (st *convertGroupState) expenseToLedger(e sqlc.Expense) ledger.Expense {
	return ledger.Expense{
		ID:           e.ID,
		Description:  e.Description,
		ExpenseDate:  e.ExpenseDate,
		AmountMinor:  e.AmountMinor,
		Currency:     e.Currency,
		PaidByUserID: e.PaidByUserID,
		OwedByUser:   st.owedByExpense[e.ID],
		Deleted:      e.DeletedAt.Valid,
	}
}

func (st *convertGroupState) remainingRefundableMinor(parent sqlc.Expense) int64 {
	used := new(big.Int)
	for _, r := range st.activeRefundsByParent[parent.ID] {
		used.Add(used, big.NewInt(r.AmountMinor))
	}
	rem := new(big.Int).Sub(big.NewInt(parent.AmountMinor), used)
	if rem.Sign() < 0 {
		return 0
	}
	return rem.Int64()
}

func parseSplitsJSONStrict(raw string) (map[string]int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]int64{}, nil
	}
	var out map[string]int64
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, fmt.Errorf("invalid splits_json %q: %w", raw, err)
	}
	if out == nil {
		return nil, fmt.Errorf("splits_json %q decoded to null", raw)
	}
	return out, nil
}

func extractMetadataStringValue(raw, key string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var meta map[string]any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&meta); err != nil || meta == nil {
		return ""
	}
	val, ok := meta[key]
	if !ok || val == nil {
		return ""
	}
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func convertedToRefundID(metadataJSON string) string {
	return extractMetadataStringValue(metadataJSON, convertedToRefundMetadataKey)
}

func stampConvertedToRefundMetadata(raw, refundID, parentExpenseID string) (string, error) {
	meta := make(map[string]any)
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&meta); err != nil {
			// Keep conversion unblocked if legacy metadata blob was malformed, matching parseMetadataJSON behavior.
			meta = make(map[string]any)
		}
		if meta == nil {
			meta = make(map[string]any)
		}
	}
	meta[convertedToRefundMetadataKey] = refundID
	meta[convertedToParentExpenseMetadataKey] = parentExpenseID
	b, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func convertRefundDescription(e sqlc.Expense) string {
	if d := strings.TrimSpace(e.Description); d != "" {
		return d
	}
	if p := strings.TrimSpace(e.Payee); p != "" {
		return p
	}
	return "Refund"
}

func analyzeConvertExpenseNets(st *convertGroupState, rev sqlc.Expense) convertNetAnalysis {
	dom := st.expenseToLedger(rev)
	owed := st.owedByExpense[rev.ID]
	userSet := make(map[string]struct{}, len(st.members.IDs)+len(owed)+1)
	for _, uid := range st.members.IDs {
		userSet[uid] = struct{}{}
	}
	if rev.PaidByUserID != "" {
		userSet[rev.PaidByUserID] = struct{}{}
	}
	for uid := range owed {
		userSet[uid] = struct{}{}
	}
	users := make([]string, 0, len(userSet))
	for uid := range userSet {
		users = append(users, uid)
	}
	slices.Sort(users)

	out := convertNetAnalysis{
		netByUser: make(map[string]int64, len(users)),
		posByUser: make(map[string]int64),
	}
	for _, uid := range users {
		net := ledger.ExpenseUserNet(dom, uid)
		out.netByUser[uid] = net
		if net < 0 {
			out.debtors = append(out.debtors, uid)
			out.debtMinor += -net
		} else if net > 0 {
			out.posByUser[uid] = net
		}
	}
	return out
}

func buildConvertNote(rev sqlc.Expense, comments []sqlc.ExpenseComment) (string, bool) {
	var parts []string
	if swID := extractMetadataStringValue(rev.MetadataJson, "splitwise_id"); swID != "" {
		parts = append(parts, "Converted from Splitwise expense "+swID)
	} else {
		parts = append(parts, "Converted from expense "+rev.ID)
	}

	hasFX := (rev.OriginalCurrency.Valid && strings.TrimSpace(rev.OriginalCurrency.String) != "") ||
		rev.OriginalAmountMinor.Valid ||
		(rev.FxRate.Valid && strings.TrimSpace(rev.FxRate.String) != "")
	if hasFX {
		origCurr := strings.TrimSpace(rev.OriginalCurrency.String)
		var fxBits []string
		if rev.OriginalAmountMinor.Valid {
			if origCurr != "" {
				fxBits = append(fxBits, fmt.Sprintf("%s %s", ledger.FormatMinorCurrency(rev.OriginalAmountMinor.Int64, origCurr), origCurr))
			} else {
				fxBits = append(fxBits, strconv.FormatInt(rev.OriginalAmountMinor.Int64, 10)+" minor")
			}
		} else if origCurr != "" {
			fxBits = append(fxBits, origCurr)
		}
		if rev.FxRate.Valid && strings.TrimSpace(rev.FxRate.String) != "" {
			fxBits = append(fxBits, "@ "+strings.TrimSpace(rev.FxRate.String))
		}
		var metaBits []string
		if rev.FxRateDate.Valid && strings.TrimSpace(rev.FxRateDate.String) != "" {
			metaBits = append(metaBits, strings.TrimSpace(rev.FxRateDate.String))
		}
		if src := strings.TrimSpace(rev.FxSource); src != "" {
			metaBits = append(metaBits, src)
		}
		fxStr := "FX: " + strings.Join(fxBits, " ")
		if len(metaBits) > 0 {
			fxStr += " (" + strings.Join(metaBits, ", ") + ")"
		}
		parts = append(parts, fxStr)
	}

	var commentBodies []string
	for _, c := range comments {
		if body := strings.TrimSpace(c.Body); body != "" {
			commentBodies = append(commentBodies, body)
		}
	}
	if len(commentBodies) > 0 {
		if len(commentBodies) == 1 {
			parts = append(parts, "Comment: "+commentBodies[0])
		} else {
			parts = append(parts, "Comments: "+strings.Join(commentBodies, " | "))
		}
	}

	full := strings.Join(parts, "; ")
	if utf8.RuneCountInString(full) > maxRefundNoteRunes {
		return truncateRunes(full, maxRefundNoteRunes), true
	}
	return full, false
}

func mapsEqualPositive(a, b map[string]int64) bool {
	na := make(map[string]int64, len(a))
	for k, v := range a {
		if v != 0 {
			na[k] = v
		}
	}
	nb := make(map[string]int64, len(b))
	for k, v := range b {
		if v != 0 {
			nb[k] = v
		}
	}
	return maps.Equal(na, nb)
}

func classifyRefundMode(amountMinor int64, credited map[string]int64, parent sqlc.Expense, parentOwed map[string]int64, existingActiveCount int, memberSet map[string]struct{}) ledger.RefundMode {
	if existingActiveCount == 0 && amountMinor == parent.AmountMinor && mapsEqualPositive(credited, parentOwed) {
		return ledger.RefundFull
	}
	if len(parentOwed) > 0 {
		propRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
			Mode:              ledger.RefundProportional,
			ParentAmountMinor: parent.AmountMinor,
			ParentOwedByUser:  parentOwed,
			AmountMinor:       amountMinor,
			AllowedMembers:    memberSet,
		})
		if err == nil && mapsEqualPositive(credited, propRes.CreditedByUser) {
			return ledger.RefundProportional
		}
	}
	return ledger.RefundCustom
}

func appendUniqueStr(list []string, item string) []string {
	if slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}

func parseConvertISODate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 10 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, false
	}
	return t.UTC(), true
}

type reverseConversionContext struct {
	snaps                 []sqlc.ExpenseUserSnapshot
	cpIDs                 []string
	note                  string
	noteTruncated         bool
	nets                  convertNetAnalysis
	reverseEligible       bool
	reverseBlockingReason []string
	reverseBlockingStatus int
	warnings              []string
}

func precomputeReverseContext(st *convertGroupState, rev sqlc.Expense, noteOverride string) reverseConversionContext {
	snaps := st.snapshotsByExpense[rev.ID]
	cpSet := make(map[string]struct{}, len(snaps))
	for _, sn := range snaps {
		cpSet[sn.UserCheckpointID] = struct{}{}
	}
	cpIDs := make([]string, 0, len(cpSet))
	for id := range cpSet {
		cpIDs = append(cpIDs, id)
	}
	slices.Sort(cpIDs)

	note := strings.TrimSpace(noteOverride)
	noteTruncated := false
	if note == "" {
		note, noteTruncated = buildConvertNote(rev, st.revComments)
	}

	rc := reverseConversionContext{
		snaps:           snaps,
		cpIDs:           cpIDs,
		note:            note,
		noteTruncated:   noteTruncated,
		nets:            analyzeConvertExpenseNets(st, rev),
		reverseEligible: true,
	}

	block := func(status int, msg string) {
		rc.reverseEligible = false
		rc.reverseBlockingReason = appendUniqueStr(rc.reverseBlockingReason, msg)
		if rc.reverseBlockingStatus == 0 {
			rc.reverseBlockingStatus = status
		}
	}

	if len(snaps) > 0 {
		rc.warnings = appendUniqueStr(rc.warnings, "already_settled: snapshot swap will occur in place without creating an adjustment")
	}
	if noteTruncated {
		rc.warnings = appendUniqueStr(rc.warnings, fmt.Sprintf("note_truncated: auto-built note was truncated to %d characters", maxRefundNoteRunes))
	}

	if rev.DeletedAt.Valid {
		block(http.StatusConflict, "reverse_deleted: reverse expense is already soft-deleted")
	}
	if rev.Currency != st.currency {
		block(http.StatusUnprocessableEntity, fmt.Sprintf("currency_mismatch: reverse expense currency %s does not match group primary currency %s", rev.Currency, st.currency))
	}
	if adjCount := st.adjCountByExpense[rev.ID]; adjCount > 0 {
		block(http.StatusConflict, fmt.Sprintf("has_adjustments: reverse expense is referenced by %d adjustment row(s)", adjCount))
	}
	if len(st.activeRefundsByParent[rev.ID]) > 0 {
		block(http.StatusConflict, fmt.Sprintf("has_linked_refunds: reverse expense already has %d active linked refund(s)", len(st.activeRefundsByParent[rev.ID])))
	}

	if _, ok := st.members.Set[rev.PaidByUserID]; !ok {
		block(http.StatusUnprocessableEntity, fmt.Sprintf("non_member_participant: payer %q is not a member of this group", rev.PaidByUserID))
	}
	for uid := range st.owedByExpense[rev.ID] {
		if _, ok := st.members.Set[uid]; !ok {
			block(http.StatusUnprocessableEntity, fmt.Sprintf("non_member_participant: split user %q is not a member of this group", uid))
		}
	}

	if len(snaps) > 0 {
		domRev := st.expenseToLedger(rev)
		seenSnapUsers := make(map[string]int, len(snaps))
		for _, sn := range snaps {
			seenSnapUsers[sn.UserID]++
			if cp, ok := st.checkpointsByID[sn.UserCheckpointID]; !ok || cp.groupID != st.group.ID || cp.userID != sn.UserID {
				block(http.StatusConflict, fmt.Sprintf("invalid_snapshot_checkpoint: snapshot %s checkpoint %s mismatch", sn.ID, sn.UserCheckpointID))
			}
			if expNet := ledger.ExpenseUserNet(domRev, sn.UserID); sn.UserNetMinor != expNet {
				block(http.StatusConflict, fmt.Sprintf("snapshot_net_mismatch: snapshot for user %s has net %d != live expense net %d", sn.UserID, sn.UserNetMinor, expNet))
			}
		}
		for uid, cnt := range seenSnapUsers {
			if cnt > 1 {
				block(http.StatusConflict, fmt.Sprintf("multiple_snapshots_for_user: user %s has %d snapshots on reverse expense", uid, cnt))
			}
		}
	}

	return rc
}

func deriveConversionProposal(
	st *convertGroupState,
	rev sqlc.Expense,
	parent *sqlc.Expense,
	useMinimalForm bool,
	noteOverride string,
) conversionProposal {
	rc := precomputeReverseContext(st, rev, noteOverride)
	return deriveConversionProposalWithBase(st, rev, rc, parent, useMinimalForm)
}

func deriveConversionProposalWithBase(
	st *convertGroupState,
	rev sqlc.Expense,
	rc reverseConversionContext,
	parent *sqlc.Expense,
	useMinimalForm bool,
) conversionProposal {
	prop := conversionProposal{
		eligible:                 rc.reverseEligible,
		reverseEligible:          rc.reverseEligible,
		reverseIneligibleReasons: append([]string(nil), rc.reverseBlockingReason...),
		blockingReasons:          append([]string(nil), rc.reverseBlockingReason...),
		blockingStatus:           rc.reverseBlockingStatus,
		isSettled:                len(rc.snaps) > 0,
		snapshotCount:            len(rc.snaps),
		checkpointIDs:            append([]string(nil), rc.cpIDs...),
		useMinimalForm:           useMinimalForm,
		proposedMode:             ledger.RefundCustom,
		note:                     rc.note,
		warnings:                 append([]string(nil), rc.warnings...),
	}

	setReverseBlock := func(status int, msg string) {
		prop.eligible = false
		prop.reverseEligible = false
		prop.reverseIneligibleReasons = appendUniqueStr(prop.reverseIneligibleReasons, msg)
		prop.blockingReasons = appendUniqueStr(prop.blockingReasons, msg)
		if prop.blockingStatus == 0 {
			prop.blockingStatus = status
		}
	}
	setParentBlock := func(status int, msg string) {
		prop.eligible = false
		prop.blockingReasons = appendUniqueStr(prop.blockingReasons, msg)
		if prop.blockingStatus == 0 {
			prop.blockingStatus = status
		}
	}

	// Validate core parent invariants BEFORE remaining-refundable / minimal-form / exceeds_remaining checks
	// so e.g. soft-deleted parent always yields 409 Conflict instead of 422 exceeds_remaining.
	if parent != nil {
		if parent.ID == rev.ID {
			setParentBlock(http.StatusUnprocessableEntity, "self_parent: parent_expense_id cannot equal reverse_expense_id")
		}
		if parent.DeletedAt.Valid {
			setParentBlock(http.StatusConflict, "parent_deleted: parent expense is soft-deleted")
		}
		if parent.Currency != st.currency {
			setParentBlock(http.StatusUnprocessableEntity, fmt.Sprintf("parent_currency_mismatch: parent expense currency %s does not match group primary currency %s", parent.Currency, st.currency))
		}
		if len(st.snapshotsByExpense[parent.ID]) > 0 {
			prop.warnings = appendUniqueStr(prop.warnings, "parent_already_settled: parent expense snapshots remain unchanged when refund is attached")
		}
		if revDate, ok1 := parseConvertISODate(rev.ExpenseDate); ok1 {
			if parentDate, ok2 := parseConvertISODate(parent.ExpenseDate); ok2 {
				diff := int(revDate.Sub(parentDate).Hours() / 24)
				prop.dayDiff = &diff
				if diff < 0 {
					prop.warnings = appendUniqueStr(prop.warnings, fmt.Sprintf(
						"parent_after_reverse: parent expense date %s is %d day(s) after reverse expense date %s",
						parent.ExpenseDate, -diff, rev.ExpenseDate,
					))
				}
			}
		}
	}

	nets := rc.nets
	var sumPos int64
	for _, v := range nets.posByUser {
		sumPos += v
	}

	switch len(nets.debtors) {
	case 0:
		setReverseBlock(http.StatusUnprocessableEntity, "zero_net: reverse expense has zero net transfer between members")
	case 1:
		qID := nets.debtors[0]
		debt := nets.debtMinor
		if sumPos != debt {
			setReverseBlock(http.StatusUnprocessableEntity, fmt.Sprintf("unbalanced_expense: sum of positive nets (%d) != debtor net (%d)", sumPos, debt))
		} else {
			prop.proposedReceivedByUserID = qID
			prop.proposedReceivedByName = st.members.Names[qID]

			standardCredited := make(map[string]int64, len(nets.posByUser)+1)
			for uid, v := range nets.posByUser {
				if v > 0 {
					standardCredited[uid] = v
				}
			}
			if qCredit := rev.AmountMinor - debt; qCredit > 0 {
				standardCredited[qID] = qCredit
			}
			minimalCredited := make(map[string]int64, len(nets.posByUser))
			for uid, v := range nets.posByUser {
				if v > 0 {
					minimalCredited[uid] = v
				}
			}
			minimalDiffers := debt > 0 && (debt != rev.AmountMinor || !mapsEqualPositive(minimalCredited, standardCredited))

			useMinimal := useMinimalForm
			hasParent := parent != nil
			var remaining int64
			if hasParent {
				remaining = st.remainingRefundableMinor(*parent)
				prop.parentRemainingMinor = remaining
				prop.minimalFormAvailable = minimalDiffers && debt <= remaining
				if rev.AmountMinor > remaining && debt <= remaining {
					prop.minimalFormRequired = true
					if !useMinimal {
						useMinimal = true
					}
				}
			} else {
				prop.minimalFormAvailable = minimalDiffers
			}

			if useMinimal {
				prop.usedMinimalForm = true
				prop.proposedAmountMinor = debt
				prop.proposedCreditedByUser = minimalCredited
				prop.proposedMode = ledger.RefundCustom
				prop.warnings = appendUniqueStr(prop.warnings, fmt.Sprintf(
					"used_minimal_form: converted using net transfer amount %s instead of gross expense amount %s",
					ledger.FormatMinorCurrency(debt, st.currency),
					ledger.FormatMinorCurrency(rev.AmountMinor, st.currency),
				))
			} else {
				prop.proposedAmountMinor = rev.AmountMinor
				prop.proposedCreditedByUser = standardCredited
				if hasParent {
					existingCount := len(st.activeRefundsByParent[parent.ID])
					prop.proposedMode = classifyRefundMode(
						rev.AmountMinor,
						standardCredited,
						*parent,
						st.owedByExpense[parent.ID],
						existingCount,
						st.members.Set,
					)
				} else {
					prop.proposedMode = ledger.RefundCustom
				}
			}

			if hasParent && prop.proposedAmountMinor > remaining {
				setParentBlock(http.StatusUnprocessableEntity, fmt.Sprintf(
					"exceeds_remaining: refund amount %s exceeds parent remaining refundable %s (net transfer debt is %s)",
					ledger.FormatMinorCurrency(prop.proposedAmountMinor, st.currency),
					ledger.FormatMinorCurrency(remaining, st.currency),
					ledger.FormatMinorCurrency(debt, st.currency),
				))
			}
		}
	default:
		debtorNames := make([]string, 0, len(nets.debtors))
		for _, uid := range nets.debtors {
			if name := strings.TrimSpace(st.members.Names[uid]); name != "" {
				debtorNames = append(debtorNames, name)
			} else {
				debtorNames = append(debtorNames, uid)
			}
		}
		setReverseBlock(http.StatusUnprocessableEntity, fmt.Sprintf(
			"multi_debtor: %d members have negative net balance (%s); multi-debtor reverse-expense conversion is not supported yet",
			len(nets.debtors), strings.Join(debtorNames, ", "),
		))
	}

	if parent == nil {
		prop.eligible = false
	}
	return prop
}

func validateConversionProposal(
	st *convertGroupState,
	rev sqlc.Expense,
	parent sqlc.Expense,
	useMinimalForm bool,
	noteOverride string,
) (conversionProposal, error) {
	if utf8.RuneCountInString(noteOverride) > maxRefundNoteRunes {
		return conversionProposal{}, huma.Error422UnprocessableEntity(fmt.Sprintf("note must be at most %d characters", maxRefundNoteRunes))
	}
	if rev.ID == parent.ID {
		return conversionProposal{}, huma.Error422UnprocessableEntity("parent_expense_id cannot equal expenseId")
	}
	prop := deriveConversionProposal(st, rev, &parent, useMinimalForm, noteOverride)
	if !prop.eligible {
		msg := strings.Join(prop.blockingReasons, "; ")
		if msg == "" {
			msg = "expense cannot be converted into a refund for the selected parent"
		}
		if prop.blockingStatus == http.StatusConflict {
			return conversionProposal{}, huma.Error409Conflict(msg)
		}
		return conversionProposal{}, huma.Error422UnprocessableEntity(msg)
	}
	if prop.proposedReceivedByUserID == "" || len(prop.proposedCreditedByUser) == 0 || prop.proposedAmountMinor <= 0 {
		return conversionProposal{}, huma.Error422UnprocessableEntity("could not derive valid refund proposal")
	}
	if prop.proposedAmountMinor > ledger.MaxLedgerAmountMinor {
		return conversionProposal{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund amount %d exceeds maximum %d", prop.proposedAmountMinor, ledger.MaxLedgerAmountMinor))
	}

	creditSum := new(big.Int)
	for uid, amt := range prop.proposedCreditedByUser {
		if _, ok := st.members.Set[uid]; !ok {
			return conversionProposal{}, huma.Error422UnprocessableEntity(fmt.Sprintf("credited user %q is not a member of this group", uid))
		}
		if amt < 0 {
			return conversionProposal{}, huma.Error422UnprocessableEntity(fmt.Sprintf("credit for user %q must be non-negative", uid))
		}
		creditSum.Add(creditSum, big.NewInt(amt))
	}
	if creditSum.Cmp(big.NewInt(prop.proposedAmountMinor)) != 0 {
		return conversionProposal{}, huma.Error422UnprocessableEntity("sum of credited splits does not equal refund amount")
	}

	var customInput map[string]int64
	if prop.proposedMode == ledger.RefundCustom {
		customInput = prop.proposedCreditedByUser
	}
	remaining := st.remainingRefundableMinor(parent)
	splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
		Mode:               prop.proposedMode,
		ParentAmountMinor:  parent.AmountMinor,
		ParentOwedByUser:   st.owedByExpense[parent.ID],
		AmountMinor:        prop.proposedAmountMinor,
		MaxRefundableMinor: &remaining,
		CustomCredits:      customInput,
		AllowedMembers:     st.members.Set,
	})
	if err != nil {
		return conversionProposal{}, huma.Error422UnprocessableEntity(fmt.Sprintf("refund split validation failed: %v", err))
	}
	if !mapsEqualPositive(splitRes.CreditedByUser, prop.proposedCreditedByUser) {
		return conversionProposal{}, huma.Error422UnprocessableEntity("derived credits do not match computed refund split result")
	}

	if prop.proposedMode == ledger.RefundFull && len(st.activeRefundsByParent[parent.ID]) > 0 {
		return conversionProposal{}, huma.Error409Conflict("cannot attach a full refund when parent expense already has active linked refunds")
	}

	// Strict per-user net balance identity: RefundUserNet(refund, u) == ExpenseUserNet(rev, u).
	domRev := st.expenseToLedger(rev)
	domRefund := ledger.Refund{
		AmountMinor:      prop.proposedAmountMinor,
		ReceivedByUserID: prop.proposedReceivedByUserID,
		Mode:             prop.proposedMode,
		Status:           ledger.RefundConfirmed,
		CreditedByUser:   prop.proposedCreditedByUser,
	}
	userSet := make(map[string]struct{}, len(st.members.IDs)+len(domRev.OwedByUser)+len(prop.proposedCreditedByUser)+2)
	for _, uid := range st.members.IDs {
		userSet[uid] = struct{}{}
	}
	userSet[rev.PaidByUserID] = struct{}{}
	userSet[prop.proposedReceivedByUserID] = struct{}{}
	for uid := range domRev.OwedByUser {
		userSet[uid] = struct{}{}
	}
	for uid := range prop.proposedCreditedByUser {
		userSet[uid] = struct{}{}
	}
	for uid := range userSet {
		if ledger.ExpenseUserNet(domRev, uid) != ledger.RefundUserNet(domRefund, uid) {
			return conversionProposal{}, huma.Error422UnprocessableEntity(fmt.Sprintf("conversion would alter net balance for user %s", uid))
		}
	}

	return prop, nil
}

func detectRefundKeywords(text string) []string {
	low := strings.ToLower(text)
	var hits []string
	for _, kw := range refundKeywordPatterns {
		if kw.re.MatchString(low) {
			hits = append(hits, kw.label)
		}
	}
	return hits
}

func stripRefundKeywords(text string) string {
	s := strings.ToLower(text)
	for _, kw := range refundKeywordPatterns {
		s = kw.re.ReplaceAllString(s, " ")
	}
	return strings.Join(strings.Fields(s), " ")
}

func matchTextForConvertExpense(e sqlc.Expense) string {
	p := strings.TrimSpace(e.Payee)
	d := strings.TrimSpace(e.Description)
	if p != "" && d != "" && !strings.EqualFold(p, d) {
		return p + " " + d
	}
	if p != "" {
		return p
	}
	return d
}

func strippedMerchantTokens(raw string) map[string]struct{} {
	norm := ledger.NormalizeMerchantForMatch(stripRefundKeywords(raw))
	fields := strings.Fields(norm)
	if len(fields) == 0 {
		return nil
	}
	filtered := make(map[string]struct{}, len(fields))
	all := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		all[f] = struct{}{}
		if _, stop := convertStopwords[f]; stop {
			continue
		}
		if len(f) == 1 {
			continue
		}
		filtered[f] = struct{}{}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return all
}

func convertTokenOverlap(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	for tok := range a {
		if _, ok := b[tok]; ok {
			shared++
		}
	}
	denom := min(len(a), len(b))
	return float64(shared) / float64(denom)
}

func buildConvertCandidates(
	st *convertGroupState,
	rev sqlc.Expense,
	rc reverseConversionContext,
	base conversionProposal,
	rawQuery string,
	oppositePayerOnly bool,
	limit int,
) []ConvertRefundCandidateDTO {
	revText := matchTextForConvertExpense(rev)
	revKWs := detectRefundKeywords(revText)
	hasKeyword := len(revKWs) > 0
	revTokens := strippedMerchantTokens(revText)
	revDate, revHasDate := parseConvertISODate(rev.ExpenseDate)
	nets := rc.nets
	singleDebtor := ""
	debtMinor := int64(0)
	if len(nets.debtors) == 1 {
		singleDebtor = nets.debtors[0]
		debtMinor = nets.debtMinor
	}

	queryTerms := strings.Fields(strings.ToLower(strings.TrimSpace(rawQuery)))

	type scoredCandidate struct {
		dto   ConvertRefundCandidateDTO
		score float64
	}
	scored := make([]scoredCandidate, 0)

	for _, parent := range st.expenses {
		if parent.ID == rev.ID || parent.DeletedAt.Valid {
			continue
		}
		if parent.Currency != st.currency || parent.Currency != rev.Currency {
			continue
		}
		remaining := st.remainingRefundableMinor(parent)
		if remaining <= 0 {
			continue
		}
		if oppositePayerOnly && parent.PaidByUserID == rev.PaidByUserID {
			continue
		}
		if len(queryTerms) > 0 && !candidateMatchesQuery(parent, st.members.Names[parent.PaidByUserID], remaining, st.currency, queryTerms) {
			continue
		}

		prop := deriveConversionProposalWithBase(st, rev, rc, &parent, false)
		parentText := matchTextForConvertExpense(parent)
		parentTokens := strippedMerchantTokens(parentText)
		parentKWs := detectRefundKeywords(parentText)
		overlap := convertTokenOverlap(revTokens, parentTokens)
		payerFlip := parent.PaidByUserID != rev.PaidByUserID
		exactAmount := rev.AmountMinor == parent.AmountMinor || (singleDebtor != "" && debtMinor == parent.AmountMinor)
		fitsStandard := rev.AmountMinor <= remaining
		fitsMinimal := singleDebtor != "" && debtMinor > 0 && debtMinor <= remaining

		parentDate, parentHasDate := parseConvertISODate(parent.ExpenseDate)
		dayDiff := 0
		hasDayDiff := revHasDate && parentHasDate
		if hasDayDiff {
			dayDiff = int(revDate.Sub(parentDate).Hours() / 24)
		}

		score := overlap * 100.0
		if exactAmount {
			score += 40.0
		}
		if parent.PaidByUserID == singleDebtor && singleDebtor != "" {
			score += 15.0
		} else if payerFlip {
			score += 10.0
		}
		if fitsStandard {
			score += 5.0
		} else if fitsMinimal {
			score += 2.0
		}
		if len(parentKWs) > 0 {
			score -= 25.0
		}
		if hasDayDiff {
			if dayDiff < 0 {
				score -= 10.0
				if dayDiff < ledger.RefundParentMinDays {
					score -= 15.0
				}
			}
			score -= math.Min(float64(convertAbsInt(dayDiff))*0.15, 20.0)
		}
		if !prop.eligible {
			score -= 30.0
		}

		warnings := append([]string(nil), prop.warnings...)
		if len(parentKWs) > 0 {
			warnings = appendUniqueStr(warnings, "parent_has_refund_keyword: candidate expense also contains refund keywords")
		}

		var signals []string
		if hasKeyword {
			signals = append(signals, "keyword: "+strings.Join(revKWs, ", "))
		}
		if payerFlip {
			signals = append(signals, "opposite_payer")
		}
		if exactAmount {
			signals = append(signals, "exact_amount")
		} else {
			signals = append(signals, "partial_amount")
		}
		if overlap > 0 {
			signals = append(signals, fmt.Sprintf("token_overlap=%.2f", math.Round(overlap*100)/100))
		}
		if hasDayDiff {
			signals = append(signals, fmt.Sprintf("day_diff=%d", dayDiff))
		}

		confidence := scoreConvertConfidence(hasKeyword, overlap, exactAmount, payerFlip, prop.eligible, dayDiff, hasDayDiff)

		ineligibleReason := ""
		if !prop.eligible && len(prop.blockingReasons) > 0 {
			ineligibleReason = prop.blockingReasons[0]
		} else if !base.reverseEligible && len(base.reverseIneligibleReasons) > 0 {
			ineligibleReason = base.reverseIneligibleReasons[0]
		}

		scored = append(scored, scoredCandidate{
			score: score,
			dto: ConvertRefundCandidateDTO{
				ExpenseID:                parent.ID,
				Payee:                    parent.Payee,
				Description:              parent.Description,
				Category:                 parent.Category,
				ExpenseDate:              parent.ExpenseDate,
				PaidByUserID:             parent.PaidByUserID,
				PaidByName:               st.members.Names[parent.PaidByUserID],
				AmountMinor:              parent.AmountMinor,
				RemainingRefundableMinor: remaining,
				Eligible:                 prop.eligible,
				IneligibleReason:         ineligibleReason,
				ProposedAmountMinor:      prop.proposedAmountMinor,
				ProposedMode:             string(prop.proposedMode),
				UsedMinimalForm:          prop.usedMinimalForm,
				Warnings:                 nonNilSlice(warnings),
				Confidence:               confidence,
				Signals:                  nonNilSlice(signals),
			},
		})
	}

	slices.SortFunc(scored, func(a, b scoredCandidate) int {
		if a.dto.Eligible != b.dto.Eligible {
			if a.dto.Eligible {
				return -1
			}
			return 1
		}
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if a.dto.ExpenseDate != b.dto.ExpenseDate {
			if a.dto.ExpenseDate > b.dto.ExpenseDate {
				return -1
			}
			return 1
		}
		return strings.Compare(a.dto.ExpenseID, b.dto.ExpenseID)
	})

	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]ConvertRefundCandidateDTO, len(scored))
	for i, s := range scored {
		out[i] = s.dto
	}
	return out
}

func candidateMatchesQuery(parent sqlc.Expense, paidByName string, remaining int64, currency string, terms []string) bool {
	amtFmt := ledger.FormatMinorCurrency(parent.AmountMinor, currency)
	remFmt := ledger.FormatMinorCurrency(remaining, currency)
	plainAmt := strings.NewReplacer("$", "", "€", "", "£", "", "¥", "", ",", "").Replace(amtFmt)
	plainRem := strings.NewReplacer("$", "", "€", "", "£", "", "¥", "", ",", "").Replace(remFmt)
	haystack := strings.ToLower(strings.Join([]string{
		parent.Payee,
		parent.Description,
		parent.Category,
		parent.ExpenseDate,
		paidByName,
		amtFmt,
		remFmt,
		plainAmt,
		plainRem,
	}, " "))
	for _, term := range terms {
		normTerm := strings.TrimPrefix(strings.ReplaceAll(term, ",", ""), "$")
		if !strings.Contains(haystack, term) && (normTerm == "" || !strings.Contains(haystack, normTerm)) {
			return false
		}
	}
	return true
}

func scoreConvertConfidence(hasKeyword bool, overlap float64, exactAmount, payerFlip, eligible bool, dayDiff int, hasDayDiff bool) string {
	if !eligible {
		return "none"
	}
	withinWindow := !hasDayDiff || dayDiff >= ledger.RefundParentMinDays
	if hasKeyword && withinWindow && (overlap >= 0.5 || (exactAmount && payerFlip)) {
		return "high"
	}
	if withinWindow && exactAmount && payerFlip && overlap >= 0.6 {
		return "medium"
	}
	if withinWindow && (overlap >= 0.4 || (exactAmount && payerFlip)) {
		return "medium"
	}
	if hasKeyword || overlap > 0 || (exactAmount && payerFlip) {
		return "low"
	}
	return "none"
}

func convertAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func computeConvertGroupBalances(st *convertGroupState) map[string]int64 {
	exps := make([]ledger.Expense, 0, len(st.expenses))
	for _, e := range st.expenses {
		exps = append(exps, st.expenseToLedger(e))
	}
	refs := make([]ledger.Refund, 0, len(st.refunds))
	for _, r := range st.refunds {
		dom := refundModelToDomain(r)
		dom.CreditedByUser = st.refundCreditedByID[r.ID]
		refs = append(refs, dom)
	}
	sts := make([]ledger.Settlement, 0, len(st.settlements))
	for _, s := range st.settlements {
		sts = append(sts, settlementModelToDomain(s))
	}
	return ledger.ComputeLifetimeBalancesWithRefunds(st.members.IDs, exps, refs, sts)
}

func queryCheckpointNetSums(ctx context.Context, conn *sql.Conn, groupID string) (map[convertCheckpointUserKey]int64, error) {
	sums := make(map[convertCheckpointUserKey]int64)
	rows, err := conn.QueryContext(ctx, `
		SELECT user_checkpoint_id, user_id, SUM(net_minor)
		FROM (
			SELECT es.user_checkpoint_id, es.user_id, es.user_net_minor AS net_minor
			FROM expense_user_snapshots es
			JOIN user_checkpoints uc ON uc.id = es.user_checkpoint_id
			WHERE uc.group_id = ?
			UNION ALL
			SELECT rs.user_checkpoint_id, rs.user_id, rs.user_net_minor AS net_minor
			FROM refund_user_snapshots rs
			JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
			WHERE uc.group_id = ?
		)
		GROUP BY user_checkpoint_id, user_id
	`, groupID, groupID)
	if err != nil {
		return nil, fmt.Errorf("query checkpoint net sums: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var k convertCheckpointUserKey
		var sum int64
		if err := rows.Scan(&k.checkpointID, &k.userID, &sum); err != nil {
			return nil, fmt.Errorf("scan checkpoint net sum: %w", err)
		}
		sums[k] = sum
	}
	return sums, rows.Err()
}

func queryGroupAdjustmentCount(ctx context.Context, conn *sql.Conn, groupID string) (int, error) {
	var cnt int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM adjustments WHERE group_id = ?`, groupID).Scan(&cnt); err != nil {
		return 0, fmt.Errorf("query adjustment count: %w", err)
	}
	return cnt, nil
}

func assertConvertBalancesEqual(before, after map[string]int64, currency string) error {
	keys := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}
	for k := range keys {
		bVal, bOK := before[k]
		aVal, aOK := after[k]
		if bOK != aOK || bVal != aVal {
			return fmt.Errorf("user %s balance changed: before=%s after=%s",
				k,
				ledger.FormatSignedMinorCurrency(bVal, currency),
				ledger.FormatSignedMinorCurrency(aVal, currency))
		}
	}
	return nil
}

func assertConvertCheckpointSumsEqual(before, after map[convertCheckpointUserKey]int64, currency string) error {
	keys := make(map[convertCheckpointUserKey]struct{}, len(before)+len(after))
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}
	for k := range keys {
		if before[k] != after[k] {
			return fmt.Errorf("checkpoint %s user %s net sum changed: before=%s after=%s",
				k.checkpointID, k.userID,
				ledger.FormatSignedMinorCurrency(before[k], currency),
				ledger.FormatSignedMinorCurrency(after[k], currency))
		}
	}
	return nil
}

func checkConvertForeignKeys(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("execute PRAGMA foreign_key_check: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var violations []string
	for rows.Next() {
		var tbl, parent string
		var rowID int64
		var fkIdx int
		if err := rows.Scan(&tbl, &rowID, &parent, &fkIdx); err != nil {
			return fmt.Errorf("scan foreign_key_check row: %w", err)
		}
		violations = append(violations, fmt.Sprintf("%s row %d -> %s (fk %d)", tbl, rowID, parent, fkIdx))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(violations) > 0 {
		return errors.New(strings.Join(violations, "; "))
	}
	return nil
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilInt64Map(in map[string]int64) map[string]int64 {
	if in == nil {
		return map[string]int64{}
	}
	return maps.Clone(in)
}
