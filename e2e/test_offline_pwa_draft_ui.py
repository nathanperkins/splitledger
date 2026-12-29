#!/usr/bin/env python3
"""Playwright E2E tests for Offline PWA cached view, offline UI freeze, and AddExpenseDialog draft persistence."""

from __future__ import annotations

import argparse
import os
import pathlib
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=False)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        page.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
        page.on("pageerror", lambda err: page_errors.append(str(err)))

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible(timeout=10_000)

        # Wait briefly for Service Worker registration & offline snapshot write.
        page.wait_for_function(
            "() => Boolean(localStorage.getItem('splitledger:offline_snapshot_v1'))",
            timeout=10_000,
        )
        page.evaluate(
            """async () => {
                if ('serviceWorker' in navigator) {
                    await navigator.serviceWorker.ready;
                }
            }"""
        )
        snap_raw = page.evaluate("() => localStorage.getItem('splitledger:offline_snapshot_v1')")
        assert snap_raw and "@example.com" not in snap_raw, "member/user emails should not be stored in offline snapshot"
        cached_bad = page.evaluate(
            """async () => {
                const names = await caches.keys();
                const bad = [];
                for (const name of names) {
                    const c = await caches.open(name);
                    for (const req of await c.keys()) {
                        const p = new URL(req.url).pathname;
                        if (p.startsWith('/api/') || p.startsWith('/oauth/') || p.startsWith('/mcp') || p.startsWith('/share-receipt')) {
                            bad.push(p);
                        }
                    }
                }
                return bad;
            }"""
        )
        assert cached_bad == [], f"SW cache must never store API/auth paths, got {cached_bad}"

        # 1. Draft persistence across reload + Restore + Submit clears draft (and stays cleared).
        page.get_by_role("button", name="+ Add Expense").click()
        dlg = page.locator("dialog[open]")
        dlg.get_by_label("Payee (optional)").fill("Garage Parking")
        dlg.get_by_label("Amount ($)").fill("18.50")
        page.wait_for_timeout(450)
        page.reload(wait_until="networkidle")
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible(timeout=10_000)

        page.get_by_role("button", name="+ Add Expense").click()
        dlg = page.locator("dialog[open]")
        expect(dlg.get_by_text("Saved draft from", exact=False)).to_be_visible(timeout=10_000)
        expect(dlg.get_by_text("(Garage Parking)", exact=False)).to_be_visible()
        maybe_shot(page, shot_dir, "pr352-draft-restore.png")
        dlg.get_by_role("button", name="Restore draft").click()
        expect(dlg.get_by_label("Payee (optional)")).to_have_value("Garage Parking")
        expect(dlg.get_by_label("Amount ($)")).to_have_value("18.50")
        dlg.get_by_role("button", name="Add Expense").click()
        expect(dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Garage Parking").first).to_be_visible(timeout=10_000)

        page.evaluate("() => window.dispatchEvent(new Event('pagehide'))")
        page.wait_for_timeout(400)
        draft_keys = page.evaluate(
            "() => Object.keys(localStorage).filter(k => k.startsWith('splitledger:expense_draft_v1:'))"
        )
        assert draft_keys == [], f"expected drafts cleared & not resurrected after submit, got {draft_keys}"

        # 2. Discard draft clears localStorage, and Cancel -> Discard changes does NOT resurrect draft.
        page.get_by_role("button", name="+ Add Expense").click()
        dlg = page.locator("dialog[open]")
        dlg.get_by_label("Payee (optional)").fill("Temporary Coffee")
        page.wait_for_timeout(450)
        page.reload(wait_until="networkidle")
        page.get_by_role("button", name="+ Add Expense").click()
        dlg = page.locator("dialog[open]")
        expect(dlg.get_by_text("(Temporary Coffee)", exact=False)).to_be_visible(timeout=10_000)
        dlg.get_by_role("button", name="Discard draft").click()
        expect(dlg.get_by_text("Saved draft from", exact=False)).not_to_be_visible()
        dlg.get_by_label("Payee (optional)").fill("Aborted Entry")
        dlg.get_by_role("button", name="Cancel").click()
        page.locator("dialog[open]").last.get_by_role("button", name="Discard changes").click()
        page.evaluate("() => window.dispatchEvent(new Event('pagehide'))")
        page.wait_for_timeout(400)
        draft_keys = page.evaluate(
            "() => Object.keys(localStorage).filter(k => k.startsWith('splitledger:expense_draft_v1:'))"
        )
        assert draft_keys == [], f"expected drafts cleared & not resurrected after discard, got {draft_keys}"

        # Ensure snapshot includes Garage Parking before going offline.
        page.wait_for_function(
            "() => (localStorage.getItem('splitledger:offline_snapshot_v1') || '').includes('Garage Parking')",
            timeout=10_000,
        )
        assert not console_errors, f"Pre-offline console errors: {console_errors}"

        # 3. Go offline -> reload -> verify cached app shell + Offline mode banner + frozen controls + cached ledger.
        context.set_offline(True)
        page.reload(wait_until="domcontentloaded")
        expect(page.get_by_text("Offline mode.", exact=False)).to_be_visible(timeout=10_000)
        expect(page.get_by_text("Offline · Cached")).to_be_visible()
        expect(page.locator("article").filter(has_text="Garage Parking").first).to_be_visible(timeout=10_000)
        expect(page.get_by_role("button", name="Scan Receipt")).to_be_disabled()
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_enabled()
        expect(page.get_by_role("button", name="Select", exact=True)).to_be_disabled()
        expect(page.get_by_role("tab", name="Spending")).to_be_disabled()
        expect(page.get_by_role("tab", name="Settings")).to_be_disabled()

        # Retry while STILL offline must keep cached view intact without red error alerts.
        page.get_by_role("button", name="Retry").click()
        page.wait_for_timeout(500)
        expect(page.get_by_text("Offline mode.", exact=False)).to_be_visible()
        expect(page.locator("article").filter(has_text="Garage Parking").first).to_be_visible()
        expect(page.locator(".alert-danger")).to_have_count(0)
        maybe_shot(page, shot_dir, "pr352-offline-readonly.png")

        # Narrow mobile viewport overflow check on offline banner.
        page.set_viewport_size({"width": 390, "height": 844})
        overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
        assert overflow <= 1, f"Mobile horizontal overflow in offline mode: {overflow}px"
        page.set_viewport_size({"width": 1280, "height": 900})

        # 4. Come back online -> automatic online recovery restores live mode & re-enables tabs/Select.
        context.set_offline(False)
        expect(page.get_by_text("Offline mode.", exact=False)).not_to_be_visible(timeout=10_000)
        expect(page.get_by_role("button", name="Scan Receipt")).to_be_enabled(timeout=10_000)
        expect(page.get_by_role("button", name="Select", exact=True)).to_be_enabled(timeout=10_000)
        expect(page.get_by_role("tab", name="Spending")).to_be_enabled(timeout=10_000)
        expect(page.get_by_role("tab", name="Settings")).to_be_enabled(timeout=10_000)

        # 5. Open an expense, go offline -> verify ItemDetailView shows offline notice and freezes Edit/Delete/Post.
        page.locator("article").filter(has_text="Garage Parking").first.get_by_role("button").first.click()
        expect(page.get_by_role("button", name="Edit", exact=True)).to_be_enabled(timeout=10_000)
        context.set_offline(True)
        expect(
            page.get_by_text("Offline — reconnect to edit, comment, or modify this expense.")
        ).to_be_visible(timeout=10_000)
        expect(page.get_by_role("button", name="Edit", exact=True)).to_be_disabled()
        expect(page.get_by_role("button", name="Delete", exact=True)).to_be_disabled()
        page.locator("#detail-comment-input").fill("Offline draft comment")
        expect(page.get_by_role("button", name="Post", exact=True)).to_be_disabled()
        expect(page.get_by_text("Offline — reconnect to post your comment.")).to_be_visible()
        expect(page.get_by_role("button", name="Duplicate", exact=True)).to_be_enabled()
        context.set_offline(False)
        expect(page.get_by_role("button", name="Edit", exact=True)).to_be_enabled(timeout=10_000)
        page.get_by_role("button", name="Back to Ledger").click()
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible(timeout=10_000)

        page.get_by_role("button", name="Open menu").click()
        page.get_by_role("button", name="Sign out").click()
        expect(page.get_by_text("Local Dev Sign-In")).to_be_visible(timeout=10_000)
        leftover = page.evaluate(
            "() => Object.keys(localStorage).filter(k => k.startsWith('splitledger:offline_snapshot_v1') || k.startsWith('splitledger:expense_draft_v1:'))"
        )
        assert leftover == [], f"expected offline snapshot & drafts cleared on sign-out, got {leftover}"

        context.close()
        browser.close()

    assert not page_errors, f"Page errors: {page_errors}"
    print("PASS: test_offline_pwa_draft_ui.py")


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--screenshots-dir", type=pathlib.Path, default=None)
    args = parser.parse_args()

    if not BINARY.exists():
        raise SystemExit(f"Missing binary at {BINARY}; run go build -o bin/splitledger ./cmd/server")

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-offline-") as tmp:
        tmp_path = pathlib.Path(tmp)
        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "test",
                "DEV_AUTH": "true",
                "DATABASE_PATH": str(tmp_path / "test.db"),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
                "SESSION_SECRET": "e2e-test-session-secret-0123456789abcdef",
                "GEMINI_API_KEY": "",
                "PUBLIC_URL": base_url,
            }
        )
        proc = subprocess.Popen([str(BINARY)], env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        try:
            wait_for_health(base_url)
            run_tests(base_url, args.screenshots_dir)
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


if __name__ == "__main__":
    main()
