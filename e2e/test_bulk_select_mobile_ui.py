#!/usr/bin/env python3
"""Playwright E2E tests for Android/touch bulk edit selection responsiveness, hit targets, and persistence."""

from __future__ import annotations

import datetime
import re

from playwright.sync_api import Page, expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server, wait_for_animations

ANDROID_UA = (
    "Mozilla/5.0 (Linux; Android 14; Pixel 8) "
    "AppleWebKit/537.36 (KHTML, like Gecko) "
    "Chrome/131.0.0.0 Mobile Safari/537.36"
)
ACCENT_BORDER = "rgb(94, 234, 212)"
ACCENT_SOFT_BG = "rgb(22, 48, 42)"


def _assert_no_overflow(page: Page, context: str) -> None:
    overflow = page.evaluate(
        "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
    )
    assert overflow["scrollWidth"] <= overflow["innerWidth"], f"{context} overflow: {overflow}"


def _login_as_alex(page: Page, base_url: str) -> None:
    page.goto(base_url, wait_until="networkidle")
    alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
    if alex_btn.is_visible():
        alex_btn.click()
        page.wait_for_load_state("networkidle")


def _tap_card_fraction(page: Page, card_locator, fx: float, fy: float, *, inset_px: float = 0.0) -> str:
    card_locator.evaluate("el => el.scrollIntoView({ block: 'center', behavior: 'instant' })")
    box = card_locator.bounding_box()
    assert box is not None, "expected card bounding box"
    exp_id = card_locator.get_attribute("data-expense-id")
    assert exp_id, "expected data-expense-id on selectable card"
    if inset_px > 0:
        x = box["x"] + (inset_px if fx == 0 else box["width"] - inset_px if fx == 1 else box["width"] * fx)
        y = box["y"] + (inset_px if fy == 0 else box["height"] - inset_px if fy == 1 else box["height"] * fy)
    else:
        x = box["x"] + box["width"] * fx
        y = box["y"] + box["height"] * fy
    page.touchscreen.tap(x, y)
    return exp_id


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(temp_prefix="splitledger_e2e_bulk_select_") as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()

            # 1. Android mobile touch context (dark mode, 390x844, hover: none, pointer: coarse).
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                has_touch=True,
                is_mobile=True,
                user_agent=ANDROID_UA,
                color_scheme="dark",
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            _login_as_alex(mpage, base_url)

            media = mpage.evaluate(
                """() => ({
                    hoverNone: window.matchMedia('(hover: none)').matches,
                    pointerCoarse: window.matchMedia('(pointer: coarse)').matches,
                })"""
            )
            assert media["hoverNone"], f"expected (hover: none) in mobile context, got {media}"
            assert media["pointerCoarse"], f"expected (pointer: coarse) in mobile context, got {media}"

            # Enter bulk selection on seeded demo group and capture matching AFTER screenshot.
            select_btn = mpage.locator(".bulk-select-toggle")
            expect(select_btn).to_be_visible()
            select_btn.tap()
            expect(mpage.locator(".bulk-action-bar")).to_be_visible()

            demo_cards = mpage.locator("article.ledger-card-selectable")
            expect(demo_cards.nth(1)).to_be_visible()
            demo_cards.nth(0).locator(".ledger-card-select-row").tap()
            expect(demo_cards.nth(0)).to_have_class(re.compile(r"ledger-card-selected"))
            demo_cards.nth(1).locator(".ledger-card-select-row").tap()
            expect(demo_cards.nth(1)).to_have_class(re.compile(r"ledger-card-selected"))
            demo_cards.nth(1).locator(".ledger-card-select-row").tap()
            expect(demo_cards.nth(1)).not_to_have_class(re.compile(r"ledger-card-selected"))
            expect(demo_cards.nth(1)).not_to_have_css("border-top-color", ACCENT_BORDER)
            mpage.locator(".bulk-action-bar").scroll_into_view_if_needed()
            wait_for_animations(mpage, "article.ledger-card-selected")
            _assert_no_overflow(mpage, "mobile demo bulk select")
            maybe_shot(mpage, shot_dir, "after_mobile_bulk_select.png")

            # Exit demo selection before creating dedicated 60-item group so demo draft is cleared.
            mpage.get_by_role("button", name="Cancel").tap()
            expect(mpage.locator(".bulk-action-bar")).to_have_count(0)

            # 2. Seed a dedicated group with 60 expenses (shared + personal) for stress & persistence checks.
            dev_users = mpage.request.get(f"{base_url}/api/auth/dev-users").json()["users"]
            alex = next(u for u in dev_users if u["name"].startswith("Alex"))
            sam = next(u for u in dev_users if u["name"].startswith("Sam"))

            grp_resp = mpage.request.post(
                f"{base_url}/api/groups",
                data={
                    "name": "Android Bulk Select E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            start_date = datetime.date(2026, 12, 31)
            for idx in range(60):
                dt = (start_date - datetime.timedelta(days=idx // 2)).isoformat()
                is_personal = idx % 10 == 3
                payload = {
                    "payee": f"Vendor {idx + 1:02d}",
                    "description": (
                        f"Personal item {idx + 1:02d}" if is_personal else f"Shared item {idx + 1:02d}"
                    ),
                    "category": (
                        "Dining" if idx % 3 == 0 else "Groceries" if idx % 3 == 1 else "Transport"
                    ),
                    "amount_minor": 1000 + idx * 50,
                    "expense_date": dt,
                    "paid_by_user_id": alex["id"],
                    "split_mode": "personal" if is_personal else "equal",
                    "participants": [alex["id"]] if is_personal else [alex["id"], sam["id"]],
                    "tags": ["mobile-test"],
                }
                resp = mpage.request.post(f"{base_url}/api/groups/{gid}/expenses", data=payload)
                assert resp.status == 201, resp.text()

            mpage.goto(f"{base_url}/groups/{gid}", wait_until="networkidle")
            cards = mpage.locator("article.ledger-card")
            expect(cards).to_have_count(60)

            # Verify @container narrow layout remains active alongside contain: layout style.
            card_css = mpage.evaluate(
                """() => {
                    const article = document.querySelector('article.ledger-card');
                    const main = article.querySelector('.card-main-expense');
                    return {
                        contain: getComputedStyle(article).contain,
                        mainDisplay: getComputedStyle(main).display,
                        overscrollY: getComputedStyle(document.documentElement).overscrollBehaviorY,
                    };
                }"""
            )
            assert "layout" in card_css["contain"] and "style" in card_css["contain"], card_css
            assert card_css["mainDisplay"] == "grid", f"expected narrow container grid layout, got {card_css}"
            assert card_css["overscrollY"] != "contain"

            # Enter selection mode and verify pull-to-refresh is suppressed.
            mpage.locator(".bulk-select-toggle").tap()
            expect(mpage.locator(".bulk-action-bar")).to_be_visible()
            active_overscroll = mpage.evaluate(
                """() => ({
                    hasClass: document.documentElement.classList.contains('bulk-selection-active'),
                    overscrollY: getComputedStyle(document.documentElement).overscrollBehaviorY,
                })"""
            )
            assert active_overscroll["hasClass"], active_overscroll
            assert active_overscroll["overscrollY"] == "contain", active_overscroll

            selectable = mpage.locator("article.ledger-card-selectable")
            expect(selectable).to_have_count(60)
            shared_cards = mpage.locator("article.ledger-card-selectable:not(.ledger-card-personal)")
            personal_card = mpage.locator("article.ledger-card-selectable.ledger-card-personal").first
            expect(personal_card).to_be_visible()

            # Verify edge-to-edge hit area (<= 2px inset on all 4 edges accounting for 1px border).
            edge_check = mpage.evaluate(
                """() => {
                    const article = document.querySelector('article.ledger-card-selectable');
                    const row = article.querySelector('.ledger-card-select-row');
                    const ab = article.getBoundingClientRect();
                    const rb = row.getBoundingClientRect();
                    const rowStyle = getComputedStyle(row);
                    return {
                        top: Math.abs(rb.top - ab.top),
                        bottom: Math.abs(ab.bottom - rb.bottom),
                        left: Math.abs(rb.left - ab.left),
                        right: Math.abs(ab.right - rb.right),
                        userSelect: rowStyle.userSelect,
                        touchAction: rowStyle.touchAction,
                    };
                }"""
            )
            for side in ("top", "bottom", "left", "right"):
                assert edge_check[side] <= 2.0, f"dead edge padding on {side}: {edge_check}"
            assert edge_check["userSelect"] == "none", edge_check
            assert edge_check["touchAction"] == "manipulation", edge_check

            # Verify unselected shared card does not carry accent border.
            expect(shared_cards.nth(0)).not_to_have_css("border-top-color", ACCENT_BORDER)

            # Touch edge accuracy on distinct shared cards (top edge, bottom edge, right edge) and personal card center.
            c2 = shared_cards.nth(1)
            c3 = shared_cards.nth(2)
            c4 = shared_cards.nth(3)

            _tap_card_fraction(mpage, c2, 0.2, 0.0, inset_px=4.0)
            expect(c2).to_have_class(re.compile(r"ledger-card-selected"))
            expect(shared_cards.nth(0)).not_to_have_class(re.compile(r"ledger-card-selected"))
            expect(mpage.locator(".bulk-action-count")).to_contain_text("1 selected")

            _tap_card_fraction(mpage, c3, 0.2, 1.0, inset_px=4.0)
            expect(c3).to_have_class(re.compile(r"ledger-card-selected"))
            expect(mpage.locator(".bulk-action-count")).to_contain_text("2 selected")

            _tap_card_fraction(mpage, c4, 1.0, 0.5, inset_px=4.0)
            expect(c4).to_have_class(re.compile(r"ledger-card-selected"))
            expect(mpage.locator(".bulk-action-count")).to_contain_text("3 selected")

            _tap_card_fraction(mpage, personal_card, 0.5, 0.5)
            expect(personal_card).to_have_class(re.compile(r"ledger-card-selected"))
            expect(mpage.locator(".bulk-action-count")).to_contain_text("4 selected")

            # Verify no stuck highlight after deselecting shared and personal cards via touch.
            _tap_card_fraction(mpage, c2, 0.2, 0.0, inset_px=4.0)
            expect(c2).not_to_have_class(re.compile(r"ledger-card-selected"))
            expect(c2.locator("input[type='checkbox']")).not_to_be_checked()
            expect(c2).not_to_have_css("border-top-color", ACCENT_BORDER)

            _tap_card_fraction(mpage, personal_card, 0.5, 0.5)
            expect(personal_card).not_to_have_class(re.compile(r"ledger-card-selected"))
            expect(personal_card.locator("input[type='checkbox']")).not_to_be_checked()
            expect(personal_card).not_to_have_css("border-top-color", ACCENT_BORDER)

            # Focus/visibilitychange during bulk select must NOT refetch /ledger or clear selections.
            ledger_requests: list[str] = []

            def _track_ledger(req) -> None:
                if f"/api/groups/{gid}/ledger" in req.url:
                    ledger_requests.append(req.url)

            mpage.on("request", _track_ledger)
            mpage.evaluate(
                """() => {
                    document.dispatchEvent(new Event('visibilitychange'));
                    window.dispatchEvent(new Event('focus'));
                }"""
            )
            expect(mpage.locator(".bulk-action-count")).to_contain_text("2 selected")
            assert not ledger_requests, f"unexpected ledger refetch during bulk select: {ledger_requests}"
            mpage.remove_listener("request", _track_ledger)

            # Clear and rapidly select 5 specific cards after scrolling down.
            mpage.get_by_role("button", name="Clear").tap()
            expect(mpage.locator(".bulk-action-count")).to_contain_text("0 selected")

            target_indices = [25, 26, 27, 29, 31]
            expected_ids: list[str] = []
            for idx in target_indices:
                card = selectable.nth(idx)
                card.scroll_into_view_if_needed()
                exp_id = card.get_attribute("data-expense-id")
                assert exp_id
                expected_ids.append(exp_id)
                card.locator(".ledger-card-select-row").tap()

            expect(mpage.locator(".bulk-action-count")).to_contain_text("5 selected")
            checked_ids = mpage.evaluate(
                """() => Array.from(document.querySelectorAll('article.ledger-card-selected'))
                    .map((el) => el.getAttribute('data-expense-id'))
                    .sort()"""
            )
            assert checked_ids == sorted(expected_ids), f"mismatch: {checked_ids} != {sorted(expected_ids)}"

            # Switching view By cycle -> Chronological must preserve selections.
            mpage.get_by_role("button", name="Chronological").tap()
            expect(mpage.locator("[data-ledger-view='chronological']")).to_be_visible()
            expect(mpage.locator(".bulk-action-count")).to_contain_text("5 selected")
            mpage.get_by_role("button", name="By cycle").tap()
            expect(mpage.locator(".bulk-action-count")).to_contain_text("5 selected")

            # Reloading the page must restore selection mode and exact selected items from localStorage.
            mpage.reload(wait_until="networkidle")
            expect(mpage.locator(".bulk-action-bar")).to_be_visible()
            expect(mpage.locator(".bulk-action-count")).to_contain_text("5 selected")
            reloaded_ids = mpage.evaluate(
                """() => Array.from(document.querySelectorAll('article.ledger-card-selected'))
                    .map((el) => el.getAttribute('data-expense-id'))
                    .sort()"""
            )
            assert reloaded_ids == sorted(expected_ids), f"reload mismatch: {reloaded_ids} != {sorted(expected_ids)}"
            _assert_no_overflow(mpage, "mobile 60-item bulk select")

            # Verify browser-computed accessible name and keyboard Space toggle.
            first_cb = selectable.nth(target_indices[0]).locator("input[type='checkbox']")
            expect(first_cb).to_have_accessible_name(re.compile(r"^Select .*Vendor"))
            first_cb.focus()
            first_cb.press("Space")
            expect(first_cb).not_to_be_checked()
            expect(mpage.locator(".bulk-action-count")).to_contain_text("4 selected")
            first_cb.press("Space")
            expect(first_cb).to_be_checked()
            expect(mpage.locator(".bulk-action-count")).to_contain_text("5 selected")

            # Apply a bulk edit, verify feedback banner and draft cleared across reload.
            mpage.get_by_role("button", name="Bulk edit").tap()
            dlg = mpage.get_by_role("dialog", name="Bulk edit expenses")
            expect(dlg).to_be_visible()
            dlg.get_by_role("combobox", name="Tags").select_option("add")
            dlg.get_by_label("Tags to add (comma-separated)").fill("android-fixed")
            dlg.get_by_role("button", name="Apply to 5 expenses").tap()
            expect(dlg).to_be_hidden()
            expect(mpage.locator(".bulk-feedback-banner")).to_contain_text("Updated 5 expenses")
            expect(mpage.locator(".bulk-action-bar")).to_have_count(0)
            assert mpage.evaluate(
                "() => getComputedStyle(document.documentElement).overscrollBehaviorY"
            ) != "contain"

            mpage.reload(wait_until="networkidle")
            expect(mpage.locator(".bulk-action-bar")).to_have_count(0)
            mctx.close()

            # 3. Desktop hover, focus cascade, and @container verification (1280x900, hover: hover, pointer: fine).
            dctx = browser.new_context(
                viewport={"width": 1280, "height": 900},
                has_touch=False,
                color_scheme="dark",
            )
            dpage = dctx.new_page()
            attach_error_listeners(dpage, console_errors, page_errors)
            _login_as_alex(dpage, base_url)
            dcard0 = dpage.locator("article.ledger-card").first
            expect(dcard0).to_be_visible()
            d_main_display = dcard0.locator(".card-main-expense").evaluate(
                "el => getComputedStyle(el).display"
            )
            assert d_main_display == "flex", f"expected wide container flex layout, got {d_main_display}"
            dcard0.hover()
            expect(dcard0).to_have_css("border-top-color", ACCENT_BORDER)

            dpage.locator(".bulk-select-toggle").click()
            expect(dpage.locator(".bulk-action-bar")).to_be_visible()
            d_cards = dpage.locator("article.ledger-card-selectable")
            d_cards.nth(0).locator(".ledger-card-select-row").click()
            expect(d_cards.nth(0)).to_have_class(re.compile(r"ledger-card-selected"))
            d_cards.nth(2).hover()
            expect(d_cards.nth(2)).to_have_css("border-top-color", ACCENT_BORDER)
            wait_for_animations(dpage, "article.ledger-card-selected")
            maybe_shot(dpage, shot_dir, "after_desktop_bulk_select.png")
            _assert_no_overflow(dpage, "desktop bulk select")

            # Verify selected personal card keeps accent-soft fill on both desktop hover and keyboard focus.
            dpage.goto(f"{base_url}/groups/{gid}", wait_until="networkidle")
            dpage.locator(".bulk-select-toggle").click()
            d_personal = dpage.locator("article.ledger-card-selectable.ledger-card-personal").first
            d_personal.evaluate("el => el.scrollIntoView({ block: 'center', behavior: 'instant' })")
            d_personal.locator(".ledger-card-select-row").click()
            expect(d_personal).to_have_class(re.compile(r"ledger-card-selected"))
            d_personal.locator("input[type='checkbox']").focus()
            expect(d_personal).to_have_css("background-color", ACCENT_SOFT_BG)
            d_personal.hover()
            expect(d_personal).to_have_css("background-color", ACCENT_SOFT_BG)

            # Cancel selection mode and confirm draft is cleared across reload.
            dpage.get_by_role("button", name="Cancel").click()
            expect(dpage.locator(".bulk-action-bar")).to_have_count(0)
            dpage.reload(wait_until="networkidle")
            expect(dpage.locator(".bulk-action-bar")).to_have_count(0)
            dctx.close()

            browser.close()

        assert not console_errors, f"console errors: {console_errors}"
        assert not page_errors, f"page errors: {page_errors}"
        print("PASS: test_bulk_select_mobile_ui.py")


def test_bulk_select_mobile_ui() -> None:
    run()


if __name__ == "__main__":
    run()
