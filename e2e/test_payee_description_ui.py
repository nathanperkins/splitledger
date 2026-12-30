#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Separate Payee & Description (Issue #22)."""

from __future__ import annotations

import pathlib

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def save_shot(page: Page, shot_dir: pathlib.Path | None, filename: str) -> None:
    maybe_shot(page, shot_dir, filename, full_page=True)


def run() -> None:
    shot_dir = get_shot_dir()

    console_errors: list[str] = []
    page_errors: list[str] = []
    bad_responses: list[str] = []

    with run_server(temp_prefix="splitledger-payee-e2e-") as srv:
        base_url = srv.base_url

        with sync_playwright() as p:
            browser = p.chromium.launch()
            ctx = browser.new_context(
                viewport={"width": 1280, "height": 860},
                color_scheme="light",
            )
            page = ctx.new_page()
            attach_error_listeners(
                page,
                console_errors,
                page_errors,
                bad_responses=bad_responses,
                fail_on_http_statuses=(403, 404, 500),
            )

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex").click()
            expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible()
            assert_no_horizontal_overflow(
                page, "desktop initial light", tolerance=1, use_client_width=True
            )

            # 1. Submitting with both Payee and Description blank shows inline error & focuses Payee.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.get_by_role("dialog")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-amount").fill("10.00")
            dialog.get_by_role("button", name="Add Expense").click()
            expect(dialog.get_by_role("alert")).to_contain_text(
                "Enter a payee, a description, or both."
            )
            expect(dialog.locator("#add-exp-payee")).to_be_focused()
            expect(dialog.locator("#add-exp-payee")).to_have_attribute("aria-invalid", "true")

            # 2. Payee: "Target" alone suggests Shopping, then typing "Ibuprofen & bandages"
            #    transitions to Health and clears the lingering validation alert.
            dialog.locator("#add-exp-payee").fill("Target")
            expect(dialog.get_by_role("alert")).to_have_count(0)
            expect(dialog.locator("#add-exp-payee")).to_have_attribute("aria-invalid", "false")
            expect(dialog.locator("#add-exp-category option[value='']")).to_contain_text(
                "suggest: Shopping"
            )
            dialog.locator("#add-exp-desc").fill("Ibuprofen & bandages")
            dialog.locator("#add-exp-amount").fill("18.50")
            expect(dialog.locator("#add-exp-category option[value='']")).to_contain_text(
                "suggest: Health"
            )
            save_shot(page, shot_dir, "desktop-payee-add-dialog-light.png")

            dialog.get_by_role("button", name="Add Expense").click()
            expect(dialog).to_be_hidden()

            med_card = page.locator(".ledger-card").filter(
                has_text="Ibuprofen & bandages"
            ).first
            expect(med_card).to_be_visible()
            expect(med_card).to_contain_text("Target")
            expect(med_card.locator(".badge-category")).to_have_text("Health")

            # 3. Payee-only expense ("Blue Bottle", blank description) succeeds without duplicating text.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.get_by_role("dialog")
            dialog.locator("#add-exp-payee").fill("Blue Bottle")
            dialog.locator("#add-exp-desc").fill("")
            dialog.locator("#add-exp-amount").fill("12.00")
            dialog.get_by_role("button", name="Add Expense").click()
            expect(dialog).to_be_hidden()

            bb_card = (
                page.locator(".ledger-card")
                .filter(has_text="Blue Bottle")
                .filter(has_text="$12.00")
                .first
            )
            expect(bb_card).to_be_visible()
            bb_title = bb_card.locator(".card-title-row").inner_text()
            assert bb_title.count("Blue Bottle") == 1, (
                f"Expected Blue Bottle once without duplication, got {bb_title!r}"
            )

            # 3b. Equal payee + description (case-insensitive) renders once without duplication.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.get_by_role("dialog")
            dialog.locator("#add-exp-payee").fill("Target")
            dialog.locator("#add-exp-desc").fill("target")
            dialog.locator("#add-exp-amount").fill("9.99")
            dialog.get_by_role("button", name="Add Expense").click()
            expect(dialog).to_be_hidden()
            dup_card = (
                page.locator(".ledger-card")
                .filter(has_text="$9.99")
                .first
            )
            expect(dup_card).to_be_visible()
            dup_title = dup_card.locator(".card-title-row").inner_text()
            assert dup_title.lower().count("target") == 1, (
                f"Expected equal payee/desc deduplicated once, got {dup_title!r}"
            )

            save_shot(page, shot_dir, "desktop-payee-ledger-light.png")
            assert_no_horizontal_overflow(
                page, "desktop ledger light", tolerance=1, use_client_width=True
            )

            # 4. Search matches payee!
            search_input = page.get_by_role("searchbox")
            search_input.fill("Target")
            expect(med_card).to_be_visible()
            expect(bb_card).to_have_count(0)
            search_input.fill("")

            # 5. Edit payee & description in ItemDetailView; refuse both blank; verify dark mode + Activity Log.
            med_card.locator(".card-click").click()
            expect(page.locator(".detail-payee")).to_have_text("Target")
            expect(page.get_by_role("heading", name="Ibuprofen & bandages")).to_be_visible()

            page.get_by_role("button", name="Edit").click()
            page.locator("#edit-payee").fill("")
            page.locator("#edit-desc").fill("")
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_role("alert")).to_contain_text(
                "Enter a payee, a description, or both."
            )
            expect(page.locator("#edit-payee")).to_be_focused()
            expect(page.locator("#edit-payee")).to_have_attribute("aria-invalid", "true")

            page.locator("#edit-payee").fill("CVS Pharmacy")
            expect(page.locator("#edit-payee")).to_have_attribute("aria-invalid", "false")
            page.locator("#edit-desc").fill("First aid kit")
            page.get_by_role("button", name="Save Changes").click()

            expect(page.locator(".detail-payee")).to_have_text("CVS Pharmacy")
            expect(page.get_by_role("heading", name="First aid kit")).to_be_visible()

            page.emulate_media(color_scheme="dark")
            # Wait deterministically for CSS custom properties & 120ms button transitions to fully finish.
            page.wait_for_function(
                """() => {
                    const bodyBg = getComputedStyle(document.body).backgroundColor;
                    const btn = document.querySelector('.btn:not(.btn-primary):not(.btn-danger):not(.btn-secondary)');
                    const btnBg = btn ? getComputedStyle(btn).backgroundColor : '';
                    const activeAnims = document.getAnimations({ subtree: true }).length;
                    return bodyBg === 'rgb(22, 20, 18)' && btnBg === 'rgb(33, 30, 26)' && activeAnims === 0;
                }""",
                timeout=5000,
            )
            btn_bg = page.evaluate(
                "() => getComputedStyle(document.querySelector('.btn:not(.btn-primary):not(.btn-danger):not(.btn-secondary)')).backgroundColor"
            )
            print(f"Dark mode settled: body=rgb(22, 20, 18), .btn={btn_bg}")
            save_shot(page, shot_dir, "desktop-payee-detail-dark.png")
            assert_no_horizontal_overflow(
                page, "desktop detail dark", tolerance=1, use_client_width=True
            )

            # Check Activity Log records payee change from Target -> CVS Pharmacy in expanded details.
            page.get_by_role("button", name="← Back").click()
            page.get_by_role("tab", name="Activity").click()
            expect(page.get_by_text("CVS Pharmacy").first).to_be_visible()
            page.get_by_role("button", name="Details for Alex edited CVS Pharmacy — First aid kit").click()
            details_panel = page.locator("article").filter(
                has_text="Alex edited CVS Pharmacy — First aid kit"
            ).first
            expect(details_panel).to_be_visible()
            expect(details_panel).to_contain_text("Payee")
            expect(details_panel).to_contain_text("Target")
            expect(details_panel).to_contain_text("CVS Pharmacy")

            # 6. Mobile viewport check (390x844): ledger, Add Expense dialog, and Detail view.
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="light",
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors, bad_responses=bad_responses, fail_on_http_statuses=(403, 404, 500))
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Alex").click()
            mobile_card = mpage.locator(".ledger-card").filter(has_text="First aid kit").first
            expect(mobile_card).to_be_visible()
            assert_no_horizontal_overflow(
                mpage, "mobile ledger", tolerance=1, use_client_width=True
            )
            save_shot(mpage, shot_dir, "mobile-payee-ledger.png")

            mpage.get_by_role("button", name="+ Add Expense").click()
            expect(mpage.get_by_role("dialog")).to_be_visible()
            assert_no_horizontal_overflow(
                mpage, "mobile add expense dialog", tolerance=1, use_client_width=True
            )
            mpage.keyboard.press("Escape")
            expect(mpage.get_by_role("dialog")).to_have_count(0)

            mobile_card.locator(".card-click").click()
            expect(mpage.locator(".detail-payee")).to_have_text("CVS Pharmacy")
            assert_no_horizontal_overflow(
                mpage, "mobile detail view", tolerance=1, use_client_width=True
            )

            browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    assert not bad_responses, f"Unexpected HTTP errors: {bad_responses}"
    print("PASS: test_payee_description_ui.py")


def test_payee_description_ui() -> None:
    run()


if __name__ == "__main__":
    run()
