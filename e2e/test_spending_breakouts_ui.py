#!/usr/bin/env python3
"""Playwright E2E tests for Spending view period breakouts & Group/My Share scope (#356)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_breakouts_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()
            ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
            if alex_btn.is_visible():
                alex_btn.click()
                page.wait_for_load_state("networkidle")

            # Open Spending tab (defaults to Rolling 30 days).
            page.get_by_role("tab", name="Spending").click()
            page.wait_for_load_state("networkidle")
            expect(page.get_by_role("heading", name="Rolling Net Spending")).to_be_visible()

            period_group = page.get_by_role("group", name="Spending period")
            scope_group = page.get_by_role("group", name="Spending scope")
            expect(period_group.get_by_role("button", name="Rolling")).to_have_attribute("aria-pressed", "true")
            expect(scope_group.get_by_role("button", name="Group")).to_have_attribute("aria-pressed", "true")
            expect(page.get_by_role("group", name="Filter group spending by involvement")).to_be_visible()

            # Switch to Monthly for the Monthly -> Quarterly -> Yearly -> All-Time breakout flow.
            period_group.get_by_role("button", name="Monthly").click()
            page.wait_for_load_state("networkidle")
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            expect(period_group.get_by_role("button", name="Monthly")).to_have_attribute("aria-pressed", "true")
            maybe_shot(page, shot_dir, "spending_monthly_group.png")

            # Switch to My Share -> Participation filter hides and URL reflects scope=my_share.
            scope_group.get_by_role("button", name="My Share").click()
            page.wait_for_load_state("networkidle")
            expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")
            expect(page.get_by_role("group", name="Filter group spending by involvement")).to_be_hidden()
            assert "scope=my_share" in page.url, f"Expected scope=my_share in URL, got {page.url}"

            # Switch to Quarterly -> 3 monthly bars in Spending Trends.
            period_group.get_by_role("button", name="Quarterly").click()
            page.wait_for_load_state("networkidle")
            expect(page.get_by_role("heading", name="Quarterly Net Spending")).to_be_visible()
            expect(page.get_by_role("group", name=re.compile(r"Monthly net spend bar chart \(3 bars\)"))).to_be_visible()
            assert "period=quarter" in page.url, f"Expected period=quarter in URL, got {page.url}"
            maybe_shot(page, shot_dir, "spending_quarterly_my_share.png")

            # Switch to Yearly -> 12 monthly bars in Spending Trends.
            period_group.get_by_role("button", name="Yearly").click()
            page.wait_for_load_state("networkidle")
            expect(page.get_by_role("heading", name="Yearly Net Spending")).to_be_visible()
            expect(page.get_by_role("group", name=re.compile(r"Monthly net spend bar chart \(12 bars\)"))).to_be_visible()
            assert "period=year" in page.url, f"Expected period=year in URL, got {page.url}"

            # Switch to All-Time -> no prev/next navigation, static region shown.
            period_group.get_by_role("button", name="All-Time").click()
            page.wait_for_load_state("networkidle")
            expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
            expect(page.get_by_role("region", name="Selected period")).to_be_visible()
            expect(page.get_by_role("button", name=re.compile(r"^Previous "))).to_have_count(0)
            expect(page.get_by_role("button", name=re.compile(r"^Next "))).to_have_count(0)
            assert "period=all_time" in page.url, f"Expected period=all_time in URL, got {page.url}"
            maybe_shot(page, shot_dir, "spending_all_time.png")

            # Reload preserves period=all_time & scope=my_share.
            page.reload(wait_until="networkidle")
            expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
            expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")

            # Drill down from All-Time year bar -> Yearly, then from Yearly month bar -> Monthly.
            yearly_bars = page.locator(".spending-trends-chart .spending-trend-col")
            if yearly_bars.count() > 0:
                yearly_bars.last.click()
                page.wait_for_load_state("networkidle")
                expect(page.get_by_role("heading", name="Yearly Net Spending")).to_be_visible()
                month_bars = page.locator(".spending-trends-chart .spending-trend-col")
                expect(month_bars).to_have_count(12)
                month_bars.first.click()
                page.wait_for_load_state("networkidle")
                expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()

            # Navigate to default /spending then non-default query params and verify real Back resets cleanly.
            base_spending_url = re.sub(r"\?.*$", "", page.url)
            page.goto(base_spending_url, wait_until="networkidle")
            expect(page.get_by_role("heading", name="Rolling Net Spending")).to_be_visible()
            page.goto(f"{base_spending_url}?period=quarter&quarter=2025-Q2&scope=my_share", wait_until="networkidle")
            expect(page.get_by_role("heading", name="Quarterly Net Spending")).to_be_visible()
            expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")
            page.go_back(wait_until="networkidle")
            expect(page.get_by_role("heading", name="Rolling Net Spending")).to_be_visible()
            expect(scope_group.get_by_role("button", name="Group")).to_have_attribute("aria-pressed", "true")

            # Mobile viewport (390x844): verify no document-level horizontal overflow on 12-bar Yearly view.
            page.set_viewport_size({"width": 390, "height": 844})
            period_group.get_by_role("button", name="Yearly").click()
            page.wait_for_load_state("networkidle")
            overflow = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
            assert overflow <= 1, f"Unexpected horizontal overflow on 390px Yearly Spending view: {overflow}px"
            maybe_shot(page, shot_dir, "spending_yearly_mobile.png")

            assert not console_errors, f"Console errors: {console_errors}"
            assert not page_errors, f"Page errors: {page_errors}"
            browser.close()


def test_spending_breakouts_ui() -> None:
    run()


if __name__ == "__main__":
    run()
