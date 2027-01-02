package seed

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
)

type householdAmazonRefs struct {
	orderID   string
	yogaMatID string
}

// Open Cycle (above Dec 15 settlement line):
// Post-settlement edit on Sushi Dinner (+800 adj), backdated parking ticket,
// and soft-deleted duplicate coffee charge.
func seedHouseholdPostSettlementItems(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User, sushiID string) error {
	// Post-settlement edit on Sushi Dinner: $100.00 -> $116.00 (creates Adjustment +$8.00 / -$8.00).
	if err := c.do(ctx, alex.ID, http.MethodPatch, base+"/expenses/"+sushiID, map[string]any{
		"amount_minor": 11600,
	}, http.StatusOK, nil); err != nil {
		return fmt.Errorf("seed sushi post-settlement edit: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+sushiID+"/comments", map[string]any{
		"body": "Tip settled on card statement — added the extra $16.",
	}, http.StatusCreated, nil); err != nil {
		return fmt.Errorf("seed sushi tip comment: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   sushiID,
		"emoji":       "🔥",
	}, http.StatusOK, nil); err != nil {
		return fmt.Errorf("seed sushi fire reaction: %w", err)
	}

	// Backdated open expense (dated before 2026-12-15 settlement line).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "SFMTA",
		"description":     "Parking Ticket",
		"icon":            "🅿️",
		"category":        "Transport",
		"expense_date":    "2026-12-11",
		"amount_minor":    2000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
		"comment":         "Forgot to enter this before we settled!",
	}, http.StatusCreated, nil); err != nil {
		return fmt.Errorf("seed parking ticket: %w", err)
	}

	// Soft-deleted expense (shows in Activity Log with Undo / Restore).
	var dupCoffee idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"description":     "Duplicate Coffee Charge",
		"icon":            "🗑️",
		"category":        "Dining",
		"expense_date":    "2026-12-17",
		"amount_minor":    1250,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &dupCoffee); err != nil {
		return fmt.Errorf("seed duplicate coffee charge: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodDelete, base+"/expenses/"+dupCoffee.ID, nil, http.StatusOK, nil); err != nil {
		return fmt.Errorf("seed delete duplicate coffee charge: %w", err)
	}

	return nil
}

// Everyday open expenses in Household's open cycle.
func seedHouseholdOpenExpenses(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User) (householdAmazonRefs, error) {
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Blue Bottle",
		"description":     "Coffee & Pastries",
		"icon":            "☕",
		"category":        "Dining",
		"expense_date":    "2026-12-18",
		"amount_minor":    2400,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed coffee & pastries: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Target",
		"description":     "",
		"icon":            "🛋️",
		"category":        "Household",
		"expense_date":    "2026-12-19",
		"amount_minor":    8500,
		"paid_by_user_id": alex.ID,
		"split_mode":      "percent",
		"percents": map[string]float64{
			alex.ID: 60,
			sam.ID:  40,
		},
		"tags": []string{},
		"metadata": map[string]string{
			"store": "Target",
			"city":  "SF",
		},
	}, http.StatusCreated, nil); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Target household: %w", err)
	}

	amazon, err := seedHouseholdAmazonOrder(ctx, c, base, alex, sam)
	if err != nil {
		return householdAmazonRefs{}, err
	}

	// Non-itemized receipt with stored line items summing to $80.00 + $8.00 tax = $88.00 paid.
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Costco",
		"description":     "Household & Pantry Stock-Up",
		"icon":            "🧾",
		"category":        "Household",
		"expense_date":    "2026-12-21",
		"amount_minor":    8800,
		"tax_minor":       800,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"items": []map[string]any{
			{
				"name":              "Paper Towels (12-pack)",
				"amount_minor":      2200,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Olive Oil (2L)",
				"amount_minor":      2400,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Dishwasher Pods",
				"amount_minor":      1800,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "Cold Brew Multi-Pack",
				"amount_minor":      1600,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
		},
		"tags": []string{"groceries"},
		"metadata": map[string]string{
			"order_id": "COST-4410",
			"card":     "Visa *4242",
		},
		"comment": "$10.00 Costco instant coupon applied across item prices at checkout.",
	}, http.StatusCreated, nil); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Costco stock-up: %w", err)
	}

	// Shares split expense (2:1 shares -> Alex owes $50.00, Sam owes $25.00).
	var chewy idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Chewy",
		"description":     "Dog Food & Treats",
		"icon":            "🐾",
		"category":        "Pets",
		"expense_date":    "2026-12-21",
		"amount_minor":    7500,
		"paid_by_user_id": sam.ID,
		"split_mode":      "shares",
		"shares": map[string]float64{
			alex.ID: 2,
			sam.ID:  1,
		},
		"tags": []string{},
		"metadata": map[string]string{
			"order_id": "CHWY-8821",
		},
	}, http.StatusCreated, &chewy); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Chewy dog food: %w", err)
	}
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   chewy.ID,
		"emoji":       "🐾",
	}, http.StatusOK, nil); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Chewy reaction: %w", err)
	}

	var weeklyTJ idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Weekly Run",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-22",
		"amount_minor":    6420,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
		"comment":         "Grabbed extra oat milk & eggs for the week.",
	}, http.StatusCreated, &weeklyTJ); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed weekly TJ's run: %w", err)
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   weeklyTJ.ID,
		"emoji":       "🛒",
	}, http.StatusOK, nil); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed weekly TJ's reaction: %w", err)
	}

	// Exact split expense (Alex $23.40, Sam $35.00).
	var walgreens idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Walgreens",
		"description":     "Pharmacy & First Aid",
		"icon":            "💊",
		"category":        "Health",
		"expense_date":    "2026-12-23",
		"amount_minor":    5840,
		"paid_by_user_id": alex.ID,
		"split_mode":      "exact",
		"exact_minor": map[string]int64{
			alex.ID: 2340,
			sam.ID:  3500,
		},
		"tags":    []string{},
		"comment": "Grabbed allergy meds and bandages.",
	}, http.StatusCreated, &walgreens); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Walgreens pharmacy: %w", err)
	}
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/reactions", map[string]any{
		"entity_type": "expense",
		"entity_id":   walgreens.ID,
		"emoji":       "👍",
	}, http.StatusOK, nil); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Walgreens reaction: %w", err)
	}

	return amazon, nil
}

func seedHouseholdAmazonOrder(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User) (householdAmazonRefs, error) {
	var amazon struct {
		ID    string `json:"id"`
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Amazon",
		"description":     "Order",
		"icon":            "📦",
		"category":        "Shopping",
		"expense_date":    "2026-12-20",
		"paid_by_user_id": alex.ID,
		"split_mode":      "itemized",
		"tax_minor":       1000,
		"items": []map[string]any{
			{
				"name":              "Yoga Mat",
				"amount_minor":      4000,
				"quantity":          1,
				"assigned_user_ids": []string{sam.ID},
			},
			{
				"name":              "Soap Refill (2-pack)",
				"amount_minor":      4000,
				"quantity":          2,
				"assigned_user_ids": []string{alex.ID, sam.ID},
			},
			{
				"name":              "USB-C Braided Cable",
				"amount_minor":      2000,
				"quantity":          1,
				"assigned_user_ids": []string{alex.ID},
			},
		},
		"tags": []string{"household"},
	}, http.StatusCreated, &amazon); err != nil {
		return householdAmazonRefs{}, fmt.Errorf("seed Amazon order: %w", err)
	}
	var yogaMatID string
	for _, it := range amazon.Items {
		if it.Name == "Yoga Mat" {
			yogaMatID = it.ID
			break
		}
	}
	if yogaMatID == "" {
		return householdAmazonRefs{}, fmt.Errorf("seed Amazon order: missing Yoga Mat item ID")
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
			return householdAmazonRefs{}, fmt.Errorf("seed Amazon reaction: %w", err)
		}
	}
	return householdAmazonRefs{orderID: amazon.ID, yogaMatID: yogaMatID}, nil
}

func seedHouseholdOpenRefunds(ctx context.Context, c *apiClient, base string, alex sqlc.User, tjGroceriesID string, amazon householdAmazonRefs) error {
	// Linked confirmed refund on settled Trader Joe's Groceries ($18.00 proportional, received by Alex -> Alex -$9.00, Sam +$9.00).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+tjGroceriesID+"/refunds", map[string]any{
		"description":         "Returned spoiled avocados & olive oil",
		"refund_date":         "2026-12-19",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": alex.ID,
		"amount_minor":        1800,
	}, http.StatusCreated, nil); err != nil {
		return fmt.Errorf("seed TJ confirmed refund: %w", err)
	}

	// Linked pending items refund on Amazon Order (Yoga Mat qty 1 -> $0.00 until confirmed).
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses/"+amazon.orderID+"/refunds", map[string]any{
		"description":         "Refund: Yoga Mat (Amazon Order)",
		"refund_date":         "2026-12-22",
		"mode":                "items",
		"status":              "pending",
		"received_by_user_id": alex.ID,
		"items": []map[string]any{
			{
				"expense_item_id": amazon.yogaMatID,
				"quantity":        1,
			},
		},
	}, http.StatusCreated, nil); err != nil {
		return fmt.Errorf("seed Amazon pending refund: %w", err)
	}

	return nil
}

// All 5 recurring cadences ($0.00 balance impact until confirmed) plus a non-due
// PG&E monthly rule linked to historical PG&E expenses for trend/history display.
func seedHouseholdRecurringRules(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User, pgeExpenseIDs []string) error {
	nowUTC := time.Now().UTC()
	todayUTC := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	firstOfMonth := time.Date(todayUTC.Year(), todayUTC.Month(), 1, 0, 0, 0, 0, time.UTC)
	nextMonthFirst := time.Date(todayUTC.Year(), todayUTC.Month()+1, 1, 0, 0, 0, 0, time.UTC)

	recurringRules := []map[string]any{
		{
			"payee":           "Sonic",
			"description":     "Fiber Internet",
			"icon":            "🌐",
			"category":        "Utilities",
			"tags":            []string{"internet"},
			"amount_minor":    5000,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "monthly",
			"day_of_month":    1,
			"next_run_date":   firstOfMonth.Format("2006-01-02"),
		},
		{
			"payee":           "",
			"description":     "Curbside Compost & Trash",
			"icon":            "♻️",
			"category":        "Utilities",
			"tags":            []string{"household"},
			"amount_minor":    1800,
			"paid_by_user_id": sam.ID,
			"split_mode":      "default",
			"frequency":       "weekly",
			"next_run_date":   todayUTC.Format("2006-01-02"),
		},
		{
			"payee":           "",
			"description":     "Lawn & Garden Service",
			"icon":            "🌿",
			"category":        "Household",
			"tags":            []string{},
			"amount_minor":    6500,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "custom",
			"interval_count":  2,
			"interval_unit":   "weeks",
			"next_run_date":   todayUTC.AddDate(0, 0, 7).Format("2006-01-02"),
		},
		{
			"payee":           "",
			"description":     "City Water & Sewer",
			"icon":            "💧",
			"category":        "Utilities",
			"tags":            []string{},
			"amount_minor":    13500,
			"paid_by_user_id": sam.ID,
			"split_mode":      "default",
			"frequency":       "custom",
			"interval_count":  3,
			"interval_unit":   "months",
			"day_of_month":    1,
			"next_run_date":   nextMonthFirst.Format("2006-01-02"),
		},
		{
			"payee":           "Amazon",
			"description":     "Prime Membership",
			"icon":            "📦",
			"category":        "Shopping",
			"tags":            []string{"subscription"},
			"amount_minor":    13900,
			"paid_by_user_id": alex.ID,
			"split_mode":      "default",
			"frequency":       "yearly",
			"day_of_month":    15,
			"next_run_date":   time.Date(todayUTC.Year(), todayUTC.Month()+6, 15, 0, 0, 0, 0, time.UTC).Format("2006-01-02"),
		},
	}
	for _, rule := range recurringRules {
		if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring", rule, http.StatusCreated, nil); err != nil {
			return fmt.Errorf("seed recurring rule %q: %w", rule["description"], err)
		}
	}

	// Non-due PG&E monthly rule linked to the 3 existing historical PG&E expenses
	// ($96.00 -> $112.00 -> $40.00) so demo mode shows real history & trend with zero balance impact.
	var pgeRule idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring", map[string]any{
		"payee":           "PG&E",
		"description":     "Electric & Gas",
		"icon":            "⚡",
		"category":        "Utilities",
		"tags":            []string{},
		"amount_minor":    9600,
		"paid_by_user_id": sam.ID,
		"split_mode":      "default",
		"frequency":       "monthly",
		"day_of_month":    18,
		"next_run_date":   time.Date(todayUTC.Year(), todayUTC.Month()+1, 18, 0, 0, 0, 0, time.UTC).Format("2006-01-02"),
	}, http.StatusCreated, &pgeRule); err != nil {
		return fmt.Errorf("seed PG&E recurring rule: %w", err)
	}
	for _, expID := range pgeExpenseIDs {
		if err := c.do(ctx, alex.ID, http.MethodPost, base+"/recurring/"+pgeRule.ID+"/expenses", map[string]any{
			"expense_id": expID,
		}, http.StatusOK, nil); err != nil {
			return fmt.Errorf("link PG&E expense %s to recurring rule: %w", expID, err)
		}
	}

	return nil
}

// Active private statement import draft owned by Alex in Household.
// Generic bank CSV sign convention: negative = expense, positive = refund.
func seedHouseholdStatementDraft(ctx context.Context, c *apiClient, base string, alex sqlc.User) error {
	sampleCSV := strings.Join([]string{
		"Date,Description,Category,Amount",
		"2026-12-22,Trader Joe's Weekly Run,Groceries,-64.20",
		"2026-12-23,Target Refund,Household,15.40",
		"2026-12-21,Whole Foods Market,Groceries,-72.85",
		"2026-12-20,Philz Coffee,Dining,-16.50",
	}, "\n") + "\n"
	var draft struct {
		ID   string `json:"id"`
		Rows []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
		} `json:"rows"`
	}
	if err := c.doMultipartCSV(ctx, alex.ID, base+"/imports/parse", "december-statement-demo.csv", sampleCSV, http.StatusCreated, &draft); err != nil {
		return fmt.Errorf("seed Household statement import draft: %w", err)
	}
	for _, row := range draft.Rows {
		var patch map[string]any
		switch {
		case strings.Contains(row.Description, "Trader Joe's"):
			patch = map[string]any{
				"payee":       "Trader Joe's",
				"description": "Weekly Run",
			}
		case strings.Contains(row.Description, "Target Refund"):
			patch = map[string]any{
				"payee":       "Target",
				"description": "Refund",
			}
		case strings.Contains(row.Description, "Whole Foods"):
			patch = map[string]any{
				"payee":       "Whole Foods",
				"description": "",
				"metadata": map[string]string{
					"card":     "Visa *4242",
					"store":    "Noe Valley",
					"order_id": "WFM-3109",
				},
			}
		case strings.Contains(row.Description, "Philz Coffee"):
			patch = map[string]any{
				"payee":       "Philz Coffee",
				"description": "",
			}
		}
		if patch == nil {
			continue
		}
		if err := c.do(ctx, alex.ID, http.MethodPatch, "/api/import-drafts/"+draft.ID+"/rows/"+row.ID, patch, http.StatusOK, nil); err != nil {
			return fmt.Errorf("seed import draft row %q: %w", row.Description, err)
		}
	}

	return nil
}
