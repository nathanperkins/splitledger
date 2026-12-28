#!/usr/bin/env python3
"""Playwright E2E tests for #349: Share-to-SplitLedger receipt intake (PWA Share Target + iOS Shortcut)."""

from __future__ import annotations

import argparse
import io
import json
import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request
import uuid

from PIL import Image, ImageDraw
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


def make_receipt_bytes(label: str) -> bytes:
    img = Image.new("RGB", (480, 640), color=(252, 250, 245))
    draw = ImageDraw.Draw(img)
    draw.rectangle([(18, 18), (462, 622)], outline=(21, 94, 77), width=4)
    draw.text((120, 60), label, fill=(30, 27, 24))
    draw.text((46, 170), "1  DISH SOAP                  $10.00", fill=(30, 27, 24))
    draw.text((46, 210), "1  RUNNING HAT                $30.00", fill=(30, 27, 24))
    draw.text((46, 310), "TOTAL                         $44.00", fill=(21, 94, 77))
    buf = io.BytesIO()
    img.save(buf, format="JPEG", quality=90)
    return buf.getvalue()


def upload_via_shortcut(base_url: str, token: str, files: list[tuple[str, str, bytes]]) -> dict:
    boundary = f"----SplitLedgerBoundary{uuid.uuid4().hex}"
    body = io.BytesIO()
    for name, ctype, data in files:
        body.write(f"--{boundary}\r\n".encode())
        body.write(f'Content-Disposition: form-data; name="files"; filename="{name}"\r\n'.encode())
        body.write(f"Content-Type: {ctype}\r\n\r\n".encode())
        body.write(data)
        body.write(b"\r\n")
    body.write(f"--{boundary}--\r\n".encode())

    req = urllib.request.Request(
        f"{base_url}/api/receipt-intake",
        data=body.getvalue(),
        method="POST",
        headers={
            "Authorization": f"Bearer {token}",
            "Content-Type": f"multipart/form-data; boundary={boundary}",
        },
    )
    with urllib.request.urlopen(req, timeout=10) as resp:
        assert resp.status == 201, f"expected 201, got {resp.status}"
        return json.loads(resp.read().decode())


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    jpg1 = make_receipt_bytes("SHARED RECEIPT 1")
    jpg2 = make_receipt_bytes("SHARED RECEIPT 2")

    with sync_playwright() as p:
        browser = p.chromium.launch()
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        page.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
        page.on("pageerror", lambda err: page_errors.append(str(err)))

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Scan Receipt")).to_be_visible(timeout=10_000)

        # 1. Open Menu -> Share Receipts -> Generate, Rotate, Revoke token.
        page.get_by_role("button", name="Open menu").click()
        page.get_by_role("button", name="Share Receipts").click()
        dlg = page.locator("dialog[open]")
        expect(dlg.get_by_role("heading", name="Share Receipts")).to_be_visible()
        dlg.get_by_role("button", name="Generate Token").click()
        tok_input = dlg.get_by_label("New receipt intake token")
        expect(tok_input).to_be_visible(timeout=10_000)
        tok1 = tok_input.input_value()
        assert tok1.startswith("sl_intake_")
        maybe_shot(page, shot_dir, "pr349-share-receipts-dialog.png")

        dlg.get_by_role("button", name="Rotate Token").click()
        confirm = page.locator("dialog[open]").last
        confirm.get_by_role("button", name="Rotate Token").click()
        expect(tok_input).not_to_have_value(tok1, timeout=10_000)
        tok2 = tok_input.input_value()
        assert tok2.startswith("sl_intake_") and tok2 != tok1

        dlg.get_by_role("button", name="Revoke").click()
        page.locator("dialog[open]").last.get_by_role("button", name="Revoke Token").click()
        expect(dlg.get_by_role("button", name="Generate Token")).to_be_visible(timeout=10_000)

        # Generate fresh active token for Shortcut upload tests.
        dlg.get_by_role("button", name="Generate Token").click()
        expect(tok_input).to_be_visible(timeout=10_000)
        active_token = tok_input.input_value()
        dlg.get_by_role("button", name="Done").click()
        expect(dlg).not_to_be_visible(timeout=10_000)

        # Create a second group so the Target group picker has 2 options to switch between.
        page.get_by_role("button", name="Open menu").click()
        page.get_by_role("button", name="New Group").click()
        ng_dlg = page.locator("dialog[open]")
        ng_dlg.get_by_label("Group name").fill("Weekend Trip")
        ng_dlg.get_by_role("button", name="Create Group").click()
        expect(ng_dlg).not_to_be_visible(timeout=10_000)

        # 2. iPhone Shortcut single-file flow: switch Target group inside dialog without losing payload.
        intake1 = upload_via_shortcut(base_url, active_token, [("shortcut-receipt.jpg", "image/jpeg", jpg1)])
        assert "intake_id=" in intake1["open_url"]
        page.goto(intake1["open_url"], wait_until="networkidle")
        scan_dlg = page.locator("dialog[open]")
        expect(scan_dlg.get_by_role("heading", name="Scan Receipt")).to_be_visible(timeout=10_000)
        group_sel = scan_dlg.get_by_label("Target group")
        expect(group_sel).to_be_visible(timeout=10_000)
        weekend_opt = group_sel.locator("option", has_text="Weekend Trip").first.get_attribute("value")
        assert weekend_opt, "Weekend Trip option missing from Target group select"
        if group_sel.input_value() == weekend_opt:
            other_opt = group_sel.locator("option", has_text="Household").first.get_attribute("value")
            assert other_opt
            group_sel.select_option(other_opt)
            expect(scan_dlg.get_by_text("shortcut-receipt.jpg")).to_be_visible(timeout=10_000)
            expect(group_sel).to_be_enabled(timeout=10_000)
        group_sel.select_option(weekend_opt)
        expect(scan_dlg.get_by_role("heading", name="Scan Receipt")).to_be_visible(timeout=10_000)
        expect(scan_dlg.get_by_text("shortcut-receipt.jpg")).to_be_visible(timeout=10_000)
        expect(scan_dlg.get_by_role("button", name="Start Scan")).to_be_enabled(timeout=10_000)
        scan_dlg.get_by_role("button", name="Start Scan").click()
        expect(scan_dlg.locator('input[name="payee"]')).to_be_visible(timeout=10_000)
        scan_dlg.locator('input[name="payee"]').fill("Shortcut Target Receipt")
        scan_dlg.locator('input[name="expense_date"]').fill("2026-06-15")
        maybe_shot(page, shot_dir, "pr349-shortcut-intake-review.png")
        scan_dlg.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(scan_dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Shortcut Target Receipt").first).to_be_visible(timeout=10_000)

        # 3. Multi-file staged intake -> staging mode picker opens -> scans both pages as one receipt.
        intake2 = upload_via_shortcut(
            base_url,
            active_token,
            [("p1.jpg", "image/jpeg", jpg1), ("p2.jpg", "image/jpeg", jpg2)],
        )
        page.goto(intake2["open_url"], wait_until="networkidle")
        scan_dlg = page.locator("dialog[open]")
        expect(scan_dlg.get_by_text("2 files selected.")).to_be_visible(timeout=10_000)
        expect(scan_dlg.get_by_role("radio", name="One multi-page receipt")).to_be_checked()
        scan_dlg.get_by_role("button", name="Start Scan").click()
        expect(scan_dlg.get_by_text("Receipt (2 pages)")).to_be_visible(timeout=10_000)
        scan_dlg.locator('input[name="payee"]').fill("Shortcut Two-Page")
        scan_dlg.locator('input[name="expense_date"]').fill("2026-06-10")
        scan_dlg.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(scan_dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Shortcut Two-Page").first).to_be_visible(timeout=10_000)

        # 3b. Multi-file staged intake in Separate receipts (queue) mode: Save & Next, then discard remaining.
        intake3 = upload_via_shortcut(
            base_url,
            active_token,
            [("q1.jpg", "image/jpeg", jpg1), ("q2.jpg", "image/jpeg", jpg2)],
        )
        page.goto(intake3["open_url"], wait_until="networkidle")
        scan_dlg = page.locator("dialog[open]")
        expect(scan_dlg.get_by_text("2 files selected.")).to_be_visible(timeout=10_000)
        scan_dlg.get_by_role("radio", name="Separate receipts (queue)").check()
        scan_dlg.get_by_role("button", name="Start Scan").click()
        expect(scan_dlg.get_by_text("Receipt 1 of 2")).to_be_visible(timeout=10_000)
        scan_dlg.locator('input[name="payee"]').fill("Queue First Receipt")
        scan_dlg.locator('input[name="expense_date"]').fill("2026-05-01")
        scan_dlg.get_by_role("button", name="Save & Next ($44.00)").click()
        expect(scan_dlg.get_by_text("Receipt 2 of 2")).to_be_visible(timeout=10_000)
        scan_dlg.get_by_role("button", name="Close").first.click()
        scan_dlg.get_by_role("button", name="Discard receipt").click()
        expect(scan_dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Queue First Receipt").first).to_be_visible(timeout=10_000)

        # 3c. Narrow mobile viewport overflow check for Share Receipts dialog.
        page.set_viewport_size({"width": 390, "height": 844})
        page.get_by_role("button", name="Open menu").click()
        page.get_by_role("button", name="Share Receipts").click()
        mdlg = page.locator("dialog[open]")
        expect(mdlg.get_by_role("heading", name="Share Receipts")).to_be_visible()
        overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
        assert overflow <= 1, f"Mobile horizontal overflow on Share Receipts: {overflow}px"
        mdlg.get_by_role("button", name="Done").click()
        context.close()

        # 4. Signed-out ?share_error=too_large banner + Android PWA share_id IndexedDB handoff surviving sign-in.
        anon_ctx = browser.new_context(viewport={"width": 1280, "height": 900})
        apage = anon_ctx.new_page()
        apage.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
        apage.on("pageerror", lambda err: page_errors.append(str(err)))
        apage.goto(f"{base_url}/?share_error=too_large", wait_until="networkidle")
        assert "share_error=" not in apage.url
        expect(apage.get_by_text("Shared files exceeded the 14 MiB total upload limit.")).to_be_visible(timeout=10_000)
        apage.get_by_role("button", name="Dismiss").click()
        expect(apage.get_by_text("Shared files exceeded the 14 MiB total upload limit.")).not_to_be_visible()

        apage.evaluate(
            """async (bytes) => {
                const db = await new Promise((resolve, reject) => {
                    const req = indexedDB.open('splitledger-share-intake', 1);
                    req.onupgradeneeded = () => {
                        if (!req.result.objectStoreNames.contains('shares')) {
                            req.result.createObjectStore('shares', { keyPath: 'id' });
                        }
                    };
                    req.onsuccess = () => resolve(req.result);
                    req.onerror = () => reject(req.error);
                });
                const file = new File([new Uint8Array(bytes)], 'android-share.jpg', { type: 'image/jpeg' });
                await new Promise((resolve, reject) => {
                    const tx = db.transaction('shares', 'readwrite');
                    tx.objectStore('shares').put({ id: 'e2e-share-1', createdAt: Date.now(), files: [file] });
                    tx.oncomplete = () => resolve();
                    tx.onerror = () => reject(tx.error);
                });
                db.close();
            }""",
            list(jpg1),
        )
        # Land on /?share_id= while signed out, verify URL param is stripped, then sign in.
        apage.goto(f"{base_url}/?share_id=e2e-share-1", wait_until="networkidle")
        assert "share_id=" not in apage.url
        apage.get_by_role("button", name="Alex", exact=False).first.click()
        share_dlg = apage.locator("dialog[open]")
        expect(share_dlg.get_by_role("heading", name="Scan Receipt")).to_be_visible(timeout=10_000)
        expect(share_dlg.get_by_text("android-share.jpg")).to_be_visible(timeout=10_000)
        anon_ctx.close()
        browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    print("PASS: test_share_receipt_intake_ui.py")


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--screenshots-dir", type=pathlib.Path, default=None)
    args = parser.parse_args()

    if not BINARY.exists():
        raise SystemExit(f"Missing binary at {BINARY}; run go build -o bin/splitledger ./cmd/server")

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-intake-") as tmp:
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
