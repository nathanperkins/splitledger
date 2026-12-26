# `splitwise-refund-migrate`

One-off CLI to convert historical reverse expenses (e.g., Splitwise refunds/returns imported as expenses) into linked SplitLedger `refunds`, preserving exact member balances and checkpoint sums without emitting open `reversal` adjustments.

> **Important:** Stop the SplitLedger server before running live `apply` (or rolling back).

## Subcommands

### 1. `scan` (read-only)

Scans active expenses in a group and writes a reviewable JSON plan (and optional CSV for spreadsheet review). Every entry defaults to `"approve": false`.

```bash
go run ./cmd/splitwise-refund-migrate scan \
  --db /path/to/splitledger.db \
  --group "Household" \
  --out plan.json \
  --csv plan.csv
```

Flags:
- `--db` (required): SQLite database path (opened read-only).
- `--group` (required): Group ID or exact group name.
- `--out` (required): Output JSON plan path.
- `--csv` (optional): Companion CSV path for spreadsheet scanning.
- `--all-expenses` (default `false`): Scan all active expenses instead of only Splitwise-imported ones (`metadata_json.splitwise_id != ""`).
- `--max-days` (default `180`; `0` = unlimited): Maximum days after parent expense when auto-matching.

### 2. `add` (read-only DB lookup, updates/creates JSON plan)

For reverse expenses that `scan` missed or could not auto-match, append a manual pair with all algebra, snapshots, display fields, and notes derived automatically:

```bash
go run ./cmd/splitwise-refund-migrate add \
  --db /path/to/splitledger.db \
  --group "Household" \
  --plan plan.json \
  --reverse <reverse-expense-id> \
  --parent <parent-expense-id> \
  [--minimal] \
  [--note "Custom note"] \
  [--approve]
```

- `--group` is optional if `plan.json` already exists and has `group_id`.
- Rejects duplicate `reverse_expense_id`, self-parenting, wrong group, soft-deleted rows, existing adjustments/refunds on the reverse expense, and multi-debtor reverse expenses.

### 3. `apply` (validates & converts approved rows)

Always run `--dry-run` first:

```bash
go run ./cmd/splitwise-refund-migrate apply \
  --db /path/to/splitledger.db \
  --plan plan.json \
  --dry-run
```

Then apply live (creates a timestamped WAL-safe backup via `VACUUM INTO` in `--backup-dir`, defaulting to the DB's directory):

```bash
go run ./cmd/splitwise-refund-migrate apply \
  --db /path/to/splitledger.db \
  --plan plan.json \
  --backup-dir /path/to/backups
```

## Review & Manual Fix Workflow

1. Run `scan` with `--out plan.json --csv plan.csv`.
2. Review candidates in `plan.csv` / `plan.json`:
   - Set `"approve": true` on entries you want to convert.
   - For keyword-only entries with empty `parent_expense_id`, fill in `parent_expense_id` manually (and clear or ignore stale display fields — `apply` recomputes anything missing and strictly validates balance invariance).
   - For expenses `scan` missed entirely, either run `add` or create/append a **minimal manual entry** directly in `plan.json`:

```json
{
  "group_id": "group-123",
  "entries": [
    {
      "approve": true,
      "reverse_expense_id": "exp-rev-1",
      "parent_expense_id": "exp-parent-1"
    }
  ]
}
```

Minimal manual entries may also include optional overrides:
- `"use_minimal_form": true` — convert using the net transfer amount (`debt`) instead of gross expense amount.
- `"proposed_note": "..."` — override auto-generated note (which otherwise preserves `splitwise_id`, FX metadata, and `expense_comments`).
- `"proposed_amount_minor"`, `"proposed_received_by_user_id"`, `"proposed_mode"`, `"proposed_credited_by_user"` — honored verbatim and still checked against strict balance invariance and parent refund limits.

3. Run `apply --dry-run` and confirm all pre-flight checks pass.
4. Stop the server and run `apply` (without `--dry-run`).

## Guarantees

Inside a single `BEGIN IMMEDIATE` transaction, `apply`:
- Inserts confirmed `refunds` rows linked to `parent_expense_id` (preserving `refund_date`, `created_at`, `updated_at`, `created_by`, and notes).
- For already-settled reverse expenses, replaces `expense_user_snapshots` in place with matching `refund_user_snapshots` on the exact same `user_checkpoint_id`s and deletes the old `expense_user_snapshots`.
- Soft-deletes the reverse expense without creating any `adjustments` rows.
- Asserts exact bit-for-bit equality for:
  - Every member's lifetime balance (`ledger.ComputeLifetimeBalancesWithRefunds`)
  - Every `(user_checkpoint_id, user_id)` net snapshot sum
  - Zero new `adjustments` rows
  - `PRAGMA foreign_key_check` returning 0 rows
- Rolls back atomically if any assertion fails.

## Limitations & Operational Notes

- **Multi-debtor reverse expenses** (2+ members with negative net balance on the reverse expense) are flagged `multi_debtor` / ineligible and skipped (pending multi-recipient refund support, #133).
- Expenses referenced by existing `adjustments` rows or active linked `refunds` are rejected.
- **Do not restore converted reverse expenses**: There is no DB-level idempotency marker beyond `deleted_at` and the generated `refunds.note`. Restoring a soft-deleted reverse expense later will double-count it against balances and spending.
- **500-character `refunds.note` limit on UI/API edits**: Notes are never truncated during migration, so FX metadata and comments are preserved verbatim. If a note exceeds 500 characters (`note_exceeds_500_chars` warning), shorten it before later editing that refund via the UI/API (`PATCH` enforces `maxLength: 500`).
- **Read-only WAL access**: `scan`, `add`, and `apply --dry-run` open the DB with `mode=ro` and `query_only=1` and never modify the database file; however, SQLite may still require directory write permission to create a `-shm` file if opening a WAL-mode database whose `-shm` sidecar is missing.
- **Soft-deleted reverse expense references**: Rows on `import_draft_rows.committed_expense_id`, `expenses.receipt_uri`, `expense_comments`, and `reactions` remain intact on the soft-deleted reverse expense, and no `activity_logs` row is written by the migration.

## Rollback

Live `apply` prints the exact rollback command using the backup it created:

```bash
cp "/path/to/splitledger.backup.<timestamp>.db" "/path/to/splitledger.db" && \
  rm -f "/path/to/splitledger.db-wal" "/path/to/splitledger.db-shm"
```
