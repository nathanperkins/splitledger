#!/usr/bin/env python3
"""Playwright E2E tests for unified Ledger filter toolbar (Category, All tags popover, Date popover)."""

from __future__ import annotations

import pathlib

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
    wait_for_animations,
)

TAGS_15 = [
    "groceries",
    "coffee",
    "utilities",
    "internet",
    "dining",
    "travel",
    "transit",
    "household",
    "subscription",
    "pharmacy",
    "pets",
    "gifts",
    "fitness",
    "parking",
    "supplies",
]


def _seed_groups(page: Page) -> dict[str, str]:
    return page.evaluate(
        """async (tags15) => {
            const post = async (url, body) => {
                const r = await fetch(url, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(body),
                });
                if (!r.ok) throw new Error(`${url}: ${r.status} ${await r.text()}`);
                return r.json();
            };
            const me = await (await fetch('/api/auth/me')).json();
            const hh = (await (await fetch('/api/groups')).json()).groups.find(g => g.name === 'Household');
            const sam = (await (await fetch(`/api/groups/${hh.id}`)).json()).members.find(m => m.name === 'Sam');

            const many = await post('/api/groups', {
                name: 'Many Tags Group',
                currency: 'USD',
                default_split_mode: 'equal',
                member_ids: [sam.id],
            });
            for (let i = 0; i < 5; i++) {
                await post(`/api/groups/${many.id}/expenses`, {
                    payee: `Merchant ${i + 1}`,
                    description: `Expense ${i + 1}`,
                    expense_date: `2026-12-${String(20 - i).padStart(2, '0')}`,
                    amount_minor: (i + 1) * 2000,
                    paid_by_user_id: me.id,
                    split_mode: 'equal',
                    participants: [me.id, sam.id],
                    tags: tags15.slice(i * 3, i * 3 + 3),
                });
            }

            const small = await post('/api/groups', {
                name: 'Small Tags Group',
                currency: 'USD',
                default_split_mode: 'equal',
                member_ids: [sam.id],
            });
            await post(`/api/groups/${small.id}/expenses`, {
                payee: 'Corner Cafe',
                description: 'Brunch',
                expense_date: '2026-12-18',
                amount_minor: 4000,
                paid_by_user_id: me.id,
                split_mode: 'equal',
                participants: [me.id, sam.id],
                tags: ['brunch', 'weekend', 'treat'],
            });

            const none = await post('/api/groups', {
                name: 'No Tags Group',
                currency: 'USD',
                default_split_mode: 'equal',
                member_ids: [sam.id],
            });
            await post(`/api/groups/${none.id}/expenses`, {
                payee: 'Plain Market',
                description: 'Untagged Item',
                expense_date: '2026-12-18',
                amount_minor: 3000,
                paid_by_user_id: me.id,
                split_mode: 'equal',
                participants: [me.id, sam.id],
                tags: [],
            });

            return { manyId: many.id, smallId: small.id, noneId: none.id };
        }""",
        TAGS_15,
    )


def _assert_popover_in_viewport(page: Page, label: str) -> None:
    box = page.locator(".ledger-tag-popover").bounding_box()
    vw = page.evaluate("() => ({ w: window.innerWidth, h: window.innerHeight })")
    assert box is not None, f"{label}: tag popover missing bounding box"
    assert box["x"] >= 0 and box["y"] >= 0, f"{label}: popover clipped top/left: {box}"
    assert box["x"] + box["width"] <= vw["w"] + 1, f"{label}: popover clipped right: {box} vs {vw}"
    assert box["y"] + box["height"] <= vw["h"] + 1, f"{label}: popover clipped bottom: {box} vs {vw}"


def _assert_unified_control_geometry(page: Page, label: str) -> dict[str, dict]:
    metrics = page.evaluate(
        """() => {
            const read = (sel) => {
                const el = document.querySelector(sel);
                if (!el) return null;
                const r = el.getBoundingClientRect();
                const cs = getComputedStyle(el);
                return { x: r.x, y: r.y, w: r.width, h: r.height, radius: cs.borderTopLeftRadius };
            };
            const dateBtn = document.querySelector('.ledger-date-trigger');
            const dateText = document.querySelector('.ledger-date-trigger-text');
            const dateIcon = dateBtn?.querySelector('svg');
            return {
                search: read('#ledger-search'),
                cat: read('#ledger-category-filter'),
                tag: read('.ledger-tag-trigger'),
                date: read('.ledger-date-trigger'),
                view: read('.ledger-view-toggle'),
                dateTextLeftGap: dateText && dateIcon
                    ? dateText.getBoundingClientRect().left - dateIcon.getBoundingClientRect().right
                    : null,
            };
        }"""
    )
    assert metrics["cat"] and metrics["tag"] and metrics["date"], f"{label}: missing controls {metrics}"
    assert abs(metrics["cat"]["h"] - metrics["tag"]["h"]) <= 2, f"{label}: height mismatch cat vs tag: {metrics}"
    assert abs(metrics["tag"]["h"] - metrics["date"]["h"]) <= 2, f"{label}: height mismatch tag vs date: {metrics}"
    assert metrics["cat"]["radius"] == metrics["tag"]["radius"] == metrics["date"]["radius"], (
        f"{label}: border-radius mismatch: {metrics}"
    )
    return metrics


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            ctx = browser.new_context(
                viewport={"width": 1280, "height": 800}, color_scheme="light"
            )
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)
            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex").click()
            expect(page.locator(".balance-amount")).to_be_visible()

            ids = _seed_groups(page)
            many_url = f"{base_url}/groups/{ids['manyId']}/ledger"
            small_url = f"{base_url}/groups/{ids['smallId']}/ledger"
            none_url = f"{base_url}/groups/{ids['noneId']}/ledger"

            # 1. Desktop (1280x800): all 5 controls fit cleanly on ONE row with matched heights/radius.
            page.goto(many_url, wait_until="networkidle")
            tags_trigger = page.get_by_role("button", name="All tags")
            expect(tags_trigger).to_be_visible()
            expect(tags_trigger).to_have_attribute("aria-expanded", "false")
            expect(page.get_by_role("dialog", name="Filter by tag")).to_have_count(0)

            d_metrics = _assert_unified_control_geometry(page, "desktop")
            assert d_metrics["cat"]["x"] < d_metrics["tag"]["x"] < d_metrics["date"]["x"], (
                f"Expected Category -> Tags -> Date ordering on desktop: {d_metrics}"
            )
            for key in ("cat", "tag", "date", "view"):
                assert abs(d_metrics["search"]["y"] - d_metrics[key]["y"]) <= 4, (
                    f"Expected all 5 desktop controls on one row ({key}): {d_metrics}"
                )
            assert_no_horizontal_overflow(page, "desktop-unified-default")
            maybe_shot(page, shot_dir, "after-desktop.png", full_page=False)

            tags_trigger.click()
            expect(tags_trigger).to_have_attribute("aria-expanded", "true")
            popover = page.get_by_role("dialog", name="Filter by tag")
            expect(popover).to_be_visible()
            tag_search = popover.get_by_label("Filter tags")
            expect(tag_search).to_be_visible()
            wait_for_animations(page, ".ledger-tag-popover")
            _assert_popover_in_viewport(page, "desktop-popover")
            assert_no_horizontal_overflow(page, "desktop-tags-popover")
            maybe_shot(page, shot_dir, "after-desktop-popover.png", full_page=False)

            # Escape clears non-empty search first without closing, second Escape closes & restores focus.
            tag_search.fill("groc")
            expect(popover.get_by_text("1 of 15", exact=True)).to_be_visible()
            expect(popover.get_by_role("checkbox", name="#groceries")).to_be_visible()
            tag_search.press("Escape")
            expect(tag_search).to_have_value("")
            expect(tags_trigger).to_have_attribute("aria-expanded", "true")
            tag_search.press("Escape")
            expect(popover).to_have_count(0)
            expect(tags_trigger).to_have_attribute("aria-expanded", "false")
            expect(tags_trigger).to_be_focused()

            # Category control is also a unified multi-select checkbox popover.
            cat_trigger = page.locator("#ledger-category-filter")
            cat_trigger.click()
            cat_pop = page.get_by_role("dialog", name="Filter by category")
            expect(cat_pop).to_be_visible()
            expect(cat_pop.get_by_role("group", name="Select ledger categories")).to_be_visible()
            page.keyboard.press("Escape")
            expect(cat_pop).to_have_count(0)
            expect(cat_trigger).to_be_focused()

            # 2. Small group (< 10 tags) omits search input.
            page.goto(small_url, wait_until="networkidle")
            small_trigger = page.get_by_role("button", name="All tags")
            expect(small_trigger).to_be_visible()
            small_trigger.click()
            small_pop = page.get_by_role("dialog", name="Filter by tag")
            expect(small_pop).to_be_visible()
            expect(small_pop.get_by_label("Filter tags")).to_have_count(0)
            expect(small_pop.get_by_text("Tags (3)")).to_be_visible()

            # 3. Zero-tag group hides All tags trigger completely.
            page.goto(none_url, wait_until="networkidle")
            expect(page.get_by_role("button", name="All tags")).to_have_count(0)
            ctx.close()

            # 4. Mobile touch context (390x844, has_touch=True): Search Row 1, Cat+Tags Row 2, Date left-aligned Row 3.
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="light",
                has_touch=True,
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Alex").click()
            expect(mpage.locator(".balance-amount")).to_be_visible()
            mpage.goto(many_url, wait_until="networkidle")

            m_metrics = _assert_unified_control_geometry(mpage, "mobile-touch")
            assert m_metrics["search"]["y"] < m_metrics["cat"]["y"], f"Search must be Row 1: {m_metrics}"
            assert abs(m_metrics["cat"]["y"] - m_metrics["tag"]["y"]) <= 4, (
                f"Category and All tags must share Row 2 on mobile: {m_metrics}"
            )
            assert m_metrics["cat"]["x"] < m_metrics["tag"]["x"], f"All tags must follow Category: {m_metrics}"
            assert m_metrics["date"]["y"] > m_metrics["cat"]["y"], f"Date must be Row 3: {m_metrics}"
            assert abs(m_metrics["date"]["y"] - m_metrics["view"]["y"]) <= 4 and m_metrics["date"]["x"] < m_metrics["view"]["x"], (
                f"Expected Date and view toggle to share Row 3: {m_metrics}"
            )
            assert m_metrics["dateTextLeftGap"] is not None and m_metrics["dateTextLeftGap"] <= 14, (
                f"Expected Date: All text left-aligned next to icon, got gap {m_metrics['dateTextLeftGap']}"
            )
            assert m_metrics["tag"]["h"] >= 44 and m_metrics["cat"]["h"] >= 44, (
                f"Expected >=44px touch targets: {m_metrics}"
            )
            assert_no_horizontal_overflow(mpage, "mobile-unified-default")
            maybe_shot(mpage, shot_dir, "after-mobile.png", full_page=False)

            m_trigger = mpage.get_by_role("button", name="All tags")
            m_trigger.click()
            m_pop = mpage.get_by_role("dialog", name="Filter by tag")
            expect(m_pop).to_be_visible()
            wait_for_animations(mpage, ".ledger-tag-popover")
            _assert_popover_in_viewport(mpage, "mobile-popover")
            m_group = m_pop.get_by_role("group", name="Select ledger tags")
            m_list_metrics = m_group.evaluate(
                "el => ({ maxH: getComputedStyle(el).maxBlockSize, overflowY: getComputedStyle(el).overflowY })"
            )
            assert m_list_metrics["overflowY"] == "auto" and m_list_metrics["maxH"] == "256px", (
                f"Expected bounded scrollable tag checklist (256px): {m_list_metrics}"
            )
            assert_no_horizontal_overflow(mpage, "mobile-tags-popover")
            maybe_shot(mpage, shot_dir, "after-mobile-popover.png", full_page=False)

            # Search '#groc', empty state, select #groceries -> popover stays open for multi-select & trigger turns active.
            m_search = m_pop.get_by_label("Filter tags")
            m_search.fill("zzzz-no-match")
            expect(m_pop.get_by_role("status").filter(has_text="No tags matching")).to_be_visible()
            m_search.fill("#groc")
            expect(m_pop.get_by_text("1 of 15", exact=True)).to_be_visible()
            m_group.get_by_role("checkbox", name="#groceries").check()
            expect(mpage.locator(".balance-amount")).to_have_text("$150.00 owed to you")
            expect(mpage.locator(".ledger-card").filter(has_text="Expense 1")).to_be_visible()
            expect(mpage.locator(".ledger-card").filter(has_text="Expense 5")).to_have_count(0)
            m_active = mpage.get_by_role("button", name="#groceries, tag filter")
            expect(m_active).to_be_visible()
            maybe_shot(mpage, shot_dir, "after-mobile-active.png", full_page=False)

            # Click Clear inside open popover -> resets filter & restores focus to All tags trigger.
            clear_btn = m_pop.get_by_role("button", name="Clear")
            clear_box = clear_btn.bounding_box()
            assert clear_box is not None and clear_box["height"] >= 44, (
                f"Expected >=44px touch target on Clear button, got {clear_box}"
            )
            clear_btn.click()
            expect(m_pop).to_have_count(0)
            expect(mpage.get_by_role("button", name="All tags")).to_be_focused()
            expect(mpage.locator(".ledger-card").filter(has_text="Expense 5")).to_be_visible()
            mctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-tag-collapse-") as srv:
        run_tests(srv.base_url, shot_dir)
    print("PASS: e2e/test_ledger_tag_collapse_ui.py")
    return 0


def test_ledger_tag_collapse_ui() -> None:
    assert main() == 0


if __name__ == "__main__":
    raise SystemExit(main())
