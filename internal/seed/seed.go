package seed

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/nathanperkins/splitledger/internal/auth"
	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

// Options configures optional local development demo seeding.
type Options struct {
	DB             *sql.DB
	Queries        *sqlc.Queries
	Sessions       *auth.SessionManager
	Router         http.Handler
	DevAuthEnabled bool
	SeedDemoEnv    string
}

func isSeedDemoDisabled(raw string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return false
	}
	if trimmed == "no" || trimmed == "off" {
		return true
	}
	enabled, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false
	}
	return !enabled
}

// RunIfDevEmpty seeds rich demo groups, expenses, settlements, adjustments,
// comments, reactions, and a soft-deleted expense strictly when DevAuthEnabled
// is true, SeedDemoEnv is not disabled ("false", "0", "no", "off", etc.), and
// the users table is empty.
//
// All ledger mutations execute directly against opts.Router.ServeHTTP using
// signed session cookies (without importing net/http/httptest, keeping
// production flag.CommandLine clean).
func RunIfDevEmpty(ctx context.Context, opts Options) (bool, error) {
	if !opts.DevAuthEnabled {
		return false, nil
	}
	if isSeedDemoDisabled(opts.SeedDemoEnv) {
		return false, nil
	}
	if opts.DB == nil || opts.Queries == nil || opts.Sessions == nil || opts.Router == nil {
		return false, fmt.Errorf("seed: DB, Queries, Sessions, and Router are required")
	}

	var userCount int
	if err := opts.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		return false, fmt.Errorf("seed: count users: %w", err)
	}
	if userCount > 0 {
		return false, nil
	}

	createdUserIDs := make([]string, 0, 3)
	createdGroupIDs := make([]string, 0, 2)
	succeeded := false
	defer func() {
		if !succeeded {
			cleanupPartialSeed(context.Background(), opts.DB, createdUserIDs, createdGroupIDs)
		}
	}()

	alex, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "alex@example.com",
		Name:        "Alex",
		AvatarUrl:   "",
		AvatarEmoji: "🦊",
		AvatarColor: "#0f766e",
		VenmoHandle: "alex-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Alex: %w", err)
	}
	createdUserIDs = append(createdUserIDs, alex.ID)

	sam, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "sam@example.com",
		Name:        "Sam",
		AvatarUrl:   "",
		AvatarEmoji: "🦦",
		AvatarColor: "#4338ca",
		VenmoHandle: "sam-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Sam: %w", err)
	}
	createdUserIDs = append(createdUserIDs, sam.ID)

	jordan, err := opts.Queries.CreateUser(ctx, sqlc.CreateUserParams{
		ID:          db.NewID(),
		Email:       "jordan@example.com",
		Name:        "Jordan",
		AvatarUrl:   "",
		AvatarEmoji: "🐻",
		AvatarColor: "#b45309",
		VenmoHandle: "jordan-demo",
		GoogleSub:   sql.NullString{},
		CreatedAt:   db.NowRFC3339(),
	})
	if err != nil {
		return false, fmt.Errorf("seed: create Jordan: %w", err)
	}
	createdUserIDs = append(createdUserIDs, jordan.ID)

	c := &apiClient{
		router:   opts.Router,
		sessions: opts.Sessions,
		cookies:  make(map[string]string),
	}

	hhID, err := seedHousehold(ctx, c, alex, sam)
	if hhID != "" {
		createdGroupIDs = append(createdGroupIDs, hhID)
	}
	if err != nil {
		return false, err
	}

	tahoeID, err := seedTahoeTrip(ctx, c, alex, sam, jordan)
	if tahoeID != "" {
		createdGroupIDs = append(createdGroupIDs, tahoeID)
	}
	if err != nil {
		return false, err
	}

	succeeded = true
	return true, nil
}

// cleanupPartialSeed removes rows created during a failed seed run so the
// next dev startup can retry cleanly against an empty users table.
func cleanupPartialSeed(ctx context.Context, sqlDB *sql.DB, userIDs, groupIDs []string) {
	for _, gid := range groupIDs {
		_, _ = sqlDB.ExecContext(ctx, "DELETE FROM groups WHERE id = ?", gid)
	}
	for _, uid := range userIDs {
		_, _ = sqlDB.ExecContext(ctx, "DELETE FROM users WHERE id = ?", uid)
	}
}

type responseRecorder struct {
	header http.Header
	buf    bytes.Buffer
	code   int
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{
		header: make(http.Header),
		code:   http.StatusOK,
	}
}

func (r *responseRecorder) Header() http.Header {
	return r.header
}

func (r *responseRecorder) WriteHeader(statusCode int) {
	r.code = statusCode
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	return r.buf.Write(p)
}

type apiClient struct {
	router   http.Handler
	sessions *auth.SessionManager
	cookies  map[string]string
}

func (c *apiClient) cookieFor(userID string) (string, error) {
	if cached, ok := c.cookies[userID]; ok {
		return cached, nil
	}
	token, err := c.sessions.Sign(userID)
	if err != nil {
		return "", fmt.Errorf("sign session for %s: %w", userID, err)
	}
	val := c.sessions.BuildCookie(token).String()
	// Send only name=value in Cookie request header.
	nv, _, _ := strings.Cut(val, ";")
	c.cookies[userID] = nv
	return nv, nil
}

func (c *apiClient) do(ctx context.Context, userID, method, path string, body any, wantStatus int, out any) error {
	cookie, err := c.cookieFor(userID)
	if err != nil {
		return err
	}

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal %s %s: %w", method, path, err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req, err := http.NewRequestWithContext(ctx, method, "http://splitledger.local"+path, reader)
	if err != nil {
		return fmt.Errorf("build %s %s: %w", method, path, err)
	}
	req.Host = "splitledger.local"
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := newResponseRecorder()
	c.router.ServeHTTP(rec, req)

	respBytes := rec.buf.Bytes()
	if rec.code != wantStatus {
		return fmt.Errorf("%s %s returned status %d (want %d): %s", method, path, rec.code, wantStatus, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return nil
}

type idResp struct {
	ID string `json:"id"`
}

func seedHousehold(ctx context.Context, c *apiClient, alex, sam sqlc.User) (string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Household",
		"icon":               "🏡",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", fmt.Errorf("seed Household group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	// Pre-settlement items (below C1): Alex +$60 - $20 + $50 = +$90.00
	var tjGroceries idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Trader Joe's Groceries",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-05",
		"amount_cents":    12000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"groceries"},
	}, http.StatusCreated, &tjGroceries); err != nil {
		return grp.ID, fmt.Errorf("seed TJ's groceries: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "Electric Bill",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-12-08",
		"amount_cents":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"utilities"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed electric bill: %w", err)
	}

	var sushi idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Rintaro",
		"description":     "Sushi Dinner",
		"icon":            "🍣",
		"category":        "Dining",
		"expense_date":    "2026-12-10",
		"amount_cents":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"dining", "date-night"},
		"comment":         "Omakase anniversary dinner",
	}, http.StatusCreated, &sushi); err != nil {
		return grp.ID, fmt.Errorf("seed sushi dinner: %w", err)
	}

	for _, uid := range []string{alex.ID, sam.ID} {
		if err := c.do(ctx, uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   sushi.ID,
			"emoji":       "🍣",
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed sushi reaction: %w", err)
		}
	}

	// Settlement C1 (2026-12-15): Sam pays Alex $90.00 via venmo -> stamps C1 for both.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_cents": 9000,
		"method":       "venmo",
		"note":         "Mid-month settle up",
		"settled_date": "2026-12-15",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Household settlement C1: %w", err)
	}

	// Post-settlement edit on Sushi Dinner: $100.00 -> $116.00 (creates Adjustment +$8.00 / -$8.00).
	if err := c.do(ctx, alex.ID, http.MethodPatch, base+"/expenses/"+sushi.ID, map[string]any{
		"amount_cents": 11600,
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed sushi post-settlement edit: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+sushi.ID+"/comments", map[string]any{
		"body": "Tip settled on card statement — added the extra $16.",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed sushi tip comment: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   sushi.ID,
		"emoji":       "🔥",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed sushi fire reaction: %w", err)
	}

	// Backdated open expense (dated before 2026-12-15 settlement line).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "SFMTA",
		"description":     "Parking Ticket",
		"icon":            "🅿️",
		"category":        "Transport",
		"expense_date":    "2026-12-11",
		"amount_cents":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"transport"},
		"comment":         "Forgot to enter this before we settled!",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed parking ticket: %w", err)
	}

	// Soft-deleted expense (shows in Activity Log with Undo / Restore).
	var dupCoffee idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Duplicate Coffee Charge",
		"icon":            "🗑️",
		"category":        "Dining",
		"expense_date":    "2026-12-17",
		"amount_cents":    1250,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"dining"},
	}, http.StatusCreated, &dupCoffee); err != nil {
		return grp.ID, fmt.Errorf("seed duplicate coffee charge: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodDelete, base+"/expenses/"+dupCoffee.ID, nil, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed delete duplicate coffee charge: %w", err)
	}

	// Everyday open expenses.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Blue Bottle",
		"description":     "Coffee & Pastries",
		"icon":            "☕",
		"category":        "Dining",
		"expense_date":    "2026-12-18",
		"amount_cents":    2400,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"dining"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed coffee & pastries: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Target Household",
		"icon":            "🛋️",
		"category":        "Household",
		"expense_date":    "2026-12-19",
		"amount_cents":    8500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "percent",
		"percents": map[string]float64{
			alex.ID: 60,
			sam.ID:  40,
		},
		"tags": []string{"household"},
		"metadata": map[string]string{
			"store": "Target",
			"city":  "SF",
		},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Target household: %w", err)
	}

	var amazon struct {
		ID    string `json:"id"`
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Amazon Order",
		"icon":            "📦",
		"category":        "Shopping",
		"expense_date":    "2026-12-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_cents":       1000,
		"items": []map[string]any{
			{
				"name":              "Yoga Mat",
				"amount_cents":      4000,
				"quantity":          1,
				"assigned_user_ids": []string{sam.ID},
			},
			{
				"name":              "Soap Refill (2-pack)",
				"amount_cents":      4000,
				"quantity":          2,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "USB-C Braided Cable",
				"amount_cents":      2000,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID},
			},
		},
		"tags": []string{"household"},
	}, http.StatusCreated, &amazon); err != nil {
		return grp.ID, fmt.Errorf("seed Amazon order: %w", err)
	}
	var yogaMatID string
	for _, it := range amazon.Items {
		if it.Name == "Yoga Mat" {
			yogaMatID = it.ID
			break
		}
	}
	if yogaMatID == "" {
		return grp.ID, fmt.Errorf("seed Amazon order: missing Yoga Mat item ID")
	}
	for _, r := range []struct {
		uid   string
		emoji string
	}{
		{alex.ID, "📦"},
		{sam.ID, "📦"},
		{sam.ID, "👍"},
	} {
		if err := c.do(ctx, r.uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   amazon.ID,
			"emoji":       r.emoji,
		}, http.StatusOK, nil); err != nil {
			return grp.ID, fmt.Errorf("seed Amazon reaction: %w", err)
		}
	}

	var weeklyTJ idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Trader Joe's Weekly Run",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-22",
		"amount_cents":    6420,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"groceries"},
		"comment":         "Grabbed extra oat milk & eggs for the week.",
	}, http.StatusCreated, &weeklyTJ); err != nil {
		return grp.ID, fmt.Errorf("seed weekly TJ's run: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   weeklyTJ.ID,
		"emoji":       "🛒",
	}, http.StatusOK, nil); err != nil {
		return grp.ID, fmt.Errorf("seed weekly TJ's reaction: %w", err)
	}

	// Linked confirmed refund on settled Trader Joe's Groceries ($18.00 proportional, received by Alex -> Alex -$9.00, Sam +$9.00).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+tjGroceries.ID+"/refunds", map[string]any{
		"description":         "Returned spoiled avocados & olive oil",
		"refund_date":         "2026-12-19",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_cents":        1800,
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed TJ confirmed refund: %w", err)
	}

	// Linked pending items refund on Amazon Order (Yoga Mat qty 1 = $44.00 incl. tax -> $0.00 until confirmed).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+amazon.ID+"/refunds", map[string]any{
		"description":         "Refund: Yoga Mat (Amazon Order)",
		"refund_date":         "2026-12-22",
		"mode":                "items",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"items": []map[string]any{
			{
				"expense_item_id": yogaMatID,
				"quantity":        1,
			},
		},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Amazon pending refund: %w", err)
	}

	// Due suggested recurring monthly bill ($50.00, $0.00 balance impact until confirmed).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring", map[string]any{
		"description":     "Sonic Fiber Internet",
		"icon":            "🌐",
		"category":        "Utilities",
		"tags":            []string{"utilities", "internet"},
		"amount_cents":    5000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "default",
		"day_of_month":    1,
		"next_run_date":   "2026-12-01",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Sonic Fiber Internet recurring rule: %w", err)
	}

	return grp.ID, nil
}

func seedTahoeTrip(ctx context.Context, c *apiClient, alex, sam, jordan sqlc.User) (string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Tahoe Trip",
		"icon":               "🎿",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID, jordan.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", fmt.Errorf("seed Tahoe Trip group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Truckee Cabin",
		"icon":            "🏔️",
		"category":        "Travel",
		"expense_date":    "2026-12-12",
		"amount_cents":    30000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID, jordan.ID},
		"tags":            []string{"travel"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Truckee cabin: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Cabin Snacks",
		"icon":            "🧀",
		"category":        "Groceries",
		"expense_date":    "2026-12-13",
		"amount_cents":    6000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID, jordan.ID},
		"tags":            []string{"groceries"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed cabin snacks: %w", err)
	}

	// Sam pays Alex $60.00 -> stamps Sam's personal settlement line C1 while Alex & Jordan remain open.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_cents": 6000,
		"method":       "venmo",
		"note":         "Settling cabin & snacks",
		"settled_date": "2026-12-15",
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed Tahoe settlement for Sam: %w", err)
	}

	// Lift Tickets shared only between Alex & Jordan so Sam remains cleanly at $0.00.
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Lift Tickets",
		"icon":            "🎿",
		"category":        "Travel",
		"expense_date":    "2026-12-16",
		"amount_cents":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, jordan.ID},
		"tags":            []string{"travel"},
	}, http.StatusCreated, nil); err != nil {
		return grp.ID, fmt.Errorf("seed lift tickets: %w", err)
	}

	return grp.ID, nil
}
