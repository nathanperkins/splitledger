#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for multi-cadence recurring bills (Issue #26)."""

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


def sign_in_demo_alex(page: Page, base_url: str) -> None:
    page.goto(base_url, wait_until="networkidle")
    page.get_by_role("button", name="Alex").click()
    expect(page.locator(".balance-amount")).to_be_visible()


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    today_utc = datetime.datetime.now(datetime.timezone.utc).date()
    today_iso = today_utc.isoformat()
    today_weekday = today_utc.strftime("%A")
    # Backdate 4 months so the quarterly expense creates a due suggestion card immediately.
    backdated_quarterly = (today_utc - datetime.timedelta(days=120)).isoformat()
    # Backdate 10 days so next_run_date (+7 days = today - 3 days) surfaces as due immediately.
    backdated_weekly_date = today_utc - datetime.timedelta(days=10)
    backdated_weekly = backdated_weekly_date.isoformat()
    weekly_weekday = backdated_weekly_date.strftime("%A")

    with sync_playwright() as p:
        browser = p.chromium.launch()
        try:
            context = browser.new_context(
                viewport={"width": 1280, "height": 800},
                color_scheme="light",
            )
            page = context.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            sign_in_demo_alex(page, base_url)

            # 1. Create a Quarterly recurring expense ($120.00) backdated so it surfaces as due on Ledger.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("City Water District")
            dialog.locator("#add-exp-desc").fill("Quarterly water bill")
            dialog.locator("#add-exp-date").fill(backdated_quarterly)
            dialog.locator("#add-exp-amount").fill("120.00")
            dialog.get_by_role("button", name="More options").click()

            repeat_cb = dialog.get_by_label("Repeat")
            expect(dialog.get_by_label("Frequency")).to_have_count(0)
            repeat_cb.check()
            freq_select = dialog.get_by_label("Frequency")
            expect(freq_select).to_be_visible()
            expect(freq_select).to_have_value("monthly")
            freq_select.select_option("quarterly")
            expect(dialog.get_by_text("Surfaces as a suggested bill in 3 months")).to_be_visible()

            assert_no_horizontal_overflow(page, "desktop-add-expense-quarterly")
            maybe_shot(page, shot_dir, "desktop-recurring-add-cadence-light.png", full_page=False)

            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # 2. Create a Weekly recurring expense ($22.50) backdated so it surfaces as due on Ledger.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("Trash & Recycling")
            dialog.locator("#add-exp-desc").fill("Curbside pickup")
            dialog.locator("#add-exp-date").fill(backdated_weekly)
            dialog.locator("#add-exp-amount").fill("22.50")
            dialog.get_by_role("button", name="More options").click()
            dialog.get_by_label("Repeat").check()
            dialog.get_by_label("Frequency").select_option("weekly")
            expect(
                dialog.get_by_text(f"Surfaces as a suggested bill next week · Every {weekly_weekday}")
            ).to_be_visible()
            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # 3. Create a Biweekly recurring expense ($35.00) dated today.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("Lawn Crew")
            dialog.locator("#add-exp-desc").fill("Mowing service")
            dialog.locator("#add-exp-date").fill(today_iso)
            dialog.locator("#add-exp-amount").fill("35.00")
            dialog.get_by_role("button", name="More options").click()
            dialog.get_by_label("Repeat").check()
            dialog.get_by_label("Frequency").select_option("biweekly")
            expect(
                dialog.get_by_text(
                    f"Surfaces as a suggested bill in 2 weeks · Every other {today_weekday}"
                )
            ).to_be_visible()
            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # 4. Verify due recurring suggestion cards on Ledger display accurate cadence and weekday text
            #    and Stop repeating modal displays cadence-specific copy.
            water_due = page.locator(".ledger-card-recurring").filter(has_text="City Water District")
            expect(water_due).to_be_visible()
            expect(water_due).to_contain_text("Repeats quarterly")

            trash_due = page.locator(".ledger-card-recurring").filter(has_text="Trash & Recycling")
            expect(trash_due).to_be_visible()
            expect(trash_due).to_contain_text(f"Every {weekly_weekday}")

            water_due.locator("button.card-click").click()
            expect(page.locator(".recurring-detail-view")).to_be_visible()
            page.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog.get_by_role("heading", name="Stop repeating quarterly bill?")).to_be_visible()
            expect(stop_dialog).to_contain_text("$120.00/quarter")
            stop_dialog.get_by_role("button", name="Cancel").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            page.get_by_role("button", name="← Back to Ledger").click()

            # 5. Verify Activity tab displays Frequency + weekday Schedule cleanly on recurring_created entries.
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            biweekly_act = page.locator(".activity-row").filter(has_text="Lawn Crew").filter(has_text="to repeat biweekly")
            expect(biweekly_act).to_be_visible()
            biweekly_act.locator("button[aria-expanded]").click()
            biweekly_panel = biweekly_act.locator(".activity-detail-panel")
            expect(biweekly_panel).to_contain_text("Biweekly")
            expect(biweekly_panel).to_contain_text(f"Every other {today_weekday}")
            expect(biweekly_panel).not_to_contain_text("Day ")
            expect(biweekly_panel).not_to_contain_text("Every month")

            # 6. Navigate to Recurring tab -> Recurring Bills and verify persistence across reload.
            page.get_by_role("tab", name="Recurring").click()
            expect(page.locator("#panel-recurring")).to_be_visible()
            recurring_section = page.locator("#recurring-bills-section")
            expect(recurring_section).to_be_visible()
            water_row = recurring_section.locator(".recurring-row").filter(has_text="City Water District")
            trash_row = recurring_section.locator(".recurring-row").filter(has_text="Trash & Recycling")
            lawn_row = recurring_section.locator(".recurring-row").filter(has_text="Lawn Crew")
            expect(water_row.locator(".badge", has_text="Quarterly")).to_be_visible()
            expect(trash_row.locator(".badge", has_text="Weekly")).to_be_visible()
            expect(trash_row).to_contain_text(f"Every {weekly_weekday}")
            expect(trash_row).not_to_contain_text("Day ")
            expect(lawn_row.locator(".badge", has_text="Biweekly")).to_be_visible()
            expect(lawn_row).to_contain_text(f"Every other {today_weekday}")
            expect(lawn_row).not_to_contain_text("Day ")

            page.reload(wait_until="domcontentloaded")
            recurring_section = page.locator("#recurring-bills-section")
            expect(recurring_section).to_be_visible()
            expect(
                recurring_section.locator(".recurring-row")
                .filter(has_text="City Water District")
                .locator(".badge", has_text="Quarterly")
            ).to_be_visible()
            reloaded_trash = recurring_section.locator(".recurring-row").filter(has_text="Trash & Recycling")
            expect(reloaded_trash.locator(".badge", has_text="Weekly")).to_be_visible()
            expect(reloaded_trash).to_contain_text(f"Every {weekly_weekday}")
            reloaded_lawn = recurring_section.locator(".recurring-row").filter(has_text="Lawn Crew")
            expect(reloaded_lawn.locator(".badge", has_text="Biweekly")).to_be_visible()
            expect(reloaded_lawn).to_contain_text(f"Every other {today_weekday}")

            assert_no_horizontal_overflow(page, "desktop-recurring-light")
            maybe_shot(page, shot_dir, "desktop-recurring-weekday-light.png", full_page=True)

            # Dark mode desktop screenshot of Recurring Bills tab.
            page.emulate_media(color_scheme="dark")
            page.evaluate("() => document.documentElement.setAttribute('data-theme', 'dark')")
            assert_no_horizontal_overflow(page, "desktop-recurring-dark")
            maybe_shot(page, shot_dir, "desktop-recurring-settings-dark.png", full_page=True)
            maybe_shot(page, shot_dir, "desktop-recurring-weekday-dark.png", full_page=True)

            context.close()

            # 7. Mobile viewport (390x844) layout check and screenshot.
            mobile_ctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="light",
            )
            mobile_page = mobile_ctx.new_page()
            attach_error_listeners(mobile_page, console_errors, page_errors)
            sign_in_demo_alex(mobile_page, base_url)
            mobile_page.get_by_role("tab", name="Recurring").click()
            expect(mobile_page.locator("#panel-recurring")).to_be_visible()
            mobile_rec = mobile_page.locator("#recurring-bills-section")
            expect(mobile_rec).to_be_visible()
            expect(mobile_rec.locator(".recurring-row").filter(has_text="City Water District")).to_be_visible()
            mobile_trash = mobile_rec.locator(".recurring-row").filter(has_text="Trash & Recycling")
            expect(mobile_trash).to_be_visible()
            expect(mobile_trash).to_contain_text(f"Every {weekly_weekday}")
            mobile_lawn = mobile_rec.locator(".recurring-row").filter(has_text="Lawn Crew")
            expect(mobile_lawn).to_be_visible()
            expect(mobile_lawn).to_contain_text(f"Every other {today_weekday}")
            assert_no_horizontal_overflow(mobile_page, "mobile-recurring")
            maybe_shot(mobile_page, shot_dir, "mobile-recurring-settings.png", full_page=True)
            mobile_ctx.close()

            assert not console_errors, f"Unexpected console errors: {console_errors}"
            assert not page_errors, f"Unexpected page errors: {page_errors}"
        finally:
            browser.close()


def main() -> None:
    assert BINARY.exists(), f"Server binary not found at {BINARY}; run task build first"
    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-cadences-") as tmpdir:
        env = os.environ.copy()
        env.update(
            {
                "ENV": "development",
                "DEV_AUTH": "true",
                "PORT": str(port),
                "DATABASE_PATH": str(pathlib.Path(tmpdir) / "test.db"),
                "ATTACHMENTS_DIR": str(pathlib.Path(tmpdir) / "attachments"),
                "SESSION_SECRET": "test-session-secret-cadences-e2e-012345",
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
            print("PASS: e2e/test_recurring_cadences_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
