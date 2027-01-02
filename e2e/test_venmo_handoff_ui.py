#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Venmo two-step handoff and return-reminder banner."""

from __future__ import annotations

import datetime
import pathlib
import re

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)

PRIMARY_BTN_RE = re.compile(r"\bbtn-primary\b")
HANDOFF_KEY_PREFIX = "splitledger:venmo_handoff_v1:"


def _read_handoff_keys(page: Page) -> list[str]:
    return page.evaluate(
        """(prefix) => {
            const keys = [];
            for (let i = 0; i < window.localStorage.length; i += 1) {
                const k = window.localStorage.key(i);
                if (k && k.startsWith(prefix)) keys.push(k);
            }
            return keys;
        }""",
        HANDOFF_KEY_PREFIX,
    )


def _launch_venmo_web(page: Page, dialog) -> None:
    web_link = dialog.get_by_role("link", name="Open Venmo Web")
    with page.expect_popup() as popup_info:
        web_link.click()
    popup = popup_info.value
    expect(dialog.get_by_text("Step 2 · Confirm in SplitLedger")).to_be_visible()
    expect(dialog.locator('[role="status"]').last).to_contain_text("Venmo opened")
    popup.close()
    page.bring_to_front()
    page.evaluate("() => window.dispatchEvent(new Event('focus'))")
    expect(dialog.locator('[role="status"]').last).to_contain_text("Welcome back")


def _fulfill_external_venmo(route) -> None:
    route.fulfill(status=200, content_type="text/html", body="<!doctype html><title>Venmo</title>")


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Mobile flow (390x844): Step 1 -> Step 2 -> reload -> Return Banner ---
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="dark")
            mctx.route("https://venmo.com/**", _fulfill_external_venmo)
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Sam").click()
            expect(mpage.locator(".balance-amount")).to_have_text("$158.10 you owe")

            mpage.get_by_role("button", name="Settle Up (Venmo)").click()
            mdlg = mpage.locator("dialog[open]")
            expect(mdlg.get_by_text("Step 1 · Pay in Venmo")).to_be_visible()
            m_app_link = mdlg.get_by_role("link", name="Open Venmo App")
            expect(m_app_link).to_have_class(PRIMARY_BTN_RE)
            assert (m_app_link.get_attribute("href") or "").startswith("venmo://paycharge?")
            expect(mdlg.get_by_text("Venmo won't redirect back automatically")).to_be_visible()
            mdlg.locator(".venmo-box").scroll_into_view_if_needed()
            assert_no_horizontal_overflow(mpage, "mobile-venmo-step1")
            maybe_shot(mpage, shot_dir, "after-mobile-settle-step1.png", full_page=False)

            _launch_venmo_web(mpage, mdlg)
            expect(m_app_link).not_to_have_class(PRIMARY_BTN_RE)
            expect(mdlg.get_by_role("button", name="Mark as Settled")).to_have_class(PRIMARY_BTN_RE)
            mdlg.locator(".venmo-box").scroll_into_view_if_needed()
            assert len(_read_handoff_keys(mpage)) == 1
            assert_no_horizontal_overflow(mpage, "mobile-venmo-step2")
            maybe_shot(mpage, shot_dir, "in-action-mobile-settle-step2.png", full_page=False)

            # Simulate mobile OS reloading the PWA after switching back from Venmo
            mpage.reload(wait_until="networkidle")
            m_banner = mpage.locator(".venmo-return-banner")
            expect(m_banner).to_be_visible()
            expect(m_banner).to_contain_text("Finish Venmo settlement?")
            expect(m_banner).to_contain_text("Alex")
            expect(m_banner).to_contain_text("@alex-demo")
            expect(m_banner).to_contain_text("$158.10")
            assert_no_horizontal_overflow(mpage, "mobile-venmo-return-banner")
            maybe_shot(mpage, shot_dir, "in-action-mobile-return-banner.png", full_page=False)

            m_banner.get_by_role("button", name="Dismiss").click()
            expect(m_banner).to_have_count(0)
            assert len(_read_handoff_keys(mpage)) == 0
            mctx.close()

            # --- 2. Desktop flow (1280x800): Step 1 -> Step 2 -> reload -> Edit Details -> 1-tap settle ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="dark")
            ctx.route("https://venmo.com/**", _fulfill_external_venmo)
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)
            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Sam").click()
            expect(page.locator(".balance-amount")).to_have_text("$158.10 you owe")

            page.get_by_role("button", name="Settle Up (Venmo)").click()
            dlg = page.locator("dialog[open]")
            expect(dlg.get_by_text("Step 1 · Pay in Venmo")).to_be_visible()
            app_link = dlg.get_by_role("link", name="Open Venmo App")
            expect(app_link).to_have_class(PRIMARY_BTN_RE)
            assert_no_horizontal_overflow(page, "desktop-venmo-step1")
            maybe_shot(page, shot_dir, "after-desktop-settle-step1.png", full_page=False)

            _launch_venmo_web(page, dlg)
            expect(app_link).not_to_have_class(PRIMARY_BTN_RE)
            expect(dlg.get_by_role("button", name="Mark as Settled")).to_have_class(PRIMARY_BTN_RE)
            assert len(_read_handoff_keys(page)) == 1
            maybe_shot(page, shot_dir, "in-action-desktop-settle-step2.png", full_page=False)

            page.reload(wait_until="networkidle")
            banner = page.locator(".venmo-return-banner")
            expect(banner).to_be_visible()
            expect(banner).to_contain_text("Finish Venmo settlement?")
            expect(banner).to_contain_text("$158.10")
            assert_no_horizontal_overflow(page, "desktop-venmo-return-banner")
            maybe_shot(page, shot_dir, "in-action-desktop-return-banner.png", full_page=False)

            # Edit Details re-opens dialog prefilled in Step 2 ("Welcome back")
            banner.get_by_role("button", name="Edit Details").click()
            expect(dlg).to_be_visible()
            expect(dlg.get_by_label("Amount ($)")).to_have_value("158.10")
            expect(dlg.get_by_text("Step 2 · Confirm in SplitLedger")).to_be_visible()
            expect(dlg.locator('[role="status"]').last).to_contain_text("Welcome back")
            page.keyboard.press("Escape")
            expect(dlg).to_have_count(0)
            expect(banner).to_be_visible()

            # 1-tap settle posts the settlement and clears localStorage
            banner.get_by_role("button", name="Mark $158.10 as Settled").click()
            expect(banner).to_have_count(0)
            expect(page.get_by_text("✓ All settled up")).to_be_visible()
            assert len(_read_handoff_keys(page)) == 0
            page.reload(wait_until="networkidle")
            expect(banner).to_have_count(0)
            expect(page.get_by_text("✓ All settled up")).to_be_visible()

            # --- 3. Duplicate-payment safeguard when partner settles first ---
            alex_ctx = browser.new_context(viewport={"width": 1280, "height": 800})
            alex_page = alex_ctx.new_page()
            attach_error_listeners(alex_page, console_errors, page_errors)
            alex_page.goto(base_url, wait_until="networkidle")
            alex_page.get_by_role("button", name="Alex").click()
            expect(alex_page.get_by_text("Your Balance ·")).to_be_visible()

            groups_resp = alex_ctx.request.get(f"{base_url}/api/groups")
            assert groups_resp.ok
            household = next(g for g in groups_resp.json()["groups"] if g["name"] == "Household")
            gid = household["id"]
            detail_resp = alex_ctx.request.get(f"{base_url}/api/groups/{gid}")
            assert detail_resp.ok
            members = detail_resp.json()["members"]
            alex_id = next(m["id"] for m in members if m["name"] == "Alex")
            sam_id = next(m["id"] for m in members if m["name"] == "Sam")
            today = datetime.date.today().isoformat()

            exp_resp = alex_ctx.request.post(
                f"{base_url}/api/groups/{gid}/expenses",
                data={
                    "payee": "Cafe",
                    "description": "Venmo safeguard coffee",
                    "expense_date": today,
                    "amount_minor": 4000,
                    "currency": "USD",
                    "paid_by_user_id": alex_id,
                    "split_mode": "equal",
                    "participants": [alex_id, sam_id],
                },
            )
            assert exp_resp.ok, exp_resp.text()

            page.reload(wait_until="networkidle")
            expect(page.locator(".balance-amount")).to_have_text("$20.00 you owe")
            page.get_by_role("button", name="Settle Up (Venmo)").click()
            expect(dlg.get_by_text("Step 1 · Pay in Venmo")).to_be_visible()
            _launch_venmo_web(page, dlg)
            page.keyboard.press("Escape")
            expect(dlg).to_have_count(0)
            assert len(_read_handoff_keys(page)) == 1

            # Partner records the $20.00 settlement before Sam confirms the reminder
            settle_resp = alex_ctx.request.post(
                f"{base_url}/api/groups/{gid}/settlements",
                data={
                    "from_user_id": sam_id,
                    "to_user_id": alex_id,
                    "amount_minor": 2000,
                    "currency": "USD",
                    "method": "venmo",
                    "settled_date": today,
                },
            )
            assert settle_resp.ok, settle_resp.text()
            alex_ctx.close()

            page.reload(wait_until="networkidle")
            expect(banner).to_be_visible()
            expect(banner).to_contain_text("Venmo reminder — balance already settled")
            expect(banner.get_by_role("button", name="Mark $20.00 as Settled")).to_have_count(0)
            expect(banner.get_by_role("button", name="Review in Settle Up")).to_be_visible()
            expect(banner.get_by_role("button", name="Dismiss")).to_have_class(PRIMARY_BTN_RE)
            assert_no_horizontal_overflow(page, "desktop-venmo-already-settled")
            maybe_shot(page, shot_dir, "in-action-desktop-already-settled-banner.png", full_page=False)

            # Opening Review in Settle Up preserves the duplicate-payment warning inside the dialog
            banner.get_by_role("button", name="Review in Settle Up").click()
            expect(dlg).to_be_visible()
            expect(dlg.locator(".alert-warn")).to_contain_text("already settled")
            expect(dlg.locator(".venmo-status-note")).to_contain_text("already settled")
            page.keyboard.press("Escape")
            expect(dlg).to_have_count(0)

            banner.get_by_role("button", name="Dismiss").click()
            expect(banner).to_have_count(0)
            assert len(_read_handoff_keys(page)) == 0
            page.reload(wait_until="networkidle")
            expect(banner).to_have_count(0)
            ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    shot_dir = get_shot_dir()
    with run_server(
        temp_prefix="splitledger-venmo-handoff-e2e-",
        db_name="test.db",
    ) as srv:
        run_tests(srv.base_url, shot_dir)
        print("PASS: All Venmo handoff Playwright E2E checks passed with 0 console/page errors.")
        if shot_dir:
            print(f"Screenshots saved under {shot_dir}")
    return 0


def test_venmo_handoff_ui() -> None:
    assert main() == 0


if __name__ == "__main__":
    raise SystemExit(main())
