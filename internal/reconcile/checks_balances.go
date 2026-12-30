package reconcile

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

// --- Check 5: balances_and_checkpoints ---

func checkBalancesAndCheckpoints(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("balances_and_checkpoints")
	q := sqlc.New(sqlDB)

	// 1. Orphaned or cross-group-mismatched adjustments.
	adjOrphanRows, err := q.ListOrphanAdjustmentsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	for _, row := range adjOrphanRows {
		acc.add(rawFinding{
			fingerprint: "balances_and_checkpoints:orphan_adjustment:" + row.ID,
			severity:    SeverityError,
			groupID:     strPtr(row.GroupID),
			entityID:    strPtr(row.ID),
			summary:     fmt.Sprintf("adjustment %s integrity failure (exp=%d base=%d settled=%d delta=%d)", row.ID, row.BadExp, row.BadBase, row.BadSettled, row.DeltaMinor),
			actualMinor: int64Ptr(row.DeltaMinor),
		})
	}

	// 2. Orphaned or mismatched expense_user_snapshots.
	snapOrphanRows, err := q.ListOrphanExpenseSnapshotsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	for _, row := range snapOrphanRows {
		acc.add(rawFinding{
			fingerprint: "balances_and_checkpoints:orphan_expense_snapshot:" + row.ID,
			severity:    SeverityError,
			groupID:     strPtr(row.GroupID),
			entityID:    strPtr(row.ID),
			summary:     fmt.Sprintf("expense_user_snapshot %s references invalid expense %s or checkpoint %s", row.ID, row.ExpenseID, row.UserCheckpointID),
		})
	}

	// 3. Orphaned or mismatched refund_user_snapshots.
	rSnapOrphanRows, err := q.ListOrphanRefundSnapshotsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	for _, row := range rSnapOrphanRows {
		acc.add(rawFinding{
			fingerprint: "balances_and_checkpoints:orphan_refund_snapshot:" + row.ID,
			severity:    SeverityError,
			groupID:     strPtr(row.GroupID),
			entityID:    strPtr(row.ID),
			summary:     fmt.Sprintf("refund_user_snapshot %s references invalid refund %s or checkpoint %s", row.ID, row.RefundID, row.UserCheckpointID),
		})
	}

	// 4. Orphaned or mismatched settlement_user_checkpoints.
	sucOrphanRows, err := q.ListOrphanSettlementCheckpointsForReconciliation(ctx)
	if err != nil {
		return CheckResult{}, nil, err
	}
	for _, row := range sucOrphanRows {
		acc.add(rawFinding{
			fingerprint: fmt.Sprintf("balances_and_checkpoints:orphan_settlement_checkpoint:%s:%s", row.SettlementID, row.UserID),
			severity:    SeverityError,
			groupID:     strPtr(row.GroupID),
			entityID:    strPtr(row.SettlementID),
			summary:     fmt.Sprintf("settlement_user_checkpoint (%s, %s) references invalid settlement or checkpoint %s", row.SettlementID, row.UserID, row.UserCheckpointID),
		})
	}

	// 5. OpenCycleNet == LifetimeNet per group member and sum(LifetimeNet) == 0 per group.
	if err := checkGroupBalanceInvariants(ctx, q, acc); err != nil {
		return CheckResult{}, nil, err
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

func checkGroupBalanceInvariants(ctx context.Context, q *sqlc.Queries, acc *checkAccumulator) error {
	groupIDs, err := q.ListGroupIDsForReconciliation(ctx)
	if err != nil {
		return err
	}
	if len(groupIDs) == 0 {
		return nil
	}

	type groupBalState struct {
		lifetime map[string]*big.Int
		open     map[string]*big.Int
	}
	states := make(map[string]*groupBalState, len(groupIDs))
	ensureUser := func(groupID, userID string) (*big.Int, *big.Int) {
		gs := states[groupID]
		if gs == nil {
			gs = &groupBalState{
				lifetime: make(map[string]*big.Int),
				open:     make(map[string]*big.Int),
			}
			states[groupID] = gs
		}
		lf := gs.lifetime[userID]
		if lf == nil {
			lf = new(big.Int)
			gs.lifetime[userID] = lf
		}
		op := gs.open[userID]
		if op == nil {
			op = new(big.Int)
			gs.open[userID] = op
		}
		return lf, op
	}

	// Track which (user, expense/refund/settlement) items are already snapped under a checkpoint.
	expSnaps := make(map[string]map[string]struct{})
	esRows, err := q.ListExpenseSnapshotKeysForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range esRows {
		m := expSnaps[row.UserID]
		if m == nil {
			m = make(map[string]struct{})
			expSnaps[row.UserID] = m
		}
		m[row.ExpenseID] = struct{}{}
	}

	refSnaps := make(map[string]map[string]struct{})
	rsRows, err := q.ListRefundSnapshotKeysForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range rsRows {
		m := refSnaps[row.UserID]
		if m == nil {
			m = make(map[string]struct{})
			refSnaps[row.UserID] = m
		}
		m[row.RefundID] = struct{}{}
	}

	stSnaps := make(map[string]map[string]struct{})
	ssRows, err := q.ListSettlementCheckpointKeysForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range ssRows {
		m := stSnaps[row.UserID]
		if m == nil {
			m = make(map[string]struct{})
			stSnaps[row.UserID] = m
		}
		m[row.SettlementID] = struct{}{}
	}

	// Seed group members.
	gmRows, err := q.ListGroupMemberKeysForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range gmRows {
		ensureUser(row.GroupID, row.UserID)
	}

	// Active expenses: lifetime adds paid-owed; open adds paid-owed when user has no snapshot.
	expRows, err := q.ListActiveExpenseBalanceRowsForReconciliation(ctx)
	if err != nil {
		return err
	}
	var lastExpID string
	for _, row := range expRows {
		if row.ID != lastExpID {
			lastExpID = row.ID
			lf, op := ensureUser(row.GroupID, row.PaidByUserID)
			lf.Add(lf, big.NewInt(row.AmountMinor))
			if _, snapped := expSnaps[row.PaidByUserID][row.ID]; !snapped {
				op.Add(op, big.NewInt(row.AmountMinor))
			}
		}
		if row.SplitUserID.Valid && row.OwedMinor.Valid {
			lf, op := ensureUser(row.GroupID, row.SplitUserID.String)
			lf.Sub(lf, big.NewInt(row.OwedMinor.Int64))
			if _, snapped := expSnaps[row.SplitUserID.String][row.ID]; !snapped {
				op.Sub(op, big.NewInt(row.OwedMinor.Int64))
			}
		}
	}

	// Confirmed active refunds: lifetime and unsnapshotted open add credited-received.
	refRows, err := q.ListConfirmedActiveRefundsForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range refRows {
		lf, op := ensureUser(row.GroupID, row.ReceivedByUserID)
		lf.Sub(lf, big.NewInt(row.AmountMinor))
		if _, snapped := refSnaps[row.ReceivedByUserID][row.ID]; !snapped {
			op.Sub(op, big.NewInt(row.AmountMinor))
		}
		var splits map[string]int64
		if json.Unmarshal([]byte(row.SplitsJson), &splits) == nil {
			for uid, credited := range splits {
				ulf, uop := ensureUser(row.GroupID, uid)
				ulf.Add(ulf, big.NewInt(credited))
				if _, snapped := refSnaps[uid][row.ID]; !snapped {
					uop.Add(uop, big.NewInt(credited))
				}
			}
		}
	}

	// Settlements: from +amount, to -amount.
	stRows, err := q.ListSettlementsForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range stRows {
		flf, fop := ensureUser(row.GroupID, row.FromUserID)
		flf.Add(flf, big.NewInt(row.AmountMinor))
		if _, snapped := stSnaps[row.FromUserID][row.ID]; !snapped {
			fop.Add(fop, big.NewInt(row.AmountMinor))
		}
		tlf, top := ensureUser(row.GroupID, row.ToUserID)
		tlf.Sub(tlf, big.NewInt(row.AmountMinor))
		if _, snapped := stSnaps[row.ToUserID][row.ID]; !snapped {
			top.Sub(top, big.NewInt(row.AmountMinor))
		}
	}

	// Open adjustments contribute delta_minor to open cycle net.
	adjRows, err := q.ListOpenAdjustmentsForReconciliation(ctx)
	if err != nil {
		return err
	}
	for _, row := range adjRows {
		_, op := ensureUser(row.GroupID, row.AffectedUserID)
		op.Add(op, big.NewInt(row.DeltaMinor))
	}

	for _, gid := range groupIDs {
		gs := states[gid]
		if gs == nil {
			continue
		}
		groupSum := new(big.Int)
		uids := make([]string, 0, len(gs.lifetime))
		for uid := range gs.lifetime {
			uids = append(uids, uid)
		}
		slices.Sort(uids)
		for _, uid := range uids {
			lf := gs.lifetime[uid]
			op := gs.open[uid]
			groupSum.Add(groupSum, lf)
			if lf.Cmp(op) != 0 {
				var expPtr, actPtr *int64
				if lf.IsInt64() {
					expPtr = int64Ptr(lf.Int64())
				}
				if op.IsInt64() {
					actPtr = int64Ptr(op.Int64())
				}
				acc.add(rawFinding{
					fingerprint:   fmt.Sprintf("balances_and_checkpoints:cycle_mismatch:%s:%s", gid, uid),
					severity:      SeverityError,
					groupID:       strPtr(gid),
					entityID:      strPtr(uid),
					summary:       fmt.Sprintf("group %s user %s open_cycle_net (%s) != lifetime_net (%s)", gid, uid, op.String(), lf.String()),
					expectedMinor: expPtr,
					actualMinor:   actPtr,
				})
			}
		}
		if groupSum.Sign() != 0 {
			var actPtr *int64
			if groupSum.IsInt64() {
				actPtr = int64Ptr(groupSum.Int64())
			}
			acc.add(rawFinding{
				fingerprint:   "balances_and_checkpoints:group_sum_nonzero:" + gid,
				severity:      SeverityError,
				groupID:       strPtr(gid),
				entityID:      strPtr(gid),
				summary:       fmt.Sprintf("group %s lifetime net balances sum to %s (expected 0)", gid, groupSum.String()),
				expectedMinor: int64Ptr(0),
				actualMinor:   actPtr,
			})
		}
	}
	return nil
}

// --- Check 6: sqlite_foreign_keys ---

func checkSQLiteForeignKeys(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("sqlite_foreign_keys")

	rows, err := sqlDB.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		return CheckResult{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			table  string
			rowID  int64
			parent string
			fkID   int
		)
		if err := rows.Scan(&table, &rowID, &parent, &fkID); err != nil {
			return CheckResult{}, nil, err
		}
		acc.add(rawFinding{
			fingerprint: fmt.Sprintf("sqlite_foreign_keys:%s:%d:%d", table, rowID, fkID),
			severity:    SeverityError,
			entityID:    strPtr(fmt.Sprintf("%s:%d", table, rowID)),
			summary:     fmt.Sprintf("foreign key violation on %s rowid=%d -> %s (fk=%d)", table, rowID, parent, fkID),
		})
	}
	if err := rows.Err(); err != nil {
		return CheckResult{}, nil, err
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}

// --- Check 7: sqlite_quick_check ---

// checkSQLiteQuickCheck runs PRAGMA quick_check(10) rather than full PRAGMA integrity_check:
// quick_check omits the expensive cross-check of every index entry against table rows and caps
// diagnostic output at 10 messages, keeping daily in-process checks lightweight while full
// integrity_check remains available offline via `task db:check`.
func checkSQLiteQuickCheck(ctx context.Context, sqlDB *sql.DB) (CheckResult, []rawFinding, error) {
	start := time.Now()
	acc := newCheckAccumulator("sqlite_quick_check")

	rows, err := sqlDB.QueryContext(ctx, fmt.Sprintf(`PRAGMA quick_check(%d);`, quickCheckLimit))
	if err != nil {
		return CheckResult{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	var messages []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			return CheckResult{}, nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return CheckResult{}, nil, err
	}

	if len(messages) == 1 && strings.EqualFold(strings.TrimSpace(messages[0]), "ok") {
		res, findings := acc.finalize(time.Since(start))
		return res, findings, nil
	}

	for _, msg := range messages {
		trimmed := strings.TrimSpace(msg)
		if trimmed == "" || strings.EqualFold(trimmed, "ok") {
			continue
		}
		acc.add(rawFinding{
			fingerprint: "sqlite_quick_check:" + shortHash(trimmed),
			severity:    SeverityError,
			summary:     truncateRunes(trimmed, maxQuickCheckMsgRunes),
		})
	}

	res, findings := acc.finalize(time.Since(start))
	return res, findings, nil
}
