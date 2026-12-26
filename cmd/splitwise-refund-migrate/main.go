package main

import (
	"fmt"
	"os"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return fmt.Errorf("missing subcommand (expected scan, add, or apply)")
	}

	switch args[0] {
	case "scan":
		return runScan(args[1:])
	case "add":
		return runAdd(args[1:])
	case "apply":
		return runApply(args[1:])
	case "-h", "--help", "help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown subcommand %q (expected scan, add, or apply)", args[0])
	}
}

func printUsage() {
	fmt.Fprint(os.Stderr, `Usage: splitwise-refund-migrate <subcommand> [flags]

One-off CLI to scan, manually add, and apply conversions of reverse expenses
(such as imported Splitwise refunds/returns) into linked SplitLedger refunds.

Subcommands:
  scan   Read-only scan for candidate reverse expenses; writes JSON plan (+ optional CSV)
  add    Read-only lookup to append a manual reverse/parent pair to a JSON plan
  apply  Validate and apply approved entries from a JSON plan (supports --dry-run)

Run "splitwise-refund-migrate <subcommand> --help" for subcommand flags.
`)
}
