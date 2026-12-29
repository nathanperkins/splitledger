// Hand-maintained to match internal/db/queries/idempotency.sql (sqlc CLI not installed in this environment).

package sqlc

import (
	"context"
)

type IdempotencyKey struct {
	UserID     string `json:"user_id"`
	GroupID    string `json:"group_id"`
	Scope      string `json:"scope"`
	Key        string `json:"key"`
	ResourceID string `json:"resource_id"`
	CreatedAt  string `json:"created_at"`
}

const getIdempotencyKey = `-- name: GetIdempotencyKey :one
SELECT user_id, group_id, scope, key, resource_id, created_at
FROM idempotency_keys
WHERE user_id = ?
  AND group_id = ?
  AND scope = ?
  AND key = ?
`

type GetIdempotencyKeyParams struct {
	UserID  string `json:"user_id"`
	GroupID string `json:"group_id"`
	Scope   string `json:"scope"`
	Key     string `json:"key"`
}

func (q *Queries) GetIdempotencyKey(ctx context.Context, arg GetIdempotencyKeyParams) (IdempotencyKey, error) {
	row := q.db.QueryRowContext(ctx, getIdempotencyKey,
		arg.UserID,
		arg.GroupID,
		arg.Scope,
		arg.Key,
	)
	var i IdempotencyKey
	err := row.Scan(
		&i.UserID,
		&i.GroupID,
		&i.Scope,
		&i.Key,
		&i.ResourceID,
		&i.CreatedAt,
	)
	return i, err
}

const insertIdempotencyKey = `-- name: InsertIdempotencyKey :exec
INSERT INTO idempotency_keys (
    user_id, group_id, scope, key, resource_id, created_at
) VALUES (
    ?, ?, ?, ?, ?, ?
)
`

type InsertIdempotencyKeyParams struct {
	UserID     string `json:"user_id"`
	GroupID    string `json:"group_id"`
	Scope      string `json:"scope"`
	Key        string `json:"key"`
	ResourceID string `json:"resource_id"`
	CreatedAt  string `json:"created_at"`
}

func (q *Queries) InsertIdempotencyKey(ctx context.Context, arg InsertIdempotencyKeyParams) error {
	_, err := q.db.ExecContext(ctx, insertIdempotencyKey,
		arg.UserID,
		arg.GroupID,
		arg.Scope,
		arg.Key,
		arg.ResourceID,
		arg.CreatedAt,
	)
	return err
}

const pruneIdempotencyKeys = `-- name: PruneIdempotencyKeys :execrows
DELETE FROM idempotency_keys
WHERE created_at < ?
`

func (q *Queries) PruneIdempotencyKeys(ctx context.Context, createdAt string) (int64, error) {
	res, err := q.db.ExecContext(ctx, pruneIdempotencyKeys, createdAt)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
