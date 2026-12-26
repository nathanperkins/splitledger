#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Settlement Details page (Issue #17)."""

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

from nav_helpers import close_app_menu, open_app_menu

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


def attach_error_listeners(
    page: Page,
    console_errors: list[str],
    page_errors: list[str],
    ignore_status_404: bool = False,
) -> None:
    def on_console(msg) -> None:
        if msg.type != "error":
            return
        if ignore_status_404 and "404" in msg.text:
            return
        console_errors.append(msg.text)

    page.on("console", on_console)
    page.on("pageerror", lambda err: page_errors.append(str(err)))


def assert_no_horizontal_overflow(page: Page, label: str) -> None:
    overflow = page.evaluate(
        "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
    )
    assert overflow["scrollWidth"] <= overflow["innerWidth"], (
        f"{label}: horizontal overflow detected: {overflow}"
    )


def maybe_shot(
    page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = True
) -> None:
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
            # 1. Desktop light mode
            ctx = browser.new_context(
                viewport={"width": 1280, "height": 860}, color_scheme="light"
            )
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Sam").click()
            menu_panel = open_app_menu(page)
            expect(
                menu_panel.get_by_role("group", name="Groups").get_by_role(
                    "button", name="Household"
                )
            ).to_be_visible()
            close_app_menu(page)
            expect(page.locator(".balance-amount")).to_have_text("$158.10 you owe")

            # Click the C3 settlement line on Ledger -> opens Settlement Details page.
            top_line_btn = page.locator(".settlement-line button.settlement-pill-btn").first
            expect(top_line_btn).to_be_visible()
            expect(top_line_btn).to_contain_text(
                "Settled up · Dec 15 · You paid Alex $90.00 via Venmo"
            )
            top_line_btn.click()

            expect(page.get_by_role("heading", name="Settlement C3")).to_be_visible()
            expect(page).to_have_url(re.compile(r"/groups/[^/]+/settlements/[^/]+$"))
            expect(page).to_have_title(re.compile(r"^Settlement C3 · Household · SplitLedger$"))
            expect(page.locator(".settlement-hero-amount.tone-neg")).to_have_text("$90.00 you paid")
            expect(page.locator(".settlement-hero-net .spending-stat-sub")).to_have_text("You paid")
            expect(page.get_by_text("You paid Alex")).to_be_visible()
            expect(page.get_by_role("heading", name="Category Breakdown")).to_be_visible()
            expect(page.get_by_role("heading", name="Tag Breakdown")).to_be_visible()
            expect(page.get_by_role("heading", name=re.compile(r"^Settled Items \(\d+\)$"))).to_be_visible()

            c3_url = page.url
            group_id = re.search(r"/groups/([^/]+)/settlements/", c3_url).group(1)  # type: ignore[union-attr]

            # Check initial gross spend value and settled item count.
            settled_heading = page.get_by_role("heading", name=re.compile(r"^Settled Items \(\d+\)$"))
            initial_heading_text = settled_heading.text_content() or ""
            gross_spend_val = (
                page.locator(".spending-stat-card")
                .filter(has_text="Gross Spend")
                .locator(".spending-stat-value")
            )
            initial_gross_spend = gross_spend_val.text_content() or ""
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            assert_no_horizontal_overflow(page, "desktop-settlement-details-light")
            maybe_shot(page, shot_dir, "desktop-settlement-details-light.png")

            # 2. Interactive Category filtering updates KPIs, bars, and settled items list.
            cat_group = page.get_by_role("group", name="Filter settlement spending by category")
            cat_buttons = cat_group.get_by_role("button")
            expect(cat_buttons.first).to_be_visible()
            first_cat_name = cat_buttons.first.inner_text().strip()
            cat_buttons.first.click()
            expect(cat_buttons.first).to_have_attribute("aria-pressed", "true")
            expect(page.get_by_role("button", name="Clear filters")).to_be_visible()
            expect(settled_heading).not_to_have_text(initial_heading_text)
            expect(gross_spend_val).not_to_have_text(initial_gross_spend)

            # Clear filters restores full settled items count and KPI.
            page.get_by_role("button", name="Clear filters").click()
            expect(settled_heading).to_have_text(initial_heading_text)
            expect(gross_spend_val).to_have_text(initial_gross_spend)

            # Interactive Tag filtering (seeded C3 always has tags).
            tag_group = page.get_by_role("group", name="Filter settlement spending by tag")
            tag_buttons = tag_group.get_by_role("button")
            expect(tag_buttons.first).to_be_visible()
            tag_buttons.first.click()
            expect(tag_buttons.first).to_have_attribute("aria-pressed", "true")
            expect(page.get_by_role("button", name="Clear filters")).to_be_visible()
            expect(settled_heading).not_to_have_text(initial_heading_text)
            expect(gross_spend_val).not_to_have_text(initial_gross_spend)
            page.get_by_role("button", name="Clear filters").click()
            expect(settled_heading).to_have_text(initial_heading_text)
            expect(gross_spend_val).to_have_text(initial_gross_spend)

            # Re-verify clicking category bar toggles filter cleanly.
            cat_bar_btn = page.locator(".spending-bar-btn").filter(has_text=first_cat_name).first
            cat_bar_btn.click()
            expect(cat_bar_btn).to_have_attribute("aria-pressed", "true")
            page.get_by_role("button", name="Clear filters").click()

            # 3. Clicking a settled expense opens ItemDetailView with "← Back to Settlement" returning to exact settlement.
            first_settled_item = page.locator("section[aria-labelledby='settled-items-heading'] .card-click").first
            first_settled_item.click()
            back_to_settlement_btn = page.get_by_role("button", name="← Back to Settlement")
            expect(back_to_settlement_btn).to_be_visible()
            expect(page).to_have_url(re.compile(r"/groups/[^/]+/expenses/[^/]+$"))
            back_to_settlement_btn.click()
            expect(page).to_have_url(c3_url)
            expect(page.get_by_role("heading", name="Settlement C3")).to_be_visible()

            # 4. Browser Back / Forward / hard reload preserves Settlement Details view cleanly.
            page.go_back()
            expect(page).to_have_url(re.compile(r"/groups/[^/]+/ledger$"))
            page.go_forward()
            expect(page).to_have_url(c3_url)
            expect(page.get_by_role("heading", name="Settlement C3")).to_be_visible()

            page.reload(wait_until="networkidle")
            expect(page).to_have_url(c3_url)
            expect(page.get_by_role("heading", name="Settlement C3")).to_be_visible()

            # 5. Activity tab -> View Settlement button opens Settlement Details with "← Back to Activity".
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page).to_have_url(re.compile(r"/groups/[^/]+/ledger$"))
            page.get_by_role("tab", name="Activity").click()
            expect(page).to_have_url(re.compile(r"/groups/[^/]+/activity$"))
            settled_row = page.locator(".activity-row").filter(
                has=page.locator(".badge", has_text=re.compile(r"^settled$"))
            ).first
            expect(settled_row).to_be_visible()
            settled_row.get_by_role("button", name=re.compile(r"View details for|View")).first.click()
            view_settlement_btn = page.get_by_role("button", name=re.compile(r"View Settlement"))
            expect(view_settlement_btn).to_be_visible()
            view_settlement_btn.click()
            expect(page.get_by_role("heading", name="Settlement C3")).to_be_visible()
            expect(page.get_by_role("button", name="← Back to Activity")).to_be_visible()
            page.get_by_role("button", name="← Back to Activity").click()
            expect(page).to_have_url(re.compile(r"/groups/[^/]+/activity$"))

            # 6. Unknown checkpoint URL shows graceful error state with Back to Ledger.
            err_console: list[str] = []
            err_page_errors: list[str] = []
            err_ctx = browser.new_context(
                viewport={"width": 1280, "height": 860}, color_scheme="light"
            )
            err_page = err_ctx.new_page()
            attach_error_listeners(err_page, err_console, err_page_errors, ignore_status_404=True)
            err_page.goto(base_url, wait_until="networkidle")
            err_page.get_by_role("button", name="Sam").click()
            err_menu = open_app_menu(err_page)
            expect(
                err_menu.get_by_role("group", name="Groups").get_by_role(
                    "button", name="Household"
                )
            ).to_be_visible()
            close_app_menu(err_page)
            err_page.goto(
                f"{base_url}/groups/{group_id}/settlements/does-not-exist",
                wait_until="networkidle",
            )
            expect(err_page.get_by_role("heading", name="Settlement Not Found")).to_be_visible()
            err_page.get_by_role("button", name="Back to Ledger").first.click()
            expect(err_page).to_have_url(re.compile(r"/groups/[^/]+/ledger$"))
            assert not err_console, f"Unexpected console errors on 404 test: {err_console}"
            assert not err_page_errors, f"Unexpected page errors on 404 test: {err_page_errors}"
            err_ctx.close()
            ctx.close()

            # 7. Desktop dark mode screenshot
            dark_ctx = browser.new_context(
                viewport={"width": 1280, "height": 860}, color_scheme="dark"
            )
            dark_page = dark_ctx.new_page()
            attach_error_listeners(dark_page, console_errors, page_errors)
            dark_page.goto(c3_url, wait_until="networkidle")
            dark_page.get_by_role("button", name="Sam").click()
            expect(dark_page.get_by_role("heading", name="Settlement C3")).to_be_visible()
            assert_no_horizontal_overflow(dark_page, "desktop-settlement-details-dark")
            maybe_shot(dark_page, shot_dir, "desktop-settlement-details-dark.png")
            dark_ctx.close()

            # 8. Mobile 390x844 layout check & screenshot
            mob_ctx = browser.new_context(
                viewport={"width": 390, "height": 844}, color_scheme="light"
            )
            mob_page = mob_ctx.new_page()
            attach_error_listeners(mob_page, console_errors, page_errors)
            mob_page.goto(c3_url, wait_until="networkidle")
            mob_page.get_by_role("button", name="Sam").click()
            expect(mob_page.get_by_role("heading", name="Settlement C3")).to_be_visible()
            assert_no_horizontal_overflow(mob_page, "mobile-settlement-details")
            maybe_shot(mob_page, shot_dir, "mobile-settlement-details.png")
            mob_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    if not BINARY.exists():
        raise FileNotFoundError(f"Binary not found at {BINARY}; run `task build` first.")

    shot_env = (
        os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
        or os.environ.get("SCREENSHOT_DIR", "").strip()
    )
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-settlement-details-") as tmp:
        tmp_path = pathlib.Path(tmp)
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
                "SESSION_SECRET": "e2e-settlement-details-secret-value-123456",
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
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)

    print("E2E settlement details UI tests PASSED.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
