#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Phase 3 AI Itemized Receipt Scanning UI."""

from __future__ import annotations

import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request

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


def generate_receipt_jpeg(path: pathlib.Path, *, mismatch: bool = False) -> pathlib.Path:
    """Render a realistic paper receipt JPEG so <img> naturalWidth > 0 works cleanly."""
    img = Image.new("RGB", (480, 680), color=(252, 250, 245))
    draw = ImageDraw.Draw(img)

    draw.rectangle([(18, 18), (462, 662)], outline=(205, 198, 186), width=2)
    lines = [
        (165, 52, "TARGET STORE #1042", (30, 27, 24)),
        (150, 82, "123 Market St · San Francisco", (95, 86, 76)),
        (46, 128, "------------------------------------------------", (160, 152, 140)),
        (46, 168, "1  DISH SOAP (SCENTED)                 $10.00", (30, 27, 24)),
        (46, 206, "1  RUNNING HAT (BLACK)                 $30.00", (30, 27, 24)),
        (46, 260, "------------------------------------------------", (160, 152, 140)),
        (46, 298, "SUBTOTAL                               $40.00", (60, 54, 48)),
        (46, 334, "SALES TAX (10.0%)                       $4.00", (60, 54, 48)),
        (46, 370, "TIP                                     $0.00", (60, 54, 48)),
        (46, 412, "================================================", (120, 112, 100)),
        (
            46,
            452,
            f"TOTAL                                  {'$46.00' if mismatch else '$44.00'}",
            (21, 94, 77),
        ),
        (46, 512, "VISA **** 4242   APPROVED", (95, 86, 76)),
        (145, 560, "THANK YOU FOR SHOPPING", (95, 86, 76)),
    ]
    for x, y, text, color in lines:
        draw.text((x, y), text, fill=color)

    img.save(path, format="JPEG", quality=90)
    return path


def wait_for_img_loaded(page: Page, selector: str) -> str:
    page.wait_for_function(
        """(sel) => {
            const img = document.querySelector(sel);
            return Boolean(img && img.complete && img.naturalWidth > 0);
        }""",
        arg=selector,
        timeout=10_000,
    )
    src = page.locator(selector).first.get_attribute("src") or ""
    assert src.startswith("/api/attachments/"), f"Expected authenticated attachment URL, got {src!r}"
    return src


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    target_jpg = generate_receipt_jpeg(tmp_path / "target-receipt.jpg", mismatch=False)
    mismatch_jpg = generate_receipt_jpeg(tmp_path / "target-mismatch.jpg", mismatch=True)
    bad_svg = tmp_path / "evil.svg"
    bad_svg.write_text('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>', encoding="utf-8")

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # --- Separate context for negative 415 upload test (keeps main flow at 0 console errors) ---
        bad_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        bpage = bad_ctx.new_page()
        bpage.goto(base_url, wait_until="networkidle")
        bpage.get_by_role("button", name="Alex", exact=False).first.click()
        bpage.get_by_role("button", name="Scan Receipt").click()
        bdialog = bpage.locator("dialog[open]")
        expect(bdialog).to_be_visible()
        bdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(bad_svg))
        expect(bdialog.get_by_role("alert")).to_contain_text(
            "only JPEG, PNG, WebP images and PDF files are allowed"
        )
        bad_ctx.close()

        # --- Desktop flow (1280x860) ---
        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Scan Receipt")).to_be_visible()

        # Open Scan Receipt dialog and verify initial empty dropzone has NO visible raw file input.
        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()
        # Let rAF initial focus settle before verifying hidden input geometry & capturing screenshot.
        page.wait_for_timeout(120)
        file_input = dialog.locator('input[type="file"][name="receipt"]')
        assert file_input.get_attribute("accept") == "image/jpeg,image/png,image/webp,application/pdf,.pdf"
        assert file_input.get_attribute("capture") is None
        assert file_input.get_attribute("multiple") is not None
        box = file_input.bounding_box()
        assert box is not None and box["width"] <= 2 and box["height"] <= 2, (
            f"Expected permanently clipped sr-only file input, got bounding box {box}"
        )
        maybe_shot(page, shot_dir, "desktop-scan-receipt-empty.png", full_page=False)

        # Verify Gemini opt-in checkbox is removed — receipt parsing runs automatically.
        expect(dialog.locator('input[type="checkbox"][name="allow_gemini"]')).to_have_count(0)

        # Upload target-receipt.jpg -> mock extraction + authenticated preview + Payee focus.
        file_input.set_input_files(str(target_jpg))
        preview_src = wait_for_img_loaded(page, "dialog[open] img.receipt-preview-img")
        expect(dialog.locator('input[name="payee"]')).to_be_focused()

        mock_banner = dialog.locator(".alert-warn").filter(has_text="Mock mode:")
        expect(mock_banner).to_be_visible()
        mock_text = mock_banner.text_content() or ""
        assert mock_text.count("Mock mode:") == 1, f"Duplicate Mock mode prefix: {mock_text!r}"

        # Default split mode stays group default (Equal) while extracted line items are stored.
        split_group = dialog.get_by_role("group", name="Split mode")
        expect(split_group.get_by_role("button", name="Equal")).to_have_attribute("aria-pressed", "true")

        expect(dialog.locator('input[name="payee"]')).to_have_value("Target")
        expect(dialog.locator('input[name="tags"]')).to_have_value("groceries, household")
        expect(dialog.locator('input[name="tax"]')).to_have_value("4.00")
        expect(dialog.locator('input[name="tip"]')).to_have_value("0.00")
        expect(dialog.locator('input[name="item_name_0"]')).to_have_value("Dish Soap")
        expect(dialog.locator('input[name="item_name_1"]')).to_have_value("Running Hat")

        # Switch to Itemized mode for per-item assignment and proportional tax math.
        split_group.get_by_role("button", name="Itemized").click()
        expect(split_group.get_by_role("button", name="Itemized")).to_have_attribute("aria-pressed", "true")

        # Test unassigned item validation error, then reassign Running Hat solely to Sam.
        hat_group = dialog.get_by_role("group", name="Allocation for Running Hat")
        hat_group.get_by_role("button", name="Alex", exact=True).click()
        hat_group.get_by_role("button", name="Sam", exact=True).click()
        expect(dialog.get_by_role("alert")).to_contain_text('Tap at least one person for "Running Hat".')

        # Re-select Sam so Dish Soap is Alex+Sam and Running Hat is Sam only.
        hat_group.get_by_role("button", name="Sam", exact=True).click()
        expect(hat_group.get_by_role("button", name="Alex", exact=True)).to_have_attribute("aria-pressed", "false")
        expect(hat_group.get_by_role("button", name="Sam", exact=True)).to_have_attribute("aria-pressed", "true")

        # Test dirty-close guard (Escape opens top-layer ConfirmDialog; Keep editing keeps assignments).
        page.keyboard.press("Escape")
        confirm_dlg = page.locator("dialog[open]").last
        expect(dialog.first).to_be_visible()
        expect(confirm_dlg.get_by_text("Discard this scanned receipt")).to_be_visible()
        confirm_dlg.get_by_role("button", name="Keep editing").click()
        expect(page.get_by_text("Discard this scanned receipt")).to_be_hidden()

        # Verify exact BigInt proportional tax breakdown: Alex $5.50 ($5.00 + $0.50 tax), Sam $38.50 ($35.00 + $3.50 tax).
        breakdown = dialog.locator(".receipt-breakdown-box")
        expect(breakdown).to_contain_text("Total: $44.00")
        expect(breakdown).to_contain_text("$5.00 + $0.50 tax")
        expect(breakdown).to_contain_text("$5.50")
        expect(breakdown).to_contain_text("$35.00 + $3.50 tax")
        expect(breakdown).to_contain_text("$38.50")

        assert_no_horizontal_overflow(page, "desktop-scan-receipt-dialog")
        maybe_shot(page, shot_dir, "desktop-scan-receipt-dialog.png", full_page=False)

        # Save expense directly as itemized with receipt_uri.
        dialog.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(dialog).to_be_hidden()

        # Verify Target card appears in ledger and open ItemDetailView.
        target_card = page.locator(".ledger-card").filter(has_text="Target").filter(has_text="$44.00").first
        expect(target_card).to_be_visible()
        target_card.locator("button.card-click").click()

        expect(page.get_by_role("heading", name="Receipt Photo")).to_be_visible()
        detail_src = wait_for_img_loaded(page, "img.detail-receipt-thumb")
        assert detail_src == preview_src, f"Detail image {detail_src!r} != scan preview {preview_src!r}"

        expect(page.locator(".detail-card")).to_contain_text("Alex $5.50")
        expect(page.locator(".detail-card")).to_contain_text("Sam $38.50")
        expect(page.locator(".itemized-table")).to_contain_text("Dish Soap")
        expect(page.locator(".itemized-table")).to_contain_text("Running Hat")
        expect(page.locator(".itemized-table")).to_contain_text("Tax (allocated proportionally)")

        assert_no_horizontal_overflow(page, "desktop-item-detail-receipt")
        maybe_shot(page, shot_dir, "desktop-item-detail-receipt.png", full_page=True)

        # Click thumbnail to open lightbox preview, verify full image loads, then Esc closes & returns focus.
        thumb_btn = page.locator("button.detail-receipt-thumb-btn")
        thumb_btn.click()
        wait_for_img_loaded(page, "dialog[open] img.detail-receipt-full-img")
        page.keyboard.press("Escape")
        expect(page.locator("dialog[open]")).to_be_hidden()
        expect(thumb_btn).to_be_focused()

        # Verify Delete (Cancel keeps intact) -> confirm Delete Expense -> Receipt unavailable (expense is deleted). -> Restore (no confirm) -> image reloads.
        page.get_by_role("button", name="Delete", exact=True).click()
        confirm = page.get_by_role("dialog", name="Delete expense?")
        expect(confirm).to_be_visible()
        confirm.get_by_role("button", name="Cancel").click()
        expect(confirm).to_be_hidden()
        expect(page.locator("img.detail-receipt-thumb")).to_be_visible()
        page.get_by_role("button", name="Delete", exact=True).click()
        confirm = page.get_by_role("dialog", name="Delete expense?")
        confirm.get_by_role("button", name="Delete Expense").click()
        expect(confirm).to_be_hidden()
        expect(page.get_by_text("Receipt unavailable (expense is deleted).")).to_be_visible()
        page.get_by_role("button", name="Restore", exact=True).click()
        restored_src = wait_for_img_loaded(page, "img.detail-receipt-thumb")
        assert restored_src == preview_src

        # Verify Edit -> Save -> reload preserves receipt photo, line items, prices, assignees, and tax.
        page.get_by_role("button", name="Edit", exact=True).click()
        expect(page.locator("img.detail-receipt-thumb")).to_be_visible()
        page.locator("#edit-desc").fill("Target Household Run")
        page.get_by_role("button", name="Save Changes").click()
        expect(page.get_by_role("heading", name="Target Household Run")).to_be_visible()

        page.reload(wait_until="networkidle")
        expect(page.get_by_role("heading", name="Target Household Run")).to_be_visible()
        reloaded_src = wait_for_img_loaded(page, "img.detail-receipt-thumb")
        assert reloaded_src == preview_src
        table = page.locator(".itemized-table")
        expect(table).to_contain_text("Dish Soap")
        expect(table).to_contain_text("Alex, Sam")
        expect(table).to_contain_text("$10.00")
        expect(table).to_contain_text("Running Hat")
        expect(table).to_contain_text("$30.00")
        expect(table).to_contain_text("$4.00")
        desktop_ctx.close()

        # --- Mobile flow (390x844) ---
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)

        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mpage.get_by_role("button", name="Scan Receipt")).to_be_visible()
        mpage.get_by_role("button", name="Scan Receipt").click()

        mdialog = mpage.locator("dialog[open]")
        expect(mdialog).to_be_visible()
        mdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(mismatch_jpg))
        wait_for_img_loaded(mpage, "dialog[open] img.receipt-preview-img")

        expect(mdialog.get_by_text("Mock mode:")).to_be_visible()
        mismatch_alert = mdialog.locator(".alert-warn").filter(has_text="Total mismatch:")
        expect(mismatch_alert).to_be_visible()
        expect(mismatch_alert).to_contain_text("$2.00")

        assert_no_horizontal_overflow(mpage, "mobile-scan-receipt-dialog")
        body_overflow_top = mdialog.locator(".modal-body").evaluate(
            "(el) => ({ scrollWidth: el.scrollWidth, clientWidth: el.clientWidth })"
        )
        assert body_overflow_top["scrollWidth"] <= body_overflow_top["clientWidth"] + 1, (
            f"mobile modal-body top overflow: {body_overflow_top}"
        )
        maybe_shot(mpage, shot_dir, "mobile-scan-receipt-dialog.png", full_page=False)

        # Scroll modal body to bottom and re-verify zero horizontal overflow.
        body_overflow_bottom = mdialog.locator(".modal-body").evaluate(
            "(el) => { el.scrollTop = el.scrollHeight; return { scrollWidth: el.scrollWidth, clientWidth: el.clientWidth }; }"
        )
        assert body_overflow_bottom["scrollWidth"] <= body_overflow_bottom["clientWidth"] + 1, (
            f"mobile modal-body bottom overflow: {body_overflow_bottom}"
        )

        mobile_ctx.close()
        browser.close()

    # Ignore only the expected 404 image-load error from the Delete -> Restore check.
    unexpected_console = [
        msg for msg in console_errors if "404 (Not Found)" not in msg
    ]
    assert not unexpected_console, f"Unexpected console errors: {unexpected_console}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing server binary at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-p3-") as tmp:
        tmp_path = pathlib.Path(tmp)
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "DATABASE_PATH": str(tmp_path / "splitledger.db"),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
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
            run_tests(base_url, shot_dir, tmp_path)
            print("OK: Phase 3 receipt scanning Playwright E2E passed (desktop + mobile).")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
