package seed

import (
	"context"
	"fmt"
	"net/http"

	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
)

type householdDecRefs struct {
	tjGroceriesID string
	pgeID         string
	sushiID       string
}

func createHouseholdGroup(ctx context.Context, c *apiClient, alex, sam sqlc.User) (string, string, error) {
	var grp idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, "/api/groups", map[string]any{
		"name":               "Household",
		"icon":               "🏡",
		"default_split_mode": "equal",
		"simplify_debts":     true,
		"member_ids":         []string{sam.ID},
	}, http.StatusCreated, &grp); err != nil {
		return "", "", fmt.Errorf("seed Household group: %w", err)
	}
	base := "/api/groups/" + grp.ID

	// Add custom category "Pets" to Household.
	hhCats := append(ledger.DefaultCategories(), "Pets")
	hhIcons := ledger.StarterCategoryIcons()
	hhIcons["Pets"] = "🐾"
	if err := c.do(ctx, alex.ID, http.MethodPatch, base, map[string]any{
		"categories":     hhCats,
		"category_icons": hhIcons,
	}, http.StatusOK, nil); err != nil {
		return grp.ID, "", fmt.Errorf("seed Household custom category Pets: %w", err)
	}

	return grp.ID, base, nil
}

// Cycle C1 (Oct 2026, settled 2026-10-31):
// Alex: +120000 - 7400 - 4800 + 6800 + 900 (refund) = +115500 (+$1,155.00)
func seedHouseholdCycleOct(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User) (string, error) {
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Parkview Apartments",
		"description":     "October Rent & HOA",
		"icon":            "🏠",
		"category":        "Housing",
		"expense_date":    "2026-10-01",
		"amount_minor":    240000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"rent"},
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Oct rent: %w", err)
	}

	var octGroceries idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "October Pantry Run",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-10-10",
		"amount_minor":    14800,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &octGroceries); err != nil {
		return "", fmt.Errorf("seed Oct groceries: %w", err)
	}

	var octPGE idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "October Electric & Gas",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-10-18",
		"amount_minor":    9600,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &octPGE); err != nil {
		return "", fmt.Errorf("seed Oct utilities: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Nopa",
		"description":     "Friday Night Dinner",
		"icon":            "🍽️",
		"category":        "Dining",
		"expense_date":    "2026-10-24",
		"amount_minor":    13600,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Oct dinner: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses/"+octGroceries.ID+"/refunds", map[string]any{
		"description":         "Returned damaged olive oil bottle",
		"refund_date":         "2026-10-20",
		"mode":                "proportional",
		"status":              "confirmed",
		"received_by_user_id": sam.ID,
		"amount_minor":        1800,
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Oct partial refund: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 115500,
		"method":       "venmo",
		"note":         "October settle up",
		"settled_date": "2026-10-31",
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Household settlement C1: %w", err)
	}

	return octPGE.ID, nil
}

// Cycle C2 (Nov 2026, settled 2026-11-30):
// Alex: -8200 + 2600 + 9000 - 7000 - 5600 = -9200 (-$92.00)
func seedHouseholdCycleNov(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User) (string, error) {
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Whole Foods",
		"description":     "November Produce & Basics",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-11-04",
		"amount_minor":    16400,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Nov groceries: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "CVS Pharmacy",
		"description":     "Flu Shots & Vitamins",
		"icon":            "💊",
		"category":        "Health",
		"expense_date":    "2026-11-09",
		"amount_minor":    5200,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Nov pharmacy: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "SF SPCA Vet",
		"description":     "Annual Vet Checkup",
		"icon":            "🐾",
		"category":        "Pets",
		"expense_date":    "2026-11-14",
		"amount_minor":    18000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Nov vet visit: %w", err)
	}

	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "The Fillmore",
		"description":     "Concert Tickets",
		"icon":            "🎵",
		"category":        "Entertainment",
		"expense_date":    "2026-11-21",
		"amount_minor":    14000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Nov concert: %w", err)
	}

	var novPGE idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "November Electric & Gas",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-11-26",
		"amount_minor":    11200,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &novPGE); err != nil {
		return "", fmt.Errorf("seed Nov utilities: %w", err)
	}

	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": alex.ID,
		"to_user_id":   sam.ID,
		"amount_minor": 9200,
		"method":       "bank",
		"note":         "November settle up",
		"settled_date": "2026-11-30",
	}, http.StatusCreated, nil); err != nil {
		return "", fmt.Errorf("seed Household settlement C2: %w", err)
	}

	return novPGE.ID, nil
}

// Cycle C3 (early Dec 2026, settled 2026-12-15):
// Iconic E2E anchor items: Alex +$60 - $20 + $50 = +$90.00
func seedHouseholdCycleDec(ctx context.Context, c *apiClient, base string, alex, sam sqlc.User) (householdDecRefs, error) {
	var tjGroceries idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Trader Joe's",
		"description":     "Groceries",
		"icon":            "🛒",
		"category":        "Groceries",
		"expense_date":    "2026-12-05",
		"amount_minor":    12000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &tjGroceries); err != nil {
		return householdDecRefs{}, fmt.Errorf("seed TJ's groceries: %w", err)
	}

	var decPGE idResp
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "PG&E",
		"description":     "Electric Bill",
		"icon":            "⚡",
		"category":        "Utilities",
		"expense_date":    "2026-12-08",
		"amount_minor":    4000,
		"paid_by_user_id": sam.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{},
	}, http.StatusCreated, &decPGE); err != nil {
		return householdDecRefs{}, fmt.Errorf("seed electric bill: %w", err)
	}

	var sushi idResp
	if err := c.do(ctx, alex.ID, http.MethodPost, base+"/expenses", map[string]any{
		"payee":           "Rintaro",
		"description":     "Sushi Dinner",
		"icon":            "🍣",
		"category":        "Dining",
		"expense_date":    "2026-12-10",
		"amount_minor":    10000,
		"paid_by_user_id": alex.ID,
		"split_mode":      "equal",
		"participants":    []string{alex.ID, sam.ID},
		"tags":            []string{"date-night"},
		"comment":         "Omakase anniversary dinner",
	}, http.StatusCreated, &sushi); err != nil {
		return householdDecRefs{}, fmt.Errorf("seed sushi dinner: %w", err)
	}

	for _, uid := range []string{alex.ID, sam.ID} {
		if err := c.do(ctx, uid, http.MethodPost, base+"/reactions", map[string]any{
			"entity_type": "expense",
			"entity_id":   sushi.ID,
			"emoji":       "🍣",
		}, http.StatusOK, nil); err != nil {
			return householdDecRefs{}, fmt.Errorf("seed sushi reaction: %w", err)
		}
	}

	// Settlement C3 (2026-12-15): Sam pays Alex $90.00 via venmo -> stamps C3 for both.
	if err := c.do(ctx, sam.ID, http.MethodPost, base+"/settlements", map[string]any{
		"from_user_id": sam.ID,
		"to_user_id":   alex.ID,
		"amount_minor": 9000,
		"method":       "venmo",
		"note":         "Mid-month settle up",
		"settled_date": "2026-12-15",
	}, http.StatusCreated, nil); err != nil {
		return householdDecRefs{}, fmt.Errorf("seed Household settlement C3: %w", err)
	}

	return householdDecRefs{
		tjGroceriesID: tjGroceries.ID,
		pgeID:         decPGE.ID,
		sushiID:       sushi.ID,
	}, nil
}
