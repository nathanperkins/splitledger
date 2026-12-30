package bdd_test

import (
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/nathanperkins/splitledger/internal/api"
)

func registerSteps(ctx *godog.ScenarioContext, sc *scenarioContext) {
	// --- Shared setup / auth / groups ---
	ctx.Step(`^a group "([^"]*)" with members:$`, sc.givenGroupWithMembersTable)
	ctx.Step(`^a group "([^"]*)" with members "([^"]*)", "([^"]*)", and "([^"]*)"$`, sc.givenGroupWithThreeMembers)
	ctx.Step(`^a 2-person group "([^"]*)" with members "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)
	ctx.Step(`^a 3-person group "([^"]*)" with "([^"]*)", "([^"]*)", and "([^"]*)" and Simplify Debts enabled$`, sc.givenThreePersonGroupSimplify)
	ctx.Step(`^a group "([^"]*)" containing only "([^"]*)" and "([^"]*)"$`, sc.givenTwoPersonGroup)
	ctx.Step(`^an authenticated user "([^"]*)" who is NOT a member of "([^"]*)"$`, sc.givenNonMemberUser)
	ctx.Step(`^I am signed in as "([^"]*)"$`, sc.givenSignedInAs)

	registerExpenseSplitsSteps(ctx, sc)
	registerExpenseSocialSteps(ctx, sc)
	registerExpenseDuplicateSteps(ctx, sc)
	registerSettlementSteps(ctx, sc)
	registerAdjustmentSteps(ctx, sc)
	registerVenmoSteps(ctx, sc)
	registerAuthSecuritySteps(ctx, sc)
}

func tableToMaps(t *godog.Table) []map[string]string {
	if t == nil || len(t.Rows) < 2 {
		return nil
	}
	headers := make([]string, len(t.Rows[0].Cells))
	for i, c := range t.Rows[0].Cells {
		headers[i] = strings.TrimSpace(c.Value)
	}
	out := make([]map[string]string, 0, len(t.Rows)-1)
	for _, r := range t.Rows[1:] {
		m := make(map[string]string, len(headers))
		for i, h := range headers {
			if i < len(r.Cells) {
				m[h] = strings.TrimSpace(r.Cells[i].Value)
			}
		}
		out = append(out, m)
	}
	return out
}

func assertOpenCycleNetInvariant(l *api.LedgerResponse, userID, userName string) error {
	var computed int64
	for _, e := range l.OpenExpenses {
		computed += e.UserNetMinor
	}
	for _, r := range l.OpenRefunds {
		computed += r.UserNetMinor
	}
	for _, a := range l.OpenAdjustments {
		computed += a.DeltaMinor
	}
	for _, st := range l.OpenSettlements {
		switch userID {
		case st.FromUserID:
			computed += st.AmountMinor
		case st.ToUserID:
			computed -= st.AmountMinor
		}
	}
	if computed != l.OpenCycleNetMinor {
		return fmt.Errorf("%s independently summed OpenCycleNet (%d) != API OpenCycleNet (%d)", userName, computed, l.OpenCycleNetMinor)
	}
	if l.OpenCycleNetMinor != l.YourBalanceMinor {
		return fmt.Errorf("%s OpenCycleNet (%d) != YourBalance (%d)", userName, l.OpenCycleNetMinor, l.YourBalanceMinor)
	}
	return nil
}

func (sc *scenarioContext) givenGroupWithMembersTable(groupName string, tbl *godog.Table) error {
	rows := tableToMaps(tbl)
	var memberIDs []string
	for _, row := range rows {
		u, err := sc.ensureUser(row["id"], row["name"], row["email"], row["venmo_handle"])
		if err != nil {
			return err
		}
		memberIDs = append(memberIDs, u.ID)
	}
	_, err := sc.createGroupAPI(groupName, memberIDs, true)
	return err
}

func (sc *scenarioContext) givenGroupWithThreeMembers(groupName, n1, n2, n3 string) error {
	var ids []string
	for _, name := range []string{n1, n2, n3} {
		u, err := sc.ensureUser("", name, "", "")
		if err != nil {
			return err
		}
		ids = append(ids, u.ID)
	}
	_, err := sc.createGroupAPI(groupName, ids, true)
	return err
}

func (sc *scenarioContext) givenTwoPersonGroup(groupName, n1, n2 string) error {
	u1, err := sc.ensureUser("", n1, "", "")
	if err != nil {
		return err
	}
	u2, err := sc.ensureUser("", n2, "", "")
	if err != nil {
		return err
	}
	_, err = sc.createGroupAPI(groupName, []string{u1.ID, u2.ID}, true)
	return err
}

func (sc *scenarioContext) givenThreePersonGroupSimplify(groupName, n1, n2, n3 string) error {
	return sc.givenGroupWithThreeMembers(groupName, n1, n2, n3)
}

func (sc *scenarioContext) givenNonMemberUser(name, _ string) error {
	_, err := sc.ensureUser("", name, "", "")
	return err
}

func (sc *scenarioContext) givenSignedInAs(name string) error {
	u, err := sc.ensureUser("", name, "", "")
	if err != nil {
		return err
	}
	sc.activeUserID = u.ID
	return nil
}
