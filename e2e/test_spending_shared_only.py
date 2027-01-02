#!/usr/bin/env python3
"""Playwright E2E test for orthogonal Spending 'Shared only' filter (#552)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_shared_only_",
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
                    "name": "Shared Only E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            # Shared expense: $100.00 split equally ($50.00 each).
            shared_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Shared Market",
                    "description": "Shared groceries",
                    "amount_minor": 10000,
                    "expense_date": "2026-12-05",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "equal",
                    "participants": [alex["id"], sam["id"]],
                    "category": "Groceries",
                    "tags": ["household"],
                },
            )
            assert shared_resp.status == 201, shared_resp.text()

            # Alex's own personal expense: $70.00.
            personal_resp = page.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Solo Audio",
                    "description": "Alex headphones",
                    "amount_minor": 7000,
                    "expense_date": "2026-12-08",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "personal",
                    "participants": [alex["id"]],
                    "category": "Shopping",
                    "tags": ["solo"],
                },
            )
            assert personal_resp.status == 201, personal_resp.text()

            # 1. Open Spending for Dec 2026 in My Share scope (All expenses): $50 + $70 = $120.00.
            page.goto(f"{base_url}/groups/{gid}/spending?month=2026-12&scope=my_share", wait_until="networkidle")
            net_card = page.locator(".spending-stat-card-net .spending-stat-value")
            expect(net_card).to_have_text("$120.00")
            expense_group = page.get_by_role("group", name="Filter spending by expense type")
            expect(expense_group).to_be_visible()
            maybe_shot(page, shot_dir, "spending-my-share-before.png", full_page=True)

            # 2. Toggle 'Shared only' in My Share -> excludes Alex's personal $70 -> $50.00.
            shared_only_btn = expense_group.get_by_role("button", name="Shared only")
            expect(shared_only_btn).to_have_attribute("aria-pressed", "false")
            shared_only_btn.click()
            expect(shared_only_btn).to_have_attribute("aria-pressed", "true")
            expect(page).to_have_url(re.compile(r"scope=my_share"))
            expect(page).to_have_url(re.compile(r"shared_only=true"))
            expect(net_card).to_have_text("$50.00")
            maybe_shot(page, shot_dir, "spending-my-share-shared-only.png", full_page=True)

            # 3. Verify Export CSV & Export JSON dialogs show 'Expenses: Shared only'.
            export_trigger = page.get_by_role("button", name="Export", exact=True)
            export_trigger.click()
            export_menu = page.get_by_role("dialog", name="Export spending report")
            expect(export_menu).to_be_visible()
            export_menu.get_by_role("button", name="Export CSV").click()
            dialog = page.get_by_role("dialog", name="Export Spending CSV")
            expect(dialog).to_be_visible()
            expect(dialog).to_contain_text("Expenses")
            expect(dialog).to_contain_text("Shared only")
            dialog.get_by_role("button", name="Cancel").click()
            expect(dialog).not_to_be_visible()

            export_trigger.click()
            export_menu = page.get_by_role("dialog", name="Export spending report")
            expect(export_menu).to_be_visible()
            export_menu.get_by_role("button", name="Export JSON").click()
            dialog = page.get_by_role("dialog", name="Export Spending JSON")
            expect(dialog).to_be_visible()
            expect(dialog).to_contain_text("Shared only")
            dialog.get_by_role("button", name="Cancel").click()
            expect(dialog).not_to_be_visible()

            # 4. Switching scope to Group keeps 'Shared only' active -> $100.00 (not $170.00).
            page.get_by_role("button", name="Group", exact=True).click()
            expect(page).to_have_url(re.compile(r"shared_only=true"))
            expect(net_card).to_have_text("$100.00")

            # 5. Reload preserves shared_only=true.
            page.reload(wait_until="networkidle")
            expense_group = page.get_by_role("group", name="Filter spending by expense type")
            expect(expense_group.get_by_role("button", name="Shared only")).to_have_attribute("aria-pressed", "true")
            expect(net_card).to_have_text("$100.00")

            # 6. History navigation (go_back / go_forward) syncs shared_only=true.
            page.goto(f"{base_url}/groups/{gid}/spending?month=2026-12&scope=my_share", wait_until="networkidle")
            expect(net_card).to_have_text("$120.00")
            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(re.compile(r"shared_only=true"))
            expect(net_card).to_have_text("$100.00")
            page.go_forward(wait_until="networkidle")
            expect(page).not_to_have_url(re.compile(r"shared_only=true"))
            expect(net_card).to_have_text("$120.00")

            # 7. Legacy ?view=tags redirects cleanly to All-Time with scope, tag, and Shared only preserved.
            page.goto(
                f"{base_url}/groups/{gid}/spending?view=tags&scope=my_share&tag=solo",
                wait_until="networkidle",
            )
            expect(page.get_by_role("group", name="Spending view mode")).to_have_count(0)
            expect(page).to_have_url(re.compile(r"period=all_time"))
            expect(page).to_have_url(re.compile(r"scope=my_share"))
            expect(page).to_have_url(re.compile(r"tag=solo"))
            expect(page).not_to_have_url(re.compile(r"view=tags"))
            expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
            expect(net_card).to_have_text("$70.00")
            tags_group = page.get_by_role("group", name="Filter spending by expense type")
            tags_group.get_by_role("button", name="Shared only").click()
            expect(tags_group.get_by_role("button", name="Shared only")).to_have_attribute("aria-pressed", "true")
            expect(page).to_have_url(re.compile(r"shared_only=true"))
            expect(page.locator(".empty-cycle")).to_contain_text(
                "No shared expenses or refund credits in your share match the selected filter for all time."
            )
            maybe_shot(page, shot_dir, "spending-all-time-tag-shared-only.png", full_page=True)

            # 8. Clear filters resets Shared only back to unchecked.
            page.goto(
                f"{base_url}/groups/{gid}/spending?month=2026-12&scope=my_share&shared_only=true",
                wait_until="networkidle",
            )
            clear_btn = page.get_by_role("button", name="Clear filters")
            expect(clear_btn).to_be_visible()
            clear_btn.click()
            expect(
                page.get_by_role("group", name="Filter spending by expense type").get_by_role("button", name="Shared only")
            ).to_have_attribute("aria-pressed", "false")
            expect(page).not_to_have_url(re.compile(r"shared_only=true"))
            expect(net_card).to_have_text("$120.00")

            # 9. Empty state when a group has only personal expenses, navigated via legacy ?view=tags, and Shared only is toggled.
            solo_grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={"name": "Solo Only E2E", "member_ids": [sam["id"]], "simplify_debts": False},
            )
            assert solo_grp_resp.status == 201, solo_grp_resp.text()
            solo_gid = solo_grp_resp.json()["id"]
            solo_exp_resp = page.request.post(
                f"{base_url}/api/groups/{solo_gid}/expenses",
                data={
                    "payee": "Only Solo",
                    "description": "Personal only",
                    "amount_minor": 2500,
                    "expense_date": "2026-12-09",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "personal",
                    "participants": [alex["id"]],
                    "category": "Shopping",
                    "tags": ["only-solo"],
                },
            )
            assert solo_exp_resp.status == 201, solo_exp_resp.text()
            page.goto(
                f"{base_url}/groups/{solo_gid}/spending?view=tags&tag=only-solo",
                wait_until="networkidle",
            )
            expect(page).to_have_url(re.compile(r"period=all_time"))
            expect(page).to_have_url(re.compile(r"tag=only-solo"))
            expect(page).not_to_have_url(re.compile(r"view=tags"))
            expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
            expect(net_card).to_have_text("$25.00")
            solo_toggle_group = page.get_by_role("group", name="Filter spending by expense type")
            solo_toggle_group.get_by_role("button", name="Shared only").click()
            expect(page.locator(".empty-cycle")).to_contain_text(
                "No shared expenses or refunds match the selected filter for all time."
            )

            # 10. Reimbursed sole-ower expense (paid by Sam, 100% owed by Alex) is classified as Personal (#572).
            reimb_grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={"name": "Reimbursed Sole Ower E2E", "member_ids": [sam["id"]], "simplify_debts": False},
            )
            assert reimb_grp_resp.status == 201, reimb_grp_resp.text()
            reimb_gid = reimb_grp_resp.json()["id"]
            reimb_shared_resp = page.request.post(
                f"{base_url}/api/groups/{reimb_gid}/expenses",
                data={
                    "payee": "Shared Grocer",
                    "description": "Shared groceries",
                    "amount_minor": 10000,
                    "expense_date": "2026-12-05",
                    "paid_by_user_id": alex["id"],
                    "split_mode": "equal",
                    "participants": [alex["id"], sam["id"]],
                    "category": "Groceries",
                },
            )
            assert reimb_shared_resp.status == 201, reimb_shared_resp.text()
            reimb_sole_resp = page.request.post(
                f"{base_url}/api/groups/{reimb_gid}/expenses",
                data={
                    "payee": "Solo Tickets",
                    "description": "Reimbursed sole-ower item",
                    "amount_minor": 6000,
                    "expense_date": "2026-12-06",
                    "paid_by_user_id": sam["id"],
                    "split_mode": "exact",
                    "exact_minor": {alex["id"]: 6000, sam["id"]: 0},
                    "category": "Entertainment",
                },
            )
            assert reimb_sole_resp.status == 201, reimb_sole_resp.text()

            page.goto(f"{base_url}/groups/{reimb_gid}/spending?month=2026-12&scope=group", wait_until="networkidle")
            sp_card = page.get_by_role("article", name="Shared vs. Personal")
            expect(sp_card).to_contain_text("Shared")
            expect(sp_card).to_contain_text("$100.00")
            expect(sp_card).to_contain_text("Personal")
            expect(sp_card).to_contain_text("$60.00")
            expect(net_card).to_have_text("$160.00")

            reimb_shared_only_btn = page.get_by_role("group", name="Filter spending by expense type").get_by_role(
                "button", name="Shared only"
            )
            reimb_shared_only_btn.click()
            expect(reimb_shared_only_btn).to_have_attribute("aria-pressed", "true")
            expect(net_card).to_have_text("$100.00")

            page.get_by_role("group", name="Spending scope").get_by_role("button", name="My Share").click()
            expect(reimb_shared_only_btn).to_have_attribute("aria-pressed", "true")
            expect(net_card).to_have_text("$50.00")

            reimb_shared_only_btn.click()
            expect(reimb_shared_only_btn).to_have_attribute("aria-pressed", "false")
            expect(net_card).to_have_text("$110.00")

            browser.close()

        assert not console_errors, f"console errors: {console_errors}"
        assert not page_errors, f"page errors: {page_errors}"


if __name__ == "__main__":
    run()
