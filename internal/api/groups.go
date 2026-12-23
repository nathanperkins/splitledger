package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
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
	CreatedAt          string                `json:"created_at" doc:"Creation timestamp (RFC3339)"`
}

// GroupMemberDTO describes a member inside a group detail response.
type GroupMemberDTO struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Name        string `json:"name"`
	AvatarURL   string `json:"avatar_url"`
	VenmoHandle string `json:"venmo_handle"`
	Role        string `json:"role" enum:"owner,member"`
	JoinedAt    string `json:"joined_at"`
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
		MemberIDs          []string              `json:"member_ids,omitempty" maxItems:"50" doc:"Existing user IDs to include in addition to the caller"`
		MemberEmails       []string              `json:"member_emails,omitempty" maxItems:"50" doc:"Existing user emails to include in addition to the caller"`
		DefaultSplitMode   string                `json:"default_split_mode,omitempty" enum:"equal,percent,shares" doc:"Default split mode: equal, percent, or shares"`
		DefaultSplitConfig DefaultSplitConfigDTO `json:"default_split_config,omitempty" doc:"Default split rule parameters"`
	}
}

type groupPathInput struct {
	GroupID string `path:"groupId" doc:"Group identifier"`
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

func groupSummaryFromModel(g sqlc.Group) GroupSummaryDTO {
	var cfg DefaultSplitConfigDTO
	if strings.TrimSpace(g.DefaultSplitConfigJson) != "" {
		_ = json.Unmarshal([]byte(g.DefaultSplitConfigJson), &cfg)
	}
	return GroupSummaryDTO{
		ID:                 g.ID,
		Name:               g.Name,
		Icon:               g.Icon,
		DefaultSplitMode:   g.DefaultSplitMode,
		DefaultSplitConfig: cfg,
		SimplifyDebts:      g.SimplifyDebts == 1,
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
		members = append(members, GroupMemberDTO{
			ID:          m.ID,
			Email:       m.Email,
			Name:        m.Name,
			AvatarURL:   m.AvatarUrl,
			VenmoHandle: m.VenmoHandle,
			Role:        m.Role,
			JoinedAt:    m.JoinedAt,
		})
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

	name := strings.TrimSpace(in.Body.Name)
	if name == "" {
		return nil, huma.Error422UnprocessableEntity("group name must not be empty")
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
				return nil, huma.Error404NotFound("member user not found")
			}
			log.Printf("lookup member by id failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to look up member")
		}
		if _, dup := seen[member.ID]; !dup {
			seen[member.ID] = struct{}{}
			memberIDs = append(memberIDs, member.ID)
		}
	}

	for _, rawEmail := range in.Body.MemberEmails {
		email := strings.ToLower(strings.TrimSpace(rawEmail))
		if email == "" {
			return nil, huma.Error400BadRequest("member_emails must not contain empty values")
		}
		member, err := s.deps.Queries.GetUserByEmail(ctx, email)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, huma.Error404NotFound("member user not found")
			}
			log.Printf("lookup member by email failed: %v", err)
			return nil, huma.Error500InternalServerError("failed to look up member")
		}
		if _, dup := seen[member.ID]; !dup {
			seen[member.ID] = struct{}{}
			memberIDs = append(memberIDs, member.ID)
		}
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
		Icon:                   strings.TrimSpace(in.Body.Icon),
		DefaultSplitMode:       mode,
		DefaultSplitConfigJson: cfgJSON,
		SimplifyDebts:          simplify,
		CreatedAt:              now,
	})
	if err != nil {
		_ = tx.Rollback()
		log.Printf("create group insert failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create group")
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

func (s *server) handleUpdateGroupDefaultSplit(ctx context.Context, in *updateDefaultSplitInput) (*groupDetailOutput, error) {
	_, group, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}

	members, err := s.deps.Queries.ListGroupMembers(ctx, group.ID)
	if err != nil {
		log.Printf("list group members for default split failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group members")
	}
	memberIDs := make([]string, 0, len(members))
	for _, m := range members {
		memberIDs = append(memberIDs, m.ID)
	}

	mode := strings.TrimSpace(in.Body.DefaultSplitMode)
	cfgJSON, err := validateAndMarshalDefaultSplit(mode, in.Body.DefaultSplitConfig, memberIDs)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}

	updated, err := s.deps.Queries.UpdateGroupDefaultSplit(ctx, sqlc.UpdateGroupDefaultSplitParams{
		DefaultSplitMode:       mode,
		DefaultSplitConfigJson: cfgJSON,
		ID:                     group.ID,
	})
	if err != nil {
		log.Printf("update group default split failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update default split")
	}

	detail, err := s.loadGroupDetail(ctx, updated)
	if err != nil {
		log.Printf("load updated group detail failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group")
	}
	return &groupDetailOutput{Body: detail}, nil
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
			return nil, huma.Error404NotFound("user not found")
		}
		log.Printf("lookup user to add to group failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to look up user")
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
