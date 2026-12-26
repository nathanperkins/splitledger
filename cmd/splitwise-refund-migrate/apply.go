package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type resolvedConversion struct {
	entry            PlanEntry
	rev              dbExpense
	parent           dbExpense
	amountMinor      int64
	receivedByUserID string
	mode             ledger.RefundMode
	creditedByUser   map[string]int64
	refundDesc       string
	note             string
	snaps            []dbExpenseSnapshot
}

type checkpointUserKey struct {
	checkpointID string
	userID       string
}

func runApply(args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dbPath := fs.String("db", "", "Path to SplitLedger SQLite database")
	planPath := fs.String("plan", "", "Path to reviewed JSON plan file")
	dryRun := fs.Bool("dry-run", false, "Validate and preview changes without creating a backup or writing to the DB")
	backupDir := fs.String("backup-dir", "", "Directory for timestamped VACUUM INTO backup (defaults to same directory as --db)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*dbPath) == "" {
		return fmt.Errorf("apply: --db is required")
	}
	if strings.TrimSpace(*planPath) == "" {
		return fmt.Errorf("apply: --plan is required")
	}

	plan, err := loadPlan(*planPath)
	if err != nil {
		return err
	}

	var approved []PlanEntry
	for _, e := range plan.Entries {
		if e.Approve {
			approved = append(approved, e)
		}
	}
	if len(approved) == 0 {
		fmt.Println("No approved entries in plan (0 rows with \"approve\": true); nothing to do.")
		return nil
	}

	groupRef := strings.TrimSpace(plan.GroupID)
	if groupRef == "" {
		groupRef = strings.TrimSpace(plan.GroupName)
	}
	if groupRef == "" {
		return fmt.Errorf("apply: plan %q must specify group_id (or group_name)", *planPath)
	}

	ctx := context.Background()
	if *dryRun {
		sqlDB, err := openReadOnlyDB(ctx, *dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = sqlDB.Close() }()

		g, err := resolveGroup(ctx, sqlDB, groupRef)
		if err != nil {
			return err
		}
		st, err := loadGroupState(ctx, sqlDB, g)
		if err != nil {
			return err
		}
		resolved, err := validateAndResolveEntries(st, approved)
		if err != nil {
			return err
		}
		printDryRunSummary(g, resolved)
		return nil
	}

	absDBPath, err := filepath.Abs(*dbPath)
	if err != nil {
		return fmt.Errorf("resolve db path: %w", err)
	}
	sqlDB, err := openReadWriteDB(ctx, absDBPath)
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	// Run pre-flight validation BEFORE creating any backup file so invalid plans leave no artifacts.
	preGroup, err := resolveGroup(ctx, sqlDB, groupRef)
	if err != nil {
		return err
	}
	preState, err := loadGroupState(ctx, sqlDB, preGroup)
	if err != nil {
		return err
	}
	if _, err := validateAndResolveEntries(preState, approved); err != nil {
		return err
	}

	// Create timestamped WAL-safe backup via VACUUM INTO.
	targetBackupDir := strings.TrimSpace(*backupDir)
	if targetBackupDir == "" {
		targetBackupDir = filepath.Dir(absDBPath)
	}
	backupPath, err := createSQLiteBackup(ctx, sqlDB, absDBPath, targetBackupDir)
	if err != nil {
		return fmt.Errorf("create backup: %w", err)
	}

	// Execute all writes on a single dedicated connection inside BEGIN IMMEDIATE.
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire sqlite connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON;`); err != nil {
		return fmt.Errorf("enable foreign_keys: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin immediate transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	g, err := resolveGroup(ctx, conn, groupRef)
	if err != nil {
		return err
	}
	st, err := loadGroupState(ctx, conn, g)
	if err != nil {
		return err
	}
	resolved, err := validateAndResolveEntries(st, approved)
	if err != nil {
		return fmt.Errorf("re-validation inside transaction failed: %w", err)
	}

	// Capture BEFORE invariants.
	beforeBalances := computeGroupBalances(st)
	beforeCPSums, err := queryCheckpointNetSums(ctx, conn, g.ID)
	if err != nil {
		return err
	}
	beforeAdjTotal, err := queryGroupAdjustmentCount(ctx, conn, g.ID)
	if err != nil {
		return err
	}
	beforeGross, beforeRefunds := computeSpendTotals(st)

	now := db.NowRFC3339()
	settledCount := 0
	unsettledCount := 0

	for _, item := range resolved {
		refundID := db.NewID()
		splitsJSONBytes, err := json.Marshal(item.creditedByUser)
		if err != nil {
			return fmt.Errorf("marshal splits_json for reverse %s: %w", item.rev.ID, err)
		}
		splitsJSON := string(splitsJSONBytes)

		if _, err := conn.ExecContext(ctx, `
			INSERT INTO refunds (
				id, group_id, expense_id, description, refund_date, amount_minor,
				currency, received_by_user_id, mode, refunded_items_json, splits_json,
				status, note, deleted_at, created_by, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', ?, 'confirmed', ?, NULL, ?, ?, ?)
		`,
			refundID,
			g.ID,
			item.parent.ID,
			item.refundDesc,
			item.rev.ExpenseDate,
			item.amountMinor,
			g.Currency,
			item.receivedByUserID,
			string(item.mode),
			splitsJSON,
			item.note,
			item.rev.CreatedBy,
			item.rev.CreatedAt,
			item.rev.UpdatedAt,
		); err != nil {
			return fmt.Errorf("insert refund for reverse expense %s: %w", item.rev.ID, err)
		}
		if noteRunes := utf8.RuneCountInString(item.note); noteRunes > maxRefundNoteRunes {
			fmt.Fprintf(os.Stderr, "warning: reverse %s -> refund %s note is %d characters (> %d PATCH API limit; shorten before editing via UI/API)\n",
				item.rev.ID, refundID, noteRunes, maxRefundNoteRunes)
		}

		if len(item.snaps) > 0 {
			settledCount++
			domR := ledger.Refund{
				ID:               refundID,
				ExpenseID:        item.parent.ID,
				Description:      item.refundDesc,
				RefundDate:       item.rev.ExpenseDate,
				AmountMinor:      item.amountMinor,
				Currency:         g.Currency,
				ReceivedByUserID: item.receivedByUserID,
				Mode:             item.mode,
				Status:           ledger.RefundConfirmed,
				CreditedByUser:   item.creditedByUser,
			}
			for _, sn := range item.snaps {
				// Match stampCheckpointTx inclusion rule exactly.
				if domR.ReceivedByUserID != sn.UserID && domR.CreditedByUser[sn.UserID] == 0 {
					continue
				}
				if _, err := conn.ExecContext(ctx, `
					INSERT INTO refund_user_snapshots (
						id, refund_id, expense_id, user_checkpoint_id, user_id,
						description, refund_date, amount_minor, received_by_user_id,
						credited_minor, user_net_minor, splits_json, created_at
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				`,
					db.NewID(),
					refundID,
					item.parent.ID,
					sn.UserCheckpointID,
					sn.UserID,
					item.refundDesc,
					item.rev.ExpenseDate,
					item.amountMinor,
					item.receivedByUserID,
					domR.CreditedByUser[sn.UserID],
					ledger.RefundUserNet(domR, sn.UserID),
					splitsJSON,
					sn.CreatedAt,
				); err != nil {
					return fmt.Errorf("insert refund_user_snapshot for reverse %s cp %s user %s: %w",
						item.rev.ID, sn.UserCheckpointID, sn.UserID, err)
				}
			}

			if _, err := conn.ExecContext(ctx, `DELETE FROM expense_user_snapshots WHERE expense_id = ?`, item.rev.ID); err != nil {
				return fmt.Errorf("delete expense_user_snapshots for reverse %s: %w", item.rev.ID, err)
			}
		} else {
			unsettledCount++
		}

		res, err := conn.ExecContext(ctx, `
			UPDATE expenses SET deleted_at = ?, updated_at = ?
			WHERE id = ? AND group_id = ? AND deleted_at IS NULL
		`, now, now, item.rev.ID, g.ID)
		if err != nil {
			return fmt.Errorf("soft-delete reverse expense %s: %w", item.rev.ID, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("rows affected for reverse expense %s: %w", item.rev.ID, err)
		}
		if affected != 1 {
			return fmt.Errorf("expected to soft-delete 1 row for reverse expense %s, affected %d", item.rev.ID, affected)
		}
	}

	// Capture AFTER invariants and assert bit-for-bit preservation.
	afterState, err := loadGroupState(ctx, conn, g)
	if err != nil {
		return err
	}
	afterBalances := computeGroupBalances(afterState)
	if err := assertBalancesEqual(beforeBalances, afterBalances, g.Currency); err != nil {
		return fmt.Errorf("lifetime balance invariance failed (rolled back): %w", err)
	}

	afterCPSums, err := queryCheckpointNetSums(ctx, conn, g.ID)
	if err != nil {
		return err
	}
	if err := assertCheckpointSumsEqual(beforeCPSums, afterCPSums, g.Currency); err != nil {
		return fmt.Errorf("checkpoint balance invariance failed (rolled back): %w", err)
	}

	afterAdjTotal, err := queryGroupAdjustmentCount(ctx, conn, g.ID)
	if err != nil {
		return err
	}
	if afterAdjTotal != beforeAdjTotal {
		return fmt.Errorf("unexpected adjustment rows created (before=%d, after=%d) (rolled back)", beforeAdjTotal, afterAdjTotal)
	}

	if err := checkForeignKeys(ctx, conn); err != nil {
		return fmt.Errorf("foreign key check failed (rolled back): %w", err)
	}

	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	committed = true

	afterGross, afterRefunds := computeSpendTotals(afterState)
	printApplySummary(g, backupPath, absDBPath, len(resolved), settledCount, unsettledCount, beforeGross, afterGross, beforeRefunds, afterRefunds)
	return nil
}

func validateAndResolveEntries(st *groupState, approved []PlanEntry) ([]resolvedConversion, error) {
	var errs []string
	seenRevIDs := make(map[string]struct{}, len(approved))
	approvedRevSet := make(map[string]struct{}, len(approved))
	for _, e := range approved {
		rid := strings.TrimSpace(e.ReverseExpenseID)
		if rid != "" {
			approvedRevSet[rid] = struct{}{}
		}
	}

	resolved := make([]resolvedConversion, 0, len(approved))
	parentApprovedCount := make(map[string]int)
	parentApprovedSum := make(map[string]*big.Int)
	parentHasFullMode := make(map[string]bool)

	for i, e := range approved {
		label := fmt.Sprintf("entry[%d] reverse=%q parent=%q", i, e.ReverseExpenseID, e.ParentExpenseID)
		revID := strings.TrimSpace(e.ReverseExpenseID)
		parentID := strings.TrimSpace(e.ParentExpenseID)

		if revID == "" {
			errs = append(errs, fmt.Sprintf("%s: reverse_expense_id is required", label))
			continue
		}
		if parentID == "" {
			errs = append(errs, fmt.Sprintf("%s: parent_expense_id is required", label))
			continue
		}
		if _, dup := seenRevIDs[revID]; dup {
			errs = append(errs, fmt.Sprintf("%s: duplicate reverse_expense_id in plan", label))
			continue
		}
		seenRevIDs[revID] = struct{}{}

		if revID == parentID {
			errs = append(errs, fmt.Sprintf("%s: parent_expense_id cannot equal reverse_expense_id", label))
			continue
		}
		if _, isAlsoRev := approvedRevSet[parentID]; isAlsoRev {
			errs = append(errs, fmt.Sprintf("%s: parent expense %q is also being converted/soft-deleted in this plan", label, parentID))
			continue
		}

		rev, ok := st.ExpensesByID[revID]
		if !ok {
			errs = append(errs, fmt.Sprintf("%s: reverse expense not found in group %q (%s)", label, st.Group.Name, st.Group.ID))
			continue
		}
		parent, ok := st.ExpensesByID[parentID]
		if !ok {
			errs = append(errs, fmt.Sprintf("%s: parent expense not found in group %q (%s)", label, st.Group.Name, st.Group.ID))
			continue
		}
		if rev.DeletedAt.Valid {
			errs = append(errs, fmt.Sprintf("%s: reverse expense is already soft-deleted", label))
			continue
		}
		if parent.DeletedAt.Valid {
			errs = append(errs, fmt.Sprintf("%s: parent expense is soft-deleted", label))
			continue
		}
		if rev.Currency != st.Group.Currency {
			errs = append(errs, fmt.Sprintf("%s: reverse expense currency %s does not match group primary currency %s", label, rev.Currency, st.Group.Currency))
			continue
		}
		if parent.Currency != st.Group.Currency {
			errs = append(errs, fmt.Sprintf("%s: parent expense currency %s does not match group primary currency %s", label, parent.Currency, st.Group.Currency))
			continue
		}
		if adjCnt := st.AdjCountByExpense[rev.ID]; adjCnt > 0 {
			errs = append(errs, fmt.Sprintf("%s: reverse expense is referenced by %d adjustment row(s)", label, adjCnt))
			continue
		}
		if len(st.ActiveRefundsByParent[rev.ID]) > 0 {
			errs = append(errs, fmt.Sprintf("%s: reverse expense already has %d active linked refund(s)", label, len(st.ActiveRefundsByParent[rev.ID])))
			continue
		}

		// Validate snapshot integrity if rev is settled.
		snaps := st.SnapshotsByExpense[rev.ID]
		snapErr := false
		if len(snaps) > 0 {
			domRev := rev.toLedger()
			seenSnapUsers := make(map[string]int, len(snaps))
			for _, sn := range snaps {
				seenSnapUsers[sn.UserID]++
				cp, cpOK := st.CheckpointsByID[sn.UserCheckpointID]
				if !cpOK || cp.GroupID != st.Group.ID || cp.UserID != sn.UserID {
					errs = append(errs, fmt.Sprintf("%s: snapshot %s checkpoint %s does not belong to group %s / user %s", label, sn.ID, sn.UserCheckpointID, st.Group.ID, sn.UserID))
					snapErr = true
				}
				if expNet := ledger.ExpenseUserNet(domRev, sn.UserID); sn.UserNetMinor != expNet {
					errs = append(errs, fmt.Sprintf("%s: snapshot %s user %s net %d != live expense net %d", label, sn.ID, sn.UserID, sn.UserNetMinor, expNet))
					snapErr = true
				}
			}
			for uid, cnt := range seenSnapUsers {
				if cnt > 1 {
					errs = append(errs, fmt.Sprintf("%s: user %s has %d snapshots on reverse expense (expected at most 1)", label, uid, cnt))
					snapErr = true
				}
			}
		}
		if snapErr {
			continue
		}

		// Derive defaults for minimal manual entries (missing fields).
		derived := deriveConversionProposal(st, rev, &parent, e.UseMinimalForm, e.ProposedNote)

		// Honor explicit overrides when supplied.
		amountMinor := e.ProposedAmountMinor
		usedDerivedAmount := false
		if amountMinor == 0 {
			amountMinor = derived.ProposedAmountMinor
			usedDerivedAmount = true
		} else if amountMinor < 0 {
			errs = append(errs, fmt.Sprintf("%s: proposed_amount_minor must be positive, got %d", label, amountMinor))
			continue
		}

		receivedBy := strings.TrimSpace(e.ProposedReceivedByUserID)
		if receivedBy == "" {
			receivedBy = derived.ProposedReceivedByUserID
		}

		var credited map[string]int64
		usedDerivedCredited := false
		if len(e.ProposedCreditedByUser) > 0 {
			credited = maps.Clone(e.ProposedCreditedByUser)
		} else {
			credited = maps.Clone(derived.ProposedCreditedByUser)
			usedDerivedCredited = true
		}

		note := strings.TrimSpace(e.ProposedNote)
		if note == "" {
			note = derived.ProposedNote
		}

		// If derivation failed to produce a recipient or credits (e.g. multi_debtor / zero_net) and user didn't override them.
		if receivedBy == "" || len(credited) == 0 || amountMinor <= 0 {
			reason := strings.Join(derived.Warnings, "; ")
			if reason == "" {
				reason = "could not derive valid refund proposal"
			}
			errs = append(errs, fmt.Sprintf("%s: %s", label, reason))
			continue
		}

		if amountMinor > ledger.MaxLedgerAmountMinor {
			errs = append(errs, fmt.Sprintf("%s: proposed_amount_minor %d exceeds max %d", label, amountMinor, ledger.MaxLedgerAmountMinor))
			continue
		}

		if _, ok := st.MemberSet[receivedBy]; !ok {
			errs = append(errs, fmt.Sprintf("%s: proposed_received_by_user_id %q is not a member of group %s", label, receivedBy, st.Group.ID))
			continue
		}

		// Validate credited map members, non-negativity, and exact sum == amountMinor.
		creditSum := new(big.Int)
		creditValid := true
		for uid, amt := range credited {
			if _, ok := st.MemberSet[uid]; !ok {
				errs = append(errs, fmt.Sprintf("%s: credited user %q is not a member of group %s", label, uid, st.Group.ID))
				creditValid = false
			}
			if amt < 0 {
				errs = append(errs, fmt.Sprintf("%s: credit for user %q must be non-negative, got %d", label, uid, amt))
				creditValid = false
			}
			creditSum.Add(creditSum, big.NewInt(amt))
		}
		if !creditValid {
			continue
		}
		if creditSum.Cmp(big.NewInt(amountMinor)) != 0 {
			errs = append(errs, fmt.Sprintf("%s: sum of proposed_credited_by_user (%s minor) != proposed_amount_minor (%s minor / %s)",
				label,
				creditSum.String(),
				big.NewInt(amountMinor).String(),
				ledger.FormatMinorCurrency(amountMinor, st.Group.Currency)))
			continue
		}

		modeStr := strings.TrimSpace(e.ProposedMode)
		var mode ledger.RefundMode
		if modeStr == "" {
			if usedDerivedAmount && usedDerivedCredited && derived.ProposedMode != "" {
				mode = ledger.RefundMode(derived.ProposedMode)
			} else {
				mode = classifyRefundMode(amountMinor, credited, parent, len(st.ActiveRefundsByParent[parent.ID]), st.MemberSet)
			}
		} else {
			mode = ledger.RefundMode(modeStr)
		}
		if mode != ledger.RefundFull && mode != ledger.RefundProportional && mode != ledger.RefundCustom {
			errs = append(errs, fmt.Sprintf("%s: invalid proposed_mode %q (must be full, proportional, or custom)", label, mode))
			continue
		}

		// Validate mode consistency via ledger.ComputeRefundSplits against parent.
		var customInput map[string]int64
		if mode == ledger.RefundCustom {
			customInput = credited
		}
		remainingForSingle := st.remainingRefundableMinor(parent)
		splitRes, err := ledger.ComputeRefundSplits(ledger.RefundSplitInput{
			Mode:               mode,
			ParentAmountMinor:  parent.AmountMinor,
			ParentOwedByUser:   parent.OwedByUser,
			AmountMinor:        amountMinor,
			MaxRefundableMinor: &remainingForSingle,
			CustomCredits:      customInput,
			AllowedMembers:     st.MemberSet,
		})
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: mode %q validation failed: %v", label, mode, err))
			continue
		}
		if !mapsEqualPositive(splitRes.CreditedByUser, credited) {
			errs = append(errs, fmt.Sprintf("%s: proposed_credited_by_user %v does not match %q split result %v",
				label, credited, mode, splitRes.CreditedByUser))
			continue
		}

		// Strict per-user net balance identity: RefundUserNet(refund, u) == ExpenseUserNet(rev, u).
		domRev := rev.toLedger()
		domRefund := ledger.Refund{
			AmountMinor:      amountMinor,
			ReceivedByUserID: receivedBy,
			Mode:             mode,
			Status:           ledger.RefundConfirmed,
			CreditedByUser:   credited,
		}
		userSet := make(map[string]struct{}, len(st.MemberIDs)+len(rev.OwedByUser)+len(credited)+2)
		for _, uid := range st.MemberIDs {
			userSet[uid] = struct{}{}
		}
		userSet[rev.PaidByUserID] = struct{}{}
		userSet[receivedBy] = struct{}{}
		for uid := range rev.OwedByUser {
			userSet[uid] = struct{}{}
		}
		for uid := range credited {
			userSet[uid] = struct{}{}
		}
		users := make([]string, 0, len(userSet))
		for uid := range userSet {
			users = append(users, uid)
		}
		slices.Sort(users)

		netOK := true
		for _, uid := range users {
			expNet := ledger.ExpenseUserNet(domRev, uid)
			refNet := ledger.RefundUserNet(domRefund, uid)
			if expNet != refNet {
				errs = append(errs, fmt.Sprintf("%s: balance mismatch for user %s (%s): expense net %s != refund net %s",
					label, uid, st.MemberNames[uid],
					ledger.FormatSignedMinorCurrency(expNet, st.Group.Currency),
					ledger.FormatSignedMinorCurrency(refNet, st.Group.Currency)))
				netOK = false
			}
		}
		if !netOK {
			continue
		}

		parentApprovedCount[parent.ID]++
		if parentApprovedSum[parent.ID] == nil {
			parentApprovedSum[parent.ID] = new(big.Int)
		}
		parentApprovedSum[parent.ID].Add(parentApprovedSum[parent.ID], big.NewInt(amountMinor))
		if mode == ledger.RefundFull {
			parentHasFullMode[parent.ID] = true
		}

		resolved = append(resolved, resolvedConversion{
			entry:            e,
			rev:              rev,
			parent:           parent,
			amountMinor:      amountMinor,
			receivedByUserID: receivedBy,
			mode:             mode,
			creditedByUser:   credited,
			refundDesc:       rev.refundDescription(),
			note:             note,
			snaps:            snaps,
		})
	}

	// Cumulative per-parent checks (existing active refunds + all approved entries in this plan).
	parentIDs := make([]string, 0, len(parentApprovedCount))
	for pid := range parentApprovedCount {
		parentIDs = append(parentIDs, pid)
	}
	slices.Sort(parentIDs)
	for _, pid := range parentIDs {
		parent := st.ExpensesByID[pid]
		existingCount := len(st.ActiveRefundsByParent[pid])
		existingSum := new(big.Int)
		for _, r := range st.ActiveRefundsByParent[pid] {
			existingSum.Add(existingSum, big.NewInt(r.AmountMinor))
		}
		totalSum := new(big.Int).Add(existingSum, parentApprovedSum[pid])
		if parentHasFullMode[pid] && (existingCount > 0 || parentApprovedCount[pid] > 1) {
			errs = append(errs, fmt.Sprintf("parent %q: mode \"full\" requires 0 existing active refunds (has %d) and only 1 approved conversion (has %d)",
				pid, existingCount, parentApprovedCount[pid]))
		}
		if totalSum.Cmp(big.NewInt(parent.AmountMinor)) > 0 {
			errs = append(errs, fmt.Sprintf("parent %q: cumulative refunds (%s existing + %s approved = %s minor) exceed parent amount %s minor (%s)",
				pid,
				existingSum.String(),
				parentApprovedSum[pid].String(),
				totalSum.String(),
				big.NewInt(parent.AmountMinor).String(),
				ledger.FormatMinorCurrency(parent.AmountMinor, st.Group.Currency)))
		}
	}

	if len(errs) > 0 {
		return nil, fmt.Errorf("pre-flight validation failed (%d error(s)):\n  - %s", len(errs), strings.Join(errs, "\n  - "))
	}
	return resolved, nil
}

func computeGroupBalances(st *groupState) map[string]int64 {
	exps := make([]ledger.Expense, 0, len(st.Expenses))
	for _, e := range st.Expenses {
		exps = append(exps, e.toLedger())
	}
	refs := make([]ledger.Refund, 0, len(st.Refunds))
	for _, r := range st.Refunds {
		refs = append(refs, r.toLedger())
	}
	sts := make([]ledger.Settlement, 0, len(st.Settlements))
	for _, s := range st.Settlements {
		sts = append(sts, s.toLedger())
	}
	return ledger.ComputeLifetimeBalancesWithRefunds(st.MemberIDs, exps, refs, sts)
}

func computeSpendTotals(st *groupState) (grossSpend, confirmedRefunds int64) {
	for _, e := range st.Expenses {
		if !e.DeletedAt.Valid && e.Currency == st.Group.Currency {
			grossSpend += e.AmountMinor
		}
	}
	for _, r := range st.Refunds {
		if !r.DeletedAt.Valid && r.Status == string(ledger.RefundConfirmed) && r.Currency == st.Group.Currency {
			confirmedRefunds += r.AmountMinor
		}
	}
	return grossSpend, confirmedRefunds
}

func queryCheckpointNetSums(ctx context.Context, q queryer, groupID string) (map[checkpointUserKey]int64, error) {
	sums := make(map[checkpointUserKey]int64)
	rows, err := q.QueryContext(ctx, `
		SELECT user_checkpoint_id, user_id, SUM(net_minor)
		FROM (
			SELECT es.user_checkpoint_id, es.user_id, es.user_net_minor AS net_minor
			FROM expense_user_snapshots es
			JOIN user_checkpoints uc ON uc.id = es.user_checkpoint_id
			WHERE uc.group_id = ?
			UNION ALL
			SELECT rs.user_checkpoint_id, rs.user_id, rs.user_net_minor AS net_minor
			FROM refund_user_snapshots rs
			JOIN user_checkpoints uc ON uc.id = rs.user_checkpoint_id
			WHERE uc.group_id = ?
		)
		GROUP BY user_checkpoint_id, user_id
	`, groupID, groupID)
	if err != nil {
		return nil, fmt.Errorf("query checkpoint net sums: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var k checkpointUserKey
		var sum int64
		if err := rows.Scan(&k.checkpointID, &k.userID, &sum); err != nil {
			return nil, fmt.Errorf("scan checkpoint net sum: %w", err)
		}
		sums[k] = sum
	}
	return sums, rows.Err()
}

func queryGroupAdjustmentCount(ctx context.Context, q queryer, groupID string) (int, error) {
	var cnt int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM adjustments WHERE group_id = ?`, groupID).Scan(&cnt); err != nil {
		return 0, fmt.Errorf("query adjustment count: %w", err)
	}
	return cnt, nil
}

func assertBalancesEqual(before, after map[string]int64, currency string) error {
	keys := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	slices.Sort(sorted)
	for _, k := range sorted {
		bVal, bOK := before[k]
		aVal, aOK := after[k]
		if bOK != aOK || bVal != aVal {
			return fmt.Errorf("user %s balance changed: before=%s (present=%v) after=%s (present=%v)",
				k,
				ledger.FormatSignedMinorCurrency(bVal, currency), bOK,
				ledger.FormatSignedMinorCurrency(aVal, currency), aOK)
		}
	}
	return nil
}

func assertCheckpointSumsEqual(before, after map[checkpointUserKey]int64, currency string) error {
	keys := make(map[checkpointUserKey]struct{}, len(before)+len(after))
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}
	for k := range keys {
		if before[k] != after[k] {
			return fmt.Errorf("checkpoint %s user %s net sum changed: before=%s after=%s",
				k.checkpointID, k.userID,
				ledger.FormatSignedMinorCurrency(before[k], currency),
				ledger.FormatSignedMinorCurrency(after[k], currency))
		}
	}
	return nil
}

func checkForeignKeys(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("execute PRAGMA foreign_key_check: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var violations []string
	for rows.Next() {
		var tbl, parent string
		var rowID int64
		var fkIdx int
		if err := rows.Scan(&tbl, &rowID, &parent, &fkIdx); err != nil {
			return fmt.Errorf("scan foreign_key_check row: %w", err)
		}
		violations = append(violations, fmt.Sprintf("%s row %d -> %s (fk %d)", tbl, rowID, parent, fkIdx))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(violations) > 0 {
		return errors.New(strings.Join(violations, "; "))
	}
	return nil
}

func createSQLiteBackup(ctx context.Context, sqlDB *sql.DB, absDBPath, backupDir string) (string, error) {
	absDir, err := filepath.Abs(backupDir)
	if err != nil {
		return "", fmt.Errorf("resolve backup dir: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o750); err != nil {
		return "", fmt.Errorf("create backup dir %q: %w", absDir, err)
	}
	base := filepath.Base(absDBPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if ext == "" {
		ext = ".db"
	}
	ts := time.Now().UTC().Format("20060102T150405.000Z")
	backupPath := filepath.Join(absDir, fmt.Sprintf("%s.backup.%s%s", stem, ts, ext))
	// Ensure uniqueness if invoked twice within the same millisecond.
	for attempt := 0; attempt < 5; attempt++ {
		if _, err := os.Lstat(backupPath); errors.Is(err, os.ErrNotExist) {
			break
		}
		backupPath = filepath.Join(absDir, fmt.Sprintf("%s.backup.%s.%s%s", stem, ts, db.NewID()[:8], ext))
	}
	if err := vacuumIntoPath(ctx, sqlDB, backupPath); err != nil {
		return "", err
	}
	return backupPath, nil
}

func vacuumIntoPath(ctx context.Context, sqlDB *sql.DB, backupPath string) error {
	_, statErr := os.Lstat(backupPath)
	preExisted := !errors.Is(statErr, os.ErrNotExist)

	if _, err := sqlDB.ExecContext(ctx, `VACUUM INTO ?`, backupPath); err != nil {
		// Never delete a pre-existing file if the target path collided.
		if !preExisted && !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			_ = os.Remove(backupPath)
		}
		return fmt.Errorf("VACUUM INTO %q: %w", backupPath, err)
	}
	if err := os.Chmod(backupPath, 0o600); err != nil {
		return fmt.Errorf("chmod backup %q to 0600: %w", backupPath, err)
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		return fmt.Errorf("stat backup %q: %w", backupPath, err)
	}
	if info.Size() == 0 {
		return fmt.Errorf("backup %q is empty", backupPath)
	}
	return nil
}

func printDryRunSummary(g dbGroup, resolved []resolvedConversion) {
	settled, unsettled := 0, 0
	var grossRemoved, refundsAdded int64
	for _, item := range resolved {
		if len(item.snaps) > 0 {
			settled++
		} else {
			unsettled++
		}
		grossRemoved += item.rev.AmountMinor
		refundsAdded += item.amountMinor
	}
	fmt.Printf("DRY RUN PASSED for group %q (%s, %s) — no backup created, no writes performed\n", g.Name, g.ID, g.Currency)
	fmt.Printf("  Approved conversions valid: %d (settled=%d, unsettled=%d)\n", len(resolved), settled, unsettled)
	fmt.Printf("  Gross spend to remove:      %s\n", ledger.FormatMinorCurrency(grossRemoved, g.Currency))
	fmt.Printf("  Confirmed refunds to add:   %s\n", ledger.FormatMinorCurrency(refundsAdded, g.Currency))
	for _, item := range resolved {
		status := "unsettled"
		if len(item.snaps) > 0 {
			status = fmt.Sprintf("settled (%d snapshot(s))", len(item.snaps))
		}
		fmt.Printf("  - rev %s (%s, %s) -> parent %s (%s) | refund %s mode=%s [%s]\n",
			item.rev.ID,
			item.rev.ExpenseDate,
			ledger.FormatMinorCurrency(item.rev.AmountMinor, g.Currency),
			item.parent.ID,
			item.parent.displayTitle(),
			ledger.FormatMinorCurrency(item.amountMinor, g.Currency),
			item.mode,
			status,
		)
	}
}

func printApplySummary(
	g dbGroup,
	backupPath, absDBPath string,
	total, settled, unsettled int,
	beforeGross, afterGross, beforeRefunds, afterRefunds int64,
) {
	grossRemoved := beforeGross - afterGross
	refundsAdded := afterRefunds - beforeRefunds
	fmt.Printf("Apply complete for group %q (%s, %s)\n", g.Name, g.ID, g.Currency)
	fmt.Printf("  Backup created:           %s\n", backupPath)
	fmt.Printf("  Converted:                %d (settled=%d, unsettled=%d)\n", total, settled, unsettled)
	fmt.Printf("  Gross spend removed:      %s (%s -> %s)\n",
		ledger.FormatMinorCurrency(grossRemoved, g.Currency),
		ledger.FormatMinorCurrency(beforeGross, g.Currency),
		ledger.FormatMinorCurrency(afterGross, g.Currency))
	fmt.Printf("  Confirmed refunds added:  %s (%s -> %s)\n",
		ledger.FormatMinorCurrency(refundsAdded, g.Currency),
		ledger.FormatMinorCurrency(beforeRefunds, g.Currency),
		ledger.FormatMinorCurrency(afterRefunds, g.Currency))
	if grossRemoved != refundsAdded {
		fmt.Printf("  Note: minimal-form conversions reduced gross spend more than confirmed refunds added (difference %s).\n",
			ledger.FormatMinorCurrency(grossRemoved-refundsAdded, g.Currency))
	}
	fmt.Printf("  Assertions passed:        lifetime balances identical, checkpoint net sums identical, 0 adjustments added, foreign_key_check clean\n")
	fmt.Printf("  Rollback (stop server first): cp %q %q && rm -f %q %q\n",
		backupPath, absDBPath, absDBPath+"-wal", absDBPath+"-shm")
}
