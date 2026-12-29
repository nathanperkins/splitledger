#!/usr/bin/env python3
"""Playwright E2E tests for #347: PDF receipts, multi-page scans, and multi-receipt queue."""

from __future__ import annotations

from collections.abc import Sequence
import pathlib

from PIL import Image, ImageDraw
from playwright.sync_api import Page, expect, sync_playwright

from harness import maybe_shot, parse_screenshots_arg, run_server, wait_for_img_loaded


def generate_receipt_jpeg(path: pathlib.Path, title: str, accent: tuple[int, int, int]) -> pathlib.Path:
    img = Image.new("RGB", (480, 640), color=(252, 250, 245))
    draw = ImageDraw.Draw(img)
    draw.rectangle([(18, 18), (462, 622)], outline=accent, width=4)
    draw.text((130, 56), title, fill=(30, 27, 24))
    draw.text((46, 170), "1  DISH SOAP                  $10.00", fill=(30, 27, 24))
    draw.text((46, 210), "1  RUNNING HAT                $30.00", fill=(30, 27, 24))
    draw.text((46, 310), "TOTAL                         $44.00", fill=accent)
    img.save(path, format="JPEG", quality=90)
    return path


def generate_sample_pdf(path: pathlib.Path, label: str) -> pathlib.Path:
    content = (
        f"%PDF-1.4\n"
        f"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"
        f"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n"
        f"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 144] /Contents 4 0 R >>\nendobj\n"
        f"4 0 obj\n<< /Length {len(label) + 18} >>\nstream\nBT ({label}) Tj ET\nendstream\nendobj\n"
        f"%%EOF\n"
    )
    path.write_bytes(content.encode("latin-1"))
    return path


def dev_login(page: Page, base_url: str) -> None:
    page.goto(base_url, wait_until="networkidle")
    page.get_by_role("button", name="Alex", exact=False).first.click()
    expect(page.get_by_role("button", name="Scan Receipt")).to_be_visible(timeout=10_000)


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    page1_jpg = generate_receipt_jpeg(tmp_path / "target-page1.jpg", "TARGET PAGE 1", (21, 94, 77))
    page2_jpg = generate_receipt_jpeg(tmp_path / "target-page2.jpg", "TARGET PAGE 2", (154, 79, 28))
    pdf1 = generate_sample_pdf(tmp_path / "amazon-invoice-1.pdf", "Amazon Order 1")
    pdf2 = generate_sample_pdf(tmp_path / "amazon-invoice-2.pdf", "Amazon Order 2")

    with sync_playwright() as p:
        browser = p.chromium.launch()
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        page.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
        page.on("pageerror", lambda err: page_errors.append(str(err)))

        dev_login(page, base_url)

        # 1. Single PDF receipt -> PDF card in ScanReceiptDialog & ItemDetailView (no broken <img>).
        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()
        file_input = dialog.locator('input[type="file"][name="receipt"]')
        assert file_input.get_attribute("accept") == "image/jpeg,image/png,image/webp,application/pdf,.pdf"
        assert file_input.get_attribute("capture") is None
        assert file_input.get_attribute("multiple") is not None

        file_input.set_input_files(str(pdf1))
        expect(dialog.get_by_text("PDF Receipt")).to_be_visible(timeout=10_000)
        expect(dialog.locator(".receipt-preview-panel img")).to_have_count(0)
        expect(dialog.get_by_role("link", name="Open / Download PDF ↗")).to_be_visible()
        expect(dialog.locator('input[name="payee"]')).to_have_value("Amazon")
        dialog.locator('input[name="payee"]').fill("Amazon PDF #1")
        dialog.locator('input[name="expense_date"]').fill("2026-10-10")
        maybe_shot(page, shot_dir, "pr347-pdf-review.png")

        dialog.get_by_role("button", name="Save Expense ($64.80)").click()
        expect(dialog).not_to_be_visible(timeout=10_000)

        page.locator("article").filter(has_text="Amazon PDF #1").first.locator("button.card-click").click()
        expect(page.get_by_role("heading", name="Receipt PDF")).to_be_visible(timeout=10_000)
        expect(page.locator(".detail-receipt-section img")).to_have_count(0)
        expect(page.get_by_role("link", name="Download PDF ↗")).to_be_visible()
        page.get_by_role("button", name="Back to Ledger").click()

        # 2. Two images -> remove 1 (2 -> 1 stays visible & Close shows discard bar), then re-stage 2 -> One multi-page receipt.
        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()
        dialog.locator('input[type="file"][name="receipt"]').set_input_files([str(page1_jpg), str(page2_jpg)])
        expect(dialog.get_by_text("2 files selected.")).to_be_visible()
        expect(dialog.get_by_role("radio", name="One multi-page receipt")).to_be_checked()
        maybe_shot(page, shot_dir, "pr347-multifile-staging.png")

        dialog.get_by_role("button", name="Remove target-page2.jpg").click()
        expect(dialog.get_by_text("1 file selected.")).to_be_visible()
        expect(dialog.get_by_role("button", name="Start Scan")).to_be_visible()
        dialog.get_by_role("button", name="Close").click()
        confirm_dlg = page.locator("dialog[open]").last
        expect(confirm_dlg.get_by_role("button", name="Discard receipt")).to_be_visible()
        confirm_dlg.get_by_role("button", name="Discard receipt").click()
        expect(dialog).not_to_be_visible(timeout=10_000)

        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        dialog.locator('input[type="file"][name="receipt"]').set_input_files([str(page1_jpg), str(page2_jpg)])
        expect(dialog.get_by_role("radio", name="One multi-page receipt")).to_be_checked()
        dialog.get_by_role("button", name="Start Scan").click()
        expect(dialog.get_by_text("Receipt (2 pages)")).to_be_visible(timeout=10_000)
        wait_for_img_loaded(page, "dialog[open] .receipt-preview-img")
        dialog.get_by_role("button", name="Page 2").click()
        expect(dialog.get_by_role("button", name="Page 2")).to_have_attribute("aria-pressed", "true")
        wait_for_img_loaded(page, "dialog[open] .receipt-preview-img")
        dialog.locator('input[name="payee"]').fill("Target Two-Page")
        dialog.locator('input[name="expense_date"]').fill("2026-09-12")
        dialog.get_by_role("button", name="Save Expense ($44.00)").click()
        expect(dialog).not_to_be_visible(timeout=10_000)

        page.locator("article").filter(has_text="Target Two-Page").first.locator("button.card-click").click()
        expect(page.get_by_role("heading", name="Receipts (2)")).to_be_visible(timeout=10_000)
        wait_for_img_loaded(page, ".detail-receipt-thumb")
        maybe_shot(page, shot_dir, "pr347-multipage-detail.png")

        page.get_by_role("button", name="View full receipt photo page 1 for Target Two-Page").click()
        lightbox = page.locator("dialog[open]")
        expect(lightbox.get_by_text("Image 1 of 2", exact=True)).to_be_visible()
        lightbox.get_by_role("button", name="Next →").click()
        expect(lightbox.get_by_text("Image 2 of 2", exact=True)).to_be_visible()
        lightbox.get_by_role("button", name="← Prev").click()
        expect(lightbox.get_by_text("Image 1 of 2", exact=True)).to_be_visible()
        lightbox.get_by_role("button", name="Done").click()
        page.get_by_role("button", name="Back to Ledger").click()

        # 3. Two PDFs -> staging picker defaults to "Separate receipts (queue)" -> Save & Next on #1, Save on #2.
        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        dialog.locator('input[type="file"][name="receipt"]').set_input_files([str(pdf1), str(pdf2)])
        expect(dialog.get_by_role("radio", name="Separate receipts (queue)")).to_be_checked()
        dialog.get_by_role("button", name="Start Scan").click()
        expect(dialog.get_by_text("Receipt 1 of 2")).to_be_visible(timeout=10_000)
        dialog.locator('input[name="payee"]').fill("Amazon Queued #1")
        dialog.locator('input[name="expense_date"]').fill("2026-08-05")
        dialog.get_by_role("button", name="Save & Next ($64.80)").click()
        expect(dialog.get_by_text("Receipt 2 of 2")).to_be_visible(timeout=10_000)
        expect(dialog.locator('input[name="payee"]')).to_have_value("Amazon", timeout=10_000)
        dialog.locator('input[name="payee"]').fill("Amazon Queued #2")
        dialog.locator('input[name="expense_date"]').fill("2026-07-04")
        dialog.get_by_role("button", name="Save Expense ($64.80)").click()
        expect(dialog).not_to_be_visible(timeout=10_000)
        expect(page.get_by_text("Amazon Queued #1").first).to_be_visible(timeout=10_000)
        expect(page.get_by_text("Amazon Queued #2").first).to_be_visible(timeout=10_000)

        browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    print("PASS: test_pdf_multipage_receipt_ui.py")


def main(argv: Sequence[str] | None = None) -> None:
    shot_dir = parse_screenshots_arg(argv)
    with run_server(
        temp_prefix="splitledger-e2e-pdf-",
        db_name="test.db",
        env_mode="test",
        extra_env=lambda base_url: {"PUBLIC_URL": base_url},
    ) as srv:
        run_tests(srv.base_url, shot_dir, srv.tmp_path)


def test_pdf_multipage_receipt_ui() -> None:
    main([])


if __name__ == "__main__":
    main()
