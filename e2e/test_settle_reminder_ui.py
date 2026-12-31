#!/usr/bin/env python3
"""Playwright E2E tests for client-side settle-up reminders and deep links."""

from __future__ import annotations

import pathlib
import re

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    ROOT,
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def sign_in_dev_user(page: Page, user_name: str) -> None:
    btn = page.get_by_role("button", name=re.compile(rf"^{re.escape(user_name)}\b"))
    expect(btn).to_be_visible(timeout=10000)
    btn.click()


def seed_groups(page: Page, base_url: str) -> dict[str, str]:
    """Seed a 2-person group and a 3-person group via authenticated API calls."""
    page.goto(base_url, wait_until="networkidle")
    sign_in_dev_user(page, "Alex")
    page.wait_for_url("**/groups/*/ledger", timeout=10000)

    return page.evaluate(
        """async (baseUrl) => {
            const getJson = async (path) => {
                const r = await fetch(`${baseUrl}${path}`);
                const txt = await r.text();
                if (!r.ok) throw new Error(`${path} failed (${r.status}): ${txt}`);
                return JSON.parse(txt);
            };
            const postJson = async (path, body) => {
                const r = await fetch(`${baseUrl}${path}`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(body),
                });
                const txt = await r.text();
                if (!r.ok) throw new Error(`${path} failed (${r.status}): ${txt}`);
                return JSON.parse(txt);
            };

            const devUsers = (await getJson('/api/auth/dev-users')).users;
            const alex = devUsers.find(u => u.name.toLowerCase().includes('alex'));
            const sam = devUsers.find(u => u.name.toLowerCase().includes('sam'));
            const jordan = devUsers.find(u => u.name.toLowerCase().includes('jordan'));
            if (!alex || !sam || !jordan) {
                throw new Error(`Expected Alex, Sam, and Jordan dev users, got: ${JSON.stringify(devUsers)}`);
            }

            // Ensure Alex has a Venmo handle so we can assert it is omitted from reminder text.
            const meResp = await fetch(`${baseUrl}/api/auth/me`, {
                method: 'PATCH',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ name: alex.name, venmo_handle: 'alex-demo' }),
            });
            if (!meResp.ok) {
                throw new Error(`/api/auth/me failed (${meResp.status}): ${await meResp.text()}`);
            }

            // 1. 2-person group: Alex pays $85.00 split equally -> Sam owes Alex $42.50.
            const duo = await postJson('/api/groups', {
                name: 'Reminder Duo',
                currency: 'USD',
                member_ids: [sam.id],
            });
            await postJson(`/api/groups/${duo.id}/expenses`, {
                payee: 'Duo Market',
                description: 'Shared groceries',
                expense_date: '2026-12-20',
                amount_minor: 8500,
                currency: 'USD',
                paid_by_user_id: alex.id,
                split_mode: 'equal',
                participants: [alex.id, sam.id],
                category: 'Groceries',
            });

            // 2. 3-person group with seeded dev users Alex, Sam, and Jordan.
            const trio = await postJson('/api/groups', {
                name: 'Reminder Trio',
                currency: 'USD',
                member_ids: [sam.id, jordan.id],
            });
            // Alex +10, Sam +20, Jordan -30 -> Jordan pays Sam $20 (third-party) & Jordan pays Alex $10.
            await postJson(`/api/groups/${trio.id}/expenses`, {
                payee: 'Coffee Run',
                expense_date: '2026-12-21',
                amount_minor: 2000,
                currency: 'USD',
                paid_by_user_id: alex.id,
                split_mode: 'equal',
                participants: [alex.id, sam.id],
            });
            await postJson(`/api/groups/${trio.id}/expenses`, {
                payee: 'Train Tickets',
                expense_date: '2026-12-21',
                amount_minor: 6000,
                currency: 'USD',
                paid_by_user_id: sam.id,
                split_mode: 'equal',
                participants: [sam.id, jordan.id],
            });

            return {
                duoId: duo.id,
                trioId: trio.id,
                alexId: alex.id,
                samId: sam.id,
                jordanId: jordan.id,
            };
        }""",
        base_url,
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            ctx = browser.new_context(
                viewport={"width": 1280, "height": 800},
                permissions=["clipboard-read", "clipboard-write"],
            )
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            ids = seed_groups(page, base_url)
            duo_id = ids["duoId"]
            trio_id = ids["trioId"]
            alex_id = ids["alexId"]

            # 1. 2-person group as creditor (Alex)
            page.goto(f"{base_url}/groups/{duo_id}/ledger", wait_until="networkidle")
            balance_card = page.locator(".balance-card")
            expect(balance_card.get_by_role("button", name="Remind to Settle")).to_be_visible()
            expect(balance_card.get_by_role("button", name="Record Payment")).to_be_visible()
            expect(balance_card.locator(".quick-actions button")).to_have_count(2)
            expect(page.locator(".share-link-btn")).to_have_count(0)
            assert_no_horizontal_overflow(page, "duo-ledger-desktop")

            # Open Remind to Settle modal and verify message, link, edit + reset, copy
            balance_card.get_by_role("button", name="Remind to Settle").click()
            remind_dialog = page.locator("dialog[open]", has_text="Remind to Settle")
            expect(remind_dialog).to_be_visible()

            expected_url = f"{base_url}/groups/{duo_id}/ledger?action=settle&to={alex_id}"
            expected_msg = (
                "Hey Sam! Friendly reminder to settle up $42.50 for Reminder Duo on "
                f"SplitLedger: {expected_url}"
            )
            textarea = remind_dialog.locator("textarea")
            expect(textarea).to_have_value(expected_msg)
            assert "@" not in textarea.input_value(), f"Venmo handle leaked: {textarea.input_value()}"
            assert "alex-demo" not in textarea.input_value(), (
                f"Venmo handle leaked: {textarea.input_value()}"
            )

            remind_dialog.get_by_role("button", name="Copy Link").click()
            expect(remind_dialog.locator("button[data-copied]", has_text="Copied")).to_be_visible()
            copied_url = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_url == expected_url, f"copied_url = {copied_url!r}, want {expected_url!r}"

            # Edit message, verify Reset button appears and restores default
            textarea.fill("Custom nudge for Sam")
            reset_btn = remind_dialog.get_by_role("button", name="Reset")
            expect(reset_btn).to_be_visible()
            reset_btn.click()
            expect(textarea).to_have_value(expected_msg)
            expect(reset_btn).to_have_count(0)

            remind_dialog.get_by_role("button", name="Copy Message").click()
            expect(
                remind_dialog.locator("button.btn-primary[data-copied]", has_text="Copied")
            ).to_be_visible()
            copied_msg = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_msg == expected_msg, f"copied_msg = {copied_msg!r}"
            assert_no_horizontal_overflow(page, "remind-dialog-desktop", check_dialog=True)
            maybe_shot(page, shot_dir, "remind_dialog_desktop.png")

            remind_dialog.get_by_role("button", name="Done").click()
            expect(remind_dialog).to_have_count(0)

            # 2. Record Payment (SettleUpDialog) as creditor shows .remind-box + Customize…
            balance_card.get_by_role("button", name="Record Payment").click()
            settle_dialog = page.locator("dialog[open]", has_text="Record Payment")
            expect(settle_dialog).to_be_visible()
            remind_box = settle_dialog.locator(".remind-box")
            expect(remind_box).to_be_visible()
            expect(remind_box.get_by_role("button", name="Copy Reminder")).to_be_visible()
            expect(remind_box.get_by_role("button", name="Copy Link")).to_be_visible()

            remind_box_wraps = remind_box.locator(".venmo-links .copy-wrap")
            remind_box.get_by_role("button", name="Copy Link").click()
            expect(remind_box_wraps.nth(1).locator("button[data-copied]", has_text="Copied")).to_be_visible()
            assert page.evaluate("() => navigator.clipboard.readText()") == expected_url

            remind_box.get_by_role("button", name="Copy Reminder").click()
            expect(remind_box_wraps.nth(0).locator("button[data-copied]", has_text="Copied")).to_be_visible()
            assert page.evaluate("() => navigator.clipboard.readText()") == expected_msg

            settle_dialog.locator("#settle-amount").fill("20.00")
            remind_box.get_by_role("button", name="Customize…").click()
            nested_remind = page.locator("dialog[open]", has_text="Remind to Settle")
            expect(nested_remind).to_be_visible()
            expect(nested_remind.locator("textarea")).to_have_value(
                "Hey Sam! Friendly reminder to settle up $20.00 for Reminder Duo on "
                f"SplitLedger: {expected_url}"
            )
            page.keyboard.press("Escape")
            expect(nested_remind).to_have_count(0)
            expect(settle_dialog).to_be_visible()
            settle_dialog.get_by_role("button", name="Cancel").click()
            discard = page.locator("dialog[open]", has_text="Discard")
            if discard.count() > 0:
                discard.get_by_role("button", name="Discard").click()
            expect(settle_dialog).to_have_count(0)

            # 3. 3-person group: third-party chip is static; owed-to-you chip is clickable
            page.goto(f"{base_url}/groups/{trio_id}/ledger", wait_until="networkidle")
            expect(page.locator(".balance-card .transfer-row")).to_be_visible()
            # Jordan pays Sam $20.00 is a static span (not a button)
            expect(
                page.locator(".balance-card span.transfer-chip", has_text="Jordan pays Sam")
            ).to_be_visible()
            expect(
                page.locator(".balance-card button.transfer-chip-action", has_text="Jordan pays Sam")
            ).to_have_count(0)
            # Jordan pays you $10.00 is interactive
            jordan_chip = page.locator(
                ".balance-card button.transfer-chip-action", has_text="Jordan pays you"
            )
            expect(jordan_chip).to_be_visible()
            jordan_chip.click()
            jordan_remind = page.locator("dialog[open]", has_text="Remind to Settle")
            expect(jordan_remind).to_be_visible()
            expect(jordan_remind.locator("textarea")).to_contain_text("Hey Jordan!")
            expect(jordan_remind.locator("textarea")).to_contain_text("$10.00")
            jordan_remind.get_by_role("button", name="Done").click()
            expect(jordan_remind).to_have_count(0)

            # Add an expense so BOTH Sam and Jordan owe Alex -> verify picker chips
            page.evaluate(
                """async ({ baseUrl, trioId, alexId, samId, jordanId }) => {
                    const r = await fetch(`${baseUrl}/api/groups/${trioId}/expenses`, {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify({
                            payee: 'Group Dinner',
                            expense_date: '2026-12-22',
                            amount_minor: 9000,
                            currency: 'USD',
                            paid_by_user_id: alexId,
                            split_mode: 'equal',
                            participants: [alexId, samId, jordanId],
                        }),
                    });
                    if (!r.ok) throw new Error(await r.text());
                }""",
                {
                    "baseUrl": base_url,
                    "trioId": trio_id,
                    "alexId": alex_id,
                    "samId": ids["samId"],
                    "jordanId": ids["jordanId"],
                },
            )
            page.goto(f"{base_url}/groups/{trio_id}/ledger", wait_until="networkidle")
            sam_chip = page.locator(
                ".balance-card button.transfer-chip-action", has_text="Sam pays you"
            )
            expect(sam_chip).to_be_visible()

            # Mobile overflow check on 3-person BalanceCard before opening modal
            page.set_viewport_size({"width": 390, "height": 844})
            assert_no_horizontal_overflow(page, "trio-balance-mobile")

            sam_chip.click()
            multi_remind = page.locator("dialog[open]", has_text="Remind to Settle")
            expect(multi_remind.get_by_role("button", name=re.compile(r"^Sam "))).to_have_attribute(
                "aria-pressed", "true"
            )
            expect(multi_remind.locator("textarea")).to_contain_text("Hey Sam!")
            expect(multi_remind.locator("textarea")).to_contain_text("$10.00")
            multi_remind.get_by_role("button", name=re.compile(r"^Jordan ")).click()
            expect(multi_remind.locator("textarea")).to_contain_text("Hey Jordan!")
            expect(multi_remind.locator("textarea")).to_contain_text("$60.00")

            # Mobile overflow check on multi-recipient modal (including inside dialog)
            assert_no_horizontal_overflow(page, "remind-multi-mobile", check_dialog=True)
            maybe_shot(page, shot_dir, "remind_multi_mobile.png")
            multi_remind.get_by_role("button", name="Done").click()

            ctx.close()

            # 4. Signed-out debtor (Sam) opens copied deep link, signs in, auto-opens Settle Up
            sam_ctx = browser.new_context(
                viewport={"width": 1280, "height": 800},
                permissions=["clipboard-read", "clipboard-write"],
            )
            sam_page = sam_ctx.new_page()
            attach_error_listeners(sam_page, console_errors, page_errors)
            sam_page.goto(expected_url, wait_until="networkidle")
            sign_in_dev_user(sam_page, "Sam")

            settle_modal = sam_page.locator("dialog[open]", has_text="Settle Up")
            expect(settle_modal).to_be_visible(timeout=10000)
            expect(settle_modal.locator("#settle-to")).to_have_value(alex_id)
            expect(settle_modal.locator("#settle-amount")).to_have_value("42.50")
            assert "action=" not in sam_page.url and "to=" not in sam_page.url, (
                f"Expected query params stripped, got {sam_page.url}"
            )
            assert_no_horizontal_overflow(sam_page, "sam-deeplink-settle-desktop")

            # Debtor does not see Remind to Settle on BalanceCard
            sam_page.keyboard.press("Escape")
            expect(settle_modal).to_have_count(0)
            expect(sam_page.locator(".balance-card").get_by_role("button", name="Settle Up (Venmo)")).to_be_visible()
            expect(sam_page.locator(".balance-card").get_by_role("button", name="Remind to Settle")).to_have_count(0)

            # Reloading the stripped URL does not re-open Settle Up
            sam_page.reload(wait_until="networkidle")
            expect(sam_page.locator("dialog[open]")).to_have_count(0)

            # Signed-in deep-link navigation opens Settle Up, then settle to $0.00
            sam_page.goto(expected_url, wait_until="networkidle")
            expect(settle_modal).to_be_visible(timeout=10000)
            assert "action=" not in sam_page.url, f"Expected query params stripped, got {sam_page.url}"
            settle_modal.locator("#settle-method").select_option("cash")
            settle_modal.get_by_role("button", name="Mark as Settled").click()
            expect(settle_modal).to_have_count(0)
            expect(sam_page.locator(".balance-card")).to_contain_text("All settled up")

            # Revisiting deep link when already settled shows dismissible notice instead of modal
            sam_page.goto(expected_url, wait_until="networkidle")
            notice = sam_page.locator(".alert-ok", has_text="You're already settled up in Reminder Duo.")
            expect(notice).to_be_visible(timeout=10000)
            expect(sam_page.locator("dialog[open]")).to_have_count(0)
            assert "action=" not in sam_page.url, f"Expected query params stripped, got {sam_page.url}"
            notice.get_by_role("button", name="Dismiss").click()
            expect(notice).to_have_count(0)

            sam_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    print("OK: all settle reminder E2E checks passed.")


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(
        db_name="test.db",
        extra_env={"WEB_DIST_DIR": str(ROOT / "web" / "dist")},
    ) as srv:
        run_tests(srv.base_url, shot_dir)


def test_settle_reminder_ui() -> None:
    main()


if __name__ == "__main__":
    main()
