#!/usr/bin/env python3
"""Playwright E2E tests for Spending view period breakouts & Group/My Share scope (#356)."""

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
    with tempfile.TemporaryDirectory(prefix="splitledger_e2e_spending_breakouts_") as tmpdir:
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
                alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
                if alex_btn.is_visible():
                    alex_btn.click()
                    page.wait_for_load_state("networkidle")

                # Open Spending tab.
                page.get_by_role("tab", name="Spending").click()
                page.wait_for_load_state("networkidle")
                expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()

                period_group = page.get_by_role("group", name="Spending period")
                scope_group = page.get_by_role("group", name="Spending scope")
                expect(period_group.get_by_role("button", name="Monthly")).to_have_attribute("aria-pressed", "true")
                expect(scope_group.get_by_role("button", name="Group")).to_have_attribute("aria-pressed", "true")
                expect(page.get_by_role("group", name="Filter group spending by involvement")).to_be_visible()
                maybe_shot(page, shot_dir, "spending_monthly_group.png")

                # Switch to My Share -> Participation filter hides and URL reflects scope=my_share.
                scope_group.get_by_role("button", name="My Share").click()
                page.wait_for_load_state("networkidle")
                expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")
                expect(page.get_by_role("group", name="Filter group spending by involvement")).to_be_hidden()
                assert "scope=my_share" in page.url, f"Expected scope=my_share in URL, got {page.url}"

                # Switch to Quarterly -> 3 monthly bars in Spending Trends.
                period_group.get_by_role("button", name="Quarterly").click()
                page.wait_for_load_state("networkidle")
                expect(page.get_by_role("heading", name="Quarterly Net Spending")).to_be_visible()
                expect(page.get_by_role("group", name=re.compile(r"Monthly net spend bar chart \(3 bars\)"))).to_be_visible()
                assert "period=quarter" in page.url, f"Expected period=quarter in URL, got {page.url}"
                maybe_shot(page, shot_dir, "spending_quarterly_my_share.png")

                # Switch to Yearly -> 12 monthly bars in Spending Trends.
                period_group.get_by_role("button", name="Yearly").click()
                page.wait_for_load_state("networkidle")
                expect(page.get_by_role("heading", name="Yearly Net Spending")).to_be_visible()
                expect(page.get_by_role("group", name=re.compile(r"Monthly net spend bar chart \(12 bars\)"))).to_be_visible()
                assert "period=year" in page.url, f"Expected period=year in URL, got {page.url}"

                # Switch to All-Time -> no prev/next navigation, static region shown.
                period_group.get_by_role("button", name="All-Time").click()
                page.wait_for_load_state("networkidle")
                expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
                expect(page.get_by_role("region", name="Selected period")).to_be_visible()
                expect(page.get_by_role("button", name=re.compile(r"^Previous "))).to_have_count(0)
                expect(page.get_by_role("button", name=re.compile(r"^Next "))).to_have_count(0)
                assert "period=all_time" in page.url, f"Expected period=all_time in URL, got {page.url}"
                maybe_shot(page, shot_dir, "spending_all_time.png")

                # Reload preserves period=all_time & scope=my_share.
                page.reload(wait_until="networkidle")
                expect(page.get_by_role("heading", name="All-Time Net Spending")).to_be_visible()
                expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")

                # Drill down from All-Time year bar -> Yearly, then from Yearly month bar -> Monthly.
                yearly_bars = page.locator(".spending-trends-chart .spending-trend-col")
                if yearly_bars.count() > 0:
                    yearly_bars.last.click()
                    page.wait_for_load_state("networkidle")
                    expect(page.get_by_role("heading", name="Yearly Net Spending")).to_be_visible()
                    month_bars = page.locator(".spending-trends-chart .spending-trend-col")
                    expect(month_bars).to_have_count(12)
                    month_bars.first.click()
                    page.wait_for_load_state("networkidle")
                    expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()

                # Navigate to default /spending then non-default query params and verify real Back resets cleanly.
                base_spending_url = re.sub(r"\?.*$", "", page.url)
                page.goto(base_spending_url, wait_until="networkidle")
                expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
                page.goto(f"{base_spending_url}?period=quarter&quarter=2025-Q2&scope=my_share", wait_until="networkidle")
                expect(page.get_by_role("heading", name="Quarterly Net Spending")).to_be_visible()
                expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")
                page.go_back(wait_until="networkidle")
                expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
                expect(scope_group.get_by_role("button", name="Group")).to_have_attribute("aria-pressed", "true")

                # Mobile viewport (390x844): verify no document-level horizontal overflow on 12-bar Yearly view.
                page.set_viewport_size({"width": 390, "height": 844})
                period_group.get_by_role("button", name="Yearly").click()
                page.wait_for_load_state("networkidle")
                overflow = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
                assert overflow <= 1, f"Unexpected horizontal overflow on 390px Yearly Spending view: {overflow}px"
                maybe_shot(page, shot_dir, "spending_yearly_mobile.png")

                assert not console_errors, f"Console errors: {console_errors}"
                assert not page_errors, f"Page errors: {page_errors}"
                browser.close()
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


if __name__ == "__main__":
    run()
