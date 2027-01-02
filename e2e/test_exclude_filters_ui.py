#!/usr/bin/env python3
"""Playwright E2E tests for category, tag, and No tag exclude filters in Ledger & Spending."""

from __future__ import annotations

import pathlib

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server
from playwright.sync_api import expect, sync_playwright


def _seed_group(page) -> tuple[str, str]:
    result = page.evaluate(
        """async () => {
            const today = new Date();
            const ym = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}`;
            const du = await (await fetch('/api/auth/dev-users')).json();
            const alex = du.users.find((u) => u.name.startsWith('Alex'));
            const sam = du.users.find((u) => u.name.startsWith('Sam'));
            const grp = await (await fetch('/api/groups', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ name: 'Exclude Filters Demo', currency: 'USD', member_ids: [sam.id] }),
            })).json();
            const post = async (payload) => {
                const r = await fetch(`/api/groups/${grp.id}/expenses`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload),
                });
                if (!r.ok) throw new Error(await r.text());
            };
            await post({ payee: 'Apex Raceway', description: 'Track day entry', amount_minor: 12000, expense_date: `${ym}-01`, paid_by_user_id: alex.id, split_mode: 'equal', participants: [alex.id, sam.id], category: 'Travel', tags: ['racing'] });
            await post({ payee: 'iRacing', description: 'Sim subscription', amount_minor: 3000, expense_date: `${ym}-01`, paid_by_user_id: alex.id, split_mode: 'equal', participants: [alex.id, sam.id], category: 'Entertainment', tags: ['racing', 'sim-racing'] });
            await post({
                payee: 'Paddock Store',
                description: 'Supplies and snacks',
                amount_minor: 6000,
                expense_date: `${ym}-01`,
                paid_by_user_id: alex.id,
                split_mode: 'itemized',
                participants: [alex.id, sam.id],
                category: 'Household',
                items: [
                    { name: 'Towels', quantity: 1, amount_minor: 4000, allocation_mode: 'assigned', assigned_user_ids: [alex.id, sam.id] },
                    { name: 'Snacks', quantity: 1, amount_minor: 2000, category: 'Groceries', allocation_mode: 'assigned', assigned_user_ids: [alex.id, sam.id] },
                ],
            });
            await post({ payee: 'Corner Market', description: 'Weekly groceries', amount_minor: 4000, expense_date: `${ym}-01`, paid_by_user_id: alex.id, split_mode: 'equal', participants: [alex.id, sam.id], category: 'Groceries' });
            return { gid: grp.id, ym };
        }"""
    )
    return result["gid"], result["ym"]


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

            gid, ym = _seed_group(page)

            # 1. Ledger exclude filters (desktop)
            page.goto(f"{base_url}/groups/{gid}/ledger", wait_until="networkidle")
            expect(page.locator(".balance-amount")).to_have_text("$125.00 owed to you")

            # Exclude Groceries -> Corner Market hides, mixed Paddock Store stays visible!
            page.locator("#ledger-category-filter").click()
            cat_dlg = page.get_by_role("dialog", name="Filter by category")
            cat_dlg.get_by_role("button", name="Exclude Groceries").click()
            expect(page.locator(".ledger-card").filter(has_text="Corner Market")).to_have_count(0)
            expect(page.locator(".ledger-card").filter(has_text="Paddock Store")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Apex Raceway")).to_be_visible()
            expect(page.locator(".balance-amount")).to_have_text("$125.00 owed to you")
            maybe_shot(page, shot_dir, "ledger-exclude-category-popover.png", full_page=False)
            page.keyboard.press("Escape")

            pills = page.get_by_role("group", name="Active ledger filters")
            expect(pills.get_by_role("button", name="Remove Exclude Groceries filter")).to_be_visible()

            # Open Tag popover: include #racing AND exclude #sim-racing simultaneously
            page.locator(".ledger-tag-trigger").click()
            tag_dlg = page.get_by_role("dialog", name="Filter by tag")
            tag_dlg.get_by_role("checkbox", name="#racing").check()
            tag_dlg.get_by_role("button", name="Exclude #sim-racing").click()
            expect(page.locator(".ledger-card").filter(has_text="Apex Raceway")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="iRacing")).to_have_count(0)
            expect(page.locator(".ledger-card").filter(has_text="Paddock Store")).to_have_count(0)
            page.keyboard.press("Escape")

            expect(pills.get_by_role("button", name="Remove Tag #racing filter")).to_be_visible()
            expect(pills.get_by_role("button", name="Remove Exclude #sim-racing filter")).to_be_visible()

            # Clear all filters and exclude No tag only
            pills.get_by_role("button", name="Clear filters").click()
            expect(pills).to_have_count(0)
            page.locator(".ledger-tag-trigger").click()
            tag_dlg = page.get_by_role("dialog", name="Filter by tag")
            tag_dlg.get_by_role("button", name="Exclude No tag").click()
            expect(page.locator(".ledger-card").filter(has_text="Apex Raceway")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="iRacing")).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Corner Market")).to_have_count(0)
            expect(page.locator(".ledger-card").filter(has_text="Paddock Store")).to_have_count(0)
            page.keyboard.press("Escape")
            pills.get_by_role("button", name="Clear filters").click()

            # 2. Spending exclude filters (desktop) + URL persistence + mixed receipt slice deduction
            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={ym}", wait_until="networkidle")
            net_val = page.locator(".spending-stat-card-net .spending-stat-value")
            expect(net_val).to_have_text("$250.00")

            # Exclude Groceries -> deducts Corner Market ($40) + Paddock Store Groceries slice ($20) = $60 -> $190.00
            page.locator(".spending-category-trigger").click()
            s_cat_dlg = page.get_by_role("dialog", name="Filter by category")
            s_cat_dlg.get_by_role("button", name="Exclude Groceries").click()
            expect(net_val).to_have_text("$190.00")
            page.keyboard.press("Escape")

            # Include #racing, exclude #sim-racing, and verify URL + reload persistence
            page.locator(".spending-tag-trigger").click()
            s_tag_dlg = page.get_by_role("dialog", name="Filter by tag")
            s_tag_dlg.get_by_role("checkbox", name="#racing").check()
            s_tag_dlg.get_by_role("button", name="Exclude #sim-racing").click()
            s_tag_dlg.get_by_role("button", name="Exclude No tag").click()
            expect(net_val).to_have_text("$120.00")
            maybe_shot(page, shot_dir, "spending-exclude-tag-popover.png", full_page=False)
            page.keyboard.press("Escape")

            assert "exclude_category=Groceries" in page.url, page.url
            assert "exclude_tag=sim-racing" in page.url, page.url
            assert "exclude_untagged=true" in page.url, page.url

            page.reload(wait_until="networkidle")
            expect(net_val).to_have_text("$120.00")
            s_pills = page.get_by_role("group", name="Active spending filters")
            expect(s_pills.get_by_role("button", name="Remove Exclude Groceries filter")).to_be_visible()
            expect(s_pills.get_by_role("button", name="Remove Tag #racing filter")).to_be_visible()
            expect(s_pills.get_by_role("button", name="Remove Exclude #sim-racing filter")).to_be_visible()
            expect(s_pills.get_by_role("button", name="Remove Exclude No tag filter")).to_be_visible()
            ctx.close()

            # 3. Mobile (390x844, touch) layout and exclude button visibility
            m_ctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="dark",
                has_touch=True,
                is_mobile=True,
            )
            m_page = m_ctx.new_page()
            attach_error_listeners(m_page, console_errors, page_errors)
            m_page.goto(base_url, wait_until="networkidle")
            m_page.get_by_role("button", name="Alex").click()
            expect(m_page.locator(".balance-amount")).to_be_visible()
            m_page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={ym}", wait_until="networkidle")
            m_page.locator(".spending-tag-trigger").click()
            m_dlg = m_page.get_by_role("dialog", name="Filter by tag")
            excl_btn = m_dlg.get_by_role("button", name="Exclude #sim-racing")
            expect(excl_btn).to_be_visible()
            box = excl_btn.bounding_box()
            assert box is not None and box["width"] >= 40 and box["height"] >= 40, box
            excl_btn.click()
            m_page.keyboard.press("Escape")
            overflow = m_page.evaluate("document.documentElement.scrollWidth > window.innerWidth")
            assert not overflow, "Mobile viewport has horizontal overflow with exclude pills"
            maybe_shot(m_page, shot_dir, "spending-exclude-mobile.png", full_page=False)
            m_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-exclude-filters-") as srv:
        run_tests(srv.base_url, shot_dir)
    print("PASS: test_exclude_filters_ui")


if __name__ == "__main__":
    main()
