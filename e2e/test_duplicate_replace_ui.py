#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for replacing existing expenses from duplicate warnings."""

from __future__ import annotations

import datetime
import os
import pathlib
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    today_iso = datetime.datetime.now(datetime.timezone.utc).date().isoformat()

    with sync_playwright() as p:
        browser = p.chromium.launch()

        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # 1. Seed initial expense with comment and metadata note.
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-payee").fill("Bi-Rite Market")
        dialog.locator("#add-exp-desc").fill("Weekly groceries")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("100.00")
        dialog.get_by_role("button", name="More options").click()
        dialog.locator("#add-exp-comment").fill("Keep this receipt note")
        dialog.get_by_role("button", name="+ Add pair").click()
        dialog.get_by_label("Metadata key 1").fill("note")
        dialog.get_by_label("Metadata value 1").fill("ORD-1001")
        dialog.get_by_role("button", name="Add Expense", exact=True).click()
        expect(dialog).to_be_hidden()

        expect(page.locator(".ledger-card").filter(has_text="Bi-Rite Market")).to_have_count(1)
        expect(page.locator(".ledger-card").filter(has_text="Bi-Rite Market").filter(has_text="$100.00")).to_have_count(1)

        # 2. Trigger duplicate warning banner with Replace button in AddExpenseDialog (light).
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-payee").fill("Bi-Rite Market")
        dialog.locator("#add-exp-desc").fill("Weekly groceries & snacks")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("100.00")
        banner = dialog.locator(".dup-warning-banner")
        expect(banner).to_be_visible()
        replace_btn = banner.get_by_role("button", name="Replace", exact=False)
        expect(replace_btn).to_be_visible()
        assert_no_horizontal_overflow(page, "desktop-dup-replace-warning-light")
        maybe_shot(page, shot_dir, "desktop-dup-replace-warning-light.png")

        replace_btn.click()
        confirm_panel = dialog.locator(".replace-confirm-panel")
        expect(confirm_panel).to_be_visible()
        expect(confirm_panel).to_contain_text("Replace existing expense?")
        expect(confirm_panel).to_contain_text("Weekly groceries & snacks")
        expect(confirm_panel).to_contain_text("Preserved:")
        expect(confirm_panel).to_contain_text("1 comment")
        expect(confirm_panel).to_contain_text("existing metadata")
        expect(confirm_panel).to_contain_text("linked refunds")
        expect(confirm_panel.get_by_role("button", name="Back")).to_be_focused()

        # Capture confirmation preview in dark mode (wait for 120ms background transition to settle).
        page.emulate_media(color_scheme="dark")
        page.wait_for_function(
            """() => {
                const dlg = document.querySelector('dialog[open]');
                if (!dlg) return false;
                return dlg.getAnimations({ subtree: true }).every((a) => a.playState !== 'running');
            }""",
            timeout=5_000,
        )
        assert_no_horizontal_overflow(page, "desktop-dup-replace-confirm-dark")
        maybe_shot(page, shot_dir, "desktop-dup-replace-confirm-dark.png")
        page.emulate_media(color_scheme="light")

        confirm_panel.get_by_role("button", name="Confirm Replace").click()
        expect(dialog).to_be_hidden()

        # Verify still only 1 expense card, updated description, comment + metadata preserved, and 'edited' history entry.
        expect(page.locator(".ledger-card").filter(has_text="Bi-Rite Market")).to_have_count(1)
        card = page.locator(".ledger-card").filter(has_text="Weekly groceries & snacks")
        expect(card).to_be_visible()
        card.get_by_role("button").first.click()
        expect(page.locator("body")).to_contain_text("Keep this receipt note")
        expect(page.locator("body")).to_contain_text("ORD-1001")
        expect(page.locator("body")).to_contain_text("edited")
        page.get_by_role("button", name="Back", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # 3. Switch to Sam to settle up completely so the expense sits below a settlement line.
        switch_demo_user(page, "Sam", exact=True)
        expect(page.get_by_role("button", name="Settle Up (Venmo)")).to_be_visible()
        page.get_by_role("button", name="Settle Up (Venmo)").click()
        settle_dialog = page.locator("dialog[open]")
        settle_dialog.get_by_role("button", name="Mark as Settled", exact=False).click()
        expect(settle_dialog).to_be_hidden()
        expect(page.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
        switch_demo_user(page, "Alex", exact=True)
        expect(page.locator(".balance-amount")).to_have_text("Settled up ($0.00)")

        # 4. Trigger duplicate warning on settled expense (same amount, change paid by to Sam to create adjustment delta!).
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-payee").fill("Bi-Rite Market")
        dialog.locator("#add-exp-desc").fill("Weekly groceries & snacks")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("100.00")
        dialog.locator("#add-exp-paid-by").select_option(label="Sam")
        banner = dialog.locator(".dup-warning-banner")
        expect(banner).to_be_visible()
        banner.get_by_role("button", name="Replace", exact=False).click()
        confirm_panel = dialog.locator(".replace-confirm-panel")
        expect(confirm_panel).to_be_visible()
        expect(confirm_panel).to_contain_text("Already settled")
        expect(confirm_panel).to_contain_text("Updated to")
        expect(confirm_panel).to_contain_text("Will settle next")
        confirm_panel.get_by_role("button", name="Confirm Replace").click()
        expect(dialog).to_be_hidden()

        # Verify Adjustment card appears above settlement line.
        expect(page.locator(".ledger-card").filter(has_text="Already settled").first).to_be_visible()

        # 5. Statement import duplicate row -> Replace existing checkbox (unchecked by default, persists across reload, confirm modal counts).
        csv_path = tmp_path / "dup-import.csv"
        csv_path.write_text(
            f"Date,Description,Amount\n{today_iso},BI-RITE MARKET #042,-100.00\n",
            encoding="utf-8",
        )
        page.get_by_role("tab", name="Import").click()
        panel = page.get_by_role("tabpanel", name="Import")
        panel.locator('input[type="file"]').set_input_files(str(csv_path))

        review_card = panel.locator(".import-review-card")
        expect(review_card).to_be_visible()
        row = review_card.locator(".import-row-card").filter(has_text="BI-RITE MARKET #042")
        expect(row).to_be_visible()
        replace_cb = row.get_by_label("Replace existing")
        expect(replace_cb).not_to_be_checked()

        # Check Replace existing, edit amount to $114.00, save, verify persists across reload.
        replace_cb.check()
        expect(row).to_contain_text("Will replace")
        row.get_by_label("Amount ($)").fill("114.00")
        row.get_by_role("button", name="Save Row", exact=False).click()
        expect(row).to_contain_text("Saved")

        page.reload(wait_until="networkidle")
        page.get_by_role("tab", name="Import").click()
        panel.get_by_role("button", name="Open Draft dup-import.csv").click()
        review_card = panel.locator(".import-review-card")
        row = review_card.locator(".import-row-card").filter(has_text="BI-RITE MARKET #042")
        expect(row.get_by_label("Replace existing")).to_be_checked()
        expect(row).to_contain_text("Will replace")
        review_card.scroll_into_view_if_needed()
        assert_no_horizontal_overflow(page, "desktop-import-replace-light")
        maybe_shot(page, shot_dir, "desktop-import-replace-light.png")

        # Click Commit Selected -> opens commit confirmation modal with summary counts.
        review_card.get_by_role("button", name="Commit Selected", exact=False).click()
        confirm_modal = page.locator("dialog[open]")
        expect(confirm_modal).to_be_visible()
        expect(confirm_modal).to_contain_text("1 replacement")
        expect(confirm_modal).not_to_contain_text("0 new expenses")
        confirm_modal.get_by_role("button", name="Confirm Commit").click()
        expect(confirm_modal).to_be_hidden()

        success_banner = panel.locator(".import-commit-banner")
        expect(success_banner).to_be_visible()
        expect(success_banner).to_contain_text("0 new expenses")
        expect(success_banner).to_contain_text("1 replacement")
        expect(success_banner).to_contain_text("0 linked refunds")

        # Verify updated amount in Ledger.
        page.get_by_role("tab", name="Ledger").click()
        expect(page.locator(".ledger-card").filter(has_text="Already settled").first).to_contain_text("$114.00")

        # 6. Mobile viewport (390x844) duplicate warning with Replace button.
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)
        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mpage.get_by_role("button", name="Add Expense")).to_be_visible()
        mpage.get_by_role("button", name="Add Expense").click()
        mdialog = mpage.locator("dialog[open]")
        mdialog.locator("#add-exp-payee").fill("Bi-Rite Market")
        mdialog.locator("#add-exp-date").fill(today_iso)
        mdialog.locator("#add-exp-amount").fill("114.00")
        mbanner = mdialog.locator(".dup-warning-banner")
        expect(mbanner).to_be_visible()
        expect(mbanner.get_by_role("button", name="Replace", exact=False)).to_be_visible()
        mbanner.scroll_into_view_if_needed()
        assert_no_horizontal_overflow(mpage, "mobile-dup-replace-warning")
        maybe_shot(mpage, shot_dir, "mobile-dup-replace-warning.png")
        mbanner.get_by_role("button", name="Replace", exact=False).click()
        mconfirm = mdialog.locator(".replace-confirm-panel")
        expect(mconfirm).to_be_visible()
        assert_no_horizontal_overflow(mpage, "mobile-dup-replace-confirm")

        mobile_ctx.close()
        desktop_ctx.close()
        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise RuntimeError(f"Binary not found at {BINARY}. Run `task build` first.")

    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-dup-replace-e2e-") as td:
        tmp_path = pathlib.Path(td)
        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "DATABASE_PATH": str(tmp_path / "splitledger.db"),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
                "GEMINI_API_KEY": "",
            }
        )
        proc = subprocess.Popen(
            [str(BINARY)],
            cwd=str(ROOT),
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        try:
            wait_for_health(base_url)
            run_tests(base_url, shot_dir, tmp_path)
            print("PASS: test_duplicate_replace_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
