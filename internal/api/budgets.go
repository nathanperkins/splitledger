package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/db/sqlc"
	"github.com/nathanperkins/splitledger/internal/ledger"
	"github.com/nathanperkins/splitledger/internal/push"
)

const (
	maxGroupBudgetCategories  = 50
	maxGroupBudgetTargetMinor = 1_000_000_000_00 // 1 billion major units (at 2dp)
)

// BudgetStatusRowDTO describes one configured monthly budget target (overall or per-category)
// and its exact shared net spend and pace status in integer minor units.
type BudgetStatusRowDTO struct {
	ScopeKey       string `json:"scope_key" doc:"Empty string for overall budget, lowercased category key otherwise"`
	Category       string `json:"category" doc:"Display category name, or empty string for overall monthly budget"`
	TargetMinor    int64  `json:"target_minor" doc:"Configured monthly budget target in integer minor units"`
	SpentMinor     int64  `json:"spent_minor" doc:"Shared group net spend in integer minor units (excludes personal-only expenses)"`
	RemainingMinor int64  `json:"remaining_minor" doc:"target_minor minus spent_minor (negative when over budget)"`
	UsedPct        int    `json:"used_pct" doc:"Rounded integer percent of target used"`
	PaceDeltaMinor int64  `json:"pace_delta_minor" doc:"Spent minus pro-rata pace target (positive means spending ahead of pace)"`
	Status         string `json:"status" enum:"ok,warning,over" doc:"Budget status: ok (<80%), warning (80-99%), or over (>=100%)"`
	AlertsEnabled  bool   `json:"alerts_enabled" doc:"Whether 80%/100% current-month Web Push alerts are enabled"`
}

// GroupBudgetsStatusDTO reports all optional monthly budgets and current-month pace for a group.
type GroupBudgetsStatusDTO struct {
	GroupID             string               `json:"group_id"`
	Currency            string               `json:"currency"`
	Month               string               `json:"month"`
	DaysInMonth         int                  `json:"days_in_month"`
	ElapsedDays         int                  `json:"elapsed_days"`
	IsCurrentMonth      bool                 `json:"is_current_month"`
	PacePct             int                  `json:"pace_pct" doc:"Integer percent of the month elapsed (0 for future, 100 for past)"`
	HasBudgets          bool                 `json:"has_budgets"`
	Overall             *BudgetStatusRowDTO  `json:"overall,omitempty"`
	Categories          []BudgetStatusRowDTO `json:"categories"`
	AvailableCategories []string             `json:"available_categories"`
}

// BudgetCategoryTargetInput defines a single per-category monthly budget target.
type BudgetCategoryTargetInput struct {
	Category      string `json:"category" minLength:"1" maxLength:"64"`
	TargetMinor   int64  `json:"target_minor" minimum:"1" maximum:"100000000000"`
	AlertsEnabled *bool  `json:"alerts_enabled,omitempty"`
}

// PutGroupBudgetsBody replaces all monthly budget targets for a group atomically.
type PutGroupBudgetsBody struct {
	OverallTargetMinor   *int64                      `json:"overall_target_minor,omitempty" minimum:"1" maximum:"100000000000" doc:"Optional overall monthly budget in integer minor units; omit to disable"`
	OverallAlertsEnabled *bool                       `json:"overall_alerts_enabled,omitempty" doc:"Whether push alerts are enabled for the overall budget (default true)"`
	Categories           []BudgetCategoryTargetInput `json:"categories"`
}

type getGroupBudgetsInput struct {
	GroupID string `path:"groupId"`
	Month   string `query:"month" doc:"Optional YYYY-MM month (defaults to current UTC month)"`
}

type putGroupBudgetsInput struct {
	GroupID string `path:"groupId"`
	Body    PutGroupBudgetsBody
}

type deleteGroupBudgetsInput struct {
	GroupID string `path:"groupId"`
}

type groupBudgetsOutput struct {
	Body GroupBudgetsStatusDTO
}

func (s *server) registerBudgetRoutes(humaAPI huma.API) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-group-budgets",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/budgets",
		Summary:     "Get monthly category budgets and status",
		Description: "Returns optional monthly overall and per-category budget targets with exact shared net spend and pace indicators.",
		Tags:        []string{"Spending"},
	}, s.handleGetGroupBudgets)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "put-group-budgets",
		Method:      http.MethodPut,
		Path:        "/api/groups/{groupId}/budgets",
		Summary:     "Update monthly category budgets",
		Description: "Atomically replaces optional overall and per-category monthly budget targets for a group.",
		Tags:        []string{"Spending"},
	}, s.handlePutGroupBudgets)

	huma.Register(humaAPI, huma.Operation{
		OperationID: "delete-group-budgets",
		Method:      http.MethodDelete,
		Path:        "/api/groups/{groupId}/budgets",
		Summary:     "Clear all monthly budgets",
		Description: "Removes all configured monthly budget targets and alert history for a group.",
		Tags:        []string{"Spending"},
	}, s.handleDeleteGroupBudgets)
}

func groupSpendingURL(groupID string) string {
	return "/groups/" + url.PathEscape(groupID) + "/spending"
}

func normalizeBudgetCategoryKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func computeBudgetPace(period ResolvedSpendingPeriod, now time.Time) (daysInMonth, elapsedDays, pacePct int, isCurrent bool) {
	nowUTC := now.UTC()
	curYM := nowUTC.Format("2006-01")
	daysInMonth = time.Date(period.Year, time.Month(period.Month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if daysInMonth <= 0 {
		daysInMonth = 30
	}
	if period.Key < curYM {
		return daysInMonth, daysInMonth, 100, false
	}
	if period.Key > curYM {
		return daysInMonth, 0, 0, false
	}
	elapsedDays = nowUTC.Day()
	if elapsedDays < 1 {
		elapsedDays = 1
	}
	if elapsedDays > daysInMonth {
		elapsedDays = daysInMonth
	}
	pacePct = (elapsedDays*100 + daysInMonth/2) / daysInMonth
	if pacePct > 100 {
		pacePct = 100
	}
	return daysInMonth, elapsedDays, pacePct, true
}

func buildBudgetStatusRow(
	scopeKey string,
	category string,
	targetMinor int64,
	spentMinor int64,
	alertsEnabled bool,
	elapsedDays int,
	daysInMonth int,
) BudgetStatusRowDTO {
	if spentMinor < 0 {
		spentMinor = 0
	}
	usedPct := 0
	if targetMinor > 0 {
		usedPct = int((spentMinor*100 + targetMinor/2) / targetMinor)
	}
	status := "ok"
	if targetMinor > 0 && spentMinor*100 >= targetMinor*100 {
		status = "over"
	} else if targetMinor > 0 && spentMinor*100 >= targetMinor*80 {
		status = "warning"
	}
	paceTarget := int64(0)
	if daysInMonth > 0 && elapsedDays > 0 {
		paceTarget = (targetMinor*int64(elapsedDays) + int64(daysInMonth)/2) / int64(daysInMonth)
	}
	return BudgetStatusRowDTO{
		ScopeKey:       scopeKey,
		Category:       category,
		TargetMinor:    targetMinor,
		SpentMinor:     spentMinor,
		RemainingMinor: targetMinor - spentMinor,
		UsedPct:        usedPct,
		PaceDeltaMinor: spentMinor - paceTarget,
		Status:         status,
		AlertsEnabled:  alertsEnabled,
	}
}

func (s *server) computeGroupBudgetsStatusTx(
	ctx context.Context,
	q *sqlc.Queries,
	group sqlc.Group,
	period ResolvedSpendingPeriod,
	now time.Time,
) (GroupBudgetsStatusDTO, error) {
	rows, err := q.ListGroupBudgets(ctx, group.ID)
	if err != nil {
		return GroupBudgetsStatusDTO{}, err
	}
	daysInMonth, elapsedDays, pacePct, isCurrent := computeBudgetPace(period, now)
	availCats := parseGroupCategoriesJSON(group.CategoriesJson)
	curr, err := ledger.ValidateSupportedCurrency(group.Currency)
	if err != nil {
		curr = ledger.DefaultCurrency
	}
	out := GroupBudgetsStatusDTO{
		GroupID:             group.ID,
		Currency:            curr,
		Month:               period.Key,
		DaysInMonth:         daysInMonth,
		ElapsedDays:         elapsedDays,
		IsCurrentMonth:      isCurrent,
		PacePct:             pacePct,
		HasBudgets:          len(rows) > 0,
		Categories:          []BudgetStatusRowDTO{},
		AvailableCategories: availCats,
	}
	if len(rows) == 0 {
		return out, nil
	}

	exps, err := q.ListGroupExpenses(ctx, group.ID)
	if err != nil {
		return GroupBudgetsStatusDTO{}, err
	}
	allItems, err := q.ListGroupExpenseItems(ctx, group.ID)
	if err != nil {
		return GroupBudgetsStatusDTO{}, err
	}
	itemsByExp := groupItemsByExpense(allItems)
	refunds, err := q.ListGroupRefunds(ctx, group.ID)
	if err != nil {
		return GroupBudgetsStatusDTO{}, err
	}

	summary := aggregateSpendingFromRows(group, exps, itemsByExp, refunds, SpendingAggregationOptions{
		Period:             period,
		Scope:              SpendingScopeGroup,
		ExcludePersonal:    true,
		IncludeItems:       false,
		IncludeTrends:      false,
		SkipWrappedMembers: true,
		Now:                now,
	})

	spentByCat := make(map[string]int64, len(summary.ByCategory))
	for _, cat := range summary.ByCategory {
		spentByCat[normalizeBudgetCategoryKey(cat.Category)] += cat.NetSpendMinor
	}

	for _, b := range rows {
		if b.ScopeKey == "" {
			r := buildBudgetStatusRow("", "", b.TargetMinor, summary.NetSpendMinor, b.AlertsEnabled != 0, elapsedDays, daysInMonth)
			out.Overall = &r
			continue
		}
		spent := spentByCat[normalizeBudgetCategoryKey(b.ScopeKey)]
		out.Categories = append(out.Categories, buildBudgetStatusRow(
			b.ScopeKey,
			b.Category,
			b.TargetMinor,
			spent,
			b.AlertsEnabled != 0,
			elapsedDays,
			daysInMonth,
		))
	}

	slices.SortFunc(out.Categories, func(a, b BudgetStatusRowDTO) int {
		if b.UsedPct != a.UsedPct {
			if b.UsedPct > a.UsedPct {
				return 1
			}
			return -1
		}
		return strings.Compare(strings.ToLower(a.Category), strings.ToLower(b.Category))
	})

	return out, nil
}

func (s *server) handleGetGroupBudgets(ctx context.Context, in *getGroupBudgetsInput) (*groupBudgetsOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	period, err := parseSpendingPeriod(string(SpendingPeriodMonth), in.Month, "", "", now)
	if err != nil {
		return nil, err
	}
	var dto GroupBudgetsStatusDTO
	if err := s.runReadTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(txCtx, q, in.GroupID)
		if err != nil {
			return err
		}
		dto, err = s.computeGroupBudgetsStatusTx(txCtx, q, group, period, now)
		return err
	}); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("get group budgets failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to load group budgets")
	}
	return &groupBudgetsOutput{Body: dto}, nil
}

func (s *server) handlePutGroupBudgets(ctx context.Context, in *putGroupBudgetsInput) (*groupBudgetsOutput, error) {
	_, _, err := s.requireGroupMember(ctx, in.GroupID)
	if err != nil {
		return nil, err
	}
	if in.Body.OverallTargetMinor != nil {
		v := *in.Body.OverallTargetMinor
		if v <= 0 || v > maxGroupBudgetTargetMinor {
			return nil, huma.Error422UnprocessableEntity("overall_target_minor must be between 1 and 100000000000")
		}
	}
	if len(in.Body.Categories) > maxGroupBudgetCategories {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d category budgets are allowed", maxGroupBudgetCategories))
	}

	seen := make(map[string]struct{}, len(in.Body.Categories))
	type normalizedBudget struct {
		scopeKey      string
		category      string
		targetMinor   int64
		alertsEnabled int64
	}
	items := make([]normalizedBudget, 0, len(in.Body.Categories)+1)
	if in.Body.OverallTargetMinor != nil {
		alerts := int64(1)
		if in.Body.OverallAlertsEnabled != nil && !*in.Body.OverallAlertsEnabled {
			alerts = 0
		}
		items = append(items, normalizedBudget{
			scopeKey:      "",
			category:      "",
			targetMinor:   *in.Body.OverallTargetMinor,
			alertsEnabled: alerts,
		})
	}
	for _, cat := range in.Body.Categories {
		display := strings.TrimSpace(cat.Category)
		key := normalizeBudgetCategoryKey(display)
		if key == "" {
			return nil, huma.Error422UnprocessableEntity("category name is required")
		}
		if _, dup := seen[key]; dup {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("duplicate budget category %q", display))
		}
		seen[key] = struct{}{}
		if cat.TargetMinor <= 0 || cat.TargetMinor > maxGroupBudgetTargetMinor {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("target_minor for %q must be between 1 and 100000000000", display))
		}
		alerts := int64(1)
		if cat.AlertsEnabled != nil && !*cat.AlertsEnabled {
			alerts = 0
		}
		items = append(items, normalizedBudget{
			scopeKey:      key,
			category:      display,
			targetMinor:   cat.TargetMinor,
			alertsEnabled: alerts,
		})
	}

	now := time.Now().UTC()
	nowStr := now.Format(db.FixedWidthRFC3339Layout)
	period, _ := parseSpendingPeriod(string(SpendingPeriodMonth), "", "", "", now)

	var dto GroupBudgetsStatusDTO
	if err := s.runWriteTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		txCaller, group, err := s.requireGroupMemberTx(txCtx, q, in.GroupID)
		if err != nil {
			return err
		}
		if err := q.DeleteGroupBudgets(txCtx, group.ID); err != nil {
			return err
		}
		for _, it := range items {
			if err := q.UpsertGroupBudget(txCtx, sqlc.UpsertGroupBudgetParams{
				GroupID:         group.ID,
				ScopeKey:        it.scopeKey,
				Category:        it.category,
				TargetMinor:     it.targetMinor,
				AlertsEnabled:   it.alertsEnabled,
				UpdatedByUserID: txCaller.ID,
				UpdatedAt:       nowStr,
			}); err != nil {
				return err
			}
		}
		dto, err = s.computeGroupBudgetsStatusTx(txCtx, q, group, period, now)
		return err
	}); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("update group budgets failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to update group budgets")
	}
	s.notifyGroupChanged(in.GroupID)
	return &groupBudgetsOutput{Body: dto}, nil
}

func (s *server) handleDeleteGroupBudgets(ctx context.Context, in *deleteGroupBudgetsInput) (*okOutput, error) {
	if _, _, err := s.requireGroupMember(ctx, in.GroupID); err != nil {
		return nil, err
	}
	if err := s.runWriteTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		_, group, err := s.requireGroupMemberTx(txCtx, q, in.GroupID)
		if err != nil {
			return err
		}
		if err := q.DeleteGroupBudgets(txCtx, group.ID); err != nil {
			return err
		}
		return q.DeleteGroupBudgetAlertEvents(txCtx, group.ID)
	}); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			return nil, err
		}
		log.Printf("delete group budgets failed: %v", err)
		return nil, huma.Error500InternalServerError("failed to clear group budgets")
	}
	s.notifyGroupChanged(in.GroupID)
	out := &okOutput{}
	out.Body.OK = true
	return out, nil
}

// checkAndNotifyBudgetThresholds sends deduplicated 80% / 100% Web Push alerts for the current
// UTC month only. Backdated past-month edits are ignored so alerts never fire retroactively.
func (s *server) checkAndNotifyBudgetThresholds(ctx context.Context, groupID string, affectedDates ...string) {
	if s.deps.Push == nil || !s.deps.Push.Enabled() || s.deps.DB == nil || s.deps.Queries == nil {
		return
	}
	now := time.Now().UTC()
	curYM := now.Format("2006-01")
	if len(affectedDates) > 0 {
		touchesCurrentMonth := false
		for _, d := range affectedDates {
			if ym, ok := extractYearMonth(d); ok && ym == curYM {
				touchesCurrentMonth = true
				break
			}
		}
		if !touchesCurrentMonth {
			return
		}
	}

	period, err := parseSpendingPeriod(string(SpendingPeriodMonth), curYM, "", "", now)
	if err != nil {
		return
	}

	type pendingAlert struct {
		title string
		body  string
		tag   string
	}
	var toSend []pendingAlert
	nowStr := now.Format(db.FixedWidthRFC3339Layout)

	txErr := s.runWriteTx(ctx, func(txCtx context.Context, q *sqlc.Queries) error {
		group, err := q.GetGroupByID(txCtx, groupID)
		if err != nil {
			return err
		}
		status, err := s.computeGroupBudgetsStatusTx(txCtx, q, group, period, now)
		if err != nil || !status.HasBudgets {
			return err
		}

		checkRow := func(row BudgetStatusRowDTO) error {
			if !row.AlertsEnabled || row.TargetMinor <= 0 {
				return nil
			}
			var threshold int64
			if row.SpentMinor*100 >= row.TargetMinor*100 {
				threshold = 100
			} else if row.SpentMinor*100 >= row.TargetMinor*80 {
				threshold = 80
			} else {
				return nil
			}

			// If jumping straight to 100%, mark 80% recorded too so a future edit never fires a stale 80% ping.
			if threshold == 100 {
				if _, err := q.RecordBudgetAlertEvent(txCtx, sqlc.RecordBudgetAlertEventParams{
					GroupID:      group.ID,
					Month:        curYM,
					ScopeKey:     row.ScopeKey,
					ThresholdPct: 80,
					SentAt:       nowStr,
				}); err != nil {
					return err
				}
			}
			inserted, err := q.RecordBudgetAlertEvent(txCtx, sqlc.RecordBudgetAlertEventParams{
				GroupID:      group.ID,
				Month:        curYM,
				ScopeKey:     row.ScopeKey,
				ThresholdPct: threshold,
				SentAt:       nowStr,
			})
			if err != nil {
				return err
			}
			if inserted == 0 {
				return nil
			}

			label := "Overall monthly"
			if row.Category != "" {
				label = row.Category
			}
			toSend = append(toSend, pendingAlert{
				title: fmt.Sprintf("%s · %s budget at %d%%", group.Name, label, row.UsedPct),
				body: fmt.Sprintf(
					"%s / %s shared spend used this month.",
					ledger.FormatMinorCurrency(row.SpentMinor, status.Currency),
					ledger.FormatMinorCurrency(row.TargetMinor, status.Currency),
				),
				tag: fmt.Sprintf("budget-%s-%s-%s-%d", group.ID, curYM, row.ScopeKey, threshold),
			})
			return nil
		}

		if status.Overall != nil {
			if err := checkRow(*status.Overall); err != nil {
				return err
			}
		}
		for _, c := range status.Categories {
			if err := checkRow(c); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		log.Printf("budget threshold alert check failed for group %s: %v", groupID, txErr)
		return
	}

	urlPath := groupSpendingURL(groupID)
	for _, a := range toSend {
		s.notifyGroupImmediate(ctx, groupID, "", push.Message{
			Title: a.title,
			Body:  a.body,
			URL:   urlPath,
			Tag:   a.tag,
		})
	}
}
