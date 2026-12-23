package ledger

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
)

func TestLedgerInvariantsProperty(t *testing.T) {
	const numSeeds = 200
	const stepsPerSeed = 60

	memberPools := [][]string{
		{"u1"},
		{"u1", "u2"},
		{"u1", "u2", "u3"},
		{"u1", "u2", "u3", "u4"},
	}

	for seed := uint64(1); seed <= numSeeds; seed++ {
		rng := rand.New(rand.NewPCG(seed, seed*31+7))
		members := memberPools[rng.IntN(len(memberPools))]

		st, err := NewGroupState(members)
		if err != nil {
			t.Fatalf("seed %d: NewGroupState: %v", seed, err)
		}

		snapshotRecords := make(map[string][]ExpenseUserSnapshot)
		expSeq := 0
		stSeq := 0
		var expIDs []string

		randomOwed := func(amount int64) map[string]int64 {
			k := 1 + rng.IntN(len(members))
			perm := rng.Perm(len(members))[:k]
			weights := make(map[string]int64, k)
			for _, idx := range perm {
				weights[members[idx]] = int64(1 + rng.IntN(5))
			}
			owed, err := AllocateExactWeights(amount, weights)
			if err != nil {
				t.Fatalf("seed %d: AllocateExactWeights: %v", seed, err)
			}
			return owed
		}

		randomDate := func() string {
			day := 1 + rng.IntN(28)
			return fmt.Sprintf("2026-12-%02d", day)
		}

		for step := 0; step < stepsPerSeed; step++ {
			op := rng.IntN(100)
			switch {
			case op < 35 || len(expIDs) == 0:
				// Add expense (floor 1¢)
				expSeq++
				id := fmt.Sprintf("e-%d", expSeq)
				amount := int64(1 + rng.IntN(20000))
				payer := members[rng.IntN(len(members))]
				exp := Expense{
					ID:           id,
					Description:  "Exp " + id,
					ExpenseDate:  randomDate(),
					AmountCents:  amount,
					Currency:     DefaultCurrency,
					PaidByUserID: payer,
					OwedByUser:   randomOwed(amount),
				}
				if err := st.AddExpense(exp); err != nil {
					t.Fatalf("seed %d step %d: AddExpense: %v", seed, step, err)
				}
				expIDs = append(expIDs, id)

			case op < 60:
				// Update non-deleted expense and verify PreviewEditExpense matches UpdateExpense exactly.
				id := expIDs[rng.IntN(len(expIDs))]
				if st.expenses[id].Deleted {
					continue
				}
				amount := int64(1 + rng.IntN(20000))
				payer := members[rng.IntN(len(members))]
				updated := Expense{
					ID:           id,
					Description:  "Updated " + id,
					ExpenseDate:  randomDate(),
					AmountCents:  amount,
					Currency:     DefaultCurrency,
					PaidByUserID: payer,
					OwedByUser:   randomOwed(amount),
				}
				if rng.IntN(4) == 0 {
					u := members[rng.IntN(len(members))]
					if snap, ok := st.latestSnapshot[u][id]; ok && snap.TotalCents > 0 {
						updated.AmountCents = snap.TotalCents
						updated.PaidByUserID = snap.PaidByUserID
						updated.OwedByUser = cloneInt64Map(snap.OwedByUser)
					}
				}

				beforeHadAdj := make(map[string]bool, len(members))
				for _, u := range members {
					_, beforeHadAdj[u] = st.openAdjustments[u][id]
				}

				previews, err := st.PreviewEditExpense(updated)
				if err != nil {
					t.Fatalf("seed %d step %d: PreviewEditExpense(%s): %v", seed, step, id, err)
				}
				previewByUser := make(map[string]EditPreview, len(previews))
				for _, p := range previews {
					if _, dup := previewByUser[p.AffectedUserID]; dup {
						t.Fatalf("seed %d step %d: duplicate preview for %s", seed, step, p.AffectedUserID)
					}
					previewByUser[p.AffectedUserID] = p
				}

				if err := st.UpdateExpense(updated); err != nil {
					t.Fatalf("seed %d step %d: UpdateExpense(%s): %v", seed, step, id, err)
				}

				for _, u := range members {
					snap, hasSnap := st.latestSnapshot[u][id]
					p, hasPreview := previewByUser[u]
					adj, hasAfterAdj := st.openAdjustments[u][id]
					if !hasSnap {
						if hasPreview {
							t.Fatalf("seed %d step %d: unexpected preview for unsnapshotted user %s on %s: %+v", seed, step, u, id, p)
						}
						if hasAfterAdj {
							t.Fatalf("seed %d step %d: unexpected adjustment for unsnapshotted user %s on %s: %+v", seed, step, u, id, adj)
						}
						continue
					}
					updatedNet := ExpenseUserNet(updated, u)
					delta := updatedNet - snap.UserNetCents
					cp := st.checkpointByID[snap.UserCheckpointID]
					switch {
					case delta != 0:
						if !hasPreview || !p.CreatesOrUpdatesAdjustment || p.RemovesExistingAdjustment {
							t.Fatalf("seed %d step %d: expected create/update preview for (%s, %s), got %+v (exists=%v)", seed, step, id, u, p, hasPreview)
						}
						if p.BaselineCheckpointID != snap.UserCheckpointID ||
							p.BaselineSettledDate != cp.SettledDate ||
							p.AlreadySettledTotalCents != snap.TotalCents ||
							p.AlreadySettledUserNetCents != snap.UserNetCents ||
							p.UpdatedTotalCents != updated.AmountCents ||
							p.UpdatedUserNetCents != updatedNet ||
							p.WillSettleNextDeltaCents != delta {
							t.Fatalf("seed %d step %d: preview mismatch for (%s, %s): %+v", seed, step, id, u, p)
						}
						if !hasAfterAdj ||
							adj.BaselineCheckpointID != p.BaselineCheckpointID ||
							adj.BaselineTotalCents != p.AlreadySettledTotalCents ||
							adj.BaselineUserNetCents != p.AlreadySettledUserNetCents ||
							adj.UpdatedTotalCents != p.UpdatedTotalCents ||
							adj.UpdatedUserNetCents != p.UpdatedUserNetCents ||
							adj.DeltaCents != p.WillSettleNextDeltaCents ||
							adj.SettledCheckpointID != "" {
							t.Fatalf("seed %d step %d: post-update adjustment does not match preview for (%s, %s): preview=%+v adj=%+v", seed, step, id, u, p, adj)
						}
					case beforeHadAdj[u]:
						if !hasPreview || !p.RemovesExistingAdjustment || p.CreatesOrUpdatesAdjustment || p.WillSettleNextDeltaCents != 0 {
							t.Fatalf("seed %d step %d: expected removal preview for (%s, %s), got %+v (exists=%v)", seed, step, id, u, p, hasPreview)
						}
						if hasAfterAdj {
							t.Fatalf("seed %d step %d: expected open adjustment removed for (%s, %s), got %+v", seed, step, id, u, adj)
						}
					default:
						if hasPreview {
							t.Fatalf("seed %d step %d: unexpected no-op preview for (%s, %s): %+v", seed, step, id, u, p)
						}
						if hasAfterAdj {
							t.Fatalf("seed %d step %d: unexpected open adjustment for (%s, %s): %+v", seed, step, id, u, adj)
						}
					}
				}

			case op < 72:
				// Delete non-deleted expense
				id := expIDs[rng.IntN(len(expIDs))]
				if st.expenses[id].Deleted {
					continue
				}
				if err := st.DeleteExpense(id); err != nil {
					t.Fatalf("seed %d step %d: DeleteExpense(%s): %v", seed, step, id, err)
				}

			case op < 82:
				// Restore deleted expense
				id := expIDs[rng.IntN(len(expIDs))]
				if !st.expenses[id].Deleted {
					continue
				}
				if err := st.RestoreExpense(id); err != nil {
					t.Fatalf("seed %d step %d: RestoreExpense(%s): %v", seed, step, id, err)
				}

			default:
				// Settlement (requires at least 2 members): mix SimplifyDebts full/partial
				// payments with random direct pair settlements & occasional overpayments.
				if len(members) < 2 {
					continue
				}
				var fromID, toID string
				var amt int64
				bals := st.LifetimeBalances()
				transfers := SimplifyDebts(bals)
				if len(transfers) > 0 && rng.IntN(3) < 2 {
					tr := transfers[rng.IntN(len(transfers))]
					fromID, toID, amt = tr.FromUserID, tr.ToUserID, tr.AmountCents
					switch rng.IntN(4) {
					case 0:
						if amt > 1 {
							amt = 1 + rng.Int64N(amt-1) // partial payment
						}
					case 1:
						amt += int64(1 + rng.IntN(5000)) // overpayment flipping creditor/debtor sign
					}
				} else {
					perm := rng.Perm(len(members))
					fromID = members[perm[0]]
					toID = members[perm[1]]
					amt = int64(1 + rng.IntN(15000))
				}

				stSeq++
				cps, err := st.RecordSettlement(Settlement{
					ID:          fmt.Sprintf("st-%d", stSeq),
					FromUserID:  fromID,
					ToUserID:    toID,
					AmountCents: amt,
					Method:      "venmo",
					SettledDate: randomDate(),
				})
				if err != nil {
					t.Fatalf("seed %d step %d: RecordSettlement: %v", seed, step, err)
				}
				for _, cp := range cps {
					snaps := st.SnapshotsForCheckpoint(cp.ID)
					snapshotRecords[cp.ID] = snaps
					// Newly checkpointed user must immediately have an empty 0¢ open cycle.
					view, err := st.OpenCycleView(cp.UserID)
					if err != nil {
						t.Fatalf("seed %d step %d: OpenCycleView(%s) after cp: %v", seed, step, cp.UserID, err)
					}
					if view.LatestCheckpoint == nil || view.LatestCheckpoint.ID != cp.ID ||
						len(view.OpenExpenses) != 0 ||
						len(view.OpenAdjustments) != 0 ||
						len(view.OpenSettlements) != 0 ||
						view.OpenCycleNetCents != 0 {
						t.Fatalf("seed %d step %d: expected empty 0¢ open cycle for %s right after checkpoint %s, got %+v", seed, step, cp.UserID, cp.ID, view)
					}
				}
			}

			// Assert all invariants after every single step.
			bals := st.LifetimeBalances()

			// 1. sum(LifetimeBalances) == 0
			var sumBal int64
			for _, m := range members {
				sumBal += bals[m]
			}
			if sumBal != 0 {
				t.Fatalf("seed %d step %d: sum(LifetimeBalances) = %d != 0 (%v)", seed, step, sumBal, bals)
			}

			// 2. Every non-deleted expense has sum(OwedByUser) == AmountCents
			for _, id := range expIDs {
				exp := st.expenses[id]
				if exp.Deleted {
					continue
				}
				var sumOwed int64
				for _, o := range exp.OwedByUser {
					if o < 0 {
						t.Fatalf("seed %d step %d: negative owed %d on %s", seed, step, o, id)
					}
					sumOwed += o
				}
				if sumOwed != exp.AmountCents {
					t.Fatalf("seed %d step %d: expense %s sum(Owed)=%d != AmountCents=%d", seed, step, id, sumOwed, exp.AmountCents)
				}
			}

			// 3 & 4. Strengthened OpenCycleView and Adjustment invariants
			for _, u := range members {
				view, err := st.OpenCycleView(u)
				if err != nil {
					t.Fatalf("seed %d step %d: OpenCycleView(%s): %v", seed, step, u, err)
				}
				if view.OpenCycleNetCents != bals[u] {
					t.Fatalf("seed %d step %d: OpenCycleNet(%s)=%d != Lifetime(%s)=%d", seed, step, u, view.OpenCycleNetCents, u, bals[u])
				}

				for _, oe := range view.OpenExpenses {
					exp, exists := st.expenses[oe.Expense.ID]
					if !exists || exp.Deleted {
						t.Fatalf("seed %d step %d: deleted or missing expense in OpenExpenses for %s: %+v", seed, step, u, oe)
					}
					if _, hasSnap := st.latestSnapshot[u][exp.ID]; hasSnap {
						t.Fatalf("seed %d step %d: snapshotted expense %s leaked into OpenExpenses for %s", seed, step, exp.ID, u)
					}
					if !expenseInvolvesUser(exp, u) {
						t.Fatalf("seed %d step %d: uninvolved expense %s in OpenExpenses for %s", seed, step, exp.ID, u)
					}
					wantBackdated := view.LatestCheckpoint != nil &&
						exp.ExpenseDate != "" &&
						view.LatestCheckpoint.SettledDate != "" &&
						exp.ExpenseDate < view.LatestCheckpoint.SettledDate
					if oe.IsBackdated != wantBackdated {
						t.Fatalf("seed %d step %d: IsBackdated mismatch for (%s, %s): got %v want %v", seed, step, exp.ID, u, oe.IsBackdated, wantBackdated)
					}
				}

				for _, os := range view.OpenSettlements {
					if st.settledSettlements[u][os.ID] {
						t.Fatalf("seed %d step %d: settled settlement %s leaked into OpenSettlements for %s", seed, step, os.ID, u)
					}
					if os.FromUserID != u && os.ToUserID != u {
						t.Fatalf("seed %d step %d: uninvolved settlement %s in OpenSettlements for %s", seed, step, os.ID, u)
					}
				}

				seenAdjExp := make(map[string]bool)
				for _, adj := range view.OpenAdjustments {
					if seenAdjExp[adj.ExpenseID] {
						t.Fatalf("seed %d step %d: duplicate open adjustment for (%s, %s)", seed, step, adj.ExpenseID, u)
					}
					seenAdjExp[adj.ExpenseID] = true
					if adj.SettledCheckpointID != "" {
						t.Fatalf("seed %d step %d: open adjustment has SettledCheckpointID set: %+v", seed, step, adj)
					}
					if adj.DeltaCents == 0 {
						t.Fatalf("seed %d step %d: zero-delta open adjustment %+v", seed, step, adj)
					}
					snap, ok := st.latestSnapshot[u][adj.ExpenseID]
					if !ok {
						t.Fatalf("seed %d step %d: open adjustment without snapshot %+v", seed, step, adj)
					}
					exp := st.expenses[adj.ExpenseID]
					updatedNet := ExpenseUserNet(exp, u)
					wantTotal := exp.AmountCents
					if exp.Deleted {
						wantTotal = 0
					}
					wantDelta := updatedNet - snap.UserNetCents
					if adj.BaselineCheckpointID != snap.UserCheckpointID ||
						adj.BaselineTotalCents != snap.TotalCents ||
						adj.BaselineUserNetCents != snap.UserNetCents ||
						adj.UpdatedTotalCents != wantTotal ||
						adj.UpdatedUserNetCents != updatedNet ||
						adj.DeltaCents != wantDelta {
						t.Fatalf("seed %d step %d: open adjustment fields mismatch for (%s, %s): adj=%+v snap=%+v exp=%+v", seed, step, adj.ExpenseID, u, adj, snap, exp)
					}
				}
			}

			// 5. Historical ExpenseUserSnapshot records never mutate after creation
			for cpID, recorded := range snapshotRecords {
				current := st.SnapshotsForCheckpoint(cpID)
				if !reflect.DeepEqual(recorded, current) {
					t.Fatalf("seed %d step %d: snapshots mutated for checkpoint %s", seed, step, cpID)
				}
			}

			// 6. Applying SimplifyDebts zeroes all balances in <= N-1 strictly positive transfers
			suggestions := SimplifyDebts(bals)
			if len(suggestions) > len(members)-1 {
				t.Fatalf("seed %d step %d: SimplifyDebts returned %d transfers > %d", seed, step, len(suggestions), len(members)-1)
			}
			simBal := cloneInt64Map(bals)
			for _, tr := range suggestions {
				if tr.AmountCents <= 0 {
					t.Fatalf("seed %d step %d: non-positive transfer %+v", seed, step, tr)
				}
				simBal[tr.FromUserID] += tr.AmountCents
				simBal[tr.ToUserID] -= tr.AmountCents
			}
			for _, m := range members {
				if simBal[m] != 0 {
					t.Fatalf("seed %d step %d: SimplifyDebts left non-zero balance for %s: %v", seed, step, m, simBal)
				}
			}
		}
	}
}
