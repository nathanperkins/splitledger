#!/usr/bin/env python3
"""Playwright E2E tests for Android PWA Web Share Target receipt handoff."""

from __future__ import annotations

from collections.abc import Sequence
import io
import pathlib

from PIL import Image, ImageDraw
from playwright.sync_api import Page, expect, sync_playwright

from harness import maybe_shot, parse_screenshots_arg, run_server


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


def seed_shared_files_idb(
    page: Page,
    share_id: str,
    files: list[tuple[str, str, bytes]],
) -> None:
    payload = [
        {"name": name, "type": ctype, "bytes": list(data)}
        for name, ctype, data in files
    ]
    page.evaluate(
        """async ({ shareId, items }) => {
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
            const files = items.map(
                (it) => new File([new Uint8Array(it.bytes)], it.name, { type: it.type })
            );
            await new Promise((resolve, reject) => {
                const tx = db.transaction('shares', 'readwrite');
                tx.objectStore('shares').put({ id: shareId, createdAt: Date.now(), files });
                tx.oncomplete = () => resolve();
                tx.onerror = () => reject(tx.error);
            });
            db.close();
        }""",
        {"shareId": share_id, "items": payload},
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    jpg1 = make_receipt_bytes("SHARED RECEIPT 1")
    jpg2 = make_receipt_bytes("SHARED RECEIPT 2")

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # 1. Signed-out ?share_error=too_large banner + Android PWA share_id IndexedDB handoff surviving sign-in.
        anon_ctx = browser.new_context(viewport={"width": 1280, "height": 900})
        apage = anon_ctx.new_page()
        apage.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
        apage.on("pageerror", lambda err: page_errors.append(str(err)))
        apage.goto(f"{base_url}/?share_error=too_large", wait_until="networkidle")
        assert "share_error=" not in apage.url
        expect(apage.get_by_text("Shared files exceeded the 14 MiB total upload limit.")).to_be_visible(timeout=10_000)
        apage.get_by_role("button", name="Dismiss").click()
        expect(apage.get_by_text("Shared files exceeded the 14 MiB total upload limit.")).not_to_be_visible()

        seed_shared_files_idb(apage, "e2e-share-1", [("android-share.jpg", "image/jpeg", jpg1)])
        apage.goto(f"{base_url}/?share_id=e2e-share-1", wait_until="networkidle")
        assert "share_id=" not in apage.url
        apage.get_by_role("button", name="Alex", exact=False).first.click()
        share_dlg = apage.locator("dialog[open]")
        expect(share_dlg.get_by_role("heading", name="Scan Receipt")).to_be_visible(timeout=10_000)
        expect(share_dlg.get_by_text("android-share.jpg")).to_be_visible(timeout=10_000)
        share_dlg.get_by_role("button", name="Close").first.click()
        apage.locator("dialog[open]").last.get_by_role("button", name="Discard receipt").click()
        expect(share_dlg).not_to_be_visible(timeout=10_000)
        anon_ctx.close()

        # 2. Multi-group Target group switching + multi-file staging & queue flows via Android share_id.
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        page.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
        page.on("pageerror", lambda err: page_errors.append(str(err)))

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Scan Receipt")).to_be_visible(timeout=10_000)

        # Verify Share Receipts menu item is gone.
        page.get_by_role("button", name="Open menu").click()
        expect(page.get_by_role("button", name="Share Receipts")).to_have_count(0)
        page.get_by_role("button", name="New Group").click()
        ng_dlg = page.locator("dialog[open]")
        ng_dlg.get_by_label("Group name").fill("Weekend Trip")
        ng_dlg.get_by_role("button", name="Create Group").click()
        expect(ng_dlg).not_to_be_visible(timeout=10_000)

        # 2a. Single shared file with multi-group Target group picker: switch group without losing payload.
        seed_shared_files_idb(page, "e2e-share-2", [("share-receipt.jpg", "image/jpeg", jpg1)])
        page.goto(f"{base_url}/?share_id=e2e-share-2", wait_until="networkidle")
        assert "share_id=" not in page.url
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
            expect(scan_dlg.get_by_text("share-receipt.jpg")).to_be_visible(timeout=10_000)
            expect(group_sel).to_be_enabled(timeout=10_000)
        group_sel.select_option(weekend_opt)
        expect(scan_dlg.get_by_role("heading", name="Scan Receipt")).to_be_visible(timeout=10_000)
        expect(scan_dlg.get_by_text("share-receipt.jpg")).to_be_visible(timeout=10_000)
        expect(scan_dlg.get_by_role("button", name="Start Scan")).to_be_enabled(timeout=10_000)
        scan_dlg.get_by_role("button", name="Start Scan").click()
        expect(scan_dlg.locator('input[name="payee"]')).to_be_visible(timeout=10_000)
        scan_dlg.locator('input[name="payee"]').fill("Share Target Receipt")
        scan_dlg.locator('input[name="expense_date"]').fill("2026-06-15")
        maybe_shot(page, shot_dir, "android-share-review.png")
        scan_dlg.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(scan_dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Share Target Receipt").first).to_be_visible(timeout=10_000)

        # 2b. Multi-file shared payload -> staging mode picker opens -> scans both pages as one receipt.
        seed_shared_files_idb(
            page,
            "e2e-share-3",
            [("p1.jpg", "image/jpeg", jpg1), ("p2.jpg", "image/jpeg", jpg2)],
        )
        page.goto(f"{base_url}/?share_id=e2e-share-3", wait_until="networkidle")
        scan_dlg = page.locator("dialog[open]")
        expect(scan_dlg.get_by_text("2 files selected.")).to_be_visible(timeout=10_000)
        expect(scan_dlg.get_by_role("radio", name="One multi-page receipt")).to_be_checked()
        scan_dlg.get_by_role("button", name="Start Scan").click()
        expect(scan_dlg.get_by_text("Receipt (2 pages)")).to_be_visible(timeout=10_000)
        scan_dlg.locator('input[name="payee"]').fill("Share Two-Page")
        scan_dlg.locator('input[name="expense_date"]').fill("2026-06-10")
        scan_dlg.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(scan_dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Share Two-Page").first).to_be_visible(timeout=10_000)

        # 2c. Multi-file shared payload in Separate receipts (queue) mode: Save & Next, then discard remaining.
        seed_shared_files_idb(
            page,
            "e2e-share-4",
            [("q1.jpg", "image/jpeg", jpg1), ("q2.jpg", "image/jpeg", jpg2)],
        )
        page.goto(f"{base_url}/?share_id=e2e-share-4", wait_until="networkidle")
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
        page.locator("dialog[open]").last.get_by_role("button", name="Discard receipt").click()
        expect(scan_dlg).not_to_be_visible(timeout=10_000)
        expect(page.locator("article").filter(has_text="Queue First Receipt").first).to_be_visible(timeout=10_000)

        # 3. Narrow mobile viewport overflow check for Scan Receipt with shared payload.
        page.set_viewport_size({"width": 390, "height": 844})
        seed_shared_files_idb(page, "e2e-share-mobile", [("mobile-share.jpg", "image/jpeg", jpg1)])
        page.goto(f"{base_url}/?share_id=e2e-share-mobile", wait_until="networkidle")
        mdlg = page.locator("dialog[open]")
        expect(mdlg.get_by_role("heading", name="Scan Receipt")).to_be_visible(timeout=10_000)
        overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
        assert overflow <= 1, f"Mobile horizontal overflow on Scan Receipt: {overflow}px"
        mdlg.get_by_role("button", name="Close").first.click()
        page.locator("dialog[open]").last.get_by_role("button", name="Discard receipt").click()
        context.close()
        browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    print("PASS: test_share_receipt_intake_ui.py")


def main(argv: Sequence[str] | None = None) -> None:
    shot_dir = parse_screenshots_arg(argv)
    with run_server(
        temp_prefix="splitledger-e2e-intake-",
        db_name="test.db",
        env_mode="test",
        extra_env=lambda base_url: {"PUBLIC_URL": base_url},
    ) as srv:
        run_tests(srv.base_url, shot_dir)


def test_share_receipt_intake_ui() -> None:
    main([])


if __name__ == "__main__":
    main()
