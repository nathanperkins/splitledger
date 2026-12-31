package bdd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
	"github.com/nathanperkins/splitledger/internal/push"
)

type recordedPush struct {
	sub push.Subscription
	msg push.Message
}

type bddPushSender struct {
	mu     sync.Mutex
	sent   []recordedPush
	errFor map[string]error
}

func (b *bddPushSender) Send(_ context.Context, sub push.Subscription, msg push.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = append(b.sent, recordedPush{sub: sub, msg: msg})
	if err, ok := b.errFor[sub.Endpoint]; ok {
		return err
	}
	return nil
}

func (b *bddPushSender) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = nil
}

func (b *bddPushSender) forUser(userID string) []recordedPush {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []recordedPush
	for _, item := range b.sent {
		if item.sub.UserID == userID {
			out = append(out, item)
		}
	}
	return out
}

func registerPushSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	ctx.Step(`^"([^"]*)" has enabled Web Push notifications on an installed PWA device$`, sc.givenUserEnabledWebPush)
	ctx.Step(`^"([^"]*)" adds an expense "([^"]*)" for "([^"]*)" split equally$`, sc.whenUserAddsEqualExpenseForPush)
	ctx.Step(`^a Web Push payload is queued for "([^"]*)" describing "([^"]*)"$`, sc.thenPushQueuedForUserDescribing)
	ctx.Step(`^NO Web Push notification is sent to "([^"]*)"$`, sc.thenNoPushSentToUser)
	ctx.Step(`^"([^"]*)" edits a settled expense creating an adjustment above the line$`, sc.whenUserEditsSettledExpenseCreatingAdjustment)
	ctx.Step(`^"([^"]*)" receives a push mentioning the post-settlement adjustment$`, sc.thenUserReceivesPostSettlementAdjustmentPush)
	ctx.Step(`^"([^"]*)" adds two expenses "([^"]*)" and "([^"]*)" in rapid succession$`, sc.whenUserAddsTwoExpensesRapidly)
	ctx.Step(`^pending debounced pushes are flushed$`, sc.whenFlushPendingDebouncedPushes)
	ctx.Step(`^"([^"]*)" receives exactly (\d+) coalesced Web Push linking to the Activity log$`, sc.thenUserReceivesCoalescedActivityPush)
	ctx.Step(`^"([^"]*)" records a settlement payment of "([^"]*)" to "([^"]*)"$`, sc.whenActorRecordsSettlementPaymentPush)
	ctx.Step(`^"([^"]*)" immediately receives a settlement Web Push without needing a debounce flush$`, sc.thenUserReceivesImmediateSettlementPush)
	ctx.Step(`^"([^"]*)" confirms the due "([^"]*)" bill for "([^"]*)"$`, sc.whenActorConfirmsDueBillPush)
	ctx.Step(`^"([^"]*)" receives a Web Push notification for the confirmed "([^"]*)"$`, sc.thenUserReceivesConfirmedRecurringPush)
	ctx.Step(`^"([^"]*)" marks all notifications as read$`, sc.whenUserMarksAllNotificationsRead)
	ctx.Step(`^"([^"]*)" has (\d+) unread notifications? in the active group$`, sc.thenUserHasUnreadNotificationsInActiveGroup)
	ctx.Step(`^"([^"]*)"'s latest Web Push payload includes badge_count (\d+)$`, sc.thenUserLatestPushIncludesBadgeCount)
}

func (sc *scenarioContext) givenUserEnabledWebPush(userName string) error {
	if sc.pushSender == nil {
		return fmt.Errorf("push sender not initialized for Web Push scenario")
	}
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("https://push.example.com/sub/%s", strings.ToLower(strings.ReplaceAll(userName, " ", "-")))
	code, body, err := sc.doJSON(http.MethodPost, "/api/push/subscribe", map[string]any{
		"endpoint": endpoint,
		"keys": map[string]string{
			"p256dh": "BLhN5v1a2b3c4d5e6f7g8h9i0j1k2l3m4n5o6p7q8r9s0t1u2v3w4x5y6z7A8B9C0D1E",
			"auth":   "tBHItJI5svbpez7KI4CCXg",
		},
	}, u.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("subscribe push for %q failed (%d): %s", userName, code, string(body))
	}
	return nil
}

func (sc *scenarioContext) whenUserAddsEqualExpenseForPush(actorName, desc, amtStr string) error {
	if sc.pushSender == nil {
		return fmt.Errorf("push sender not initialized")
	}
	sc.pushSender.reset()
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	participants := make([]string, 0, len(sc.usersByID))
	for id := range sc.usersByID {
		participants = append(participants, id)
	}
	var created struct {
		ID string `json:"id"`
	}
	code, body, err := sc.doJSON(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
		"description":     desc,
		"expense_date":    "2026-12-20",
		"amount_minor":    amt,
		"paid_by_user_id": actor.ID,
		"split_mode":      "equal",
		"participants":    participants,
	}, actor.ID, &created)
	if err != nil {
		return err
	}
	if code != http.StatusCreated {
		return fmt.Errorf("create expense %q failed (%d): %s", desc, code, string(body))
	}
	sc.expensesByDesc[desc] = created.ID
	_ = api.FlushPendingPushNotifications(context.Background(), sc.sqlDB, sc.pushSvc, true)
	return nil
}

func (sc *scenarioContext) thenPushQueuedForUserDescribing(userName, expectedSubstr string) error {
	if sc.pushSender == nil {
		return fmt.Errorf("push sender not initialized")
	}
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) == 0 {
		return fmt.Errorf("expected push delivery for %s (%s), got none", userName, u.ID)
	}
	for _, d := range deliveries {
		if strings.Contains(d.msg.Body, expectedSubstr) {
			if d.msg.Title != "Household" {
				return fmt.Errorf("expected push title %q, got %q", "Household", d.msg.Title)
			}
			if !strings.HasPrefix(d.msg.URL, "/") || strings.HasPrefix(d.msg.URL, "//") {
				return fmt.Errorf("expected relative push URL starting with '/', got %q", d.msg.URL)
			}
			return nil
		}
	}
	return fmt.Errorf("no push for %s contained %q (got %+v)", userName, expectedSubstr, deliveries)
}

func (sc *scenarioContext) thenNoPushSentToUser(userName string) error {
	if sc.pushSender == nil {
		return fmt.Errorf("push sender not initialized")
	}
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) > 0 {
		return fmt.Errorf("expected NO push notification for %s, got %+v", userName, deliveries)
	}
	return nil
}

func (sc *scenarioContext) whenUserEditsSettledExpenseCreatingAdjustment(actorName string) error {
	if sc.pushSender == nil {
		return fmt.Errorf("push sender not initialized")
	}
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	var otherID string
	for _, u := range sc.usersByID {
		if u.ID != actor.ID {
			otherID = u.ID
			break
		}
	}
	if otherID == "" {
		return fmt.Errorf("need a second group member to settle with")
	}

	// Settle current balance so existing expenses become snapshotted beneath a settlement line.
	ledgerResp, err := sc.getLedger(sc.activeGroup, otherID, false, "", "")
	if err != nil {
		return err
	}
	if ledgerResp.YourBalanceMinor == 0 {
		return fmt.Errorf("expected non-zero balance before settlement checkpoint, got 0")
	}
	if ledgerResp.YourBalanceMinor < 0 {
		if err := sc.recordSettlementAPI(otherID, actor.ID, -ledgerResp.YourBalanceMinor, "venmo", "2026-12-21", "S1"); err != nil {
			return err
		}
	} else {
		if err := sc.recordSettlementAPI(actor.ID, otherID, ledgerResp.YourBalanceMinor, "venmo", "2026-12-21", "S1"); err != nil {
			return err
		}
	}

	expID := sc.expensesByDesc["Dinner"]
	if expID == "" {
		for _, id := range sc.expensesByDesc {
			expID = id
			break
		}
	}
	if expID == "" {
		return fmt.Errorf("no expense available to edit after settlement")
	}

	sc.pushSender.reset()

	code, body, err := sc.doJSON(http.MethodPatch, fmt.Sprintf("/api/groups/%s/expenses/%s", sc.activeGroup, expID), map[string]any{
		"amount_minor": 8000,
	}, actor.ID, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("edit settled expense failed (%d): %s", code, string(body))
	}
	_ = api.FlushPendingPushNotifications(context.Background(), sc.sqlDB, sc.pushSvc, true)
	return nil
}

func (sc *scenarioContext) thenUserReceivesPostSettlementAdjustmentPush(userName string) error {
	if sc.pushSender == nil {
		return fmt.Errorf("push sender not initialized")
	}
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) == 0 {
		return fmt.Errorf("expected post-settlement adjustment push for %s, got none", userName)
	}
	for _, d := range deliveries {
		if strings.Contains(strings.ToLower(d.msg.Body), "post-settlement adjustment") {
			if d.msg.Title != "Household" {
				return fmt.Errorf("expected push title %q, got %q", "Household", d.msg.Title)
			}
			if !strings.HasPrefix(d.msg.URL, "/") || strings.HasPrefix(d.msg.URL, "//") {
				return fmt.Errorf("expected relative push URL starting with '/', got %q", d.msg.URL)
			}
			return nil
		}
	}
	return fmt.Errorf("no push for %s mentioned post-settlement adjustment (got %+v)", userName, deliveries)
}

func (sc *scenarioContext) whenUserAddsTwoExpensesRapidly(actorName, d1, d2 string) error {
	sc.pushSender.reset()
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	participants := make([]string, 0, len(sc.usersByID))
	for id := range sc.usersByID {
		participants = append(participants, id)
	}
	for _, item := range []struct {
		desc string
		amt  int64
	}{{d1, 500}, {d2, 400}} {
		code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/expenses", sc.activeGroup), map[string]any{
			"description":     item.desc,
			"expense_date":    "2026-12-20",
			"amount_minor":    item.amt,
			"paid_by_user_id": actor.ID,
			"split_mode":      "equal",
			"participants":    participants,
		}, actor.ID)
		if err != nil || code != http.StatusCreated {
			return fmt.Errorf("create push expense %q failed (%d): %s %v", item.desc, code, string(body), err)
		}
	}
	return nil
}

func (sc *scenarioContext) whenFlushPendingDebouncedPushes() error {
	sc.lastPushFlushCount = api.FlushPendingPushNotifications(context.Background(), sc.sqlDB, sc.pushSvc, true)
	return nil
}

func (sc *scenarioContext) thenUserReceivesCoalescedActivityPush(userName string, wantCount int) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) != wantCount {
		return fmt.Errorf("expected %d coalesced pushes for %s, got %d (%+v)", wantCount, userName, len(deliveries), deliveries)
	}
	if wantCount > 0 && !strings.Contains(deliveries[0].msg.URL, "/activity") {
		return fmt.Errorf("expected coalesced push URL to link to activity log, got %q", deliveries[0].msg.URL)
	}
	return nil
}

func (sc *scenarioContext) whenActorRecordsSettlementPaymentPush(fromName, amtStr, toName string) error {
	sc.pushSender.reset()
	from, err := sc.userByName(fromName)
	if err != nil {
		return err
	}
	to, err := sc.userByName(toName)
	if err != nil {
		return err
	}
	amt, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/settlements", sc.activeGroup), map[string]any{
		"from_user_id": from.ID,
		"to_user_id":   to.ID,
		"amount_minor": amt,
		"method":       "venmo",
		"settled_date": "2026-12-20",
	}, from.ID)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("record settlement push failed (%d): %s %v", code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) thenUserReceivesImmediateSettlementPush(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) != 1 {
		return fmt.Errorf("expected 1 immediate settlement push for %s, got %d (%+v)", userName, len(deliveries), deliveries)
	}
	return nil
}

func (sc *scenarioContext) whenActorConfirmsDueBillPush(actorName, ruleDesc, dueDate string) error {
	_ = api.FlushPendingPushNotifications(context.Background(), sc.sqlDB, sc.pushSvc, true)
	sc.pushSender.reset()
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	ruleID := sc.recurringByDesc[ruleDesc]
	code, body, _, err := sc.do(http.MethodPost, fmt.Sprintf("/api/groups/%s/recurring/%s/confirm", sc.activeGroup, ruleID), map[string]any{
		"expected_run_date": dueDate,
	}, actor.ID)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("confirm recurring bill failed (%d): %s %v", code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) thenUserReceivesConfirmedRecurringPush(userName, ruleDesc string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) == 0 {
		return fmt.Errorf("expected push for confirmed recurring bill %q to %s, got none", ruleDesc, userName)
	}
	for _, d := range deliveries {
		if strings.Contains(d.msg.Body, ruleDesc) {
			return nil
		}
	}
	return fmt.Errorf("no push for %s mentioned %q: %+v", userName, ruleDesc, deliveries)
}

func (sc *scenarioContext) whenUserMarksAllNotificationsRead(userName string) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodPost, "/api/notifications/read", map[string]any{}, u.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("mark notifications read for %q failed (%d): %s %v", userName, code, string(body), err)
	}
	return nil
}

func (sc *scenarioContext) thenUserHasUnreadNotificationsInActiveGroup(userName string, want int) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	code, body, _, err := sc.do(http.MethodGet, "/api/notifications/unread", nil, u.ID)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("get unread notifications for %q failed (%d): %s %v", userName, code, string(body), err)
	}
	var resp struct {
		ByGroup map[string]int64 `json:"by_group"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("decode unread notifications for %q: %w", userName, err)
	}
	got := int(resp.ByGroup[sc.activeGroup])
	if got != want {
		return fmt.Errorf("expected %d unread notifications for %s in group %s, got %d (by_group=%+v)", want, userName, sc.activeGroup, got, resp.ByGroup)
	}
	return nil
}

func (sc *scenarioContext) thenUserLatestPushIncludesBadgeCount(userName string, want int) error {
	u, err := sc.userByName(userName)
	if err != nil {
		return err
	}
	deliveries := sc.pushSender.forUser(u.ID)
	if len(deliveries) == 0 {
		return fmt.Errorf("expected at least 1 push delivery for %s, got none", userName)
	}
	latest := deliveries[len(deliveries)-1].msg
	if latest.BadgeCount == nil {
		return fmt.Errorf("expected latest push for %s to include badge_count %d, got nil (%+v)", userName, want, latest)
	}
	if *latest.BadgeCount != want {
		return fmt.Errorf("expected latest push for %s badge_count %d, got %d (%+v)", userName, want, *latest.BadgeCount, latest)
	}
	return nil
}
