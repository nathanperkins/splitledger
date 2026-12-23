-- name: GetExpenseGroupByReceiptURI :one
SELECT group_id
FROM expenses
WHERE receipt_uri = ? AND deleted_at IS NULL
LIMIT 1;
