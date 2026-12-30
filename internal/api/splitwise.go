package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/statement"
)

const (
	maxSplitwiseMappingJSONBytes = 256 << 10 // 256 KiB cap on member_mappings_json / friend_user_ids_json
	splitwiseStubPlaceholderPref = "__sw_stub_:"
	maxStubNameRunes             = 120
)

func sanitizeStubName(raw string) string {
	valid := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(len(valid))
	runes := 0
	for _, r := range valid {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		runes++
		if runes >= maxStubNameRunes {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// SplitwiseInspectResponse describes a Splitwise JSON export plus target-group mapping suggestions.
type SplitwiseInspectResponse struct {
	CurrentUser           *statement.SplitwiseMemberInfo    `json:"current_user,omitempty"`
	Groups                []statement.SplitwiseGroupSummary `json:"groups"`
	SuggestedMemberMap    map[string]string                 `json:"suggested_member_map"`
	TargetGroupCurrency   string                            `json:"target_group_currency"`
	TargetGroupHasHistory bool                              `json:"target_group_has_history"`
	ActiveExpenseCount    int                               `json:"active_expense_count"`
	SettlementCount       int                               `json:"settlement_count"`
	CheckpointCount       int                               `json:"checkpoint_count"`
}

// SplitwiseMemberMappingAction describes how one Splitwise user maps into SplitLedger.
type SplitwiseMemberMappingAction struct {
	Action string `json:"action"` // "map", "create_stub", or "skip"
	UserID string `json:"user_id,omitempty"`
	Name   string `json:"name,omitempty"`
}

// SplitwiseBalancePreview summarizes pre-cutoff balances, expected net balances, and skip counts.
type SplitwiseBalancePreview struct {
	Currency                   string                       `json:"currency"`
	PreCutoffBalances          map[string]int64             `json:"pre_cutoff_balances"`
	ExpectedPostImportBalances map[string]int64             `json:"expected_post_import_balances"`
	OpeningBalanceRowCount     int                          `json:"opening_balance_row_count"`
	Skipped                    statement.SplitwiseSkipStats `json:"skipped"`
	CreatedStubUserIDs         []string                     `json:"created_stub_user_ids"`
	MemberNames                map[string]string            `json:"member_names"`
}

// SplitwiseParseResponse wraps the created private draft and balance reconciliation preview.
type SplitwiseParseResponse struct {
	Draft          ImportDraftDTO          `json:"draft"`
	BalancePreview SplitwiseBalancePreview `json:"balance_preview"`
}

func (s *server) readSplitwiseMultipartFile(w http.ResponseWriter, r *http.Request) ([]byte, string, map[string]string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSplitwiseUploadBytes+maxMultipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", nil, huma.Error400BadRequest(`expected multipart/form-data upload with a "file" field`)
	}

	var (
		data         []byte
		filenameHint string
		foundFile    bool
		fields       = make(map[string]string)
	)
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			clear(data)
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				return nil, "", nil, huma.Error413RequestEntityTooLarge("Splitwise JSON file exceeds 20 MiB limit")
			}
			return nil, "", nil, huma.Error400BadRequest("malformed multipart upload")
		}

		formName := part.FormName()
		if formName == "file" {
			if foundFile {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				continue
			}
			if rawName := part.FileName(); rawName != "" {
				filenameHint = sanitizeFilenameHint(rawName)
			}
			buf, readErr := io.ReadAll(io.LimitReader(part, maxSplitwiseUploadBytes+1))
			_ = part.Close()
			if readErr != nil {
				clear(buf)
				clear(data)
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					return nil, "", nil, huma.Error413RequestEntityTooLarge("Splitwise JSON file exceeds 20 MiB limit")
				}
				return nil, "", nil, huma.Error400BadRequest("failed to read uploaded file")
			}
			if len(buf) > maxSplitwiseUploadBytes {
				clear(buf)
				clear(data)
				return nil, "", nil, huma.Error413RequestEntityTooLarge("Splitwise JSON file exceeds 20 MiB limit")
			}
			data = buf
			foundFile = true
			continue
		}

		limit := maxImportFormFieldBytes
		if formName == "member_mappings_json" || formName == "friend_user_ids_json" {
			limit = maxSplitwiseMappingJSONBytes
		}
		valBytes, readErr := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		_ = part.Close()
		if readErr != nil || len(valBytes) > limit {
			clear(data)
			return nil, "", nil, huma.Error400BadRequest(fmt.Sprintf("invalid %s field", formName))
		}
		fields[formName] = strings.TrimSpace(string(valBytes))
	}

	if !foundFile {
		return nil, "", nil, huma.Error400BadRequest(`missing multipart file field "file"`)
	}
	if len(data) == 0 {
		return nil, "", nil, huma.Error422UnprocessableEntity("uploaded file is empty")
	}
	return data, filenameHint, fields, nil
}

func (s *server) authorizeSplitwiseUpload(w http.ResponseWriter, r *http.Request, authErrMsg, rateLimitMsg string) (*sqlc.User, sqlc.Group, []byte, string, map[string]string, func(), bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeProblemError(w, http.StatusUnauthorized, "authentication required")
		return nil, sqlc.Group{}, nil, "", nil, nil, false
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "database unavailable")
		return nil, sqlc.Group{}, nil, "", nil, nil, false
	}
	groupID := strings.TrimSpace(chi.URLParam(r, "groupId"))
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeImportStatusError(w, err, authErrMsg)
		return nil, sqlc.Group{}, nil, "", nil, nil, false
	}
	if allowed, retrySec := s.importLimiter.allow(user.ID); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, rateLimitMsg)
		return nil, sqlc.Group{}, nil, "", nil, nil, false
	}
	release := func() {}
	if s.importSem != nil {
		select {
		case s.importSem <- struct{}{}:
			release = func() { <-s.importSem }
		default:
			w.Header().Set("Retry-After", "1")
			writeProblemError(w, http.StatusServiceUnavailable, "statement parser is busy; please retry shortly")
			return nil, sqlc.Group{}, nil, "", nil, nil, false
		}
	}
	data, filenameHint, fields, err := s.readSplitwiseMultipartFile(w, r)
	if err != nil {
		clear(data)
		release()
		writeImportStatusError(w, err, "failed to read Splitwise upload")
		return nil, sqlc.Group{}, nil, "", nil, nil, false
	}
	return user, group, data, filenameHint, fields, release, true
}

func (s *server) handleInspectSplitwiseImport(w http.ResponseWriter, r *http.Request) {
	_, group, data, _, _, release, ok := s.authorizeSplitwiseUpload(
		w, r, "failed to authorize Splitwise inspect", "rate limit exceeded: please wait before inspecting more files",
	)
	if !ok {
		return
	}
	defer release()
	defer func() { clear(data) }()

	inspected, err := statement.InspectSplitwiseJSON(data)
	if err != nil {
		writeProblemError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	var resp SplitwiseInspectResponse
	err = s.runReadTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		_, grp, txErr := s.requireGroupMemberTx(ctx, q, group.ID)
		if txErr != nil {
			return txErr
		}
		members, txErr := loadGroupMembersData(ctx, q, grp.ID)
		if txErr != nil {
			return txErr
		}
		activeExps, txErr := q.ListGroupActiveExpenses(ctx, grp.ID)
		if txErr != nil {
			return txErr
		}
		sts, txErr := q.ListGroupSettlements(ctx, grp.ID)
		if txErr != nil {
			return txErr
		}
		cps, txErr := q.ListGroupCheckpoints(ctx, grp.ID)
		if txErr != nil {
			return txErr
		}

		// Build suggested_member_map: case-insensitive email match first, then unique name match
		// strictly against active non-stub group members.
		emailToID := make(map[string]string)
		nameMatches := make(map[string][]string)
		for _, uid := range members.IDs {
			m := members.ByID[uid]
			if m.IsStub == 1 {
				continue
			}
			if em := strings.ToLower(strings.TrimSpace(m.Email)); em != "" {
				emailToID[em] = m.ID
			}
			if nm := strings.ToLower(strings.TrimSpace(m.Name)); nm != "" {
				nameMatches[nm] = append(nameMatches[nm], m.ID)
			}
		}

		seenSW := make(map[int64]statement.SplitwiseMemberInfo)
		if inspected.CurrentUser != nil {
			seenSW[inspected.CurrentUser.SplitwiseUserID] = *inspected.CurrentUser
		}
		for _, g := range inspected.Groups {
			for _, m := range g.Members {
				if _, ok := seenSW[m.SplitwiseUserID]; !ok {
					seenSW[m.SplitwiseUserID] = m
				}
			}
		}

		suggested := make(map[string]string)
		for swID, info := range seenSW {
			key := strconv.FormatInt(swID, 10)
			if em := strings.ToLower(strings.TrimSpace(info.Email)); em != "" {
				if uid, ok := emailToID[em]; ok {
					suggested[key] = uid
					continue
				}
			}
			if nm := strings.ToLower(strings.TrimSpace(info.Name)); nm != "" {
				if ids := nameMatches[nm]; len(ids) == 1 {
					suggested[key] = ids[0]
				}
			}
		}

		grpCurr := strings.TrimSpace(grp.Currency)
		if grpCurr == "" {
			grpCurr = ledger.DefaultCurrency
		}
		resp = SplitwiseInspectResponse{
			CurrentUser:           inspected.CurrentUser,
			Groups:                inspected.Groups,
			SuggestedMemberMap:    suggested,
			TargetGroupCurrency:   grpCurr,
			ActiveExpenseCount:    len(activeExps),
			SettlementCount:       len(sts),
			CheckpointCount:       len(cps),
			TargetGroupHasHistory: len(activeExps) > 0 || len(sts) > 0 || len(cps) > 0,
		}
		return nil
	})
	if err != nil {
		writeImportStatusError(w, err, "failed to inspect Splitwise export")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("encode Splitwise inspect response failed: %s", truncateForLog(err.Error()))
	}
}

func parseOptionalBoolField(raw string, defaultVal bool, name string) (bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultVal, nil
	}
	v, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false, huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be a boolean", name))
	}
	return v, nil
}

type splitwiseImportOptions struct {
	swGroupID              int64
	friendUserIDs          []int64
	dateFrom               string
	dateTo                 string
	includeSettlements     bool
	includeOpeningBalance  bool
	tempMemberMap          map[int64]string
	excludedUsers          map[int64]bool
	stubNamesByPlaceholder map[string]string
	mapTargets             map[int64]string
}

type splitwiseSettlementDupKey struct {
	from   string
	to     string
	amount int64
	date   string
}

type splitwiseDraftRowContext struct {
	targetCurrency         string
	resolveUserID          func(string) string
	existingSettlementKeys map[splitwiseSettlementDupKey]bool
	merchantHistory        map[string][]string
	categoryHistory        map[string]string
	groupCats              []string
	existing               []ledger.DuplicateExisting
}

func parseSplitwiseImportOptions(fields map[string]string) (splitwiseImportOptions, error) {
	swGroupIDStr := strings.TrimSpace(fields["splitwise_group_id"])
	if swGroupIDStr == "" {
		return splitwiseImportOptions{}, huma.Error422UnprocessableEntity("splitwise_group_id is required")
	}
	swGroupID, err := strconv.ParseInt(swGroupIDStr, 10, 64)
	if err != nil || swGroupID < 0 {
		return splitwiseImportOptions{}, huma.Error422UnprocessableEntity("splitwise_group_id must be a non-negative integer")
	}
	var friendUserIDs []int64
	if rawFriends := strings.TrimSpace(fields["friend_user_ids_json"]); rawFriends != "" {
		if err := json.Unmarshal([]byte(rawFriends), &friendUserIDs); err != nil {
			return splitwiseImportOptions{}, huma.Error422UnprocessableEntity("friend_user_ids_json must be a JSON array of integer IDs")
		}
	}
	rawMappings := make(map[string]SplitwiseMemberMappingAction)
	if rawMapStr := strings.TrimSpace(fields["member_mappings_json"]); rawMapStr != "" {
		if err := json.Unmarshal([]byte(rawMapStr), &rawMappings); err != nil {
			return splitwiseImportOptions{}, huma.Error422UnprocessableEntity("member_mappings_json must be a JSON object")
		}
	}
	includeSettlements, err := parseOptionalBoolField(fields["include_settlements"], true, "include_settlements")
	if err != nil {
		return splitwiseImportOptions{}, err
	}
	includeOpeningBalance, err := parseOptionalBoolField(fields["include_opening_balance"], true, "include_opening_balance")
	if err != nil {
		return splitwiseImportOptions{}, err
	}
	dateFrom := strings.TrimSpace(fields["date_from"])
	if dateFrom != "" {
		validated, vErr := validateISODate(dateFrom)
		if vErr != nil {
			return splitwiseImportOptions{}, huma.Error422UnprocessableEntity("invalid date_from: " + vErr.Error())
		}
		dateFrom = validated
	}
	dateTo := strings.TrimSpace(fields["date_to"])
	if dateTo != "" {
		validated, vErr := validateISODate(dateTo)
		if vErr != nil {
			return splitwiseImportOptions{}, huma.Error422UnprocessableEntity("invalid date_to: " + vErr.Error())
		}
		dateTo = validated
	}

	opts := splitwiseImportOptions{
		swGroupID: swGroupID, friendUserIDs: friendUserIDs,
		dateFrom: dateFrom, dateTo: dateTo,
		includeSettlements: includeSettlements, includeOpeningBalance: includeOpeningBalance,
		tempMemberMap: make(map[int64]string), excludedUsers: make(map[int64]bool),
		stubNamesByPlaceholder: make(map[string]string), mapTargets: make(map[int64]string),
	}
	// Use placeholders for create_stub so we never create orphan stub rows on parse failure or zero in-scope rows.
	for swIDStr, action := range rawMappings {
		swID, pErr := strconv.ParseInt(strings.TrimSpace(swIDStr), 10, 64)
		if pErr != nil || swID <= 0 {
			return splitwiseImportOptions{}, huma.Error422UnprocessableEntity(fmt.Sprintf("invalid Splitwise user id %q in member_mappings_json", swIDStr))
		}
		switch strings.ToLower(strings.TrimSpace(action.Action)) {
		case "map":
			uid := strings.TrimSpace(action.UserID)
			if uid == "" {
				return splitwiseImportOptions{}, huma.Error422UnprocessableEntity(fmt.Sprintf("member mapping for Splitwise user %d requires user_id", swID))
			}
			opts.tempMemberMap[swID] = uid
			opts.mapTargets[swID] = uid
		case "create_stub":
			name := sanitizeStubName(action.Name)
			if name == "" {
				return splitwiseImportOptions{}, huma.Error422UnprocessableEntity(fmt.Sprintf("placeholder name is required for Splitwise user %d", swID))
			}
			placeholder := splitwiseStubPlaceholderPref + strconv.FormatInt(swID, 10)
			opts.tempMemberMap[swID] = placeholder
			opts.stubNamesByPlaceholder[placeholder] = name
		case "skip":
			opts.excludedUsers[swID] = true
		default:
			return splitwiseImportOptions{}, huma.Error422UnprocessableEntity(fmt.Sprintf("invalid mapping action %q for Splitwise user %d", action.Action, swID))
		}
	}
	return opts, nil
}

func (s *server) parseSplitwiseJSONWithFX(ctx context.Context, userID string, data []byte, opts splitwiseImportOptions, targetCurrency string) (statement.SplitwiseParseResult, int, int, string) {
	type fxCacheKey struct{ base, quote, date string }
	type fxCacheVal struct{ rate, effDate, source string }
	fxMemo := make(map[fxCacheKey]fxCacheVal)
	var (
		fxUnavailableErr bool
		fxUpstreamErr    bool
		fxRateLimitErr   *fx.RateLimitError
	)
	fxResolver := func(baseCurrency, quoteCurrency, dateISO string) (string, string, string, error) {
		if baseCurrency == quoteCurrency {
			return "1", dateISO, "", nil
		}
		key := fxCacheKey{base: baseCurrency, quote: quoteCurrency, date: dateISO}
		if cached, ok := fxMemo[key]; ok {
			return cached.rate, cached.effDate, cached.source, nil
		}
		if s.deps.FXService == nil {
			fxUnavailableErr = true
			return "", "", "", errors.New("FX rate service unavailable")
		}
		rate, fxErr := s.getFXRateLimited(ctx, userID, baseCurrency, quoteCurrency, dateISO)
		if fxErr != nil {
			var rlErr *fx.RateLimitError
			if errors.As(fxErr, &rlErr) {
				fxRateLimitErr = rlErr
				return "", "", "", fxErr
			}
			if errors.Is(fxErr, fx.ErrRateLimited) {
				fxRateLimitErr = &fx.RateLimitError{RetryAfterSec: 1, Message: fxErr.Error()}
				return "", "", "", fxErr
			}
			fxUpstreamErr = true
			log.Printf("splitwise import fx rate %s/%s on %s failed: %s", baseCurrency, quoteCurrency, dateISO, truncateForLog(fxErr.Error()))
			return "", "", "", errors.New("failed to fetch exchange rate")
		}
		if rate.Source != "manual" && rate.Source != "frankfurter_v2" {
			fxUpstreamErr = true
			return "", "", "", fmt.Errorf("unexpected exchange rate source %q", rate.Source)
		}
		val := fxCacheVal{rate: rate.RateText, effDate: rate.EffectiveDate, source: rate.Source}
		fxMemo[key] = val
		return val.rate, val.effDate, val.source, nil
	}

	parsed, err := statement.ParseSplitwiseJSON(data, statement.SplitwiseParseOptions{
		SplitwiseGroupID: opts.swGroupID, FriendUserIDs: opts.friendUserIDs,
		DateFrom: opts.dateFrom, DateTo: opts.dateTo,
		IncludeSettlements: opts.includeSettlements, IncludeOpeningBalance: opts.includeOpeningBalance,
		MemberMap: opts.tempMemberMap, ExcludedUserIDs: opts.excludedUsers,
		TargetCurrency: targetCurrency, FXResolver: fxResolver,
	})
	if err == nil {
		return parsed, 0, 0, ""
	}
	if fxUnavailableErr {
		return statement.SplitwiseParseResult{}, http.StatusServiceUnavailable, 0, "FX rate service unavailable"
	}
	if fxRateLimitErr != nil {
		return statement.SplitwiseParseResult{}, http.StatusTooManyRequests, fxRateLimitErr.RetryAfterSec, fxRateLimitErr.Error()
	}
	if fxUpstreamErr {
		return statement.SplitwiseParseResult{}, http.StatusBadGateway, 0, "failed to fetch exchange rate for Splitwise import"
	}
	return statement.SplitwiseParseResult{}, http.StatusUnprocessableEntity, 0, err.Error()
}

// createSplitwiseStubUsersTx creates stub user rows ONLY for placeholder IDs referenced by parsed rows.
// They are intentionally NOT added to group_members until the draft is committed.
func createSplitwiseStubUsersTx(ctx context.Context, q *sqlc.Queries, rows []statement.ParsedRow, stubNamesByPlaceholder map[string]string, now string) (map[string]string, map[string]string, []string, error) {
	referenced := make(map[string]bool)
	for _, row := range rows {
		if strings.HasPrefix(row.PaidByUserID, splitwiseStubPlaceholderPref) {
			referenced[row.PaidByUserID] = true
		}
		if strings.HasPrefix(row.SettlementToUserID, splitwiseStubPlaceholderPref) {
			referenced[row.SettlementToUserID] = true
		}
		for uid := range row.ExactMinor {
			if strings.HasPrefix(uid, splitwiseStubPlaceholderPref) {
				referenced[uid] = true
			}
		}
	}
	stubKeys := make([]string, 0, len(referenced))
	for ph := range referenced {
		stubKeys = append(stubKeys, ph)
	}
	slices.Sort(stubKeys)
	placeholderToReal := make(map[string]string, len(stubKeys))
	stubNames := make(map[string]string, len(stubKeys))
	createdStubIDs := make([]string, 0, len(stubKeys))
	for _, ph := range stubKeys {
		stubID := db.NewID()
		stubUser, err := q.CreateStubUser(ctx, sqlc.CreateStubUserParams{
			ID: stubID, Email: fmt.Sprintf("stub+%s@stub.splitledger.local", stubID),
			Name: stubNamesByPlaceholder[ph], CreatedAt: now,
		})
		if err != nil {
			return nil, nil, nil, err
		}
		placeholderToReal[ph] = stubUser.ID
		createdStubIDs = append(createdStubIDs, stubUser.ID)
		stubNames[stubUser.ID] = stubUser.Name
	}
	return placeholderToReal, stubNames, createdStubIDs, nil
}

func insertSplitwiseDraftRowTx(ctx context.Context, q *sqlc.Queries, draftID string, idx int, row statement.ParsedRow, rc splitwiseDraftRowContext) (sqlc.ImportDraftRow, error) {
	paidBy := rc.resolveUserID(row.PaidByUserID)
	meta := row.Metadata
	if meta == nil {
		meta = map[string]string{}
	}
	var (
		isSettlementInt  int64
		settlementToNull sql.NullString
		settlementMethod string
		splitMode        = "default"
		splitCfgJSON     = "{}"
		rowCategory      = ledger.DefaultFallbackCategory
		normTags         []string
		dupExpID         sql.NullString
		dupReason        string
		selectedInt      int64 = 1
		fp               string
	)
	if row.IsSettlement {
		isSettlementInt = 1
		toID := rc.resolveUserID(row.SettlementToUserID)
		settlementToNull = sql.NullString{String: toID, Valid: true}
		settlementMethod = firstNonEmpty(row.SettlementMethod, "bank")
		fp = ledger.ExpenseFingerprint(row.Date, row.AmountMinor, fmt.Sprintf("settlement:%s:%s:%s", paidBy, toID, settlementMethod))
		if rc.existingSettlementKeys[splitwiseSettlementDupKey{from: paidBy, to: toID, amount: row.AmountMinor, date: row.Date}] {
			dupReason, selectedInt = duplicateReasonExistingSettlement, 0
		}
		normTags = []string{}
	} else {
		fp = ledger.ExpenseFingerprint(row.Date, row.AmountMinor, row.Description)
		if row.SplitMode == string(ledger.SplitExact) && len(row.ExactMinor) > 0 {
			splitMode = string(ledger.SplitExact)
			resolvedExact := make(map[string]int64, len(row.ExactMinor))
			for uid, amt := range row.ExactMinor {
				resolvedExact[rc.resolveUserID(uid)] += amt
			}
			splitCfgJSON = marshalJSONString(ImportSplitConfig{ExactMinor: resolvedExact}, "{}")
		}
		histTags, _ := ledger.SuggestTags(row.Description, rc.merchantHistory)
		allTags := ledger.NormalizeTags(histTags)
		rowCategory = ""
		if hint := strings.TrimSpace(row.CategoryHint); hint != "" {
			if resolved, rErr := ledger.ResolveCategory(hint, rc.groupCats); rErr == nil {
				rowCategory = resolved
			}
		}
		if rowCategory == "" {
			rowCategory, _ = ledger.SuggestCategory(row.Description, allTags, rc.categoryHistory, rc.groupCats)
		}
		normTags = ledger.FilterCategoryDuplicateTags(allTags, rowCategory)
		if len(normTags) > statement.MaxSuggestedTagsPerRow {
			normTags = normTags[:statement.MaxSuggestedTagsPerRow]
		}
		if normTags == nil {
			normTags = []string{}
		}
		matches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
			Description: row.Description, ExpenseDate: row.Date, AmountMinor: row.AmountMinor, Fingerprint: fp,
		}, rc.existing)
		if len(matches) > 0 {
			dupExpID = sql.NullString{String: matches[0].ExpenseID, Valid: true}
			dupReason, selectedInt = matches[0].Reason, 0
		}
	}

	rm, err := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
		ID: db.NewID(), DraftID: draftID, RowIndex: int64(idx), RowDate: row.Date,
		Description: row.Description, AmountMinor: row.AmountMinor,
		IsSettlement: isSettlementInt, SettlementToUserID: settlementToNull, SettlementMethod: settlementMethod,
		Note: strings.TrimSpace(row.Note), Category: rowCategory,
		TagsJson: marshalJSONString(normTags, "[]"), MetadataJson: marshalJSONString(meta, "{}"),
		PaidByUserID: paidBy, SplitMode: splitMode, SplitConfigJson: splitCfgJSON,
		Fingerprint: fp, DuplicateOfExpenseID: dupExpID, DuplicateReason: dupReason,
		Selected:        selectedInt,
		SourceCreatedAt: sql.NullString{String: row.SourceCreatedAt, Valid: row.SourceCreatedAt != ""},
		SourceUpdatedAt: sql.NullString{String: row.SourceUpdatedAt, Valid: row.SourceUpdatedAt != ""},
	})
	if err != nil {
		return sqlc.ImportDraftRow{}, err
	}
	rowCurr := firstNonEmpty(strings.TrimSpace(row.Currency), rc.targetCurrency)
	var origAmtNull sql.NullInt64
	var origCurrNull, fxRateNull, fxDateNull sql.NullString
	var fxSource string
	if row.OriginalAmountMinor != nil && strings.TrimSpace(row.OriginalCurrency) != "" {
		origAmtNull = sql.NullInt64{Int64: *row.OriginalAmountMinor, Valid: true}
		origCurrNull = sql.NullString{String: row.OriginalCurrency, Valid: true}
		fxRateNull = sql.NullString{String: row.FXRate, Valid: strings.TrimSpace(row.FXRate) != ""}
		fxDateNull = sql.NullString{String: row.FXRateDate, Valid: strings.TrimSpace(row.FXRateDate) != ""}
		if row.FXSource != "manual" && row.FXSource != "frankfurter_v2" {
			return sqlc.ImportDraftRow{}, huma.Error422UnprocessableEntity(fmt.Sprintf("invalid fx_source %q for Splitwise row %q", row.FXSource, row.Description))
		}
		fxSource = row.FXSource
	}
	if rowCurr != rm.Currency || origAmtNull.Valid {
		rm, err = q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
			Currency: rowCurr, OriginalAmountMinor: origAmtNull, OriginalCurrency: origCurrNull,
			FxRate: fxRateNull, FxRateDate: fxDateNull, FxSource: fxSource, ID: rm.ID, DraftID: draftID,
		})
		if err != nil {
			return sqlc.ImportDraftRow{}, err
		}
	}
	return rm, nil
}

// rewriteSplitwiseBalanceMap maps placeholder keys to real user IDs, omitting unmaterialized sentinels.
func rewriteSplitwiseBalanceMap(raw map[string]int64, placeholderToReal map[string]string, resolveUserID func(string) string) map[string]int64 {
	out := make(map[string]int64, len(raw))
	for k, v := range raw {
		if strings.HasPrefix(k, splitwiseStubPlaceholderPref) {
			if _, ok := placeholderToReal[k]; !ok {
				continue
			}
		}
		out[resolveUserID(k)] += v
	}
	return out
}

func (s *server) handleParseSplitwiseImport(w http.ResponseWriter, r *http.Request) {
	user, group, data, filenameHint, fields, release, ok := s.authorizeSplitwiseUpload(
		w, r, "failed to authorize Splitwise import", "rate limit exceeded: please wait before importing more statements",
	)
	if !ok {
		return
	}
	defer release()
	defer func() { clear(data) }()

	opts, err := parseSplitwiseImportOptions(fields)
	if err != nil {
		writeImportStatusError(w, err, "invalid Splitwise import options")
		return
	}
	targetCurrency := firstNonEmpty(strings.TrimSpace(group.Currency), ledger.DefaultCurrency)
	parsed, errStatus, retrySec, errMsg := s.parseSplitwiseJSONWithFX(r.Context(), user.ID, data, opts, targetCurrency)
	if errStatus != 0 {
		if retrySec > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		}
		writeProblemError(w, errStatus, errMsg)
		return
	}
	if err := r.Context().Err(); err != nil {
		writeProblemError(w, http.StatusRequestTimeout, "import request canceled before saving draft")
		return
	}

	var resp SplitwiseParseResponse
	err = s.runWriteTx(r.Context(), func(ctx context.Context, q *sqlc.Queries) error {
		caller, grp, txErr := s.requireGroupMemberTx(ctx, q, group.ID)
		if txErr != nil {
			return txErr
		}
		if firstNonEmpty(strings.TrimSpace(grp.Currency), ledger.DefaultCurrency) != targetCurrency {
			return huma.Error409Conflict("group currency changed during Splitwise import; please retry")
		}
		activeCount, txErr := q.CountActiveImportDraftsForOwner(ctx, caller.ID)
		if txErr != nil {
			return txErr
		}
		if activeCount >= maxActiveImportDraftsPerUser {
			return huma.Error409Conflict(fmt.Sprintf(
				"maximum of %d active import drafts reached; please commit or discard an existing draft before uploading another",
				maxActiveImportDraftsPerUser,
			))
		}
		members, txErr := loadGroupMembersData(ctx, q, grp.ID)
		if txErr != nil {
			return txErr
		}
		for swID, targetUID := range opts.mapTargets {
			if _, ok := members.Set[targetUID]; !ok {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("mapped user_id for Splitwise user %d is not a member of the target group", swID))
			}
		}

		now := db.NowRFC3339()
		placeholderToReal, stubNames, createdStubIDs, txErr := createSplitwiseStubUsersTx(ctx, q, parsed.Rows, opts.stubNamesByPlaceholder, now)
		if txErr != nil {
			return txErr
		}
		resolveUserID := func(id string) string {
			if realID, ok := placeholderToReal[id]; ok {
				return realID
			}
			return id
		}

		activeExps, txErr := q.ListGroupActiveExpenses(ctx, grp.ID)
		if txErr != nil {
			return txErr
		}
		existingSts, txErr := q.ListGroupSettlements(ctx, grp.ID)
		if txErr != nil {
			return txErr
		}
		existingSettlementKeys := make(map[splitwiseSettlementDupKey]bool, len(existingSts))
		for _, st := range existingSts {
			existingSettlementKeys[splitwiseSettlementDupKey{from: st.FromUserID, to: st.ToUserID, amount: st.AmountMinor, date: st.SettledDate}] = true
		}

		warnings := parsed.Warnings
		if warnings == nil {
			warnings = []string{}
		}
		draft, txErr := q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
			ID: db.NewID(), OwnerUserID: caller.ID, TargetGroupID: grp.ID,
			Source: parsed.Source, ParserMode: parsed.ParserMode, FilenameHint: filenameHint,
			WarningsJson: marshalJSONString(warnings, "[]"), CreatedAt: now, UpdatedAt: now,
		})
		if txErr != nil {
			return txErr
		}
		rowCtx := splitwiseDraftRowContext{
			targetCurrency: targetCurrency, resolveUserID: resolveUserID,
			existingSettlementKeys: existingSettlementKeys,
			merchantHistory:        buildMerchantHistory(activeExps),
			categoryHistory:        buildCategoryHistory(activeExps),
			groupCats:              parseGroupCategoriesJSON(grp.CategoriesJson),
			existing:               buildDuplicateExistingList(activeExps, members.Names),
		}
		rowModels := make([]sqlc.ImportDraftRow, 0, len(parsed.Rows))
		for i, row := range parsed.Rows {
			rm, rowErr := insertSplitwiseDraftRowTx(ctx, q, draft.ID, i, row, rowCtx)
			if rowErr != nil {
				return rowErr
			}
			rowModels = append(rowModels, rm)
		}

		draftDTO := buildImportDraftDTO(draft, rowModels, activeExps)
		if draftDTO.PendingStubs, txErr = loadDraftPendingStubsTx(ctx, q, grp.ID, draft.ID); txErr != nil {
			return txErr
		}
		memberNames := make(map[string]string, len(members.Names)+len(stubNames))
		maps.Copy(memberNames, members.Names)
		maps.Copy(memberNames, stubNames)

		resp = SplitwiseParseResponse{
			Draft: draftDTO,
			BalancePreview: SplitwiseBalancePreview{
				Currency:                   targetCurrency,
				PreCutoffBalances:          rewriteSplitwiseBalanceMap(parsed.PreCutoffBalances, placeholderToReal, resolveUserID),
				ExpectedPostImportBalances: rewriteSplitwiseBalanceMap(parsed.ExpectedPostImportBalances, placeholderToReal, resolveUserID),
				OpeningBalanceRowCount:     parsed.OpeningBalanceRowCount,
				Skipped:                    parsed.Skipped,
				CreatedStubUserIDs:         createdStubIDs,
				MemberNames:                memberNames,
			},
		}
		return nil
	})
	if err != nil {
		writeImportStatusError(w, err, "failed to save Splitwise import draft")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("encode Splitwise parse response failed: %s", truncateForLog(err.Error()))
	}
}
