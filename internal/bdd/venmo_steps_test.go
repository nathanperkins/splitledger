package bdd_test

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/ledger"
)

func registerVenmoSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// --- 06: Venmo ---
	ctx.Step(`^"([^"]*)" opens "Settle Up \(Venmo\)"$`, sc.whenUserOpensVenmoSettleUp)
	ctx.Step(`^the prefilled amount is "([^"]*)" and recipient is "([^"]*)"$`, sc.thenVenmoPrefilledAmountAndRecipient)
	ctx.Step(`^the mobile deep link is "([^"]*)"$`, sc.thenVenmoMobileDeepLink)
	ctx.Step(`^the desktop fallback link starts with "([^"]*)"$`, sc.thenVenmoDesktopStartsWith)
	ctx.Step(`^"([^"]*)" taps "Mark as Settled"$`, sc.whenUserMarksVenmoSettled)
	ctx.Step(`^a Settlement Line checkpoint is stamped via "([^"]*)" and balances hit "([^"]*)"$`, sc.thenSettlementStampedAndZero)
}

// --- 06: Venmo ---

func (sc *scenarioContext) whenUserOpensVenmoSettleUp(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, actor.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.SimplifiedTransfers) == 0 {
		return fmt.Errorf("expected transfer suggestion for %s", actorName)
	}
	tr := l.SimplifiedTransfers[0]
	var res venmoResponse
	code, body, err := sc.doJSON(http.MethodGet, fmt.Sprintf("/api/groups/%s/venmo-link?to_user_id=%s", sc.activeGroup, tr.ToUserID), nil, actor.ID, &res)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET venmo-link failed (%d): %s", code, string(body))
	}
	sc.lastVenmo = &res
	return nil
}

func (sc *scenarioContext) thenVenmoPrefilledAmountAndRecipient(amtStr, recipDisplay string) error {
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	if sc.lastVenmo.AmountMinor != want {
		return fmt.Errorf("venmo amount = %d, want %d", sc.lastVenmo.AmountMinor, want)
	}
	wantFormatted := fmt.Sprintf("%d.%02d", want/100, want%100)
	if sc.lastVenmo.AmountFormatted != wantFormatted {
		return fmt.Errorf("venmo amount_formatted = %q, want %q", sc.lastVenmo.AmountFormatted, wantFormatted)
	}
	if sc.lastVenmo.Note != "SplitLedger settle up" {
		return fmt.Errorf("venmo note = %q, want %q", sc.lastVenmo.Note, "SplitLedger settle up")
	}
	gotDisplay := fmt.Sprintf("%s (@%s)", sc.lastVenmo.RecipientName, sc.lastVenmo.Handle)
	if gotDisplay != recipDisplay {
		return fmt.Errorf("venmo recipient = %q, want %q", gotDisplay, recipDisplay)
	}
	return nil
}

func (sc *scenarioContext) thenVenmoMobileDeepLink(want string) error {
	if sc.lastVenmo.MobileDeepLink != want {
		return fmt.Errorf("mobile_deep_link = %q, want %q", sc.lastVenmo.MobileDeepLink, want)
	}
	return nil
}

func (sc *scenarioContext) thenVenmoDesktopStartsWith(prefix string) error {
	if !strings.HasPrefix(sc.lastVenmo.DesktopURL, prefix) {
		return fmt.Errorf("desktop_url = %q, want prefix %q", sc.lastVenmo.DesktopURL, prefix)
	}
	if !strings.Contains(sc.lastVenmo.DesktopURL, "&note=SplitLedger%20settle%20up") {
		return fmt.Errorf("desktop_url = %q missing encoded note parameter", sc.lastVenmo.DesktopURL)
	}
	return nil
}

func (sc *scenarioContext) whenUserMarksVenmoSettled(actorName string) error {
	actor, err := sc.userByName(actorName)
	if err != nil {
		return err
	}
	l, err := sc.getLedger(sc.activeGroup, actor.ID, false, "", "")
	if err != nil {
		return err
	}
	if len(l.SimplifiedTransfers) == 0 {
		return fmt.Errorf("expected transfer suggestion for %s", actorName)
	}
	tr := l.SimplifiedTransfers[0]
	return sc.recordSettlementAPI(actor.ID, tr.ToUserID, tr.AmountMinor, "venmo", "2026-12-23", "")
}

func (sc *scenarioContext) thenSettlementStampedAndZero(method, amtStr string) error {
	if sc.lastSettlementMethod != method {
		return fmt.Errorf("settlement method = %q, want %q", sc.lastSettlementMethod, method)
	}
	want, err := parseDollarMinor(amtStr)
	if err != nil {
		return err
	}
	for _, name := range []string{"Sam", "Alex"} {
		u, err := sc.userByName(name)
		if err != nil {
			return err
		}
		l, err := sc.getLedger(sc.activeGroup, u.ID, false, "", "")
		if err != nil {
			return err
		}
		if l.LatestCheckpoint == nil {
			return fmt.Errorf("expected stamped checkpoint for %s", name)
		}
		if l.YourBalanceMinor != want {
			return fmt.Errorf("%s balance = %s, want %s", name, ledger.FormatMinor(l.YourBalanceMinor), ledger.FormatMinor(want))
		}
	}
	return nil
}
