#!/usr/bin/env python3
"""Playwright E2E tests for multi-select Spending tag filters with combinable No tag."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_multitag_",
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
                    "name": "Multi-Tag E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            expenses = [
                ("Market Co", "Weekly food", 6000, "2026-12-03", "Groceries", ["weekly", "food"]),
                ("Bistro", "Dinner out", 4000, "2026-12-06", "Dining", ["date-night"]),
                ("Metro", "Train pass", 2500, "2026-12-09", "Transport", []),
                ("City Power", "Electric bill", 5000, "2026-12-12", "Utilities", ["bills"]),
            ]
            for payee, desc, amt, dt, cat, tags in expenses:
                r = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "payee": payee,
                        "description": desc,
                        "category": cat,
                        "amount_minor": amt,
                        "expense_date": dt,
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "tags": tags,
                    },
                )
                assert r.status == 201, r.text()

            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month=2026-12", wait_until="networkidle")
            header = page.locator(".spending-header-card")
            net_card = page.locator(".spending-stat-card-net")
            expect(header).to_be_visible()
            expect(net_card).to_contain_text("$175.00")

            # 1. Check #weekly + #food (same multi-tagged expense -> counted ONCE: $60.00) + No tag ($25.00) = $85.00.
            tag_trigger = header.locator("button.spending-tag-trigger")
            expect(tag_trigger).to_have_text("All tags")
            tag_trigger.click()
            popover = page.get_by_role("dialog", name="Filter by tag")
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name="#weekly").check()
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name="#food").check()
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name="No tag").check()
            expect(popover).to_be_visible()
            page.keyboard.press("Escape")
            expect(popover).to_be_hidden()
            expect(tag_trigger).to_be_focused()

            expect(header.get_by_role("button", name=re.compile(r"3 tags"))).to_be_visible()
            expect(net_card).to_contain_text("$85.00")

            active_filters = header.get_by_role("group", name="Active spending filters")
            expect(active_filters.get_by_role("button", name="Remove Tag #weekly filter")).to_be_visible()
            expect(active_filters.get_by_role("button", name="Remove Tag #food filter")).to_be_visible()
            expect(active_filters.get_by_role("button", name="Remove No tag filter")).to_be_visible()
            maybe_shot(page, shot_dir, "spending-multi-tag-desktop.png", full_page=False)

            # 2. Reload persists repeated tag= params and untagged=true independently.
            assert "tag=weekly" in page.url and "tag=food" in page.url and "untagged=true" in page.url, page.url
            page.reload(wait_until="networkidle")
            expect(header.get_by_role("button", name=re.compile(r"3 tags"))).to_be_visible()
            expect(net_card).to_contain_text("$85.00")

            # 3. Export dialog displays combined tags + No tag and sends repeated tag= + untagged=true.
            header.get_by_role("button", name="Export", exact=True).click()
            page.get_by_role("dialog", name="Export spending report").get_by_role("button", name="Export JSON").click()
            export_dialog = page.get_by_role("dialog", name="Export Spending JSON")
            expect(export_dialog).to_contain_text("#weekly, #food, No tag")
            with page.expect_request(lambda req: "/spending/export" in req.url) as export_req_info:
                export_dialog.get_by_role("button", name="Download JSON").click()
            export_url = export_req_info.value.url
            assert "tag=weekly" in export_url and "tag=food" in export_url and "untagged=true" in export_url, export_url
            expect(export_dialog).to_be_hidden()

            # 4. Dismiss individual pills independently.
            active_filters.get_by_role("button", name="Remove Tag #food filter").click()
            expect(active_filters.get_by_role("button", name="Remove Tag #food filter")).to_have_count(0)
            expect(page).not_to_have_url(re.compile(r"tag=food\b"))
            expect(net_card).to_contain_text("$85.00")
            active_filters.get_by_role("button", name="Remove No tag filter").click()
            expect(net_card).to_contain_text("$60.00")

            # 5. Dismiss #weekly to show all tags in Tag Breakdown, click #date-night bar ($40.00),
            #    then add #weekly via popover via OR union ($100.00) and verify both bars aria-pressed.
            active_filters.get_by_role("button", name="Remove Tag #weekly filter").click()
            expect(net_card).to_contain_text("$175.00")
            tag_card = page.locator("article", has=page.get_by_role("heading", name="Tag Breakdown"))
            tag_card.locator("button.spending-bar-btn", has_text="#date-night").click()
            expect(net_card).to_contain_text("$40.00")
            tag_trigger.click()
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name="#weekly").check()
            expect(net_card).to_contain_text("$100.00")
            expect(header.get_by_role("button", name=re.compile(r"2 tags"))).to_be_visible()
            expect(tag_card.locator("button.spending-bar-btn", has_text="#weekly")).to_have_attribute("aria-pressed", "true")
            expect(tag_card.locator("button.spending-bar-btn", has_text="#date-night")).to_have_attribute("aria-pressed", "true")
            page.keyboard.press("Escape")
            expect(popover).to_be_hidden()

            # 6. Popover Clear resets both tags and untagged atomically and restores trigger focus.
            tag_trigger.click()
            expect(popover).to_be_visible()
            popover.get_by_role("checkbox", name="No tag").check()
            expect(net_card).to_contain_text("$125.00")
            popover.get_by_role("button", name="Clear").click()
            expect(popover).to_be_hidden()
            expect(tag_trigger).to_be_focused()
            expect(tag_trigger).to_have_text("All tags")
            expect(net_card).to_contain_text("$175.00")

            ctx.close()

            # 7. Mobile 390x844 touch viewport check: zero horizontal overflow and >=44px options.
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                has_touch=True,
                color_scheme="dark",
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name=re.compile(r"^Alex\b")).click()
            mpage.wait_for_load_state("networkidle")

            mpage.goto(
                f"{base_url}/groups/{gid}/spending?period=month&month=2026-12&tag=weekly&untagged=true",
                wait_until="networkidle",
            )
            mheader = mpage.locator(".spending-header-card")
            expect(mheader).to_be_visible()
            mheader.locator("button.spending-tag-trigger").click()
            mpopover = mpage.get_by_role("dialog", name="Filter by tag")
            expect(mpopover).to_be_visible()

            clear_box = mpopover.get_by_role("button", name="Clear").bounding_box()
            assert clear_box is not None and clear_box["height"] >= 43.5, f"Clear height too small: {clear_box}"
            options = mpopover.locator(".spending-category-option")
            assert options.count() >= 3
            for i in range(options.count()):
                box = options.nth(i).bounding_box()
                assert box is not None and box["height"] >= 43.5, f"Option {i} height too small: {box}"

            overflow = mpage.evaluate("() => document.documentElement.scrollWidth - window.innerWidth")
            assert overflow <= 0, f"Mobile horizontal overflow: {overflow}px"
            maybe_shot(mpage, shot_dir, "spending-multi-tag-mobile.png", full_page=False)
            mctx.close()
            browser.close()

        assert not console_errors, f"Console errors: {console_errors}"
        assert not page_errors, f"Page errors: {page_errors}"


if __name__ == "__main__":
    run()
