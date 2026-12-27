package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func insertTestStubUser(t *testing.T, env *importTestEnv, name string) sqlc.User {
	t.Helper()
	ctx := context.Background()
	id := db.NewID()
	u, err := env.q.CreateStubUser(ctx, sqlc.CreateStubUserParams{
		ID:        id,
		Email:     "stub+" + id + "@stub.splitledger.local",
		Name:      name,
		CreatedAt: db.NowRFC3339(),
	})
	if err != nil {
		t.Fatalf("create stub user: %v", err)
	}
	return u
}

func addUserToGroup(t *testing.T, env *importTestEnv, groupID, userID, role string) {
	t.Helper()
	if err := env.q.AddGroupMember(context.Background(), sqlc.AddGroupMemberParams{
		GroupID:  groupID,
		UserID:   userID,
		Role:     role,
		JoinedAt: db.NowRFC3339(),
	}); err != nil {
		t.Fatalf("add group member: %v", err)
	}
}

func promoteOwner(t *testing.T, env *importTestEnv, groupID, userID string) {
	t.Helper()
	if _, err := env.sqlDB.ExecContext(context.Background(), `UPDATE group_members SET role = 'owner' WHERE group_id = ? AND user_id = ?`, groupID, userID); err != nil {
		t.Fatalf("promote owner: %v", err)
	}
}

func TestMergeStubMember_AuthzAndValidation(t *testing.T) {
	env := newImportTestEnv(t, true)
	promoteOwner(t, env, env.group.ID, env.alex.ID)
	alexCookie := env.cookie(t, env.alex.ID)
	samCookie := env.cookie(t, env.sam.ID)
	stub := insertTestStubUser(t, env, "Jordan Stub")
	otherStub := insertTestStubUser(t, env, "Other Stub")
	addUserToGroup(t, env, env.group.ID, stub.ID, "member")
	addUserToGroup(t, env, env.group.ID, otherStub.ID, "member")

	// Unauthenticated -> 401
	code, _ := doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/members/"+stub.ID+"/merge-preview", nil, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated preview, got %d", code)
	}
	// Non-owner member (sam) -> 403
	code, _ = doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/members/"+stub.ID+"/merge-preview", nil, samCookie)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 non-owner preview, got %d", code)
	}
	code, _ = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/members/merge", map[string]string{
		"stub_user_id":   stub.ID,
		"target_user_id": env.sam.ID,
	}, samCookie)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 non-owner merge, got %d", code)
	}

	// Owner validation errors
	cases := []struct {
		name string
		body map[string]string
		want int
	}{
		{"self merge", map[string]string{"stub_user_id": stub.ID, "target_user_id": stub.ID}, http.StatusUnprocessableEntity},
		{"non-stub source", map[string]string{"stub_user_id": env.sam.ID, "target_user_id": env.alex.ID}, http.StatusUnprocessableEntity},
		{"stub target", map[string]string{"stub_user_id": stub.ID, "target_user_id": otherStub.ID}, http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		code, body := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/members/merge", tc.body, alexCookie)
		if code != tc.want {
			t.Errorf("%s: expected %d, got %d (%s)", tc.name, tc.want, code, string(body))
		}
	}
}

func TestMergeStubMember_RewritesGroupRecordsPreservesBalancesAndDeletesOrphan(t *testing.T) {
	env := newImportTestEnv(t, true)
	promoteOwner(t, env, env.group.ID, env.alex.ID)
	ctx := context.Background()
	alexCookie := env.cookie(t, env.alex.ID)
	stub := insertTestStubUser(t, env, "Sam Placeholder")
	addUserToGroup(t, env, env.group.ID, stub.ID, "member")

	// Set group default split referencing stub + sam.
	code, body := doSplitwiseJSONTest(t, env.server.URL, http.MethodPatch, "/api/groups/"+env.group.ID+"/default-split", map[string]any{
		"default_split_mode": "percent",
		"default_split_config": map[string]any{
			"participants": []string{env.alex.ID, env.sam.ID, stub.ID},
			"percents": map[string]float64{
				env.alex.ID: 50,
				env.sam.ID:  20,
				stub.ID:     30,
			},
		},
	}, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("update default split (%d): %s", code, string(body))
	}

	// Expense 1: equal 3-way split (alex paid $90.00 -> each owes $30.00).
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"description":     "Shared Dinner",
		"amount_minor":    9000,
		"paid_by_user_id": env.alex.ID,
		"expense_date":    "2026-12-01",
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID, stub.ID},
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("create exp1 (%d): %s", code, string(body))
	}
	var exp1 api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp1); err != nil {
		t.Fatalf("decode exp1: %v", err)
	}

	// Add comment by stub + duplicate reactions by both stub and sam.
	var commentID string
	if err := env.sqlDB.QueryRowContext(ctx, `INSERT INTO expense_comments (id, expense_id, user_id, body, created_at) VALUES (?, ?, ?, 'Thanks!', ?) RETURNING id`, db.NewID(), exp1.ID, stub.ID, db.NowRFC3339()).Scan(&commentID); err != nil {
		t.Fatalf("insert comment: %v", err)
	}
	if _, err := env.sqlDB.ExecContext(ctx, `INSERT INTO reactions (id, group_id, entity_type, entity_id, user_id, emoji, created_at) VALUES (?, ?, 'expense', ?, ?, '👍', ?)`, db.NewID(), env.group.ID, exp1.ID, stub.ID, db.NowRFC3339()); err != nil {
		t.Fatalf("insert stub reaction: %v", err)
	}
	if _, err := env.sqlDB.ExecContext(ctx, `INSERT INTO reactions (id, group_id, entity_type, entity_id, user_id, emoji, created_at) VALUES (?, ?, 'expense', ?, ?, '👍', ?)`, db.NewID(), env.group.ID, exp1.ID, env.sam.ID, db.NowRFC3339()); err != nil {
		t.Fatalf("insert sam reaction: %v", err)
	}

	// Expense 2: stub paid $40.00 solely for alex.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"description":     "Groceries by stub",
		"amount_minor":    4000,
		"paid_by_user_id": stub.ID,
		"expense_date":    "2026-12-02",
		"split_mode":      "exact",
		"exact_minor":     map[string]int64{env.alex.ID: 4000},
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("create exp2 (%d): %s", code, string(body))
	}

	// Record a self-settlement (stub -> sam $10.00) which must collapse cleanly on merge.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/settlements", map[string]any{
		"from_user_id": stub.ID,
		"to_user_id":   env.sam.ID,
		"amount_minor": 1000,
		"method":       "venmo",
		"settled_date": "2026-12-03",
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("create self-settlement (%d): %s", code, string(body))
	}

	// Seed an expense edit activity log with items[].assigned_user_ids referencing stub.
	auditLogID := db.NewID()
	beforeBlob := `{"items":[{"id":"it1","name":"Shared","amount_minor":500,"quantity":1,"assigned_user_ids":["` + stub.ID + `","` + env.sam.ID + `"]},{"id":"it2","name":"StubAndAlex","amount_minor":300,"quantity":1,"assigned_user_ids":["` + stub.ID + `","` + env.alex.ID + `"]}]}`
	afterBlob := `{"items":[{"id":"it1","name":"Shared","amount_minor":600,"quantity":1,"assigned_user_ids":["` + stub.ID + `"]}]}`
	if _, err := env.sqlDB.ExecContext(ctx, `INSERT INTO activity_logs (id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at) VALUES (?, ?, 'expense', ?, 'edited', ?, 'stub item edit', ?, ?, ?)`, auditLogID, env.group.ID, exp1.ID, env.alex.ID, beforeBlob, afterBlob, db.NowRFC3339()); err != nil {
		t.Fatalf("insert audit log: %v", err)
	}

	// Capture balances BEFORE merge.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/ledger", nil, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("get ledger before (%d): %s", code, string(body))
	}
	var ledgerBefore api.LedgerResponse
	if err := json.Unmarshal(body, &ledgerBefore); err != nil {
		t.Fatalf("decode ledger before: %v", err)
	}
	balBefore := map[string]int64{}
	for _, b := range ledgerBefore.Balances {
		balBefore[b.UserID] = b.BalanceMinor
	}

	// Preview merge.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/members/"+stub.ID+"/merge-preview", nil, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("preview merge (%d): %s", code, string(body))
	}
	var preview api.MergeStubSummaryDTO
	if err := json.Unmarshal(body, &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if preview.ExpensesUpdated != 1 || preview.SplitsUpdated != 1 || preview.SettlementsUpdated != 1 || preview.CommentsUpdated != 1 || preview.ReactionsUpdated != 1 {
		t.Fatalf("unexpected preview counts: %+v", preview)
	}

	// Execute merge: stub -> sam.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/members/merge", map[string]string{
		"stub_user_id":   stub.ID,
		"target_user_id": env.sam.ID,
	}, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("merge failed (%d): %s", code, string(body))
	}
	var mergeResp struct {
		Group   api.GroupDetailDTO      `json:"group"`
		Summary api.MergeStubSummaryDTO `json:"summary"`
	}
	if err := json.Unmarshal(body, &mergeResp); err != nil {
		t.Fatalf("decode merge resp: %v", err)
	}
	if !mergeResp.Summary.StubUserDeleted {
		t.Fatalf("expected orphan stub user deleted, got %+v", mergeResp.Summary)
	}
	if mergeResp.Summary.SplitsMerged != 1 || mergeResp.Summary.SettlementsRemoved != 1 {
		t.Fatalf("expected 1 split merged and 1 self-settlement removed, got %+v", mergeResp.Summary)
	}
	if len(mergeResp.Group.Members) != 2 {
		t.Fatalf("expected 2 members remaining, got %+v", mergeResp.Group.Members)
	}
	// Default split config combined sam(20)+stub(30)=50%.
	if mergeResp.Group.DefaultSplitConfig.Percents[env.sam.ID] != 50 {
		t.Fatalf("expected sam default percent 50, got %+v", mergeResp.Group.DefaultSplitConfig)
	}

	// Verify exp1 switched from equal -> exact with combined $60.00 split for sam.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/expenses/"+exp1.ID, nil, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("get exp1 after (%d): %s", code, string(body))
	}
	var exp1After api.ExpenseDetailDTO
	if err := json.Unmarshal(body, &exp1After); err != nil {
		t.Fatalf("decode exp1 after: %v", err)
	}
	if exp1After.SplitMode != "exact" {
		t.Fatalf("expected exp1 split_mode=exact after merging equal split, got %s", exp1After.SplitMode)
	}
	var samOwed int64
	for _, s := range exp1After.Splits {
		if s.UserID == env.sam.ID {
			samOwed = s.OwedMinor
		}
	}
	if samOwed != 6000 {
		t.Fatalf("expected combined sam split 6000, got %d (%+v)", samOwed, exp1After.Splits)
	}

	// Deduplicated reaction count == 1.
	var reactCount int
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM reactions WHERE entity_id = ? AND emoji = '👍'`, exp1.ID).Scan(&reactCount); err != nil || reactCount != 1 {
		t.Fatalf("expected 1 deduplicated reaction, got %d err=%v", reactCount, err)
	}

	// Balance invariant: alex unchanged, sam == before(sam) + before(stub).
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/ledger", nil, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("get ledger after (%d): %s", code, string(body))
	}
	var ledgerAfter api.LedgerResponse
	if err := json.Unmarshal(body, &ledgerAfter); err != nil {
		t.Fatalf("decode ledger after: %v", err)
	}
	balAfter := map[string]int64{}
	for _, b := range ledgerAfter.Balances {
		balAfter[b.UserID] = b.BalanceMinor
	}
	if balAfter[env.alex.ID] != balBefore[env.alex.ID] {
		t.Fatalf("alex balance drifted: before=%d after=%d", balBefore[env.alex.ID], balAfter[env.alex.ID])
	}
	if balAfter[env.sam.ID] != balBefore[env.sam.ID]+balBefore[stub.ID] {
		t.Fatalf("sam balance mismatch: got=%d want=%d (before sam=%d stub=%d)",
			balAfter[env.sam.ID], balBefore[env.sam.ID]+balBefore[stub.ID], balBefore[env.sam.ID], balBefore[stub.ID])
	}

	// Verify member_merged activity log exists.
	var actCount int
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_logs WHERE group_id = ? AND action = 'member_merged'`, env.group.ID).Scan(&actCount); err != nil || actCount != 1 {
		t.Fatalf("expected 1 member_merged activity log, got %d err=%v", actCount, err)
	}

	// Verify activity log items[].assigned_user_ids rewritten, deduplicated, and sorted.
	var mergedBefore, mergedAfter string
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT before_json, after_json FROM activity_logs WHERE id = ?`, auditLogID).Scan(&mergedBefore, &mergedAfter); err != nil {
		t.Fatalf("read merged audit log: %v", err)
	}
	var parsedBefore, parsedAfter struct {
		Items []struct {
			ID              string   `json:"id"`
			AssignedUserIDs []string `json:"assigned_user_ids"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(mergedBefore), &parsedBefore); err != nil {
		t.Fatalf("unmarshal merged before_json: %v (raw=%s)", err, mergedBefore)
	}
	if err := json.Unmarshal([]byte(mergedAfter), &parsedAfter); err != nil {
		t.Fatalf("unmarshal merged after_json: %v (raw=%s)", err, mergedAfter)
	}
	wantSortedBoth := []string{env.alex.ID, env.sam.ID}
	slices.Sort(wantSortedBoth)
	if !slices.Equal(parsedBefore.Items[0].AssignedUserIDs, []string{env.sam.ID}) {
		t.Fatalf("expected deduped assigned_user_ids [%s], got %v", env.sam.ID, parsedBefore.Items[0].AssignedUserIDs)
	}
	if !slices.Equal(parsedBefore.Items[1].AssignedUserIDs, wantSortedBoth) {
		t.Fatalf("expected sorted assigned_user_ids %v, got %v", wantSortedBoth, parsedBefore.Items[1].AssignedUserIDs)
	}
	if !slices.Equal(parsedAfter.Items[0].AssignedUserIDs, []string{env.sam.ID}) {
		t.Fatalf("expected rewritten after assigned_user_ids [%s], got %v", env.sam.ID, parsedAfter.Items[0].AssignedUserIDs)
	}
}

func TestMergeStubMember_MultiGroupIsolationKeepsReferencedStubUser(t *testing.T) {
	env := newImportTestEnv(t, true)
	promoteOwner(t, env, env.group.ID, env.alex.ID)
	ctx := context.Background()
	alexCookie := env.cookie(t, env.alex.ID)
	stub := insertTestStubUser(t, env, "Multi Group Stub")
	addUserToGroup(t, env, env.group.ID, stub.ID, "member")

	// Create a second group B containing stub.
	code, body := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups", map[string]any{
		"name": "Group B",
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("create group B (%d): %s", code, string(body))
	}
	var groupB api.GroupDetailDTO
	if err := json.Unmarshal(body, &groupB); err != nil {
		t.Fatalf("decode group B: %v", err)
	}
	addUserToGroup(t, env, groupB.ID, stub.ID, "member")

	// Merge stub -> sam in Group A only.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/members/merge", map[string]string{
		"stub_user_id":   stub.ID,
		"target_user_id": env.sam.ID,
	}, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("merge in group A (%d): %s", code, string(body))
	}
	var mergeResp struct {
		Summary api.MergeStubSummaryDTO `json:"summary"`
	}
	if err := json.Unmarshal(body, &mergeResp); err != nil {
		t.Fatalf("decode merge resp: %v", err)
	}
	if mergeResp.Summary.StubUserDeleted {
		t.Fatal("expected stub user kept because Group B still references it")
	}
	inB, err := env.q.IsGroupMember(ctx, sqlc.IsGroupMemberParams{GroupID: groupB.ID, UserID: stub.ID})
	if err != nil || !inB {
		t.Fatalf("expected stub to remain in Group B, got inB=%v err=%v", inB, err)
	}
}

func TestMergeStubMember_CheckpointsAndSnapshotsReconcile(t *testing.T) {
	env := newImportTestEnv(t, true)
	promoteOwner(t, env, env.group.ID, env.alex.ID)
	ctx := context.Background()
	alexCookie := env.cookie(t, env.alex.ID)
	stub := insertTestStubUser(t, env, "Stub CP")
	addUserToGroup(t, env, env.group.ID, stub.ID, "member")

	// E1: alex paid $90.00 split equally (alex=30, sam=30, stub=30).
	// Stub settles with alex ($30), while sam has NOT settled E1 yet (partial).
	code, body := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"description":     "Partial Settled",
		"amount_minor":    9000,
		"paid_by_user_id": env.alex.ID,
		"expense_date":    "2026-12-01",
		"split_mode":      "equal",
		"participants":    []string{env.alex.ID, env.sam.ID, stub.ID},
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("create E1 (%d): %s", code, string(body))
	}
	var e1 api.ExpenseDetailDTO
	_ = json.Unmarshal(body, &e1)

	// Stub settles $30 with alex -> stamps checkpoint for stub (and alex) on E1.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/settlements", map[string]any{
		"from_user_id": stub.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"settled_date": "2026-12-02",
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("stub settle E1 (%d): %s", code, string(body))
	}

	// Merge stub -> sam BEFORE sam settles E1.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/members/merge", map[string]string{
		"stub_user_id":   stub.ID,
		"target_user_id": env.sam.ID,
	}, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("merge stub->sam (%d): %s", code, string(body))
	}

	// Verify E1's snapshot for sam was removed so E1 stays open (no hidden $30 unpaid share!).
	var snapCount int
	if err := env.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM expense_user_snapshots WHERE expense_id = ? AND user_id = ?`, e1.ID, env.sam.ID).Scan(&snapCount); err != nil {
		t.Fatalf("query snapshots: %v", err)
	}
	if snapCount != 0 {
		t.Fatalf("expected 0 snapshots for partially settled E1 on merged target sam, got %d", snapCount)
	}

	// Verify sam still owes $30.00 (-3000) in ledger balance.
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodGet, "/api/groups/"+env.group.ID+"/ledger", nil, alexCookie)
	if code != http.StatusOK {
		t.Fatalf("get ledger (%d): %s", code, string(body))
	}
	var l api.LedgerResponse
	_ = json.Unmarshal(body, &l)
	for _, b := range l.Balances {
		if b.UserID == env.sam.ID && b.BalanceMinor != -3000 {
			t.Fatalf("expected sam balance -3000, got %d", b.BalanceMinor)
		}
	}

	// Now test jointly settled E2 on separate checkpoints (no bogus adjustment on edit!).
	stub2 := insertTestStubUser(t, env, "Stub Joint")
	addUserToGroup(t, env, env.group.ID, stub2.ID, "member")
	code, body = doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/expenses", map[string]any{
		"description":     "Jointly Settled",
		"amount_minor":    6000,
		"paid_by_user_id": env.alex.ID,
		"expense_date":    "2026-12-03",
		"split_mode":      "equal",
		"participants":    []string{env.sam.ID, stub2.ID},
	}, alexCookie)
	if code != http.StatusCreated {
		t.Fatalf("create E2 (%d): %s", code, string(body))
	}
	var e2 api.ExpenseDetailDTO
	_ = json.Unmarshal(body, &e2)

	// Sam settles $60 (covers E1 + E2 share), then stub2 settles $30 (covers E2 share).
	if c, b := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/settlements", map[string]any{
		"from_user_id": env.sam.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 6000,
		"method":       "venmo",
		"settled_date": "2026-12-04",
	}, alexCookie); c != http.StatusCreated {
		t.Fatalf("sam settle (%d): %s", c, string(b))
	}
	if c, b := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/settlements", map[string]any{
		"from_user_id": stub2.ID,
		"to_user_id":   env.alex.ID,
		"amount_minor": 3000,
		"method":       "venmo",
		"settled_date": "2026-12-05",
	}, alexCookie); c != http.StatusCreated {
		t.Fatalf("stub2 settle (%d): %s", c, string(b))
	}

	if c, b := doSplitwiseJSONTest(t, env.server.URL, http.MethodPost, "/api/groups/"+env.group.ID+"/members/merge", map[string]string{
		"stub_user_id":   stub2.ID,
		"target_user_id": env.sam.ID,
	}, alexCookie); c != http.StatusOK {
		t.Fatalf("merge stub2->sam (%d): %s", c, string(b))
	}

	// Sam's latest snapshot for E2 must sum both pre-merge snapshots (-3000 + -3000 = -6000, owed = 6000).
	var snapOwed, snapNet int64
	if err := env.sqlDB.QueryRowContext(ctx, `
		SELECT s.owed_minor, s.user_net_minor
		FROM expense_user_snapshots s
		JOIN user_checkpoints uc ON uc.id = s.user_checkpoint_id
		WHERE s.expense_id = ? AND s.user_id = ?
		ORDER BY uc.seq DESC LIMIT 1`, e2.ID, env.sam.ID).Scan(&snapOwed, &snapNet); err != nil {
		t.Fatalf("query E2 snapshot: %v", err)
	}
	if snapOwed != 6000 || snapNet != -6000 {
		t.Fatalf("expected combined E2 snapshot owed=6000 net=-6000, got owed=%d net=%d", snapOwed, snapNet)
	}
}
