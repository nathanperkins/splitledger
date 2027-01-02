#!/usr/bin/env python3
"""Playwright E2E tests for local collapsing and reordering of Spending dashboard cards (#563)."""

from __future__ import annotations

import re

from playwright.sync_api import Locator, Page, expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def wait_for_animations(page: Page) -> None:
    page.wait_for_function("() => document.getAnimations({ subtree: true }).length === 0")


def get_ordered_card_ids(page: Page) -> list[str]:
    return page.evaluate(
        """() => Array.from(document.querySelectorAll('[data-spending-card-id]'))
            .map((el) => el.getAttribute('data-spending-card-id') || '')"""
    )


def drag_card_to_target(page: Page, handle: Locator, target: Locator, *, cancel: bool = False) -> None:
    handle.scroll_into_view_if_needed()
    target.scroll_into_view_if_needed()
    wait_for_animations(page)
    hbox = handle.bounding_box()
    tbox = target.bounding_box()
    assert hbox and tbox, "Expected drag handle and target bounding boxes"
    start_x = hbox["x"] + hbox["width"] / 2
    start_y = hbox["y"] + hbox["height"] / 2
    end_x = tbox["x"] + tbox["width"] / 2
    end_y = tbox["y"] + tbox["height"] * 0.85

    page.mouse.move(start_x, start_y)
    page.mouse.down()
    page.mouse.move(end_x, end_y, steps=8)

    # Drop indicator must appear when hovering past another card's midpoint.
    expect(page.locator('.spending-customizable-list[data-drop="true"]')).to_have_count(1)

    if cancel:
        page.keyboard.press("Escape")
        expect(page.locator('.spending-customizable-list[data-drop="true"]')).to_have_count(0)
        page.mouse.up()
    else:
        page.mouse.up()

    wait_for_animations(page)


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_card_layout_",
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
                    "name": "Card Layout E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            # Seed expenses in 2026-12 so categories, tags, slices, trends, calendar, and matching all render.
            expenses = [
                ("Market Co", "Groceries run", 6400, "2026-12-03", "Groceries", ["weekly"]),
                ("Bistro Verde", "Dinner out", 8200, "2026-12-08", "Dining", ["date-night"]),
                ("City Power", "Electric bill", 5500, "2026-12-12", "Utilities", ["bills"]),
                ("Metro Pass", "Train card", 3200, "2026-12-18", "Transport", ["commute"]),
            ]
            for payee, desc, amount, exp_date, cat, tags in expenses:
                r = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "payee": payee,
                        "description": desc,
                        "amount_minor": amount,
                        "expense_date": exp_date,
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "category": cat,
                        "tags": tags,
                    },
                )
                assert r.status == 201, r.text()

            page.goto(
                f"{base_url}/groups/{gid}/spending?period=month&month=2026-12",
                wait_until="networkidle",
            )
            wait_for_animations(page)

            header = page.locator(".spending-header-card")
            expect(header).to_be_visible()
            customize_btn = header.get_by_role("button", name="Customize", exact=True)
            expect(customize_btn).to_be_visible()
            expect(customize_btn).to_have_attribute("aria-pressed", "false")
            expect(header.get_by_role("button", name="Reset layout")).to_have_count(0)

            # Single unified header per expanded card (no duplicate .spending-section-bar strip).
            expect(page.locator(".spending-section-bar")).to_have_count(0)

            cat_wrap = page.locator('[data-spending-card-id="category_breakdown"]')
            tag_wrap = page.locator('[data-spending-card-id="tag_breakdown"]')
            trends_wrap = page.locator('[data-spending-card-id="trends"]')
            expect(cat_wrap).to_be_visible()
            expect(tag_wrap).to_be_visible()
            expect(trends_wrap).to_be_visible()

            # Expanded desktop screenshot showing single unified headers.
            maybe_shot(page, shot_dir, "spending-layout-expanded-desktop.png", full_page=True)

            # Default order: Category Breakdown above Tag Breakdown.
            cat_box = cat_wrap.bounding_box()
            tag_box = tag_wrap.bounding_box()
            assert cat_box and tag_box and cat_box["y"] < tag_box["y"]

            # 1. Collapse Category Breakdown -> keeps focus -> persists across reload -> expands back cleanly.
            collapse_cat_btn = cat_wrap.locator("[data-spending-collapse-btn]")
            expect(collapse_cat_btn).to_have_attribute("aria-expanded", "true")
            assert collapse_cat_btn.get_attribute("aria-controls") is not None
            collapse_cat_btn.focus()
            collapse_cat_btn.click()

            expand_cat_btn = cat_wrap.locator("[data-spending-collapse-btn]")
            expect(expand_cat_btn).to_have_attribute("aria-expanded", "false")
            expect(expand_cat_btn).to_be_focused()
            assert expand_cat_btn.get_attribute("aria-controls") is None
            expect(cat_wrap.locator(".spending-tag-list")).to_have_count(0)
            expect(header.get_by_role("button", name="Reset layout")).to_be_visible()

            # Collapse Trends as well for a clean collapsed screenshot.
            trends_collapse_btn = trends_wrap.locator("[data-spending-collapse-btn]")
            trends_collapse_btn.click()
            expect(trends_wrap.locator("[data-spending-collapse-btn]")).to_have_attribute(
                "aria-expanded", "false"
            )
            expect(trends_wrap.locator("[data-spending-collapse-btn]")).to_be_focused()
            maybe_shot(page, shot_dir, "spending-layout-collapsed-desktop.png", full_page=True)

            # Reload confirms collapsed state persists in localStorage.
            page.reload(wait_until="networkidle")
            cat_wrap = page.locator('[data-spending-card-id="category_breakdown"]')
            trends_wrap = page.locator('[data-spending-card-id="trends"]')
            expect(cat_wrap.get_by_role("button", name="Expand Category Breakdown")).to_be_visible()
            expect(trends_wrap.get_by_role("button", name="Expand Spending Trends")).to_be_visible()

            # Expand both back cleanly and verify keyboard focus remains on the toggle button.
            cat_wrap.locator("[data-spending-collapse-btn]").click()
            expect(cat_wrap.locator("[data-spending-collapse-btn]")).to_have_attribute(
                "aria-expanded", "true"
            )
            expect(cat_wrap.locator("[data-spending-collapse-btn]")).to_be_focused()
            trends_wrap.locator("[data-spending-collapse-btn]").click()
            expect(trends_wrap.locator("[data-spending-collapse-btn]")).to_have_attribute(
                "aria-expanded", "true"
            )
            expect(trends_wrap.locator("[data-spending-collapse-btn]")).to_be_focused()
            expect(cat_wrap.locator(".spending-tag-list")).to_be_visible()
            expect(header.get_by_role("button", name="Reset layout")).to_have_count(0)

            # Matching Expenses uses the same unified collapse bar, preserves focus, and does not trigger Reset layout.
            match_wrap = page.locator('[data-spending-card-id="matching"]')
            expect(match_wrap.locator(".spending-section-collapsed")).to_be_visible()
            match_btn = match_wrap.locator("[data-spending-collapse-btn]")
            expect(match_btn).to_have_attribute("aria-expanded", "false")
            assert match_btn.get_attribute("aria-controls") is None
            match_btn.click()
            match_btn = match_wrap.locator("[data-spending-collapse-btn]")
            expect(match_btn).to_have_attribute("aria-expanded", "true")
            expect(match_btn).to_be_focused()
            expect(header.get_by_role("button", name="Reset layout")).to_have_count(0)
            match_btn.click()
            match_btn = match_wrap.locator("[data-spending-collapse-btn]")
            expect(match_btn).to_have_attribute("aria-expanded", "false")
            expect(match_btn).to_be_focused()
            expect(header.get_by_role("button", name="Reset layout")).to_have_count(0)

            # 2. Customize mode: move Tag Breakdown up above Category Breakdown.
            customize_btn.click()
            expect(customize_btn).to_have_attribute("aria-pressed", "true")
            expect(page.locator(".spending-section-bar")).to_have_count(0)

            tag_wrap = page.locator('[data-spending-card-id="tag_breakdown"]')
            move_tag_up = tag_wrap.get_by_role("button", name="Move Tag Breakdown up")
            expect(move_tag_up).to_be_visible()
            move_tag_up.click()

            live_region = page.locator(
                'section[aria-labelledby="spending-heading"] [aria-live="polite"]'
            )
            expect(live_region).to_contain_text(
                re.compile(r"Moved Tag Breakdown up to position \d+ of \d+")
            )

            wait_for_animations(page)
            order_after_btn = get_ordered_card_ids(page)
            assert order_after_btn.index("tag_breakdown") < order_after_btn.index(
                "category_breakdown"
            )
            cat_after = page.locator('[data-spending-card-id="category_breakdown"]').bounding_box()
            tag_after = page.locator('[data-spending-card-id="tag_breakdown"]').bounding_box()
            assert cat_after and tag_after
            assert tag_after["y"] < cat_after["y"]

            # First visible card's Move up is disabled; last visible card's Move down is disabled.
            visible_cards = page.locator("[data-spending-card-id]")
            count = visible_cards.count()
            assert count >= 5, f"Expected at least 5 visible cards, got {count}"
            expect(visible_cards.nth(0).locator('button[data-move-dir="up"]')).to_be_disabled()
            expect(visible_cards.nth(count - 1).locator('button[data-move-dir="down"]')).to_be_disabled()

            # Moving the second visible card up hits the top boundary and shifts focus to Move down.
            second_card_id = visible_cards.nth(1).get_attribute("data-spending-card-id")
            assert second_card_id
            visible_cards.nth(1).locator('button[data-move-dir="up"]').click()
            wait_for_animations(page)
            moved_top = page.locator(f'[data-spending-card-id="{second_card_id}"]')
            expect(moved_top.locator('button[data-move-dir="up"]')).to_be_disabled()
            expect(moved_top.locator('button[data-move-dir="down"]')).to_be_focused()

            maybe_shot(page, shot_dir, "spending-layout-customized-desktop.png", full_page=True)

            # 3. Pointer drag-and-drop reorder & Escape cancel (collapse top 3 so all sit in viewport).
            top_ids = get_ordered_card_ids(page)[:3]
            for cid in top_ids:
                page.locator(f'[data-spending-card-id="{cid}"] [data-spending-collapse-btn]').click()
            wait_for_animations(page)

            order_before_drag = get_ordered_card_ids(page)
            first_handle = page.locator(
                f'[data-spending-card-id="{order_before_drag[0]}"] .spending-drag-handle'
            )
            third_card = page.locator(f'[data-spending-card-id="{order_before_drag[2]}"]')

            # Escape cancels drag and leaves order untouched.
            drag_card_to_target(page, first_handle, third_card, cancel=True)
            assert get_ordered_card_ids(page) == order_before_drag, (
                "Expected Escape cancel to keep card order unchanged"
            )

            # Dropping below the third card moves the first card past it.
            drag_card_to_target(page, first_handle, third_card, cancel=False)
            order_after_drag = get_ordered_card_ids(page)
            assert order_after_drag[0] == order_before_drag[1]
            assert order_after_drag[2] == order_before_drag[0], (
                f"Expected dragged card {order_before_drag[0]} at index 2, got {order_after_drag[:4]}"
            )

            # Reload persists drag-reordered cards.
            page.reload(wait_until="networkidle")
            wait_for_animations(page)
            assert get_ordered_card_ids(page) == order_after_drag

            # 4. Reset layout restores default order, hides Reset layout, and focuses Customize.
            reset_btn = page.get_by_role("button", name="Reset layout")
            reset_btn.focus()
            reset_btn.click()
            expect(page.get_by_role("button", name="Reset layout")).to_have_count(0)
            expect(customize_btn).to_be_focused()
            wait_for_animations(page)
            cat_reset = page.locator('[data-spending-card-id="category_breakdown"]').bounding_box()
            tag_reset = page.locator('[data-spending-card-id="tag_breakdown"]').bounding_box()
            assert cat_reset and tag_reset and cat_reset["y"] < tag_reset["y"]

            page.reload(wait_until="networkidle")
            wait_for_animations(page)
            cat_final = page.locator('[data-spending-card-id="category_breakdown"]').bounding_box()
            tag_final = page.locator('[data-spending-card-id="tag_breakdown"]').bounding_box()
            assert cat_final and tag_final and cat_final["y"] < tag_final["y"]

            # 5. Filtered drill-down Matching Expenses still auto-expands ABOVE the customizable list.
            page.locator(".spending-header-card button.spending-category-trigger").click()
            cat_popover = page.get_by_role("dialog", name="Filter by category")
            expect(cat_popover).to_be_visible()
            cat_popover.get_by_role("checkbox", name=re.compile(r"Groceries")).check()
            page.keyboard.press("Escape")
            expect(cat_popover).to_be_hidden()
            matching_card = page.get_by_role("article", name="Matching Expenses & Refunds")
            expect(matching_card).to_be_visible()
            list_box = page.locator(".spending-customizable-list").bounding_box()
            match_box = matching_card.bounding_box()
            assert list_box and match_box and match_box["y"] < list_box["y"]

            # 6. Controls card collapses to compact bar (with filter count & heading), exits Customize, persists, and restores focus.
            page.locator(".spending-header-card button.spending-customize-btn").click()
            expect(page.locator(".spending-customizable-list.is-customizing")).to_have_count(1)
            ctrl_btn = page.locator("[data-spending-controls-collapse-btn]")
            expect(ctrl_btn).to_have_attribute("aria-expanded", "true")
            assert ctrl_btn.get_attribute("aria-controls") is not None
            ctrl_btn.click()
            ctrl_btn = page.locator("[data-spending-controls-collapse-btn]")
            expect(ctrl_btn).to_have_attribute("aria-expanded", "false")
            expect(ctrl_btn).to_be_focused()
            assert ctrl_btn.get_attribute("aria-controls") is None
            expect(page.locator(".spending-customizable-list.is-customizing")).to_have_count(0)
            expect(page.locator("#spending-heading")).to_be_visible()
            expect(page.locator(".spending-header-card")).to_contain_text("December 2026 · Group · 1 filter")
            expect(page.locator(".spending-period-toolbar")).to_have_count(0)
            page.reload(wait_until="networkidle")
            expect(page.locator("[data-spending-controls-collapse-btn]")).to_have_attribute(
                "aria-expanded", "false"
            )
            page.locator("[data-spending-controls-collapse-btn]").click()
            ctrl_btn = page.locator("[data-spending-controls-collapse-btn]")
            expect(ctrl_btn).to_have_attribute("aria-expanded", "true")
            expect(ctrl_btn).to_be_focused()
            expect(page.locator(".spending-period-toolbar")).to_be_visible()

            ctx.close()

            # 6. Mobile viewport (390x844, has_touch=True): clean KPI->card gap, zero overflow, >= 44px touch targets.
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
            wait_for_animations(mpage)
            mheader = mpage.locator(".spending-header-card")
            expect(mheader).to_be_visible()
            mkpi = mpage.locator(".spending-stat-grid")
            expect(mkpi).to_be_visible()
            mfirst = mpage.locator("[data-spending-card-id]").nth(0)
            mkpi.scroll_into_view_if_needed()
            mkpi_box = mkpi.bounding_box()
            mfirst_box = mfirst.bounding_box()
            assert mkpi_box and mfirst_box
            assert mkpi_box["y"] + mkpi_box["height"] < mfirst_box["y"], (
                f"Expected clean gap between KPI grid ({mkpi_box['y'] + mkpi_box['height']}) and first card ({mfirst_box['y']})"
            )
            maybe_shot(mpage, shot_dir, "spending-layout-mobile-top.png", full_page=False)

            mmatch = mpage.locator('[data-spending-card-id="matching"] .spending-section-collapsed')
            mmatch.scroll_into_view_if_needed()
            mmatch_box = mmatch.bounding_box()
            mtitle_box = mmatch.locator(".spending-section-collapsed-title").bounding_box()
            mchev_box = mmatch.locator("[data-spending-collapse-btn]").bounding_box()
            assert mmatch_box and mtitle_box and mchev_box
            assert mchev_box["x"] > mtitle_box["x"] + mtitle_box["width"] - 2, (
                f"Expected chevron to right of title on mobile: title={mtitle_box}, chevron={mchev_box}"
            )
            assert abs((mchev_box["y"] + mchev_box["height"] / 2) - (mmatch_box["y"] + mmatch_box["height"] / 2)) < 8, (
                f"Expected chevron vertically centered on same row on mobile: bar={mmatch_box}, chevron={mchev_box}"
            )

            mheader.get_by_role("button", name="Customize", exact=True).click()
            mpage.locator(
                '[data-spending-card-id="category_breakdown"] [data-spending-collapse-btn]'
            ).click()
            mpage.locator('[data-spending-card-id="tag_breakdown"] button[data-move-dir="up"]').click()
            wait_for_animations(mpage)

            # Verify zero horizontal overflow and clean KPI->first-card gap after reorder.
            doc_overflow = mpage.evaluate(
                "document.documentElement.scrollWidth - document.documentElement.clientWidth"
            )
            assert doc_overflow <= 1, f"Unexpected mobile horizontal overflow: {doc_overflow}px"

            mkpi.scroll_into_view_if_needed()
            mkpi_after = mkpi.bounding_box()
            mfirst_after = mpage.locator("[data-spending-card-id]").nth(0).bounding_box()
            assert mkpi_after and mfirst_after
            assert mkpi_after["y"] + mkpi_after["height"] < mfirst_after["y"], (
                f"Expected clean gap after mobile reorder: KPI bottom {mkpi_after['y'] + mkpi_after['height']} vs first card {mfirst_after['y']}"
            )

            sizes = mpage.evaluate(
                """() => {
                    const selectors = [
                        '.spending-customize-btn',
                        '.spending-reset-layout-btn',
                        '.spending-collapse-btn',
                        '[data-spending-controls-collapse-btn]',
                        '.spending-drag-handle',
                        '.spending-move-btn',
                    ];
                    return selectors.flatMap((sel) =>
                        Array.from(document.querySelectorAll(sel)).map((el) => {
                            const rect = el.getBoundingClientRect();
                            return {
                                sel,
                                width: Math.round(rect.width * 10) / 10,
                                height: Math.round(rect.height * 10) / 10,
                            };
                        })
                    );
                }"""
            )
            assert sizes, "Expected mobile layout controls to exist"
            too_small = [s for s in sizes if s["height"] < 44.0 or s["width"] < 44.0]
            assert not too_small, f"Controls below 44px coarse-pointer touch target: {too_small}"

            maybe_shot(mpage, shot_dir, "spending-layout-mobile.png", full_page=False)
            mctx.close()
            browser.close()

        assert not console_errors, f"console errors: {console_errors}"
        assert not page_errors, f"page errors: {page_errors}"


if __name__ == "__main__":
    run()
