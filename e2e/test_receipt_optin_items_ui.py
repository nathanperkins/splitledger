#!/usr/bin/env python3
"""Playwright E2E tests for Issue #27: Explicit Gemini opt-in & decoupled receipt line items."""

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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def generate_receipt_jpeg(path: pathlib.Path) -> pathlib.Path:
    img = Image.new("RGB", (480, 680), color=(252, 250, 245))
    draw = ImageDraw.Draw(img)
    draw.rectangle([(18, 18), (462, 662)], outline=(205, 198, 186), width=2)
    lines = [
        (165, 52, "TARGET STORE #1042", (30, 27, 24)),
        (46, 168, "1  DISH SOAP                           $10.00", (30, 27, 24)),
        (46, 206, "1  RUNNING HAT                         $30.00", (30, 27, 24)),
        (46, 298, "SUBTOTAL                               $40.00", (60, 54, 48)),
        (46, 334, "SALES TAX                               $4.00", (60, 54, 48)),
        (46, 452, "TOTAL                                  $44.00", (21, 94, 77)),
    ]
    for x, y, text, color in lines:
        draw.text((x, y), text, fill=color)
    img.save(path, format="JPEG", quality=90)
    return path


def wait_for_img_loaded(page: Page, selector: str) -> None:
    page.wait_for_function(
        """(sel) => {
            const img = document.querySelector(sel);
            return Boolean(img && img.complete && img.naturalWidth > 0);
        }""",
        arg=selector,
        timeout=10_000,
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    receipt_jpg = generate_receipt_jpeg(tmp_path / "target-receipt.jpg")

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # --- Desktop light: unchecked default opt-in & attach_only flow ---
        desktop_ctx = browser.new_context(
            viewport={"width": 1280, "height": 860},
            color_scheme="light",
        )
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Scan Receipt")).to_be_visible()

        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()

        opt_in = dialog.locator('input[type="checkbox"][name="allow_gemini"]')
        expect(opt_in).to_be_visible()
        expect(opt_in).not_to_be_checked()
        expect(dialog.get_by_text("Parse receipt with Gemini")).to_be_visible()
        expect(dialog.get_by_text("offline mock mode", exact=False)).to_be_visible()
        assert_no_horizontal_overflow(page, "desktop-receipt-optin-light")
        maybe_shot(page, shot_dir, "desktop-receipt-optin-light.png", full_page=False)

        # Upload with checkbox UNCHECKED -> attach_only, empty fields, zero line items.
        dialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(page, "dialog[open] img.receipt-preview-img")
        expect(dialog.get_by_text("Photo attached:")).to_be_visible()
        expect(dialog.locator(".badge").filter(has_text="attach_only")).to_be_visible()
        expect(dialog.locator('input[name="payee"]')).to_have_value("")
        expect(dialog.locator('input[name="amount"]')).to_have_value("")
        expect(dialog.get_by_text("Stored Line Items (0)")).to_be_visible()

        # Discard attach-only draft and reopen to test opt-in extraction -> default Equal split + stored items.
        dialog.get_by_role("button", name="Cancel").click()
        expect(dialog.get_by_role("button", name="Discard receipt")).to_be_visible()
        dialog.get_by_role("button", name="Discard receipt").click()
        expect(dialog).to_be_hidden()

        # --- Desktop dark: opt-in extraction saving Equal split WITH stored line items ---
        page.emulate_media(color_scheme="dark")
        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()

        opt_in = dialog.locator('input[type="checkbox"][name="allow_gemini"]')
        expect(opt_in).not_to_be_checked()
        opt_in.check()
        expect(opt_in).to_be_checked()

        dialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(page, "dialog[open] img.receipt-preview-img")

        expect(dialog.locator(".badge").filter(has_text="mock")).to_be_visible()
        expect(dialog.get_by_role("group", name="Split mode").get_by_role("button", name="Equal")).to_have_attribute("aria-pressed", "true")
        expect(dialog.locator('input[name="payee"]')).to_have_value("Target")
        expect(dialog.locator('input[name="amount"]')).to_have_value("44.00")
        expect(dialog.get_by_text("Stored Line Items (2)")).to_be_visible()
        expect(dialog.locator('input[name="item_name_0"]')).to_have_value("Dish Soap")
        expect(dialog.locator('input[name="item_name_1"]')).to_have_value("Running Hat")

        # Verify inline Replace opt-in resets to unchecked after every upload.
        expect(dialog.locator('input[type="checkbox"][name="allow_gemini_replace"]')).not_to_be_checked()

        # Give it a distinct description so duplicate detection stays clean on fresh DB.
        dialog.locator('input[name="description"]').fill("Receipt Equal Test")
        assert_no_horizontal_overflow(page, "desktop-receipt-items-equal-dark")
        maybe_shot(page, shot_dir, "desktop-receipt-items-equal-dark.png", full_page=False)

        dialog.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(dialog).to_be_hidden()

        # Open saved 50/50 expense in ItemDetailView and verify stored Line Items display!
        card = page.locator(".ledger-card").filter(has_text="Receipt Equal Test").first
        expect(card).to_be_visible()
        card.locator("button.card-click").click()

        expect(page.locator(".detail-card")).to_contain_text("Alex $22.00")
        expect(page.locator(".detail-card")).to_contain_text("Sam $22.00")
        table = page.locator(".itemized-table")
        expect(table).to_be_visible()
        expect(table).to_contain_text("Dish Soap")
        expect(table).to_contain_text("Running Hat")
        expect(table).to_contain_text("Split via group rule (equal)")
        expect(table).to_contain_text("Tax (on receipt)")
        assert_no_horizontal_overflow(page, "desktop-detail-equal-items")

        # Edit description on equal expense and verify stored line items are preserved.
        page.get_by_role("button", name="Edit", exact=True).click()
        page.locator("#edit-desc").fill("Receipt Equal Edited")
        page.get_by_role("button", name="Save Changes").click()
        expect(page.get_by_role("heading", name="Receipt Equal Edited")).to_be_visible()
        expect(page.locator(".itemized-table")).to_contain_text("Dish Soap")
        expect(page.locator(".itemized-table")).to_contain_text("Running Hat")

        desktop_ctx.close()

        # --- Config fetch error context: never claims offline mock mode when unverified ---
        err_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        epage = err_ctx.new_page()
        epage.route("**/api/receipts/config", lambda route: route.abort())
        epage.goto(base_url, wait_until="networkidle")
        epage.get_by_role("button", name="Alex", exact=False).first.click()
        epage.get_by_role("button", name="Scan Receipt").click()
        edialog = epage.locator("dialog[open]")
        expect(edialog).to_be_visible()
        eopt = edialog.locator('input[type="checkbox"][name="allow_gemini"]')
        expect(eopt).not_to_be_checked()
        expect(edialog).to_contain_text("Could not verify whether Gemini is configured")
        eopt.check()
        expect(edialog).to_contain_text("may send your photo to Google Gemini")
        expect(edialog).not_to_contain_text("no external API call")
        err_ctx.close()

        # --- Mobile 390x844: single-item refund on equal-split receipt expense ---
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)

        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        mcard = mpage.locator(".ledger-card").filter(has_text="Receipt Equal Edited").first
        expect(mcard).to_be_visible()
        mcard.locator("button.card-click").click()

        expect(mpage.locator(".itemized-table")).to_contain_text("Dish Soap")
        mpage.get_by_role("button", name="Add Refund").click()
        rdialog = mpage.locator("dialog[open]")
        expect(rdialog).to_be_visible()

        mode_group = rdialog.get_by_role("group", name="Refund mode")
        expect(mode_group.get_by_role("button", name="Select Items")).to_have_attribute("aria-pressed", "true")
        expect(rdialog).to_contain_text("original equal split")

        rdialog.get_by_label("Dish Soap", exact=False).check()
        expect(rdialog.locator("#refund-items-amount")).to_have_value("11.00")
        expect(rdialog).to_contain_text("$5.50")

        assert_no_horizontal_overflow(mpage, "mobile-receipt-item-refund")
        maybe_shot(mpage, shot_dir, "mobile-receipt-item-refund.png", full_page=False)

        rdialog.get_by_role("button", name="Add Refund", exact=True).click()
        expect(rdialog).to_be_hidden()

        expect(mpage.get_by_text("Linked Refunds (1)")).to_be_visible()
        expect(mpage.locator(".detail-card")).to_contain_text("$11.00")
        expect(mpage.locator(".detail-card")).to_contain_text("Alex $5.50")
        expect(mpage.locator(".detail-card")).to_contain_text("Sam $5.50")

        mobile_ctx.close()
        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing server binary at {BINARY}; run `make build` first.")

    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-i27-") as tmp:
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
            print("OK: Issue #27 receipt opt-in & decoupled line items E2E passed (desktop light/dark + mobile).")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
