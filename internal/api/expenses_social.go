package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/push"
)

func (s *server) handleCreateComment(ctx context.Context, in *createCommentInput) (*createCommentOutput, error) {
	return s.createCommentWithGuard(ctx, in, nil)
}

func (s *server) createCommentWithGuard(ctx context.Context, in *createCommentInput, guard expenseWindowGuard) (*createCommentOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	body := strings.TrimSpace(in.Body.Body)
	if body == "" {
		return nil, huma.Error422UnprocessableEntity("comment body must not be empty")
	}

	var (
		created    sqlc.ExpenseComment
		callerID   string
		callerName string
		groupName  string
		expDesc    string
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		callerID = caller.ID
		callerName = caller.Name
		groupName = group.Name

		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      in.ExpenseID,
			GroupID: group.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("expense not found")
			}
			return err
		}
		if guard != nil {
			splitRows, err := q.ListExpenseSplits(ctx, exp.ID)
			if err != nil {
				return err
			}
			if err := guard(ctx, q, caller, group, exp, splitRows); err != nil {
				return err
			}
		}
		if exp.DeletedAt.Valid {
			return huma.Error409Conflict("cannot comment on a deleted expense")
		}
		expDesc = expenseDisplayTitle(exp.Payee, exp.Description)

		now := db.NowRFC3339()
		c, err := q.CreateExpenseComment(ctx, sqlc.CreateExpenseCommentParams{
			ID:        db.NewID(),
			ExpenseID: exp.ID,
			UserID:    caller.ID,
			Body:      body,
			CreatedAt: now,
		})
		if err != nil {
			return err
		}
		if _, err := recordActivityLog(ctx, q, sqlc.CreateActivityLogParams{
			ID:          db.NewID(),
			GroupID:     group.ID,
			EntityType:  "expense",
			EntityID:    exp.ID,
			Action:      "comment",
			ActorUserID: caller.ID,
			Summary:     body,
			BeforeJson:  sql.NullString{},
			AfterJson:   sql.NullString{},
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		created = c
		return nil
	})
	if err != nil {
		if errors.Is(err, errMCPOutsideWindow) {
			return nil, err
		}
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("create comment failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to add comment")
	}

	s.notifyGroupChanged(in.GroupID)
	s.notifyGroup(ctx, in.GroupID, callerID, push.Message{
		Title: groupName,
		Body:  fmt.Sprintf("%s commented on %s: %s", callerName, expDesc, truncateRunes(body, 120)),
		URL:   expenseURL(in.GroupID, created.ExpenseID),
		Tag:   "comment-" + created.ExpenseID,
	})

	return &createCommentOutput{
		Body: ExpenseCommentDTO{
			ID:        created.ID,
			ExpenseID: created.ExpenseID,
			UserID:    created.UserID,
			UserName:  callerName,
			Body:      created.Body,
			CreatedAt: created.CreatedAt,
			Reactions: []ReactionGroupDTO{},
		},
	}, nil
}

func verifyReactionTargetInGroup(ctx context.Context, q *sqlc.Queries, groupID, entityType, entityID string) (string, string, error) {
	switch entityType {
	case "expense":
		exp, err := q.GetExpenseInGroup(ctx, sqlc.GetExpenseInGroupParams{
			ID:      entityID,
			GroupID: groupID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", "", huma.Error404NotFound("expense not found in group")
			}
			return "", "", err
		}
		return expenseDisplayTitle(exp.Payee, exp.Description), exp.ID, nil
	case "comment":
		c, err := q.GetExpenseCommentInGroup(ctx, sqlc.GetExpenseCommentInGroupParams{
			ID:      entityID,
			GroupID: groupID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", "", huma.Error404NotFound("comment not found in group")
			}
			return "", "", err
		}
		return "a comment", c.ExpenseID, nil
	default:
		return "", "", huma.Error422UnprocessableEntity("entity_type must be expense or comment")
	}
}

func (s *server) handleAddReaction(ctx context.Context, in *reactionInput) (*reactionOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	entityType := strings.TrimSpace(in.Body.EntityType)
	entityID := strings.TrimSpace(in.Body.EntityID)
	emoji := strings.TrimSpace(in.Body.Emoji)
	if emoji == "" {
		return nil, huma.Error422UnprocessableEntity("emoji must not be empty")
	}

	var (
		reactions     []ReactionGroupDTO
		actorID       string
		actorName     string
		groupName     string
		targetLabel   string
		expenseID     string
		reactionAdded bool
	)
	err := s.runWriteTx(ctx, func(ctx context.Context, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		actorID = caller.ID
		actorName = caller.Name
		groupName = group.Name
		label, expID, err := verifyReactionTargetInGroup(ctx, q, group.ID, entityType, entityID)
		if err != nil {
			return err
		}
		targetLabel = label
		expenseID = expID
		inserted, err := q.AddReaction(ctx, sqlc.AddReactionParams{
			ID:         db.NewID(),
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
			UserID:     caller.ID,
			Emoji:      emoji,
			CreatedAt:  db.NowRFC3339(),
		})
		if err != nil {
			return err
		}
		reactionAdded = inserted > 0
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListReactionsForEntity(ctx, sqlc.ListReactionsForEntityParams{
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
		})
		if err != nil {
			return err
		}
		reactions = groupReactions(rows, members.Names, caller.ID)
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "add reaction failed", "failed to add reaction")
	}

	if reactionAdded {
		s.notifyGroupChanged(in.GroupID)
		s.notifyGroup(ctx, in.GroupID, actorID, push.Message{
			Title: groupName,
			Body:  fmt.Sprintf("%s reacted %s to %s", actorName, emoji, targetLabel),
			URL:   expenseURL(in.GroupID, expenseID),
			Tag:   "reaction-" + expenseID,
		})
	}

	out := &reactionOutput{}
	out.Body.EntityType = entityType
	out.Body.EntityID = entityID
	out.Body.Reactions = reactions
	return out, nil
}

func (s *server) handleDeleteReaction(ctx context.Context, in *reactionInput) (*reactionOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	entityType := strings.TrimSpace(in.Body.EntityType)
	entityID := strings.TrimSpace(in.Body.EntityID)
	emoji := strings.TrimSpace(in.Body.Emoji)
	if emoji == "" {
		return nil, huma.Error422UnprocessableEntity("emoji must not be empty")
	}

	var reactions []ReactionGroupDTO
	var reactionDeleted bool
	err := s.runWriteConnTx(ctx, func(ctx context.Context, conn *sql.Conn, q *sqlc.Queries) error {
		caller, group, err := s.requireGroupMemberTx(ctx, q, in.GroupID)
		if err != nil {
			return err
		}
		if _, _, err := verifyReactionTargetInGroup(ctx, q, group.ID, entityType, entityID); err != nil {
			return err
		}
		n, err := q.DeleteReaction(ctx, sqlc.DeleteReactionParams{
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
			UserID:     caller.ID,
			Emoji:      emoji,
		})
		if err != nil {
			return err
		}
		reactionDeleted = n > 0
		members, err := loadGroupMembersData(ctx, q, group.ID)
		if err != nil {
			return err
		}
		rows, err := q.ListReactionsForEntity(ctx, sqlc.ListReactionsForEntityParams{
			GroupID:    group.ID,
			EntityType: entityType,
			EntityID:   entityID,
		})
		if err != nil {
			return err
		}
		reactions = groupReactions(rows, members.Names, caller.ID)
		return nil
	})
	if err != nil {
		return nil, mapTxError(err, "delete reaction failed", "failed to remove reaction")
	}

	if reactionDeleted {
		s.notifyGroupChanged(in.GroupID)
	}
	out := &reactionOutput{}
	out.Body.EntityType = entityType
	out.Body.EntityID = entityID
	out.Body.Reactions = reactions
	return out, nil
}
