#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Phase 2 SplitLedger Linked Refunds & Monthly Net Spending UI."""

from __future__ import annotations

import os
import pathlib
import re
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from nav_helpers import switch_demo_user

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


def stat_card(page: Page, label: str):
    return page.locator(".spending-stat-card").filter(
        has=page.locator(".spending-stat-label", has_text=label)
    )


def navigate_spending_to_month(page: Page, target_ym: str) -> None:
    """Click Previous/Next on the Spending month picker until target YYYY-MM is shown."""
    label = page.locator(".month-picker-label .mono")
    expect(label).to_be_visible()
    for _ in range(120):
        current = (label.text_content() or "").strip()
        if current == target_ym:
            return
        if current > target_ym:
            page.get_by_role("button", name="Previous month").click()
        else:
            page.get_by_role("button", name="Next month").click()
        page.wait_for_function(
            "(prev) => document.querySelector('.month-picker-label .mono')?.textContent?.trim() !== prev",
            arg=current,
        )
    raise AssertionError(f"Failed to navigate Spending month picker to {target_ym}")


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Desktop flow (1280x800, light & dark modes) ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex").click()

            expect(page.locator(".balance-amount")).to_have_text("$158.10 owed to you")
            expect(page.get_by_text("Open sum: +$158.10 ✓ matches balance")).to_be_visible()

            # Both seeded open refunds appear above the Dec 15 settlement line
            pending_card = page.locator(".ledger-card-refund-pending").filter(
                has_text="Refund: Yoga Mat (Amazon Order)"
            )
            confirmed_card = page.locator(".ledger-card-refund-confirmed").filter(
                has_text="Returned spoiled avocados & olive oil"
            )
            expect(pending_card).to_be_visible()
            expect(pending_card.get_by_text("Pending credit")).to_be_visible()
            expect(pending_card.get_by_text("You received $44.00")).to_be_attached()
            expect(pending_card.get_by_text("$0.00 balance impact until confirmed")).to_be_visible()
            expect(pending_card.get_by_role("button", name="Confirm credit")).to_be_visible()

            expect(confirmed_card).to_be_visible()
            expect(confirmed_card.get_by_text("Linked refund")).to_be_visible()
            expect(confirmed_card.get_by_text("You received $18.00")).to_be_attached()
            expect(confirmed_card.get_by_text("You owe $9.00")).to_be_attached()

            # Verify both refunds appear visually above the settlement line
            settlement_sep = page.locator(".settlement-line").first
            pending_box = pending_card.bounding_box()
            confirmed_box = confirmed_card.bounding_box()
            sep_box = settlement_sep.bounding_box()
            assert (
                pending_box is not None
                and confirmed_box is not None
                and sep_box is not None
                and pending_box["y"] < sep_box["y"]
                and confirmed_box["y"] < sep_box["y"]
            ), "Open refunds must appear above the personal settlement line"

            assert_no_horizontal_overflow(page, "desktop-ledger-refunds")
            maybe_shot(page, shot_dir, "desktop-ledger-refunds.png", full_page=True)

            # Clicking a refund card in LedgerFeed opens the parent expense's unified Item Detail view
            confirmed_card.locator(".card-click").click()
            expect(page.get_by_role("heading", name="🛒 Groceries")).to_be_visible()
            expect(page.get_by_role("heading", name="Linked Refunds (1)")).to_be_visible()
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".balance-amount")).to_have_text("$158.10 owed to you")

            # Check Spending BEFORE confirming Yoga Mat -> Pending Returns shows $44.00
            page.get_by_role("tab", name="Spending").click()
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            navigate_spending_to_month(page, "2026-12")
            expect(stat_card(page, "Gross Spend")).to_contain_text("$800.60")
            expect(stat_card(page, "Confirmed Refunds")).to_contain_text("-$18.00")
            expect(stat_card(page, "Net Spend")).to_contain_text("$782.60")
            expect(stat_card(page, "Pending Returns")).to_contain_text("$44.00")
            assert_no_horizontal_overflow(page, "desktop-spending-before-confirm")

            # Return to Ledger via keyboard ArrowLeft on tab
            page.get_by_role("tab", name="Spending").focus()
            page.keyboard.press("ArrowLeft")
            expect(page.get_by_role("tab", name="Ledger")).to_have_attribute("aria-selected", "true")

            # --- 2. One-tap Confirm credit on pending Yoga Mat refund ($44.00) ---
            pending_card.get_by_role("button", name="Confirm credit").click()
            expect(page.locator(".balance-amount")).to_have_text("$114.10 owed to you")
            expect(page.get_by_text("Open sum: +$114.10 ✓ matches balance")).to_be_visible()
            confirmed_yoga = page.locator(".ledger-card-refund-confirmed").filter(
                has_text="Refund: Yoga Mat (Amazon Order)"
            )
            expect(confirmed_yoga).to_be_visible()
            expect(confirmed_yoga.get_by_text("Linked refund")).to_be_visible()
            expect(confirmed_yoga.get_by_text("You owe $44.00")).to_be_attached()
            expect(page.locator(".ledger-card-refund-pending")).to_have_count(0)

            # --- 3. Open Amazon Order -> inspect Linked Refund + remaining qtys -> Add Refund (Soap Refill qty 1) ---
            amazon_card = page.locator(".ledger-card").filter(has_text="📦 Order").first
            amazon_card.locator(".card-click").click()

            expect(page.get_by_role("heading", name="📦 Order")).to_be_visible()
            expect(page.get_by_role("heading", name="Linked Refunds (1)")).to_be_visible()
            linked_yoga = page.locator(".refund-detail-card").filter(
                has_text="Refund: Yoga Mat (Amazon Order)"
            )
            expect(linked_yoga).to_be_visible()
            expect(linked_yoga.get_by_text("Confirmed")).to_be_visible()

            # Check Line Items remaining refundable quantities
            yoga_row = page.locator(".itemized-table tbody tr").filter(has_text="Yoga Mat")
            soap_row = page.locator(".itemized-table tbody tr").filter(has_text="Soap Refill")
            expect(yoga_row).to_contain_text("Refunded (0 remaining)")
            expect(soap_row).to_contain_text("2 of 2 remaining")

            # Click Add Refund -> native <dialog> opens in Select Items mode
            page.get_by_role("button", name="Add Refund").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            assert dialog.evaluate("el => el.matches(':modal')"), "Add Refund dialog must be modal"
            assert dialog.get_attribute("role") is None, "Native <dialog> must not set role=dialog"
            assert dialog.get_attribute("aria-modal") is None, "Native <dialog> must not set aria-modal"
            invalid_open = dialog.evaluate("el => el.querySelectorAll(':user-invalid').length")
            assert invalid_open == 0, f"Unexpected :user-invalid on Add Refund open: {invalid_open}"
            visible_errs = dialog.evaluate(
                "el => [...el.querySelectorAll('.error-msg')].filter(n => getComputedStyle(n).display !== 'none').length"
            )
            assert visible_errs == 0, f"Unexpected visible error messages on Add Refund open: {visible_errs}"

            # Entire Order mode is disabled because an active refund exists
            expect(dialog.get_by_role("button", name="Entire Order")).to_be_disabled()
            expect(dialog.get_by_role("button", name="Select Items")).to_have_attribute("aria-pressed", "true")

            # Clicking Submit with no items selected displays validation alert (Submit is never pre-disabled)
            dialog.get_by_role("button", name="Add Refund").click()
            expect(dialog.get_by_role("alert")).to_contain_text("Select at least one line item")

            # Select Soap Refill qty 1 -> auto-calculates $22.00 ($20 item + $2 proportional tax)
            dialog.get_by_role("checkbox", name="Soap Refill (2-pack)").check()
            expect(dialog.get_by_label("Quantity for Soap Refill (2-pack)")).to_have_value("1")
            amount_input = dialog.get_by_label("Final Refund Amount ($)")
            expect(amount_input).to_have_value("22.00")
            expect(dialog.get_by_text("Alex (You) credited $11.00")).to_be_visible()
            expect(dialog.get_by_text("Sam credited $11.00")).to_be_visible()

            # Test manual amount override (e.g. restocking fee / invalid zero) + Reset to $22.00 clearing aria-invalid
            amount_input.fill("0")
            amount_input.blur()
            expect(amount_input).to_have_attribute("aria-invalid", "true")
            amount_input.fill("20.00")
            expect(dialog.get_by_text("Alex (You) credited $10.00")).to_be_visible()
            expect(dialog.get_by_text("Sam credited $10.00")).to_be_visible()
            dialog.get_by_role("button", name="Reset to $22.00").click()
            expect(amount_input).to_have_value("22.00")
            expect(amount_input).to_have_attribute("aria-invalid", "false")
            expect(dialog.get_by_text("Alex (You) credited $11.00")).to_be_visible()

            # Explicitly set refund date to 2026-12-23 so Spending 2026-12 assertions are clock-independent
            dialog.locator("#refund-date").fill("2026-12-23")
            dialog.locator(".modal-body").evaluate("el => { el.scrollTop = 0; }")

            maybe_shot(page, shot_dir, "desktop-add-refund-dialog.png", full_page=False)

            dialog.get_by_role("button", name="Add Refund").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # Soap Refill remaining qty updates 2 -> 1, Linked Refunds updates to 2
            expect(page.get_by_role("heading", name="Linked Refunds (2)")).to_be_visible()
            expect(soap_row).to_contain_text("1 of 2 remaining")

            # Return to Ledger -> balance updates +$114.10 -> +$103.10
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".balance-amount")).to_have_text("$103.10 owed to you")
            expect(page.get_by_text("Open sum: +$103.10 ✓ matches balance")).to_be_visible()

            # --- 4. Verify Activity Undo for a deleted refund ---
            amazon_card = page.locator(".ledger-card").filter(has_text="📦 Order").first
            amazon_card.locator(".card-click").click()
            soap_refund_card = page.locator(".refund-detail-card").filter(has_text="Soap Refill")
            expect(soap_refund_card).to_be_visible()
            soap_refund_card.get_by_role("button", name="Delete").click()
            confirm = page.get_by_role("dialog", name="Delete refund?")
            expect(confirm).to_be_visible()
            expect(confirm.get_by_role("button", name="Cancel")).to_be_focused()
            confirm.get_by_role("button", name="Cancel").click()
            expect(confirm).to_be_hidden()
            expect(page.get_by_role("heading", name="Linked Refunds (2)")).to_be_visible()
            soap_refund_card.get_by_role("button", name="Delete").click()
            confirm = page.get_by_role("dialog", name="Delete refund?")
            confirm.get_by_role("button", name="Delete Refund").click()
            expect(confirm).to_be_hidden()
            expect(page.get_by_role("heading", name="Linked Refunds (1)")).to_be_visible()
            expect(soap_row).to_contain_text("2 of 2 remaining")
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".balance-amount")).to_have_text("$114.10 owed to you")

            page.get_by_role("tab", name="Activity").click()
            deleted_refund_row = page.locator(".activity-row").filter(has_text="deleted refund").first
            expect(deleted_refund_row).to_be_visible()
            deleted_refund_row.get_by_role("button", name="Undo").click()
            expect(deleted_refund_row.get_by_role("button", name="Undo")).to_have_count(0)
            page.get_by_role("tab", name="Ledger").click()
            expect(page.locator(".balance-amount")).to_have_text("$103.10 owed to you")

            # --- 5. Spending tab (2026-12) light & dark mode + empty month navigation ---
            page.get_by_role("tab", name="Spending").click()
            navigate_spending_to_month(page, "2026-12")
            expect(stat_card(page, "Gross Spend")).to_contain_text("$800.60")
            expect(stat_card(page, "Confirmed Refunds")).to_contain_text("-$84.00")
            expect(stat_card(page, "Net Spend")).to_contain_text("$716.60")
            expect(stat_card(page, "Pending Returns")).to_contain_text("$0.00")

            groceries_bar = page.locator(".spending-tag-row").filter(has_text="#groceries")
            household_bar = page.locator(".spending-tag-row").filter(has_text="#household")
            expect(groceries_bar).to_contain_text("$88.00")
            expect(groceries_bar).not_to_contain_text("refund")
            expect(household_bar).to_contain_text("$44.00")
            expect(household_bar).to_contain_text("(after -$66.00 refund)")
            assert_no_horizontal_overflow(page, "desktop-spending-light")
            maybe_shot(page, shot_dir, "desktop-spending-light.png", full_page=True)

            # Dark mode screenshot on Spending tab (wait for body + button transition to finish)
            page.emulate_media(color_scheme="dark")
            page.wait_for_function(
                "() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)' && "
                "getComputedStyle(document.querySelector('.month-picker .btn')).backgroundColor === 'rgb(33, 30, 26)'"
            )
            assert_no_horizontal_overflow(page, "desktop-spending-dark")
            maybe_shot(page, shot_dir, "desktop-spending-dark.png", full_page=True)
            page.emulate_media(color_scheme="light")
            page.wait_for_function(
                "() => getComputedStyle(document.body).backgroundColor === 'rgb(250, 247, 242)'"
            )

            # Empty month state via Previous month button (Oct & Nov 2026 are seeded; Sep 2026 is empty)
            navigate_spending_to_month(page, "2026-09")
            expect(page.get_by_text("2026-09", exact=True)).to_be_visible()
            expect(page.get_by_text("No expenses or refunds recorded for September 2026")).to_be_visible()
            navigate_spending_to_month(page, "2026-12")
            expect(page.get_by_text("2026-12", exact=True)).to_be_visible()

            # --- 6. Mobile viewport check (390x844, light mode, open refunds + Spending, zero overflow) ---
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Alex").click()
            expect(mpage.locator(".balance-amount")).to_have_text("$103.10 owed to you")
            expect(mpage.locator(".ledger-card-refund-confirmed").first).to_be_visible()
            assert_no_horizontal_overflow(mpage, "mobile-ledger-refunds")

            mpage.get_by_role("tab", name="Spending").click()
            navigate_spending_to_month(mpage, "2026-12")
            expect(stat_card(mpage, "Net Spend")).to_contain_text("$716.60")
            expect(mpage.locator(".spending-tag-row").filter(has_text="#groceries")).to_be_visible()
            assert_no_horizontal_overflow(mpage, "mobile-spending")
            maybe_shot(mpage, shot_dir, "mobile-refunds-and-spending.png", full_page=True)
            mctx.close()

            # --- 7. Settle up as Sam with confirmed refunds -> verify settled_refunds snapshots below line ---
            page.get_by_role("tab", name="Ledger").click()
            switch_demo_user(page, "Sam")
            expect(page.locator(".balance-amount")).to_have_text("$103.10 you owe")
            page.get_by_role("button", name="Settle Up (Venmo)").click()
            settle_dialog = page.locator("dialog[open]")
            expect(settle_dialog).to_be_visible()
            settle_dialog.locator("#settle-date").fill("2026-12-23")
            settle_dialog.get_by_role("button", name="Mark as Settled").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            expect(page.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
            expect(page.get_by_text("✓ Settled up · Dec 23")).to_be_visible()
            show_more_btn = page.get_by_role("button", name=re.compile(r"Show more \(\d+ settled items\)"))
            expect(show_more_btn).to_be_visible()
            show_more_btn.click()

            settled_yoga = page.locator(".ledger-card-settled").filter(
                has_text="Refund: Yoga Mat (Amazon Order)"
            )
            settled_tj = page.locator(".ledger-card-settled").filter(
                has_text="Returned spoiled avocados & olive oil"
            )
            expect(settled_yoga).to_be_visible()
            expect(settled_yoga.get_by_text("Refund", exact=True)).to_be_visible()
            expect(settled_yoga.get_by_text("Settled refund")).to_have_count(0)
            expect(settled_tj).to_be_visible()
            expect(settled_tj.get_by_text("Refund", exact=True)).to_be_visible()
            expect(settled_tj.get_by_text("Settled refund")).to_have_count(0)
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

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-p2-") as tmp:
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
                "SESSION_SECRET": "playwright-e2e-p2-session-secret-0123456789",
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
                print("PASS: All Phase 2 Playwright E2E checks passed with 0 console/page errors.")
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
