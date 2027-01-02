package bdd_test

import (
	"fmt"
	"net/http"
)

func (sc *scenarioContext) thenBothSpendingItemsReturned(d1, d2, wantNet string) error {
	wantMinor, _ := parseDollarMinor(wantNet)
	if sc.lastStatus != http.StatusOK || sc.lastSpending.NetSpendMinor != wantMinor {
		return fmt.Errorf("status=%d net=%d want=200/%d: %s", sc.lastStatus, sc.lastSpending.NetSpendMinor, wantMinor, string(sc.lastBody))
	}
	seen := map[string]bool{}
	for _, it := range sc.lastSpending.Items {
		seen[it.Description], seen[it.Payee] = true, true
	}
	if len(sc.lastSpending.Items) != 2 || !seen[d1] || !seen[d2] {
		return fmt.Errorf("expected both %q and %q, got %+v", d1, d2, sc.lastSpending.Items)
	}
	return nil
}
