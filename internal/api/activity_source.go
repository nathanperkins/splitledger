package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"unicode"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

const (
	activitySourceWeb = "web"
	activitySourceMCP = "mcp"
)

var validActivitySources = map[string]struct{}{
	activitySourceWeb: {},
	activitySourceMCP: {},
}

// sanitizeOAuthClientName strips Unicode control, format (bidi overrides and
// zero-width characters), and line/paragraph separators, collapses whitespace
// runs to single ASCII spaces, trims, and caps length at MaxOAuthClientNameRunes.
func sanitizeOAuthClientName(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r == '\u2028' || r == '\u2029' || unicode.IsSpace(r):
			b.WriteByte(' ')
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	collapsed := strings.Join(strings.Fields(b.String()), " ")
	return truncateRunes(collapsed, auth.MaxOAuthClientNameRunes)
}

// recordActivityLog stamps source ('web' or 'mcp') and, for OAuth/MCP requests,
// snapshots the sanitized OAuth client name at write time so revoked grants keep their label.
func recordActivityLog(ctx context.Context, q *sqlc.Queries, arg sqlc.CreateActivityLogParams) (sqlc.ActivityLog, error) {
	if arg.Source.Valid {
		normalized := strings.ToLower(strings.TrimSpace(arg.Source.String))
		if normalized == "" {
			arg.Source = sql.NullString{}
		} else {
			arg.Source = sql.NullString{String: normalized, Valid: true}
			if normalized == activitySourceWeb {
				arg.OauthClientName = sql.NullString{}
			} else if arg.OauthClientName.Valid {
				if cleaned := sanitizeOAuthClientName(arg.OauthClientName.String); cleaned != "" {
					arg.OauthClientName = sql.NullString{String: cleaned, Valid: true}
				} else {
					arg.OauthClientName = sql.NullString{}
				}
			}
		}
	}

	if !arg.Source.Valid {
		if grantID, ok := auth.OAuthGrantIDFromContext(ctx); ok {
			arg.Source = sql.NullString{String: activitySourceMCP, Valid: true}
			if arg.OauthClientName.Valid {
				if cleaned := sanitizeOAuthClientName(arg.OauthClientName.String); cleaned != "" {
					arg.OauthClientName = sql.NullString{String: cleaned, Valid: true}
				} else {
					arg.OauthClientName = sql.NullString{}
				}
			}
			if !arg.OauthClientName.Valid {
				clientName, err := q.GetOAuthClientNameByGrantID(ctx, grantID)
				if err != nil {
					if !errors.Is(err, sql.ErrNoRows) {
						slog.WarnContext(ctx, "activity log oauth client name lookup failed", "grant_id", grantID, "err", err)
						if ctx.Err() != nil {
							return sqlc.ActivityLog{}, err
						}
					}
					arg.OauthClientName = sql.NullString{}
				} else if cleaned := sanitizeOAuthClientName(clientName); cleaned != "" {
					arg.OauthClientName = sql.NullString{String: cleaned, Valid: true}
				} else {
					arg.OauthClientName = sql.NullString{}
				}
			}
		} else {
			arg.Source = sql.NullString{String: activitySourceWeb, Valid: true}
			arg.OauthClientName = sql.NullString{}
		}
	}
	return q.CreateActivityLog(ctx, arg)
}

func activityLogMatchesSource(source sql.NullString, filter string) bool {
	if filter == "" {
		return true
	}
	val := ""
	if source.Valid {
		val = strings.ToLower(strings.TrimSpace(source.String))
	}
	switch filter {
	case activitySourceWeb:
		// Legacy pre-025 rows (NULL source) are grouped with manual/web entries
		// so filtering by Manual never hides historical activity.
		return val == activitySourceWeb || val == ""
	case activitySourceMCP:
		return val == activitySourceMCP
	default:
		return false
	}
}

func nullStringValue(ns sql.NullString) string {
	if !ns.Valid {
		return ""
	}
	return ns.String
}
