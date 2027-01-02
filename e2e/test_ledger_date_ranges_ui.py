#!/usr/bin/env python3
"""Playwright E2E tests for Ledger date-range popover, Around ±N days, auto-Chronological, and URL sync."""

from __future__ import annotations

import pathlib
import re

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)
from playwright.sync_api import Page, expect, sync_playwright


def _assert_popover_in_viewport(page: Page, label: str) -> None:
    popover = page.get_by_role("dialog", name="Filter ledger by date range")
    expect(popover).to_be_visible()
    box = popover.bounding_box()
    assert box is not None, f"{label}: popover bounding box missing"
    vp = page.viewport_size
    assert vp is not None, f"{label}: viewport size missing"
    assert box["x"] >= 0, f"{label}: popover clips left edge: {box}"
    assert box["x"] + box["width"] <= vp["width"] + 1, f"{label}: popover clips right edge: {box} vs {vp}"
    assert box["y"] >= 0, f"{label}: popover clips top edge: {box}"
    assert box["y"] + box["height"] <= vp["height"] + 1, f"{label}: popover clips bottom edge: {box} vs {vp}"


def _wait_popover_settled(page: Page) -> None:
    page.wait_for_function(
        """() => {
            const p = document.querySelector('.ledger-date-popover');
            return Boolean(p && getComputedStyle(p).opacity === '1');
        }""",
        timeout=5_000,
    )


def _seed_test_group(base_url: str, alex_ctx) -> tuple[str, str]:
    me_resp = alex_ctx.request.get(f"{base_url}/api/auth/me")
    assert me_resp.status == 200
    alex_id = me_resp.json()["id"]

    grp_resp = alex_ctx.request.post(
        f"{base_url}/api/groups",
        data={
            "name": "Date Range Trips",
            "member_emails": ["sam@example.com"],
            "currency": "USD",
            "simplify_debts": True,
        },
    )
    assert grp_resp.status == 201, f"create group failed: {grp_resp.text()}"
    group = grp_resp.json()
    group_id = group["id"]
    sam_id = next(m["id"] for m in group["members"] if m["id"] != alex_id)

    # Settled October 2026 expense (closed by Oct 25 settlement).
    oct_exp = alex_ctx.request.post(
        f"{base_url}/api/groups/{group_id}/expenses",
        data={
            "payee": "Blue Bottle",
            "description": "October Settled Coffee",
            "expense_date": "2026-10-12",
            "amount_minor": 2000,
            "paid_by_user_id": alex_id,
            "split_mode": "equal",
            "participants": [alex_id, sam_id],
        },
    )
    assert oct_exp.status == 201, oct_exp.text()

    settle_resp = alex_ctx.request.post(
        f"{base_url}/api/groups/{group_id}/settlements",
        data={
            "from_user_id": sam_id,
            "to_user_id": alex_id,
            "amount_minor": 1000,
            "method": "venmo",
            "settled_date": "2026-10-25",
        },
    )
    assert settle_resp.status == 201, settle_resp.text()

    # Open expenses in November 2026 (within & outside ±7d of 2026-11-15) and December 2026.
    for desc, exp_date, amt in [
        ("Nov Early Market", "2026-11-02", 3000),
        ("Nov Mid Dinner", "2026-11-15", 4000),
        ("Nov Near Brunch", "2026-11-20", 2400),
        ("Dec Winter Train", "2026-12-08", 6000),
    ]:
        resp = alex_ctx.request.post(
            f"{base_url}/api/groups/{group_id}/expenses",
            data={
                "description": desc,
                "expense_date": exp_date,
                "amount_minor": amt,
                "paid_by_user_id": alex_id,
                "split_mode": "equal",
                "participants": [alex_id, sam_id],
            },
        )
        assert resp.status == 201, f"seed {desc} failed: {resp.text()}"

    return group_id, sam_id


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            d_ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="light")
            page = d_ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible()

            group_id, _ = _seed_test_group(base_url, d_ctx)
            page.goto(f"{base_url}/groups/{group_id}/ledger", wait_until="networkidle")

            trigger = page.locator(".ledger-date-trigger")
            expect(trigger).to_be_visible()
            expect(trigger).to_contain_text("Date: All")
            balance_text = page.locator(".balance-amount").inner_text()
            assert "$77.00" in balance_text, f"Expected unfiltered balance $77.00, got {balance_text!r}"
            assert_no_horizontal_overflow(page, "desktop-default")
            maybe_shot(page, shot_dir, "after-desktop-default.png", full_page=False)

            # 1. Open popover, Escape closes and returns focus to trigger.
            trigger.click()
            popover = page.get_by_role("dialog", name="Filter ledger by date range")
            _wait_popover_settled(page)
            _assert_popover_in_viewport(page, "desktop-popover-open")
            page.keyboard.press("Escape")
            expect(popover).to_be_hidden()
            expect(trigger).to_be_focused()

            # 2. Month filter (Oct 2026 — settled items!) auto-switches to Chronological, preserves balance, steps & clears.
            trigger.click()
            _wait_popover_settled(page)
            popover.get_by_label("Month", exact=True).select_option("10")
            popover.get_by_label("Year").select_option("2026")
            popover.get_by_role("button", name="Apply").click()

            expect(popover).to_be_hidden()
            expect(page).to_have_url(re.compile(r"/ledger\?month=2026-10$"))
            expect(page.locator("[data-ledger-view='chronological']")).to_be_visible()
            expect(page.get_by_text("October Settled Coffee")).to_be_visible()
            expect(page.get_by_text("Nov Mid Dinner")).to_be_hidden()
            expect(page.locator(".balance-amount")).to_contain_text("$77.00")
            active_bar = page.get_by_role("region", name="Active date range")
            expect(active_bar).to_contain_text("October 2026")
            assert_no_horizontal_overflow(page, "desktop-month")
            maybe_shot(page, shot_dir, "after-desktop-month.png", full_page=False)

            # Step forward to November 2026.
            active_bar.get_by_role("button", name="Next month").click()
            expect(page).to_have_url(re.compile(r"/ledger\?month=2026-11$"))
            expect(active_bar).to_contain_text("November 2026")
            expect(page.get_by_text("Nov Early Market")).to_be_visible()
            expect(page.get_by_text("Nov Mid Dinner")).to_be_visible()
            expect(page.get_by_text("October Settled Coffee")).to_be_hidden()

            # View in Spending navigates to Spending on that exact month.
            active_bar.get_by_role("button", name="View in Spending →").click()
            expect(page).to_have_url(re.compile(r"/spending\?period=month&month=2026-11$"))

            # Back to Ledger keeps the month filter, Clear restores By cycle.
            page.get_by_role("tab", name="Ledger").click()
            expect(page).to_have_url(re.compile(r"/ledger\?month=2026-11$"))
            page.get_by_role("button", name="Clear date range").click()
            expect(page).to_have_url(re.compile(r"/ledger$"))
            expect(trigger).to_contain_text("Date: All")
            expect(page.get_by_role("button", name="By cycle")).to_have_attribute("aria-pressed", "true")

            # 3. Around mode (default ±7d) + screenshot + custom ±3d + reload persistence.
            trigger.click()
            _wait_popover_settled(page)
            popover.get_by_role("button", name="Around", exact=True).click()
            popover.get_by_label("Center date").fill("2026-11-15")
            expect(popover.locator(".ledger-date-preview")).to_contain_text("Nov 8 – Nov 22, 2026 (15 days)")
            _assert_popover_in_viewport(page, "desktop-popover-around")
            scroll_metrics = popover.evaluate("el => ({ scrollH: el.scrollHeight, clientH: el.clientHeight })")
            assert scroll_metrics["scrollH"] <= scroll_metrics["clientH"] + 1, (
                f"desktop-popover-around unexpectedly clipped/scrolled: {scroll_metrics}"
            )
            maybe_shot(page, shot_dir, "after-desktop-popover-around.png", full_page=False)
            popover.get_by_role("button", name="Apply").click()

            expect(page).to_have_url(re.compile(r"/ledger\?around=2026-11-15$"))
            expect(trigger).to_contain_text("±7d · Nov 15, 2026")
            expect(page.get_by_text("Nov Mid Dinner")).to_be_visible()
            expect(page.get_by_text("Nov Near Brunch")).to_be_visible()
            expect(page.get_by_text("Nov Early Market")).to_be_hidden()
            expect(page.get_by_text("Dec Winter Train")).to_be_hidden()
            maybe_shot(page, shot_dir, "after-desktop-around.png", full_page=False)

            # Switch radius to ±3d (excludes Nov 20) and verify reload persistence + Clear restores By cycle.
            trigger.click()
            _wait_popover_settled(page)
            popover.get_by_role("button", name="±3d").click()
            expect(popover.locator(".ledger-date-preview")).to_contain_text("Nov 12 – Nov 18, 2026 (7 days)")
            popover.get_by_role("button", name="Apply").click()
            expect(page).to_have_url(re.compile(r"/ledger\?around=2026-11-15&days=3$"))
            expect(page.get_by_text("Nov Mid Dinner")).to_be_visible()
            expect(page.get_by_text("Nov Near Brunch")).to_be_hidden()

            page.reload(wait_until="networkidle")
            expect(page).to_have_url(re.compile(r"/ledger\?around=2026-11-15&days=3$"))
            expect(page.get_by_text("Nov Mid Dinner")).to_be_visible()
            expect(page.get_by_text("Nov Near Brunch")).to_be_hidden()

            page.get_by_role("button", name="Clear date range").click()
            expect(page).to_have_url(re.compile(r"/ledger$"))
            expect(page.get_by_role("button", name="By cycle")).to_have_attribute("aria-pressed", "true")

            # 4. Manual By cycle override while filtered persists on Clear.
            trigger.click()
            _wait_popover_settled(page)
            popover.get_by_role("button", name="Around", exact=True).click()
            popover.get_by_label("Center date").fill("2026-11-15")
            popover.get_by_role("button", name="±3d").click()
            popover.get_by_role("button", name="Apply").click()
            page.get_by_role("button", name="By cycle").click()
            expect(page).to_have_url(re.compile(r"/ledger\?around=2026-11-15&days=3&view=grouped$"))
            page.get_by_role("button", name="Clear date range").click()
            expect(page).to_have_url(re.compile(r"/ledger$"))
            expect(page.get_by_role("button", name="By cycle")).to_have_attribute("aria-pressed", "true")

            # 5. Custom inverted validation error keeps popover open.
            trigger.click()
            _wait_popover_settled(page)
            popover.get_by_role("button", name="Custom", exact=True).click()
            popover.get_by_label("From").fill("2026-12-10")
            popover.get_by_label("To").fill("2026-12-01")
            popover.get_by_role("button", name="Apply").click()
            expect(popover.get_by_role("alert")).to_contain_text("Start date must be on or before end date")
            popover.get_by_label("From").fill("2026-12-01")
            popover.get_by_label("To").fill("2026-12-10")
            popover.get_by_role("button", name="Apply").click()
            expect(page).to_have_url(re.compile(r"/ledger\?from=2026-12-01&to=2026-12-10$"))
            expect(page.get_by_text("Dec Winter Train")).to_be_visible()
            expect(page.get_by_text("Nov Mid Dinner")).to_be_hidden()
            d_ctx.close()

            # 6. Mobile 390x844 context: popover viewport clamping and zero overflow.
            m_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            m_page = m_ctx.new_page()
            attach_error_listeners(m_page, console_errors, page_errors)
            m_page.goto(base_url, wait_until="networkidle")
            m_page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(m_page.get_by_role("button", name="+ Add Expense")).to_be_visible()
            m_page.goto(f"{base_url}/groups/{group_id}/ledger", wait_until="networkidle")
            m_trigger = m_page.locator(".ledger-date-trigger")
            m_trigger.click()
            _wait_popover_settled(m_page)
            _assert_popover_in_viewport(m_page, "mobile-popover")
            assert_no_horizontal_overflow(m_page, "mobile-popover")
            maybe_shot(m_page, shot_dir, "after-mobile-popover.png", full_page=False)

            m_popover = m_page.get_by_role("dialog", name="Filter ledger by date range")
            m_popover.get_by_label("Month", exact=True).select_option("10")
            m_popover.get_by_label("Year").select_option("2026")
            m_popover.get_by_role("button", name="Apply").click()
            expect(m_page.get_by_text("October Settled Coffee")).to_be_visible()
            assert_no_horizontal_overflow(m_page, "mobile-month")
            maybe_shot(m_page, shot_dir, "after-mobile-month.png", full_page=False)
            m_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-date-ranges-") as srv:
        run_tests(srv.base_url, shot_dir)
        print("OK: Ledger date-range popover, Around ±N days, auto-Chronological, and URL sync E2E passed.")


def test_ledger_date_ranges_ui() -> None:
    main()


if __name__ == "__main__":
    main()
