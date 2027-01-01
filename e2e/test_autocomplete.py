#!/usr/bin/env python3
"""Playwright E2E tests for smart payee and description autocomplete combobox."""

from __future__ import annotations

import datetime
import pathlib

from playwright.sync_api import expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def _seed_expense(page, today_iso: str, payee: str, description: str, amount: str) -> None:
    page.get_by_role("button", name="Add Expense").click()
    dlg = page.locator("dialog[open]")
    dlg.locator("#add-exp-payee").fill(payee)
    dlg.locator("#add-exp-desc").fill(description)
    dlg.locator("#add-exp-date").fill(today_iso)
    dlg.locator("#add-exp-amount").fill(amount)
    dlg.get_by_role("button", name="Add Expense", exact=True).click()
    expect(dlg).to_be_hidden()


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    today_iso = datetime.datetime.now(datetime.timezone.utc).date().isoformat()

    with sync_playwright() as p:
        browser = p.chromium.launch()

        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # Seed expenses so Trader Joe's has paired descriptions and Costco has another description.
        _seed_expense(page, today_iso, "Trader Joe's", "Weekly groceries", "55.00")
        _seed_expense(page, today_iso, "Trader Joe's", "Snacks run", "12.50")
        _seed_expense(page, today_iso, "Costco", "Bulk paper goods", "48.00")

        # 1. Open Add Expense: Payee combobox must NOT auto-open on initial mount.
        page.get_by_role("button", name="Add Expense").click()
        dlg = page.locator("dialog[open]")
        payee_input = dlg.locator("#add-exp-payee")
        desc_input = dlg.locator("#add-exp-desc")
        expect(payee_input).to_have_attribute("role", "combobox")
        expect(payee_input).to_have_attribute("aria-expanded", "false")
        expect(dlg.locator("[role='listbox']")).to_have_count(0)

        # 2. Apostrophe-less query matches "Trader Joe's"; select via ArrowDown + Enter.
        payee_input.click()
        expect(payee_input).to_have_attribute("aria-expanded", "true")
        payee_input.fill("trader joes")
        tj_option = dlg.get_by_role("option", name="Trader Joe's")
        expect(tj_option).to_be_visible()
        payee_input.press("ArrowDown")
        expect(tj_option).to_have_attribute("aria-selected", "true")
        payee_input.press("Enter")
        expect(payee_input).to_have_value("Trader Joe's")
        expect(dlg).to_be_visible()
        expect(payee_input).to_have_attribute("aria-expanded", "false")

        # Selecting Trader Joe's still triggers existing auto-category suggestion (Groceries).
        expect(dlg.locator("#add-exp-category option:checked")).to_contain_text(
            "Auto (suggest: Groceries)"
        )

        # 3. Description prioritizes Trader Joe's paired items with badge over Costco's global item.
        desc_input.click()
        expect(desc_input).to_have_attribute("aria-expanded", "true")
        options = dlg.locator("[role='listbox'] [role='option']")
        expect(options.first).to_contain_text("Snacks run")
        expect(options.first).to_contain_text("For payee")
        expect(options.nth(1)).to_contain_text("Weekly groceries")
        expect(options.nth(1)).to_contain_text("For payee")
        maybe_shot(page, shot_dir, "autocomplete-desktop-description.png")

        # 4. First Escape closes the listbox WITHOUT closing the modal dialog.
        desc_input.press("Escape")
        expect(desc_input).to_have_attribute("aria-expanded", "false")
        expect(dlg).to_be_visible()

        # Re-open description and select with click (mousedown preventDefault keeps focus cleanly).
        desc_input.click()
        dlg.get_by_role("option", name="Snacks run").click()
        expect(desc_input).to_have_value("Snacks run")
        expect(desc_input).to_have_attribute("aria-expanded", "false")

        # Confirm Escape when listbox is closed dismisses/triggers dirty close guard on dialog.
        desc_input.press("Escape")
        discard_dlg = page.locator("dialog[open]").filter(has_text="Discard changes")
        expect(discard_dlg).to_be_visible()
        discard_dlg.get_by_role("button", name="Discard").click()
        expect(dlg).to_be_hidden()

        # 5. Mobile touch viewport check (>=44px option tap targets, no horizontal overflow).
        mobile_ctx = browser.new_context(
            viewport={"width": 390, "height": 844},
            has_touch=True,
            is_mobile=True,
        )
        m_page = mobile_ctx.new_page()
        attach_error_listeners(m_page, console_errors, page_errors)
        m_page.goto(base_url, wait_until="networkidle")
        m_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(m_page.get_by_role("button", name="Add Expense")).to_be_visible()

        m_page.get_by_role("button", name="Add Expense").click()
        m_dlg = m_page.locator("dialog[open]")
        m_payee = m_dlg.locator("#add-exp-payee")
        m_payee.tap()
        m_opt = m_dlg.get_by_role("option", name="Trader Joe's")
        expect(m_opt).to_be_visible()
        assert_no_horizontal_overflow(m_page, "mobile payee autocomplete")
        box = m_opt.bounding_box()
        assert box is not None and box["height"] >= 44, f"Expected >=44px touch target, got {box}"
        maybe_shot(m_page, shot_dir, "autocomplete-mobile-payee.png")

        # Select option on mobile via tap and verify value applied.
        m_opt.tap()
        expect(m_payee).to_have_value("Trader Joe's")
        expect(m_payee).to_have_attribute("aria-expanded", "false")

        mobile_ctx.close()
        desktop_ctx.close()
        browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server() as srv:
        run_tests(srv.base_url, shot_dir)


if __name__ == "__main__":
    main()
