package ledger

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
)

// MaxLedgerAmountCents caps individual expense and settlement amounts so that
// pairwise nets and post-settlement deltas (updatedNet - baselineNet) never
// overflow int64.
const MaxLedgerAmountCents int64 = math.MaxInt64 / 4

// Expense represents a shared expense in a group ledger.
type Expense struct {
	ID           string
	Description  string
	ExpenseDate  string
	AmountCents  int64
	Currency     string
	PaidByUserID string
	OwedByUser   map[string]int64
	Deleted      bool
}

// Settlement represents a payment from one group member to another.
type Settlement struct {
	ID          string
	FromUserID  string
	ToUserID    string
	AmountCents int64
	Method      string
	Note        string
	SettledDate string
}

// UserCheckpoint marks a point where a specific user's net balance reached 0¢.
type UserCheckpoint struct {
	ID           string
	UserID       string
	SettlementID string
	Seq          int
	SettledDate  string
}

// ExpenseUserSnapshot is an immutable record of an expense's state as settled
// beneath a specific user's checkpoint.
type ExpenseUserSnapshot struct {
	ExpenseID        string
	UserCheckpointID string
	UserID           string
	Description      string
	ExpenseDate      string
	TotalCents       int64
	PaidByUserID     string
	OwedCents        int64
	UserNetCents     int64
	OwedByUser       map[string]int64
}

// AdjustmentKind classifies a post-settlement change to an expense.
type AdjustmentKind string

const (
	AdjustmentEdit     AdjustmentKind = "edit"
	AdjustmentReversal AdjustmentKind = "reversal"
)

// Adjustment represents the net change for a user on a previously settled expense.
type Adjustment struct {
	ExpenseID            string
	AffectedUserID       string
	Kind                 AdjustmentKind
	BaselineCheckpointID string
	BaselineTotalCents   int64
	BaselineUserNetCents int64
	UpdatedTotalCents    int64
	UpdatedUserNetCents  int64
	DeltaCents           int64
	SettledCheckpointID  string
}

// EditPreview describes the per-user impact of editing a settled expense before saving.
type EditPreview struct {
	AffectedUserID             string
	BaselineCheckpointID       string
	BaselineSettledDate        string
	AlreadySettledTotalCents   int64
	AlreadySettledUserNetCents int64
	UpdatedTotalCents          int64
	UpdatedUserNetCents        int64
	WillSettleNextDeltaCents   int64
	CreatesOrUpdatesAdjustment bool
	RemovesExistingAdjustment  bool
}

// TransferSuggestion is a single debt-simplifying transfer between two members.
type TransferSuggestion struct {
	FromUserID  string
	ToUserID    string
	AmountCents int64
}

// OpenExpenseView represents an unsettled expense visible in a user's open cycle.
type OpenExpenseView struct {
	Expense      Expense
	UserNetCents int64
	IsBackdated  bool
}

// OpenRefundView represents an unsnapshotted refund visible in a user's open cycle.
// Pending refunds are included with UserNetCents == 0 so they remain visible above settlement lines.
type OpenRefundView struct {
	Refund       Refund
	UserNetCents int64
	IsBackdated  bool
}

// UserOpenCycleView captures everything currently above a user's latest settlement line.
type UserOpenCycleView struct {
	UserID            string
	LatestCheckpoint  *UserCheckpoint
	OpenExpenses      []OpenExpenseView
	OpenRefunds       []OpenRefundView
	OpenAdjustments   []Adjustment
	OpenSettlements   []Settlement
	OpenCycleNetCents int64
}

// ExpenseUserNet returns the net effect of exp on userID (paid - owed), or 0 if deleted.
func ExpenseUserNet(exp Expense, userID string) int64 {
	if exp.Deleted {
		return 0
	}
	var paid int64
	if exp.PaidByUserID == userID {
		paid = exp.AmountCents
	}
	return paid - exp.OwedByUser[userID]
}

// ComputeLifetimeBalances computes exact lifetime net balances for all members.
// Positive means the group owes the user; negative means the user owes the group.
// Intermediate sums use big.Int to avoid spurious overflow when credits and debits cancel.
func ComputeLifetimeBalances(memberIDs []string, expenses []Expense, settlements []Settlement) map[string]int64 {
	return ComputeLifetimeBalancesWithRefunds(memberIDs, expenses, nil, settlements)
}

// ComputeLifetimeBalancesWithRefunds computes exact lifetime net balances for all members,
// incorporating confirmed non-deleted linked refunds (net[U] += credited[U] - received[U]).
// Pending and soft-deleted refunds contribute 0.
func ComputeLifetimeBalancesWithRefunds(memberIDs []string, expenses []Expense, refunds []Refund, settlements []Settlement) map[string]int64 {
	bigBal := make(map[string]*big.Int, len(memberIDs))
	ensure := func(userID string) *big.Int {
		v, ok := bigBal[userID]
		if !ok {
			v = new(big.Int)
			bigBal[userID] = v
		}
		return v
	}
	for _, memberID := range memberIDs {
		ensure(memberID)
	}
	for _, exp := range expenses {
		if exp.Deleted {
			continue
		}
		ensure(exp.PaidByUserID).Add(ensure(exp.PaidByUserID), big.NewInt(exp.AmountCents))
		for userID, owed := range exp.OwedByUser {
			ensure(userID).Sub(ensure(userID), big.NewInt(owed))
		}
	}
	for _, r := range refunds {
		if r.Deleted || r.Status == RefundPending {
			continue
		}
		ensure(r.ReceivedByUserID).Sub(ensure(r.ReceivedByUserID), big.NewInt(r.AmountCents))
		for userID, credit := range r.CreditedByUser {
			ensure(userID).Add(ensure(userID), big.NewInt(credit))
		}
	}
	for _, st := range settlements {
		amt := big.NewInt(st.AmountCents)
		ensure(st.FromUserID).Add(ensure(st.FromUserID), amt)
		ensure(st.ToUserID).Sub(ensure(st.ToUserID), amt)
	}

	balances := make(map[string]int64, len(bigBal))
	for userID, v := range bigBal {
		balances[userID] = v.Int64()
	}
	return balances
}

// SimplifyDebts greedily matches largest creditors and debtors (tie-breaking by
// userID ascending) to produce strictly positive transfers (at most N-1 for
// zero-sum inputs whose transfers fit in int64). It uses big.Int internally so
// math.MinInt64 never wraps negative, splitting any single transfer larger than
// math.MaxInt64 into positive int64 chunks.
func SimplifyDebts(balances map[string]int64) []TransferSuggestion {
	type party struct {
		userID string
		amount *big.Int
	}
	var creditors, debtors []party
	for userID, bal := range balances {
		if bal > 0 {
			creditors = append(creditors, party{userID: userID, amount: big.NewInt(bal)})
		} else if bal < 0 {
			mag := new(big.Int).Neg(big.NewInt(bal))
			debtors = append(debtors, party{userID: userID, amount: mag})
		}
	}

	sortParties := func(ps []party) {
		slices.SortFunc(ps, func(a, b party) int {
			if c := b.amount.Cmp(a.amount); c != 0 {
				return c
			}
			if a.userID < b.userID {
				return -1
			}
			if a.userID > b.userID {
				return 1
			}
			return 0
		})
	}

	maxChunk := big.NewInt(math.MaxInt64)
	transfers := []TransferSuggestion{}
	for len(creditors) > 0 && len(debtors) > 0 {
		sortParties(creditors)
		sortParties(debtors)

		c := &creditors[0]
		d := &debtors[0]
		amt := c.amount
		if d.amount.Cmp(amt) < 0 {
			amt = d.amount
		}
		remaining := new(big.Int).Set(amt)
		for remaining.Sign() > 0 {
			chunk := remaining
			if remaining.Cmp(maxChunk) > 0 {
				chunk = maxChunk
			}
			transfers = append(transfers, TransferSuggestion{
				FromUserID:  d.userID,
				ToUserID:    c.userID,
				AmountCents: chunk.Int64(),
			})
			remaining = new(big.Int).Sub(remaining, chunk)
		}
		c.amount = new(big.Int).Sub(c.amount, amt)
		d.amount = new(big.Int).Sub(d.amount, amt)
		if c.amount.Sign() == 0 {
			creditors = creditors[1:]
		}
		if d.amount.Sign() == 0 {
			debtors = debtors[1:]
		}
	}
	return transfers
}

// GroupState is a pure in-memory ledger engine implementing per-user settlement lines,
// immutable snapshots, and post-settlement adjustments.
type GroupState struct {
	members                     []string
	memberSet                   map[string]struct{}
	expenses                    map[string]Expense
	expenseOrder                []string
	refunds                     map[string]Refund
	refundOrder                 []string
	settlements                 map[string]Settlement
	settlementOrder             []string
	checkpointsByUser           map[string][]UserCheckpoint
	checkpointByID              map[string]UserCheckpoint
	snapshotsByCP               map[string][]ExpenseUserSnapshot
	latestSnapshot              map[string]map[string]ExpenseUserSnapshot
	refundSnapshotsByCP         map[string][]RefundUserSnapshot
	latestRefundSnapshot        map[string]map[string]RefundUserSnapshot
	settledSettlements          map[string]map[string]bool
	openAdjustments             map[string]map[string]Adjustment
	settledAdjustmentsByExpense map[string][]Adjustment
	nextCheckpointNum           int
}

// NewGroupState initializes an empty ledger state for the given unique group members.
func NewGroupState(memberIDs []string) (*GroupState, error) {
	memberSet, err := buildMemberSet(memberIDs)
	if err != nil {
		return nil, err
	}
	members := slices.Clone(memberIDs)
	slices.Sort(members)

	latestSnapshot := make(map[string]map[string]ExpenseUserSnapshot, len(members))
	latestRefundSnapshot := make(map[string]map[string]RefundUserSnapshot, len(members))
	settledSettlements := make(map[string]map[string]bool, len(members))
	openAdjustments := make(map[string]map[string]Adjustment, len(members))
	for _, m := range members {
		latestSnapshot[m] = make(map[string]ExpenseUserSnapshot)
		latestRefundSnapshot[m] = make(map[string]RefundUserSnapshot)
		settledSettlements[m] = make(map[string]bool)
		openAdjustments[m] = make(map[string]Adjustment)
	}

	return &GroupState{
		members:                     members,
		memberSet:                   memberSet,
		expenses:                    make(map[string]Expense),
		refunds:                     make(map[string]Refund),
		settlements:                 make(map[string]Settlement),
		checkpointsByUser:           make(map[string][]UserCheckpoint),
		checkpointByID:              make(map[string]UserCheckpoint),
		snapshotsByCP:               make(map[string][]ExpenseUserSnapshot),
		latestSnapshot:              latestSnapshot,
		refundSnapshotsByCP:         make(map[string][]RefundUserSnapshot),
		latestRefundSnapshot:        latestRefundSnapshot,
		settledSettlements:          settledSettlements,
		openAdjustments:             openAdjustments,
		settledAdjustmentsByExpense: make(map[string][]Adjustment),
	}, nil
}

// AddExpense validates and adds a new expense to the ledger.
func (s *GroupState) AddExpense(exp Expense) error {
	if _, exists := s.expenses[exp.ID]; exists {
		return fmt.Errorf("expense %q already exists", exp.ID)
	}
	if err := s.validateExpense(exp); err != nil {
		return err
	}
	stored := cloneExpense(exp)
	if stored.Currency == "" {
		stored.Currency = DefaultCurrency
	}
	s.expenses[stored.ID] = stored
	s.expenseOrder = append(s.expenseOrder, stored.ID)
	return nil
}

// UpdateExpense updates an existing non-deleted expense and reconciles any open
// post-settlement adjustments for members who have a settled snapshot of the expense.
func (s *GroupState) UpdateExpense(updated Expense) error {
	existing, exists := s.expenses[updated.ID]
	if !exists {
		return fmt.Errorf("expense %q not found", updated.ID)
	}
	if existing.Deleted {
		return fmt.Errorf("cannot update deleted expense %q", updated.ID)
	}
	if err := s.validateExpense(updated); err != nil {
		return err
	}
	stored := cloneExpense(updated)
	stored.Deleted = false
	if stored.Currency == "" {
		stored.Currency = existing.Currency
		if stored.Currency == "" {
			stored.Currency = DefaultCurrency
		}
	}
	s.expenses[stored.ID] = stored
	s.reconcileAdjustments(stored, AdjustmentEdit)
	return nil
}

// DeleteExpense soft-deletes an expense and creates/updates Reversal adjustments
// for any member whose settled snapshot net differs from 0.
func (s *GroupState) DeleteExpense(expenseID string) error {
	existing, exists := s.expenses[expenseID]
	if !exists {
		return fmt.Errorf("expense %q not found", expenseID)
	}
	if existing.Deleted {
		return fmt.Errorf("expense %q is already deleted", expenseID)
	}
	if s.hasActiveRefundForExpense(expenseID) {
		return fmt.Errorf("cannot delete expense %q with active linked refunds; delete its refunds first", expenseID)
	}
	existing.Deleted = true
	s.expenses[expenseID] = cloneExpense(existing)
	s.reconcileAdjustments(existing, AdjustmentReversal)
	return nil
}

// RestoreExpense restores a soft-deleted expense and removes or recomputes any
// open post-settlement adjustments anchored to each user's latest snapshot.
func (s *GroupState) RestoreExpense(expenseID string) error {
	existing, exists := s.expenses[expenseID]
	if !exists {
		return fmt.Errorf("expense %q not found", expenseID)
	}
	if !existing.Deleted {
		return fmt.Errorf("expense %q is not deleted", expenseID)
	}
	existing.Deleted = false
	s.expenses[expenseID] = cloneExpense(existing)
	s.reconcileAdjustments(existing, AdjustmentEdit)
	return nil
}

// PreviewEditExpense computes the per-user adjustment preview for updated without
// mutating GroupState. Results are sorted by AffectedUserID ascending.
func (s *GroupState) PreviewEditExpense(updated Expense) ([]EditPreview, error) {
	existing, exists := s.expenses[updated.ID]
	if !exists {
		return nil, fmt.Errorf("expense %q not found", updated.ID)
	}
	if existing.Deleted {
		return nil, fmt.Errorf("cannot preview edit on deleted expense %q", updated.ID)
	}
	if err := s.validateExpense(updated); err != nil {
		return nil, err
	}

	previewExp := cloneExpense(updated)
	previewExp.Deleted = false

	previews := []EditPreview{}
	for _, userID := range s.members {
		snap, hasSnap := s.latestSnapshot[userID][updated.ID]
		if !hasSnap {
			continue
		}
		updatedNet := ExpenseUserNet(previewExp, userID)
		delta := updatedNet - snap.UserNetCents
		_, hasOpenAdj := s.openAdjustments[userID][updated.ID]
		if delta == 0 && !hasOpenAdj {
			continue
		}
		cp := s.checkpointByID[snap.UserCheckpointID]
		previews = append(previews, EditPreview{
			AffectedUserID:             userID,
			BaselineCheckpointID:       snap.UserCheckpointID,
			BaselineSettledDate:        cp.SettledDate,
			AlreadySettledTotalCents:   snap.TotalCents,
			AlreadySettledUserNetCents: snap.UserNetCents,
			UpdatedTotalCents:          previewExp.AmountCents,
			UpdatedUserNetCents:        updatedNet,
			WillSettleNextDeltaCents:   delta,
			CreatesOrUpdatesAdjustment: delta != 0,
			RemovesExistingAdjustment:  delta == 0 && hasOpenAdj,
		})
	}
	return previews, nil
}

// RecordSettlement records a transfer between two group members and stamps a new
// UserCheckpoint for each involved member whose lifetime balance reaches exactly 0.
func (s *GroupState) RecordSettlement(st Settlement) ([]UserCheckpoint, error) {
	if st.ID == "" {
		return nil, errors.New("settlement ID must not be empty")
	}
	if _, exists := s.settlements[st.ID]; exists {
		return nil, fmt.Errorf("settlement %q already exists", st.ID)
	}
	if _, ok := s.memberSet[st.FromUserID]; !ok {
		return nil, fmt.Errorf("settlement sender %q is not a group member", st.FromUserID)
	}
	if _, ok := s.memberSet[st.ToUserID]; !ok {
		return nil, fmt.Errorf("settlement recipient %q is not a group member", st.ToUserID)
	}
	if st.FromUserID == st.ToUserID {
		return nil, fmt.Errorf("settlement sender and recipient must differ (%q)", st.FromUserID)
	}
	if st.AmountCents <= 0 {
		return nil, fmt.Errorf("settlement amount must be positive, got %d", st.AmountCents)
	}
	if st.AmountCents > MaxLedgerAmountCents {
		return nil, fmt.Errorf("settlement amount %d exceeds maximum %d", st.AmountCents, MaxLedgerAmountCents)
	}

	s.settlements[st.ID] = st
	s.settlementOrder = append(s.settlementOrder, st.ID)

	balances := s.LifetimeBalances()
	involved := []string{st.FromUserID, st.ToUserID}
	slices.Sort(involved)

	created := []UserCheckpoint{}
	for _, userID := range involved {
		if balances[userID] != 0 {
			continue
		}
		cp := s.stampCheckpoint(userID, st.ID, st.SettledDate)
		created = append(created, cp)
	}
	return created, nil
}

func (s *GroupState) stampCheckpoint(userID, settlementID, settledDate string) UserCheckpoint {
	s.nextCheckpointNum++
	cp := UserCheckpoint{
		ID:           fmt.Sprintf("cp-%d", s.nextCheckpointNum),
		UserID:       userID,
		SettlementID: settlementID,
		Seq:          len(s.checkpointsByUser[userID]) + 1,
		SettledDate:  settledDate,
	}
	s.checkpointsByUser[userID] = append(s.checkpointsByUser[userID], cp)
	s.checkpointByID[cp.ID] = cp

	// 1. Snapshot every non-deleted expense involving userID that has no snapshot yet.
	for _, expID := range s.expenseOrder {
		exp := s.expenses[expID]
		if exp.Deleted {
			continue
		}
		if _, hasSnap := s.latestSnapshot[userID][expID]; hasSnap {
			continue
		}
		if !expenseInvolvesUser(exp, userID) {
			continue
		}
		snap := ExpenseUserSnapshot{
			ExpenseID:        exp.ID,
			UserCheckpointID: cp.ID,
			UserID:           userID,
			Description:      exp.Description,
			ExpenseDate:      exp.ExpenseDate,
			TotalCents:       exp.AmountCents,
			PaidByUserID:     exp.PaidByUserID,
			OwedCents:        exp.OwedByUser[userID],
			UserNetCents:     ExpenseUserNet(exp, userID),
			OwedByUser:       cloneInt64Map(exp.OwedByUser),
		}
		s.snapshotsByCP[cp.ID] = append(s.snapshotsByCP[cp.ID], snap)
		s.latestSnapshot[userID][expID] = snap
	}

	// 2. Settle all open adjustments for userID and re-anchor snapshots to cp.
	adjExpIDs := make([]string, 0, len(s.openAdjustments[userID]))
	for expID := range s.openAdjustments[userID] {
		adjExpIDs = append(adjExpIDs, expID)
	}
	slices.Sort(adjExpIDs)

	for _, expID := range adjExpIDs {
		adj := s.openAdjustments[userID][expID]
		adj.SettledCheckpointID = cp.ID
		s.settledAdjustmentsByExpense[expID] = append(s.settledAdjustmentsByExpense[expID], adj)
		delete(s.openAdjustments[userID], expID)

		exp := s.expenses[expID]
		var snap ExpenseUserSnapshot
		if exp.Deleted {
			snap = ExpenseUserSnapshot{
				ExpenseID:        exp.ID,
				UserCheckpointID: cp.ID,
				UserID:           userID,
				Description:      exp.Description,
				ExpenseDate:      exp.ExpenseDate,
				TotalCents:       0,
				PaidByUserID:     exp.PaidByUserID,
				OwedCents:        0,
				UserNetCents:     0,
				OwedByUser:       map[string]int64{},
			}
		} else {
			snap = ExpenseUserSnapshot{
				ExpenseID:        exp.ID,
				UserCheckpointID: cp.ID,
				UserID:           userID,
				Description:      exp.Description,
				ExpenseDate:      exp.ExpenseDate,
				TotalCents:       exp.AmountCents,
				PaidByUserID:     exp.PaidByUserID,
				OwedCents:        exp.OwedByUser[userID],
				UserNetCents:     ExpenseUserNet(exp, userID),
				OwedByUser:       cloneInt64Map(exp.OwedByUser),
			}
		}
		s.snapshotsByCP[cp.ID] = append(s.snapshotsByCP[cp.ID], snap)
		s.latestSnapshot[userID][expID] = snap
	}

	// 3. Mark all currently open settlements involving userID as settled under cp.
	for _, sid := range s.settlementOrder {
		if s.settledSettlements[userID][sid] {
			continue
		}
		st := s.settlements[sid]
		if st.FromUserID == userID || st.ToUserID == userID {
			s.settledSettlements[userID][sid] = true
		}
	}

	// 4. Snapshot every confirmed, non-deleted, unsnapshotted refund involving userID.
	// Pending refunds deliberately stay open across checkpoints until confirmed.
	for _, rid := range s.refundOrder {
		r := s.refunds[rid]
		if r.Deleted || r.Status == RefundPending {
			continue
		}
		if _, hasSnap := s.latestRefundSnapshot[userID][rid]; hasSnap {
			continue
		}
		if !refundInvolvesUser(r, userID) {
			continue
		}
		snap := RefundUserSnapshot{
			RefundID:         r.ID,
			ExpenseID:        r.ExpenseID,
			UserCheckpointID: cp.ID,
			UserID:           userID,
			Description:      r.Description,
			RefundDate:       r.RefundDate,
			AmountCents:      r.AmountCents,
			ReceivedByUserID: r.ReceivedByUserID,
			CreditedCents:    r.CreditedByUser[userID],
			UserNetCents:     RefundUserNet(r, userID),
			CreditedByUser:   cloneInt64Map(r.CreditedByUser),
		}
		s.refundSnapshotsByCP[cp.ID] = append(s.refundSnapshotsByCP[cp.ID], snap)
		s.latestRefundSnapshot[userID][rid] = snap
	}

	return cp
}

// AddRefund validates and adds a linked refund to the ledger.
func (s *GroupState) AddRefund(r Refund) error {
	if r.ID == "" {
		return errors.New("refund ID must not be empty")
	}
	if _, exists := s.refunds[r.ID]; exists {
		return fmt.Errorf("refund %q already exists", r.ID)
	}
	exp, ok := s.expenses[r.ExpenseID]
	if !ok {
		return fmt.Errorf("parent expense %q not found", r.ExpenseID)
	}
	if exp.Deleted {
		return fmt.Errorf("cannot add refund to deleted expense %q", r.ExpenseID)
	}
	if !r.Mode.Valid() {
		return fmt.Errorf("invalid refund mode %q", r.Mode)
	}
	if !r.Status.Valid() {
		return fmt.Errorf("invalid refund status %q", r.Status)
	}
	if r.AmountCents <= 0 {
		return fmt.Errorf("refund amount must be positive, got %d", r.AmountCents)
	}
	if r.AmountCents > MaxLedgerAmountCents {
		return fmt.Errorf("refund amount %d exceeds maximum %d", r.AmountCents, MaxLedgerAmountCents)
	}
	if _, ok := s.memberSet[r.ReceivedByUserID]; !ok {
		return fmt.Errorf("refund recipient %q is not a group member", r.ReceivedByUserID)
	}
	if err := validateCreditMapSum(r.CreditedByUser, r.AmountCents, s.memberSet, "refund credit"); err != nil {
		return err
	}
	stored := cloneRefund(r)
	if stored.Currency == "" {
		stored.Currency = DefaultCurrency
	}
	s.refunds[stored.ID] = stored
	s.refundOrder = append(s.refundOrder, stored.ID)
	return nil
}

// ConfirmRefund transitions a pending, non-deleted, unsnapshotted refund to confirmed.
func (s *GroupState) ConfirmRefund(refundID string) error {
	r, exists := s.refunds[refundID]
	if !exists {
		return fmt.Errorf("refund %q not found", refundID)
	}
	if r.Deleted {
		return fmt.Errorf("cannot confirm deleted refund %q", refundID)
	}
	if exp, ok := s.expenses[r.ExpenseID]; !ok || exp.Deleted {
		return fmt.Errorf("cannot confirm refund %q on deleted expense %q", refundID, r.ExpenseID)
	}
	if s.isRefundSnapshotted(refundID) {
		return fmt.Errorf("cannot change status of settled refund %q", refundID)
	}
	if r.Status == RefundConfirmed {
		return fmt.Errorf("refund %q is already confirmed", refundID)
	}
	r.Status = RefundConfirmed
	s.refunds[refundID] = cloneRefund(r)
	return nil
}

// DeleteRefund soft-deletes an unsnapshotted refund.
func (s *GroupState) DeleteRefund(refundID string) error {
	r, exists := s.refunds[refundID]
	if !exists {
		return fmt.Errorf("refund %q not found", refundID)
	}
	if r.Deleted {
		return fmt.Errorf("refund %q is already deleted", refundID)
	}
	if s.isRefundSnapshotted(refundID) {
		return fmt.Errorf("cannot delete settled refund %q", refundID)
	}
	r.Deleted = true
	s.refunds[refundID] = cloneRefund(r)
	return nil
}

// RestoreRefund restores a soft-deleted unsnapshotted refund.
func (s *GroupState) RestoreRefund(refundID string) error {
	r, exists := s.refunds[refundID]
	if !exists {
		return fmt.Errorf("refund %q not found", refundID)
	}
	if !r.Deleted {
		return fmt.Errorf("refund %q is not deleted", refundID)
	}
	if exp, ok := s.expenses[r.ExpenseID]; !ok || exp.Deleted {
		return fmt.Errorf("cannot restore refund %q on deleted expense %q", refundID, r.ExpenseID)
	}
	if s.isRefundSnapshotted(refundID) {
		return fmt.Errorf("cannot restore settled refund %q", refundID)
	}
	r.Deleted = false
	s.refunds[refundID] = cloneRefund(r)
	return nil
}

func (s *GroupState) hasActiveRefundForExpense(expenseID string) bool {
	for _, r := range s.refunds {
		if r.ExpenseID == expenseID && !r.Deleted {
			return true
		}
	}
	return false
}

func (s *GroupState) isRefundSnapshotted(refundID string) bool {
	for _, userSnaps := range s.latestRefundSnapshot {
		if _, ok := userSnaps[refundID]; ok {
			return true
		}
	}
	return false
}

func (s *GroupState) reconcileAdjustments(exp Expense, kind AdjustmentKind) {
	for _, userID := range s.members {
		snap, hasSnap := s.latestSnapshot[userID][exp.ID]
		if !hasSnap {
			continue
		}
		updatedNet := ExpenseUserNet(exp, userID)
		updatedTotal := exp.AmountCents
		if exp.Deleted {
			updatedTotal = 0
		}
		delta := updatedNet - snap.UserNetCents
		if delta == 0 {
			delete(s.openAdjustments[userID], exp.ID)
			continue
		}
		s.openAdjustments[userID][exp.ID] = Adjustment{
			ExpenseID:            exp.ID,
			AffectedUserID:       userID,
			Kind:                 kind,
			BaselineCheckpointID: snap.UserCheckpointID,
			BaselineTotalCents:   snap.TotalCents,
			BaselineUserNetCents: snap.UserNetCents,
			UpdatedTotalCents:    updatedTotal,
			UpdatedUserNetCents:  updatedNet,
			DeltaCents:           delta,
		}
	}
}

// LifetimeBalances returns the exact lifetime net balance for every group member.
func (s *GroupState) LifetimeBalances() map[string]int64 {
	expenses := make([]Expense, 0, len(s.expenseOrder))
	for _, id := range s.expenseOrder {
		expenses = append(expenses, s.expenses[id])
	}
	refunds := make([]Refund, 0, len(s.refundOrder))
	for _, id := range s.refundOrder {
		refunds = append(refunds, s.refunds[id])
	}
	settlements := make([]Settlement, 0, len(s.settlementOrder))
	for _, id := range s.settlementOrder {
		settlements = append(settlements, s.settlements[id])
	}
	return ComputeLifetimeBalancesWithRefunds(s.members, expenses, refunds, settlements)
}

// OpenCycleView returns the view of items above userID's latest settlement line.
func (s *GroupState) OpenCycleView(userID string) (UserOpenCycleView, error) {
	if _, ok := s.memberSet[userID]; !ok {
		return UserOpenCycleView{}, fmt.Errorf("user %q is not a group member", userID)
	}

	view := UserOpenCycleView{
		UserID:          userID,
		OpenExpenses:    []OpenExpenseView{},
		OpenRefunds:     []OpenRefundView{},
		OpenAdjustments: []Adjustment{},
		OpenSettlements: []Settlement{},
	}

	cps := s.checkpointsByUser[userID]
	if len(cps) > 0 {
		latest := cps[len(cps)-1]
		view.LatestCheckpoint = &latest
	}

	cycleNet := new(big.Int)
	for _, expID := range s.expenseOrder {
		exp := s.expenses[expID]
		if exp.Deleted {
			continue
		}
		if _, hasSnap := s.latestSnapshot[userID][expID]; hasSnap {
			continue
		}
		if !expenseInvolvesUser(exp, userID) {
			continue
		}
		net := ExpenseUserNet(exp, userID)
		isBackdated := view.LatestCheckpoint != nil &&
			exp.ExpenseDate != "" &&
			view.LatestCheckpoint.SettledDate != "" &&
			exp.ExpenseDate < view.LatestCheckpoint.SettledDate
		view.OpenExpenses = append(view.OpenExpenses, OpenExpenseView{
			Expense:      cloneExpense(exp),
			UserNetCents: net,
			IsBackdated:  isBackdated,
		})
		cycleNet.Add(cycleNet, big.NewInt(net))
	}

	for _, rid := range s.refundOrder {
		r := s.refunds[rid]
		if r.Deleted {
			continue
		}
		if _, hasSnap := s.latestRefundSnapshot[userID][rid]; hasSnap {
			continue
		}
		if !refundInvolvesUser(r, userID) {
			continue
		}
		net := RefundUserNet(r, userID)
		isBackdated := view.LatestCheckpoint != nil &&
			r.RefundDate != "" &&
			view.LatestCheckpoint.SettledDate != "" &&
			r.RefundDate < view.LatestCheckpoint.SettledDate
		view.OpenRefunds = append(view.OpenRefunds, OpenRefundView{
			Refund:       cloneRefund(r),
			UserNetCents: net,
			IsBackdated:  isBackdated,
		})
		cycleNet.Add(cycleNet, big.NewInt(net))
	}

	openAdjs := s.OpenAdjustmentsForUser(userID)
	view.OpenAdjustments = openAdjs
	for _, adj := range openAdjs {
		cycleNet.Add(cycleNet, big.NewInt(adj.DeltaCents))
	}

	for _, sid := range s.settlementOrder {
		if s.settledSettlements[userID][sid] {
			continue
		}
		st := s.settlements[sid]
		if st.FromUserID == userID {
			view.OpenSettlements = append(view.OpenSettlements, st)
			cycleNet.Add(cycleNet, big.NewInt(st.AmountCents))
		} else if st.ToUserID == userID {
			view.OpenSettlements = append(view.OpenSettlements, st)
			cycleNet.Sub(cycleNet, big.NewInt(st.AmountCents))
		}
	}

	view.OpenCycleNetCents = cycleNet.Int64()
	return view, nil
}

// CheckpointsForUser returns defensive copies of all checkpoints stamped for userID in chronological order.
func (s *GroupState) CheckpointsForUser(userID string) []UserCheckpoint {
	cps := s.checkpointsByUser[userID]
	if len(cps) == 0 {
		return []UserCheckpoint{}
	}
	return slices.Clone(cps)
}

// SnapshotsForCheckpoint returns defensive copies of all snapshots anchored to checkpointID.
func (s *GroupState) SnapshotsForCheckpoint(checkpointID string) []ExpenseUserSnapshot {
	snaps := s.snapshotsByCP[checkpointID]
	if len(snaps) == 0 {
		return []ExpenseUserSnapshot{}
	}
	out := make([]ExpenseUserSnapshot, len(snaps))
	for i, snap := range snaps {
		snap.OwedByUser = cloneInt64Map(snap.OwedByUser)
		out[i] = snap
	}
	return out
}

// RefundSnapshotsForCheckpoint returns defensive copies of all refund snapshots anchored to checkpointID.
func (s *GroupState) RefundSnapshotsForCheckpoint(checkpointID string) []RefundUserSnapshot {
	snaps := s.refundSnapshotsByCP[checkpointID]
	if len(snaps) == 0 {
		return []RefundUserSnapshot{}
	}
	out := make([]RefundUserSnapshot, len(snaps))
	for i, snap := range snaps {
		snap.CreditedByUser = cloneInt64Map(snap.CreditedByUser)
		out[i] = snap
	}
	return out
}

// OpenAdjustmentsForUser returns defensive copies of userID's open adjustments sorted by ExpenseID ascending.
func (s *GroupState) OpenAdjustmentsForUser(userID string) []Adjustment {
	adjMap := s.openAdjustments[userID]
	if len(adjMap) == 0 {
		return []Adjustment{}
	}
	expIDs := make([]string, 0, len(adjMap))
	for expID := range adjMap {
		expIDs = append(expIDs, expID)
	}
	slices.Sort(expIDs)

	out := make([]Adjustment, len(expIDs))
	for i, expID := range expIDs {
		out[i] = adjMap[expID]
	}
	return out
}

// AllAdjustmentsForExpense returns all historical settled adjustments and currently
// open adjustments for expenseID.
func (s *GroupState) AllAdjustmentsForExpense(expenseID string) []Adjustment {
	settled := s.settledAdjustmentsByExpense[expenseID]
	out := make([]Adjustment, 0, len(settled))
	out = append(out, settled...)

	for _, userID := range s.members {
		if adj, ok := s.openAdjustments[userID][expenseID]; ok {
			out = append(out, adj)
		}
	}
	return out
}

func (s *GroupState) validateExpense(exp Expense) error {
	if exp.ID == "" {
		return errors.New("expense ID must not be empty")
	}
	if exp.AmountCents <= 0 {
		return fmt.Errorf("expense amount must be positive, got %d", exp.AmountCents)
	}
	if exp.AmountCents > MaxLedgerAmountCents {
		return fmt.Errorf("expense amount %d exceeds maximum %d", exp.AmountCents, MaxLedgerAmountCents)
	}
	if _, ok := s.memberSet[exp.PaidByUserID]; !ok {
		return fmt.Errorf("payer %q is not a group member", exp.PaidByUserID)
	}
	sum := new(big.Int)
	for userID, owed := range exp.OwedByUser {
		if _, ok := s.memberSet[userID]; !ok {
			return fmt.Errorf("split member %q is not a group member", userID)
		}
		if owed < 0 {
			return fmt.Errorf("owed amount for %q must be non-negative, got %d", userID, owed)
		}
		sum.Add(sum, big.NewInt(owed))
	}
	expected := big.NewInt(exp.AmountCents)
	if sum.Cmp(expected) != 0 {
		return fmt.Errorf("expense splits must sum to %s (got %s)", FormatCents(exp.AmountCents), formatBigCents(sum))
	}
	return nil
}

func expenseInvolvesUser(exp Expense, userID string) bool {
	return exp.PaidByUserID == userID || exp.OwedByUser[userID] != 0
}

func cloneExpense(exp Expense) Expense {
	exp.OwedByUser = cloneInt64Map(exp.OwedByUser)
	return exp
}

func cloneInt64Map(src map[string]int64) map[string]int64 {
	if src == nil {
		return map[string]int64{}
	}
	dst := make(map[string]int64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
