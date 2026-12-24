#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Phase 3 PWA Service Worker, Notifications UI, and Group Invites."""

from __future__ import annotations

import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.parse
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


def check_service_worker_asset(base_url: str) -> None:
    with urllib.request.urlopen(f"{base_url}/sw.js", timeout=5) as resp:
        assert resp.status == 200, f"Expected /sw.js 200, got {resp.status}"
        ct = (resp.headers.get("Content-Type") or "").lower()
        assert "javascript" in ct, f"Expected JS content-type for /sw.js, got {ct!r}"
        cc = (resp.headers.get("Cache-Control") or "").lower()
        assert "no-cache" in cc, f"Expected no-cache on /sw.js, got {cc!r}"
        body = resp.read().decode("utf-8")
        assert "notificationclick" in body and "showNotification" in body


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    check_service_worker_asset(base_url)

    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # --- 1. Alex desktop context: SW activation, Notifications section, Invite Partner dialog, Copy & Rotate ---
        alex_ctx = browser.new_context(
            viewport={"width": 1280, "height": 860},
            permissions=["clipboard-read", "clipboard-write"],
        )
        alex_page = alex_ctx.new_page()
        attach_error_listeners(alex_page, console_errors, page_errors)

        alex_page.goto(base_url, wait_until="networkidle")
        sw_registered = alex_page.evaluate(
            """async () => {
                if (!('serviceWorker' in navigator)) return false;
                await navigator.serviceWorker.ready;
                const reg = await navigator.serviceWorker.getRegistration('/');
                return Boolean(reg && reg.active);
            }"""
        )
        assert sw_registered, "Expected /sw.js service worker to register and activate at '/' scope"

        alex_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(alex_page.get_by_role("button", name="+ Add Expense")).to_be_visible()
        expect(alex_page.get_by_role("button", name="Invite Partner")).to_have_count(0)
        assert_no_horizontal_overflow(alex_page, "desktop-alex-ledger")

        # Open Profile dialog & verify Notifications section + iOS Home Screen hint.
        alex_page.get_by_role("button", name="Alex (@alex-demo)").click()
        profile_dialog = alex_page.locator("dialog[open]")
        expect(profile_dialog).to_be_visible()
        expect(profile_dialog.get_by_role("heading", name="Notifications")).to_be_visible()
        expect(profile_dialog.get_by_text("Server push not configured")).to_be_visible()
        expect(profile_dialog.get_by_role("button", name="Enable Notifications")).to_be_disabled()
        expect(
            profile_dialog.get_by_text("On iPhone/iPad, tap Share → Add to Home Screen first")
        ).to_be_visible()
        maybe_shot(alex_page, shot_dir, "desktop-profile-notifications.png", full_page=False)
        profile_dialog.get_by_role("button", name="Close").click()
        expect(profile_dialog).to_be_hidden()

        # Ensure Household group is selected, open Invite dialog from Settings tab, verify Copy & Rotate.
        alex_page.get_by_role("group", name="Groups").get_by_role("button", name="Household", exact=False).click()
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Household")
        alex_page.get_by_role("tab", name="Settings").click()
        expect(alex_page.locator("#panel-settings")).to_be_visible()
        alex_page.get_by_role("button", name="Invite", exact=True).click()
        invite_dialog = alex_page.locator("dialog[open]")
        expect(invite_dialog).to_be_visible()
        expect(invite_dialog.get_by_role("heading", name="Invite", exact=True)).to_be_visible()
        alex_page.wait_for_function(
            """() => {
                const el = document.querySelector('dialog[open] input[readonly]');
                return Boolean(el && el.value.includes('/invite/'));
            }""",
            timeout=10_000,
        )
        invite_input = invite_dialog.get_by_label("Invite link")
        first_invite_url = invite_input.input_value()
        assert first_invite_url.startswith(f"{base_url}/invite/"), f"Unexpected invite URL: {first_invite_url!r}"

        # Assert Copy Link shows "Copied", updates role="status", and button stays enabled.
        copy_btn = invite_dialog.locator(".copy-button")
        copy_btn.click()
        expect(copy_btn).to_have_text("Copied")
        expect(copy_btn).to_be_enabled()
        expect(invite_dialog.get_by_role("status")).to_contain_text("Copied")
        maybe_shot(alex_page, shot_dir, "desktop-invite-partner-dialog.png", full_page=False)

        # Generate New Link must rotate to a distinct URL.
        invite_dialog.get_by_role("button", name="Generate New Link").click()
        alex_page.wait_for_function(
            """(prev) => {
                const el = document.querySelector('dialog[open] input[readonly]');
                return Boolean(el && el.value.includes('/invite/') && el.value !== prev);
            }""",
            arg=first_invite_url,
            timeout=10_000,
        )
        invite_url = invite_input.input_value()
        assert invite_url != first_invite_url
        invite_dialog.get_by_role("button", name="Done").click()
        expect(invite_dialog).to_be_hidden()

        # Verify Alex opening their own invite shows "Already a member" without consuming it.
        alex_page.goto(invite_url, wait_until="networkidle")
        expect(alex_page.get_by_text("Already a member", exact=True)).to_be_visible()
        expect(alex_page.get_by_role("button", name="Join Group")).to_have_count(0)
        alex_page.get_by_role("button", name="Go to Ledger").click()
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Household")

        # Verify /?group=<id>&expense=<id> deep-link opens that expense detail view cleanly.
        household_group_id = alex_page.evaluate(
            """async () => {
                const res = await fetch('/api/groups');
                const data = await res.json();
                return data.groups.find(g => g.name === 'Household').id;
            }"""
        )
        first_expense_id = alex_page.evaluate(
            """async (gid) => {
                const res = await fetch(`/api/groups/${gid}/ledger`);
                const data = await res.json();
                return data.open_expenses[0].id;
            }""",
            household_group_id,
        )
        alex_page.goto(f"{base_url}/?group={household_group_id}&expense={first_expense_id}", wait_until="networkidle")
        expect(alex_page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
        assert urllib.parse.urlparse(alex_page.url).query == "", (
            f"Expected deep-link query cleaned from URL, got {alex_page.url!r}"
        )
        alex_ctx.close()

        # --- 2. Mobile context (390x844): verify Profile, Invite dialog, and Invite Accept layout ---
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mobile_page = mobile_ctx.new_page()
        attach_error_listeners(mobile_page, console_errors, page_errors)
        mobile_page.goto(base_url, wait_until="networkidle")
        mobile_page.get_by_role("button", name="Alex", exact=False).first.click()
        mobile_page.get_by_role("button", name="Alex (@alex-demo)").click()
        expect(mobile_page.locator("dialog[open]").get_by_role("heading", name="Notifications")).to_be_visible()
        assert_no_horizontal_overflow(mobile_page, "mobile-profile-notifications")
        mobile_page.locator("dialog[open]").get_by_role("button", name="Close").click()
        mobile_page.get_by_role("tab", name="Settings").click()
        expect(mobile_page.locator("#panel-settings")).to_be_visible()
        mobile_page.get_by_role("button", name="Invite", exact=True).click()
        expect(mobile_page.locator("dialog[open]").get_by_role("heading", name="Invite", exact=True)).to_be_visible()
        mobile_page.wait_for_function(
            """() => {
                const el = document.querySelector('dialog[open] input[readonly]');
                return Boolean(el && el.value.includes('/invite/'));
            }""",
            timeout=10_000,
        )
        assert_no_horizontal_overflow(mobile_page, "mobile-invite-partner-dialog")
        mobile_page.locator("dialog[open]").get_by_role("button", name="Done").click()

        # Sign out so Jordan can preview the valid invite at 390x844.
        mobile_page.get_by_role("button", name="Alex (@alex-demo)").click()
        mobile_page.locator("dialog[open]").get_by_role("button", name="Sign Out").click()
        mobile_page.goto(invite_url, wait_until="networkidle")
        mobile_page.get_by_role("button", name="Jordan", exact=False).click()
        expect(mobile_page.get_by_role("heading", name="Group Invite")).to_be_visible()
        expect(mobile_page.get_by_text("Signed in as Jordan")).to_be_visible()
        expect(mobile_page.get_by_text("Household", exact=False).first).to_be_visible()
        expect(mobile_page.get_by_text("Invited by Alex")).to_be_visible()
        expect(mobile_page.get_by_role("button", name="Join Group")).to_be_visible()
        assert_no_horizontal_overflow(mobile_page, "mobile-invite-accept")
        maybe_shot(mobile_page, shot_dir, "mobile-invite-accept.png", full_page=True)
        mobile_ctx.close()

        # --- 3. Fresh desktop context: sessionStorage restoration, malformed 404 alert, join & Already used ---
        jordan_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        jordan_page = jordan_ctx.new_page()
        attach_error_listeners(jordan_page, console_errors, page_errors)

        # Verify sessionStorage pending-invite restoration across redirect to '/'.
        pending_path = urllib.parse.urlparse(invite_url).path
        jordan_page.goto(base_url, wait_until="networkidle")
        jordan_page.evaluate(
            "(path) => window.sessionStorage.setItem('splitledger.pending_invite', path)",
            pending_path,
        )
        jordan_page.goto(base_url, wait_until="networkidle")
        assert urllib.parse.urlparse(jordan_page.url).path == pending_path, (
            f"Expected pending invite restored from sessionStorage, got {jordan_page.url!r}"
        )

        jordan_page.get_by_role("button", name="Jordan", exact=False).click()
        expect(jordan_page.get_by_role("heading", name="Group Invite")).to_be_visible()
        expect(jordan_page.get_by_text("Signed in as Jordan")).to_be_visible()
        expect(jordan_page.get_by_text("Household", exact=False).first).to_be_visible()
        expect(jordan_page.get_by_text("Invited by Alex")).to_be_visible()
        assert_no_horizontal_overflow(jordan_page, "desktop-invite-accept")
        maybe_shot(jordan_page, shot_dir, "desktop-invite-accept.png", full_page=True)

        jordan_page.get_by_role("button", name="Join Group").click()
        expect(jordan_page.locator("#your-balance-heading")).to_contain_text("Household")
        expected_ledger_path = f"/groups/{household_group_id}/ledger"
        assert urllib.parse.urlparse(jordan_page.url).path == expected_ledger_path, (
            f"Expected URL replaced to {expected_ledger_path!r}, got {jordan_page.url!r}"
        )
        assert_no_horizontal_overflow(jordan_page, "desktop-jordan-joined-household")

        # Reopening the same single-use invite link must show "Already used" without Join Group button.
        jordan_page.goto(invite_url, wait_until="networkidle")
        expect(jordan_page.get_by_text("Already used", exact=True)).to_be_visible()
        expect(jordan_page.get_by_role("button", name="Join Group")).to_have_count(0)
        assert_no_horizontal_overflow(jordan_page, "desktop-invite-used")
        jordan_ctx.close()

        # --- 4. Separate context for malformed /invite/bad-token 404 alert (keeps main console_errors clean) ---
        bad_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        bad_page = bad_ctx.new_page()
        bad_page.goto(f"{base_url}/invite/bad-token", wait_until="networkidle")
        bad_page.get_by_role("button", name="Jordan", exact=False).click()
        expect(bad_page.get_by_role("alert")).to_contain_text("Invite link not found")
        bad_ctx.close()

        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing binary {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-push-invites-") as tmp:
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "DATABASE_PATH": str(pathlib.Path(tmp) / "splitledger.db"),
                "ATTACHMENTS_DIR": str(pathlib.Path(tmp) / "attachments"),
                "SESSION_SECRET": "e2e-test-session-secret-32-bytes!",
                "VAPID_PUBLIC_KEY": "",
                "VAPID_PRIVATE_KEY": "",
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
            run_tests(base_url, shot_dir)
            print("OK: Phase 3 PWA service worker, notifications UI, and group invites E2E passed.")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
