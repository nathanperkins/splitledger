package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

func runAdd(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dbPath := fs.String("db", "", "Path to SplitLedger SQLite database (opened read-only)")
	groupRef := fs.String("group", "", "Group ID or exact group name (optional if plan already exists with group_id)")
	planPath := fs.String("plan", "", "Path to JSON plan file (created if it does not exist)")
	revID := fs.String("reverse", "", "Reverse expense ID to convert into a refund")
	parentID := fs.String("parent", "", "Parent expense ID to attach the refund to")
	minimal := fs.Bool("minimal", false, "Use minimal net-transfer form (amount = debtor net, credited = positive nets)")
	note := fs.String("note", "", "Optional override for refund note (otherwise auto-built from splitwise_id, FX, and comments)")
	approve := fs.Bool("approve", false, "Set approve=true on the newly added entry")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if strings.TrimSpace(*dbPath) == "" {
		return fmt.Errorf("add: --db is required")
	}
	if strings.TrimSpace(*planPath) == "" {
		return fmt.Errorf("add: --plan is required")
	}
	if strings.TrimSpace(*revID) == "" {
		return fmt.Errorf("add: --reverse is required")
	}
	if strings.TrimSpace(*parentID) == "" {
		return fmt.Errorf("add: --parent is required")
	}
	if strings.TrimSpace(*revID) == strings.TrimSpace(*parentID) {
		return fmt.Errorf("add: --reverse and --parent cannot be the same expense ID (%s)", *revID)
	}

	planExists := true
	plan, err := loadPlan(*planPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			planExists = false
		} else {
			return err
		}
	}

	ctx := context.Background()
	sqlDB, err := openReadOnlyDB(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	var g dbGroup
	if strings.TrimSpace(*groupRef) != "" {
		g, err = resolveGroup(ctx, sqlDB, *groupRef)
		if err != nil {
			return err
		}
		if planExists && strings.TrimSpace(plan.GroupID) != "" && plan.GroupID != g.ID {
			return fmt.Errorf("add: --group %q resolves to %s, which does not match plan group_id %s", *groupRef, g.ID, plan.GroupID)
		}
	} else if planExists && strings.TrimSpace(plan.GroupID) != "" {
		g, err = resolveGroup(ctx, sqlDB, plan.GroupID)
		if err != nil {
			return err
		}
	} else if planExists && strings.TrimSpace(plan.GroupName) != "" {
		g, err = resolveGroup(ctx, sqlDB, plan.GroupName)
		if err != nil {
			return err
		}
	} else {
		return fmt.Errorf("add: --group is required when creating a new plan or when the existing plan has no group_id")
	}

	if !planExists {
		plan = MigrationPlan{
			SchemaVersion: planSchemaVersion,
			GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
			GroupID:       g.ID,
			GroupName:     g.Name,
			Currency:      g.Currency,
			Entries:       []PlanEntry{},
		}
	} else if plan.GroupID == "" {
		plan.GroupID = g.ID
		plan.GroupName = g.Name
		plan.Currency = g.Currency
	}

	trimmedRevID := strings.TrimSpace(*revID)
	trimmedParentID := strings.TrimSpace(*parentID)
	for _, existing := range plan.Entries {
		if existing.ReverseExpenseID == trimmedRevID {
			return fmt.Errorf("add: reverse_expense_id %q already exists in plan %s", trimmedRevID, *planPath)
		}
	}

	st, err := loadGroupState(ctx, sqlDB, g)
	if err != nil {
		return err
	}

	rev, ok := st.ExpensesByID[trimmedRevID]
	if !ok {
		return fmt.Errorf("add: reverse expense %q not found in group %q (%s)", trimmedRevID, g.Name, g.ID)
	}
	parent, ok := st.ExpensesByID[trimmedParentID]
	if !ok {
		return fmt.Errorf("add: parent expense %q not found in group %q (%s)", trimmedParentID, g.Name, g.ID)
	}

	entry := deriveConversionProposal(st, rev, &parent, *minimal, *note)
	entry.Confidence = "manual"
	entry.Signals = []string{"manual_add"}
	if !entry.Eligible {
		return fmt.Errorf("add: pair reverse=%s parent=%s is not eligible: %s",
			trimmedRevID, trimmedParentID, strings.Join(entry.Warnings, "; "))
	}
	entry.Approve = *approve

	plan.Entries = append(plan.Entries, entry)
	if err := savePlanJSON(*planPath, plan); err != nil {
		return err
	}

	out, _ := json.MarshalIndent(entry, "", "  ")
	fmt.Printf("Added entry to %s (group %q / %s):\n%s\n", *planPath, g.Name, g.ID, string(out))
	return nil
}
