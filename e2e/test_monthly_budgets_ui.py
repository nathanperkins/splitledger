#!/usr/bin/env python3
"""Playwright E2E tests for #353: Optional monthly category budgets with pace indicators."""

from __future__ import annotations

from collections.abc import Sequence
import pathlib

from playwright.sync_api import expect, sync_playwright

from harness import (
    ROOT,
    attach_error_listeners,
    maybe_shot,
    parse_screenshots_arg,
    run_server,
    wait_for_animations,
)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible(timeout=10_000)

        # Create a shared Groceries expense ($85), a split_mode: 'personal' Groceries expense ($200),
        # and a reimbursed sole-ower Groceries expense ($150, paid by Sam, owed 100% by Alex)
        # via the authenticated browser context so budgets prove personal-only exclusion.
        cur_date = page.evaluate(
            """() => {
                const now = new Date();
                const y = now.getUTCFullYear();
                const m = String(now.getUTCMonth() + 1).padStart(2, '0');
                return `${y}-${m}-05`;
            }"""
        )
        setup = page.evaluate(
            """async (curDate) => {
                const devUsersRes = await fetch('/api/auth/dev-users');
                if (!devUsersRes.ok) {
                    throw new Error(`GET dev-users failed: ${devUsersRes.status} ${await devUsersRes.text()}`);
                }
                const devUsersData = await devUsersRes.json();
                const devUsers = devUsersData.users ?? [];
                const alex = devUsers.find((u) => u.name?.startsWith('Alex'));
                const sam = devUsers.find((u) => u.name?.startsWith('Sam'));
                if (!alex || !sam) {
                    throw new Error(`Missing Alex or Sam in dev-users: ${JSON.stringify(devUsers)}`);
                }
                const alexId = alex.id;
                const samId = sam.id;
                const cgRes = await fetch('/api/groups', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({
                        name: 'Budget Demo',
                        icon: '📊',
                        currency: 'USD',
                        member_ids: [samId],
                    }),
                });
                if (!cgRes.ok) {
                    throw new Error(`POST group failed: ${cgRes.status} ${await cgRes.text()}`);
                }
                const grp = await cgRes.json();
                const gId = grp.id;
                const post = async (payload) => {
                    const r = await fetch(`/api/groups/${gId}/expenses`, {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify(payload),
                    });
                    if (!r.ok) {
                        throw new Error(`POST expense failed: ${r.status} ${await r.text()}`);
                    }
                };
                await post({
                    payee: 'Organic Market',
                    description: 'Weekly groceries',
                    category: 'Groceries',
                    amount_minor: 8500,
                    paid_by_user_id: alexId,
                    expense_date: curDate,
                    split_mode: 'equal',
                    participants: [alexId, samId],
                });
                await post({
                    payee: 'Solo Splurge',
                    description: 'Personal only item',
                    category: 'Groceries',
                    amount_minor: 20000,
                    paid_by_user_id: alexId,
                    expense_date: curDate,
                    split_mode: 'personal',
                });
                await post({
                    payee: 'Track Day Snacks',
                    description: 'Reimbursed solo item',
                    category: 'Groceries',
                    amount_minor: 15000,
                    paid_by_user_id: samId,
                    expense_date: curDate,
                    split_mode: 'exact',
                    exact_minor: { [alexId]: 15000, [samId]: 0 },
                });
                return gId;
            }""",
            cur_date,
        )
        assert setup, "Expected active group id"

        # Navigate directly to Spending tab (defaults to Rolling 30 days).
        page.goto(f"{base_url}/groups/{setup}/spending", wait_until="networkidle")
        expect(page.get_by_role("button", name="Budgets")).to_be_visible(timeout=10_000)

        # Opening Budgets from the default Rolling 30-day view loads and enables inputs.
        page.get_by_role("button", name="Budgets").click()
        rolling_dlg = page.locator("dialog[open]")
        expect(rolling_dlg.get_by_text("Monthly Budgets")).to_be_visible()
        expect(rolling_dlg.get_by_label("Overall monthly budget (USD)")).to_be_enabled(timeout=10_000)
        rolling_dlg.get_by_role("button", name="Cancel").click()
        expect(rolling_dlg).to_have_count(0)

        # Switch to Monthly to verify the Monthly Budgets card appears after saving.
        page.get_by_role("button", name="Monthly", exact=True).click()
        expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()

        # Zero UI clutter when no budgets are configured yet.
        expect(page.get_by_role("region", name="Monthly budgets")).to_have_count(0)

        # Open Budgets dialog and configure overall ($200) + Groceries ($100).
        page.get_by_role("button", name="Budgets").click()
        dlg = page.locator("dialog[open]")
        expect(dlg.get_by_text("Monthly Budgets")).to_be_visible()
        dlg.get_by_label("Overall monthly budget (USD)").fill("200.00")
        dlg.get_by_role("button", name="+ Add category").click()
        dlg.get_by_label("Category 1").select_option("Groceries")
        dlg.get_by_label("Monthly target for Groceries").fill("100.00")
        maybe_shot(page, shot_dir, "pr353-budgets-dialog.png")

        dlg.get_by_role("button", name="Save Budgets").click()
        expect(dlg).to_have_count(0)

        # Verify section appears with exact shared net spend ($85, excluding $200 personal!).
        section = page.get_by_role("region", name="Monthly budgets")
        expect(section).to_be_visible(timeout=10_000)
        expect(section.get_by_text("Overall monthly budget")).to_be_visible()
        expect(section.get_by_text("On track")).to_be_visible()
        expect(section.get_by_text("Near limit")).to_be_visible()
        expect(section.get_by_text("85%")).to_be_visible()
        expect(section.get_by_text("$115.00 left")).to_be_visible()
        expect(section.get_by_text("$15.00 left")).to_be_visible()

        progress_bars = section.locator("progress.budget-progress")
        expect(progress_bars).to_have_count(2)
        assert progress_bars.nth(0).get_attribute("value") == "8500"
        assert progress_bars.nth(0).get_attribute("max") == "20000"
        assert progress_bars.nth(1).get_attribute("value") == "8500"
        assert progress_bars.nth(1).get_attribute("max") == "10000"
        # Screenshot desktop view with pace marker and progress bars.
        section.scroll_into_view_if_needed()
        maybe_shot(page, shot_dir, "pr353-spending-budgets.png")

        # Verify mobile viewport (390x844) has no horizontal overflow.
        page.set_viewport_size({"width": 390, "height": 844})
        page.wait_for_function("() => window.innerWidth === 390")
        wait_for_animations(page, "body")
        overflow = page.evaluate(
            "() => document.documentElement.scrollWidth - document.documentElement.clientWidth"
        )
        assert overflow <= 1, f"Mobile horizontal overflow detected: {overflow}px"

        # Clear all budgets and verify the section disappears again.
        page.get_by_role("button", name="Edit").click()
        dlg = page.locator("dialog[open]")
        dlg.get_by_role("button", name="Clear All").click()
        expect(dlg).to_have_count(0)
        expect(page.get_by_role("region", name="Monthly budgets")).to_have_count(0)

        context.close()
        browser.close()

    assert console_errors == [], f"Console errors: {console_errors}"
    assert page_errors == [], f"Page errors: {page_errors}"


def main(argv: Sequence[str] | None = None) -> int:
    shot_dir = parse_screenshots_arg(argv)
    with run_server(
        db_name="test.db",
        extra_env={"STATIC_DIR": str(ROOT / "web" / "dist")},
    ) as srv:
        run_tests(srv.base_url, shot_dir)
        print("PASS: test_monthly_budgets_ui.py")
        return 0


def test_monthly_budgets_ui() -> None:
    assert main([]) == 0


if __name__ == "__main__":
    raise SystemExit(main())
