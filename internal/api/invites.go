package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	inviteTokenBytes        = 32
	inviteTTL               = 7 * 24 * time.Hour
	maxInviteCreatesPerHour = 20
	inviteCreateRateWindow  = time.Hour
	maxInviteAccessesPerMin = 30
	inviteAccessRateWindow  = time.Minute
)

var inviteTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)

// GroupInviteCreatedDTO returns a newly minted single-use invite link.
// The raw token is returned only once here and is never stored or logged.
type GroupInviteCreatedDTO struct {
	ID        string `json:"id"`
	GroupID   string `json:"group_id"`
	GroupName string `json:"group_name"`
	Token     string `json:"token"`
	InviteURL string `json:"invite_url"`
	ExpiresAt string `json:"expires_at"`
}

// InvitePreviewDTO describes a single-use invite link for an authenticated viewer.
type InvitePreviewDTO struct {
	GroupName     string `json:"group_name"`
	GroupIcon     string `json:"group_icon"`
	InvitedByName string `json:"invited_by_name"`
	ExpiresAt     string `json:"expires_at"`
	Status        string `json:"status" enum:"valid,expired,used,revoked"`
	AlreadyMember bool   `json:"already_member"`
}

type createInviteOutput struct {
	Body GroupInviteCreatedDTO
}

type inviteTokenPathInput struct {
	Token string `path:"token" doc:"Opaque single-use invite token"`
}

type invitePreviewOutput struct {
	Body InvitePreviewDTO
}

type acceptInviteOutput struct {
	Body struct {
		Group GroupDetailDTO `json:"group"`
	}
}

func (s *server) registerInviteRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID:   "create-group-invite",
		Method:        http.MethodPost,
		Path:          "/api/groups/{groupId}/invites",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create single-use group invite link",
		Description:   "Generates a cryptographically random 7-day single-use invite token. Only its SHA-256 hash is stored.",
		Tags:          []string{"Groups"},
	}, s.handleCreateGroupInvite)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-invite",
		Method:      http.MethodGet,
		Path:        "/api/invites/{token}",
		Summary:     "Preview group invite",
		Description: "Returns safe preview metadata and validity status for an invite link.",
		Tags:        []string{"Groups"},
	}, s.handleGetInvite)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "accept-invite",
		Method:      http.MethodPost,
		Path:        "/api/invites/{token}/accept",
		Summary:     "Accept group invite",
		Description: "Atomically consumes a valid single-use invite link and adds the caller to the group.",
		Tags:        []string{"Groups"},
	}, s.handleAcceptInvite)
}

func hashInviteToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateInviteToken() (raw string, tokenHash string, err error) {
	buf := make([]byte, inviteTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, hashInviteToken(raw), nil
}

func inviteStatus(row sqlc.GetGroupInviteByTokenHashRow, now string) string {
	switch {
	case row.RevokedAt.Valid:
		return "revoked"
	case row.AcceptedAt.Valid:
		return "used"
	case row.ExpiresAt <= now:
		return "expired"
	default:
		return "valid"
	}
}

func inviteTerminalStatusError(status string) error {
	switch status {
	case "revoked":
		return huma.Error410Gone("this invite link has been revoked")
	case "used":
		return huma.Error409Conflict("this invite link has already been used")
	case "expired":
		return huma.Error410Gone("this invite link has expired")
	default:
		return nil
	}
}

func (s *server) handleCreateGroupInvite(ctx context.Context, in *groupPathInput) (*createInviteOutput, error) {
	caller, _, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}
	if err := checkRateLimit(s.inviteCreateLimiter, caller.ID, "too many invite links created"); err != nil {
		return nil, err
	}

	rawToken, tokenHash, err := generateInviteToken()
	if err != nil {
		log.Printf("generate invite token failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to generate invite link")
	}

	var dto GroupInviteCreatedDTO
	err = s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		callerTx, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		nowTime := time.Now().UTC()
		now := nowTime.Format(db.FixedWidthRFC3339Layout)
		expiresAt := nowTime.Add(inviteTTL).Format(db.FixedWidthRFC3339Layout)

		created, err := q.CreateGroupInvite(ctx, sqlc.CreateGroupInviteParams{
			ID:        db.NewID(),
			GroupID:   group.ID,
			TokenHash: tokenHash,
			CreatedBy: callerTx.ID,
			ExpiresAt: expiresAt,
			CreatedAt: now,
		})
		if err != nil {
			return err
		}

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "group",
			EntityID:    group.ID,
			Action:      "invite_created",
			ActorUserID: callerTx.ID,
			Summary:     fmt.Sprintf("%s created an invite link for %s", callerTx.Name, group.Name),
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		dto = GroupInviteCreatedDTO{
			ID:        created.ID,
			GroupID:   group.ID,
			GroupName: group.Name,
			Token:     rawToken,
			InviteURL: "/invite/" + rawToken,
			ExpiresAt: created.ExpiresAt,
		}
		return nil
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("create group invite failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to create invite link")
	}

	return &createInviteOutput{Body: dto}, nil
}

func (s *server) handleGetInvite(ctx context.Context, in *inviteTokenPathInput) (*invitePreviewOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}
	if err := checkRateLimit(s.inviteAccessLimiter, caller.ID, "too many invite lookup requests"); err != nil {
		return nil, err
	}

	token := strings.TrimSpace(in.Token)
	if !inviteTokenRe.MatchString(token) {
		return nil, huma.Error404NotFound("invite link not found")
	}

	row, err := s.deps.Queries.GetGroupInviteByTokenHash(ctx, hashInviteToken(token))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("invite link not found")
		}
		log.Printf("lookup group invite failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load invite link")
	}

	alreadyMember, err := s.deps.Queries.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
		GroupID: row.GroupID,
		UserID:  caller.ID,
	})
	if err != nil {
		log.Printf("check invite membership failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to check group membership")
	}

	return &invitePreviewOutput{
		Body: InvitePreviewDTO{
			GroupName:     row.GroupName,
			GroupIcon:     row.GroupIcon,
			InvitedByName: row.InvitedByName,
			ExpiresAt:     row.ExpiresAt,
			Status:        inviteStatus(row, db.NowRFC3339()),
			AlreadyMember: alreadyMember,
		},
	}, nil
}

func (s *server) handleAcceptInvite(ctx context.Context, in *inviteTokenPathInput) (*acceptInviteOutput, error) {
	caller, ok := auth.UserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if s.deps.DB == nil || s.deps.Queries == nil {
		return nil, huma.Error503ServiceUnavailable("database unavailable")
	}
	if err := checkRateLimit(s.inviteAccessLimiter, caller.ID, "too many invite accept requests"); err != nil {
		return nil, err
	}

	token := strings.TrimSpace(in.Token)
	if !inviteTokenRe.MatchString(token) {
		return nil, huma.Error404NotFound("invite link not found")
	}
	tokenHash := hashInviteToken(token)

	// Non-transactional pre-check rejects unknown/terminal tokens before acquiring BEGIN IMMEDIATE.
	preRow, preErr := s.deps.Queries.GetGroupInviteByTokenHash(ctx, tokenHash)
	if preErr != nil {
		if errors.Is(preErr, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("invite link not found")
		}
		log.Printf("pre-check group invite failed: %v", preErr)
		return nil, huma.Error500InternalServerError("failed to load invite link")
	}
	if termErr := inviteTerminalStatusError(inviteStatus(preRow, db.NowRFC3339())); termErr != nil {
		return nil, termErr
	}

	var (
		detail    GroupDetailDTO
		groupID   string
		groupName string
		actorID   string
		pushBody  string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		callerTx, ok := auth.UserFromContext(ctx)
		if !ok {
			return huma.Error401Unauthorized("authentication required")
		}
		row, err := q.GetGroupInviteByTokenHash(ctx, tokenHash)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("invite link not found")
			}
			return err
		}

		now := db.NowRFC3339()
		if termErr := inviteTerminalStatusError(inviteStatus(row, now)); termErr != nil {
			return termErr
		}

		alreadyMember, err := q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{
			GroupID: row.GroupID,
			UserID:  callerTx.ID,
		})
		if err != nil {
			return err
		}
		if alreadyMember {
			// Do not consume the single-use invite when an existing member clicks it.
			return huma.Error409Conflict("you are already a member of this group")
		}

		if _, err := q.AcceptGroupInvite(ctx, sqlc.AcceptGroupInviteParams{
			AcceptedBy: sql.NullString{String: callerTx.ID, Valid: true},
			AcceptedAt: sql.NullString{String: now, Valid: true},
			ID:         row.ID,
			ExpiresAt:  now,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error409Conflict("this invite link is no longer valid")
			}
			return err
		}

		if err := q.AddGroupMember(ctx, sqlc.AddGroupMemberParams{
			GroupID:  row.GroupID,
			UserID:   callerTx.ID,
			Role:     "member",
			JoinedAt: now,
		}); err != nil {
			if isSQLiteUniqueConstraintError(err) {
				return huma.Error409Conflict("you are already a member of this group")
			}
			return err
		}

		joinSummary := fmt.Sprintf("%s joined %s via invite link", callerTx.Name, row.GroupName)
		groupID = row.GroupID
		groupName = row.GroupName
		actorID = callerTx.ID
		pushBody = joinSummary

		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     row.GroupID,
			EntityType:  "group",
			EntityID:    row.GroupID,
			Action:      "member_joined",
			ActorUserID: callerTx.ID,
			Summary:     joinSummary,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{},
			CreatedAt:   now,
		}); err != nil {
			return err
		}

		group, err := q.GetGroupByID(ctx, row.GroupID)
		if err != nil {
			return err
		}
		detail, err = loadGroupDetailTx(ctx, q, group)
		return err
	})
	if err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("accept invite failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to accept invite link")
	}

	s.notifyGroupChanged(groupID)
	if pushBody != "" {
		s.notifyGroupImmediate(ctx, groupID, actorID, push.Message{
			Title: groupName,
			Body:  truncateRunes(pushBody, maxPushBodyRunes),
			URL:   groupSettingsURL(groupID),
			Tag:   "group-" + groupID,
		})
	}

	out := &acceptInviteOutput{}
	out.Body.Group = detail
	return out, nil
}

func loadGroupDetailTx(ctx context.Context, q *sqlc.Queries, group sqlc.Group) (GroupDetailDTO, error) {
	rows, err := q.ListGroupMembers(ctx, group.ID)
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
