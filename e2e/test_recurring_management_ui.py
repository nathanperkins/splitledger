#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Issue #60 recurring expense management."""

from __future__ import annotations

import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

ROOT = pathlib.Path(__file__).resolve().parent.parent
BINARY = ROOT / "bin" / "splitledger"
DEFAULT_SHOT_DIR = pathlib.Path(
    "/home/antigravity/.gemini/jetski/brain/v1/default/jetski_remote_agents_3p_devbox/d2a8a706-daf3-4801-a271-f6a6d1d45105/scratch/recurring-shots"
)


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


def save_shot(page: Page, shot_dir: pathlib.Path, filename: str, *, full_page: bool = True) -> None:
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def sign_in_demo_alex(page: Page, base_url: str) -> None:
    page.goto(base_url, wait_until="networkidle")
    page.get_by_role("button", name="Alex").click()
    expect(page.locator(".balance-amount")).to_be_visible()


def run_tests(base_url: str, shot_dir: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()
        try:
            # --- Desktop Light (1280x860) ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            sign_in_demo_alex(page, base_url)
            expect(page.locator(".balance-amount")).to_have_text("+$158.10")

            # Verify due recurring suggestion card has Details / Edit button
            sonic_due = page.locator(".ledger-card-recurring").filter(has_text="Sonic Fiber Internet")
            expect(sonic_due).to_be_visible()
            expect(sonic_due.get_by_role("button", name="Details / Edit")).to_be_visible()

            # Navigate to Settings -> Recurring Bills
            page.get_by_role("tab", name="Settings").click()
            rec_section = page.locator("#recurring-bills-section")
            expect(rec_section).to_be_visible()

            pge_row = rec_section.locator(".recurring-row").filter(has_text="PG&E")
            expect(pge_row).to_be_visible()
            expect(pge_row.locator(".badge", has_text="3 linked")).to_be_visible()
            assert_no_horizontal_overflow(page, "desktop-settings-light")

            # Open PG&E Recurring Detail View
            pge_row.locator(".recurring-row-trigger").click()
            expect(page.locator("#recurring-detail-title")).to_contain_text("Electric & Gas")
            expect(page.locator(".detail-subtitle")).to_contain_text("PG&E")
            expect(page.locator(".recurring-kpi-grid")).to_be_visible()
            expect(page.locator(".recurring-trend-list")).to_be_visible()
            expect(page.locator(".recurring-instance-row")).to_have_count(3)
            expect(page.locator(".recurring-kpi-card").filter(has_text="Total")).to_contain_text("$248.00")
            assert_no_horizontal_overflow(page, "desktop-recurring-detail-light")
            save_shot(page, shot_dir, "desktop-recurring-detail-light.png", full_page=True)

            # Open Edit Rule panel, verify non-retroactive banner, update amount $96 -> $104
            page.get_by_role("button", name="Edit Rule").click()
            expect(page.get_by_text("Non-retroactive: changes apply only to future occurrences")).to_be_visible()
            save_shot(page, shot_dir, "desktop-recurring-edit-light.png", full_page=True)

            amt_input = page.get_by_label("Amount ($)")
            amt_input.fill("104.00")
            page.get_by_role("button", name="Save Changes").click()
            expect(page.locator(".detail-total")).to_have_text("$104.00")
            # Past instances remain unchanged ($96, $112, $40 -> Total $248.00)
            expect(page.locator(".recurring-kpi-card").filter(has_text="Total")).to_contain_text("$248.00")

            # Open Link Existing Expense modal, search, link, verify count 3 -> 4
            page.get_by_role("button", name="+ Link Existing Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            search = dialog.get_by_label("Search expenses")
            search.fill("Blue Bottle")
            target_row = dialog.locator(".recurring-link-row").filter(has_text="Blue Bottle")
            expect(target_row).to_be_visible()
            save_shot(page, shot_dir, "desktop-recurring-link-modal-light.png", full_page=False)
            target_row.locator("input[type='checkbox']").check()
            dialog.get_by_role("button", name="Link 1 expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page.locator(".recurring-instance-row")).to_have_count(4)

            # Unlink Blue Bottle directly from Recurring Detail View -> count 4 -> 3
            bb_row = page.locator(".recurring-instance-row").filter(has_text="Blue Bottle")
            expect(bb_row).to_be_visible()
            bb_row.get_by_role("button", name="Unlink").click()
            expect(page.locator(".recurring-instance-row")).to_have_count(3)

            # Click a linked PG&E instance -> opens ItemDetailView with recurring pill
            page.locator(".recurring-instance-row").filter(has_text="Electric Bill").locator(".recurring-instance-click").click()
            pill = page.locator(".item-recurring-pill")
            expect(pill).to_be_visible()
            expect(pill).to_contain_text("PG&E")
            assert_no_horizontal_overflow(page, "desktop-item-recurring-bar-light")
            save_shot(page, shot_dir, "desktop-item-recurring-bar-light.png", full_page=True)

            # Navigate back to Recurring Detail via Back button
            page.get_by_role("button", name="← Back to Recurring Bill").click()
            expect(page.locator("#recurring-detail-title")).to_contain_text("Electric & Gas")
            expect(page.locator(".detail-subtitle")).to_contain_text("PG&E")

            # Desktop Dark screenshot of Recurring Detail View
            page.emulate_media(color_scheme="dark")
            page.evaluate("() => document.documentElement.setAttribute('data-theme', 'dark')")
            page.wait_for_timeout(300)
            assert_no_horizontal_overflow(page, "desktop-recurring-detail-dark")
            save_shot(page, shot_dir, "desktop-recurring-detail-dark.png", full_page=True)

            # Back to Settings, stop Amazon Prime, confirm it appears under Stopped Recurring Bills
            page.get_by_role("button", name="← Back to Settings").click()
            prime_row = page.locator(".recurring-row").filter(has_text="Amazon Prime Membership")
            expect(prime_row).to_be_visible()
            prime_row.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            stop_dialog.get_by_role("button", name="Stop repeating").click()
            expect(page.locator(".recurring-row").filter(has_text="Amazon Prime Membership")).to_have_count(0)
            stopped_row = page.locator(".recurring-stopped-row").filter(has_text="Amazon Prime Membership")
            expect(stopped_row).to_be_visible()
            stopped_row.click()
            expect(page.locator("#recurring-detail-title")).to_contain_text("Amazon Prime Membership")
            expect(page.get_by_role("button", name="Edit Rule")).to_have_count(0)
            expect(page.get_by_role("button", name="Stop repeating")).to_have_count(0)

            ctx.close()

            # --- Mobile Light (390x844) ---
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            sign_in_demo_alex(mpage, base_url)
            mpage.get_by_role("tab", name="Settings").click()
            mpage.locator(".recurring-row").filter(has_text="PG&E").locator(".recurring-row-trigger").click()
            expect(mpage.locator("#recurring-detail-title")).to_contain_text("Electric & Gas")
            expect(mpage.locator(".detail-subtitle")).to_contain_text("PG&E")
            expect(mpage.locator(".recurring-instance-row")).to_have_count(3)
            assert_no_horizontal_overflow(mpage, "mobile-recurring-detail-light")
            save_shot(mpage, shot_dir, "mobile-recurring-detail-light.png", full_page=True)
            mctx.close()

            assert not console_errors, f"Unexpected console errors: {console_errors}"
            assert not page_errors, f"Unexpected page errors: {page_errors}"
        finally:
            browser.close()


def main() -> None:
    assert BINARY.exists(), f"Server binary not found at {BINARY}; build first"
    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else DEFAULT_SHOT_DIR
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-rec-mgmt-") as tmpdir:
        env = os.environ.copy()
        env.update(
            {
                "ENV": "development",
                "DEV_AUTH": "true",
                "PORT": str(port),
                "DATABASE_PATH": str(pathlib.Path(tmpdir) / "test.db"),
                "ATTACHMENTS_DIR": str(pathlib.Path(tmpdir) / "attachments"),
                "SESSION_SECRET": "test-session-secret-rec-mgmt-e2e-012345",
            }
        )
        proc = subprocess.Popen(
            [str(BINARY)],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        try:
            wait_for_health(base_url)
            run_tests(base_url, shot_dir)
            print(f"PASS: e2e/test_recurring_management_ui.py (screenshots: {shot_dir})")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
