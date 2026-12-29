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
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

// DefaultSplitConfigDTO is the JSON representation of a group's non-retroactive default split rule.
type DefaultSplitConfigDTO struct {
	Participants []string           `json:"participants,omitempty" doc:"Participant user IDs for equal default splits (empty means all members)"`
	Percents     map[string]float64 `json:"percents,omitempty" doc:"Percentage allocations per user ID (must sum to 100%)"`
	Shares       map[string]float64 `json:"shares,omitempty" doc:"Positive share weights per user ID"`
}

// GroupSummaryDTO describes a group returned by list endpoints.
type GroupSummaryDTO struct {
	ID                 string                `json:"id" doc:"Unique group identifier"`
	Name               string                `json:"name" doc:"Group name"`
	Icon               string                `json:"icon" doc:"Optional group emoji icon"`
	DefaultSplitMode   string                `json:"default_split_mode" enum:"equal,percent,shares" doc:"Default split mode (equal, percent, shares)"`
	DefaultSplitConfig DefaultSplitConfigDTO `json:"default_split_config" doc:"Default split rule parameters"`
	SimplifyDebts      bool                  `json:"simplify_debts" doc:"Whether Simplify Debts is enabled"`
	Currency           string                `json:"currency" enum:"USD,JPY" doc:"Primary ledger currency (USD or JPY)"`
	Categories         []string              `json:"categories" doc:"Ordered list of exclusive categories available in this group"`
	CategoryIcons      map[string]string     `json:"category_icons" doc:"Default emoji icon mapped to each category name in this group"`
	CreatedAt          string                `json:"created_at" doc:"Creation timestamp (RFC3339)"`
}

// GroupMemberDTO describes a member inside a group detail response.
type GroupMemberDTO struct {
	ID             string `json:"id"`
	Email          string `json:"email"`
	Name           string `json:"name"`
	AvatarURL      string `json:"avatar_url"`
	AvatarEmoji    string `json:"avatar_emoji"`
	AvatarColor    string `json:"avatar_color"`
	AvatarPhotoURL string `json:"avatar_photo_url"`
	VenmoHandle    string `json:"venmo_handle"`
	IsStub         bool   `json:"is_stub"`
	Role           string `json:"role" enum:"owner,member"`
	JoinedAt       string `json:"joined_at"`
}

func groupMemberFromRow(m sqlc.ListGroupMembersRow) GroupMemberDTO {
	return GroupMemberDTO{
		ID:             m.ID,
		Email:          m.Email,
		Name:           m.Name,
		AvatarURL:      sanitizeGoogleAvatarURL(m.AvatarUrl),
		AvatarEmoji:    m.AvatarEmoji,
		AvatarColor:    m.AvatarColor,
		AvatarPhotoURL: avatarPhotoURL(m.ID, m.AvatarUri),
		VenmoHandle:    m.VenmoHandle,
		IsStub:         m.IsStub == 1,
		Role:           m.Role,
		JoinedAt:       m.JoinedAt,
	}
}

// GroupDetailDTO describes a group along with its full member list.
type GroupDetailDTO struct {
	GroupSummaryDTO
	Members []GroupMemberDTO `json:"members"`
}

type listGroupsOutput struct {
	Body struct {
		Groups []GroupSummaryDTO `json:"groups"`
	}
}

type groupDetailOutput struct {
	Body GroupDetailDTO
}

type createGroupInput struct {
	Body struct {
		Name               string                `json:"name" minLength:"1" maxLength:"120" doc:"Group display name"`
		Icon               string                `json:"icon,omitempty" maxLength:"32" doc:"Optional emoji icon"`
		SimplifyDebts      *bool                 `json:"simplify_debts,omitempty" doc:"Whether Simplify Debts is enabled (defaults to true)"`
		Currency           *string               `json:"currency,omitempty" maxLength:"8" doc:"Primary ledger currency (USD or JPY; defaults to USD)"`
		MemberIDs          []string              `json:"member_ids,omitempty" maxItems:"50" doc:"Existing user IDs to include in addition to the caller"`
		MemberEmails       []string              `json:"member_emails,omitempty" maxItems:"50" doc:"Existing user emails to include in addition to the caller"`
		DefaultSplitMode   string                `json:"default_split_mode,omitempty" enum:"equal,percent,shares" doc:"Default split mode: equal, percent, or shares"`
		DefaultSplitConfig DefaultSplitConfigDTO `json:"default_split_config,omitempty" doc:"Default split rule parameters"`
	}
}

type groupPathInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
}

type updateGroupInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		Name          *string            `json:"name,omitempty" maxLength:"120" doc:"Updated group display name"`
		Icon          *string            `json:"icon,omitempty" maxLength:"32" doc:"Updated optional emoji icon (empty string clears it)"`
		SimplifyDebts *bool              `json:"simplify_debts,omitempty" doc:"Whether Simplify Debts is enabled"`
		Currency      *string            `json:"currency,omitempty" maxLength:"8" doc:"Updated primary ledger currency (USD or JPY; allowed only before any financial history exists)"`
		Categories    *[]string          `json:"categories,omitempty" maxItems:"50" doc:"Updated group category list (always includes Other)"`
		CategoryIcons *map[string]string `json:"category_icons,omitempty" doc:"Emoji icon map for group categories (non-empty emoji required for every category)"`
	}
}

type updateDefaultSplitInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		DefaultSplitMode   string                `json:"default_split_mode" enum:"equal,percent,shares" doc:"Default split mode: equal, percent, or shares"`
		DefaultSplitConfig DefaultSplitConfigDTO `json:"default_split_config" doc:"Default split rule parameters"`
	}
}

type addGroupMemberInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
	Body    struct {
		UserID string `json:"user_id,omitempty" maxLength:"128" doc:"Existing user ID to add"`
		Email  string `json:"email,omitempty" maxLength:"254" doc:"Existing user email to add"`
	}
}

func (s *server) registerGroupRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "list-groups",
		Method:      http.MethodGet,
		Path:        "/api/groups",
		Summary:     "List groups",
		Description: "Returns all groups the authenticated user belongs to.",
		Tags:        []string{"Groups"},
	}, s.handleListGroups)

	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-group",
		Method:        http.MethodPost,
		Path:          "/api/groups",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create group",
		Description:   "Creates a group with the caller as owner and optional existing members and default split config.",
		Tags:          []string{"Groups"},
	}, s.handleCreateGroup)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}",
		Summary:     "Get group details",
		Description: "Returns a group and its member list. Non-members receive 403 Forbidden.",
		Tags:        []string{"Groups"},
	}, s.handleGetGroup)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-group",
		Method:      http.MethodPatch,
		Path:        "/api/groups/{groupId}",
		Summary:     "Update group settings",
		Description: "Updates the group's name, optional emoji icon, or Simplify Debts setting. Non-members receive 403 Forbidden.",
		Tags:        []string{"Groups"},
	}, s.handleUpdateGroup)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "update-group-default-split",
		Method:      http.MethodPatch,
		Path:        "/api/groups/{groupId}/default-split",
		Summary:     "Update group default split",
		Description: "Updates the group's non-retroactive default split rule for future expenses.",
		Tags:        []string{"Groups"},
	}, s.handleUpdateGroupDefaultSplit)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "add-group-member",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/members",
		Summary:     "Add group member",
		Description: "Adds an existing user to the group as a member.",
		Tags:        []string{"Groups"},
	}, s.handleAddGroupMember)

	s.registerMergeStubRoutes(humaAPI)
}

func (s *server) requireGroupMember(ctx context.Context, groupID string) (*sqlc.User, sqlc.Group, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, sqlc.Group{}, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, sqlc.Group{}, huma.Error503ServiceUnavailable("database unavailable")
	}

	group, err := s.deps.Queries.GetGroupByID(ctx, groupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sqlc.Group{}, huma.Error404NotFound("group not found")
		}
		log.Printf("get group failed: %v", err)
		return nil, sqlc.Group{}, huma.Error500InternalServerError("failed to load group")
	}

	isMember, err := s.deps.Queries.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
		GroupID: groupID,
		UserID:  user.ID,
	})
	if err != nil {
		log.Printf("check group membership failed: %v", err)
		return nil, sqlc.Group{}, huma.Error500InternalServerError("failed to verify group membership")
	}
	if !isMember {
		return nil, sqlc.Group{}, huma.Error403Forbidden("not a member of this group")
	}

	return user, group, nil
}

func parseGroupCategoriesJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return ledger.DefaultCategories()
	}
	var cats []string
	if err := json.Unmarshal([]byte(raw), &cats); err != nil || len(cats) == 0 {
		return ledger.DefaultCategories()
	}
	return cats
}

func parseGroupCategoryIconsJSON(raw string, categories []string) map[string]string {
	existing := map[string]string{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &existing)
	}
	lowerExisting := make(map[string]string, len(existing))
	existingKeys := make([]string, 0, len(existing))
	for k := range existing {
		existingKeys = append(existingKeys, k)
	}
	slices.Sort(existingKeys)
	for _, k := range existingKeys {
		if trimmed := strings.TrimSpace(existing[k]); trimmed != "" {
			lower := strings.ToLower(strings.TrimSpace(k))
			if _, exists := lowerExisting[lower]; !exists {
				lowerExisting[lower] = trimmed
			}
		}
	}
	out := make(map[string]string, len(categories))
	for _, cat := range categories {
		if trimmed := strings.TrimSpace(existing[cat]); trimmed != "" {
			out[cat] = trimmed
		} else if v, ok := lowerExisting[strings.ToLower(strings.TrimSpace(cat))]; ok {
			out[cat] = v
		} else {
			out[cat] = ledger.DefaultCategoryIcon(cat)
		}
	}
	return out
}

func groupSummaryFromModel(g sqlc.Group) GroupSummaryDTO {
	var cfg DefaultSplitConfigDTO
	if strings.TrimSpace(g.DefaultSplitConfigJson) != "" {
		_ = json.Unmarshal([]byte(g.DefaultSplitConfigJson), &cfg)
	}
	currency := strings.TrimSpace(g.Currency)
	if currency == "" {
		currency = ledger.DefaultCurrency
	}
	categories := parseGroupCategoriesJSON(g.CategoriesJson)
	return GroupSummaryDTO{
		ID:                 g.ID,
		Name:               g.Name,
		Icon:               g.Icon,
		DefaultSplitMode:   g.DefaultSplitMode,
		DefaultSplitConfig: cfg,
		SimplifyDebts:      g.SimplifyDebts == 1,
		Currency:           currency,
		Categories:         categories,
		CategoryIcons:      parseGroupCategoryIconsJSON(g.CategoryIconsJson, categories),
		CreatedAt:          g.CreatedAt,
	}
}

func (s *server) loadGroupDetail(ctx context.Context, group sqlc.Group) (GroupDetailDTO, error) {
	rows, err := s.deps.Queries.ListGroupMembers(ctx, group.ID)
	if err != nil {
		return GroupDetailDTO{}, err
	}
	members := make([]GroupMemberDTO, 0, len(rows))
	for _, m := range rows {
		members = append(members, groupMemberFromRow(m))
	}
	return GroupDetailDTO{
		GroupSummaryDTO: groupSummaryFromModel(group),
		Members:         members,
	}, nil
}

func (s *server) handleListGroups(ctx context.Context, _ *struct{}) (*listGroupsOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	groups, err := s.deps.Queries.ListGroupsForUser(ctx, user.ID)
	if err != nil {
		log.Printf("list groups failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to list groups")
	}

	out := &listGroupsOutput{}
	out.Body.Groups = make([]GroupSummaryDTO, 0, len(groups))
	for _, g := range groups {
		out.Body.Groups = append(out.Body.Groups, groupSummaryFromModel(g))
	}
	return out, nil
}

func (s *server) handleCreateGroup(ctx context.Context, in *createGroupInput) (*groupDetailOutput, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}

	name, err := validateGroupName(in.Body.Name)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	icon, err := validateGroupIcon(in.Body.Icon)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	currency, err := validateCurrencyPtr(in.Body.Currency, ledger.DefaultCurrency)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	// Collect unique member IDs starting with caller (owner).
	memberIDs := []string{user.ID}
	seen := map[string]struct{}{user.ID: {}}

	for _, rawID := range in.Body.MemberIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return nil, huma.Error400BadRequest("member_ids must not contain empty values")
		}
		member, err := s.deps.Queries.GetUserByID(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, huma.Error404NotFound("One or more selected members were not found.")
			}
			log.Printf("lookup member by id failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to look up member")
		}
		if member.IsStub == 1 {
			return nil, huma.Error422UnprocessableEntity("placeholder users cannot be added directly")
		}
		if _, dup := seen[member.ID]; !dup {
			seen[member.ID] = struct{}{}
			memberIDs = append(memberIDs, member.ID)
		}
	}

	var missingEmails []string
	seenCheckedEmails := make(map[string]struct{})
	for _, rawEmail := range in.Body.MemberEmails {
		email := strings.ToLower(strings.TrimSpace(rawEmail))
		if email == "" {
			return nil, huma.Error400BadRequest("member_emails must not contain empty values")
		}
		if _, checked := seenCheckedEmails[email]; checked {
			continue
		}
		seenCheckedEmails[email] = struct{}{}
		member, err := s.deps.Queries.GetUserByEmail(ctx, email)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				missingEmails = append(missingEmails, email)
				continue
			}
			log.Printf("lookup member by email failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to look up member")
		}
		if member.IsStub == 1 {
			return nil, huma.Error422UnprocessableEntity("placeholder users cannot be added directly")
		}
		if _, dup := seen[member.ID]; !dup {
			seen[member.ID] = struct{}{}
			memberIDs = append(memberIDs, member.ID)
		}
	}
	if len(missingEmails) > 0 {
		return nil, huma.Error404NotFound(formatMissingMemberEmailsError(missingEmails))
	}

	mode := strings.TrimSpace(in.Body.DefaultSplitMode)
	if mode == "" {
		mode = string(ledger.SplitEqual)
	}
	cfgJSON, err := validateAndMarshalDefaultSplit(mode, in.Body.DefaultSplitConfig, memberIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	simplify := int64(1)
	if in.Body.SimplifyDebts != nil && !*in.Body.SimplifyDebts {
		simplify = 0
	}

	tx, err := s.deps.DB.BeginTx(ctx, nil)
	if err != nil {
		log.Printf("begin create group tx failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create group")
	}
	qtx := s.deps.Queries.WithTx(tx)

	now := db.NowRFC3339()
	group, err := qtx.CreateGroup(ctx, sqlc.CreateGroupParams{
		ID:                     db.NewID(),
		Name:                   name,
		Icon:                   icon,
		DefaultSplitMode:       mode,
		DefaultSplitConfigJson: cfgJSON,
		SimplifyDebts:          simplify,
		CategoryIconsJson:      marshalJSONString(ledger.StarterCategoryIcons(), "{}"),
		CreatedAt:              now,
	})
	if err != nil {
		_ = tx.Rollback()
		log.Printf("create group insert failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create group")
	}
	if currency != group.Currency {
		group, err = qtx.UpdateGroupCurrency(ctx, sqlc.UpdateGroupCurrencyParams{
			Currency: currency,
			ID:       group.ID,
		})
		if err != nil {
			_ = tx.Rollback()
			log.Printf("set group currency failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to create group")
		}
	}

	for i, memberID := range memberIDs {
		role := "member"
		if i == 0 {
			role = "owner"
		}
		if err := qtx.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID:  group.ID,
			UserID:   memberID,
			Role:     role,
			JoinedAt: now,
		}); err != nil {
			_ = tx.Rollback()
			log.Printf("add initial group member failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to add group member")
		}
	}

	if err := tx.Commit(); err != nil {
		log.Printf("commit create group tx failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create group")
	}

	detail, err := s.loadGroupDetail(ctx, group)
	if err != nil {
		log.Printf("load created group detail failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load created group")
	}
	return &groupDetailOutput{Body: detail}, nil
}

const maxMissingEmailsListed = 5

func formatMissingMemberEmailsError(missing []string) string {
	var listed string
	if len(missing) <= maxMissingEmailsListed {
		listed = strings.Join(missing, ", ")
	} else {
		remaining := len(missing) - maxMissingEmailsListed
		listed = fmt.Sprintf("%s, and %d more", strings.Join(missing[:maxMissingEmailsListed], ", "), remaining)
	}
	return fmt.Sprintf("No SplitLedger account found for %s. Leave this field blank to create the group, then invite them from Settings → Members → Invite.", listed)
}

func formatMissingAddMemberEmailError(email string) string {
	return fmt.Sprintf("No SplitLedger account found for %s. To add someone new, invite them from Settings → Members → Invite.", email)
}

func (s *server) handleGetGroup(ctx context.Context, in *groupPathInput) (*groupDetailOutput, error) {
	_, group, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}
	detail, err := s.loadGroupDetail(ctx, group)
	if err != nil {
		log.Printf("load group detail failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group")
	}
	return &groupDetailOutput{Body: detail}, nil
}

type groupDetailsAuditState struct {
	Name          string            `json:"name"`
	Icon          string            `json:"icon"`
	SimplifyDebts bool              `json:"simplify_debts"`
	Currency      string            `json:"currency,omitempty"`
	Categories    []string          `json:"categories,omitempty"`
	CategoryIcons map[string]string `json:"category_icons,omitempty"`
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateGroupName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("group name must not be empty")
	}
	if containsControlChar(trimmed) {
		return "", errors.New("group name must not contain control characters")
	}
	if utf8.RuneCountInString(trimmed) > 120 {
		return "", errors.New("group name must be at most 120 characters")
	}
	return trimmed, nil
}

func validateGroupIcon(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if containsControlChar(trimmed) {
		return "", errors.New("group icon must not contain control characters")
	}
	if utf8.RuneCountInString(trimmed) > 32 {
		return "", errors.New("group icon must be at most 32 characters")
	}
	return trimmed, nil
}

func groupHasFinancialHistoryTx(ctx context.Context, conn *sql.Conn, groupID string) (bool, error) {
	var hasHistory int
	err := conn.QueryRowContext(ctx, `
		SELECT CASE WHEN
			EXISTS (SELECT 1 FROM expenses WHERE group_id = ?) OR
			EXISTS (SELECT 1 FROM settlements WHERE group_id = ?) OR
			EXISTS (SELECT 1 FROM refunds WHERE group_id = ?) OR
			EXISTS (SELECT 1 FROM recurring_rules WHERE group_id = ?) OR
			EXISTS (SELECT 1 FROM import_draft_rows r JOIN import_drafts d ON d.id = r.draft_id WHERE d.target_group_id = ?)
		THEN 1 ELSE 0 END
	`, groupID, groupID, groupID, groupID, groupID).Scan(&hasHistory)
	if err != nil {
		return false, err
	}
	return hasHistory == 1, nil
}

func (s *server) handleUpdateGroup(ctx context.Context, in *updateGroupInput) (*groupDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	var validatedName *string
	if in.Body.Name != nil {
		trimmed, err := validateGroupName(*in.Body.Name)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedName = &trimmed
	}
	var validatedIcon *string
	if in.Body.Icon != nil {
		trimmed, err := validateGroupIcon(*in.Body.Icon)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedIcon = &trimmed
	}
	var validatedCurrency *string
	if in.Body.Currency != nil {
		curr, err := ledger.ValidateSupportedCurrency(*in.Body.Currency)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedCurrency = &curr
	}
	var validatedCategories []string
	var validatedCategoryIcons map[string]string
	if in.Body.Categories != nil && in.Body.CategoryIcons != nil {
		normCats, normIcons, err := ledger.NormalizeGroupCategoriesWithIcons(*in.Body.Categories, *in.Body.CategoryIcons)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedCategories = normCats
		validatedCategoryIcons = normIcons
	} else if in.Body.Categories != nil {
		normCats, err := ledger.NormalizeGroupCategories(*in.Body.Categories)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedCategories = normCats
	} else if in.Body.CategoryIcons != nil {
		normIcons, err := ledger.NormalizeCategoryIconMap(*in.Body.CategoryIcons)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		validatedCategoryIcons = normIcons
	}

	var (
		detail    GroupDetailDTO
		actorID   string
		groupName string
		pushBody  string
		changed   bool
	)
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}

		newName := group.Name
		if validatedName != nil {
			newName = *validatedName
		}

		newIcon := group.Icon
		if validatedIcon != nil {
			newIcon = *validatedIcon
		}

		oldSimplify := group.SimplifyDebts == 1
		newSimplify := oldSimplify
		if in.Body.SimplifyDebts != nil {
			newSimplify = *in.Body.SimplifyDebts
		}

		oldCurrency := strings.TrimSpace(group.Currency)
		if oldCurrency == "" {
			oldCurrency = ledger.DefaultCurrency
		}
		newCurrency := oldCurrency
		if validatedCurrency != nil {
			newCurrency = *validatedCurrency
		}

		oldCategories := parseGroupCategoriesJSON(group.CategoriesJson)
		oldCategoryIcons := parseGroupCategoryIconsJSON(group.CategoryIconsJson, oldCategories)
		newCategories := oldCategories
		newCategoryIcons := oldCategoryIcons

		switch {
		case in.Body.Categories != nil && in.Body.CategoryIcons != nil:
			newCategories = validatedCategories
			newCategoryIcons = validatedCategoryIcons
		case in.Body.Categories != nil:
			retainedIcons := make(map[string]string, len(validatedCategories))
			for _, c := range validatedCategories {
				if v, ok := oldCategoryIcons[c]; ok {
					retainedIcons[c] = v
				}
			}
			normCats, normIcons, catErr := ledger.NormalizeGroupCategoriesWithIcons(validatedCategories, retainedIcons)
			if catErr != nil {
				return huma.Error422UnprocessableEntity(catErr.Error())
			}
			newCategories = normCats
			newCategoryIcons = normIcons
		case in.Body.CategoryIcons != nil:
			merged := ledger.CloneCategoryIcons(oldCategoryIcons)
			for k, v := range validatedCategoryIcons {
				resolved, catErr := ledger.ResolveCategory(k, oldCategories)
				if catErr != nil {
					return huma.Error422UnprocessableEntity(catErr.Error())
				}
				merged[resolved] = v
			}
			normCats, normIcons, catErr := ledger.NormalizeGroupCategoriesWithIcons(oldCategories, merged)
			if catErr != nil {
				return huma.Error422UnprocessableEntity(catErr.Error())
			}
			newCategories = normCats
			newCategoryIcons = normIcons
		}

		var didChange bool
		updated, didChange, body, err := s.applyGroupDetailsUpdateTx(ctx, conn, q, caller, group, newName, newIcon, newSimplify, newCurrency, newCategories, newCategoryIcons)
		if err != nil {
			return err
		}

		changed = didChange
		actorID = caller.ID
		groupName = updated.Name
		pushBody = body

		detail, err = loadGroupDetailTx(ctx, q, updated)
		return err
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("update group failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update group settings")
	}

	if changed {
		s.notifyGroupChanged(in.GroupID)
	}
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupSettingsURL(in.GroupID),
			Tag:   "group-" + in.GroupID,
		})
	}

	return &groupDetailOutput{Body: detail}, nil
}

func (s *server) applyGroupDetailsUpdateTx(
	ctx context.Context,
	conn *sql.Conn,
	q *sqlc.Queries,
	caller *sqlc.User,
	group sqlc.Group,
	newName, newIcon string,
	newSimplify bool,
	newCurrency string,
	newCategories []string,
	newCategoryIcons map[string]string,
) (sqlc.Group, bool, string, error) {
	oldSimplify := group.SimplifyDebts == 1
	oldCurrency := strings.TrimSpace(group.Currency)
	if oldCurrency == "" {
		oldCurrency = ledger.DefaultCurrency
	}
	oldCategories := parseGroupCategoriesJSON(group.CategoriesJson)
	oldCategoryIcons := parseGroupCategoryIconsJSON(group.CategoryIconsJson, oldCategories)

	catsChanged := !slices.Equal(oldCategories, newCategories)
	iconsChanged := !maps.Equal(oldCategoryIcons, newCategoryIcons)

	var changedFields []string
	if newName != group.Name {
		changedFields = append(changedFields, "name")
	}
	if newIcon != group.Icon {
		changedFields = append(changedFields, "icon")
	}
	if newSimplify != oldSimplify {
		changedFields = append(changedFields, "simplify debts")
	}
	if newCurrency != oldCurrency {
		changedFields = append(changedFields, "currency")
	}
	if catsChanged || iconsChanged {
		changedFields = append(changedFields, "categories")
	}

	if len(changedFields) == 0 {
		return group, false, "", nil
	}

	if newCurrency != oldCurrency {
		hasHistory, err := groupHasFinancialHistoryTx(ctx, conn, group.ID)
		if err != nil {
			return sqlc.Group{}, false, "", err
		}
		if hasHistory {
			return sqlc.Group{}, false, "", huma.Error409Conflict("cannot change group currency after expenses, settlements, refunds, recurring rules, or import drafts exist")
		}
	}

	simplifyInt := int64(0)
	if newSimplify {
		simplifyInt = 1
	}
	updated, err := q.UpdateGroupDetails(ctx, sqlc.UpdateGroupDetailsParams{
		Name:              newName,
		Icon:              newIcon,
		SimplifyDebts:     simplifyInt,
		CategoriesJson:    marshalJSONString(newCategories, "[]"),
		CategoryIconsJson: marshalJSONString(newCategoryIcons, "{}"),
		ID:                group.ID,
	})
	if err != nil {
		return sqlc.Group{}, false, "", err
	}
	if newCurrency != oldCurrency {
		updated, err = q.UpdateGroupCurrency(ctx, sqlc.UpdateGroupCurrencyParams{
			Currency: newCurrency,
			ID:       group.ID,
		})
		if err != nil {
			return sqlc.Group{}, false, "", err
		}
	}

	afterCats := parseGroupCategoriesJSON(updated.CategoriesJson)
	afterIcons := parseGroupCategoryIconsJSON(updated.CategoryIconsJson, afterCats)
	beforeState := groupDetailsAuditState{
		Name:          group.Name,
		Icon:          group.Icon,
		SimplifyDebts: oldSimplify,
		Currency:      oldCurrency,
		Categories:    oldCategories,
		CategoryIcons: oldCategoryIcons,
	}
	afterState := groupDetailsAuditState{
		Name:          updated.Name,
		Icon:          updated.Icon,
		SimplifyDebts: updated.SimplifyDebts == 1,
		Currency:      updated.Currency,
		Categories:    afterCats,
		CategoryIcons: afterIcons,
	}
	summary := fmt.Sprintf("%s updated group settings (%s)", caller.Name, strings.Join(changedFields, ", "))

	pushBody := formatGroupUpdatedPushBody(
		caller.Name,
		group.Name,
		updated.Name,
		group.Icon,
		updated.Icon,
		oldSimplify,
		afterState.SimplifyDebts,
		oldCurrency,
		afterState.Currency,
		oldCategories,
		afterState.Categories,
		oldCategoryIcons,
		afterState.CategoryIcons,
	)

	if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
		ID:          db.NewID(),
		GroupID:     group.ID,
		EntityType:  "group",
		EntityID:    group.ID,
		Action:      "group_updated",
		ActorUserID: caller.ID,
		Summary:     summary,
		BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
		AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
		CreatedAt:   db.NowRFC3339(),
	}); err != nil {
		return sqlc.Group{}, false, "", err
	}

	return updated, true, pushBody, nil
}

const maxPushBodyRunes = 240

func diffStringSlices(before, after []string) (added, removed []string) {
	beforeSet := make(map[string]struct{}, len(before))
	for _, s := range before {
		beforeSet[s] = struct{}{}
	}
	afterSet := make(map[string]struct{}, len(after))
	for _, s := range after {
		afterSet[s] = struct{}{}
	}
	seenAdded := make(map[string]struct{})
	for _, s := range after {
		if _, ok := beforeSet[s]; !ok {
			if _, dup := seenAdded[s]; !dup {
				seenAdded[s] = struct{}{}
				added = append(added, s)
			}
		}
	}
	seenRemoved := make(map[string]struct{})
	for _, s := range before {
		if _, ok := afterSet[s]; !ok {
			if _, dup := seenRemoved[s]; !dup {
				seenRemoved[s] = struct{}{}
				removed = append(removed, s)
			}
		}
	}
	return added, removed
}

func formatCategoryDiff(oldCats, newCats []string, oldIcons, newIcons map[string]string) string {
	added, removed := diffStringSlices(oldCats, newCats)
	parts := make([]string, 0, len(added)+len(removed))
	for _, c := range added {
		parts = append(parts, "+"+c)
	}
	for _, c := range removed {
		parts = append(parts, "-"+c)
	}
	if len(parts) == 0 {
		if !slices.Equal(oldCats, newCats) {
			return "reordered"
		}
		if !maps.Equal(oldIcons, newIcons) {
			return "updated icons"
		}
		return "reordered"
	}
	return strings.Join(parts, ", ")
}

func formatGroupUpdatedPushBody(
	actorName, oldName, newName, oldIcon, newIcon string,
	oldSimplify, newSimplify bool,
	oldCurrency, newCurrency string,
	oldCategories, newCategories []string,
	oldCategoryIcons, newCategoryIcons map[string]string,
) string {
	nameChanged := newName != oldName
	iconChanged := newIcon != oldIcon
	simplifyChanged := newSimplify != oldSimplify
	currencyChanged := newCurrency != oldCurrency
	catsChanged := !slices.Equal(oldCategories, newCategories) || !maps.Equal(oldCategoryIcons, newCategoryIcons)

	parts := make([]string, 0, 5)
	if nameChanged {
		parts = append(parts, "renamed")
	}
	if iconChanged {
		parts = append(parts, "icon")
	}
	if simplifyChanged {
		if newSimplify {
			parts = append(parts, "simplify debts on")
		} else {
			parts = append(parts, "simplify debts off")
		}
	}
	if currencyChanged {
		parts = append(parts, fmt.Sprintf("currency → %s", newCurrency))
	}
	if catsChanged {
		parts = append(parts, fmt.Sprintf("categories (%s)", formatCategoryDiff(oldCategories, newCategories, oldCategoryIcons, newCategoryIcons)))
	}

	switch len(parts) {
	case 0:
		return ""
	case 1:
		switch {
		case nameChanged:
			return fmt.Sprintf("%s renamed group to %s", actorName, newName)
		case iconChanged:
			if newIcon != "" {
				return fmt.Sprintf("%s changed %s icon to %s", actorName, newName, newIcon)
			}
			return fmt.Sprintf("%s cleared %s icon", actorName, newName)
		case simplifyChanged:
			if newSimplify {
				return fmt.Sprintf("%s turned on Simplify Debts for %s", actorName, newName)
			}
			return fmt.Sprintf("%s turned off Simplify Debts for %s", actorName, newName)
		case currencyChanged:
			return fmt.Sprintf("%s changed %s currency from %s to %s", actorName, newName, oldCurrency, newCurrency)
		case catsChanged:
			return fmt.Sprintf("%s updated %s categories (%s)", actorName, newName, formatCategoryDiff(oldCategories, newCategories, oldCategoryIcons, newCategoryIcons))
		}
	}
	return fmt.Sprintf("%s updated %s: %s", actorName, newName, strings.Join(parts, ", "))
}

type groupDefaultSplitAuditState struct {
	DefaultSplitMode   string                `json:"default_split_mode"`
	DefaultSplitConfig DefaultSplitConfigDTO `json:"default_split_config"`
}

func (s *server) handleUpdateGroupDefaultSplit(ctx context.Context, in *updateDefaultSplitInput) (*groupDetailOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}

	mode := strings.TrimSpace(in.Body.DefaultSplitMode)
	var (
		detail    GroupDetailDTO
		actorID   string
		groupName string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}

		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}

		cfgJSON, err := validateAndMarshalDefaultSplit(mode, in.Body.DefaultSplitConfig, members.IDs)
		if err != nil {
			return huma.Error422UnprocessableEntity(err.Error())
		}

		oldMode := group.DefaultSplitMode
		oldCfg := groupSummaryFromModel(group).DefaultSplitConfig
		var newCfg DefaultSplitConfigDTO
		if err := json.Unmarshal([]byte(cfgJSON), &newCfg); err != nil {
			return err
		}

		if defaultSplitEqual(oldMode, oldCfg, mode, newCfg, members.IDs) {
			detail, err = loadGroupDetailTx(ctx, q, group)
			return err
		}

		updated, err := q.UpdateGroupDefaultSplit(ctx, sqlc.UpdateGroupDefaultSplitParams{
			DefaultSplitMode:       mode,
			DefaultSplitConfigJson: cfgJSON,
			ID:                     group.ID,
		})
		if err != nil {
			return err
		}

		beforeState := groupDefaultSplitAuditState{
			DefaultSplitMode:   oldMode,
			DefaultSplitConfig: oldCfg,
		}
		afterState := groupDefaultSplitAuditState{
			DefaultSplitMode:   updated.DefaultSplitMode,
			DefaultSplitConfig: groupSummaryFromModel(updated).DefaultSplitConfig,
		}
		oldDesc := formatDefaultSplitSummary(beforeState.DefaultSplitMode, beforeState.DefaultSplitConfig, members.Names, members.IDs)
		newDesc := formatDefaultSplitSummary(afterState.DefaultSplitMode, afterState.DefaultSplitConfig, members.Names, members.IDs)
		summary := fmt.Sprintf("%s changed default split from %s to %s", caller.Name, oldDesc, newDesc)

		actorID = caller.ID
		groupName = updated.Name
		pushBody = fmt.Sprintf("%s changed %s default split to %s", caller.Name, updated.Name, newDesc)

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "group",
			EntityID:    group.ID,
			Action:      "default_split_updated",
			ActorUserID: caller.ID,
			Summary:     summary,
			BeforeJson:  sql.NullString{String: marshalJSONString(beforeState, "{}"), Valid: true},
			AfterJson:   sql.NullString{String: marshalJSONString(afterState, "{}"), Valid: true},
			CreatedAt:   db.NowRFC3339(),
		}); err != nil {
			return err
		}

		detail, err = loadGroupDetailTx(ctx, q, updated)
		return err
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("update group default split failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update default split")
	}

	s.notifyGroupChanged(in.GroupID)
	if pushBody != "" {
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupSettingsURL(in.GroupID),
			Tag:   "group-" + in.GroupID,
		})
	}

	return &groupDetailOutput{Body: detail}, nil
}

func defaultSplitEqual(oldMode string, oldCfg DefaultSplitConfigDTO, newMode string, newCfg DefaultSplitConfigDTO, memberIDs []string) bool {
	if oldMode != newMode {
		return false
	}
	switch ledger.SplitMode(newMode) {
	case ledger.SplitEqual:
		oldParts := normalizeEqualParticipants(oldCfg.Participants, memberIDs)
		newParts := normalizeEqualParticipants(newCfg.Participants, memberIDs)
		return slices.Equal(oldParts, newParts)
	case ledger.SplitPercent:
		return floatMapsEqual(oldCfg.Percents, newCfg.Percents)
	case ledger.SplitShares:
		return floatMapsEqual(oldCfg.Shares, newCfg.Shares)
	default:
		return false
	}
}

func normalizeEqualParticipants(participants []string, memberIDs []string) []string {
	src := participants
	if len(src) == 0 {
		src = memberIDs
	}
	seen := make(map[string]struct{}, len(src))
	out := make([]string, 0, len(src))
	for _, id := range src {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func normalizeNonNegZero(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}

func floatMapsEqual(a, b map[string]float64) bool {
	for k, va := range a {
		if math.Abs(va-b[k]) > 1e-6 {
			return false
		}
	}
	for k, vb := range b {
		if _, ok := a[k]; !ok && math.Abs(vb) > 1e-6 {
			return false
		}
	}
	return true
}

func formatDefaultSplitSummary(mode string, cfg DefaultSplitConfigDTO, memberNames map[string]string, memberIDs []string) string {
	sortByName := func(ids []string) []string {
		sorted := slices.Clone(ids)
		slices.SortFunc(sorted, func(a, b string) int {
			na := strings.ToLower(memberDisplayName(memberNames, a))
			nb := strings.ToLower(memberDisplayName(memberNames, b))
			if na != nb {
				return strings.Compare(na, nb)
			}
			return strings.Compare(a, b)
		})
		return sorted
	}

	switch ledger.SplitMode(mode) {
	case ledger.SplitEqual:
		parts := normalizeEqualParticipants(cfg.Participants, memberIDs)
		allParts := normalizeEqualParticipants(nil, memberIDs)
		if slices.Equal(parts, allParts) {
			return "equal (all members)"
		}
		names := make([]string, 0, len(parts))
		for _, id := range sortByName(parts) {
			names = append(names, memberDisplayName(memberNames, id))
		}
		return fmt.Sprintf("equal (%s)", strings.Join(names, ", "))
	case ledger.SplitPercent:
		ids := make([]string, 0, len(cfg.Percents))
		for id := range cfg.Percents {
			ids = append(ids, id)
		}
		parts := make([]string, 0, len(ids))
		for _, id := range sortByName(ids) {
			val := normalizeNonNegZero(cfg.Percents[id])
			parts = append(parts, fmt.Sprintf("%s %s%%", memberDisplayName(memberNames, id), strconv.FormatFloat(val, 'f', -1, 64)))
		}
		return fmt.Sprintf("percent (%s)", strings.Join(parts, ", "))
	case ledger.SplitShares:
		ids := make([]string, 0, len(cfg.Shares))
		for id := range cfg.Shares {
			ids = append(ids, id)
		}
		parts := make([]string, 0, len(ids))
		for _, id := range sortByName(ids) {
			val := normalizeNonNegZero(cfg.Shares[id])
			parts = append(parts, fmt.Sprintf("%s %s", memberDisplayName(memberNames, id), strconv.FormatFloat(val, 'f', -1, 64)))
		}
		return fmt.Sprintf("shares (%s)", strings.Join(parts, ", "))
	default:
		if strings.TrimSpace(mode) == "" {
			return "unknown"
		}
		return mode
	}
}

func memberDisplayName(memberNames map[string]string, userID string) string {
	if name := strings.TrimSpace(memberNames[userID]); name != "" {
		return name
	}
	return "member"
}

func (s *server) handleAddGroupMember(ctx context.Context, in *addGroupMemberInput) (*groupDetailOutput, error) {
	_, group, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}

	userID := strings.TrimSpace(in.Body.UserID)
	email := strings.ToLower(strings.TrimSpace(in.Body.Email))
	if userID == "" && email == "" {
		return nil, huma.Error400BadRequest("user_id or email is required")
	}

	var target sqlc.User
	if userID != "" {
		target, err = s.deps.Queries.GetUserByID(ctx, userID)
	} else {
		target, err = s.deps.Queries.GetUserByEmail(ctx, email)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if userID != "" {
				return nil, huma.Error404NotFound("member user not found")
			}
			return nil, huma.Error404NotFound(formatMissingAddMemberEmailError(email))
		}
		log.Printf("lookup user to add to group failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to look up user")
	}

	if target.IsStub == 1 {
		return nil, huma.Error422UnprocessableEntity("placeholder users cannot be added directly")
	}

	alreadyMember, err := s.deps.Queries.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
		GroupID: group.ID,
		UserID:  target.ID,
	})
	if err != nil {
		log.Printf("check existing membership failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to check membership")
	}
	if alreadyMember {
		return nil, huma.Error409Conflict("user is already a member of this group")
	}

	if err := s.deps.Queries.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
		GroupID:  group.ID,
		UserID:   target.ID,
		Role:     "member",
		JoinedAt: db.NowRFC3339(),
	}); err != nil {
		if isSQLiteUniqueConstraintError(err) {
			return nil, huma.Error409Conflict("user is already a member of this group")
		}
		log.Printf("add group member failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to add group member")
	}

	s.notifyGroupChanged(group.ID)
	detail, err := s.loadGroupDetail(ctx, group)
	if err != nil {
		log.Printf("load group detail after add member failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group")
	}
	return &groupDetailOutput{Body: detail}, nil
}

func validateAndMarshalDefaultSplit(mode string, dto DefaultSplitConfigDTO, memberIDs []string) (string, error) {
	splitMode := ledger.SplitMode(mode)
	var sanitized DefaultSplitConfigDTO
	switch splitMode {
	case ledger.SplitEqual:
		sanitized.Participants = dto.Participants
	case ledger.SplitPercent:
		sanitized.Percents = dto.Percents
	case ledger.SplitShares:
		sanitized.Shares = dto.Shares
	}

	cfg := ledger.DefaultSplitConfig{
		Mode:         splitMode,
		Participants: sanitized.Participants,
		Percents:     sanitized.Percents,
		Shares:       sanitized.Shares,
	}
	if err := ledger.ValidateDefaultSplitConfig(cfg, memberIDs); err != nil {
		return "", err
	}
	raw, err := json.Marshal(sanitized)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
