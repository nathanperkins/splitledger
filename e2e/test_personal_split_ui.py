#!/usr/bin/env python3
"""Playwright E2E tests for the dedicated Personal split mode (#179)."""

from __future__ import annotations

import re

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server, wait_for_animations


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_personal_",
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
            # Sign in as Alex on the dev login screen.
            alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
            if alex_btn.is_visible():
                alex_btn.click()
                page.wait_for_load_state("networkidle")

            # Record initial balance text from the balance banner.
            bal_banner = page.locator(".balance-amount").first
            expect(bal_banner).to_be_visible()
            initial_balance = bal_banner.inner_text().strip()

            # Open Add Expense dialog and create a Personal expense.
            page.get_by_role("button", name="+ Add Expense").click()
            dlg = page.get_by_role("dialog", name="Add Expense")
            expect(dlg).to_be_visible()

            dlg.get_by_label("Payee").fill("Guitar Center")
            dlg.get_by_label("Description").fill("New strings")
            dlg.get_by_label(re.compile(r"Amount")).fill("40.00")

            # Verify invalid hidden SplitEditor input (percent > 100) auto-expands More options instead of failing silently.
            dlg.get_by_role("button", name="More options").click()
            override_cb = dlg.get_by_label(re.compile(r"Override group default split"))
            override_cb.check()
            dlg.get_by_role("button", name="Percent").click()
            pct_input = dlg.locator("input[type='number']").first
            pct_input.fill("120")
            more_toggle = dlg.get_by_role("button", name="More options")
            more_toggle.click()
            expect(more_toggle).to_have_attribute("aria-expanded", "false")
            expect(dlg.locator("#add-exp-more-options")).to_be_hidden()
            dlg.get_by_role("button", name="Add Expense").click()
            expect(dlg).to_be_visible()
            expect(more_toggle).to_have_attribute("aria-expanded", "true")
            expect(pct_input).to_be_focused()

            personal_btn = dlg.get_by_role("button", name="Personal")
            expect(personal_btn).to_be_visible()
            personal_btn.click()
            expect(personal_btn).to_have_attribute("aria-pressed", "true")
            expect(dlg.get_by_text("100% assigned to Alex")).to_be_visible()
            expect(dlg.get_by_text("$0.00 balance impact")).to_be_visible()
            # Participant checkboxes should be hidden in Personal mode.
            expect(dlg.locator(".checkbox-row")).to_have_count(0)

            maybe_shot(page, shot_dir, "personal_add_dialog_light.png")

            dlg.get_by_role("button", name="Add Expense").click()
            expect(dlg).to_be_hidden()

            # Verify card appears with Personal badge and No balance impact.
            card = page.locator(".ledger-card", has_text="Guitar Center").first
            expect(card).to_be_visible()
            expect(card.locator(".badge", has_text="Personal")).to_be_visible()
            expect(card.get_by_text("No balance impact")).to_be_visible()

            # Balance must remain identical after adding a Personal expense.
            expect(bal_banner).to_have_text(initial_balance)

            card.scroll_into_view_if_needed()
            expect(card).to_be_in_viewport()
            wait_for_animations(page, "body")
            maybe_shot(page, shot_dir, "personal_ledger_desktop_light.png")

            # Dark mode desktop screenshot.
            page.emulate_media(color_scheme="dark")
            page.wait_for_function("() => window.matchMedia('(prefers-color-scheme: dark)').matches")
            card.scroll_into_view_if_needed()
            expect(card).to_be_in_viewport()
            wait_for_animations(page, "body")
            maybe_shot(page, shot_dir, "personal_ledger_desktop_dark.png")

            # Mobile 390px screenshot + overflow check.
            page.emulate_media(color_scheme="light")
            page.set_viewport_size({"width": 390, "height": 844})
            page.wait_for_function(
                "() => window.matchMedia('(prefers-color-scheme: light)').matches && window.innerWidth === 390"
            )
            card.scroll_into_view_if_needed()
            expect(card).to_be_in_viewport()
            wait_for_animations(page, "body")
            overflow = page.evaluate(
                "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
            )
            assert overflow["scrollWidth"] <= overflow["innerWidth"], f"mobile overflow: {overflow}"
            maybe_shot(page, shot_dir, "personal_ledger_mobile_light.png")

            # Open ItemDetailView, verify Personal cue, switch to Equal, then back to Personal.
            page.set_viewport_size({"width": 1280, "height": 900})
            card.click()
            expect(page.locator(".detail-title", has_text="New strings")).to_be_visible()
            expect(page.get_by_text("Personal · No balance impact")).to_be_visible()

            page.get_by_role("button", name="Edit").first.click()
            page.get_by_role("button", name="Equal").click()
            # Switching from Personal to Equal must select all members, not just the payer.
            expect(page.locator(".split-summary-box")).to_contain_text("Alex: $20.00")
            expect(page.locator(".split-summary-box")).to_contain_text("Sam: $20.00")
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Personal · No balance impact")).to_have_count(0)

            page.get_by_role("button", name="← Back to Ledger").click()
            expect(bal_banner).not_to_have_text(initial_balance)
            card = page.locator(".ledger-card", has_text="Guitar Center").first
            card.click()
            expect(page.locator(".detail-title", has_text="New strings")).to_be_visible()

            page.get_by_role("button", name="Edit").first.click()
            page.get_by_role("button", name="Personal").click()
            expect(page.get_by_text("100% assigned to Alex")).to_be_visible()
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Personal · No balance impact")).to_be_visible()

            # Return to ledger and confirm balance still matches initial.
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(bal_banner).to_have_text(initial_balance)

            browser.close()

        assert not console_errors, f"console errors: {console_errors}"
        assert not page_errors, f"page errors: {page_errors}"
        print("PASS: test_personal_split_ui.py")


def test_personal_split_ui() -> None:
    run()


if __name__ == "__main__":
    run()
