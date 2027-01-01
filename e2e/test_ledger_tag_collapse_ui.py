#!/usr/bin/env python3
"""Playwright E2E tests for collapsible Ledger tag filter disclosure, search, and clear pill."""

from __future__ import annotations

import pathlib
import re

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

            # 1. Desktop (1280x800): collapsed by default, Escape clears search then closes & restores focus.
            page.goto(many_url, wait_until="networkidle")
            tags_toggle = page.get_by_role("button", name=re.compile(r"^Tags \(15\)"))
            expect(tags_toggle).to_be_visible()
            expect(tags_toggle).to_have_attribute("aria-expanded", "false")
            expect(page.get_by_role("group", name="Filter by tag")).to_have_count(0)
            assert_no_horizontal_overflow(page, "desktop-tags-collapsed")
            maybe_shot(page, shot_dir, "after-desktop-collapsed.png", full_page=False)

            tags_toggle.click()
            expect(tags_toggle).to_have_attribute("aria-expanded", "true")
            tag_group = page.get_by_role("group", name="Filter by tag")
            expect(tag_group).to_be_visible()
            tag_search = page.get_by_label("Filter tags")
            expect(tag_search).to_be_visible()
            assert_no_horizontal_overflow(page, "desktop-tags-expanded")
            wait_for_animations(page, ".tag-disclosure-panel")
            maybe_shot(page, shot_dir, "after-desktop-expanded.png", full_page=False)

            # Escape clears non-empty search first without collapsing, second Escape collapses & restores focus.
            tag_search.fill("groc")
            expect(page.get_by_text("1 of 15", exact=True)).to_be_visible()
            expect(tag_group.get_by_role("button", name="#groceries")).to_be_visible()
            expect(tag_group.get_by_role("button", name="#all")).to_have_count(0)
            tag_search.press("Escape")
            expect(tag_search).to_have_value("")
            expect(tags_toggle).to_have_attribute("aria-expanded", "true")
            tag_search.press("Escape")
            expect(tags_toggle).to_have_attribute("aria-expanded", "false")
            expect(tags_toggle).to_be_focused()

            # Desktop dark mode sanity check on expanded panel.
            page.emulate_media(color_scheme="dark")
            tags_toggle.click()
            expect(page.locator(".tag-disclosure-panel")).to_be_visible()
            assert_no_horizontal_overflow(page, "desktop-tags-expanded-dark")
            wait_for_animations(page, ".tag-disclosure-panel")
            maybe_shot(page, shot_dir, "after-desktop-expanded-dark.png", full_page=False)
            tags_toggle.click()
            page.emulate_media(color_scheme="light")

            # 2. Small group (< 10 tags) omits search input.
            page.goto(small_url, wait_until="networkidle")
            small_toggle = page.get_by_role("button", name=re.compile(r"^Tags \(3\)"))
            expect(small_toggle).to_be_visible()
            expect(small_toggle).to_have_attribute("aria-expanded", "false")
            small_toggle.click()
            expect(page.get_by_role("group", name="Filter by tag")).to_be_visible()
            expect(page.get_by_label("Filter tags")).to_have_count(0)

            # 3. Zero-tag group hides Tags disclosure completely.
            page.goto(none_url, wait_until="networkidle")
            expect(page.get_by_role("button", name=re.compile(r"^Tags \("))).to_have_count(0)

            # 4. Mobile (390x844): collapsed height, search filtering, active clear pill, focus restore, dark mode.
            page.set_viewport_size({"width": 390, "height": 844})
            page.goto(many_url, wait_until="networkidle")
            m_toggle = page.get_by_role("button", name=re.compile(r"^Tags \(15\)"))
            expect(m_toggle).to_be_visible()
            expect(m_toggle).to_have_attribute("aria-expanded", "false")
            expect(page.locator(".balance-amount")).to_have_text("$150.00 owed to you")
            collapsed_height = page.locator(".filter-bar").evaluate(
                "el => el.getBoundingClientRect().height"
            )
            assert collapsed_height < 210, (
                f"Expected compact collapsed mobile filter bar (<210px), got {collapsed_height:.1f}px"
            )
            assert_no_horizontal_overflow(page, "mobile-tags-collapsed")
            maybe_shot(page, shot_dir, "after-mobile-collapsed.png", full_page=False)

            m_toggle.click()
            m_panel = page.locator(".tag-disclosure-panel")
            expect(m_panel).to_be_visible()
            m_group = page.get_by_role("group", name="Filter by tag")
            m_chips_metrics = m_group.evaluate(
                "el => ({ maxH: getComputedStyle(el).maxBlockSize, overflowY: getComputedStyle(el).overflowY })"
            )
            assert m_chips_metrics["overflowY"] == "auto" and m_chips_metrics["maxH"] == "176px", (
                f"Expected bounded scrollable tag tray (176px): {m_chips_metrics}"
            )
            assert_no_horizontal_overflow(page, "mobile-tags-expanded")
            wait_for_animations(page, ".tag-disclosure-panel")
            maybe_shot(page, shot_dir, "after-mobile-expanded.png", full_page=False)

            # Search with leading '#' and verify empty state.
            m_search = page.get_by_label("Filter tags")
            m_search.fill("zzzz-no-match")
            expect(page.get_by_role("status").filter(has_text="No tags matching")).to_be_visible()
            m_search.fill("#groc")
            expect(page.get_by_text("1 of 15", exact=True)).to_be_visible()
            m_group.get_by_role("button", name="#groceries").click()

            # Balance stays unchanged, ledger filters to Expense 1, clear pill appears & survives collapse.
            expect(page.locator(".balance-amount")).to_have_text("$150.00 owed to you")
            expect(page.locator(".ledger-card").filter(has_text="Expense 1")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Expense 5")).to_have_count(0)
            clear_pill = page.get_by_role("button", name="#groceries, clear tag filter")
            expect(clear_pill).to_be_visible()

            m_toggle.click()
            expect(m_toggle).to_have_attribute("aria-expanded", "false")
            expect(clear_pill).to_be_visible()
            assert_no_horizontal_overflow(page, "mobile-tags-active-collapsed")
            maybe_shot(page, shot_dir, "after-mobile-active-collapsed.png", full_page=False)

            # Tapping active clear pill clears filter and restores focus to Tags (15).
            clear_pill.click()
            expect(clear_pill).to_have_count(0)
            expect(m_toggle).to_be_focused()
            expect(page.locator(".ledger-card").filter(has_text="Expense 5")).to_be_visible()

            # Mobile dark mode check.
            page.emulate_media(color_scheme="dark")
            m_toggle.click()
            expect(m_panel).to_be_visible()
            assert_no_horizontal_overflow(page, "mobile-tags-expanded-dark")
            wait_for_animations(page, ".tag-disclosure-panel")
            maybe_shot(page, shot_dir, "after-mobile-expanded-dark.png", full_page=False)
            ctx.close()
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
