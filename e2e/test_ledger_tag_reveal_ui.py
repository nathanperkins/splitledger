#!/usr/bin/env python3
"""Playwright E2E tests for unfiltered Ledger tag catalog and auto-revealing settled items with pagination."""

from __future__ import annotations

import pathlib

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
    wait_for_animations,
)
from playwright.sync_api import Page, expect, sync_playwright


def _seed_japan_group(page: Page) -> str:
    return page.evaluate(
        """async () => {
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

            const grp = await post('/api/groups', {
                name: 'Japan & Daily Ledger',
                currency: 'USD',
                default_split_mode: 'equal',
                member_ids: [sam.id],
            });
            const settle = async (amt, date) => {
                await post(`/api/groups/${grp.id}/settlements`, {
                    from_user_id: sam.id,
                    to_user_id: me.id,
                    amount_minor: amt,
                    method: 'venmo',
                    settled_date: date,
                });
            };
            const addExp = async (payee, desc, date, amt, cat, tags) => {
                await post(`/api/groups/${grp.id}/expenses`, {
                    payee, description: desc, expense_date: date,
                    amount_minor: amt, paid_by_user_id: me.id,
                    split_mode: 'equal', participants: [me.id, sam.id],
                    category: cat, tags,
                });
            };

            // Cycles C1..C6: #japan-2026 expenses (6 cycles > default settled_cycles_limit=5)
            const japanItems = [
                ['Narita Express', 'Airport train C1', '2026-04-02', 6000, 'Transport'],
                ['Shinjuku Hotel', 'Night 1 stay C1', '2026-04-03', 24000, 'Travel'],
                ['Ichiran Ramen', 'Late dinner C2', '2026-04-10', 4000, 'Dining'],
                ['Shibuya Sky', 'Tickets C2', '2026-04-11', 5000, 'Entertainment'],
                ['Kyoto Ryokan', 'Inn stay C3', '2026-04-18', 32000, 'Travel'],
                ['Nishiki Market', 'Street food C3', '2026-04-19', 4800, 'Dining'],
                ['Shinkansen', 'Bullet train C4', '2026-04-26', 18000, 'Transport'],
                ['Dotonbori', 'Takoyaki C4', '2026-04-27', 3000, 'Dining'],
                ['Hakone Ropeway', 'Day pass C5', '2026-05-04', 7000, 'Travel'],
                ['Onsen Dinner', 'Kaiseki C5', '2026-05-05', 14000, 'Dining'],
                ['Ginza Loft', 'Souvenirs C6', '2026-05-12', 9000, 'Shopping'],
                ['Tokyo Hotel', 'Final night C6', '2026-05-13', 22000, 'Travel'],
            ];
            for (let c = 0; c < 6; c++) {
                const a = japanItems[c * 2];
                const b = japanItems[c * 2 + 1];
                await addExp(a[0], a[1], a[2], a[3], a[4], ['japan-2026']);
                await addExp(b[0], b[1], b[2], b[3], b[4], ['japan-2026']);
                const day = String(14 + c).padStart(2, '0');
                const settledDate = c < 4 ? `2026-04-${day}` : `2026-05-${day}`;
                await settle((a[3] + b[3]) / 2, settledDate);
            }

            // Cycle C7: untagged settled expense only
            await addExp('Local Hardware', 'Lightbulbs C7', '2026-09-10', 2400, 'Household', []);
            await settle(1200, '2026-09-15');

            // Cycle C8: groceries settled expense
            await addExp('Corner Market', 'Weekly food C8', '2026-11-10', 8000, 'Groceries', ['groceries']);
            await settle(4000, '2026-11-15');

            // Open expense tagged groceries
            await addExp('Fresh Market', 'January groceries', '2027-01-02', 6400, 'Groceries', ['groceries']);

            return grp.id;
        }"""
    )


def _verify_flow(
    page: Page,
    ledger_url: str,
    shot_dir: pathlib.Path | None,
    prefix: str,
    popover_shot: str,
    revealed_shot: str,
) -> None:
    page.goto(ledger_url, wait_until="networkidle")
    expect(page.locator(".balance-amount")).to_have_text("$32.00 owed to you")
    expect(page.get_by_role("button", name="Show more (14 settled items) ▾")).to_be_visible()
    expect(page.locator(".settled-cycle-group")).to_have_count(0)

    # 1. All tags popover immediately exposes #japan-2026 and No tag from collapsed settled cycles.
    page.get_by_role("button", name="All tags").click()
    tag_popover = page.get_by_role("dialog", name="Filter by tag")
    expect(tag_popover).to_be_visible()
    expect(tag_popover.get_by_role("checkbox", name="#japan-2026")).to_be_visible()
    expect(tag_popover.get_by_role("checkbox", name="No tag")).to_be_visible()
    wait_for_animations(page, ".ledger-tag-popover")
    assert_no_horizontal_overflow(page, f"{prefix}-tags-popover")
    maybe_shot(page, shot_dir, popover_shot, full_page=False)

    # 2. Selecting #japan-2026 auto-reveals settled matches, skipping empty C8..C7 (C6..C2 shown, C1 paged).
    tag_popover.get_by_role("checkbox", name="#japan-2026").check()
    expect(page.locator(".settled-cycle-group")).to_have_count(5)
    expect(page.locator(".ledger-card-settled")).to_have_count(10)
    expect(page.locator(".ledger-card-settled").filter(has_text="Tokyo Hotel")).to_be_visible()
    expect(page.locator(".ledger-card-settled").filter(has_text="Narita Express")).to_have_count(0)
    expect(page.locator(".balance-amount")).to_have_text("$32.00 owed to you")
    load_older_btn = page.get_by_role("button", name="Load older settled items")
    expect(load_older_btn).to_be_visible()
    page.keyboard.press("Escape")
    expect(tag_popover).to_have_count(0)
    assert_no_horizontal_overflow(page, f"{prefix}-tag-revealed")
    maybe_shot(page, shot_dir, revealed_shot, full_page=True)

    # 3. Load older settled items fetches C1 cleanly without duplicates.
    load_older_btn.click()
    expect(page.locator(".settled-cycle-group")).to_have_count(6)
    expect(page.locator(".ledger-card-settled")).to_have_count(12)
    expect(page.locator(".ledger-card-settled").filter(has_text="Narita Express")).to_be_visible()
    expect(load_older_btn).to_have_count(0)

    # 4. Chronological view shows all 12 items and round-trips back to revealed By cycle view.
    page.get_by_role("button", name="Chronological").click()
    expect(page.locator("[data-ledger-view='chronological']")).to_be_visible()
    expect(page.get_by_text("12 of 12")).to_be_visible()
    expect(page.locator(".ledger-card-settled")).to_have_count(12)
    page.get_by_role("button", name="By cycle").click()
    expect(page.locator(".settled-cycle-group")).to_have_count(5)
    expect(page.locator(".ledger-card-settled")).to_have_count(10)

    # 5. Clearing #japan-2026 auto-collapses settled history back behind Show more.
    page.get_by_role("button", name="Remove Tag #japan-2026 filter").click()
    expect(page.get_by_role("button", name="Show more (14 settled items) ▾")).to_be_visible()
    expect(page.locator(".settled-cycle-group")).to_have_count(0)

    # 6. Manual hide while filtered stays collapsed until cleared and re-selected.
    page.get_by_role("button", name="All tags").click()
    tag_popover = page.get_by_role("dialog", name="Filter by tag")
    tag_popover.get_by_role("checkbox", name="#japan-2026").check()
    page.keyboard.press("Escape")
    expect(page.locator(".settled-cycle-group")).to_have_count(5)
    page.get_by_role("button", name="Hide settled items ▴").click()
    expect(page.get_by_role("button", name="Show more (14 settled items) ▾")).to_be_visible()
    expect(page.locator(".settled-cycle-group")).to_have_count(0)

    page.get_by_role("button", name="Remove Tag #japan-2026 filter").click()
    expect(page.get_by_role("button", name="Show more (14 settled items) ▾")).to_be_visible()
    page.get_by_role("button", name="All tags").click()
    tag_popover = page.get_by_role("dialog", name="Filter by tag")
    tag_popover.get_by_role("checkbox", name="#japan-2026").check()
    page.keyboard.press("Escape")
    expect(page.locator(".settled-cycle-group")).to_have_count(5)

    # 7. Selecting No tag also auto-reveals settled untagged C7.
    page.get_by_role("button", name="Remove Tag #japan-2026 filter").click()
    expect(page.get_by_role("button", name="Show more (14 settled items) ▾")).to_be_visible()
    page.get_by_role("button", name="All tags").click()
    tag_popover = page.get_by_role("dialog", name="Filter by tag")
    tag_popover.get_by_role("checkbox", name="No tag").check()
    page.keyboard.press("Escape")
    expect(page.locator(".settled-cycle-group")).to_have_count(1)
    expect(page.locator(".ledger-card-settled").filter(has_text="Local Hardware")).to_be_visible()
    assert_no_horizontal_overflow(page, f"{prefix}-final")


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            dctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="dark")
            dpage = dctx.new_page()
            attach_error_listeners(dpage, console_errors, page_errors)
            dpage.goto(base_url, wait_until="networkidle")
            dpage.get_by_role("button", name="Alex").click()
            expect(dpage.locator(".balance-amount")).to_be_visible()
            gid = _seed_japan_group(dpage)
            ledger_url = f"{base_url}/groups/{gid}/ledger"

            _verify_flow(
                dpage,
                ledger_url,
                shot_dir,
                "desktop",
                "after-desktop-tags-popover.png",
                "in-action-desktop-tag-revealed.png",
            )
            dctx.close()

            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="dark",
                has_touch=True,
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Alex").click()
            expect(mpage.locator(".balance-amount")).to_be_visible()

            _verify_flow(
                mpage,
                ledger_url,
                shot_dir,
                "mobile",
                "after-mobile-tags-popover.png",
                "in-action-mobile-tag-revealed.png",
            )
            mctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-tag-reveal-") as srv:
        run_tests(srv.base_url, shot_dir)
    print("PASS: e2e/test_ledger_tag_reveal_ui.py")
    return 0


def test_ledger_tag_reveal_ui() -> None:
    assert main() == 0


if __name__ == "__main__":
    raise SystemExit(main())
