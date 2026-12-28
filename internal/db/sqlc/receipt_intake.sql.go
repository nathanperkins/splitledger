// Hand-maintained to match internal/db/queries/receipt_intake.sql (sqlc CLI unavailable in VM).

package sqlc

import (
	"context"
	"database/sql"
)

type ReceiptIntakeToken struct {
	ID          string
	UserID      string
	TokenHash   string
	TokenPrefix string
	CreatedAt   string
	LastUsedAt  sql.NullString
	RevokedAt   sql.NullString
}

type StagedReceiptIntake struct {
	ID         string
	UserID     string
	ExpiresAt  string
	ConsumedAt sql.NullString
	CreatedAt  string
}

type StagedReceiptIntakeFile struct {
	ID          string
	IntakeID    string
	SortOrder   int64
	Filename    string
	ContentType string
	SizeBytes   int64
	StorageUri  string
}

const getActiveReceiptIntakeTokenByUser = `-- name: GetActiveReceiptIntakeTokenByUser :one
SELECT id, user_id, token_hash, token_prefix, created_at, last_used_at, revoked_at
FROM receipt_intake_tokens
WHERE user_id = ? AND revoked_at IS NULL
ORDER BY created_at DESC
LIMIT 1
`

func (q *Queries) GetActiveReceiptIntakeTokenByUser(ctx context.Context, userID string) (ReceiptIntakeToken, error) {
	row := q.db.QueryRowContext(ctx, getActiveReceiptIntakeTokenByUser, userID)
	var i ReceiptIntakeToken
	err := row.Scan(
		&i.ID,
		&i.UserID,
		&i.TokenHash,
		&i.TokenPrefix,
		&i.CreatedAt,
		&i.LastUsedAt,
		&i.RevokedAt,
	)
	return i, err
}

const getActiveReceiptIntakeTokenByHash = `-- name: GetActiveReceiptIntakeTokenByHash :one
SELECT id, user_id, token_hash, token_prefix, created_at, last_used_at, revoked_at
FROM receipt_intake_tokens
WHERE token_hash = ? AND revoked_at IS NULL
LIMIT 1
`

func (q *Queries) GetActiveReceiptIntakeTokenByHash(ctx context.Context, tokenHash string) (ReceiptIntakeToken, error) {
	row := q.db.QueryRowContext(ctx, getActiveReceiptIntakeTokenByHash, tokenHash)
	var i ReceiptIntakeToken
	err := row.Scan(
		&i.ID,
		&i.UserID,
		&i.TokenHash,
		&i.TokenPrefix,
		&i.CreatedAt,
		&i.LastUsedAt,
		&i.RevokedAt,
	)
	return i, err
}

const createReceiptIntakeToken = `-- name: CreateReceiptIntakeToken :one
INSERT INTO receipt_intake_tokens (
    id, user_id, token_hash, token_prefix, created_at
) VALUES (
    ?, ?, ?, ?, ?
)
RETURNING id, user_id, token_hash, token_prefix, created_at, last_used_at, revoked_at
`

type CreateReceiptIntakeTokenParams struct {
	ID          string
	UserID      string
	TokenHash   string
	TokenPrefix string
	CreatedAt   string
}

func (q *Queries) CreateReceiptIntakeToken(ctx context.Context, arg CreateReceiptIntakeTokenParams) (ReceiptIntakeToken, error) {
	row := q.db.QueryRowContext(ctx, createReceiptIntakeToken,
		arg.ID,
		arg.UserID,
		arg.TokenHash,
		arg.TokenPrefix,
		arg.CreatedAt,
	)
	var i ReceiptIntakeToken
	err := row.Scan(
		&i.ID,
		&i.UserID,
		&i.TokenHash,
		&i.TokenPrefix,
		&i.CreatedAt,
		&i.LastUsedAt,
		&i.RevokedAt,
	)
	return i, err
}

const revokeActiveReceiptIntakeTokensByUser = `-- name: RevokeActiveReceiptIntakeTokensByUser :exec
UPDATE receipt_intake_tokens
SET revoked_at = ?
WHERE user_id = ? AND revoked_at IS NULL
`

type RevokeActiveReceiptIntakeTokensByUserParams struct {
	RevokedAt sql.NullString
	UserID    string
}

func (q *Queries) RevokeActiveReceiptIntakeTokensByUser(ctx context.Context, arg RevokeActiveReceiptIntakeTokensByUserParams) error {
	_, err := q.db.ExecContext(ctx, revokeActiveReceiptIntakeTokensByUser, arg.RevokedAt, arg.UserID)
	return err
}

const touchReceiptIntakeTokenLastUsed = `-- name: TouchReceiptIntakeTokenLastUsed :exec
UPDATE receipt_intake_tokens
SET last_used_at = ?
WHERE id = ?
`

type TouchReceiptIntakeTokenLastUsedParams struct {
	LastUsedAt sql.NullString
	ID         string
}

func (q *Queries) TouchReceiptIntakeTokenLastUsed(ctx context.Context, arg TouchReceiptIntakeTokenLastUsedParams) error {
	_, err := q.db.ExecContext(ctx, touchReceiptIntakeTokenLastUsed, arg.LastUsedAt, arg.ID)
	return err
}

const createStagedReceiptIntake = `-- name: CreateStagedReceiptIntake :one
INSERT INTO staged_receipt_intakes (
    id, user_id, expires_at, created_at
) VALUES (
    ?, ?, ?, ?
)
RETURNING id, user_id, expires_at, consumed_at, created_at
`

type CreateStagedReceiptIntakeParams struct {
	ID        string
	UserID    string
	ExpiresAt string
	CreatedAt string
}

func (q *Queries) CreateStagedReceiptIntake(ctx context.Context, arg CreateStagedReceiptIntakeParams) (StagedReceiptIntake, error) {
	row := q.db.QueryRowContext(ctx, createStagedReceiptIntake,
		arg.ID,
		arg.UserID,
		arg.ExpiresAt,
		arg.CreatedAt,
	)
	var i StagedReceiptIntake
	err := row.Scan(
		&i.ID,
		&i.UserID,
		&i.ExpiresAt,
		&i.ConsumedAt,
		&i.CreatedAt,
	)
	return i, err
}

const createStagedReceiptIntakeFile = `-- name: CreateStagedReceiptIntakeFile :exec
INSERT INTO staged_receipt_intake_files (
    id, intake_id, sort_order, filename, content_type, size_bytes, storage_uri
) VALUES (
    ?, ?, ?, ?, ?, ?, ?
)
`

type CreateStagedReceiptIntakeFileParams struct {
	ID          string
	IntakeID    string
	SortOrder   int64
	Filename    string
	ContentType string
	SizeBytes   int64
	StorageUri  string
}

func (q *Queries) CreateStagedReceiptIntakeFile(ctx context.Context, arg CreateStagedReceiptIntakeFileParams) error {
	_, err := q.db.ExecContext(ctx, createStagedReceiptIntakeFile,
		arg.ID,
		arg.IntakeID,
		arg.SortOrder,
		arg.Filename,
		arg.ContentType,
		arg.SizeBytes,
		arg.StorageUri,
	)
	return err
}

const getStagedReceiptIntakeByID = `-- name: GetStagedReceiptIntakeByID :one
SELECT id, user_id, expires_at, consumed_at, created_at
FROM staged_receipt_intakes
WHERE id = ?
`

func (q *Queries) GetStagedReceiptIntakeByID(ctx context.Context, id string) (StagedReceiptIntake, error) {
	row := q.db.QueryRowContext(ctx, getStagedReceiptIntakeByID, id)
	var i StagedReceiptIntake
	err := row.Scan(
		&i.ID,
		&i.UserID,
		&i.ExpiresAt,
		&i.ConsumedAt,
		&i.CreatedAt,
	)
	return i, err
}

const listStagedReceiptIntakeFiles = `-- name: ListStagedReceiptIntakeFiles :many
SELECT id, intake_id, sort_order, filename, content_type, size_bytes, storage_uri
FROM staged_receipt_intake_files
WHERE intake_id = ?
ORDER BY sort_order ASC
`

func (q *Queries) ListStagedReceiptIntakeFiles(ctx context.Context, intakeID string) ([]StagedReceiptIntakeFile, error) {
	rows, err := q.db.QueryContext(ctx, listStagedReceiptIntakeFiles, intakeID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := []StagedReceiptIntakeFile{}
	for rows.Next() {
		var i StagedReceiptIntakeFile
		if err := rows.Scan(
			&i.ID,
			&i.IntakeID,
			&i.SortOrder,
			&i.Filename,
			&i.ContentType,
			&i.SizeBytes,
			&i.StorageUri,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

const markStagedReceiptIntakeConsumed = `-- name: MarkStagedReceiptIntakeConsumed :exec
UPDATE staged_receipt_intakes
SET consumed_at = ?
WHERE id = ? AND consumed_at IS NULL
`

type MarkStagedReceiptIntakeConsumedParams struct {
	ConsumedAt sql.NullString
	ID         string
}

func (q *Queries) MarkStagedReceiptIntakeConsumed(ctx context.Context, arg MarkStagedReceiptIntakeConsumedParams) error {
	_, err := q.db.ExecContext(ctx, markStagedReceiptIntakeConsumed, arg.ConsumedAt, arg.ID)
	return err
}

const deleteStagedReceiptIntakeFile = `-- name: DeleteStagedReceiptIntakeFile :exec
DELETE FROM staged_receipt_intake_files
WHERE intake_id = ? AND id = ?
`

type DeleteStagedReceiptIntakeFileParams struct {
	IntakeID string
	ID       string
}

func (q *Queries) DeleteStagedReceiptIntakeFile(ctx context.Context, arg DeleteStagedReceiptIntakeFileParams) error {
	_, err := q.db.ExecContext(ctx, deleteStagedReceiptIntakeFile, arg.IntakeID, arg.ID)
	return err
}

const deleteExpiredStagedReceiptIntakesByUser = `-- name: DeleteExpiredStagedReceiptIntakesByUser :many
DELETE FROM staged_receipt_intakes
WHERE user_id = ? AND (expires_at <= ? OR consumed_at IS NOT NULL)
RETURNING id
`

type DeleteExpiredStagedReceiptIntakesByUserParams struct {
	UserID    string
	ExpiresAt string
}

func (q *Queries) DeleteExpiredStagedReceiptIntakesByUser(ctx context.Context, arg DeleteExpiredStagedReceiptIntakesByUserParams) ([]string, error) {
	rows, err := q.db.QueryContext(ctx, deleteExpiredStagedReceiptIntakesByUser, arg.UserID, arg.ExpiresAt)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		items = append(items, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
