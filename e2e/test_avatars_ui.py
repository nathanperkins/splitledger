#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for user avatars (emoji/color picker, photo upload, remove)."""

from __future__ import annotations

import base64
import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from nav_helpers import close_app_menu, open_app_menu, open_profile

ROOT = pathlib.Path(__file__).resolve().parent.parent
BINARY = ROOT / "bin" / "splitledger"

# Valid 1x1 teal PNG bytes (base64-encoded so zero external fixtures are required).
TINY_PNG_BYTES = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    png_path = tmp_path / "avatar.png"
    png_path.write_bytes(TINY_PNG_BYTES)
    bad_path = tmp_path / "not-an-image.txt"
    bad_path.write_text("definitely not an image", encoding="utf-8")

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # 1. Desktop light context: verify seeded avatars, emoji/color picker, photo upload/remove, error handling.
        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        # Signed-out dev sign-in list shows seeded emoji avatars.
        expect(page.locator(".dev-user-btn .user-avatar-emoji").first).to_be_visible()
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # Seeded emoji avatars appear inside AppMenu (profile & demo switcher) and ledger cards.
        menu_panel = open_app_menu(page)
        header_profile_btn = menu_panel.locator(".app-menu-profile-btn", has_text="Alex")
        expect(header_profile_btn.locator(".user-avatar-emoji")).to_have_text("🦊")
        expect(menu_panel.get_by_role("group", name="Switch demo user").locator(".user-avatar-emoji").first).to_be_visible()
        close_app_menu(page)
        expect(page.locator(".ledger-card .user-avatar-emoji").first).to_be_visible()
        assert_no_horizontal_overflow(page, "desktop-light-ledger")

        # Open an expense detail view and check payer + history/comments avatars.
        page.locator(".ledger-card .card-click").first.click()
        expect(page.locator("#item-history-heading")).to_be_visible()
        expect(page.locator(".history-item-head .user-avatar").first).to_be_visible()
        page.get_by_role("button", name="Back to Ledger").click()

        # Check Activity tab avatars.
        page.get_by_role("tab", name="Activity").click()
        expect(page.locator(".activity-row .activity-meta .user-avatar").first).to_be_visible()

        # Check Group Settings member roster avatars.
        page.get_by_role("tab", name="Settings").click()
        expect(page.locator(".settings-member-row .user-avatar").first).to_be_visible()
        expect(page.locator(".settings-member-row .user-avatar-emoji", has_text="🦊")).to_be_visible()

        # Back to Ledger and open Profile & Avatar dialog.
        page.get_by_role("tab", name="Ledger").click()
        dialog = open_profile(page, "Alex")
        expect(dialog.get_by_role("heading", name="Profile & Avatar")).to_be_visible()

        # Change emoji + color preset, verify live preview, capture desktop-avatar-profile-light.png.
        dialog.get_by_role("button", name="Use 🦉 emoji").click()
        dialog.get_by_role("button", name="Indigo color").click()
        preview = dialog.locator(".avatar-settings-preview-row .user-avatar")
        expect(preview.locator(".user-avatar-emoji")).to_have_text("🦉")
        expect(preview).to_have_class(
            __import__("re").compile(r"user-avatar-bg-4338ca")
        )
        maybe_shot(page, shot_dir, "desktop-avatar-profile-light.png")

        dialog.get_by_role("button", name="Save Profile").click()
        expect(dialog).to_be_hidden()

        # Reload and verify emoji + color persisted across UI.
        page.reload(wait_until="networkidle")
        menu_panel = open_app_menu(page)
        profile_btn = menu_panel.locator(".app-menu-profile-btn", has_text="Alex")
        expect(profile_btn.locator(".user-avatar-emoji")).to_have_text("🦉")
        expect(profile_btn.locator(".user-avatar")).to_have_class(
            __import__("re").compile(r"user-avatar-bg-4338ca")
        )

        # Open Profile dialog and attempt invalid file upload -> role="alert" error shown.
        profile_btn.click()
        expect(dialog).to_be_visible()
        dialog.locator("#profile-avatar-file").set_input_files(str(bad_path))
        expect(dialog.locator('[role="alert"]')).to_contain_text("JPEG, PNG, or WebP")

        # Upload a valid PNG profile photo -> displays <img>, persists across reload.
        dialog.locator("#profile-avatar-file").set_input_files(str(png_path))
        expect(dialog.locator('[role="status"]').first).to_contain_text("Profile photo updated.")
        expect(dialog.locator(".avatar-settings-preview-row .user-avatar-img")).to_be_visible()
        dialog.get_by_role("button", name="Cancel").click()
        expect(dialog).to_be_hidden()

        page.reload(wait_until="networkidle")
        menu_panel = open_app_menu(page)
        profile_btn = menu_panel.locator(".app-menu-profile-btn", has_text="Alex")
        photo_img = profile_btn.locator(".user-avatar-img")
        expect(photo_img).to_be_visible()
        photo_loaded = page.evaluate(
            "() => { const img = document.querySelector('#app-menu-panel .app-menu-profile-btn .user-avatar-img'); return Boolean(img && img.complete && img.naturalWidth > 0); }"
        )
        assert photo_loaded, "Expected uploaded avatar photo to load cleanly after reload"

        # Remove Photo opens nested confirmation dialog; Escape and Cancel close only the confirm dialog.
        profile_btn.click()
        profile_dialog = page.get_by_role("dialog", name="Profile & Avatar")
        expect(profile_dialog).to_be_visible()
        profile_dialog.get_by_role("button", name="Remove Photo").click()
        confirm_remove = page.get_by_role("dialog", name="Remove profile photo?")
        expect(confirm_remove).to_be_visible()
        expect(confirm_remove.get_by_role("button", name="Cancel")).to_be_focused()
        page.keyboard.press("Escape")
        expect(confirm_remove).to_be_hidden()
        expect(profile_dialog).to_be_visible()
        expect(profile_dialog.locator(".avatar-settings-preview-row .user-avatar-img")).to_be_visible()
        profile_dialog.get_by_role("button", name="Remove Photo").click()
        confirm_remove = page.get_by_role("dialog", name="Remove profile photo?")
        confirm_remove.get_by_role("button", name="Cancel").click()
        expect(confirm_remove).to_be_hidden()
        expect(profile_dialog).to_be_visible()
        profile_dialog.get_by_role("button", name="Remove Photo").click()
        confirm_remove = page.get_by_role("dialog", name="Remove profile photo?")
        confirm_remove.get_by_role("button", name="Remove Photo").click()
        expect(confirm_remove).to_be_hidden()
        expect(profile_dialog.locator('[role="status"]').first).to_contain_text("Profile photo removed.")
        expect(profile_dialog.locator(".avatar-settings-preview-row .user-avatar-emoji")).to_have_text("🦉")
        profile_dialog.get_by_role("button", name="Cancel").click()
        expect(profile_dialog).to_be_hidden()

        menu_panel = open_app_menu(page)
        expect(menu_panel.locator(".app-menu-profile-btn .user-avatar-emoji")).to_have_text("🦉")
        close_app_menu(page)
        desktop_ctx.close()

        # 2. Desktop dark context: capture ledger showing crisp avatars in dark mode.
        dark_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="dark")
        dark_page = dark_ctx.new_page()
        attach_error_listeners(dark_page, console_errors, page_errors)
        dark_page.goto(base_url, wait_until="networkidle")
        dark_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(dark_page.get_by_role("button", name="Add Expense")).to_be_visible()
        expect(dark_page.locator(".ledger-card .user-avatar").first).to_be_visible()
        assert_no_horizontal_overflow(dark_page, "desktop-dark-ledger")
        maybe_shot(dark_page, shot_dir, "desktop-avatar-ledger-dark.png")
        dark_ctx.close()

        # 3. Mobile 390x844 context: verify Group Settings roster + zero horizontal overflow.
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
        mobile_page = mobile_ctx.new_page()
        attach_error_listeners(mobile_page, console_errors, page_errors)
        mobile_page.goto(base_url, wait_until="networkidle")
        mobile_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mobile_page.get_by_role("button", name="Add Expense")).to_be_visible()
        mobile_page.get_by_role("tab", name="Settings").click()
        expect(mobile_page.locator(".settings-member-row .user-avatar").first).to_be_visible()
        mobile_page.locator(".settings-member-list").scroll_into_view_if_needed()
        assert_no_horizontal_overflow(mobile_page, "mobile-settings")
        maybe_shot(mobile_page, shot_dir, "mobile-avatar-settings.png")
        mobile_ctx.close()

        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-avatars-") as tmp:
        tmp_path = pathlib.Path(tmp)
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SESSION_SECRET": "e2e-avatars-secret-key-0123456789",
                "DATABASE_PATH": str(tmp_path / "splitledger.db"),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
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
            print("PASS: e2e/test_avatars_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
