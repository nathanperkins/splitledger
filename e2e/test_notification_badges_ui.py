#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for app icon and in-app notification badges."""

from __future__ import annotations

import pathlib

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)
from nav_helpers import open_app_menu, select_group


def install_badging_spy(page: Page) -> None:
    page.add_init_script(
        """(() => {
            window.__badgeCalls = [];
            try {
                Object.defineProperty(navigator, 'setAppBadge', {
                    configurable: true,
                    value: async (n) => { window.__badgeCalls.push(['set', n]); },
                });
                Object.defineProperty(navigator, 'clearAppBadge', {
                    configurable: true,
                    value: async () => { window.__badgeCalls.push(['clear']); },
                });
            } catch {
                // Ignore if read-only in runtime.
            }
        })();"""
    )


def create_expense(page: Page, desc: str, amount: str) -> None:
    page.get_by_role("button", name="+ Add Expense").click()
    dialog = page.locator("dialog[open]")
    expect(dialog).to_be_visible()
    dialog.locator("#add-exp-payee").fill(desc)
    dialog.locator("#add-exp-amount").fill(amount)
    dialog.get_by_role("button", name="Add Expense").click()
    expect(page.locator("dialog[open]")).to_have_count(0)


def wait_menu_fully_visible(page: Page) -> None:
    page.wait_for_function(
        """() => {
            const panel = document.querySelector('#app-menu-panel');
            if (!panel) return false;
            return getComputedStyle(panel).opacity === '1';
        }""",
        timeout=5000,
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)

        # --- Alex context creates unread activity in Household and Tahoe Trip ---
        alex_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        alex_page = alex_ctx.new_page()
        attach_error_listeners(alex_page, console_errors, page_errors)
        alex_page.goto(base_url, wait_until="networkidle")
        alex_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(alex_page.get_by_role("button", name="+ Add Expense")).to_be_visible()

        select_group(alex_page, "Household")
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Household")
        create_expense(alex_page, "Badge Bakery", "18.50")

        select_group(alex_page, "Tahoe Trip")
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")
        create_expense(alex_page, "Badge Lift Pass", "75.00")

        # --- Sam desktop context: initial clearAppBadge, Activity badge, Menu unread dot & group badge ---
        sam_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        sam_page = sam_ctx.new_page()
        install_badging_spy(sam_page)
        attach_error_listeners(sam_page, console_errors, page_errors)
        sam_page.goto(base_url, wait_until="networkidle")
        with sam_page.expect_response(
            lambda r: r.url.endswith("/api/notifications/read") and r.request.method == "POST"
        ) as read_resp:
            sam_page.get_by_role("button", name="Sam", exact=False).first.click()
        assert read_resp.value.status == 200, f"expected 200 on initial mark read, got {read_resp.value.status}"
        expect(sam_page.get_by_role("button", name="+ Add Expense")).to_be_visible()

        # Navigate to Household explicitly so we have deterministic active group.
        select_group(sam_page, "Household")
        expect(sam_page.locator("#your-balance-heading")).to_contain_text("Household")

        # OS badge cleared on app open.
        sam_page.wait_for_function("() => window.__badgeCalls.some((c) => c[0] === 'clear')", timeout=5000)

        # Activity tab shows unread count (1) for Household.
        activity_tab = sam_page.locator("#tab-activity")
        expect(activity_tab.locator(".tab-count-notify")).to_have_text("1")

        # Menu trigger shows subtle unread dot for Tahoe Trip (other group); scroll to top so header is captured.
        expect(sam_page.locator(".app-menu-unread-dot")).to_be_visible()
        sam_page.evaluate("() => window.scrollTo(0, 0)")
        assert_no_horizontal_overflow(sam_page, "desktop-sam-badges")
        maybe_shot(sam_page, shot_dir, "desktop-badges-ledger.png", full_page=False)

        # Open app menu, wait for fade-in transition to reach opacity 1, and verify Tahoe Trip has unread badge (1).
        menu_panel = open_app_menu(sam_page)
        tahoe_btn = menu_panel.get_by_role("group", name="Groups").get_by_role("button", name="Tahoe Trip")
        expect(tahoe_btn.locator(".tab-count-notify")).to_have_text("1")
        wait_menu_fully_visible(sam_page)
        maybe_shot(sam_page, shot_dir, "desktop-badges-menu.png", full_page=False)
        sam_page.keyboard.press("Escape")
        expect(menu_panel).to_be_hidden()

        # Live SSE update while Sam is on Household Ledger increments Activity badge to 2.
        select_group(alex_page, "Household")
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Household")
        create_expense(alex_page, "Badge Coffee", "6.25")
        expect(activity_tab.locator(".tab-count-notify")).to_have_text("2", timeout=10000)

        # Clicking Activity tab clears Household badge (and persists read on server) while keeping Tahoe Trip unread dot.
        with sam_page.expect_response(
            lambda r: r.url.endswith("/api/notifications/read") and r.request.method == "POST"
        ) as clear_resp:
            activity_tab.click()
        assert clear_resp.value.status == 200, f"expected 200 on Activity mark read, got {clear_resp.value.status}"
        expect(sam_page.locator("#panel-activity")).to_be_visible()
        expect(activity_tab.locator(".tab-count-notify")).to_have_count(0)
        expect(sam_page.locator(".app-menu-unread-dot")).to_be_visible()

        # Switching to Tahoe Trip and clicking Activity clears the last unread dot.
        select_group(sam_page, "Tahoe Trip")
        expect(sam_page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")
        expect(activity_tab.locator(".tab-count-notify")).to_have_text("1")
        activity_tab.click()
        expect(sam_page.locator("#panel-activity")).to_be_visible()
        expect(activity_tab.locator(".tab-count-notify")).to_have_count(0)
        expect(sam_page.locator(".app-menu-unread-dot")).to_have_count(0)

        # Reloading confirms server read state stays at 0 unread.
        sam_page.reload(wait_until="networkidle")
        expect(sam_page.locator("#tab-activity .tab-count-notify")).to_have_count(0)
        expect(sam_page.locator(".app-menu-unread-dot")).to_have_count(0)

        # Close desktop Sam context so its open Activity tab doesn't mark the mobile expense read.
        sam_ctx.close()

        # --- Mobile viewport layout check + screenshot ---
        select_group(alex_page, "Tahoe Trip")
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")
        create_expense(alex_page, "Mobile Bagel", "9.00")
        mob_ctx = browser.new_context(viewport={"width": 390, "height": 844}, is_mobile=True, has_touch=True)
        mob_page = mob_ctx.new_page()
        install_badging_spy(mob_page)
        attach_error_listeners(mob_page, console_errors, page_errors)
        mob_page.goto(base_url, wait_until="networkidle")
        mob_page.get_by_role("button", name="Sam", exact=False).first.click()
        expect(mob_page.get_by_role("button", name="+ Add Expense")).to_be_visible()
        mob_page.wait_for_function("() => window.__badgeCalls.some((c) => c[0] === 'clear')", timeout=5000)
        select_group(mob_page, "Tahoe Trip")
        expect(mob_page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")
        expect(mob_page.locator("#tab-activity .tab-count-notify")).to_have_text("1")
        mob_page.evaluate("() => window.scrollTo(0, 0)")
        assert_no_horizontal_overflow(mob_page, "mobile-sam-badges")
        maybe_shot(mob_page, shot_dir, "mobile-badges-ledger.png", full_page=False)

        alex_ctx.close()
        mob_ctx.close()
        browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    print("OK: notification badges E2E checks passed")


if __name__ == "__main__":
    with run_server() as srv:
        run_tests(srv.base_url, get_shot_dir())
