package auth

import (
	"context"
	"net/http"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

type userContextKey struct{}

// WithUser attaches u to ctx.
func WithUser(ctx context.Context, u *sqlc.User) context.Context {
	return context.WithValue(ctx, userContextKey{}, u)
}

// UserFromContext returns the authenticated user attached to ctx, if any.
func UserFromContext(ctx context.Context) (*sqlc.User, bool) {
	u, ok := ctx.Value(userContextKey{}).(*sqlc.User)
	if !ok || u == nil {
		return nil, false
	}
	return u, true
}

// AuthMiddleware soft-attaches the authenticated user when a valid session cookie resolves in DB.
func AuthMiddleware(sessions *SessionManager, queries *sqlc.Queries) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sessions != nil && queries != nil {
				if userID, err := sessions.UserIDFromRequest(r); err == nil {
					if user, err := queries.GetUserByID(r.Context(), userID); err == nil && user.IsStub == 0 {
						u := user
						r = r.WithContext(WithUser(r.Context(), &u))
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
