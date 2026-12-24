#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for viewable & structured Activity Log entries (Issue #18)."""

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


def assert_no_raw_json(text: str, label: str) -> None:
    assert "{" not in text and "}" not in text, f"{label}: unexpected raw JSON braces in: {text!r}"


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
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
            # --- 1. Desktop flow (1280x860) ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

            # Change group default split via Settings tab inline form: equal -> percent (60/40)
            page.get_by_role("tab", name="Settings").click()
            settings_panel = page.locator("#panel-settings")
            expect(settings_panel.get_by_role("heading", name="Default Split")).to_be_visible()
            settings_panel.get_by_role("button", name="Percent (%)").click()
            percent_inputs = settings_panel.locator('input[type="number"], input[inputmode="decimal"]')
            expect(percent_inputs.first).to_be_visible()
            percent_inputs.first.fill("60")
            settings_panel.get_by_role("button", name="Save Default").click()
            expect(settings_panel.get_by_role("status").filter(has_text="Default split saved.")).to_be_visible()

            # Add a monthly recurring expense from Ledger tab
            page.get_by_role("tab", name="Ledger").click()
            page.get_by_role("button", name="Add Expense").click()
            exp_dialog = page.locator("dialog[open]")
            expect(exp_dialog.locator("#add-exp-desc")).to_be_visible()
            exp_dialog.locator("#add-exp-desc").fill("Trash Service")
            exp_dialog.locator("#add-exp-date").fill("2026-12-18")
            exp_dialog.locator("#add-exp-amount").fill("45.00")
            exp_dialog.locator("#add-exp-repeat-monthly").check()
            exp_dialog.get_by_role("button", name="Add Expense").click()
            expect(exp_dialog).to_have_count(0)

            # Open Activity tab
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            expect(page.get_by_text("Recent Activity")).to_be_visible()

            # 1a. Verify default_split_updated entry is viewable and supports keyboard Enter toggle
            ds_row = page.locator(".activity-row").filter(has_text="changed default split")
            expect(ds_row).to_be_visible()
            ds_toggle_btn = ds_row.get_by_role("button", name=re.compile(r"^View details for "))
            expect(ds_toggle_btn).to_have_attribute("aria-expanded", "false")
            ds_toggle_btn.focus()
            page.keyboard.press("Enter")
            # Label stays state-independent while aria-expanded flips to true.
            expect(ds_toggle_btn).to_have_attribute("aria-expanded", "true")
            expect(ds_toggle_btn).to_have_text("Hide")
            ds_panel = ds_row.locator(".activity-detail-panel")
            expect(ds_panel).to_be_visible()
            expect(ds_panel).to_contain_text("Default Split Change")
            expect(ds_panel).to_contain_text("Equal")
            expect(ds_panel).to_contain_text("Percent")
            expect(ds_panel).to_contain_text("Alex: 60%")
            expect(ds_panel).to_contain_text("Sam: 40%")
            assert_no_raw_json(ds_panel.inner_text(), "default_split_updated detail")
            # Press Enter again to collapse, then click to re-open for screenshot.
            page.keyboard.press("Enter")
            expect(ds_toggle_btn).to_have_attribute("aria-expanded", "false")
            expect(ds_panel).to_have_count(0)
            ds_toggle_btn.click()
            expect(ds_panel).to_be_visible()

            # 1b. Verify recurring_created entry expands with clean default split copy
            rec_row = page.locator(".activity-row").filter(
                has_text="set Trash Service ($45.00) to repeat monthly"
            )
            expect(rec_row).to_be_visible()
            rec_row.get_by_role("button", name=re.compile(r"^View details for ")).click()
            rec_panel = rec_row.locator(".activity-detail-panel")
            expect(rec_panel).to_be_visible()
            expect(rec_panel).to_contain_text("Recurring Bill Details")
            expect(rec_panel).to_contain_text("$45.00")
            expect(rec_panel).to_contain_text("18th")
            expect(rec_panel).to_contain_text("Jan 18, 2027")
            expect(rec_panel).to_contain_text("Follows group default")
            assert "Group default · Follows group default" not in rec_panel.inner_text()
            expect(rec_panel.get_by_role("button", name=re.compile(r"^View Expense for "))).to_be_visible()
            expect(rec_panel.get_by_role("button", name=re.compile(r"^View Recurring Bills for "))).to_be_visible()
            assert_no_raw_json(rec_panel.inner_text(), "recurring_created detail")

            # 1c. Verify expense row Details toggle expands cleanly (no raw JSON)
            exp_row = page.locator(".activity-row").filter(
                has_text="Alex added Trash Service ($45.00)"
            )
            expect(exp_row).to_be_visible()
            exp_details_btn = exp_row.get_by_role("button", name=re.compile(r"^Details for "))
            expect(exp_details_btn).to_have_attribute("aria-expanded", "false")
            exp_details_btn.click()
            expect(exp_details_btn).to_have_attribute("aria-expanded", "true")
            exp_panel = exp_row.locator(".activity-detail-panel")
            expect(exp_panel).to_be_visible()
            expect(exp_panel).to_contain_text("$45.00")
            assert_no_raw_json(exp_panel.inner_text(), "expense detail")

            # 1d. Verify seeded settlement entry expands cleanly with Alex: C3, Sam: C3
            settled_row = page.locator(".activity-row").filter(
                has=page.locator(".badge", has_text=re.compile(r"^settled$"))
            ).first
            expect(settled_row).to_be_visible()
            settled_row.get_by_role("button", name=re.compile(r"^View details for ")).click()
            settled_panel = settled_row.locator(".activity-detail-panel")
            expect(settled_panel).to_be_visible()
            expect(settled_panel).to_contain_text("Settlement Details")
            expect(settled_panel).to_contain_text("→")
            expect(settled_panel).to_contain_text("Venmo")
            expect(settled_panel).to_contain_text("Alex: C3, Sam: C3")
            expect(settled_panel.get_by_role("button", name=re.compile(r"^View on Ledger for "))).to_be_visible()
            assert_no_raw_json(settled_panel.inner_text(), "settlement detail")

            # 1e. Verify seeded refund entry expands cleanly with WCAG 2.5.3 label & single View Expense button
            refund_row = page.locator(".activity-row").filter(
                has=page.locator(".badge", has_text=re.compile(r"^refund created$"))
            ).first
            expect(refund_row).to_be_visible()
            expect(refund_row.get_by_role("button", name=re.compile(r"^View Expense for "))).to_have_count(1)
            refund_row.get_by_role("button", name=re.compile(r"^Details for ")).click()
            refund_panel = refund_row.locator(".activity-detail-panel")
            expect(refund_panel).to_be_visible()
            expect(refund_panel).to_contain_text("Refund Details")
            expect(refund_panel).to_contain_text("Amount")
            expect(refund_panel).to_contain_text("Credited splits")
            expect(refund_row.get_by_role("button", name=re.compile(r"^View Expense for "))).to_have_count(1)
            assert_no_raw_json(refund_panel.inner_text(), "refund detail")

            assert_no_horizontal_overflow(page, "desktop light activity expanded")
            maybe_shot(page, shot_dir, "desktop-activity-expanded.png", full_page=True)

            # Click "View on Ledger" from settlement detail panel -> switches to Ledger tab
            settled_panel.get_by_role("button", name=re.compile(r"^View on Ledger for ")).click()
            expect(page.locator("#panel-ledger")).to_be_visible()

            # Re-open Activity tab and click "View Expense" from recurring activity row -> opens inline ItemDetailView
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            rec_row = page.locator(".activity-row").filter(
                has_text="set Trash Service ($45.00) to repeat monthly"
            )
            rec_row.get_by_role("button", name=re.compile(r"^View details for ")).click()
            rec_row.locator(".activity-detail-panel").get_by_role(
                "button", name=re.compile(r"^View Expense for ")
            ).click()
            expect(page.get_by_role("button", name="← Back to Activity")).to_be_visible()
            expect(page.get_by_role("heading", name=re.compile("Trash Service"))).to_be_visible()
            expect(page.locator("main")).to_contain_text("$45.00")
            page.get_by_role("button", name="← Back to Activity").click()

            # Re-open Activity tab and click "View Recurring Bills" -> jumps to Settings and focuses Recurring Bills in viewport
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            rec_row = page.locator(".activity-row").filter(
                has_text="set Trash Service ($45.00) to repeat monthly"
            )
            rec_row.get_by_role("button", name=re.compile(r"^View details for ")).click()
            rec_row.locator(".activity-detail-panel").get_by_role(
                "button", name=re.compile(r"^View Recurring Bills for ")
            ).click()
            expect(page.locator("#panel-settings")).to_be_visible()
            recurring_sec = page.locator("#recurring-bills-section")
            expect(recurring_sec).to_be_visible()
            expect(recurring_sec).to_contain_text("Trash Service")
            expect(recurring_sec).to_be_in_viewport()
            expect(recurring_sec).to_be_focused()

            # Dark mode sanity check on desktop with expanded detail panel
            page.emulate_media(color_scheme="dark")
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            dark_ds = page.locator(".activity-row").filter(has_text="changed default split")
            dark_ds.get_by_role("button", name=re.compile(r"^View details for ")).click()
            dark_panel = dark_ds.locator(".activity-detail-panel")
            expect(dark_panel).to_be_visible()
            colors = page.evaluate(
                """() => {
                    const bodyBg = getComputedStyle(document.body).backgroundColor;
                    const panel = document.querySelector('.activity-detail-panel');
                    const panelBg = getComputedStyle(panel).backgroundColor;
                    const panelFg = getComputedStyle(panel).color;
                    return { bodyBg, panelBg, panelFg };
                }"""
            )
            assert colors["bodyBg"] not in ("rgb(255, 255, 255)", "rgba(0, 0, 0, 0)"), f"Unexpected dark body bg: {colors}"
            assert colors["panelBg"] not in ("rgb(255, 255, 255)", "rgb(243, 237, 227)"), f"Expected dark panel bg: {colors}"
            assert colors["panelFg"] != colors["panelBg"], f"Panel fg/bg match in dark mode: {colors}"
            assert_no_horizontal_overflow(page, "desktop dark activity expanded")
            ctx.close()

            # --- 2. Mobile flow (390x844) ---
            mob_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mob_page = mob_ctx.new_page()
            attach_error_listeners(mob_page, console_errors, page_errors)

            mob_page.goto(base_url, wait_until="networkidle")
            mob_page.get_by_role("button", name="Alex", exact=False).first.click()
            mob_page.get_by_role("tab", name="Activity").click()
            expect(mob_page.locator("#panel-activity")).to_be_visible()

            mob_ds = mob_page.locator(".activity-row").filter(has_text="changed default split")
            mob_ds.get_by_role("button", name=re.compile(r"^View details for ")).click()
            expect(mob_ds.locator(".activity-detail-panel")).to_be_visible()

            mob_rec = mob_page.locator(".activity-row").filter(
                has_text="set Trash Service ($45.00) to repeat monthly"
            )
            mob_rec.get_by_role("button", name=re.compile(r"^View details for ")).click()
            expect(mob_rec.locator(".activity-detail-panel")).to_be_visible()

            mob_settled = mob_page.locator(".activity-row").filter(
                has=mob_page.locator(".badge", has_text=re.compile(r"^settled$"))
            ).first
            mob_settled.get_by_role("button", name=re.compile(r"^View details for ")).click()
            expect(mob_settled.locator(".activity-detail-panel")).to_be_visible()

            assert_no_horizontal_overflow(mob_page, "mobile activity expanded")
            maybe_shot(mob_page, shot_dir, "mobile-activity-expanded.png", full_page=True)
            mob_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors detected: {console_errors}"
    assert not page_errors, f"Page errors detected: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Binary not found at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-activity-e2e-") as tmp:
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "SESSION_SECRET": "test-session-secret-32-bytes-minimum-1234",
                "DATABASE_PATH": str(pathlib.Path(tmp) / "activity_e2e.db"),
                "ATTACHMENTS_DIR": str(pathlib.Path(tmp) / "attachments"),
                "VAPID_PUBLIC_KEY": "",
                "VAPID_PRIVATE_KEY": "",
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
            run_tests(base_url, shot_dir)
            print("PASS: test_activity_log_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
