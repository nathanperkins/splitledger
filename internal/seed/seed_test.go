package seed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

func setupTestEnv(t *testing.T) Options {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "seed_test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	sessions, err := auth.NewSessionManager([]byte("test-secret-key-at-least-32-bytes-long"), false)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	queries := sqlc.New(conn)
	r, _ := api.NewRouter(api.Deps{
		DB:       conn,
		Queries:  queries,
		Sessions: sessions,
		Env:      "test",
		DevAuth:  true,
	})
	return Options{
		DB:             conn,
		Queries:        queries,
		Sessions:       sessions,
		Router:         r,
		DevAuthEnabled: true,
		SeedDemoEnv:    "",
	}
}

func TestRunIfDevEmptyGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("skips when devAuthEnabled is false", func(t *testing.T) {
		opts := setupTestEnv(t)
		opts.DevAuthEnabled = false
		seeded, err := RunIfDevEmpty(ctx, opts)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if seeded {
			t.Fatal("expected seeded=false when DevAuthEnabled is false")
		}
		users, err := opts.Queries.ListUsers(ctx)
		if err != nil {
			t.Fatalf("list users: %v", err)
		}
		if len(users) != 0 {
			t.Fatalf("got %d users, want 0", len(users))
		}
	})

	for _, val := range []string{"  FALSE ", "0", "no", "OFF"} {
		t.Run("skips when SEED_DEMO="+val, func(t *testing.T) {
			opts := setupTestEnv(t)
			opts.SeedDemoEnv = val
			seeded, err := RunIfDevEmpty(ctx, opts)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if seeded {
				t.Fatalf("expected seeded=false when SEED_DEMO=%q", val)
			}
			users, err := opts.Queries.ListUsers(ctx)
			if err != nil {
				t.Fatalf("list users: %v", err)
			}
			if len(users) != 0 {
				t.Fatalf("got %d users, want 0", len(users))
			}
		})
	}

	t.Run("idempotent when database already has users", func(t *testing.T) {
		opts := setupTestEnv(t)
		seeded, err := RunIfDevEmpty(ctx, opts)
		if err != nil || !seeded {
			t.Fatalf("first run: seeded=%t err=%v, want true/nil", seeded, err)
		}
		seeded, err = RunIfDevEmpty(ctx, opts)
		if err != nil {
			t.Fatalf("second run unexpected err: %v", err)
		}
		if seeded {
			t.Fatal("second run should skip when users exist")
		}
		users, err := opts.Queries.ListUsers(ctx)
		if err != nil {
			t.Fatalf("list users: %v", err)
		}
		if len(users) != 3 {
			t.Fatalf("got %d users after double seed, want 3", len(users))
		}
	})
}

func TestRunIfDevEmptyLedgerInvariants(t *testing.T) {
	ctx := context.Background()
	opts := setupTestEnv(t)

	seeded, err := RunIfDevEmpty(ctx, opts)
	if err != nil || !seeded {
		t.Fatalf("RunIfDevEmpty: seeded=%t err=%v", seeded, err)
	}

	users, err := opts.Queries.ListUsers(ctx)
	if err != nil {
		t.Fatalf("list users: %v", err)
	}
	byEmail := make(map[string]sqlc.User, len(users))
	for _, u := range users {
		byEmail[u.Email] = u
	}
	alex := byEmail["alex@example.com"]
	sam := byEmail["sam@example.com"]
	jordan := byEmail["jordan@example.com"]

	// Verify API invariants directly via ServeHTTP using the same router.
	groupsByUser := make(map[string]map[string]string)
	ts := &apiClient{
		router:   opts.Router,
		sessions: opts.Sessions,
		cookies:  make(map[string]string),
	}

	for _, u := range []sqlc.User{alex, sam, jordan} {
		var listResp struct {
			Groups []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"groups"`
		}
		if err := ts.do(ctx, u.ID, "GET", "/api/groups", nil, 200, &listResp); err != nil {
			t.Fatalf("list groups for %s: %v", u.Name, err)
		}
		groupsByUser[u.Name] = map[string]string{}
		for _, g := range listResp.Groups {
			groupsByUser[u.Name][g.Name] = g.ID
		}
	}

	householdID := groupsByUser["Alex"]["Household"]
	tahoeID := groupsByUser["Alex"]["Tahoe Trip"]
	if householdID == "" || tahoeID == "" {
		t.Fatalf("missing expected groups: %+v", groupsByUser["Alex"])
	}
	if _, member := groupsByUser["Jordan"]["Household"]; member {
		t.Fatal("Jordan should not be a member of Household")
	}

	// Verify Household balances and OpenCycleNet == YourBalanceMinor.
	wantHousehold := map[string]struct {
		user sqlc.User
		bal  int64
	}{
		"Alex": {alex, 12910}, // +800 adj + 1000 park - 1200 coffee + 3400 target + 6600 amazon + 3210 TJ - 900 refund
		"Sam":  {sam, -12910},
	}
	for name, tc := range wantHousehold {
		var l api.LedgerResponse
		if err := ts.do(ctx, tc.user.ID, "GET", "/api/groups/"+householdID+"/ledger?include_settled=true", nil, 200, &l); err != nil {
			t.Fatalf("Household ledger for %s: %v", name, err)
		}
		if l.YourBalanceMinor != tc.bal {
			t.Errorf("Household %s YourBalanceMinor = %d, want %d", name, l.YourBalanceMinor, tc.bal)
		}
		if l.OpenCycleNetMinor != l.YourBalanceMinor {
			t.Errorf("Household %s OpenCycleNetMinor (%d) != YourBalanceMinor (%d)", name, l.OpenCycleNetMinor, l.YourBalanceMinor)
		}
		if l.LatestCheckpoint == nil {
			t.Errorf("Household %s missing LatestCheckpoint", name)
		}
		if len(l.OpenRefunds) != 2 {
			t.Errorf("Household %s open_refunds count = %d, want 2", name, len(l.OpenRefunds))
		}
		if len(l.OpenAdjustments) != 1 || l.OpenAdjustments[0].DeltaMinor != (func() int64 {
			if name == "Alex" {
				return 800
			}
			return -800
		}()) {
			t.Errorf("Household %s unexpected adjustments: %+v", name, l.OpenAdjustments)
		}
		if l.SettledCount != 3 {
			t.Errorf("Household %s settled_count = %d, want 3", name, l.SettledCount)
		}
		if len(l.DueRecurring) != 1 || l.DueRecurring[0].Description != "Sonic Fiber Internet" || l.DueRecurring[0].AmountMinor != 5000 {
			t.Errorf("Household %s unexpected due_recurring: %+v", name, l.DueRecurring)
		}
	}

	// Verify soft-deleted duplicate coffee expense is restorable in Activity Log.
	var act struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+householdID+"/activity", nil, 200, &act); err != nil {
		t.Fatalf("Household activity: %v", err)
	}
	foundRestorable := false
	for _, a := range act.Activities {
		if a.Action == "deleted" && a.CanRestore {
			foundRestorable = true
			break
		}
	}
	if !foundRestorable {
		t.Fatal("expected at least one restorable deleted expense in Household activity log")
	}

	// Verify Tahoe Trip balances and Sam's isolated personal settlement line.
	wantTahoe := map[string]struct {
		user       sqlc.User
		bal        int64
		wantCP     bool
		wantOpenEx int
	}{
		"Alex":   {alex, 17000, false, 3},
		"Sam":    {sam, 0, true, 0},
		"Jordan": {jordan, -17000, false, 3},
	}
	for name, tc := range wantTahoe {
		var l api.LedgerResponse
		if err := ts.do(ctx, tc.user.ID, "GET", "/api/groups/"+tahoeID+"/ledger", nil, 200, &l); err != nil {
			t.Fatalf("Tahoe ledger for %s: %v", name, err)
		}
		if l.YourBalanceMinor != tc.bal {
			t.Errorf("Tahoe %s YourBalanceMinor = %d, want %d", name, l.YourBalanceMinor, tc.bal)
		}
		if l.OpenCycleNetMinor != l.YourBalanceMinor {
			t.Errorf("Tahoe %s OpenCycleNetMinor (%d) != YourBalanceMinor (%d)", name, l.OpenCycleNetMinor, l.YourBalanceMinor)
		}
		if (l.LatestCheckpoint != nil) != tc.wantCP {
			t.Errorf("Tahoe %s hasCheckpoint=%t, want %t", name, l.LatestCheckpoint != nil, tc.wantCP)
		}
		if len(l.OpenExpenses) != tc.wantOpenEx {
			t.Errorf("Tahoe %s open_expenses count = %d, want %d", name, len(l.OpenExpenses), tc.wantOpenEx)
		}
		if name == "Sam" && len(l.OpenAdjustments) != 0 {
			t.Errorf("Tahoe Sam open_adjustments = %+v, want empty", l.OpenAdjustments)
		}
	}
}
