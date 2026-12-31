#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for update pills copy, false-positive guard, and SW update lifecycle."""

from __future__ import annotations

import http.client
import http.server
import pathlib
import threading
import urllib.parse
from contextlib import contextmanager

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)
from nav_helpers import select_group


@contextmanager
def _sw_proxy(target_base_url: str, state: dict[str, object]):
    """Lightweight reverse proxy so Chromium SW reg.update() hits real HTTP responses."""
    parsed = urllib.parse.urlparse(target_base_url)
    upstream_host = parsed.hostname or "127.0.0.1"
    upstream_port = parsed.port or 80

    class Handler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args) -> None:  # noqa: A002
            return

        def _forward(self) -> None:
            content_len = int(self.headers.get("Content-Length", "0") or "0")
            req_body = self.rfile.read(content_len) if content_len > 0 else None
            path_only = urllib.parse.urlsplit(self.path).path
            fake_script = state.get("fake_next_script")
            is_navigate = (self.headers.get("Sec-Fetch-Mode") or "").lower() == "navigate"

            # Return a synthetic newer entry script only for non-navigate build checks.
            if self.command == "GET" and path_only == "/" and fake_script and not is_navigate:
                data = (
                    "<!doctype html><html><head>"
                    f'<script type="module" crossorigin src="{fake_script}"></script>'
                    "</head><body><div id=\"root\"></div></body></html>"
                ).encode("utf-8")
                self.send_response(200, "OK")
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Cache-Control", "no-store")
                self.send_header("Content-Length", str(len(data)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(data)
                return

            # Preserve the incoming Host header so CSRF origin checks match the proxy origin.
            fwd_headers = {
                k: v
                for k, v in self.headers.items()
                if k.lower() not in ("connection", "accept-encoding")
            }
            fwd_headers["Connection"] = "close"

            conn = http.client.HTTPConnection(upstream_host, upstream_port, timeout=30)
            try:
                conn.request(self.command, self.path, body=req_body, headers=fwd_headers)
                resp = conn.getresponse()

                if self.command == "GET" and path_only == "/sw.js":
                    raw = resp.read().decode("utf-8")
                    tag = str(state.get("sw_tag") or "")
                    if tag:
                        raw = f"{raw}\n// {tag}\n"
                    data = raw.encode("utf-8")
                    self.send_response(resp.status, resp.reason)
                    self.send_header("Content-Type", "application/javascript; charset=utf-8")
                    self.send_header("Cache-Control", "no-cache")
                    self.send_header("Content-Length", str(len(data)))
                    self.send_header("Connection", "close")
                    self.end_headers()
                    self.wfile.write(data)
                    return

                content_type = (resp.getheader("Content-Type") or "").lower()
                is_sse = "text/event-stream" in content_type
                upstream_len = resp.getheader("Content-Length")
                self.send_response(resp.status, resp.reason)
                for k, v in resp.getheaders():
                    kl = k.lower()
                    if kl in ("transfer-encoding", "connection", "content-length"):
                        continue
                    self.send_header(k, v)
                self.send_header("Connection", "close")
                if self.command == "HEAD":
                    if upstream_len is not None:
                        self.send_header("Content-Length", upstream_len)
                    self.end_headers()
                    return
                if not is_sse:
                    data = resp.read()
                    if resp.status not in (204, 304):
                        self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    if data:
                        self.wfile.write(data)
                    return

                self.end_headers()
                self.wfile.flush()
                while True:
                    chunk = resp.read1(4096)
                    if not chunk:
                        break
                    self.wfile.write(chunk)
                    self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, OSError):
                pass
            finally:
                conn.close()

        do_GET = _forward
        do_HEAD = _forward
        do_POST = _forward
        do_PUT = _forward
        do_PATCH = _forward
        do_DELETE = _forward

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{port}"
    finally:
        server.shutdown()
        server.server_close()


def _create_expense(page: Page, payee: str, amount: str) -> None:
    page.get_by_role("button", name="+ Add Expense").click()
    dialog = page.locator("dialog[open]")
    expect(dialog).to_be_visible()
    dialog.locator("#add-exp-payee").fill(payee)
    dialog.locator("#add-exp-amount").fill(amount)
    dialog.get_by_role("button", name="Add Expense").click()
    expect(page.locator("dialog[open]")).to_have_count(0)


def _flush_frames(page: Page) -> None:
    page.evaluate(
        """() => new Promise((resolve) => {
            requestAnimationFrame(() => requestAnimationFrame(resolve));
        })"""
    )


def _assert_pills_do_not_overlap(app_pill, live_pill) -> None:
    app_box = app_pill.bounding_box()
    live_box = live_pill.bounding_box()
    assert app_box is not None and live_box is not None, "Expected bounding boxes for both pills"
    assert app_box["y"] + app_box["height"] <= live_box["y"] + 2, (
        f"Expected app update pill above live refresh pill without overlap, "
        f"got app={app_box!r}, live={live_box!r}"
    )


def _wait_for_sw_controller(page: Page) -> None:
    page.wait_for_function(
        "() => Boolean(navigator.serviceWorker && navigator.serviceWorker.controller)",
        timeout=10_000,
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    proxy_state: dict[str, object] = {"sw_tag": "", "fake_next_script": None}

    with _sw_proxy(base_url, proxy_state) as proxy_url, sync_playwright() as p:
        browser = p.chromium.launch()

        # --- Partner context (Sam) for triggering genuine SSE updates ---
        sam_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        sam_page = sam_ctx.new_page()
        attach_error_listeners(sam_page, console_errors, page_errors)
        sam_page.goto(proxy_url, wait_until="networkidle")
        sam_page.get_by_role("button", name="Sam", exact=False).first.click()
        expect(sam_page.get_by_role("button", name="+ Add Expense")).to_be_visible()
        select_group(sam_page, "Household")
        expect(sam_page.locator("#your-balance-heading")).to_contain_text("Household")

        # --- 1. Alex desktop context: focus guard, real SSE pill, app update pill, reload, silent activate ---
        alex_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        alex_page = alex_ctx.new_page()
        attach_error_listeners(alex_page, console_errors, page_errors)
        alex_page.goto(proxy_url, wait_until="networkidle")
        _wait_for_sw_controller(alex_page)
        alex_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(alex_page.get_by_role("button", name="+ Add Expense")).to_be_visible()
        select_group(alex_page, "Household")
        expect(alex_page.locator("#your-balance-heading")).to_contain_text("Household")

        # 1a. Refocusing while a dialog is open must NOT raise a false-positive pill.
        alex_page.get_by_role("button", name="+ Add Expense").click()
        dialog = alex_page.locator("dialog[open]")
        expect(dialog).to_be_visible()
        alex_page.evaluate(
            """() => {
                window.dispatchEvent(new Event('blur'));
                window.dispatchEvent(new Event('focus'));
                document.dispatchEvent(new Event('visibilitychange'));
            }"""
        )
        _flush_frames(alex_page)
        expect(alex_page.locator(".live-refresh-pill")).to_have_count(0)

        # 1b. Real partner mutation DOES raise "Ledger updated" inside the open dialog.
        _create_expense(sam_page, "Live Pill Bakery", "14.25")
        live_pill = dialog.locator(".live-refresh-pill:not(.app-update-pill)")
        expect(live_pill).to_be_visible(timeout=10_000)
        expect(live_pill).to_contain_text("Ledger updated")
        expect(live_pill.get_by_role("button", name="Refresh")).to_be_visible()
        expect(live_pill.get_by_role("button", name="Dismiss ledger update notice")).to_be_visible()
        assert_no_horizontal_overflow(alex_page, "desktop-ledger-updated-pill")
        maybe_shot(alex_page, shot_dir, "after-ledger-updated-pill.png", full_page=False)

        # 1c. Trigger a newer build + waiting SW -> distinct "App update available" / "Reload" pill stacked above.
        proxy_state["fake_next_script"] = "/assets/index-nextbuild999.js"
        proxy_state["sw_tag"] = "sw-v2"
        alex_page.evaluate(
            """async () => {
                const reg = await navigator.serviceWorker.getRegistration('/');
                if (reg) await reg.update();
            }"""
        )
        app_pill = dialog.locator(".app-update-pill")
        expect(app_pill).to_be_visible(timeout=10_000)
        expect(app_pill).to_contain_text("App update available")
        expect(app_pill.get_by_role("button", name="Reload")).to_be_visible()
        expect(app_pill.get_by_role("button", name="Dismiss app update notice")).to_be_visible()

        colors = alex_page.evaluate(
            """() => {
                const app = document.querySelector('.app-update-pill');
                const live = document.querySelector('.live-refresh-pill:not(.app-update-pill)');
                const appDot = app?.querySelector('.live-refresh-pill-dot');
                const liveDot = live?.querySelector('.live-refresh-pill-dot');
                return {
                    appBorder: app ? getComputedStyle(app).borderColor : '',
                    liveBorder: live ? getComputedStyle(live).borderColor : '',
                    appDot: appDot ? getComputedStyle(appDot).backgroundColor : '',
                    liveDot: liveDot ? getComputedStyle(liveDot).backgroundColor : '',
                };
            }"""
        )
        assert colors["appBorder"] != colors["liveBorder"], f"Pill borders match: {colors!r}"
        assert colors["appDot"] != colors["liveDot"], f"Pill dots match: {colors!r}"
        _assert_pills_do_not_overlap(app_pill, live_pill)
        maybe_shot(alex_page, shot_dir, "after-both-pills.png", full_page=False)

        # Closing dialog auto-flushes Sam's expense while keeping the App update pill visible on main page.
        dialog.get_by_role("button", name="Cancel").click()
        expect(alex_page.locator("dialog[open]")).to_have_count(0)
        expect(alex_page.get_by_text("Live Pill Bakery", exact=False)).to_be_visible(timeout=10_000)
        expect(alex_page.locator(".live-refresh-pill:not(.app-update-pill)")).to_have_count(0)
        main_app_pill = alex_page.locator(".app-update-pill")
        expect(main_app_pill).to_be_visible()
        maybe_shot(alex_page, shot_dir, "after-app-update-pill.png", full_page=False)

        # Clicking Reload activates the waiting SW and reloads cleanly with no lingering update pill.
        proxy_state["fake_next_script"] = None
        with alex_page.expect_navigation(wait_until="networkidle"):
            main_app_pill.get_by_role("button", name="Reload").click()
        alex_page.wait_for_function(
            """async () => {
                const reg = await navigator.serviceWorker.getRegistration('/');
                return Boolean(reg && !reg.waiting && reg.active);
            }""",
            timeout=10_000,
        )
        _flush_frames(alex_page)
        expect(alex_page.locator(".app-update-pill")).to_have_count(0)

        # 1d. New SW while already on latest bundle activates silently without showing the pill.
        alex_page.evaluate(
            """() => {
                window.__controllerChanges = 0;
                navigator.serviceWorker.addEventListener('controllerchange', () => {
                    window.__controllerChanges += 1;
                });
            }"""
        )
        proxy_state["sw_tag"] = "sw-v3"
        alex_page.evaluate(
            """async () => {
                const reg = await navigator.serviceWorker.getRegistration('/');
                if (reg) await reg.update();
            }"""
        )
        alex_page.wait_for_function(
            """async () => {
                if ((window.__controllerChanges || 0) < 1) return false;
                const reg = await navigator.serviceWorker.getRegistration('/');
                return Boolean(reg && !reg.waiting && !reg.installing && reg.active);
            }""",
            timeout=10_000,
        )
        _flush_frames(alex_page)
        expect(alex_page.locator(".app-update-pill")).to_have_count(0)
        alex_ctx.close()

        # --- 2. Mobile 390x844 context: both pills stacked cleanly without overflow ---
        proxy_state["fake_next_script"] = None
        proxy_state["sw_tag"] = "sw-m1"
        m_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        m_page = m_ctx.new_page()
        attach_error_listeners(m_page, console_errors, page_errors)
        m_page.goto(proxy_url, wait_until="networkidle")
        _wait_for_sw_controller(m_page)
        m_page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(m_page.get_by_role("button", name="+ Add Expense")).to_be_visible()
        select_group(m_page, "Household")
        expect(m_page.locator("#your-balance-heading")).to_contain_text("Household")

        m_page.get_by_role("button", name="+ Add Expense").click()
        m_dialog = m_page.locator("dialog[open]")
        expect(m_dialog).to_be_visible()

        _create_expense(sam_page, "Mobile Live Pill", "9.75")
        m_live_pill = m_dialog.locator(".live-refresh-pill:not(.app-update-pill)")
        expect(m_live_pill).to_be_visible(timeout=10_000)

        proxy_state["fake_next_script"] = "/assets/index-mobilebuild999.js"
        proxy_state["sw_tag"] = "sw-m2"
        m_page.evaluate(
            """async () => {
                const reg = await navigator.serviceWorker.getRegistration('/');
                if (reg) await reg.update();
            }"""
        )
        m_app_pill = m_dialog.locator(".app-update-pill")
        expect(m_app_pill).to_be_visible(timeout=10_000)
        _assert_pills_do_not_overlap(m_app_pill, m_live_pill)
        assert_no_horizontal_overflow(m_page, "mobile-both-pills")
        maybe_shot(m_page, shot_dir, "after-both-pills-mobile.png", full_page=False)
        m_ctx.close()
        sam_ctx.close()

        # --- 3. Separate context verifies cache: 'no-store' bypasses SHELL_CACHE when offline ---
        off_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        off_page = off_ctx.new_page()
        off_page.goto(base_url, wait_until="networkidle")
        _wait_for_sw_controller(off_page)
        off_ctx.set_offline(True)
        no_store_result = off_page.evaluate(
            """async () => {
                try {
                    const res = await fetch('/', { cache: 'no-store', credentials: 'same-origin' });
                    return `ok:${res.status}`;
                } catch {
                    return 'rejected';
                }
            }"""
        )
        assert no_store_result == "rejected", (
            f"Expected offline no-store '/' fetch to reject without SHELL_CACHE fallback, got {no_store_result!r}"
        )
        off_ctx.set_offline(False)
        off_ctx.close()

        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-update-pills-") as srv:
        run_tests(srv.base_url, shot_dir)
        print("OK: Update pills copy, false-positive guard, and SW update lifecycle E2E passed.")


def test_update_pills_ui() -> None:
    main()


if __name__ == "__main__":
    main()
