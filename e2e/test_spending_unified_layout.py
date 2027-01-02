#!/usr/bin/env python3
"""Playwright E2E tests for unified Spending header bar, card reordering, lazy collapsed Matching Expenses, and pagination (#558)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_unified_",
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

            dev_users_resp = page.request.get(f"{base_url}/api/auth/dev-users")
            assert dev_users_resp.ok, dev_users_resp.text()
            dev_users = dev_users_resp.json()["users"]
            alex = next(u for u in dev_users if u["name"].startswith("Alex"))
            sam = next(u for u in dev_users if u["name"].startswith("Sam"))

            grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={
                    "name": "Unified Toolbar E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            # Seed 23 expenses in 2026-12 across categories/tags/merchants so pagination triggers (20 + 3).
            categories = ["Groceries", "Dining", "Utilities", "Transport"]
            tags_pool = [["weekly"], ["date-night"], ["bills"], []]
            for idx in range(1, 24):
                day = ((idx - 1) % 28) + 1
                cat = categories[(idx - 1) % len(categories)]
                tags = tags_pool[(idx - 1) % len(tags_pool)]
                r = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "payee": f"Merchant {(idx - 1) % 3 + 1}",
                        "description": f"Expense #{idx:02d}",
                        "amount_minor": 1000 + idx * 100,
                        "expense_date": f"2026-12-{day:02d}",
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "category": cat,
                        "tags": tags,
                    },
                )
                assert r.status == 201, r.text()

            include_items_requests: list[str] = []

            def track_spending_requests(req) -> None:
                if f"/api/groups/{gid}/spending?" in req.url and "include_items=true" in req.url:
                    include_items_requests.append(req.url)

            page.on("request", track_spending_requests)

            # 1. Load default unfiltered Monthly view in Periods mode.
            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month=2026-12", wait_until="networkidle")

            # Verify unified header houses all controls (and no separate Filter Breakdown card exists).
            header = page.locator(".spending-header-card")
            expect(header).to_be_visible()
            expect(page.locator(".spending-filters-card")).to_have_count(0)
            expect(header.get_by_role("group", name="Spending scope").get_by_role("button", name="Group")).to_be_visible()
            expect(header.get_by_role("group", name="Spending scope").get_by_role("button", name="My Share")).to_be_visible()
            expect(header.get_by_role("button", name="Shared only")).to_be_visible()
            expect(header.get_by_role("button", name="Involving me")).to_be_visible()
            expect(header.get_by_role("button", name="All categories")).to_be_visible()
            expect(header.get_by_role("button", name="All tags")).to_be_visible()
            expect(header.get_by_role("button", name="Export", exact=True)).to_be_visible()

            # Verify Category Breakdown renders above Daily Activity calendar heatmap.
            cat_card = page.locator("article", has=page.get_by_role("heading", name="Category Breakdown"))
            cal_card = page.get_by_role("article", name="Daily Activity")
            matching_card = page.get_by_role("article", name="Matching Expenses & Refunds")
            expect(cat_card).to_be_visible()
            expect(cal_card).to_be_visible()
            expect(matching_card).to_be_visible()

            cat_box = cat_card.bounding_box()
            cal_box = cal_card.bounding_box()
            match_box = matching_card.bounding_box()
            assert cat_box and cal_box and match_box
            assert cat_box["y"] < cal_box["y"], (
                f"Expected Category Breakdown ({cat_box['y']}) above Daily Activity ({cal_box['y']})"
            )
            assert cal_box["y"] < match_box["y"], (
                f"Expected Daily Activity ({cal_box['y']}) above collapsed Matching Expenses ({match_box['y']})"
            )

            # Matching Expenses starts collapsed at the bottom (no dangling aria-controls) and MUST NOT fetch include_items=true yet.
            show_btn = matching_card.get_by_role("button", name="Expand Matching Expenses & Refunds")
            expect(show_btn).to_have_attribute("aria-expanded", "false")
            assert show_btn.get_attribute("aria-controls") is None, (
                "Collapsed toggle button must not expose a dangling aria-controls IDREF"
            )
            expect(matching_card.locator(".spending-match-list")).to_have_count(0)
            assert len(include_items_requests) == 0, (
                f"Expected zero include_items=true requests while collapsed, got: {include_items_requests}"
            )

            maybe_shot(page, shot_dir, "spending-unified-desktop.png", full_page=True)

            # 2. Expand bottom Matching Expenses -> lazily fetches items once and paginates 23 items (20 + 3).
            with page.expect_response(
                lambda r: f"/api/groups/{gid}/spending?" in r.url
                and "include_items=true" in r.url
                and r.status == 200
            ):
                show_btn.click()

            hide_btn = matching_card.get_by_role("button", name="Collapse Matching Expenses & Refunds")
            expect(hide_btn).to_have_attribute("aria-expanded", "true")
            expect(hide_btn).to_be_focused()
            expect(matching_card.locator("article.spending-match-card")).to_have_count(20)
            pager = matching_card.get_by_role("navigation", name="Matching expenses pagination")
            expect(pager).to_be_visible()
            expect(pager).to_contain_text("Showing 1–20 of 23")
            expect(pager).to_contain_text("Page 1 of 2")
            expect(pager.get_by_role("button", name="Previous")).to_be_disabled()
            next_btn = pager.get_by_role("button", name="Next")
            expect(next_btn).to_be_enabled()

            maybe_shot(page, shot_dir, "spending-unified-expanded-paginated.png", full_page=True)

            next_btn.click()
            expect(matching_card.locator("article.spending-match-card")).to_have_count(3)
            expect(pager).to_contain_text("Showing 21–23 of 23")
            expect(pager).to_contain_text("Page 2 of 2")
            expect(next_btn).to_be_disabled()
            pager.get_by_role("button", name="Previous").click()
            expect(matching_card.locator("article.spending-match-card")).to_have_count(20)
            expect(pager).to_contain_text("Showing 1–20 of 23")

            # Collapsing & re-expanding on same filters reuses cached items (no duplicate fetch) and preserves focus.
            fetch_count_before_toggle = len(include_items_requests)
            hide_btn.click()
            expand_again_btn = matching_card.get_by_role("button", name="Expand Matching Expenses & Refunds")
            expect(expand_again_btn).to_have_attribute("aria-expanded", "false")
            expect(expand_again_btn).to_be_focused()
            expand_again_btn.click()
            expect(matching_card.locator("article.spending-match-card")).to_have_count(20)
            assert len(include_items_requests) == fetch_count_before_toggle, (
                "Re-expanding cached items should not issue a duplicate include_items=true request"
            )

            # Switching scope (Group -> My Share) while expanded collapses the bottom card again.
            scope_group = header.get_by_role("group", name="Spending scope")
            scope_group.get_by_role("button", name="My Share").click()
            expect(
                matching_card.get_by_role("button", name="Expand Matching Expenses & Refunds")
            ).to_have_attribute("aria-expanded", "false")
            scope_group.get_by_role("button", name="Group").click()
            expect(
                matching_card.get_by_role("button", name="Expand Matching Expenses & Refunds")
            ).to_have_attribute("aria-expanded", "false")

            # Expand again and advance to page 2, then filter to Groceries to verify reset & matching items.
            matching_card.get_by_role("button", name="Expand Matching Expenses & Refunds").click()
            expect(matching_card.locator("article.spending-match-card")).to_have_count(20)
            pager.get_by_role("button", name="Next").click()
            expect(pager).to_contain_text("Page 2 of 2")

            # 3. Selecting a Category filter auto-expands Matching Expenses near the top (above Category Breakdown),
            # resets pagination (6 Groceries items <= 20, so pager hides), and displays dismissible active filter chips.
            cat_trigger = header.get_by_role("button", name="All categories")
            cat_trigger.click()
            cat_popover = page.get_by_role("dialog", name="Filter by category")
            expect(cat_popover).to_be_visible()
            cat_popover.get_by_role("checkbox", name=re.compile(r"Groceries")).check()
            page.keyboard.press("Escape")
            expect(cat_popover).to_be_hidden()
            expect(matching_card).to_be_visible()
            expect(matching_card.locator("article.spending-match-card")).to_have_count(6)
            expect(matching_card.get_by_role("navigation", name="Matching expenses pagination")).to_have_count(0)
            expect(matching_card).to_contain_text("Expense #01")
            active_filters = header.get_by_role("group", name="Active spending filters")
            expect(active_filters).to_be_visible()
            cat_pill = active_filters.get_by_role("button", name="Remove Category Groceries filter")
            expect(cat_pill).to_be_visible()

            top_match_box = matching_card.bounding_box()
            reordered_cat_box = cat_card.bounding_box()
            assert top_match_box and reordered_cat_box
            assert top_match_box["y"] < reordered_cat_box["y"], (
                f"Expected filtered Matching Expenses ({top_match_box['y']}) above Category Breakdown ({reordered_cat_box['y']})"
            )

            # Verify Tags popover Escape closes popover and restores focus to All tags trigger.
            tag_trigger = header.get_by_role("button", name="All tags")
            tag_trigger.click()
            tag_popover = page.get_by_role("dialog", name="Filter by tag")
            expect(tag_popover).to_be_visible()
            page.keyboard.press("Escape")
            expect(tag_popover).to_be_hidden()
            expect(tag_trigger).to_be_focused()

            # Select #weekly -> close popover -> dismiss tag chip -> dismiss category chip.
            tag_trigger.click()
            expect(tag_popover).to_be_visible()
            tag_popover.get_by_role("checkbox", name="#weekly").check()
            page.keyboard.press("Escape")
            expect(tag_popover).to_be_hidden()
            expect(active_filters.get_by_role("button", name="Remove Tag #weekly filter")).to_be_visible()
            active_filters.get_by_role("button", name="Remove Tag #weekly filter").click()
            expect(active_filters.get_by_role("button", name="Remove Tag #weekly filter")).to_have_count(0)
            cat_pill.click()
            expect(active_filters).to_have_count(0)

            # Verify Export CSV/JSON dialog Escape returns focus to the Export trigger.
            export_trigger = header.get_by_role("button", name="Export", exact=True)
            export_trigger.click()
            export_menu = page.get_by_role("dialog", name="Export spending report")
            expect(export_menu).to_be_visible()
            export_menu.get_by_role("button", name="Export CSV").click()
            export_csv_dialog = page.get_by_role("dialog", name="Export Spending CSV")
            expect(export_csv_dialog).to_be_visible()
            page.keyboard.press("Escape")
            expect(export_csv_dialog).to_be_hidden()
            expect(export_trigger).to_be_focused()

            # 4. No Periods | Tags view mode toggle exists; legacy ?view=tags&tag=weekly redirects to All-Time with tag filter active.
            expect(header.get_by_role("group", name="Spending view mode")).to_have_count(0)
            maybe_shot(page, shot_dir, "spending-no-tags-header.png", full_page=False)
            page.goto(f"{base_url}/groups/{gid}/spending?view=tags&tag=weekly", wait_until="networkidle")
            expect(page).to_have_url(re.compile(r"period=all_time"))
            expect(page).to_have_url(re.compile(r"tag=weekly"))
            expect(page).not_to_have_url(re.compile(r"view=tags"))
            expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
            expect(
                header.get_by_role("group", name="Spending period").get_by_role("button", name="All-Time")
            ).to_have_attribute("aria-pressed", "true")
            expect(
                header.get_by_role("group", name="Active spending filters").get_by_role(
                    "button", name="Remove Tag #weekly filter"
                )
            ).to_be_visible()
            expect(page.locator(".spending-filters-card")).to_have_count(0)
            expect(header.get_by_role("group", name="Spending scope")).to_be_visible()
            expect(header.get_by_role("button", name="Shared only")).to_be_visible()

            ctx.close()

            # 5. Mobile viewport (390x844, has_touch=True): zero horizontal overflow & >= 44px touch targets.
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

            mpage.goto(f"{base_url}/groups/{gid}/spending?period=month&month=2026-12", wait_until="networkidle")
            mheader = mpage.locator(".spending-header-card")
            expect(mheader).to_be_visible()
            doc_overflow = mpage.evaluate(
                "document.documentElement.scrollWidth - document.documentElement.clientWidth"
            )
            assert doc_overflow <= 1, f"Unexpected mobile horizontal overflow: {doc_overflow}px"

            # Verify >= 44px touch targets on key unified controls & bottom disclosure toggle.
            heights = mpage.evaluate(
                """() => {
                    const selectors = [
                        '.spending-header-card .spending-toggle-pill',
                        '.spending-header-card .spending-category-trigger',
                        '.spending-header-card .spending-tag-trigger',
                        '.spending-header-card .spending-export-trigger',
                        '[data-spending-card-id="matching"] .spending-collapse-btn',
                    ];
                    return selectors.flatMap((sel) =>
                        Array.from(document.querySelectorAll(sel)).map((el) => ({
                            sel,
                            text: el.textContent?.trim(),
                            height: Math.round(el.getBoundingClientRect().height * 10) / 10,
                        }))
                    );
                }"""
            )
            assert heights, "Expected mobile touch target controls to exist"
            too_small = [h for h in heights if h["height"] < 44.0]
            assert not too_small, f"Controls below 44px coarse-pointer touch target: {too_small}"

            maybe_shot(mpage, shot_dir, "spending-unified-mobile.png", full_page=False)
            mctx.close()
            browser.close()

        assert not console_errors, f"console errors: {console_errors}"
        assert not page_errors, f"page errors: {page_errors}"


if __name__ == "__main__":
    run()
