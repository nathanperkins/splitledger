#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Group Settings, decluttered Balance card, and Invite copy (Issue #19)."""

from __future__ import annotations

import os
import pathlib
import re
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, Response, expect, sync_playwright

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


def attach_listeners(
    page: Page,
    console_errors: list[str],
    page_errors: list[str],
    bad_responses: list[str],
) -> None:
    page.on(
        "console",
        lambda msg: console_errors.append(msg.text) if msg.type == "error" else None,
    )
    page.on("pageerror", lambda err: page_errors.append(str(err)))

    def on_response(resp: Response) -> None:
        if resp.status in (403, 404):
            bad_responses.append(f"{resp.status} {resp.url}")

    page.on("response", on_response)


def assert_no_horizontal_overflow(page: Page, label: str) -> None:
    overflow = page.evaluate(
        "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
    )
    assert overflow["scrollWidth"] <= overflow["innerWidth"], (
        f"{label}: horizontal overflow detected: {overflow}"
    )


def assert_single_row_tab_bar(page: Page, label: str) -> None:
    info = page.evaluate(
        """() => {
            const bar = document.querySelector('.tab-bar');
            const tabs = Array.from(document.querySelectorAll('.tab-bar [role="tab"]'));
            if (!bar || tabs.length === 0) return null;
            const rects = tabs.map((t) => ({
                text: t.textContent?.trim(),
                top: Math.round(t.getBoundingClientRect().top),
                height: Math.round(t.getBoundingClientRect().height),
            }));
            const barStyle = getComputedStyle(bar);
            return {
                count: tabs.length,
                rects,
                flexWrap: barStyle.flexWrap,
                overflowX: barStyle.overflowX,
            };
        }"""
    )
    assert info is not None and info["count"] == 6, f"{label}: expected 6 tabs, got {info}"
    assert info["flexWrap"] == "nowrap", f"{label}: expected nowrap tab bar, got {info}"
    assert info["overflowX"] == "auto", f"{label}: expected overflow-x: auto tab bar, got {info}"
    expected_labels = ["Ledger", "Spending", "Activity", "Import", "Recurring", "Settings"]
    actual_labels = [
        re.sub(r"\d+.*$", "", r["text"] or "").strip() if (r["text"] or "").startswith("Import") else r["text"]
        for r in info["rects"]
    ]
    assert actual_labels == expected_labels, f"{label}: expected tab order {expected_labels}, got {actual_labels}"
    tops = {r["top"] for r in info["rects"]}
    assert len(tops) == 1, f"{label}: tabs wrapped onto multiple rows: {info['rects']}"


def maybe_shot(
    page: Page,
    shot_dir: pathlib.Path | None,
    filename: str,
    *,
    full_page: bool = False,
) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    bad_responses: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Desktop light & dark: Balance card declutter, Settings CRUD, Activity diff, Invite, Recurring ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_listeners(page, console_errors, page_errors, bad_responses)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex", exact=False).first.click()

            balance_card = page.locator(".balance-card")
            expect(balance_card).to_be_visible()
            quick_btns = balance_card.locator(".quick-actions button")
            expect(quick_btns).to_have_count(2)
            expect(balance_card.get_by_role("button", name="+ Add Expense")).to_be_visible()
            expect(balance_card.get_by_role("button", name="Scan Receipt")).to_be_visible()
            expect(balance_card.get_by_role("button", name="Default Split")).to_have_count(0)
            expect(balance_card.get_by_role("button", name="Invite Partner")).to_have_count(0)
            expect(balance_card.get_by_role("button", name="Activity Log")).to_have_count(0)

            assert_single_row_tab_bar(page, "desktop-light-ledger")
            assert_no_horizontal_overflow(page, "desktop-light-ledger")
            page.mouse.move(0, 0)
            maybe_shot(page, shot_dir, "desktop-balance-after-light.png", full_page=False)

            page.emulate_media(color_scheme="dark")
            page.wait_for_function("() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'")
            maybe_shot(page, shot_dir, "desktop-balance-after-dark.png", full_page=False)
            page.emulate_media(color_scheme="light")

            groups = page.evaluate(
                """async () => {
                    const res = await fetch('/api/groups');
                    const data = await res.json();
                    return data.groups;
                }"""
            )
            household_id = next(g["id"] for g in groups if g["name"] == "Household")

            # Verify Home/End keyboard navigation across the 6-tab bar.
            ledger_tab = page.get_by_role("tab", name="Ledger")
            ledger_tab.focus()
            page.keyboard.press("End")
            expect(page.get_by_role("tab", name="Settings")).to_have_attribute("aria-selected", "true")
            page.keyboard.press("Home")
            expect(ledger_tab).to_have_attribute("aria-selected", "true")

            # Verify Recurring tab canonical URL and title before renaming Household.
            page.get_by_role("tab", name="Recurring").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/recurring")
            expect(page).to_have_title("Recurring · Household · SplitLedger")
            expect(page.locator("#panel-recurring")).to_be_visible()
            expect(page.locator("#recurring-bills-section")).to_be_visible()
            assert_single_row_tab_bar(page, "desktop-light-recurring")
            assert_no_horizontal_overflow(page, "desktop-light-recurring")

            # Open Settings tab and verify URL, title, and all 3 settings sections (Recurring Bills moved to its own tab).
            page.get_by_role("tab", name="Settings").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/settings")
            expect(page).to_have_title("Settings · Household · SplitLedger")
            settings_panel = page.locator("#panel-settings")
            expect(settings_panel.get_by_role("heading", name="General")).to_be_visible()
            expect(settings_panel.get_by_role("heading", name="Default Split")).to_be_visible()
            expect(settings_panel.get_by_role("heading", name="Members & Invite")).to_be_visible()
            expect(settings_panel.get_by_role("heading", name="Data & Backups")).to_be_visible()
            expect(settings_panel.get_by_role("button", name="Full Export CSV")).to_be_visible()
            expect(settings_panel.get_by_role("button", name="Full Backup JSON")).to_be_visible()
            expect(settings_panel.locator("#recurring-bills-section")).to_have_count(0)

            assert_single_row_tab_bar(page, "desktop-light-settings")
            assert_no_horizontal_overflow(page, "desktop-light-settings")
            maybe_shot(page, shot_dir, "desktop-group-settings-light.png", full_page=True)

            # Dark mode screenshot & contrast check on Group Settings.
            page.emulate_media(color_scheme="dark")
            page.wait_for_function("() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'")
            maybe_shot(page, shot_dir, "desktop-group-settings-dark.png", full_page=True)
            page.emulate_media(color_scheme="light")

            # Blank group name fails client-side validation with alert and focuses name input.
            name_input = settings_panel.get_by_label("Group name")
            name_input.fill("   ")
            settings_panel.get_by_role("button", name="Save Changes").click()
            expect(settings_panel.get_by_role("alert")).to_contain_text("Group name is required.")
            expect(name_input).to_have_attribute("aria-invalid", "true")
            expect(name_input).to_be_focused()

            # Edit group name, icon (via emoji picker), and Simplify Debts -> updates pill & persists across reload.
            name_input.fill("Home Sweet Home")
            settings_panel.get_by_role("button", name=re.compile(r"^Choose emoji")).click()
            emoji_picker = page.get_by_role("dialog", name="Choose icon emoji")
            expect(emoji_picker).to_be_visible()
            emoji_picker.get_by_role("group", name="Common expense icon presets").locator("button", has_text="✈️").click()
            expect(emoji_picker).to_be_hidden()
            simplify_cb = settings_panel.get_by_label("Simplify Debts")
            expect(simplify_cb).to_be_checked()
            simplify_cb.uncheck()
            settings_panel.get_by_role("button", name="Save Changes").click()
            expect(settings_panel.get_by_role("status").filter(has_text="Changes saved.")).to_be_visible()
            expect(page.locator("#your-balance-heading")).to_contain_text("Home Sweet Home")
            menu_panel = open_app_menu(page)
            expect(menu_panel.get_by_role("group", name="Groups").get_by_role("button", name="✈️ Home Sweet Home")).to_be_visible()
            close_app_menu(page)

            page.reload(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/settings")
            expect(settings_panel.get_by_label("Group name")).to_have_value("Home Sweet Home")
            expect(settings_panel.get_by_label("Icon (emoji)")).to_have_value("✈️")
            expect(settings_panel.get_by_label("Simplify Debts")).not_to_be_checked()

            # Update Default Split inline -> persists across reload.
            settings_panel.get_by_role("button", name="Percent (%)").click()
            percent_inputs = settings_panel.locator('input[type="number"], input[inputmode="decimal"]')
            percent_inputs.first.fill("60")
            settings_panel.get_by_role("button", name="Save Default").click()
            expect(settings_panel.get_by_role("status").filter(has_text="Default split saved.")).to_be_visible()
            expect(page.locator("#your-balance-heading")).to_contain_text("60/40%")

            page.reload(wait_until="networkidle")
            expect(page.locator("#your-balance-heading")).to_contain_text("60/40%")

            # Open "Invite" modal from Members & Invite section -> heading is "Invite" with single-use link.
            settings_panel.get_by_role("button", name="Invite", exact=True).click()
            invite_dialog = page.locator("dialog[open]")
            expect(invite_dialog).to_be_visible()
            expect(invite_dialog.get_by_role("heading", name="Invite", exact=True)).to_be_visible()
            page.wait_for_function(
                """() => {
                    const el = document.querySelector('dialog[open] input[readonly]');
                    return Boolean(el && el.value.includes('/invite/'));
                }""",
                timeout=10_000,
            )
            invite_dialog.get_by_role("button", name="Done").click()
            expect(invite_dialog).to_have_count(0)

            # Verify group_updated and default_split_updated diffs in Activity Log.
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            grp_row = page.locator(".activity-row").filter(
                has_text="updated group settings (name, icon, simplify debts)"
            )
            expect(grp_row).to_be_visible()
            grp_row.get_by_role("button", name=re.compile(r"^View details for ")).click()
            grp_panel = grp_row.locator(".activity-detail-panel")
            expect(grp_panel).to_contain_text("Group Settings Change")
            expect(grp_panel).to_contain_text("Household")
            expect(grp_panel).to_contain_text("Home Sweet Home")
            expect(grp_panel).to_contain_text("Icon")
            expect(grp_panel).to_contain_text("🏡")
            expect(grp_panel).to_contain_text("✈️")
            expect(grp_panel).to_contain_text("Simplify Debts")
            expect(grp_panel).to_contain_text("On")
            expect(grp_panel).to_contain_text("Off")

            expect(page.locator(".activity-row").filter(has_text="changed default split")).to_be_visible()

            # Verify Spending tab does not contain recurring bills section.
            page.get_by_role("tab", name="Spending").click()
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            expect(page.locator("#recurring-bills-section")).to_have_count(0)

            ctx.close()

            # --- 2. Mobile (390x844): single-row tab bar, decluttered BalanceCard, full Settings layout ---
            mob_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mob_page = mob_ctx.new_page()
            attach_listeners(mob_page, console_errors, page_errors, bad_responses)

            mob_page.goto(base_url, wait_until="networkidle")
            mob_page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(mob_page.locator(".balance-card .quick-actions button")).to_have_count(2)
            assert_single_row_tab_bar(mob_page, "mobile-ledger")
            assert_no_horizontal_overflow(mob_page, "mobile-ledger")
            maybe_shot(mob_page, shot_dir, "mobile-balance-after.png", full_page=False)

            mob_page.get_by_role("tab", name="Settings").click()
            expect(mob_page.locator("#panel-settings")).to_be_visible()
            expect(mob_page.locator("#recurring-bills-section")).to_have_count(0)
            assert_single_row_tab_bar(mob_page, "mobile-settings")
            assert_no_horizontal_overflow(mob_page, "mobile-settings")
            maybe_shot(mob_page, shot_dir, "mobile-group-settings.png", full_page=True)

            mob_page.get_by_role("tab", name="Recurring").click()
            expect(mob_page.locator("#panel-recurring")).to_be_visible()
            expect(mob_page).to_have_url(f"{base_url}/groups/{household_id}/recurring")
            expect(mob_page).to_have_title("Recurring · Home Sweet Home · SplitLedger")
            expect(mob_page.locator("#recurring-bills-section")).to_be_visible()
            assert_single_row_tab_bar(mob_page, "mobile-recurring")
            assert_no_horizontal_overflow(mob_page, "mobile-recurring")
            mob_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"
    assert not bad_responses, f"Unexpected 403/404 responses: {bad_responses}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing binary {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-settings-") as tmp:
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
            print("OK: Group Settings, decluttered BalanceCard & Invite E2E passed.")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
