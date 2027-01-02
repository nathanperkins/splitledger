#!/usr/bin/env python3
"""Playwright E2E tests for Spending data slices: Shared vs. Personal, Fixed vs. Variable, and Top Merchants (#355)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_slices_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()
            ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="light")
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
                    "name": "Slices E2E Group",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            # Fixed shared recurring rule + confirmed expense ($1,000.00).
            rule_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/recurring",
                data={
                    "payee": "Oakwood Apartments",
                    "description": "Monthly Rent",
                    "category": "Housing",
                    "amount_minor": 100000,
                    "paid_by_user_id": alex["id"],
                    "split_mode": "equal",
                    "participants": [alex["id"], sam["id"]],
                    "frequency": "monthly",
                    "next_run_date": "2026-12-01",
                },
            )
            assert rule_resp.status == 201, rule_resp.text()
            rule_id = rule_resp.json()["id"]

            conf_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/recurring/{rule_id}/confirm",
                data={"expected_run_date": "2026-12-01"},
            )
            assert conf_resp.status == 201, conf_resp.text()

            # Variable shared expense ($200.00) with confirmed refund ($40.00) and pending return ($10.00) -> net $160.00.
            tj_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Trader Joe's",
                    "description": "Holiday groceries",
                    "amount_minor": 20000,
                    "expense_date": "2026-12-05",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "equal",
                    "participants": [alex["id"], sam["id"]],
                    "category": "Groceries",
                },
            )
            assert tj_resp.status == 201, tj_resp.text()
            tj_id = tj_resp.json()["id"]

            tj_ref_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses/{tj_id}/refunds",
                data={
                    "description": "Returned flowers",
                    "refund_date": "2026-12-06",
                    "mode": "proportional",
                    "status": "confirmed",
                    "received_by_user_id": alex["id"],
                    "amount_minor": 4000,
                },
            )
            assert tj_ref_resp.status == 201, tj_ref_resp.text()

            tj_pend_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses/{tj_id}/refunds",
                data={
                    "description": "Pending price adjustment",
                    "refund_date": "2026-12-07",
                    "mode": "proportional",
                    "status": "pending",
                    "received_by_user_id": alex["id"],
                    "amount_minor": 1000,
                },
            )
            assert tj_pend_resp.status == 201, tj_pend_resp.text()

            # Two variable personal entries grouped under normalized merchant key "costco".
            c1_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Costco #0421",
                    "description": "Household supplies",
                    "amount_minor": 10000,
                    "expense_date": "2026-12-08",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "personal",
                    "category": "Shopping",
                },
            )
            assert c1_resp.status == 201, c1_resp.text()

            c2_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "",
                    "description": "Costco",
                    "amount_minor": 5000,
                    "expense_date": "2026-12-09",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "personal",
                    "category": "Shopping",
                },
            )
            assert c2_resp.status == 201, c2_resp.text()

            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month=2026-12", wait_until="networkidle")

            # Shared vs. Personal: Shared $1,160.00 (89%) / Personal $150.00 (11%).
            sp_card = page.get_by_role("article", name="Shared vs. Personal")
            expect(sp_card).to_contain_text("$1,160.00")
            expect(sp_card).to_contain_text("89%")
            expect(sp_card).to_contain_text("$150.00")
            expect(sp_card).to_contain_text("11%")
            expect(sp_card).to_contain_text("$10.00 pending")

            # Fixed vs. Variable: Fixed $1,000.00 (76%) / Variable $310.00 (24%).
            fv_card = page.get_by_role("article", name="Fixed vs. Variable")
            expect(fv_card).to_contain_text("Linked to a recurring rule")
            expect(fv_card).to_contain_text("$1,000.00")
            expect(fv_card).to_contain_text("76%")
            expect(fv_card).to_contain_text("$310.00")
            expect(fv_card).to_contain_text("24%")
            expect(fv_card).to_contain_text("$10.00 pending")

            # Top Merchants ordered by net spend DESC.
            merchants_card = page.get_by_role("article", name="Top Merchants")
            rows = merchants_card.locator(".spending-merchant-btn")
            expect(rows).to_have_count(3)
            expect(rows.nth(0)).to_contain_text("Oakwood Apartments")
            expect(rows.nth(0)).to_contain_text("$1,000.00")
            expect(rows.nth(0)).to_contain_text("1 visit")
            expect(rows.nth(1)).to_contain_text("Trader Joe's")
            expect(rows.nth(1)).to_contain_text("$160.00")
            expect(rows.nth(1)).to_contain_text("1 visit · 2 refunds")
            expect(rows.nth(1)).to_contain_text("after -$40.00 refund")
            expect(rows.nth(1)).to_contain_text("$10.00 pending")
            expect(rows.nth(1)).to_contain_text("avg $200.00")
            expect(rows.nth(2)).to_contain_text("Costco #0421")
            expect(rows.nth(2)).to_contain_text("$150.00")
            expect(rows.nth(2)).to_contain_text("2 visits")
            expect(rows.nth(2)).to_contain_text("avg $75.00")
            maybe_shot(page, shot_dir, "spending_slices_desktop.png", full_page=True)

            # Click Costco #0421 to filter Matching Expenses & Refunds inline.
            costco_btn = rows.nth(2)
            costco_btn.click()
            expect(costco_btn).to_have_attribute("aria-pressed", "true")
            expect(merchants_card.get_by_role("button", name="Clear merchant")).to_be_visible()

            matching_card = page.get_by_role("article", name="Matching Expenses & Refunds")
            expect(matching_card).to_contain_text("Costco #0421")
            expect(matching_card).to_contain_text("Household supplies")
            expect(matching_card).to_contain_text("Costco")
            expect(matching_card).to_contain_text("Net $150.00")
            expect(matching_card).not_to_contain_text("Oakwood Apartments")
            expect(matching_card).not_to_contain_text("Trader Joe's")
            maybe_shot(page, shot_dir, "spending_slices_merchant_filtered.png", full_page=True)

            # Clear merchant via button -> bottom Matching Expenses card collapses by default.
            matching_card.get_by_role("button", name="Clear merchant").click()
            expect(costco_btn).to_have_attribute("aria-pressed", "false")
            collapsed_matching = page.get_by_role("article", name="Matching Expenses & Refunds")
            expect(
                collapsed_matching.get_by_role("button", name="Expand Matching Expenses & Refunds")
            ).to_have_attribute("aria-expanded", "false")

            # Select Trader Joe's, then switch scope to My Share -> merchant filter clears automatically
            # and slices update to Alex's exact share ($580 shared / $150 personal, $500 fixed / $230 variable).
            rows.nth(1).click()
            expect(rows.nth(1)).to_have_attribute("aria-pressed", "true")
            page.get_by_role("group", name="Spending scope").get_by_role("button", name="My Share").click()
            expect(
                collapsed_matching.get_by_role("button", name="Expand Matching Expenses & Refunds")
            ).to_have_attribute("aria-expanded", "false")
            expect(merchants_card.get_by_role("button", name="Clear merchant")).to_have_count(0)
            expect(sp_card).to_contain_text("$580.00")
            expect(sp_card).to_contain_text("79%")
            expect(sp_card).to_contain_text("$150.00")
            expect(sp_card).to_contain_text("21%")
            expect(sp_card).to_contain_text("$5.00 pending")
            expect(fv_card).to_contain_text("$500.00")
            expect(fv_card).to_contain_text("68%")
            expect(fv_card).to_contain_text("$230.00")
            expect(fv_card).to_contain_text("32%")

            # Mobile viewport (390x844): verify zero document, slices, and per-card horizontal overflow.
            page.set_viewport_size({"width": 390, "height": 844})
            page.wait_for_load_state("networkidle")
            doc_overflow = page.evaluate(
                "document.documentElement.scrollWidth - document.documentElement.clientWidth"
            )
            assert doc_overflow <= 1, f"Unexpected document overflow on 390px slices view: {doc_overflow}px"
            slices_overflow = page.evaluate(
                "(() => { const el = document.querySelector('.spending-slices-wrap'); return el ? el.scrollWidth - el.clientWidth : -1; })()"
            )
            assert 0 <= slices_overflow <= 1, (
                f"Unexpected .spending-slices-wrap overflow on 390px view: {slices_overflow}px"
            )
            card_overflows = page.evaluate(
                """() => Array.from(document.querySelectorAll('.card'))
                    .map((el) => ({
                        label: el.getAttribute('aria-labelledby') || el.querySelector('h2,h3')?.textContent?.trim() || el.className,
                        overflow: el.scrollWidth - el.clientWidth
                    }))
                    .filter((c) => c.overflow > 1)"""
            )
            assert not card_overflows, f"Unexpected per-card overflow on 390px slices view: {card_overflows}"
            maybe_shot(page, shot_dir, "spending_slices_mobile.png", full_page=True)

            assert not console_errors, f"Console errors: {console_errors}"
            assert not page_errors, f"Page errors: {page_errors}"
            browser.close()


def test_spending_slices_ui() -> None:
    run()


if __name__ == "__main__":
    run()
