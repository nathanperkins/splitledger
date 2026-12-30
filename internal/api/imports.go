package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	maxImportUploadBytes         = 10 << 20 // 10 MiB max statement file size
	maxSplitwiseUploadBytes      = 20 << 20 // 20 MiB max Splitwise JSON export size
	maxConcurrentImportParses    = 4
	maxImportParsesPerMin        = 20
	importRateWindow             = time.Minute
	maxActiveImportDraftsPerUser = 20
	maxImportFilenameBytes       = 120
	maxImportFormFieldBytes      = 32
)

// ImportSplitConfig stores optional per-row split overrides inside a private import draft.
type ImportSplitConfig struct {
	Participants []string           `json:"participants,omitempty"`
	ExactMinor   map[string]int64   `json:"exact_minor,omitempty"`
	Percents     map[string]float64 `json:"percents,omitempty"`
	Shares       map[string]float64 `json:"shares,omitempty"`
}

func (c ImportSplitConfig) isEmpty() bool {
	return len(c.Participants) == 0 && len(c.ExactMinor) == 0 && len(c.Percents) == 0 && len(c.Shares) == 0
}

func pruneImportSplitConfig(mode string, cfg ImportSplitConfig) ImportSplitConfig {
	switch mode {
	case "equal":
		return ImportSplitConfig{Participants: cfg.Participants}
	case "exact":
		return ImportSplitConfig{ExactMinor: cfg.ExactMinor}
	case "percent":
		return ImportSplitConfig{Percents: cfg.Percents}
	case "shares":
		return ImportSplitConfig{Shares: cfg.Shares}
	default:
		return ImportSplitConfig{}
	}
}

// ImportDraftRowDTO describes a single normalized candidate row inside a private import draft.
type ImportDraftRowDTO struct {
	ID                       string            `json:"id"`
	DraftID                  string            `json:"draft_id"`
	RowIndex                 int               `json:"row_index"`
	RowDate                  string            `json:"row_date"`
	Payee                    string            `json:"payee"`
	Description              string            `json:"description"`
	AmountMinor              int64             `json:"amount_minor"`
	Currency                 string            `json:"currency"`
	OriginalAmountMinor      *int64            `json:"original_amount_minor,omitempty"`
	OriginalCurrency         string            `json:"original_currency,omitempty"`
	FXRate                   string            `json:"fx_rate,omitempty"`
	FXRateDate               string            `json:"fx_rate_date,omitempty"`
	FXSource                 string            `json:"fx_source,omitempty"`
	IsRefund                 bool              `json:"is_refund"`
	IsSettlement             bool              `json:"is_settlement"`
	SettlementToUserID       string            `json:"settlement_to_user_id,omitempty"`
	SettlementMethod         string            `json:"settlement_method,omitempty"`
	Note                     string            `json:"note,omitempty"`
	Category                 string            `json:"category"`
	Tags                     []string          `json:"tags"`
	Metadata                 map[string]string `json:"metadata"`
	PaidByUserID             string            `json:"paid_by_user_id"`
	SplitMode                string            `json:"split_mode" enum:"default,equal,exact,percent,shares,personal"`
	SplitConfig              ImportSplitConfig `json:"split_config"`
	Fingerprint              string            `json:"fingerprint"`
	DuplicateOfExpenseID     string            `json:"duplicate_of_expense_id,omitempty"`
	DuplicateOfDescription   string            `json:"duplicate_of_description,omitempty"`
	DuplicateReason          string            `json:"duplicate_reason,omitempty"`
	DuplicateReasonLabel     string            `json:"duplicate_reason_label,omitempty"`
	ReplaceExisting          bool              `json:"replace_existing"`
	ReplaceExpenseID         string            `json:"replace_expense_id,omitempty"`
	ReplaceExpenseDesc       string            `json:"replace_expense_description,omitempty"`
	SuggestedParentExpenseID string            `json:"suggested_parent_expense_id,omitempty"`
	SuggestedParentDesc      string            `json:"suggested_parent_description,omitempty"`
	Selected                 bool              `json:"selected"`
	CommittedAt              string            `json:"committed_at,omitempty"`
	CommittedExpenseID       string            `json:"committed_expense_id,omitempty"`
	CommittedRefundID        string            `json:"committed_refund_id,omitempty"`
	CommittedSettlementID    string            `json:"committed_settlement_id,omitempty"`
}

// ImportDraftSummaryDTO summarizes a caller-owned import draft for list views.
type ImportDraftSummaryDTO struct {
	ID              string   `json:"id"`
	OwnerUserID     string   `json:"owner_user_id"`
	TargetGroupID   string   `json:"target_group_id"`
	Source          string   `json:"source" enum:"usaa,citi,usbank,bilt,splitwise,generic,pdf"`
	ParserMode      string   `json:"parser_mode" enum:"local_csv,local_pdf,gemini_pdf,mock_pdf,splitwise_json"`
	FilenameHint    string   `json:"filename_hint"`
	Warnings        []string `json:"warnings"`
	TotalRows       int      `json:"total_rows"`
	UncommittedRows int      `json:"uncommitted_rows"`
	CommittedRows   int      `json:"committed_rows"`
	SelectedRows    int      `json:"selected_rows"`
	DuplicateRows   int      `json:"duplicate_rows"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

// ImportDraftDTO returns full metadata and candidate rows for a private import draft.
type ImportDraftDTO struct {
	ID              string              `json:"id"`
	OwnerUserID     string              `json:"owner_user_id"`
	TargetGroupID   string              `json:"target_group_id"`
	Source          string              `json:"source" enum:"usaa,citi,usbank,bilt,splitwise,generic,pdf"`
	ParserMode      string              `json:"parser_mode" enum:"local_csv,local_pdf,gemini_pdf,mock_pdf,splitwise_json"`
	FilenameHint    string              `json:"filename_hint"`
	Warnings        []string            `json:"warnings"`
	TotalRows       int                 `json:"total_rows"`
	UncommittedRows int                 `json:"uncommitted_rows"`
	CommittedRows   int                 `json:"committed_rows"`
	SelectedRows    int                 `json:"selected_rows"`
	DuplicateRows   int                 `json:"duplicate_rows"`
	CreatedAt       string              `json:"created_at"`
	UpdatedAt       string              `json:"updated_at"`
	PendingStubs    []UserDTO           `json:"pending_stubs,omitempty"`
	Rows            []ImportDraftRowDTO `json:"rows"`
}

// CommitImportDraftResponse is returned after atomically committing selected draft rows.
type CommitImportDraftResponse struct {
	Draft                ImportDraftDTO     `json:"draft"`
	CommittedExpenses    []ExpenseDetailDTO `json:"committed_expenses"`
	ReplacedExpenses     []ExpenseDetailDTO `json:"replaced_expenses"`
	CommittedRefunds     []RefundDTO        `json:"committed_refunds"`
	CommittedSettlements []SettlementDTO    `json:"committed_settlements"`
	RemainingUncommitted int                `json:"remaining_uncommitted_count"`
	Cleared              bool               `json:"cleared"`
}

type listImportDraftsInput struct {
	GroupID        string `query:"group_id" maxLength:"128" doc:"Optional target group ID filter"`
	IncludeCleared bool   `query:"include_cleared" doc:"When true, includes fully committed drafts in addition to active drafts"`
}

type listImportDraftsOutput struct {
	Body struct {
		Drafts []ImportDraftSummaryDTO `json:"drafts"`
	}
}

type importDraftPathInput struct {
	DraftID string `path:"draftId" doc:"Import draft identifier"`
}

type importDraftRowPathInput struct {
	DraftID string `path:"draftId" doc:"Import draft identifier"`
	RowID   string `path:"rowId" doc:"Import draft row identifier"`
}

type patchImportDraftRowInput struct {
	DraftID string `path:"draftId" doc:"Import draft identifier"`
	RowID   string `path:"rowId" doc:"Import draft row identifier"`
	Body    struct {
		RowDate                  *string            `json:"row_date,omitempty" maxLength:"10" doc:"ISO transaction date (YYYY-MM-DD)"`
		Payee                    *string            `json:"payee,omitempty" maxLength:"120" doc:"Optional payee name (payee or description is required)"`
		Description              *string            `json:"description,omitempty" maxLength:"200" doc:"Optional expense description (payee or description is required)"`
		AmountMinor              *int64             `json:"amount_minor,omitempty" minimum:"1" doc:"Positive amount in minor units"`
		IsRefund                 *bool              `json:"is_refund,omitempty" doc:"Whether row represents a merchant refund/credit"`
		IsSettlement             *bool              `json:"is_settlement,omitempty" doc:"Whether row represents a settlement payment between members"`
		SettlementToUserID       *string            `json:"settlement_to_user_id,omitempty" maxLength:"128" doc:"Recipient user ID for settlement rows"`
		SettlementMethod         *string            `json:"settlement_method,omitempty" enum:"venmo,zelle,cash,bank" doc:"Payment method for settlement rows"`
		Note                     *string            `json:"note,omitempty" maxLength:"500" doc:"Optional note persisted as comment on expenses or note on settlements"`
		Category                 *string            `json:"category,omitempty" maxLength:"40" doc:"Exclusive category for this row"`
		Tags                     []string           `json:"tags,omitempty" maxItems:"20" doc:"Normalized category tags"`
		Metadata                 map[string]string  `json:"metadata,omitempty" doc:"Optional arbitrary key/value metadata (max 30 entries)"`
		PaidByUserID             *string            `json:"paid_by_user_id,omitempty" maxLength:"128" doc:"Group member user ID paying (or receiving refund)"`
		SplitMode                *string            `json:"split_mode,omitempty" enum:"default,equal,exact,percent,shares,personal" doc:"Split mode override or 'default' to inherit group default"`
		SplitConfig              *ImportSplitConfig `json:"split_config,omitempty" doc:"Per-row split configuration when split_mode is not 'default'"`
		ReplaceExisting          *bool              `json:"replace_existing,omitempty" doc:"When true, committing this expense row updates replace_expense_id in place instead of creating a new expense"`
		ReplaceExpenseID         *string            `json:"replace_expense_id,omitempty" maxLength:"128" doc:"Target existing expense ID to replace on commit (empty string clears)"`
		SuggestedParentExpenseID *string            `json:"suggested_parent_expense_id,omitempty" maxLength:"128" doc:"Linked parent expense ID for refund rows (empty string clears)"`
		Selected                 *bool              `json:"selected,omitempty" doc:"Whether row is selected for commit"`
	}
}

type importDraftOutput struct {
	Body ImportDraftDTO
}

type commitImportDraftOutput struct {
	Body CommitImportDraftResponse
}

func (s *server) registerImportRoutes(r *chi.Mux, humaAPI huma.API) {
	// Multipart uploads registered directly on Chi (matching receipts.go) for streaming
	// MaxBytesReader enforcement and strict in-memory zero-retention processing.
	r.Post("/api/groups/{groupId}/imports/parse", s.handleParseStatementImport)
	r.Post("/api/groups/{groupId}/imports/splitwise/inspect", s.handleInspectSplitwiseImport)
	r.Post("/api/groups/{groupId}/imports/splitwise/parse", s.handleParseSplitwiseImport)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-import-drafts",
		Method:      http.MethodGet,
		Path:        "/api/import-drafts",
		Summary:     "List private import drafts",
		Description: "Returns only the authenticated caller's private statement import drafts with summary counts (active drafts by default).",
		Tags:        []string{"Imports"},
	}, s.handleListImportDrafts)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-import-draft",
		Method:      http.MethodGet,
		Path:        "/api/import-drafts/{draftId}",
		Summary:     "Get private import draft",
		Description: "Returns a single caller-owned statement import draft and its candidate rows. Strictly 403 Forbidden for any other user.",
		Tags:        []string{"Imports"},
	}, s.handleGetImportDraft)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-import-draft-row",
		Method:      http.MethodPatch,
		Path:        "/api/import-drafts/{draftId}/rows/{rowId}",
		Summary:     "Edit draft row",
		Description: "Updates fields on an uncommitted row inside a caller-owned import draft and refreshes fingerprint and duplicate/refund suggestions.",
		Tags:        []string{"Imports"},
	}, s.handleUpdateImportDraftRow)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-import-draft-row",
		Method:      http.MethodDelete,
		Path:        "/api/import-drafts/{draftId}/rows/{rowId}",
		Summary:     "Discard draft row",
		Description: "Deletes an uncommitted row from a caller-owned import draft.",
		Tags:        []string{"Imports"},
	}, s.handleDeleteImportDraftRow)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "commit-import-draft",
		Method:      http.MethodPost,
		Path:        "/api/import-drafts/{draftId}/commit",
		Summary:     "Commit selected draft rows",
		Description: "Atomically commits all selected uncommitted rows into group expenses and confirmed proportional linked refunds.",
		Tags:        []string{"Imports"},
	}, s.handleCommitImportDraft)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-import-draft",
		Method:      http.MethodDelete,
		Path:        "/api/import-drafts/{draftId}",
		Summary:     "Discard import draft",
		Description: "Deletes a caller-owned import draft and cascades all of its rows.",
		Tags:        []string{"Imports"},
	}, s.handleDeleteImportDraft)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-import-batch-items",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/import-batches/{draftId}/items",
		Summary:     "List committed import batch items",
		Description: "Returns a paginated list of committed rows for an import batch belonging to the group, joined with live entity status.",
		Tags:        []string{"Imports"},
	}, s.handleListImportBatchItems)
}

func parseImportSplitConfig(raw string) ImportSplitConfig {
	var cfg ImportSplitConfig
	if strings.TrimSpace(raw) == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	if len(cfg.ExactMinor) == 0 {
		// Legacy read fallback for split_config_json blobs written before migration 014.
		var legacy struct {
			ExactCents map[string]int64 `json:"exact_cents"`
		}
		if err := json.Unmarshal([]byte(raw), &legacy); err == nil && len(legacy.ExactCents) > 0 {
			cfg.ExactMinor = legacy.ExactCents
		}
	}
	return cfg
}

func (s *server) handleListImportDrafts(ctx context.Context, in *listImportDraftsInput) (*listImportDraftsOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	includeCleared := int64(0)
	if in.IncludeCleared {
		includeCleared = 1
	}

	rows, err := s.deps.Queries.ListImportDraftsWithCountsForOwner(ctx, sqlc.ListImportDraftsWithCountsForOwnerParams{
		OwnerUserID:    caller.ID,
		GroupID:        strings.TrimSpace(in.GroupID),
		IncludeCleared: includeCleared,
	})
	if err != nil {
		log.Printf("list import drafts failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list import drafts")
	}

	drafts := make([]ImportDraftSummaryDTO, 0, len(rows))
	for _, d := range rows {
		warnings := parseStringSliceJSON(d.WarningsJson)
		if warnings == nil {
			warnings = []string{}
		}
		drafts = append(drafts, ImportDraftSummaryDTO{
			ID:              d.ID,
			OwnerUserID:     d.OwnerUserID,
			TargetGroupID:   d.TargetGroupID,
			Source:          d.Source,
			ParserMode:      d.ParserMode,
			FilenameHint:    d.FilenameHint,
			Warnings:        warnings,
			TotalRows:       int(d.TotalRows),
			UncommittedRows: int(d.UncommittedRows),
			CommittedRows:   int(d.CommittedRows),
			SelectedRows:    int(d.SelectedRows),
			DuplicateRows:   int(d.DuplicateRows),
			CreatedAt:       d.CreatedAt,
			UpdatedAt:       d.UpdatedAt,
		})
	}
	out := &listImportDraftsOutput{}
	out.Body.Drafts = drafts
	return out, nil
}

func (s *server) handleGetImportDraft(ctx context.Context, in *importDraftPathInput) (*importDraftOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	var dto ImportDraftDTO
	err := s.runReadTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		// Only enrich with live group descriptions if caller is still a member of target_group_id.
		isMember, txErr := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
			GroupID: draft.TargetGroupID,
			UserID:  caller.ID,
		})
		if txErr != nil {
			return txErr
		}
		var (
			activeExps   []sqlc.Expense
			pendingStubs []UserDTO
		)
		if isMember {
			activeExps, txErr = q.ListGroupActiveExpenses(ctx, draft.TargetGroupID)
			if txErr != nil {
				return txErr
			}
			pendingStubs, txErr = loadDraftPendingStubsTx(ctx, q, draft.TargetGroupID, draft.ID)
			if txErr != nil {
				return txErr
			}
		}
		dto = buildImportDraftDTO(draft, rows, activeExps)
		dto.PendingStubs = pendingStubs
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "get import draft failed", "failed to load import draft")
	}
	return &importDraftOutput{Body: dto}, nil
}

func (s *server) handleDeleteImportDraft(ctx context.Context, in *importDraftPathInput) (*okOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		draft, txErr := loadOwnedImportDraftTx(ctx, q, in.DraftID, caller.ID)
		if txErr != nil {
			return txErr
		}
		rows, txErr := q.ListImportDraftRows(ctx, draft.ID)
		if txErr != nil {
			return txErr
		}
		stubIDs, txErr := loadDraftStubIDsFromRowsTx(ctx, q, rows)
		if txErr != nil {
			return txErr
		}
		// Intentionally allow owners who were removed from target_group_id to discard stale drafts.
		if txErr := q.DeleteImportDraft(ctx, draft.ID); txErr != nil {
			return txErr
		}
		if len(stubIDs) > 0 {
			return q.DeleteOrphanStubUsers(ctx, stubIDs)
		}
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "delete import draft failed", "failed to discard import draft")
	}
	out := &okOutput{}
	out.Body.OK = true
	return out, nil
}

func loadOwnedImportDraftTx(ctx context.Context, q *sqlc.Queries, draftID, callerID string) (sqlc.ImportDraft, error) {
	draft, err := q.GetImportDraftByID(ctx, strings.TrimSpace(draftID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlc.ImportDraft{}, huma.Error404NotFound("import draft not found")
		}
		return sqlc.ImportDraft{}, err
	}
	// Strictly private to owner_user_id — even same-group partners receive 403 Forbidden.
	if draft.OwnerUserID != callerID {
		return sqlc.ImportDraft{}, huma.Error403Forbidden("import draft is private to its owner")
	}
	return draft, nil
}
