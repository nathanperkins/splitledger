#!/usr/bin/env python3
"""Playwright E2E tests for multi-select Spending category filters (#562)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_multicat_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()
            ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="dark")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
            expect(alex_btn).to_be_visible()
            alex_btn.click()
            page.wait_for_load_state("networkidle")

            dev_users = page.request.get(f"{base_url}/api/auth/dev-users").json()["users"]
            alex = next(u for u in dev_users if u["name"].startswith("Alex"))
            sam = next(u for u in dev_users if u["name"].startswith("Sam"))

            grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={
                    "name": "Multi-Category E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            # Mixed 3-slice receipt: Groceries $40 + Dining $25 + Household $35 = $100.
            r1 = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Supermart",
                    "description": "Mixed receipt",
                    "category": "Groceries",
                    "amount_minor": 10000,
                    "expense_date": "2026-12-03",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "itemized",
                    "items": [
                        {
                            "name": "Produce",
                            "category": "Groceries",
                            "quantity": 1,
                            "amount_minor": 4000,
                            "assigned_user_ids": [alex["id"], sam["id"]],
                        },
                        {
                            "name": "Hot bar",
                            "category": "Dining",
                            "quantity": 1,
                            "amount_minor": 2500,
                            "assigned_user_ids": [alex["id"], sam["id"]],
                        },
                        {
                            "name": "Detergent",
                            "category": "Household",
                            "quantity": 1,
                            "amount_minor": 3500,
                            "assigned_user_ids": [alex["id"], sam["id"]],
                        },
                    ],
                },
            )
            assert r1.status == 201, r1.text()

            # Pure Dining $50 and Travel $200.
            for payee, cat, amt, dt in [
                ("Bistro", "Dining", 5000, "2026-12-05"),
                ("Airlines", "Travel", 20000, "2026-12-08"),
            ]:
                r = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "payee": payee,
                        "description": f"{cat} expense",
                        "category": cat,
                        "amount_minor": amt,
                        "expense_date": dt,
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                    },
                )
                assert r.status == 201, r.text()

            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month=2026-12", wait_until="networkidle")
            header = page.locator(".spending-header-card")
            expect(header).to_be_visible()

            # 1. Open multi-select category popover and check Groceries + Dining.
            cat_trigger = header.locator("button.spending-category-trigger")
            expect(cat_trigger).to_have_text("All categories")
            cat_trigger.click()
            popover = page.get_by_role("dialog", name="Filter by category")
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name=re.compile(r"Groceries")).check()
            popover.get_by_role("checkbox", name=re.compile(r"Dining")).check()
            page.keyboard.press("Escape")
            expect(popover).to_be_hidden()
            expect(cat_trigger).to_be_focused()

            # Outside click dismisses the popover.
            cat_trigger.click()
            expect(popover).to_be_visible()
            header.get_by_role("heading", name="Monthly Net Spending").click()
            expect(popover).to_be_hidden()

            # Combined total: Groceries ($40) + Dining ($25 + $50) = $115.00.
            expect(header.get_by_role("button", name=re.compile(r"2 categories"))).to_be_visible()
            net_card = page.locator(".spending-stat-card-net")
            expect(net_card).to_contain_text("$115.00")

            # Active filter chips render one pill per selected category.
            active_filters = header.get_by_role("group", name="Active spending filters")
            expect(active_filters.get_by_role("button", name="Remove Category Groceries filter")).to_be_visible()
            expect(active_filters.get_by_role("button", name="Remove Category Dining filter")).to_be_visible()

            # Capture desktop screenshot showing multi-select state.
            maybe_shot(page, shot_dir, "spending-multi-category-desktop.png", full_page=False)

            # 2. Export dialog lists both selected categories and sends repeated category= params.
            header.get_by_role("button", name="Export", exact=True).click()
            page.get_by_role("dialog", name="Export spending report").get_by_role("button", name="Export JSON").click()
            export_dialog = page.get_by_role("dialog", name="Export Spending JSON")
            expect(export_dialog).to_contain_text("Categories")
            expect(export_dialog).to_contain_text("Groceries, Dining")
            with page.expect_request(lambda req: "/spending/export" in req.url) as export_req_info:
                export_dialog.get_by_role("button", name="Download JSON").click()
            export_url = export_req_info.value.url
            assert "category=Groceries" in export_url and "category=Dining" in export_url, export_url
            expect(export_dialog).to_be_hidden()

            # 3. Reload persists repeated category= params.
            assert "category=Groceries" in page.url and "category=Dining" in page.url, page.url
            page.reload(wait_until="networkidle")
            expect(header.get_by_role("button", name=re.compile(r"2 categories"))).to_be_visible()
            expect(net_card).to_contain_text("$115.00")

            # 4. Clicking a Category Breakdown bar toggles it off (removes Groceries -> Dining only $75.00).
            cat_card = page.locator("article", has=page.get_by_role("heading", name="Category Breakdown"))
            cat_card.locator("button.spending-bar-btn", has_text="Groceries").click()
            expect(net_card).to_contain_text("$75.00")
            expect(header.get_by_role("button", name=re.compile(r"^Dining"))).to_be_visible()

            # 5. Re-enable Groceries via popover -> $115.00, remove Dining chip -> Groceries only ($40.00),
            #    then popover Clear resets to unfiltered ($350.00).
            cat_trigger.click()
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name=re.compile(r"Groceries")).check()
            page.keyboard.press("Escape")
            expect(popover).to_be_hidden()
            expect(net_card).to_contain_text("$115.00")

            active_filters.get_by_role("button", name="Remove Category Dining filter").click()
            expect(net_card).to_contain_text("$40.00")
            expect(active_filters.get_by_role("button", name="Remove Category Groceries filter")).to_be_visible()
            expect(active_filters.get_by_role("button", name="Remove Category Dining filter")).to_have_count(0)

            cat_trigger.click()
            expect(popover).to_be_visible()
            popover.get_by_role("button", name="Clear").click()
            expect(popover).to_be_hidden()
            expect(cat_trigger).to_have_text("All categories")
            expect(net_card).to_contain_text("$350.00")

            # 6. Clicking a Category Breakdown bar when unfiltered adds it to the selection.
            cat_card.locator("button.spending-bar-btn", has_text="Dining").click()
            expect(net_card).to_contain_text("$75.00")
            expect(active_filters.get_by_role("button", name="Remove Category Dining filter")).to_be_visible()

            ctx.close()

            # 6. Mobile 390x844 touch viewport check: zero horizontal overflow and >=44px tap targets.
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                has_touch=True,
                color_scheme="dark",
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            malex_btn = mpage.get_by_role("button", name=re.compile(r"^Alex\b"))
            expect(malex_btn).to_be_visible()
            malex_btn.click()
            mpage.wait_for_load_state("networkidle")

            mpage.goto(
                f"{base_url}/groups/{gid}/spending?period=month&month=2026-12&category=Groceries&category=Dining",
                wait_until="networkidle",
            )
            mheader = mpage.locator(".spending-header-card")
            expect(mheader).to_be_visible()
            mheader.locator("button.spending-category-trigger").click()
            mpopover = mpage.get_by_role("dialog", name="Filter by category")
            expect(mpopover).to_be_visible()

            clear_btn = mpopover.get_by_role("button", name="Clear")
            expect(clear_btn).to_be_visible()
            clear_box = clear_btn.bounding_box()
            assert clear_box is not None and clear_box["height"] >= 44, f"Clear height too small: {clear_box}"

            options = mpopover.locator(".spending-category-option")
            opt_count = options.count()
            assert opt_count >= 2, f"Expected >=2 category options, got {opt_count}"
            for i in range(opt_count):
                box = options.nth(i).bounding_box()
                assert box is not None and box["height"] >= 44, f"Option {i} height too small: {box}"

            overflow = mpage.evaluate("() => document.documentElement.scrollWidth - window.innerWidth")
            assert overflow <= 0, f"Mobile horizontal overflow: {overflow}px"

            maybe_shot(mpage, shot_dir, "spending-multi-category-mobile.png", full_page=False)
            mctx.close()
            browser.close()

        assert not console_errors, f"Console errors: {console_errors}"
        assert not page_errors, f"Page errors: {page_errors}"


if __name__ == "__main__":
    run()
