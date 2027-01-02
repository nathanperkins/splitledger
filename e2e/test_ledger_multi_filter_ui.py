#!/usr/bin/env python3
"""Playwright E2E tests for unified multi-select Categories & Tags (plus No tag) in Ledger."""

from __future__ import annotations

import pathlib

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server
from playwright.sync_api import expect, sync_playwright


def _seed_group(page) -> str:
    return page.evaluate(
        """async () => {
            const du = await (await fetch('/api/auth/dev-users')).json();
            const alex = du.users.find((u) => u.name.startsWith('Alex'));
            const sam = du.users.find((u) => u.name.startsWith('Sam'));
            const grp = await (await fetch('/api/groups', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ name: 'Multi Filter Demo', currency: 'USD', member_ids: [sam.id] }),
            })).json();
            const post = async (payload) => {
                const r = await fetch(`/api/groups/${grp.id}/expenses`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload),
                });
                if (!r.ok) throw new Error(await r.text());
            };
            await post({ payee: 'Corner Market', amount_minor: 4000, expense_date: '2026-12-01', paid_by_user_id: alex.id, split_mode: 'equal', participants: [alex.id, sam.id], category: 'Groceries', tags: ['food'] });
            await post({ payee: 'Bistro Nine', amount_minor: 5000, expense_date: '2026-12-02', paid_by_user_id: alex.id, split_mode: 'equal', participants: [alex.id, sam.id], category: 'Dining', tags: ['date-night'] });
            await post({
                payee: 'Mixed Warehouse',
                amount_minor: 6000,
                expense_date: '2026-12-03',
                paid_by_user_id: alex.id,
                split_mode: 'itemized',
                participants: [alex.id, sam.id],
                category: 'Household',
                items: [
                    { name: 'Soap', quantity: 1, amount_minor: 4000, allocation_mode: 'assigned', assigned_user_ids: [alex.id, sam.id] },
                    { name: 'Apples', quantity: 1, amount_minor: 2000, category: 'Groceries', allocation_mode: 'assigned', assigned_user_ids: [alex.id, sam.id] },
                ],
            });
            await post({ payee: 'Metro Rail', amount_minor: 1000, expense_date: '2026-12-04', paid_by_user_id: alex.id, split_mode: 'equal', participants: [alex.id, sam.id], category: 'Transport', tags: ['travel'] });
            return grp.id;
        }"""
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            ctx = browser.new_context(viewport={"width": 1280, "height": 840}, color_scheme="dark")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)
            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex").click()
            expect(page.locator(".balance-amount")).to_be_visible()

            gid = _seed_group(page)
            page.goto(f"{base_url}/groups/{gid}/ledger", wait_until="networkidle")
            expect(page.locator(".balance-amount")).to_have_text("$80.00 owed to you")

            # 1. Multi-select Categories (Groceries OR Dining) also matches mixed-category item.
            page.locator("#ledger-category-filter").click()
            cat_dlg = page.get_by_role("dialog", name="Filter by category")
            cat_dlg.get_by_role("checkbox", name="Groceries").check()
            cat_dlg.get_by_role("checkbox", name="Dining").check()
            expect(page.locator(".ledger-card").filter(has_text="Corner Market")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Bistro Nine")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Mixed Warehouse")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Metro Rail")).to_have_count(0)
            expect(page.locator(".balance-amount")).to_have_text("$80.00 owed to you")
            page.keyboard.press("Escape")

            # 2. Combine with multi-select Tags (#food OR No tag) -> AND across dimensions.
            page.locator(".ledger-tag-trigger").click()
            tag_dlg = page.get_by_role("dialog", name="Filter by tag")
            tag_dlg.get_by_role("checkbox", name="#food").check()
            tag_dlg.get_by_role("checkbox", name="No tag").check()
            expect(page.locator(".ledger-card").filter(has_text="Corner Market")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Mixed Warehouse")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Bistro Nine")).to_have_count(0)
            expect(page.locator(".ledger-card").filter(has_text="Metro Rail")).to_have_count(0)
            page.keyboard.press("Escape")

            # Active filter pills strip renders every active pill + Clear filters.
            pills = page.get_by_role("group", name="Active ledger filters")
            expect(pills).to_be_visible()
            expect(pills.get_by_role("button", name="Remove Category Groceries filter")).to_be_visible()
            expect(pills.get_by_role("button", name="Remove Category Dining filter")).to_be_visible()
            expect(pills.get_by_role("button", name="Remove Tag #food filter")).to_be_visible()
            expect(pills.get_by_role("button", name="Remove No tag filter")).to_be_visible()
            maybe_shot(page, shot_dir, "ledger-multi-filter-pills.png", full_page=False)

            # Remove one pill -> Bistro Nine reappears once No tag / #food are removed.
            pills.get_by_role("button", name="Remove No tag filter").click()
            expect(page.locator(".ledger-card").filter(has_text="Mixed Warehouse")).to_have_count(0)
            expect(page.locator(".ledger-card").filter(has_text="Corner Market")).to_be_visible()

            # Switch to Chronological view while filtered -> keeps filtering active.
            page.get_by_role("button", name="Chronological").click()
            expect(page.locator(".ledger-card").filter(has_text="Corner Market")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Metro Rail")).to_have_count(0)

            # Clear filters restores all items and focuses category trigger.
            pills.get_by_role("button", name="Clear filters").click()
            expect(pills).to_have_count(0)
            expect(page.locator("#ledger-category-filter")).to_be_focused()
            expect(page.locator(".ledger-card").filter(has_text="Metro Rail")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Bistro Nine")).to_be_visible()
            ctx.close()

            # 3. Mobile (390px): touch targets >= 44px and zero horizontal overflow.
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True, is_mobile=True)
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Alex").click()
            expect(mpage.locator(".balance-amount")).to_be_visible()
            mpage.goto(f"{base_url}/groups/{gid}/ledger", wait_until="networkidle")
            for loc in [mpage.locator("#ledger-category-filter"), mpage.locator(".ledger-tag-trigger")]:
                box = loc.bounding_box()
                assert box is not None and box["height"] >= 43.5, f"Touch target too small: {box}"
            mpage.locator("#ledger-category-filter").click()
            mcat = mpage.get_by_role("dialog", name="Filter by category")
            opt_box = mcat.locator(".spending-category-option").first.bounding_box()
            assert opt_box is not None and opt_box["height"] >= 43.5, f"Option target too small: {opt_box}"
            mcat.get_by_role("checkbox", name="Groceries").check()
            mpage.keyboard.press("Escape")
            mpills = mpage.get_by_role("group", name="Active ledger filters")
            for loc in [mpills.locator(".spending-active-pill").first, mpills.get_by_role("button", name="Clear filters")]:
                pbox = loc.bounding_box()
                assert pbox is not None and pbox["height"] >= 43.5, f"Pill/clear target too small: {pbox}"
            overflow = mpage.evaluate("() => document.documentElement.scrollWidth - window.innerWidth")
            assert overflow <= 0, f"Mobile horizontal overflow: {overflow}px"
            mctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-ledger-multi-") as srv:
        run_tests(srv.base_url, shot_dir)
        print("PASS: test_ledger_multi_filter_ui.py")


def test_ledger_multi_filter_ui() -> None:
    main()


if __name__ == "__main__":
    main()
