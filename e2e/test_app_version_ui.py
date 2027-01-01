#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for build version / commit ID display and /api/health metadata."""

from __future__ import annotations

import json
import pathlib
import re
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)
from nav_helpers import open_app_menu

SHORT_COMMIT_RE = re.compile(r"^[0-9a-f]{7}(-dirty)?$")


def _wait_menu_visible(page: Page) -> None:
    page.wait_for_function(
        """() => {
            const panel = document.querySelector('#app-menu-panel');
            return Boolean(panel && getComputedStyle(panel).opacity === '1');
        }""",
        timeout=5_000,
    )


def _fetch_health_label(base_url: str) -> str:
    with urllib.request.urlopen(f"{base_url}/api/health", timeout=5) as resp:
        assert resp.status == 200, f"Expected /api/health 200, got {resp.status}"
        payload = json.loads(resp.read().decode("utf-8"))
    assert payload.get("status") == "ok", f"Unexpected health payload: {payload!r}"
    commit = payload.get("commit", "")
    assert isinstance(commit, str) and SHORT_COMMIT_RE.match(commit), (
        f"Expected /api/health commit matching {SHORT_COMMIT_RE.pattern!r}, got {commit!r} (payload={payload!r})"
    )
    version = str(payload.get("version") or "").strip()
    if version and version != commit:
        return f"{version} ({commit})"
    return version or commit


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    expected_label = _fetch_health_label(base_url)

    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()
        try:
            # Desktop context: open AppMenu, verify label matches /api/health, check offline visibility.
            d_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
            d_page = d_ctx.new_page()
            attach_error_listeners(d_page, console_errors, page_errors)
            d_page.goto(base_url, wait_until="networkidle")
            d_page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(d_page.get_by_role("button", name="+ Add Expense")).to_be_visible()

            menu_panel = open_app_menu(d_page)
            _wait_menu_visible(d_page)
            build_info = menu_panel.get_by_test_id("app-build-info")
            expect(build_info).to_be_visible()
            expect(build_info).to_contain_text("Version")
            expect(build_info.locator(".app-menu-footer-value")).to_have_text(expected_label)
            assert_no_horizontal_overflow(d_page, "desktop-app-menu-version")
            maybe_shot(d_page, shot_dir, "after-menu-desktop.png", full_page=False)

            # Build metadata is baked into the bundle and stays visible while offline.
            d_ctx.set_offline(True)
            expect(build_info).to_be_visible()
            expect(build_info.locator(".app-menu-footer-value")).to_have_text(expected_label)
            d_ctx.set_offline(False)
            d_ctx.close()

            # Mobile 390x844 context: verify footer renders cleanly without overflow.
            m_ctx = browser.new_context(viewport={"width": 390, "height": 844})
            m_page = m_ctx.new_page()
            attach_error_listeners(m_page, console_errors, page_errors)
            m_page.goto(base_url, wait_until="networkidle")
            m_page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(m_page.get_by_role("button", name="+ Add Expense")).to_be_visible()

            m_panel = open_app_menu(m_page)
            _wait_menu_visible(m_page)
            m_build_info = m_panel.get_by_test_id("app-build-info")
            expect(m_build_info).to_be_visible()
            expect(m_build_info).to_contain_text("Version")
            expect(m_build_info.locator(".app-menu-footer-value")).to_have_text(expected_label)
            assert_no_horizontal_overflow(m_page, "mobile-app-menu-version")
            maybe_shot(m_page, shot_dir, "after-menu-mobile.png", full_page=False)
            m_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-app-version-") as srv:
        run_tests(srv.base_url, shot_dir)
        print("OK: App version / commit ID display and /api/health metadata E2E passed.")


def test_app_version_ui() -> None:
    main()


if __name__ == "__main__":
    main()
