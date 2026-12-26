#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Connected AI Apps dialog (MCP URL copy, list, revoke)."""

from __future__ import annotations

import datetime as dt
import hashlib
import os
import pathlib
import socket
import sqlite3
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from nav_helpers import open_app_menu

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
        f"{label}: page horizontal overflow detected: {overflow}"
    )
    dialog_overflow = page.evaluate(
        """() => {
          const d = document.querySelector('dialog[open]');
          if (!d) return null;
          const body = d.querySelector('.modal-body');
          return {
            dialogScroll: d.scrollWidth,
            dialogClient: d.clientWidth,
            bodyScroll: body ? body.scrollWidth : 0,
            bodyClient: body ? body.clientWidth : 0,
          };
        }"""
    )
    if dialog_overflow is not None:
        assert dialog_overflow["dialogScroll"] <= dialog_overflow["dialogClient"] + 1, (
            f"{label}: dialog horizontal overflow detected: {dialog_overflow}"
        )
        assert dialog_overflow["bodyScroll"] <= dialog_overflow["bodyClient"] + 1, (
            f"{label}: dialog body horizontal overflow detected: {dialog_overflow}"
        )


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=False)


def seed_oauth_grants(db_path: pathlib.Path) -> None:
    now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
    fmt = lambda ts: ts.strftime("%Y-%m-%dT%H:%M:%S.000000000Z")
    created_gemini = fmt(now - dt.timedelta(days=12))
    used_gemini = fmt(now - dt.timedelta(days=1))
    expires_gemini = fmt(now + dt.timedelta(days=78))
    created_ro = fmt(now - dt.timedelta(days=5))
    expires_ro = fmt(now + dt.timedelta(days=85))
    access_exp = fmt(now + dt.timedelta(hours=1))

    sha = lambda value: hashlib.sha256(value.encode("utf-8")).hexdigest()

    conn = sqlite3.connect(str(db_path))
    try:
        cur = conn.cursor()
        row = cur.execute(
            "SELECT id FROM users WHERE LOWER(name) LIKE '%alex%' AND is_stub = 0 ORDER BY created_at LIMIT 1"
        ).fetchone()
        assert row is not None, "Seeded Alex user not found in database"
        alex_id = row[0]

        cur.execute(
            """
            INSERT OR REPLACE INTO oauth_clients
              (id, client_name, client_secret_hash, redirect_uris_json, grant_types_json, scope, token_endpoint_auth_method, created_at, last_used_at)
            VALUES (?, ?, NULL, ?, ?, ?, 'none', ?, ?)
            """,
            (
                "client-gemini",
                "Gemini",
                '["https://oauth-redirect.googleusercontent.com/r/splitledger"]',
                '["authorization_code","refresh_token"]',
                "ledger:read ledger:write",
                created_gemini,
                used_gemini,
            ),
        )
        cur.execute(
            """
            INSERT OR REPLACE INTO oauth_tokens
              (id, client_id, user_id, source_code_hash, scope, access_token_hash, refresh_token_hash, access_expires_at, refresh_expires_at, revoked_at, created_at, last_used_at)
            VALUES (?, ?, ?, NULL, ?, ?, ?, ?, ?, NULL, ?, ?)
            """,
            (
                "grant-gemini",
                "client-gemini",
                alex_id,
                "ledger:read ledger:write",
                sha("seed-access-gemini"),
                sha("seed-refresh-gemini"),
                access_exp,
                expires_gemini,
                created_gemini,
                used_gemini,
            ),
        )

        cur.execute(
            """
            INSERT OR REPLACE INTO oauth_clients
              (id, client_name, client_secret_hash, redirect_uris_json, grant_types_json, scope, token_endpoint_auth_method, created_at, last_used_at)
            VALUES (?, ?, NULL, ?, ?, ?, 'none', ?, NULL)
            """,
            (
                "client-readonly",
                "Expense Insights Bot",
                '["https://oauth-redirect.googleusercontent.com/r/insights"]',
                '["authorization_code","refresh_token"]',
                "ledger:read",
                created_ro,
            ),
        )
        cur.execute(
            """
            INSERT OR REPLACE INTO oauth_tokens
              (id, client_id, user_id, source_code_hash, scope, access_token_hash, refresh_token_hash, access_expires_at, refresh_expires_at, revoked_at, created_at, last_used_at)
            VALUES (?, ?, ?, NULL, ?, ?, ?, ?, ?, NULL, ?, NULL)
            """,
            (
                "grant-readonly",
                "client-readonly",
                alex_id,
                "ledger:read",
                sha("seed-access-ro"),
                sha("seed-refresh-ro"),
                access_exp,
                expires_ro,
                created_ro,
            ),
        )
        conn.commit()
    finally:
        conn.close()


def open_connected_apps(page: Page) -> None:
    panel = open_app_menu(page)
    panel.get_by_role("button", name="Connected AI Apps").click()
    expect(panel).to_be_hidden()
    expect(page.locator("dialog[open]").get_by_role("heading", name="Connected AI Apps")).to_be_visible()


def run_tests(base_url: str, db_path: pathlib.Path, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    expected_mcp_url = f"{base_url}/mcp"

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # 1. Desktop light: verify entry, MCP URL, copy button, 3-step instructions, list & revoke.
        desktop_ctx = browser.new_context(
            viewport={"width": 1280, "height": 800},
            color_scheme="light",
            permissions=["clipboard-read", "clipboard-write"],
        )
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)
        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        open_connected_apps(page)
        dialog = page.locator("dialog[open]").first
        expect(dialog.get_by_label("SplitLedger MCP URL")).to_have_value(expected_mcp_url)
        expect(dialog.get_by_text("gemini.google.com")).to_be_visible()
        expect(dialog.get_by_text("Connectors")).to_be_visible()
        expect(dialog.get_by_text("+ Custom")).to_be_visible()
        expect(dialog.get_by_text("Sign in with Google")).to_be_visible()

        # Both seeded grants render with expected scope badges and metadata.
        gemini_card = dialog.locator(".connected-app-card", has_text="Gemini")
        ro_card = dialog.locator(".connected-app-card", has_text="Expense Insights Bot")
        expect(gemini_card).to_be_visible()
        expect(gemini_card.locator(".badge")).to_have_text("Read & Write")
        expect(ro_card).to_be_visible()
        expect(ro_card.locator(".badge")).to_have_text("Read")
        expect(ro_card.get_by_text("Never")).to_be_visible()

        assert_no_horizontal_overflow(page, "desktop-light-connected-apps")
        maybe_shot(page, shot_dir, "desktop-connected-apps-light.png")

        # 1-click Copy confirmation.
        copy_btn = dialog.get_by_role("button", name="Copy")
        copy_btn.click()
        expect(dialog.get_by_role("button", name="Copied!")).to_be_visible()
        copied = page.evaluate("() => navigator.clipboard.readText()")
        assert copied == expected_mcp_url, f"Clipboard = {copied!r}, want {expected_mcp_url!r}"

        # Revoke flow: Cancel leaves grant intact, Confirm removes it persistently.
        gemini_card.get_by_role("button", name="Revoke").click()
        confirm_dialog = page.locator("dialog[open]").nth(1)
        expect(confirm_dialog.get_by_role("heading", name="Revoke connected app?")).to_be_visible()
        confirm_dialog.get_by_role("button", name="Cancel").click()
        expect(confirm_dialog).to_be_hidden()
        expect(gemini_card).to_be_visible()

        gemini_card.get_by_role("button", name="Revoke").click()
        confirm_dialog = page.locator("dialog[open]").nth(1)
        confirm_dialog.get_by_role("button", name="Revoke access").click()
        expect(confirm_dialog).to_be_hidden()
        expect(gemini_card).to_have_count(0)
        expect(ro_card).to_be_visible()

        # Reload verifies revocation persisted on server.
        page.reload(wait_until="networkidle")
        open_connected_apps(page)
        dialog = page.locator("dialog[open]").first
        expect(dialog.locator(".connected-app-card", has_text="Gemini")).to_have_count(0)
        expect(dialog.locator(".connected-app-card", has_text="Expense Insights Bot")).to_be_visible()
        desktop_ctx.close()

        # 2. Desktop dark: screenshot + overflow check, plus clipboard failure fallback check.
        # Re-seed Gemini so dark screenshot showcases both Read & Write and Read badges.
        seed_oauth_grants(db_path)
        dark_ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="dark")
        dark_page = dark_ctx.new_page()
        attach_error_listeners(dark_page, console_errors, page_errors)
        dark_page.goto(base_url, wait_until="networkidle")
        dark_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(dark_page.get_by_role("button", name="Add Expense")).to_be_visible()
        open_connected_apps(dark_page)
        dark_dialog = dark_page.locator("dialog[open]").first
        expect(dark_dialog.locator(".connected-app-card", has_text="Gemini")).to_be_visible()
        expect(dark_dialog.locator(".connected-app-card", has_text="Expense Insights Bot")).to_be_visible()
        assert_no_horizontal_overflow(dark_page, "desktop-dark-connected-apps")
        maybe_shot(dark_page, shot_dir, "desktop-connected-apps-dark.png")

        # Clipboard failure fallback message check.
        dark_page.evaluate(
            """() => {
              Object.defineProperty(navigator, 'clipboard', {
                configurable: true,
                value: { writeText: () => Promise.reject(new Error('denied')) },
              });
              document.execCommand = () => false;
            }"""
        )
        dark_dialog.get_by_role("button", name="Copy").click()
        expect(dark_dialog.get_by_role("button", name="Copy failed")).to_be_visible()
        expect(dark_dialog.get_by_text("Clipboard access was blocked.")).to_be_visible()
        dark_ctx.close()

        # 3. Mobile 390x844: screenshot + zero horizontal overflow + empty state after revoking all.
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
        mobile_page = mobile_ctx.new_page()
        attach_error_listeners(mobile_page, console_errors, page_errors)
        mobile_page.goto(base_url, wait_until="networkidle")
        mobile_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mobile_page.get_by_role("button", name="Add Expense")).to_be_visible()
        open_connected_apps(mobile_page)
        mobile_dialog = mobile_page.locator("dialog[open]").first
        expect(mobile_dialog.locator(".connected-app-card")).to_have_count(2)
        assert_no_horizontal_overflow(mobile_page, "mobile-connected-apps")
        maybe_shot(mobile_page, shot_dir, "mobile-connected-apps.png")

        # Revoke failure shows inline error alert inside ConfirmDialog.
        def fail_revoke(route):
            route.fulfill(status=500, content_type="application/json", body='{"detail":"Simulated revoke failure"}')

        mobile_page.route("**/api/auth/oauth-apps/*", fail_revoke)
        mobile_dialog.locator(".connected-app-card", has_text="Gemini").get_by_role("button", name="Revoke").click()
        fail_confirm = mobile_page.locator("dialog[open]").nth(1)
        fail_confirm.get_by_role("button", name="Revoke access").click()
        expect(fail_confirm.get_by_role("alert")).to_contain_text("Simulated revoke failure")
        fail_confirm.get_by_role("button", name="Cancel").click()
        expect(fail_confirm).to_be_hidden()
        mobile_page.unroute("**/api/auth/oauth-apps/*", fail_revoke)

        # Revoke both grants and verify empty state.
        for name in ("Gemini", "Expense Insights Bot"):
            mobile_dialog.locator(".connected-app-card", has_text=name).get_by_role("button", name="Revoke").click()
            c = mobile_page.locator("dialog[open]").nth(1)
            c.get_by_role("button", name="Revoke access").click()
            expect(c).to_be_hidden()
        expect(mobile_dialog.get_by_text("No AI apps are connected to your account yet.")).to_be_visible()
        assert_no_horizontal_overflow(mobile_page, "mobile-connected-apps-empty")
        mobile_ctx.close()

        # 4. Verify menu entry is hidden when mcp_enabled is false.
        disabled_ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="light")
        disabled_page = disabled_ctx.new_page()
        attach_error_listeners(disabled_page, console_errors, page_errors)

        def override_session_disabled(route):
            resp = route.fetch()
            data = resp.json()
            data["mcp_enabled"] = False
            data.pop("mcp_url", None)
            route.fulfill(response=resp, json=data)

        disabled_page.route("**/api/auth/session", override_session_disabled)
        disabled_page.goto(base_url, wait_until="networkidle")
        disabled_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(disabled_page.get_by_role("button", name="Add Expense")).to_be_visible()
        menu = open_app_menu(disabled_page)
        expect(menu.get_by_role("button", name="Connected AI Apps")).to_have_count(0)
        disabled_ctx.close()

        browser.close()

    # Filter out the intentionally mocked 500 revoke error console line from the negative test.
    unexpected_console = [
        err for err in console_errors if "status of 500" not in err
    ]
    assert not unexpected_console, f"Unexpected console errors: {unexpected_console}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-connected-apps-") as tmp:
        tmp_path = pathlib.Path(tmp)
        db_path = tmp_path / "splitledger.db"
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "MCP_ENABLED": "true",
                "PUBLIC_URL": base_url,
                "SESSION_SECRET": "e2e-connected-apps-secret-key-012345",
                "DATABASE_PATH": str(db_path),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
            }
        )
        log_path = tmp_path / "server.log"
        with log_path.open("w", encoding="utf-8") as log_file:
            proc = subprocess.Popen(
                [str(BINARY)],
                cwd=str(ROOT),
                env=env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            try:
                wait_for_health(base_url)
                seed_oauth_grants(db_path)
                run_tests(base_url, db_path, shot_dir)
                print("PASS: e2e/test_connected_apps_ui.py")
            except Exception:
                log_file.flush()
                tail = log_path.read_text(encoding="utf-8", errors="replace").splitlines()[-40:]
                if tail:
                    print("Server log tail:\n" + "\n".join(tail))
                raise
            finally:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)


if __name__ == "__main__":
    main()
