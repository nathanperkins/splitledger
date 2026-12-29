-- name: CreateGroup :one
INSERT INTO groups (id, name, icon, default_split_mode, default_split_config_json, simplify_debts, category_icons_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetGroupByID :one
SELECT * FROM groups WHERE id = ?;

-- name: ListGroupsForUser :many
SELECT g.*
FROM groups g
INNER JOIN group_members gm ON gm.group_id = g.id
WHERE gm.user_id = ?
ORDER BY g.created_at DESC, g.name ASC;

-- name: UpdateGroupDefaultSplit :one
UPDATE groups
SET default_split_mode = ?,
    default_split_config_json = ?
WHERE id = ?
RETURNING *;

-- name: UpdateGroupDetails :one
UPDATE groups
SET name = ?,
    icon = ?,
    simplify_debts = ?,
    categories_json = ?,
    category_icons_json = ?
WHERE id = ?
RETURNING *;

-- name: UpdateGroupCurrency :one
UPDATE groups
SET currency = ?
WHERE id = ?
RETURNING *;

-- name: AddGroupMember :exec
INSERT INTO group_members (group_id, user_id, role, joined_at)
VALUES (?, ?, ?, ?);

-- name: EnsureGroupMember :exec
INSERT OR IGNORE INTO group_members (group_id, user_id, role, joined_at)
VALUES (?, ?, ?, ?);

-- name: IsGroupMember :one
SELECT EXISTS(
    SELECT 1 FROM group_members
    WHERE group_id = ? AND user_id = ?
) AS is_member;

-- name: GetGroupMemberRole :one
SELECT role FROM group_members
WHERE group_id = ? AND user_id = ?;

-- name: ListGroupMembers :many
SELECT u.id, u.email, u.name, u.avatar_url, u.avatar_emoji, u.avatar_color, u.avatar_uri, u.venmo_handle, u.is_stub, gm.role, gm.joined_at
FROM group_members gm
INNER JOIN users u ON u.id = gm.user_id
WHERE gm.group_id = ?
ORDER BY gm.joined_at ASC, u.name ASC;

-- name: GroupHasFinancialHistory :one
SELECT EXISTS(
    SELECT 1 FROM expenses e WHERE e.group_id = sqlc.arg(group_id)
    UNION ALL
    SELECT 1 FROM settlements s WHERE s.group_id = sqlc.arg(group_id)
    UNION ALL
    SELECT 1 FROM refunds rf WHERE rf.group_id = sqlc.arg(group_id)
    UNION ALL
    SELECT 1 FROM recurring_rules rr WHERE rr.group_id = sqlc.arg(group_id)
    UNION ALL
    SELECT 1 FROM import_draft_rows r INNER JOIN import_drafts d ON d.id = r.draft_id WHERE d.target_group_id = sqlc.arg(group_id)
) AS has_history;
