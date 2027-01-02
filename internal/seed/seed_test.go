package seed

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/fx"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/testdb"
)

type failRoundTripper struct {
	t *testing.T
}

func (f failRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	f.t.Errorf("unexpected outbound HTTP request during seed test: %s %s", req.Method, req.URL.String())
	return nil, fmt.Errorf("offline seed test blocked outbound HTTP to %s", req.URL.String())
}

func setupTestEnv(t *testing.T) Options {
	t.Helper()
	conn := testdb.Open(t)

	sessions, err := auth.NewSessionManager([]byte("test-secret-key-at-least-32-bytes-long"), false)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	queries := sqlc.New(conn)
	offlineFX := fx.NewService(queries, fx.WithHTTPClient(&http.Client{Transport: failRoundTripper{t: t}}))
	r, _ := api.NewRouter(api.Deps{
		DB:        conn,
		Queries:   queries,
		Sessions:  sessions,
		FXService: offlineFX,
		Env:       "test",
		DevAuth:   true,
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
		if len(users) != 4 {
			t.Fatalf("got %d users after double seed, want 4", len(users))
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
	if len(users) != 4 {
		t.Fatalf("got %d users, want 4", len(users))
	}
	byEmail := make(map[string]sqlc.User, len(users))
	for _, u := range users {
		byEmail[u.Email] = u
	}
	alex := byEmail["alex@example.com"]
	sam := byEmail["sam@example.com"]
	jordan := byEmail["jordan@example.com"]
	taylor := byEmail["taylor@example.com"]
	if taylor.AvatarEmoji != "🌻" || taylor.AvatarColor != "#be123c" || taylor.VenmoHandle != "taylor-demo" {
		t.Fatalf("unexpected Taylor profile: %+v", taylor)
	}

	groupsByUser := make(map[string]map[string]string)
	ts := &apiClient{
		router:   opts.Router,
		sessions: opts.Sessions,
		cookies:  make(map[string]string),
	}

	for _, u := range []sqlc.User{alex, sam, jordan, taylor} {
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

	if len(groupsByUser["Alex"]) != 4 {
		t.Fatalf("Alex groups count = %d, want 4 (%+v)", len(groupsByUser["Alex"]), groupsByUser["Alex"])
	}
	householdID := groupsByUser["Alex"]["Household"]
	tahoeID := groupsByUser["Alex"]["Tahoe Trip"]
	costaRicaID := groupsByUser["Alex"]["Costa Rica Trip"]
	japanID := groupsByUser["Alex"]["Japan Trip"]
	if householdID == "" || tahoeID == "" || costaRicaID == "" || japanID == "" {
		t.Fatalf("missing expected groups: %+v", groupsByUser["Alex"])
	}
	if _, member := groupsByUser["Jordan"]["Household"]; member {
		t.Fatal("Jordan should not be a member of Household")
	}
	if _, member := groupsByUser["Taylor"]["Household"]; member {
		t.Fatal("Taylor should not be a member of Household")
	}
	if _, member := groupsByUser["Taylor"]["Tahoe Trip"]; member {
		t.Fatal("Taylor should not be a member of Tahoe Trip")
	}
	if _, member := groupsByUser["Taylor"]["Japan Trip"]; member {
		t.Fatal("Taylor should not be a member of Japan Trip")
	}
	if _, member := groupsByUser["Sam"]["Japan Trip"]; !member {
		t.Fatal("Sam should be a member of Japan Trip")
	}
	if _, member := groupsByUser["Jordan"]["Japan Trip"]; !member {
		t.Fatal("Jordan should be a member of Japan Trip")
	}

	// Verify Household custom category "Pets".
	var hhDetail api.GroupDetailDTO
	if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+householdID, nil, 200, &hhDetail); err != nil {
		t.Fatalf("Household detail: %v", err)
	}
	if !slices.Contains(hhDetail.Categories, "Pets") {
		t.Errorf("Household categories missing Pets: %v", hhDetail.Categories)
	}

	// Verify Household balances, 3 checkpoints, OpenCycleNet == YourBalanceMinor, and open items.
	wantHousehold := map[string]struct {
		user sqlc.User
		bal  int64
	}{
		"Alex": {alex, 15810}, // +12910 anchors + 4400 Costco - 5000 Chewy + 3500 Walgreens
		"Sam":  {sam, -15810},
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
		if l.LatestCheckpoint == nil || l.LatestCheckpoint.Seq != 3 {
			t.Errorf("Household %s LatestCheckpoint = %+v, want seq 3", name, l.LatestCheckpoint)
		}
		if len(l.Checkpoints) != 3 {
			t.Errorf("Household %s checkpoints count = %d, want 3", name, len(l.Checkpoints))
		}
		if len(l.OpenExpenses) != 8 {
			t.Errorf("Household %s open_expenses count = %d, want 8", name, len(l.OpenExpenses))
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
		// Settled items across C1 (4 expenses + 1 confirmed refund) + C2 (5 expenses) + C3 (3 expenses) = 13.
		if l.SettledCount != 13 {
			t.Errorf("Household %s settled_count = %d, want 13", name, l.SettledCount)
		}
		// Costco non-itemized receipt with stored line items summing to 8000 + 800 tax = 8800.
		if name == "Alex" {
			var costcoID string
			for _, exp := range l.OpenExpenses {
				if exp.Payee == "Costco" && exp.Description == "Household & Pantry Stock-Up" {
					costcoID = exp.ID
					break
				}
			}
			if costcoID == "" {
				t.Error("Household missing Costco non-itemized receipt expense")
			} else {
				var detail api.ExpenseDetailDTO
				if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+householdID+"/expenses/"+costcoID, nil, 200, &detail); err != nil {
					t.Fatalf("get Costco expense detail: %v", err)
				}
				if detail.SplitMode != "equal" || detail.AmountMinor != 8800 || detail.TaxMinor != 800 {
					t.Errorf("Costco unexpected split/amount/tax: mode=%s amt=%d tax=%d", detail.SplitMode, detail.AmountMinor, detail.TaxMinor)
				}
				if len(detail.Items) != 4 {
					t.Errorf("Costco items count = %d, want 4", len(detail.Items))
				}
				var itemSum int64
				for _, it := range detail.Items {
					itemSum += it.AmountMinor
				}
				if itemSum != 8000 {
					t.Errorf("Costco item sum = %d, want 8000", itemSum)
				}
			}
		}
		// Verify due recurring rules include Sonic / Fiber Internet (monthly) and description-only Curbside Compost & Trash (weekly).
		var foundSonic, foundCompost bool
		for _, r := range l.DueRecurring {
			if r.Payee == "Sonic" && r.Description == "Fiber Internet" && r.AmountMinor == 5000 {
				foundSonic = true
			}
			if r.Payee == "" && r.Description == "Curbside Compost & Trash" && r.AmountMinor == 1800 {
				foundCompost = true
			}
		}
		if len(l.DueRecurring) != 2 || !foundSonic || !foundCompost {
			t.Errorf("Household %s unexpected due_recurring (len=%d foundSonic=%t foundCompost=%t): %+v", name, len(l.DueRecurring), foundSonic, foundCompost, l.DueRecurring)
		}
		if name == "Alex" {
			var foundPayeeOnly, foundBothTJ, foundBothAmazon bool
			for _, exp := range l.OpenExpenses {
				if exp.Payee == "Target" && exp.Description == "" {
					foundPayeeOnly = true
				}
				if exp.Payee == "Trader Joe's" && exp.Description == "Weekly Run" {
					foundBothTJ = true
				}
				if exp.Payee == "Amazon" && exp.Description == "Order" {
					foundBothAmazon = true
				}
			}
			if !foundPayeeOnly || !foundBothTJ || !foundBothAmazon {
				t.Errorf("Household missing expected payee/description examples: payeeOnly=%t tjBoth=%t amazonBoth=%t", foundPayeeOnly, foundBothTJ, foundBothAmazon)
			}
		}
	}

	// Verify all 5 recurring cadences exist in Household.
	var recResp struct {
		Rules []api.RecurringRuleDTO `json:"rules"`
	}
	if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+householdID+"/recurring", nil, 200, &recResp); err != nil {
		t.Fatalf("Household recurring: %v", err)
	}
	freqs := map[string]bool{}
	hasBiweeklyCustom := false
	hasQuarterlyCustom := false
	for _, r := range recResp.Rules {
		freqs[r.Frequency] = true
		if r.Frequency == "custom" && r.IntervalCount == 2 && r.IntervalUnit == "weeks" {
			hasBiweeklyCustom = true
		}
		if r.Frequency == "custom" && r.IntervalCount == 3 && r.IntervalUnit == "months" {
			hasQuarterlyCustom = true
		}
	}
	for _, wantFreq := range []string{"weekly", "monthly", "yearly", "custom"} {
		if !freqs[wantFreq] {
			t.Errorf("Household missing recurring frequency %q (got %v)", wantFreq, freqs)
		}
	}
	if !hasBiweeklyCustom || !hasQuarterlyCustom {
		t.Errorf("Household missing custom 2-week (%v) or 3-month (%v) recurring rule", hasBiweeklyCustom, hasQuarterlyCustom)
	}
	for _, r := range recResp.Rules {
		if filtered := ledger.FilterCategoryDuplicateTags(r.Tags, r.Category); !slices.Equal(filtered, r.Tags) {
			t.Errorf("seeded recurring rule %q (category=%q) has duplicate category tag(s): tags=%v filtered=%v", r.Description, r.Category, r.Tags, filtered)
		}
	}

	// Verify no seeded expense (open or settled) across any group has a tag duplicating its own category.
	for grpName, grpID := range groupsByUser["Alex"] {
		var l api.LedgerResponse
		if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+grpID+"/ledger?include_settled=true", nil, 200, &l); err != nil {
			t.Fatalf("ledger for %s: %v", grpName, err)
		}
		for _, exp := range l.OpenExpenses {
			if filtered := ledger.FilterCategoryDuplicateTags(exp.Tags, exp.Category); !slices.Equal(filtered, exp.Tags) {
				t.Errorf("seeded %s open expense %q (category=%q) has duplicate category tag(s): tags=%v filtered=%v", grpName, exp.Description, exp.Category, exp.Tags, filtered)
			}
		}
		for _, item := range l.SettledItems {
			if filtered := ledger.FilterCategoryDuplicateTags(item.Tags, item.Category); !slices.Equal(filtered, item.Tags) {
				t.Errorf("seeded %s settled item %q (category=%q) has duplicate category tag(s): tags=%v filtered=%v", grpName, item.Description, item.Category, item.Tags, filtered)
			}
		}
	}

	// Verify active private statement import draft owned by Alex in Household.
	var draftsResp struct {
		Drafts []api.ImportDraftSummaryDTO `json:"drafts"`
	}
	if err := ts.do(ctx, alex.ID, "GET", "/api/import-drafts?group_id="+householdID, nil, 200, &draftsResp); err != nil {
		t.Fatalf("Alex import drafts: %v", err)
	}
	if len(draftsResp.Drafts) != 1 {
		t.Fatalf("Alex import drafts count = %d, want 1", len(draftsResp.Drafts))
	}
	var draft api.ImportDraftDTO
	if err := ts.do(ctx, alex.ID, "GET", "/api/import-drafts/"+draftsResp.Drafts[0].ID, nil, 200, &draft); err != nil {
		t.Fatalf("get Alex import draft: %v", err)
	}
	if len(draft.Rows) != 4 {
		t.Errorf("draft rows = %d, want 4", len(draft.Rows))
	}
	var hasDup, hasRefund, hasMetadata, hasTJBoth, hasPhilzPayeeOnly bool
	for _, row := range draft.Rows {
		if row.DuplicateOfExpenseID != "" {
			hasDup = true
		}
		if row.IsRefund {
			hasRefund = true
		}
		if row.Payee == "Whole Foods" && row.Description == "" && row.Metadata["card"] == "Visa *4242" && row.Metadata["store"] == "Noe Valley" && row.Metadata["order_id"] == "WFM-3109" {
			hasMetadata = true
		}
		if row.Payee == "Trader Joe's" && row.Description == "Weekly Run" {
			hasTJBoth = true
		}
		if row.Payee == "Philz Coffee" && row.Description == "" {
			hasPhilzPayeeOnly = true
		}
	}
	if !hasDup || !hasRefund || !hasMetadata || !hasTJBoth || !hasPhilzPayeeOnly {
		t.Errorf("draft missing expected features: hasDup=%t hasRefund=%t hasMetadata=%t hasTJBoth=%t hasPhilzPayeeOnly=%t rows=%+v", hasDup, hasRefund, hasMetadata, hasTJBoth, hasPhilzPayeeOnly, draft.Rows)
	}
	// Draft must remain private to Alex.
	if err := ts.do(ctx, sam.ID, "GET", "/api/import-drafts/"+draft.ID, nil, 403, nil); err != nil {
		t.Fatalf("expected Sam to get 403 on Alex's draft: %v", err)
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
		"Alex":   {alex, 24300, false, 5}, // +12000 post-C1 + 5000 lift + 12000 ski - 4700 gas
		"Sam":    {sam, 0, true, 3},       // sees Alex/Jordan's 3 open expenses with caller_involved=false
		"Jordan": {jordan, -24300, false, 5},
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
		if name == "Sam" {
			for _, exp := range l.OpenExpenses {
				if exp.CallerInvolved || exp.UserNetMinor != 0 {
					t.Errorf("Tahoe Sam non-caller expense %q: caller_involved=%v user_net_minor=%d, want false/0", exp.Description, exp.CallerInvolved, exp.UserNetMinor)
				}
			}
			if len(l.OpenAdjustments) != 0 {
				t.Errorf("Tahoe Sam open_adjustments = %+v, want empty", l.OpenAdjustments)
			}
		}
	}

	// Verify Costa Rica Trip custom category, 4-person balances, and simplified transfers.
	var crDetail api.GroupDetailDTO
	if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+costaRicaID, nil, 200, &crDetail); err != nil {
		t.Fatalf("Costa Rica detail: %v", err)
	}
	if !slices.Contains(crDetail.Categories, "Excursions") {
		t.Errorf("Costa Rica categories missing Excursions: %v", crDetail.Categories)
	}

	wantCostaRica := map[string]struct {
		user sqlc.User
		bal  int64
	}{
		"Alex":   {alex, 33925},
		"Sam":    {sam, -11925},
		"Jordan": {jordan, -25075},
		"Taylor": {taylor, 3075},
	}
	for name, tc := range wantCostaRica {
		var l api.LedgerResponse
		if err := ts.do(ctx, tc.user.ID, "GET", "/api/groups/"+costaRicaID+"/ledger", nil, 200, &l); err != nil {
			t.Fatalf("Costa Rica ledger for %s: %v", name, err)
		}
		if l.YourBalanceMinor != tc.bal {
			t.Errorf("Costa Rica %s YourBalanceMinor = %d, want %d", name, l.YourBalanceMinor, tc.bal)
		}
		if l.OpenCycleNetMinor != l.YourBalanceMinor {
			t.Errorf("Costa Rica %s OpenCycleNetMinor (%d) != YourBalanceMinor (%d)", name, l.OpenCycleNetMinor, l.YourBalanceMinor)
		}
		if l.LatestCheckpoint != nil {
			t.Errorf("Costa Rica %s unexpected checkpoint: %+v", name, l.LatestCheckpoint)
		}
		if len(l.OpenExpenses) != 6 {
			t.Errorf("Costa Rica %s open_expenses count = %d, want 6", name, len(l.OpenExpenses))
		}
		if len(l.OpenRefunds) != 1 {
			t.Errorf("Costa Rica %s open_refunds count = %d, want 1", name, len(l.OpenRefunds))
		}
		if len(l.OpenSettlements) != 1 {
			t.Errorf("Costa Rica %s open_settlements count = %d, want 1", name, len(l.OpenSettlements))
		} else {
			wantInvolved := name == "Alex" || name == "Taylor"
			if l.OpenSettlements[0].CallerInvolved != wantInvolved {
				t.Errorf("Costa Rica %s open_settlements[0].caller_involved = %v, want %v", name, l.OpenSettlements[0].CallerInvolved, wantInvolved)
			}
			if !wantInvolved && l.OpenSettlements[0].DeltaMinor != 0 {
				t.Errorf("Costa Rica %s open_settlements[0].delta_minor = %d, want 0", name, l.OpenSettlements[0].DeltaMinor)
			}
		}
		// Simplified transfers must reconcile exactly with every member's balance.
		if name == "Alex" {
			if len(l.SimplifiedTransfers) == 0 {
				t.Error("Costa Rica expected non-empty simplified_transfers")
			}
			net := map[string]int64{}
			for _, tr := range l.SimplifiedTransfers {
				net[tr.FromUserID] -= tr.AmountMinor
				net[tr.ToUserID] += tr.AmountMinor
			}
			for mName, mTC := range wantCostaRica {
				if net[mTC.user.ID] != mTC.bal {
					t.Errorf("Costa Rica transfer net for %s = %d, want %d", mName, net[mTC.user.ID], mTC.bal)
				}
			}
		}
	}

	// Verify Japan Trip multi-currency FX (JPY -> USD), reconciled JPY settlements,
	// completed Splitwise import batch, and pending Splitwise FX draft.
	var jpDetail api.GroupDetailDTO
	if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+japanID, nil, 200, &jpDetail); err != nil {
		t.Fatalf("Japan Trip detail: %v", err)
	}
	if jpDetail.Currency != "USD" {
		t.Errorf("Japan Trip currency = %q, want USD", jpDetail.Currency)
	}

	wantJapan := map[string]struct {
		user         sqlc.User
		bal          int64
		settledCount int
	}{
		"Alex":   {alex, 394, 4},
		"Sam":    {sam, 1981, 5},
		"Jordan": {jordan, -2375, 5},
	}
	for name, tc := range wantJapan {
		var l api.LedgerResponse
		if err := ts.do(ctx, tc.user.ID, "GET", "/api/groups/"+japanID+"/ledger?include_settled=true", nil, 200, &l); err != nil {
			t.Fatalf("Japan Trip ledger for %s: %v", name, err)
		}
		if l.YourBalanceMinor != tc.bal {
			t.Errorf("Japan Trip %s YourBalanceMinor = %d, want %d", name, l.YourBalanceMinor, tc.bal)
		}
		if l.OpenCycleNetMinor != l.YourBalanceMinor {
			t.Errorf("Japan Trip %s OpenCycleNetMinor (%d) != YourBalanceMinor (%d)", name, l.OpenCycleNetMinor, l.YourBalanceMinor)
		}
		if l.LatestCheckpoint == nil || l.LatestCheckpoint.Seq != 1 {
			t.Errorf("Japan Trip %s LatestCheckpoint = %+v, want seq 1", name, l.LatestCheckpoint)
		}
		if l.SettledCount != tc.settledCount {
			t.Errorf("Japan Trip %s settled_count = %d, want %d", name, l.SettledCount, tc.settledCount)
		}
		if len(l.OpenExpenses) != 5 {
			t.Errorf("Japan Trip %s open_expenses count = %d, want 5", name, len(l.OpenExpenses))
		}
		if name == "Alex" {
			var jpyOpenCount int
			var foundPayeeOnly, foundDescOnly, foundBoth bool
			for _, exp := range l.OpenExpenses {
				if exp.OriginalCurrency == "JPY" {
					jpyOpenCount++
					if exp.OriginalAmountMinor == nil || *exp.OriginalAmountMinor <= 0 || exp.FXRate == "" || exp.FXRateDate == "" {
						t.Errorf("Japan Trip open JPY expense %q missing FX metadata: %+v", exp.Description, exp)
					}
				}
				if exp.Payee == "FamilyMart" && exp.Description == "" {
					foundPayeeOnly = true
				}
				if exp.Payee == "" && exp.Description == "Kyoto Bus Day Pass" {
					foundDescOnly = true
				}
				if exp.Payee == "JR Central" && strings.Contains(exp.Description, "Shinkansen") {
					foundBoth = true
				}
			}
			if jpyOpenCount != 4 {
				t.Errorf("Japan Trip open JPY expense count = %d, want 4", jpyOpenCount)
			}
			if !foundPayeeOnly || !foundDescOnly || !foundBoth {
				t.Errorf("Japan Trip missing payee/description shapes: payeeOnly=%t descOnly=%t both=%t", foundPayeeOnly, foundDescOnly, foundBoth)
			}

			var jpySettledCount int
			for _, st := range l.SettledSettlements {
				if st.OriginalCurrency == "JPY" && st.OriginalAmountMinor != nil && *st.OriginalAmountMinor > 0 && st.FXRate != "" && st.Method == "cash" {
					jpySettledCount++
				}
			}
			if jpySettledCount != 2 {
				t.Errorf("Japan Trip reconciled JPY settled_settlements = %d, want 2 (%+v)", jpySettledCount, l.SettledSettlements)
			}
		}
	}

	// Verify completed Splitwise import_batch activity log entry in Japan Trip.
	var jpAct struct {
		Activities []api.ActivityLogDTO `json:"activities"`
	}
	if err := ts.do(ctx, alex.ID, "GET", "/api/groups/"+japanID+"/activity", nil, 200, &jpAct); err != nil {
		t.Fatalf("Japan Trip activity: %v", err)
	}
	var batchLogCount int
	for _, a := range jpAct.Activities {
		if a.EntityType == "import_batch" && a.Action == "imported" && strings.Contains(a.AfterJSON, "splitwise") {
			batchLogCount++
		}
	}
	if batchLogCount != 1 {
		t.Fatalf("Japan Trip import_batch activity count = %d, want 1", batchLogCount)
	}

	// Verify both pending Splitwise draft (active list) and completed Splitwise batch (include_cleared=true).
	var jpActiveDrafts struct {
		Drafts []api.ImportDraftSummaryDTO `json:"drafts"`
	}
	if err := ts.do(ctx, alex.ID, "GET", "/api/import-drafts?group_id="+japanID, nil, 200, &jpActiveDrafts); err != nil {
		t.Fatalf("Japan Trip active import drafts: %v", err)
	}
	if len(jpActiveDrafts.Drafts) != 1 || jpActiveDrafts.Drafts[0].Source != "splitwise" || jpActiveDrafts.Drafts[0].UncommittedRows != 4 {
		t.Fatalf("Japan Trip active import drafts = %+v, want 1 pending splitwise draft with 4 rows", jpActiveDrafts.Drafts)
	}
	var jpPendingDraft api.ImportDraftDTO
	if err := ts.do(ctx, alex.ID, "GET", "/api/import-drafts/"+jpActiveDrafts.Drafts[0].ID, nil, 200, &jpPendingDraft); err != nil {
		t.Fatalf("get Japan Trip pending draft: %v", err)
	}
	for _, row := range jpPendingDraft.Rows {
		if row.OriginalCurrency != "JPY" || row.OriginalAmountMinor == nil || *row.OriginalAmountMinor <= 0 || row.FXRate == "" || row.Category == "" {
			t.Errorf("Japan Trip pending draft row missing FX/category: %+v", row)
		}
	}
	if err := ts.do(ctx, sam.ID, "GET", "/api/import-drafts/"+jpPendingDraft.ID, nil, 403, nil); err != nil {
		t.Fatalf("expected Sam to get 403 on Alex's Japan pending draft: %v", err)
	}

	var jpAllDrafts struct {
		Drafts []api.ImportDraftSummaryDTO `json:"drafts"`
	}
	if err := ts.do(ctx, alex.ID, "GET", "/api/import-drafts?group_id="+japanID+"&include_cleared=true", nil, 200, &jpAllDrafts); err != nil {
		t.Fatalf("Japan Trip all import drafts: %v", err)
	}
	if len(jpAllDrafts.Drafts) != 2 {
		t.Fatalf("Japan Trip include_cleared drafts = %d, want 2 (%+v)", len(jpAllDrafts.Drafts), jpAllDrafts.Drafts)
	}
	var foundCompleted bool
	for _, d := range jpAllDrafts.Drafts {
		if d.Source == "splitwise" && d.CommittedRows == 4 && d.UncommittedRows == 0 {
			foundCompleted = true
		}
	}
	if !foundCompleted {
		t.Fatalf("Japan Trip missing completed Splitwise batch draft: %+v", jpAllDrafts.Drafts)
	}
}

func TestCleanupPartialSeed(t *testing.T) {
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
	userIDs := make([]string, 0, len(users))
	for _, u := range users {
		userIDs = append(userIDs, u.ID)
	}

	rows, err := opts.DB.QueryContext(ctx, "SELECT id FROM groups")
	if err != nil {
		t.Fatalf("select group ids: %v", err)
	}
	var groupIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			t.Fatalf("scan group id: %v", err)
		}
		groupIDs = append(groupIDs, id)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close group rows: %v", err)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("group rows err: %v", err)
	}
	if len(userIDs) != 4 || len(groupIDs) != 4 {
		t.Fatalf("precondition failed: users=%d groups=%d, want 4/4", len(userIDs), len(groupIDs))
	}

	if err := cleanupPartialSeed(ctx, opts.DB, userIDs, groupIDs); err != nil {
		t.Fatalf("cleanupPartialSeed failed: %v", err)
	}

	for _, table := range []string{"users", "groups", "expenses", "import_drafts", "import_draft_rows"} {
		var count int
		if err := opts.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("table %s count after cleanup = %d, want 0", table, count)
		}
	}

	fkRows, err := opts.DB.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	defer func() { _ = fkRows.Close() }()
	if fkRows.Next() {
		var tbl, parent string
		var rowid, fkid int
		_ = fkRows.Scan(&tbl, &rowid, &parent, &fkid)
		t.Fatalf("foreign_key_check violation after cleanup: table=%s rowid=%d parent=%s fkid=%d", tbl, rowid, parent, fkid)
	}
	if err := fkRows.Err(); err != nil {
		t.Fatalf("foreign_key_check err: %v", err)
	}
}
