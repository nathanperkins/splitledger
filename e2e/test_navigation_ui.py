#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for client-side URL navigation & History API (Issue #20)."""

from __future__ import annotations

import os
import pathlib
import re
import socket
import subprocess
import tempfile
import time
import urllib.parse
import urllib.request

from playwright.sync_api import Page, Response, expect, sync_playwright

from nav_helpers import close_app_menu, open_app_menu, open_profile, select_group, switch_demo_user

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


def url_path_and_query(url: str) -> tuple[str, str]:
    parsed = urllib.parse.urlparse(url)
    return parsed.path, parsed.query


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
            # --- 1. Desktop light: tab URLs, titles, Spending replaceState, group switch, expense Back/Forward, reload ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_listeners(page, console_errors, page_errors, bad_responses)

            page.goto(base_url, wait_until="networkidle")
            assert page.title() == "SplitLedger", f"Unexpected signed-out title: {page.title()!r}"

            page.get_by_role("button", name="Sam").click()
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")

            groups = page.evaluate(
                """async () => {
                    const res = await fetch('/api/groups');
                    const data = await res.json();
                    return data.groups;
                }"""
            )
            household_id = next(g["id"] for g in groups if g["name"] == "Household")
            tahoe_id = next(g["id"] for g in groups if g["name"] == "Tahoe Trip")

            # Root redirects via replaceState to /groups/<household_id>/ledger.
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            expect(page).to_have_title("Ledger · Household · SplitLedger")
            assert_no_horizontal_overflow(page, "desktop-nav-ledger")

            # Tab switching updates URL and document.title.
            page.get_by_role("tab", name="Spending").click()
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending")
            expect(page).to_have_title("Spending · Household · SplitLedger")

            # Step Spending months via Previous month -> uses replaceState with ?month=YYYY-MM.
            initial_month = page.locator(".month-picker-label .mono").inner_text().strip()
            page.get_by_role("button", name="Previous month").click()
            expect(page.locator(".month-picker-label .mono")).not_to_have_text(initial_month)
            prev_month = page.locator(".month-picker-label .mono").inner_text().strip()
            assert re.fullmatch(r"\d{4}-(0[1-9]|1[0-2])", prev_month), prev_month
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending?month={prev_month}")

            page.get_by_role("button", name="Previous month").click()
            expect(page.locator(".month-picker-label .mono")).not_to_have_text(prev_month)
            prev2_month = page.locator(".month-picker-label .mono").inner_text().strip()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending?month={prev2_month}")
            maybe_shot(page, shot_dir, "desktop-nav-spending-light.png", full_page=False)

            # Hard reload preserves Spending tab and ?month=YYYY-MM with zero 404s.
            page.reload(wait_until="networkidle")
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            expect(page.locator(".month-picker-label .mono")).to_have_text(prev2_month)
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending?month={prev2_month}")

            # Single Back leaves Spending straight back to Ledger (not stepping months!).
            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            expect(page.get_by_role("tab", name="Ledger")).to_have_attribute("aria-selected", "true")

            # Popping back/forward across /spending (no ?month=) vs /spending?month=<prev_month>.
            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending?month={prev2_month}")
            expect(page.locator(".month-picker-label .mono")).to_have_text(prev2_month)
            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Navigate to Spending (explicit prev_month via stepping), then Ledger, then back to prev_month via Back.
            page.get_by_role("tab", name="Spending").click()
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            page.get_by_role("button", name="Next month").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending?month={prev_month}")
            expect(page.locator(".month-picker-label .mono")).to_have_text(prev_month)

            # Open transient Add Expense dialog, then Back (popstate) must close dialog cleanly.
            page.get_by_role("button", name="+ Add Expense").click()
            expect(page.locator("dialog[open]")).to_be_visible()
            page.go_back(wait_until="networkidle")
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Forward returns to Spending at prev_month.
            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending?month={prev_month}")
            expect(page.locator(".month-picker-label .mono")).to_have_text(prev_month)

            # Activity and Import tabs update URL and title; reload preserves Activity and Import.
            page.get_by_role("tab", name="Activity").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/activity")
            expect(page).to_have_title("Activity · Household · SplitLedger")
            page.reload(wait_until="networkidle")
            expect(page.get_by_role("tab", name="Activity")).to_have_attribute("aria-selected", "true")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/activity")

            # Opening an expense from Activity shows "← Back to Activity" and clicking it returns to Activity.
            view_exp_btn = page.locator(".activity-row").get_by_role(
                "button", name=re.compile(r"^View Expense for ")
            ).first
            expect(view_exp_btn).to_be_visible()
            view_exp_btn.click()
            expect(page.get_by_role("button", name="← Back to Activity")).to_be_visible()
            expect(page.get_by_role("heading", level=2)).to_be_visible()
            page.get_by_role("button", name="← Back to Activity").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/activity")
            expect(page.get_by_role("tab", name="Activity")).to_have_attribute("aria-selected", "true")

            page.get_by_role("tab", name=re.compile(r"^Import")).click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/import")
            expect(page).to_have_title("Import · Household · SplitLedger")
            page.reload(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/import")
            expect(page.get_by_role("tab", name=re.compile(r"^Import"))).to_have_attribute("aria-selected", "true")

            page.get_by_role("tab", name="Ledger").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Back returns straight into /import.
            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/import")
            expect(page.get_by_role("tab", name=re.compile(r"^Import"))).to_have_attribute("aria-selected", "true")

            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Verify single-row top header & AppMenu keyboard/outside-click behavior.
            expect(page.locator("nav.switcher-bar")).to_have_count(0)
            menu_trigger = page.get_by_role("button", name="Open menu")
            expect(menu_trigger).to_have_attribute("aria-expanded", "false")
            menu_panel = open_app_menu(page)
            expect(menu_trigger).to_have_attribute("aria-expanded", "true")
            expect(
                menu_panel.get_by_role("group", name="Groups").get_by_role("button", name="Household")
            ).to_have_attribute("aria-current", "true")
            page.keyboard.press("Escape")
            expect(menu_panel).to_be_hidden()
            expect(menu_trigger).to_be_focused()
            open_app_menu(page)
            page.locator("#your-balance-heading").click()
            expect(menu_panel).to_be_hidden()

            # Switch group Household -> Tahoe Trip -> Activity -> Back to Household -> open expense detail.
            select_group(page, "Tahoe Trip")
            expect(page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/ledger")
            expect(page).to_have_title("Ledger · Tahoe Trip · SplitLedger")

            page.get_by_role("tab", name="Activity").click()
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/activity")

            # Navigate back to Household to open an open expense (Sam is settled up in Tahoe Trip).
            select_group(page, "Household")
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            first_expense = page.evaluate(
                """async (gid) => {
                    const res = await fetch(`/api/groups/${gid}/ledger`);
                    const data = await res.json();
                    const exp = data.open_expenses[0];
                    return { id: exp.id, description: exp.description };
                }""",
                household_id,
            )
            first_expense_id = first_expense["id"]

            # Open expense detail via Ledger item card (.card-click avoids recurring Confirm button).
            page.locator(".ledger-card button.card-click").filter(
                has_text=first_expense["description"]
            ).first.click()
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            expense_path, _ = url_path_and_query(page.url)
            assert expense_path == f"/groups/{household_id}/expenses/{first_expense_id}", (
                f"Expected expense detail URL, got {page.url!r}"
            )
            expect(page).to_have_title("Expense · Household · SplitLedger")

            # Clicking in-app Back button after opening from Ledger returns to Household Ledger.
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            expect(page.get_by_role("tab", name="Ledger")).to_have_attribute("aria-selected", "true")

            # Forward back to expense, reload preserves Item Detail view with zero asset/API 404s.
            page.go_forward(wait_until="networkidle")
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            page.reload(wait_until="networkidle")
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            assert url_path_and_query(page.url)[0] == expense_path

            # Browser Back & Forward across expense -> household ledger -> tahoe activity -> tahoe ledger -> household ledger.
            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            expect(page.get_by_role("tab", name="Ledger")).to_have_attribute("aria-selected", "true")

            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/activity")
            expect(page.get_by_role("tab", name="Activity")).to_have_attribute("aria-selected", "true")

            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/ledger")
            expect(page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")

            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")

            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/ledger")
            expect(page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")

            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/activity")

            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            page.go_forward(wait_until="networkidle")
            assert url_path_and_query(page.url)[0] == expense_path
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()

            # Legacy deep links: /?group=<id>&expense=<eid> and /?group=<id> upgrade via replaceState.
            page.goto(
                f"{base_url}/?group={household_id}&expense={first_expense_id}",
                wait_until="networkidle",
            )
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/expenses/{first_expense_id}")

            page.goto(f"{base_url}/?group={tahoe_id}", wait_until="networkidle")
            expect(page.locator("#your-balance-heading")).to_contain_text("Tahoe Trip")
            expect(page).to_have_url(f"{base_url}/groups/{tahoe_id}/ledger")

            # Route normalizations: group root, trailing slash, malformed %ZZ, settings/settlement fallback, invalid ?month=.
            page.goto(f"{base_url}/groups/{household_id}", wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            page.goto(f"{base_url}/groups/{household_id}/ledger/", wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Invalid UTF-8 byte sequence (%FF) is valid HTTP hex so Go serves 200 index.html, while JS decodeURIComponent throws URIError and router falls back safely.
            page.goto(f"{base_url}/groups/%FF/ledger", wait_until="networkidle")
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Raw non-hex %ZZ (which net/http rejects as 400 on HTTP) is also safely handled in popstate.
            page.evaluate(
                "() => { window.history.pushState({}, '', '/groups/%ZZ/ledger'); window.dispatchEvent(new PopStateEvent('popstate')); }"
            )
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            page.goto(f"{base_url}/groups/{household_id}/settings", wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/settings")
            expect(page.get_by_role("tab", name="Settings")).to_have_attribute("aria-selected", "true")
            expect(page).to_have_title("Settings · Household · SplitLedger")
            page.get_by_role("tab", name="Ledger").click()
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            page.go_back(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/settings")
            expect(page.get_by_role("tab", name="Settings")).to_have_attribute("aria-selected", "true")
            page.reload(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/settings")
            expect(page.get_by_role("tab", name="Settings")).to_have_attribute("aria-selected", "true")
            page.go_forward(wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            page.goto(f"{base_url}/groups/{household_id}", wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            page.goto(f"{base_url}/groups/{household_id}/spending?month=2026-13", wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/spending")

            # Unauthorized / unknown group URL falls back cleanly with zero 403/404 API calls.
            page.goto(f"{base_url}/groups/does-not-exist/ledger", wait_until="networkidle")
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Switch to Alex and create a private group Sam does not belong to, then test cross-user devSwitch fallback.
            switch_demo_user(page, "Alex")
            menu_panel = open_app_menu(page)
            expect(menu_panel.get_by_role("button", name="Alex (@alex-demo)")).to_be_visible()
            close_app_menu(page)
            alex_only_id = page.evaluate(
                """async () => {
                    const res = await fetch('/api/groups', {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify({
                            name: 'Alex Solo',
                            default_split_mode: 'equal',
                            simplify_debts: true,
                            member_ids: [],
                        }),
                    });
                    const data = await res.json();
                    return data.id;
                }"""
            )
            page.goto(f"{base_url}/groups/{alex_only_id}/ledger", wait_until="networkidle")
            expect(page.locator("#your-balance-heading")).to_contain_text("Alex Solo")
            expect(page).to_have_url(f"{base_url}/groups/{alex_only_id}/ledger")

            # Logout directly from AppMenu clears URL to '/' so no private IDs stay in the address bar.
            menu_panel = open_app_menu(page)
            menu_panel.get_by_role("button", name="Sign Out").click()
            expect(page.get_by_text("Local Dev Sign-In")).to_be_visible()
            expect(page).to_have_url(f"{base_url}/")

            # Cross-user unauthorized group URL via handleDevSwitch redirects cleanly with zero 403/404 responses.
            page.goto(f"{base_url}/groups/{alex_only_id}/ledger", wait_until="networkidle")
            page.get_by_role("button", name="Sam").click()
            expect(page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(page).to_have_url(f"{base_url}/groups/{household_id}/ledger")

            # Sign out via Profile dialog and verify open-redirect payload in splitledger.pending_route is ignored and cleared.
            open_profile(page, "Sam (@sam-demo)")
            page.locator("dialog[open]").get_by_role("button", name="Sign Out").click()
            expect(page.get_by_text("Local Dev Sign-In")).to_be_visible()
            page.evaluate(
                "() => window.sessionStorage.setItem('splitledger.pending_route', '//evil.com/phish')"
            )
            page.goto(base_url, wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}/")
            assert (
                page.evaluate("() => window.sessionStorage.getItem('splitledger.pending_route')")
                is None
            ), "Expected unsafe pending_route to be cleared"

            # Signed-out splitledger.pending_route restores target route on return to '/' and clears storage.
            pending_target = f"/groups/{tahoe_id}/spending?month={prev2_month}"
            page.evaluate(
                "(target) => window.sessionStorage.setItem('splitledger.pending_route', target)",
                pending_target,
            )
            page.goto(base_url, wait_until="networkidle")
            expect(page).to_have_url(f"{base_url}{pending_target}")
            assert (
                page.evaluate("() => window.sessionStorage.getItem('splitledger.pending_route')")
                is None
            ), "Expected splitledger.pending_route to be cleared after restoration"
            page.get_by_role("button", name="Sam").click()
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            expect(page.locator(".month-picker-label .mono")).to_have_text(prev2_month)
            expect(page).to_have_url(f"{base_url}{pending_target}")
            ctx.close()

            # --- 2. Direct deep link in a fresh tab (depth=0) + dark mode screenshot + in-app Back ---
            dark_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="dark")
            dark_page = dark_ctx.new_page()
            attach_listeners(dark_page, console_errors, page_errors, bad_responses)

            dark_page.goto(
                f"{base_url}/groups/{household_id}/expenses/{first_expense_id}",
                wait_until="networkidle",
            )
            # Local Dev Sign-In keeps current URL and lands directly on the requested expense.
            dark_page.get_by_role("button", name="Sam").click()
            expect(dark_page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            expect(dark_page.get_by_role("heading", level=2)).to_be_visible()
            expect(dark_page).to_have_url(
                f"{base_url}/groups/{household_id}/expenses/{first_expense_id}"
            )
            expect(dark_page).to_have_title("Expense · Household · SplitLedger")
            maybe_shot(dark_page, shot_dir, "desktop-nav-expense-detail-dark.png", full_page=False)

            # Clicking in-app Back from direct deep link goes to /groups/<id>/ledger (does not exit app).
            dark_page.get_by_role("button", name="← Back to Ledger").click()
            expect(dark_page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(dark_page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            dark_ctx.close()

            # --- 3. Mobile viewport (390x844): navigation and zero horizontal overflow ---
            mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mobile_page = mobile_ctx.new_page()
            attach_listeners(mobile_page, console_errors, page_errors, bad_responses)

            mobile_page.goto(base_url, wait_until="networkidle")
            mobile_page.get_by_role("button", name="Sam").click()
            expect(mobile_page.locator("#your-balance-heading")).to_contain_text("Household")
            expect(mobile_page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            assert_no_horizontal_overflow(mobile_page, "mobile-nav-ledger")
            maybe_shot(mobile_page, shot_dir, "mobile-nav-ledger.png", full_page=False)

            mobile_page.get_by_role("tab", name="Spending").click()
            expect(mobile_page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            expect(mobile_page).to_have_url(f"{base_url}/groups/{household_id}/spending")
            assert_no_horizontal_overflow(mobile_page, "mobile-nav-spending")

            mobile_page.go_back(wait_until="networkidle")
            expect(mobile_page).to_have_url(f"{base_url}/groups/{household_id}/ledger")
            assert_no_horizontal_overflow(mobile_page, "mobile-nav-ledger-back")
            mobile_ctx.close()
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

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-nav-") as tmp:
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
            print("OK: Client-side URL navigation & History API E2E passed.")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
