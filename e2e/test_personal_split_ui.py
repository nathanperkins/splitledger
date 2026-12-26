#!/usr/bin/env python3
"""Playwright E2E tests for the dedicated Personal split mode (#179)."""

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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is not None:
        page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run() -> None:
    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    if shot_dir is not None:
        shot_dir.mkdir(parents=True, exist_ok=True)

    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="splitledger_e2e_personal_") as tmpdir:
        db_path = os.path.join(tmpdir, "test.db")
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "DATABASE_PATH": db_path,
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO_DATA": "true",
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
            console_errors: list[str] = []
            page_errors: list[str] = []

            with sync_playwright() as p:
                browser = p.chromium.launch()
                ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="light")
                page = ctx.new_page()
                page.on("console", lambda msg: console_errors.append(msg.text) if msg.type == "error" else None)
                page.on("pageerror", lambda err: page_errors.append(str(err)))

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
                page.wait_for_timeout(150)
                maybe_shot(page, shot_dir, "personal_ledger_desktop_light.png")

                # Dark mode desktop screenshot.
                page.emulate_media(color_scheme="dark")
                card.scroll_into_view_if_needed()
                page.wait_for_timeout(150)
                maybe_shot(page, shot_dir, "personal_ledger_desktop_dark.png")

                # Mobile 390px screenshot + overflow check.
                page.emulate_media(color_scheme="light")
                page.set_viewport_size({"width": 390, "height": 844})
                card.scroll_into_view_if_needed()
                page.wait_for_timeout(150)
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
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    run()
