#!/usr/bin/env python3
"""Playwright E2E test for Spending scope/filter tooltips and mobile info popover (#561)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_filter_tooltips_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()

            # 1. Desktop viewport (dark theme): verify title hints, popover open/content, Escape focus return.
            ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="dark")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
            expect(alex_btn).to_be_visible()
            alex_btn.click()
            page.wait_for_load_state("networkidle")

            dev_users_resp = page.request.get(f"{base_url}/api/auth/dev-users")
            assert dev_users_resp.ok, dev_users_resp.text()
            dev_users = dev_users_resp.json()["users"]
            alex = next(u for u in dev_users if u["name"].startswith("Alex"))
            sam = next(u for u in dev_users if u["name"].startswith("Sam"))

            grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={
                    "name": "Filter Tooltips E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            exp_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Corner Market",
                    "description": "Shared groceries",
                    "amount_minor": 10000,
                    "expense_date": "2026-12-10",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "equal",
                    "participants": [alex["id"], sam["id"]],
                    "category": "Groceries",
                },
            )
            assert exp_resp.status == 201, exp_resp.text()

            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month=2026-12", wait_until="networkidle")
            header = page.locator(".spending-header-card")
            expect(header).to_be_visible()

            scope_group = header.get_by_role("group", name="Spending scope")
            group_btn = scope_group.get_by_role("button", name="Group", exact=True)
            my_share_btn = scope_group.get_by_role("button", name="My Share", exact=True)
            shared_only_btn = header.get_by_role("button", name="Shared only", exact=True)
            involved_btn = header.get_by_role("button", name="Involving me", exact=True)

            expect(group_btn).to_have_attribute(
                "title",
                "Full total of group expenses ($100 split 50/50 counts as $100).",
            )
            expect(my_share_btn).to_have_attribute(
                "title",
                "Only your owed split minus your refund credits ($100 split 50/50 counts as $50).",
            )
            expect(shared_only_btn).to_have_attribute(
                "title",
                "Hides all personal expenses (including your own) so totals reflect shared items only.",
            )
            expect(involved_btn).to_have_attribute(
                "title",
                "Keeps only expenses where you paid or owe a share, while still showing full group totals.",
            )

            help_btn = header.get_by_role("button", name="Explain spending scope and filters")
            expect(help_btn).to_be_visible()
            expect(help_btn).to_have_attribute("aria-expanded", "false")
            expect(help_btn).to_have_attribute("aria-haspopup", "dialog")
            assert help_btn.get_attribute("aria-controls") is None, (
                "Closed help trigger must not expose a dangling aria-controls IDREF"
            )

            help_btn.click()
            expect(help_btn).to_have_attribute("aria-expanded", "true")
            controls_id = help_btn.get_attribute("aria-controls")
            assert controls_id, "Open help trigger must set aria-controls"

            popover = page.get_by_role("dialog", name="Spending scope and filter guide")
            expect(popover).to_be_visible()
            expect(popover).to_have_id(controls_id)
            expect(popover).to_contain_text("Group")
            expect(popover).to_contain_text("My Share")
            expect(popover).to_contain_text("Shared only")
            expect(popover).to_contain_text("Involving me")
            expect(popover).to_contain_text("$100")
            expect(popover).to_contain_text("$50")

            maybe_shot(page, shot_dir, "spending-filter-help-desktop.png", full_page=False)

            page.keyboard.press("Escape")
            expect(popover).to_be_hidden()
            expect(help_btn).to_have_attribute("aria-expanded", "false")
            expect(help_btn).to_be_focused()

            # Keyboard activation (Enter) opens and outside click dismisses cleanly.
            page.keyboard.press("Enter")
            expect(popover).to_be_visible()
            page.locator("#spending-heading").click()
            expect(popover).to_be_hidden()

            ctx.close()

            # 2. Mobile viewport (390x844, has_touch=True): tap trigger, >= 44px target, zero overflow, inside viewport.
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                has_touch=True,
                is_mobile=True,
                color_scheme="dark",
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name=re.compile(r"^Alex\b")).click()
            mpage.wait_for_load_state("networkidle")

            mpage.goto(
                f"{base_url}/groups/{gid}/spending?period=month&month=2026-12",
                wait_until="networkidle",
            )
            mheader = mpage.locator(".spending-header-card")
            expect(mheader).to_be_visible()

            mhelp_btn = mheader.get_by_role("button", name="Explain spending scope and filters")
            expect(mhelp_btn).to_be_visible()
            trigger_box = mhelp_btn.bounding_box()
            assert trigger_box is not None
            assert trigger_box["height"] >= 44.0, (
                f"Expected >= 44px mobile tap target height, got {trigger_box['height']}px"
            )
            assert trigger_box["width"] >= 44.0, (
                f"Expected >= 44px mobile tap target width, got {trigger_box['width']}px"
            )

            mhelp_btn.tap()
            mpopover = mpage.get_by_role("dialog", name="Spending scope and filter guide")
            expect(mpopover).to_be_visible()
            expect(mpopover).to_contain_text("Group")
            expect(mpopover).to_contain_text("My Share")
            expect(mpopover).to_contain_text("Shared only")
            expect(mpopover).to_contain_text("Involving me")
            expect(mpopover).to_contain_text("$100")
            expect(mpopover).to_contain_text("$50")

            doc_overflow = mpage.evaluate(
                "document.documentElement.scrollWidth - document.documentElement.clientWidth"
            )
            assert doc_overflow <= 0, f"Unexpected mobile horizontal overflow: {doc_overflow}px"

            pbox = mpopover.bounding_box()
            assert pbox is not None
            assert pbox["x"] >= 0, f"Popover left edge clipped off viewport: {pbox}"
            assert pbox["y"] >= 0, f"Popover top edge clipped off viewport: {pbox}"
            assert pbox["x"] + pbox["width"] <= 390.0, (
                f"Popover right edge overflows 390px mobile viewport: {pbox}"
            )
            assert pbox["y"] + pbox["height"] <= 844.0, (
                f"Popover bottom edge overflows 844px mobile viewport: {pbox}"
            )

            maybe_shot(mpage, shot_dir, "spending-filter-help-mobile.png", full_page=False)

            mctx.close()
            browser.close()

        assert not console_errors, f"console errors: {console_errors}"
        assert not page_errors, f"page errors: {page_errors}"


if __name__ == "__main__":
    run()
