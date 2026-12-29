#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Phase 1 SplitLedger PWA UI."""

from __future__ import annotations

import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from nav_helpers import close_app_menu, open_app_menu, select_group, switch_demo_user

ROOT = pathlib.Path(__file__).resolve().parent.parent
BINARY = ROOT / "bin" / "splitledger"


def find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def wait_for_health(base_url: str, timeout_s: float = 15.0) -> None:
    deadline = time.monotonic() + timeout_s
    last_err: Exception | None = None
    while time.monotonic() < deadline:
        try:
            with urllib.request.urlopen(f"{base_url}/api/health", timeout=2) as resp:
                if resp.status == 200:
                    return
        except Exception as err:  # noqa: BLE001
            last_err = err
            time.sleep(0.15)
    raise RuntimeError(f"Server did not become healthy at {base_url}: {last_err}")


def attach_error_listeners(page: Page, console_errors: list[str], page_errors: list[str]) -> None:
    page.on(
        "console",
        lambda msg: console_errors.append(msg.text) if msg.type == "error" else None,
    )
    page.on("pageerror", lambda err: page_errors.append(str(err)))


def assert_no_horizontal_overflow(page: Page, label: str) -> None:
    overflow = page.evaluate(
        "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
    )
    assert overflow["scrollWidth"] <= overflow["innerWidth"], (
        f"{label}: horizontal overflow detected: {overflow}"
    )


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = True) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Mobile viewport FIRST (390x844, light mode, Sam on Household w/ live Adjustment card) ---
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Sam").click()
            mmenu = open_app_menu(mpage)
            expect(mmenu.get_by_role("group", name="Groups").get_by_role("button", name="Household")).to_be_visible()
            close_app_menu(mpage)
            expect(mpage.get_by_text("Your Balance ·")).to_be_visible()
            expect(mpage.locator(".balance-amount")).to_have_text("$158.10 you owe")
            expect(mpage.locator(".balance-amount.tone-neg")).to_be_visible()
            expect(mpage.locator(".balance-note")).to_contain_text("You owe Alex")
            expect(mpage.get_by_role("button", name="Settle Up (Venmo)")).to_be_visible()
            expect(mpage.get_by_text("Adjustment · 🍣 Rintaro — Sushi Dinner")).to_be_visible()
            assert_no_horizontal_overflow(mpage, "mobile-household-sam")
            maybe_shot(mpage, shot_dir, "mobile-ledger.png", full_page=True)

            mpage.get_by_role("button", name="+ Add Expense").click()
            mdialog = mpage.locator("dialog[open]")
            expect(mdialog).to_be_visible()
            assert mdialog.evaluate("el => el.matches(':modal')")
            invalid_mobile = mdialog.evaluate("el => el.querySelectorAll(':user-invalid').length")
            assert invalid_mobile == 0, f"Unexpected :user-invalid on mobile initial open: {invalid_mobile}"
            assert_no_horizontal_overflow(mpage, "mobile-add-expense-dialog")
            maybe_shot(mpage, shot_dir, "mobile-add-expense-dialog.png", full_page=False)
            mpage.keyboard.press("Escape")
            expect(mpage.locator("dialog[open]")).to_have_count(0)
            mctx.close()

            # --- 2. Desktop flow (1280x800, light & dark modes) ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            assert_no_horizontal_overflow(page, "desktop-signin")

            # Sign in as Alex via local dev auth switcher
            page.get_by_role("button", name="Alex").click()
            dmenu = open_app_menu(page)
            expect(dmenu.get_by_role("group", name="Groups").get_by_role("button", name="Household")).to_be_visible()
            close_app_menu(page)
            expect(page.get_by_text("Your Balance ·")).to_be_visible()
            expect(page.locator(".balance-amount")).to_have_text("$158.10 owed to you")
            expect(page.locator(".balance-amount.tone-pos")).to_be_visible()
            expect(page.locator(".balance-note")).to_contain_text("Sam owes you")
            expect(page.get_by_text("Open sum: +$158.10 ✓ matches balance")).to_be_visible()
            expect(page.locator(".open-sum-badge .tone-pos")).to_have_text("+$158.10")
            expect(page.get_by_role("button", name="Record Payment")).to_be_visible()
            expect(page.get_by_role("button", name="Settle Up (Venmo)")).to_have_count(0)
            target_card = page.locator(".ledger-card").filter(has_text="Target").first
            expect(target_card).to_contain_text("You paid $85.00")
            expect(target_card).to_contain_text("You lent $34.00")
            expect(page.get_by_text("Percent (Alex 60% / Sam 40%)")).to_have_count(0)
            coffee_card = page.locator(".ledger-card").filter(has_text="Coffee & Pastries").first
            expect(coffee_card).to_contain_text("Sam paid $24.00")
            expect(coffee_card).to_contain_text("You borrowed $12.00")
            pharmacy_card = page.locator(".ledger-card").filter(has_text="Pharmacy & First Aid").first
            expect(pharmacy_card.locator(".badge-comment")).to_contain_text("1 comment")
            assert_no_horizontal_overflow(page, "desktop-household-alex")

            # Settled items hidden behind "Show more (N settled items)" by default
            show_more_btn = page.get_by_role("button", name="Show more (13 settled items)")
            expect(show_more_btn).to_be_visible()
            expect(page.locator(".ledger-card-settled")).to_have_count(0)
            maybe_shot(page, shot_dir, "desktop-ledger-light.png", full_page=True)

            # Expand settled items and verify locked snapshot cards render without redundant pill
            show_more_btn.click()
            expect(page.locator(".ledger-card-settled").first).to_be_visible()
            expect(page.get_by_text("Settled snapshot")).to_have_count(0)
            expect(page.get_by_text("Your settled share")).to_have_count(0)
            expect(page.get_by_text("Adjusted +$16.00 above line")).to_be_visible()
            settled_sushi = page.locator(".ledger-card-settled").filter(has_text="Sushi Dinner").first
            expect(settled_sushi).to_contain_text("You paid $100.00")
            expect(settled_sushi).to_contain_text("You lent $50.00")
            expect(settled_sushi).not_to_contain_text("View history")

            # Dark mode screenshot with settled items expanded (wait for computed dark bg)
            page.emulate_media(color_scheme="dark")
            page.wait_for_function(
                "() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'"
            )
            maybe_shot(page, shot_dir, "desktop-ledger-dark.png", full_page=True)
            page.emulate_media(color_scheme="light")
            page.wait_for_function(
                "() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'"
            )

            # Native <dialog> check, initial focus, post-interaction :user-invalid, and create expense
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            assert dialog.evaluate("el => el.matches(':modal')"), "Add Expense dialog must be modal"
            assert dialog.get_attribute("role") is None, "Native <dialog> must not set role=dialog"
            assert dialog.get_attribute("aria-modal") is None, "Native <dialog> must not set aria-modal"
            expect(dialog.get_by_role("button", name="Close")).to_be_visible()
            expect(dialog.get_by_label("Payee")).to_be_focused()
            invalid_count = dialog.evaluate("el => el.querySelectorAll(':user-invalid').length")
            assert invalid_count == 0, f"Unexpected :user-invalid fields on initial open: {invalid_count}"
            visible_errs = dialog.evaluate(
                "el => [...el.querySelectorAll('.error-msg')].filter(n => getComputedStyle(n).display !== 'none').length"
            )
            assert visible_errs == 0, f"Unexpected visible error messages on initial open: {visible_errs}"

            # Submitting empty required fields triggers :user-invalid + aria-invalid="true" + visible .error-msg
            dialog.get_by_role("button", name="Add Expense").click()
            amount_input = dialog.get_by_label("Amount ($)")
            expect(amount_input).to_have_attribute("aria-invalid", "true")
            assert dialog.evaluate("el => el.querySelectorAll(':user-invalid').length") >= 1
            assert (
                dialog.evaluate(
                    "el => [...el.querySelectorAll('.error-msg')].filter(n => getComputedStyle(n).display !== 'none').length"
                )
                >= 1
            )
            page.keyboard.press("Escape")
            expect(page.locator("dialog[open]")).to_have_count(0)

            # Re-open and actually create a new expense, verify balance updates, then delete to keep seeded checks clean
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            dialog.get_by_label("Description").fill("E2E Bakery Run")
            dialog.get_by_label("Amount ($)").fill("10.00")
            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page.get_by_text("E2E Bakery Run")).to_be_visible()
            expect(page.locator(".balance-amount")).to_have_text("$163.10 owed to you")
            page.get_by_role("button", name="E2E Bakery Run").click()
            page.get_by_role("button", name="Delete").click()
            confirm = page.get_by_role("dialog", name="Delete expense?")
            expect(confirm).to_be_visible()
            expect(confirm.get_by_role("button", name="Cancel")).to_be_focused()
            confirm.get_by_role("button", name="Cancel").click()
            expect(confirm).to_be_hidden()
            expect(page.get_by_role("button", name="Delete")).to_be_visible()
            page.get_by_role("button", name="Delete").click()
            confirm = page.get_by_role("dialog", name="Delete expense?")
            confirm.get_by_role("button", name="Delete Expense").click()
            expect(confirm).to_be_hidden()
            expect(page.get_by_role("button", name="Restore")).to_be_visible()
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".balance-amount")).to_have_text("$158.10 owed to you")

            # Scenario 4: Click Trader Joe's Weekly Run -> read-only detail (NO slider!) + comment composer order
            page.get_by_role("button", name="Weekly Run").click()
            history_heading = page.get_by_role("heading", name="Complete Item History")
            expect(history_heading).to_be_visible()
            assert page.locator('input[type="range"]').count() == 0, "Detail view must have NO slider"
            composer = page.get_by_placeholder("Write a comment as Alex")
            comp_box = composer.bounding_box()
            hist_box = history_heading.bounding_box()
            assert comp_box is not None and hist_box is not None and comp_box["y"] < hist_box["y"], (
                "Comment composer must appear above Complete Item History"
            )
            composer.fill("Picked up sparkling water too!")
            page.get_by_role("button", name="Post").click()
            expect(page.get_by_text("Picked up sparkling water too!")).to_be_visible()
            page.get_by_role("button", name="← Back to Ledger").click()

            # Scenario 5: Click Sushi Dinner adjustment card -> intentional Edit -> Percent 60/40 + amount -> save -> revert
            page.get_by_role("button", name="Adjustment · Rintaro — Sushi Dinner").click()
            expect(page.get_by_role("heading", name="Complete Item History")).to_be_visible()
            expect(page.get_by_text("Alex added Rintaro — Sushi Dinner ($100.00)")).to_be_visible()
            expect(page.get_by_text("Created on 2026-12-10 at $100.00")).to_be_visible()
            expect(page.get_by_text("Settled in checkpoint C3 on 2026-12-15 at $100.00")).to_be_visible()
            assert page.locator('input[type="range"]').count() == 0
            page.get_by_role("button", name="Edit").click()
            revert_tooltip = (
                "Resets amount, currency/FX rate, payer, and split shares back to the "
                "settled snapshot (leaves payee, description, date, category, tags, and metadata unchanged)."
            )
            page.get_by_label("Total ($)").fill("120.00")
            page.get_by_role("button", name="Percent (%)").click()
            page.get_by_role("button", name="60/40").click()
            expect(page.get_by_text("Post-settlement impact")).to_be_visible()
            expect(page.get_by_text("Already settled")).to_be_visible()
            revert_btn = page.get_by_role("button", name="Revert to settled ($100.00)")
            expect(revert_btn).to_be_visible()
            expect(revert_btn).to_have_attribute("title", revert_tooltip)
            maybe_shot(page, shot_dir, "desktop-item-detail-edit.png", full_page=True)
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Edit Expense, Payer & Split")).to_have_count(0)

            # Verify ledger updated and settled snapshot stays locked below line at $100.00
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.get_by_text("-$2.00").first).to_be_visible()
            expect(page.locator(".balance-amount")).to_have_text("$148.10 owed to you")
            expect(page.get_by_text("Adjusted +$20.00 above line")).to_be_visible()

            # Revert Sushi Dinner back to $100.00 baseline -> clears Adjustment card
            page.get_by_role("button", name="Adjustment · Rintaro — Sushi Dinner").click()
            page.get_by_role("button", name="Edit").click()
            revert_btn = page.get_by_role("button", name="Revert to settled ($100.00)")
            expect(revert_btn).to_have_attribute("title", revert_tooltip)
            revert_btn.click()
            expect(page.get_by_role("button", name="Revert to settled ($100.00)")).to_have_count(0)
            expect(
                page.get_by_text("Restored settled values — click Save Changes to apply.")
            ).to_be_visible()
            expect(page.get_by_text("Matches settled baseline")).to_be_visible()

            # Clearing Total ($) marks form as differing from snapshot so Revert reappears and clears notice.
            page.get_by_label("Total ($)").fill("")
            expect(page.get_by_role("button", name="Revert to settled ($100.00)")).to_be_visible()
            expect(
                page.get_by_text("Restored settled values — click Save Changes to apply.")
            ).to_have_count(0)
            page.get_by_role("button", name="Revert to settled ($100.00)").click()
            expect(
                page.get_by_text("Restored settled values — click Save Changes to apply.")
            ).to_be_visible()
            page.get_by_role("button", name="Save Changes").click()

            # When form already matches settled snapshot, Revert to settled is hidden & Cancel closes cleanly.
            page.get_by_role("button", name="Edit").click()
            expect(page.get_by_role("button", name="Revert to settled ($100.00)")).to_have_count(0)
            # Switch back to equal split and save, then verify $100 -> $120 -> Revert restores equal mode (clean Cancel).
            page.get_by_role("button", name="Equal").click()
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Edit Expense, Payer & Split")).to_have_count(0)

            page.get_by_role("button", name="Edit").click()
            expect(page.get_by_role("button", name="Revert to settled ($100.00)")).to_have_count(0)
            page.get_by_label("Total ($)").fill("120.00")
            page.get_by_role("button", name="Revert to settled ($100.00)").click()
            expect(
                page.get_by_text("Restored settled values — click Save Changes to apply.")
            ).to_be_visible()
            page.get_by_role("button", name="Cancel").click()
            expect(page.get_by_role("dialog", name="Discard unsaved changes?")).to_have_count(0)
            expect(page.get_by_text("Edit Expense, Payer & Split")).to_have_count(0)

            # Inline Edit unsaved-changes guard on Cancel and ← Back to Ledger.
            page.get_by_role("button", name="Edit").click()
            desc_input = page.get_by_label("Description (optional)")
            desc_input.fill("Sushi Dinner (draft edit)")
            page.get_by_role("button", name="Cancel").click()
            discard_dlg = page.get_by_role("dialog", name="Discard unsaved changes?")
            expect(discard_dlg).to_be_visible()
            expect(discard_dlg.get_by_role("button", name="Keep editing")).to_be_focused()
            discard_dlg.get_by_role("button", name="Keep editing").click()
            expect(discard_dlg).to_be_hidden()
            expect(desc_input).to_have_value("Sushi Dinner (draft edit)")
            page.get_by_role("button", name="← Back to Ledger").click()
            discard_dlg = page.get_by_role("dialog", name="Discard unsaved changes?")
            expect(discard_dlg).to_be_visible()
            discard_dlg.get_by_role("button", name="Discard changes").click()
            expect(page.get_by_role("button", name="Adjustment · Rintaro — Sushi Dinner")).to_have_count(0)
            expect(page.locator(".balance-amount")).to_have_text("$150.10 owed to you")

            # Add Expense unsaved-changes guard: clean close, Escape, backdrop, revert-to-clean.
            page.get_by_role("button", name="+ Add Expense").click()
            add_dlg = page.get_by_role("dialog", name="Add Expense")
            expect(add_dlg).to_be_visible()
            add_dlg.get_by_role("button", name="Cancel").click()
            expect(add_dlg).to_be_hidden()

            page.get_by_role("button", name="+ Add Expense").click()
            add_dlg = page.get_by_role("dialog", name="Add Expense")
            payee_input = add_dlg.get_by_label("Payee (optional)")
            payee_input.fill("Draft Cafe")
            page.keyboard.press("Escape")
            discard_dlg = page.get_by_role("dialog", name="Discard unsaved changes?")
            expect(discard_dlg).to_be_visible()
            expect(discard_dlg.get_by_role("button", name="Keep editing")).to_be_focused()
            discard_dlg.get_by_role("button", name="Keep editing").click()
            expect(discard_dlg).to_be_hidden()
            expect(payee_input).to_have_value("Draft Cafe")
            # Clicking outside the modal (backdrop) also triggers Discard unsaved changes?.
            page.mouse.click(8, 8)
            discard_dlg = page.get_by_role("dialog", name="Discard unsaved changes?")
            expect(discard_dlg).to_be_visible()
            discard_dlg.get_by_role("button", name="Keep editing").click()
            expect(discard_dlg).to_be_hidden()
            # Reverting field back to original empty value clears dirty state -> Escape closes immediately.
            payee_input.fill("")
            expect(add_dlg).to_have_attribute("closedby", "any")
            page.keyboard.press("Escape")
            expect(add_dlg).to_be_hidden()
            expect(page.get_by_role("dialog", name="Discard unsaved changes?")).to_have_count(0)

            # Scenario 6: Soft-delete Parking Ticket -> Activity tab -> Undo -> returns to Ledger
            page.get_by_role("button", name="Parking Ticket").click()
            page.get_by_role("button", name="Delete").click()
            confirm = page.get_by_role("dialog", name="Delete expense?")
            expect(confirm).to_be_visible()
            confirm.get_by_role("button", name="Delete Expense").click()
            expect(confirm).to_be_hidden()
            expect(page.get_by_role("button", name="Restore")).to_be_visible()
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.get_by_text("Parking Ticket")).to_have_count(0)
            expect(page.locator(".balance-amount")).to_have_text("$140.10 owed to you")

            page.get_by_role("tab", name="Activity").click()
            parking_row = page.locator(".activity-row").filter(has_text="Parking Ticket").first
            expect(parking_row).to_be_visible()
            parking_row.get_by_role("button", name="Undo").click()
            expect(parking_row.get_by_role("button", name="Undo")).to_have_count(0)
            page.get_by_role("tab", name="Ledger").click()
            expect(page.get_by_text("Parking Ticket")).to_be_visible()
            expect(page.locator(".balance-amount")).to_have_text("$150.10 owed to you")

            # Scenario 2: Switch to Tahoe Trip -> Sam -> All settled up & personal settlement line
            select_group(page, "Tahoe Trip")
            switch_demo_user(page, "Sam", exact=True)
            expect(page.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
            expect(page.get_by_text("✓ All settled up")).to_be_visible()
            expect(page.get_by_role("button", name="Settle Up (Venmo)")).to_have_count(0)
            maybe_shot(page, shot_dir, "desktop-tahoe-sam-settled.png", full_page=True)

            # Switch back to Household as Sam for Settle Up Venmo check
            select_group(page, "Household")
            expect(page.locator(".balance-amount")).to_have_text("$150.10 you owe")
            expect(page.locator(".balance-amount.tone-neg")).to_be_visible()
            expect(page.locator(".balance-note")).to_contain_text("You owe Alex")
            expect(page.get_by_role("button", name="Settle Up (Venmo)")).to_be_visible()

            # Scenario 7: Settle Up (Venmo) dialog shows prefilled amount, deep link, desktop fallback + rel
            page.get_by_role("button", name="Settle Up (Venmo)").click()
            settle_dialog = page.locator("dialog[open]")
            expect(settle_dialog).to_be_visible()
            expect(settle_dialog.get_by_label("Amount ($)")).to_have_value("150.10")
            app_link = settle_dialog.get_by_role("link", name="Open Venmo App")
            web_link = settle_dialog.get_by_role("link", name="Open Venmo Web")
            expect(app_link).to_be_visible()
            expect(web_link).to_be_visible()
            href_app = app_link.get_attribute("href") or ""
            href_web = web_link.get_attribute("href") or ""
            rel_web = web_link.get_attribute("rel") or ""
            assert href_app.startswith("venmo://paycharge?"), f"Unexpected deep link: {href_app}"
            assert "150.10" in href_app, f"Missing amount in deep link: {href_app}"
            assert href_web.startswith("https://venmo.com/"), f"Unexpected web URL: {href_web}"
            assert "noopener" in rel_web and "noreferrer" in rel_web, f"Missing rel attributes: {rel_web}"
            page.keyboard.press("Escape")
            ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    if not BINARY.exists():
        raise FileNotFoundError(f"Binary not found at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-") as tmp:
        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
        env = os.environ.copy()
        env.update(
            {
                "ENV": "development",
                "DEV_AUTH": "true",
                "PORT": str(port),
                "DATABASE_PATH": os.path.join(tmp, "test.db"),
                "ATTACHMENTS_DIR": os.path.join(tmp, "attachments"),
                "SESSION_SECRET": "playwright-e2e-session-secret-0123456789",
            }
        )
        log_path = os.path.join(tmp, "server.log")
        with open(log_path, "w", encoding="utf-8") as log_file:
            proc = subprocess.Popen(
                [str(BINARY)],
                cwd=str(ROOT),
                env=env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            try:
                wait_for_health(base_url)
                run_tests(base_url, shot_dir)
                print("PASS: All Phase 1 Playwright E2E checks passed with 0 console/page errors.")
                if shot_dir:
                    print(f"Screenshots saved under {shot_dir}")
            except Exception:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)
                print("=== Server output ===")
                print(pathlib.Path(log_path).read_text(encoding="utf-8"))
                raise
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    try:
                        proc.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait(timeout=5)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
