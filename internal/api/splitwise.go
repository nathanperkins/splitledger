package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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

func (s *server) handleInspectSplitwiseImport(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeProblemError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}

	groupID := strings.TrimSpace(chi.URLParam(r, "groupId"))
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeImportStatusError(w, err, "failed to authorize Splitwise inspect")
		return
	}

	if allowed, retrySec := s.importLimiter.allow(user.ID); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, "rate limit exceeded: please wait before inspecting more files")
		return
	}
	if s.importSem != nil {
		select {
		case s.importSem <- struct{}{}:
			defer func() { <-s.importSem }()
		default:
			w.Header().Set("Retry-After", "1")
			writeProblemError(w, http.StatusServiceUnavailable, "statement parser is busy; please retry shortly")
			return
		}
	}

	data, _, _, err := s.readSplitwiseMultipartFile(w, r)
	defer func() { clear(data) }()
	if err != nil {
		writeImportStatusError(w, err, "failed to read Splitwise upload")
		return
	}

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

func (s *server) handleParseSplitwiseImport(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeProblemError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		writeProblemError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}

	groupID := strings.TrimSpace(chi.URLParam(r, "groupId"))
	_, group, err := s.requireGroupMember(r.Context(), groupID)
	if err != nil {
		writeImportStatusError(w, err, "failed to authorize Splitwise import")
		return
	}

	if allowed, retrySec := s.importLimiter.allow(user.ID); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeProblemError(w, http.StatusTooManyRequests, "rate limit exceeded: please wait before importing more statements")
		return
	}
	if s.importSem != nil {
		select {
		case s.importSem <- struct{}{}:
			defer func() { <-s.importSem }()
		default:
			w.Header().Set("Retry-After", "1")
			writeProblemError(w, http.StatusServiceUnavailable, "statement parser is busy; please retry shortly")
			return
		}
	}

	data, filenameHint, fields, err := s.readSplitwiseMultipartFile(w, r)
	defer func() { clear(data) }()
	if err != nil {
		writeImportStatusError(w, err, "failed to read Splitwise upload")
		return
	}

	swGroupIDStr := strings.TrimSpace(fields["splitwise_group_id"])
	if swGroupIDStr == "" {
		writeProblemError(w, http.StatusUnprocessableEntity, "splitwise_group_id is required")
		return
	}
	swGroupID, err := strconv.ParseInt(swGroupIDStr, 10, 64)
	if err != nil || swGroupID < 0 {
		writeProblemError(w, http.StatusUnprocessableEntity, "splitwise_group_id must be a non-negative integer")
		return
	}

	var friendUserIDs []int64
	if rawFriends := strings.TrimSpace(fields["friend_user_ids_json"]); rawFriends != "" {
		if err := json.Unmarshal([]byte(rawFriends), &friendUserIDs); err != nil {
			writeProblemError(w, http.StatusUnprocessableEntity, "friend_user_ids_json must be a JSON array of integer IDs")
			return
		}
	}

	rawMappings := make(map[string]SplitwiseMemberMappingAction)
	if rawMapStr := strings.TrimSpace(fields["member_mappings_json"]); rawMapStr != "" {
		if err := json.Unmarshal([]byte(rawMapStr), &rawMappings); err != nil {
			writeProblemError(w, http.StatusUnprocessableEntity, "member_mappings_json must be a JSON object")
			return
		}
	}

	includeSettlements, err := parseOptionalBoolField(fields["include_settlements"], true, "include_settlements")
	if err != nil {
		writeImportStatusError(w, err, "invalid include_settlements")
		return
	}
	includeOpeningBalance, err := parseOptionalBoolField(fields["include_opening_balance"], true, "include_opening_balance")
	if err != nil {
		writeImportStatusError(w, err, "invalid include_opening_balance")
		return
	}

	dateFrom := strings.TrimSpace(fields["date_from"])
	if dateFrom != "" {
		validated, vErr := validateISODate(dateFrom)
		if vErr != nil {
			writeProblemError(w, http.StatusUnprocessableEntity, "invalid date_from: "+vErr.Error())
			return
		}
		dateFrom = validated
	}
	dateTo := strings.TrimSpace(fields["date_to"])
	if dateTo != "" {
		validated, vErr := validateISODate(dateTo)
		if vErr != nil {
			writeProblemError(w, http.StatusUnprocessableEntity, "invalid date_to: "+vErr.Error())
			return
		}
		dateTo = validated
	}

	// Build temporary parser member map using placeholders for create_stub so we never create
	// orphan stub rows when parsing fails or a stub has zero in-scope rows.
	tempMemberMap := make(map[int64]string)
	excludedUsers := make(map[int64]bool)
	stubNamesByPlaceholder := make(map[string]string)
	mapTargets := make(map[int64]string)

	for swIDStr, action := range rawMappings {
		swID, pErr := strconv.ParseInt(strings.TrimSpace(swIDStr), 10, 64)
		if pErr != nil || swID <= 0 {
			writeProblemError(w, http.StatusUnprocessableEntity, fmt.Sprintf("invalid Splitwise user id %q in member_mappings_json", swIDStr))
			return
		}
		switch strings.ToLower(strings.TrimSpace(action.Action)) {
		case "map":
			uid := strings.TrimSpace(action.UserID)
			if uid == "" {
				writeProblemError(w, http.StatusUnprocessableEntity, fmt.Sprintf("member mapping for Splitwise user %d requires user_id", swID))
				return
			}
			tempMemberMap[swID] = uid
			mapTargets[swID] = uid
		case "create_stub":
			name := sanitizeStubName(action.Name)
			if name == "" {
				writeProblemError(w, http.StatusUnprocessableEntity, fmt.Sprintf("placeholder name is required for Splitwise user %d", swID))
				return
			}
			placeholder := splitwiseStubPlaceholderPref + strconv.FormatInt(swID, 10)
			tempMemberMap[swID] = placeholder
			stubNamesByPlaceholder[placeholder] = name
		case "skip":
			excludedUsers[swID] = true
		default:
			writeProblemError(w, http.StatusUnprocessableEntity, fmt.Sprintf("invalid mapping action %q for Splitwise user %d", action.Action, swID))
			return
		}
	}

	targetCurrency := strings.TrimSpace(group.Currency)
	if targetCurrency == "" {
		targetCurrency = ledger.DefaultCurrency
	}
	type fxCacheKey struct {
		base, quote, date string
	}
	type fxCacheVal struct {
		rate, effDate, source string
	}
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
		rate, fxErr := s.getFXRateLimited(r.Context(), user.ID, baseCurrency, quoteCurrency, dateISO)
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
		SplitwiseGroupID:      swGroupID,
		FriendUserIDs:         friendUserIDs,
		DateFrom:              dateFrom,
		DateTo:                dateTo,
		IncludeSettlements:    includeSettlements,
		IncludeOpeningBalance: includeOpeningBalance,
		MemberMap:             tempMemberMap,
		ExcludedUserIDs:       excludedUsers,
		TargetCurrency:        targetCurrency,
		FXResolver:            fxResolver,
	})
	if err != nil {
		if fxUnavailableErr {
			writeProblemError(w, http.StatusServiceUnavailable, "FX rate service unavailable")
			return
		}
		if fxRateLimitErr != nil {
			if fxRateLimitErr.RetryAfterSec > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(fxRateLimitErr.RetryAfterSec))
			}
			writeProblemError(w, http.StatusTooManyRequests, fxRateLimitErr.Error())
			return
		}
		if fxUpstreamErr {
			writeProblemError(w, http.StatusBadGateway, "failed to fetch exchange rate for Splitwise import")
			return
		}
		writeProblemError(w, http.StatusUnprocessableEntity, err.Error())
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
		txGroupCurr := strings.TrimSpace(grp.Currency)
		if txGroupCurr == "" {
			txGroupCurr = ledger.DefaultCurrency
		}
		if txGroupCurr != targetCurrency {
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
		for swID, targetUID := range mapTargets {
			if _, ok := members.Set[targetUID]; !ok {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("mapped user_id for Splitwise user %d is not a member of the target group", swID))
			}
		}

		// Create stub user rows ONLY for placeholder IDs actually referenced by parsed rows.
		// IMPORTANT: Do NOT add them to group_members yet — they join only on commit!
		referencedPlaceholders := make(map[string]bool)
		for _, row := range parsed.Rows {
			if strings.HasPrefix(row.PaidByUserID, splitwiseStubPlaceholderPref) {
				referencedPlaceholders[row.PaidByUserID] = true
			}
			if strings.HasPrefix(row.SettlementToUserID, splitwiseStubPlaceholderPref) {
				referencedPlaceholders[row.SettlementToUserID] = true
			}
			for uid := range row.ExactMinor {
				if strings.HasPrefix(uid, splitwiseStubPlaceholderPref) {
					referencedPlaceholders[uid] = true
				}
			}
		}

		now := db.NowRFC3339()
		placeholderToReal := make(map[string]string, len(referencedPlaceholders))
		createdStubIDs := make([]string, 0, len(referencedPlaceholders))
		stubNames := make(map[string]string, len(referencedPlaceholders))
		stubKeys := make([]string, 0, len(referencedPlaceholders))
		for ph := range referencedPlaceholders {
			stubKeys = append(stubKeys, ph)
		}
		slices.Sort(stubKeys)
		for _, ph := range stubKeys {
			stubID := db.NewID()
			stubEmail := fmt.Sprintf("stub+%s@stub.splitledger.local", stubID)
			stubName := stubNamesByPlaceholder[ph]
			stubUser, createErr := q.CreateStubUser(ctx, sqlc.CreateStubUserParams{
				ID:        stubID,
				Email:     stubEmail,
				Name:      stubName,
				CreatedAt: now,
			})
			if createErr != nil {
				return createErr
			}
			placeholderToReal[ph] = stubUser.ID
			createdStubIDs = append(createdStubIDs, stubUser.ID)
			stubNames[stubUser.ID] = stubUser.Name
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
		type settlementDupKey struct {
			from   string
			to     string
			amount int64
			date   string
		}
		existingSettlementKeys := make(map[settlementDupKey]bool, len(existingSts))
		for _, st := range existingSts {
			existingSettlementKeys[settlementDupKey{
				from:   st.FromUserID,
				to:     st.ToUserID,
				amount: st.AmountMinor,
				date:   st.SettledDate,
			}] = true
		}

		merchantHistory := buildMerchantHistory(activeExps)
		categoryHistory := buildCategoryHistory(activeExps)
		groupCats := parseGroupCategoriesJSON(grp.CategoriesJson)
		existing := buildDuplicateExistingList(activeExps, members.Names)

		warnings := parsed.Warnings
		if warnings == nil {
			warnings = []string{}
		}
		draftID := db.NewID()
		draft, txErr := q.CreateImportDraft(ctx, sqlc.CreateImportDraftParams{
			ID:            draftID,
			OwnerUserID:   caller.ID,
			TargetGroupID: grp.ID,
			Source:        parsed.Source,
			ParserMode:    parsed.ParserMode,
			FilenameHint:  filenameHint,
			WarningsJson:  marshalJSONString(warnings, "[]"),
			CreatedAt:     now,
			UpdatedAt:     now,
		})
		if txErr != nil {
			return txErr
		}

		rowModels := make([]sqlc.ImportDraftRow, 0, len(parsed.Rows))
		for i, row := range parsed.Rows {
			paidBy := resolveUserID(row.PaidByUserID)
			meta := row.Metadata
			if meta == nil {
				meta = map[string]string{}
			}
			metaJSON := marshalJSONString(meta, "{}")
			note := strings.TrimSpace(row.Note)

			var (
				isSettlementInt  int64
				settlementToNull sql.NullString
				settlementMethod string
				splitMode        string = "default"
				splitCfgJSON     string = "{}"
				rowCategory      string = ledger.DefaultFallbackCategory
				normTags         []string
				dupExpID         sql.NullString
				dupReason        string
				selectedInt      int64 = 1
				fp               string
			)

			if row.IsSettlement {
				isSettlementInt = 1
				toID := resolveUserID(row.SettlementToUserID)
				settlementToNull = sql.NullString{String: toID, Valid: true}
				settlementMethod = row.SettlementMethod
				if settlementMethod == "" {
					settlementMethod = "bank"
				}
				fp = ledger.ExpenseFingerprint(row.Date, row.AmountMinor, fmt.Sprintf("settlement:%s:%s:%s", paidBy, toID, settlementMethod))
				if existingSettlementKeys[settlementDupKey{from: paidBy, to: toID, amount: row.AmountMinor, date: row.Date}] {
					dupReason = duplicateReasonExistingSettlement
					selectedInt = 0
				}
				normTags = []string{}
			} else {
				fp = ledger.ExpenseFingerprint(row.Date, row.AmountMinor, row.Description)
				if row.SplitMode == string(ledger.SplitExact) && len(row.ExactMinor) > 0 {
					splitMode = string(ledger.SplitExact)
					resolvedExact := make(map[string]int64, len(row.ExactMinor))
					for uid, amt := range row.ExactMinor {
						resolvedExact[resolveUserID(uid)] += amt
					}
					splitCfgJSON = marshalJSONString(ImportSplitConfig{ExactMinor: resolvedExact}, "{}")
				}

				histTags, _ := ledger.SuggestTags(row.Description, merchantHistory)
				allTags := ledger.NormalizeTags(histTags)

				rowCategory = ""
				if hint := strings.TrimSpace(row.CategoryHint); hint != "" {
					if resolved, rErr := ledger.ResolveCategory(hint, groupCats); rErr == nil {
						rowCategory = resolved
					}
				}
				if rowCategory == "" {
					rowCategory, _ = ledger.SuggestCategory(row.Description, allTags, categoryHistory, groupCats)
				}
				normTags = ledger.FilterCategoryDuplicateTags(allTags, rowCategory)
				if len(normTags) > statement.MaxSuggestedTagsPerRow {
					normTags = normTags[:statement.MaxSuggestedTagsPerRow]
				}
				if normTags == nil {
					normTags = []string{}
				}

				matches := ledger.FindPossibleDuplicates(ledger.DuplicateCandidate{
					Description: row.Description,
					ExpenseDate: row.Date,
					AmountMinor: row.AmountMinor,
					Fingerprint: fp,
				}, existing)
				if len(matches) > 0 {
					dupExpID = sql.NullString{String: matches[0].ExpenseID, Valid: true}
					dupReason = matches[0].Reason
					selectedInt = 0
				}
			}

			rm, txErr := q.CreateImportDraftRow(ctx, sqlc.CreateImportDraftRowParams{
				ID:                       db.NewID(),
				DraftID:                  draft.ID,
				RowIndex:                 int64(i),
				RowDate:                  row.Date,
				Payee:                    "",
				Description:              row.Description,
				AmountMinor:              row.AmountMinor,
				IsRefund:                 0,
				IsSettlement:             isSettlementInt,
				SettlementToUserID:       settlementToNull,
				SettlementMethod:         settlementMethod,
				Note:                     note,
				Category:                 rowCategory,
				TagsJson:                 marshalJSONString(normTags, "[]"),
				MetadataJson:             metaJSON,
				PaidByUserID:             paidBy,
				SplitMode:                splitMode,
				SplitConfigJson:          splitCfgJSON,
				Fingerprint:              fp,
				DuplicateOfExpenseID:     dupExpID,
				DuplicateReason:          dupReason,
				ReplaceExisting:          0,
				ReplaceExpenseID:         sql.NullString{},
				SuggestedParentExpenseID: sql.NullString{},
				Selected:                 selectedInt,
				CommittedAt:              sql.NullString{},
				CommittedExpenseID:       sql.NullString{},
				CommittedRefundID:        sql.NullString{},
				CommittedSettlementID:    sql.NullString{},
				SourceCreatedAt:          sql.NullString{String: row.SourceCreatedAt, Valid: row.SourceCreatedAt != ""},
				SourceUpdatedAt:          sql.NullString{String: row.SourceUpdatedAt, Valid: row.SourceUpdatedAt != ""},
			})
			if txErr != nil {
				return txErr
			}
			rowCurr := strings.TrimSpace(row.Currency)
			if rowCurr == "" {
				rowCurr = targetCurrency
			}
			var (
				origAmtNull  sql.NullInt64
				origCurrNull sql.NullString
				fxRateNull   sql.NullString
				fxDateNull   sql.NullString
				fxSource     string
			)
			if row.OriginalAmountMinor != nil && strings.TrimSpace(row.OriginalCurrency) != "" {
				origAmtNull = sql.NullInt64{Int64: *row.OriginalAmountMinor, Valid: true}
				origCurrNull = sql.NullString{String: row.OriginalCurrency, Valid: true}
				if strings.TrimSpace(row.FXRate) != "" {
					fxRateNull = sql.NullString{String: row.FXRate, Valid: true}
				}
				if strings.TrimSpace(row.FXRateDate) != "" {
					fxDateNull = sql.NullString{String: row.FXRateDate, Valid: true}
				}
				if row.FXSource == "manual" || row.FXSource == "frankfurter_v2" {
					fxSource = row.FXSource
				} else {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("invalid fx_source %q for Splitwise row %q", row.FXSource, row.Description))
				}
			}
			if rowCurr != rm.Currency || origAmtNull.Valid {
				rm, txErr = q.SetImportDraftRowFX(ctx, sqlc.SetImportDraftRowFXParams{
					Currency:            rowCurr,
					OriginalAmountMinor: origAmtNull,
					OriginalCurrency:    origCurrNull,
					FxRate:              fxRateNull,
					FxRateDate:          fxDateNull,
					FxSource:            fxSource,
					ID:                  rm.ID,
					DraftID:             draft.ID,
				})
				if txErr != nil {
					return txErr
				}
			}
			rowModels = append(rowModels, rm)
		}

		draftDTO := buildImportDraftDTO(draft, rowModels, activeExps)
		pendingStubs, txErr := loadDraftPendingStubsTx(ctx, q, grp.ID, draft.ID)
		if txErr != nil {
			return txErr
		}
		draftDTO.PendingStubs = pendingStubs

		// Rewrite placeholder keys in balance maps to real user IDs, omitting unmaterialized sentinels.
		preBalances := make(map[string]int64, len(parsed.PreCutoffBalances))
		for k, v := range parsed.PreCutoffBalances {
			if strings.HasPrefix(k, splitwiseStubPlaceholderPref) {
				if _, ok := placeholderToReal[k]; !ok {
					continue
				}
			}
			preBalances[resolveUserID(k)] += v
		}
		expectedBalances := make(map[string]int64, len(parsed.ExpectedPostImportBalances))
		for k, v := range parsed.ExpectedPostImportBalances {
			if strings.HasPrefix(k, splitwiseStubPlaceholderPref) {
				if _, ok := placeholderToReal[k]; !ok {
					continue
				}
			}
			expectedBalances[resolveUserID(k)] += v
		}
		memberNames := make(map[string]string, len(members.Names)+len(stubNames))
		for uid, nm := range members.Names {
			memberNames[uid] = nm
		}
		for uid, nm := range stubNames {
			memberNames[uid] = nm
		}

		resp = SplitwiseParseResponse{
			Draft: draftDTO,
			BalancePreview: SplitwiseBalancePreview{
				Currency:                   targetCurrency,
				PreCutoffBalances:          preBalances,
				ExpectedPostImportBalances: expectedBalances,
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
