#!/usr/bin/env python3
"""Playwright E2E tests for Backdated section divider in By-cycle vs Chronological views (#364)."""

from __future__ import annotations

import pathlib
import re

from playwright.sync_api import expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)
from nav_helpers import close_app_menu, open_app_menu


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # 1. Authenticate Sam in an isolated context to record a partner backdated personal expense.
            sam_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            sam_page = sam_ctx.new_page()
            attach_error_listeners(sam_page, console_errors, page_errors)
            sam_page.goto(base_url, wait_until="networkidle")
            sam_page.get_by_role("button", name="Sam").click()
            expect(sam_page.locator(".balance-amount")).to_be_visible()

            sam_me = sam_ctx.request.get(f"{base_url}/api/auth/me")
            assert sam_me.status == 200
            sam_id = sam_me.json()["id"]

            sam_groups = sam_ctx.request.get(f"{base_url}/api/groups")
            assert sam_groups.status == 200
            household_id = next(
                g["id"] for g in sam_groups.json()["groups"] if g["name"] == "Household"
            )

            partner_personal_resp = sam_ctx.request.post(
                f"{base_url}/api/groups/{household_id}/expenses",
                data={
                    "payee": "Solo Coffee Co",
                    "description": "Sam Solo Backdated",
                    "expense_date": "2026-10-05",
                    "amount_minor": 1400,
                    "paid_by_user_id": sam_id,
                    "split_mode": "personal",
                },
            )
            assert partner_personal_resp.status == 201, (
                f"Failed to seed Sam personal backdated expense: {partner_personal_resp.text()}"
            )
            sam_ctx.close()

            # 2. Sign in as Alex on desktop and seed a prior-month caller backdated expense + backdated open refund.
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex").click()
            menu_panel = open_app_menu(page)
            expect(
                menu_panel.get_by_role("group", name="Groups").get_by_role("button", name="Household")
            ).to_be_visible()
            close_app_menu(page)
            expect(page.locator(".balance-amount")).to_be_visible()

            alex_me = ctx.request.get(f"{base_url}/api/auth/me")
            assert alex_me.status == 200
            alex_id = alex_me.json()["id"]

            prior_month_exp_resp = ctx.request.post(
                f"{base_url}/api/groups/{household_id}/expenses",
                data={
                    "payee": "Bay Bridge",
                    "description": "Prior Month Backdated Toll",
                    "expense_date": "2026-09-10",
                    "amount_minor": 3000,
                    "paid_by_user_id": alex_id,
                    "split_mode": "equal",
                    "participants": [alex_id, sam_id],
                },
            )
            assert prior_month_exp_resp.status == 201, (
                f"Failed to seed prior-month backdated expense: {prior_month_exp_resp.text()}"
            )
            prior_month_exp_id = prior_month_exp_resp.json()["id"]

            backdated_refund_resp = ctx.request.post(
                f"{base_url}/api/groups/{household_id}/expenses/{prior_month_exp_id}/refunds",
                data={
                    "description": "Toll Partial Credit",
                    "refund_date": "2026-09-20",
                    "amount_minor": 500,
                    "received_by_user_id": alex_id,
                    "mode": "proportional",
                },
            )
            assert backdated_refund_resp.status == 201, (
                f"Failed to seed backdated open refund: {backdated_refund_resp.text()}"
            )

            page.reload(wait_until="networkidle")

            # 3. Verify By-cycle view: no per-card Backdated badges, single Backdated divider above settlement line,
            #    current-cycle item above divider, all backdated open items (caller, partner personal, refund) flat below.
            expect(page.locator(".ledger-card .badge", has_text="Backdated")).to_have_count(0)

            backdated_divider = page.locator('.backdated-divider[role="separator"]')
            expect(backdated_divider).to_have_count(1)
            expect(backdated_divider).to_be_visible()
            expect(backdated_divider).to_contain_text("Backdated · before Dec 15")

            # Prior-month headers must NOT appear inside the flat Backdated section in By-cycle view.
            expect(
                page.locator(".month-divider", has_text=re.compile(r"(September|October) 2026", re.I))
            ).to_have_count(0)

            current_card = page.locator(".ledger-card").filter(has_text="Coffee & Pastries").first
            parking_card = page.locator(".ledger-card").filter(has_text="Parking Ticket").first
            partner_personal_card = page.locator(".ledger-card").filter(has_text="Sam Solo Backdated").first
            refund_card = page.locator(".ledger-card").filter(has_text="Toll Partial Credit").first
            prior_exp_card = page.locator(".ledger-card").filter(has_text="Prior Month Backdated Toll").first
            settlement_line = page.locator(".settlement-line").first

            for loc in (
                current_card,
                parking_card,
                partner_personal_card,
                refund_card,
                prior_exp_card,
                settlement_line,
            ):
                expect(loc).to_be_visible()

            current_box = current_card.bounding_box()
            divider_box = backdated_divider.bounding_box()
            settlement_box = settlement_line.bounding_box()
            assert current_box is not None and divider_box is not None and settlement_box is not None
            assert current_box["y"] < divider_box["y"], (
                f"Current-cycle item ({current_box['y']}) must appear above Backdated divider ({divider_box['y']})"
            )
            for label, card in (
                ("Parking Ticket", parking_card),
                ("Sam Solo Backdated", partner_personal_card),
                ("Toll Partial Credit", refund_card),
                ("Prior Month Backdated Toll", prior_exp_card),
            ):
                box = card.bounding_box()
                assert box is not None
                assert divider_box["y"] < box["y"] < settlement_box["y"], (
                    f"{label} (y={box['y']}) must sit below Backdated divider (y={divider_box['y']}) "
                    f"and above settlement line (y={settlement_box['y']})"
                )

            assert_no_horizontal_overflow(page, "desktop-by-cycle-backdated-divider")
            maybe_shot(page, shot_dir, "backdated_divider_by_cycle_desktop.png", full_page=True)

            # 4. Switch to Chronological view: no Backdated divider and no per-card Backdated badges.
            page.get_by_role("button", name="Chronological").click()
            expect(page.locator('[data-ledger-view="chronological"]')).to_be_visible()
            expect(page.locator(".backdated-divider")).to_have_count(0)
            expect(page.locator(".ledger-card .badge", has_text="Backdated")).to_have_count(0)
            expect(
                page.locator(".month-divider", has_text=re.compile(r"September 2026", re.I))
            ).to_have_count(1)
            expect(
                page.locator(".month-divider", has_text=re.compile(r"October 2026", re.I))
            ).to_have_count(1)
            expect(page.locator(".ledger-card").filter(has_text="Sam Solo Backdated").first).to_be_visible()
            expect(page.locator(".ledger-card").filter(has_text="Toll Partial Credit").first).to_be_visible()

            # 5. Switch back to By cycle and verify mobile layout has zero horizontal overflow.
            page.get_by_role("button", name="By cycle").click()
            expect(page.locator('.backdated-divider[role="separator"]')).to_have_count(1)
            expect(
                page.locator(".month-divider", has_text=re.compile(r"(September|October) 2026", re.I))
            ).to_have_count(0)

            page.set_viewport_size({"width": 390, "height": 844})
            backdated_divider.scroll_into_view_if_needed()
            assert_no_horizontal_overflow(page, "mobile-by-cycle-backdated-divider")
            maybe_shot(page, shot_dir, "backdated_divider_by_cycle_mobile.png", full_page=True)

            ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    shot_dir = get_shot_dir()
    with run_server(
        temp_prefix="splitledger_e2e_backdated_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        run_tests(srv.base_url, shot_dir)
        print("PASS: test_backdated_divider_ui.py")
        return 0


def test_backdated_divider_ui() -> None:
    assert main() == 0


if __name__ == "__main__":
    raise SystemExit(main())
