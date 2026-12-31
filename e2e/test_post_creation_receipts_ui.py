#!/usr/bin/env python3
"""Playwright E2E tests for post-creation receipt attachments and refund receipt scanning."""

from __future__ import annotations

from collections.abc import Sequence
import pathlib

from PIL import Image, ImageDraw
from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    attach_error_listeners,
    maybe_shot,
    parse_screenshots_arg,
    run_server,
    wait_for_img_loaded,
)


def make_jpeg(path: pathlib.Path, title: str, accent: tuple[int, int, int]) -> pathlib.Path:
    img = Image.new("RGB", (480, 640), color=(252, 250, 245))
    draw = ImageDraw.Draw(img)
    draw.rectangle([(18, 18), (462, 622)], outline=accent, width=4)
    draw.text((120, 56), title, fill=(30, 27, 24))
    draw.text((46, 180), "1  RETURN ITEM                $15.00", fill=(30, 27, 24))
    draw.text((46, 260), "TOTAL                         $15.00", fill=accent)
    img.save(path, format="JPEG", quality=90)
    return path


def make_pdf(path: pathlib.Path, label: str) -> pathlib.Path:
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


def create_expense(page: Page, payee: str, amount: str) -> None:
    page.get_by_role("button", name="Add Expense").click()
    dlg = page.locator("dialog[open]")
    expect(dlg).to_be_visible()
    dlg.locator("#add-exp-desc").fill(payee)
    dlg.locator("#add-exp-amount").fill(amount)
    dlg.locator("#add-exp-date").fill("2026-12-28")
    dlg.get_by_role("button", name="Add Expense").click()
    expect(dlg).not_to_be_visible(timeout=10_000)


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    jpg1 = make_jpeg(tmp_path / "coffee-p1.jpg", "COFFEE PAGE 1", (21, 94, 77))
    pdf1 = make_pdf(tmp_path / "coffee-p2.pdf", "Coffee Receipt Page 2")
    ret_jpg = make_jpeg(tmp_path / "return-partial.jpg", "RETURN RECEIPT", (154, 79, 28))
    ref_inline_jpg = make_jpeg(tmp_path / "refund-proof.jpg", "REFUND PROOF", (45, 78, 148))

    with sync_playwright() as p:
        browser = p.chromium.launch()
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        dev_login(page, base_url)
        create_expense(page, "Verbena Roasters Test", "43.17")

        # 1. Open expense with 0 receipts -> verify empty Receipt section + Attach Receipt.
        page.locator("article").filter(has_text="Verbena Roasters Test").first.locator("button.card-click").click()
        expect(page.get_by_role("heading", name="Receipt")).to_be_visible(timeout=10_000)
        expect(page.get_by_text("No receipt attached.")).to_be_visible()
        expense_url = page.url
        maybe_shot(page, shot_dir, "before-expense-no-receipt.png")

        # 2. Attach JPEG -> thumbnail loads -> open & close lightbox.
        page.locator("#expense-receipt-upload").set_input_files(str(jpg1))
        expect(page.get_by_role("heading", name="Receipt Photo")).to_be_visible(timeout=10_000)
        wait_for_img_loaded(page, ".detail-receipt-thumb")
        maybe_shot(page, shot_dir, "after-expense-attached.png")

        page.get_by_role("button", name="View full receipt photo for Verbena Roasters Test").click()
        expect(page.locator("dialog[open] .detail-receipt-full-img")).to_be_visible(timeout=10_000)
        page.locator("dialog[open]").get_by_role("button", name="Done").click()
        expect(page.locator("dialog[open]")).to_have_count(0)

        # 3. Add PDF page -> Receipts (2) -> Download PDF link visible.
        page.locator("#expense-receipt-upload").set_input_files(str(pdf1))
        expect(page.get_by_role("heading", name="Receipts (2)")).to_be_visible(timeout=10_000)
        expect(page.get_by_role("link", name="Download PDF ↗")).to_be_visible()
        maybe_shot(page, shot_dir, "after-expense-multipage.png")

        # 4. Remove JPEG page -> confirm dialog -> Receipt PDF remains.
        page.get_by_role("button", name="Remove receipt page 1 from Verbena Roasters Test").click()
        confirm = page.locator("dialog[open]").last
        expect(confirm.get_by_role("heading", name="Remove receipt?")).to_be_visible()
        confirm.get_by_role("button", name="Remove Receipt").click()
        expect(page.get_by_role("heading", name="Receipt PDF")).to_be_visible(timeout=10_000)

        # 5. Open Add Refund dialog -> upload return receipt -> mock scan banner + preview -> submit.
        page.get_by_role("button", name="Add Refund").click()
        rf_dlg = page.locator("dialog[open]")
        expect(rf_dlg).to_be_visible()
        rf_dlg.locator('input[type="file"]').set_input_files(str(ret_jpg))
        expect(rf_dlg.get_by_text("Mock mode:")).to_be_visible(timeout=10_000)
        expect(rf_dlg.locator("#refund-prop-amount")).to_have_value("21.58")
        expect(rf_dlg.locator("#refund-desc")).to_have_value("Partial refund")
        wait_for_img_loaded(page, "dialog[open] .refund-receipt-thumb")
        maybe_shot(page, shot_dir, "after-add-refund-scanned.png")

        rf_dlg.locator("#refund-desc").fill("Scanned Return")
        rf_dlg.get_by_role("button", name="Add Refund", exact=True).click()
        expect(rf_dlg).not_to_be_visible(timeout=10_000)

        # Refund card displays thumbnail and opens shared lightbox.
        scanned_card = page.locator(".refund-detail-card").filter(has_text="Scanned Return").first
        expect(scanned_card.locator(".refund-receipt-thumb")).to_be_visible(timeout=10_000)
        wait_for_img_loaded(page, ".refund-receipt-thumb")
        scanned_card.locator(".refund-receipt-thumb-btn").click()
        expect(page.locator("dialog[open] .detail-receipt-full-img")).to_be_visible(timeout=10_000)
        page.locator("dialog[open]").get_by_role("button", name="Done").click()

        # 6. Create another refund without receipt -> attach inline while open.
        page.get_by_role("button", name="Add Refund").click()
        rf_dlg2 = page.locator("dialog[open]")
        rf_dlg2.locator("#refund-prop-amount").fill("5.00")
        rf_dlg2.locator("#refund-desc").fill("Manual Credit")
        rf_dlg2.get_by_role("button", name="Add Refund", exact=True).click()
        expect(rf_dlg2).not_to_be_visible(timeout=10_000)

        manual_card = page.locator(".refund-detail-card").filter(has_text="Manual Credit").first
        expect(manual_card.get_by_text("Attach receipt")).to_be_visible()
        manual_card.locator('input[type="file"]').set_input_files(str(ref_inline_jpg))
        thumb = manual_card.locator(".refund-receipt-thumb")
        expect(thumb).to_be_visible(timeout=10_000)
        expect(thumb).to_have_js_property("complete", True)
        assert thumb.evaluate("el => el.naturalWidth > 0")
        maybe_shot(page, shot_dir, "after-refund-inline-attached.png")

        # 7. Settle group -> verify settled refund still allows adding/removing receipt.
        page.get_by_role("button", name="Back to Ledger").click()
        page.get_by_role("button", name="Record Payment").click()
        settle_dlg = page.locator("dialog[open]")
        expect(settle_dlg).to_be_visible()
        settle_dlg.get_by_role("button", name="Mark as Settled").click()
        expect(settle_dlg).not_to_be_visible(timeout=10_000)

        page.goto(expense_url, wait_until="networkidle")
        settled_card = page.locator(".refund-detail-card").filter(has_text="Manual Credit").first
        expect(settled_card.get_by_text("Settled")).to_be_visible(timeout=10_000)
        expect(settled_card.get_by_text("+ Add receipt")).to_be_visible()
        settled_card.locator('input[type="file"]').set_input_files(str(pdf1))
        expect(settled_card.get_by_role("link", name="Download PDF ↗")).to_be_visible(timeout=10_000)
        maybe_shot(page, shot_dir, "after-settled-refund-receipt.png")

        settled_card.get_by_role("button", name="Remove receipt page 1 from Manual Credit").click()
        rf_confirm = page.locator("dialog[open]").last
        expect(rf_confirm.get_by_role("heading", name="Remove refund receipt?")).to_be_visible()
        rf_confirm.get_by_role("button", name="Remove Receipt").click()
        expect(settled_card.locator(".refund-receipt-thumb")).to_have_count(0, timeout=10_000)
        expect(settled_card.get_by_role("link", name="Download PDF ↗")).to_be_visible()

        # 8. Mobile viewport check (390x844).
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mobile_page = mobile_ctx.new_page()
        attach_error_listeners(mobile_page, console_errors, page_errors)
        dev_login(mobile_page, base_url)
        mobile_page.goto(expense_url, wait_until="networkidle")
        expect(mobile_page.get_by_role("heading", name="Receipt PDF")).to_be_visible(timeout=10_000)
        expect(mobile_page.locator(".refund-detail-card").filter(has_text="Manual Credit").first).to_be_visible()
        assert mobile_page.evaluate("() => document.documentElement.scrollWidth <= window.innerWidth"), (
            "mobile horizontal overflow detected"
        )
        maybe_shot(mobile_page, shot_dir, "after-mobile-receipts.png")
        mobile_ctx.close()
        context.close()
        browser.close()

    assert not console_errors, f"console errors: {console_errors}"
    assert not page_errors, f"page errors: {page_errors}"
    print("PASS: test_post_creation_receipts_ui.py")


def main(argv: Sequence[str] | None = None) -> None:
    shot_dir = parse_screenshots_arg(argv)
    with run_server(
        temp_prefix="splitledger-e2e-post-receipts-",
        db_name="test.db",
        env_mode="test",
        extra_env=lambda base_url: {"PUBLIC_URL": base_url},
    ) as srv:
        run_tests(srv.base_url, shot_dir, srv.tmp_path)


def test_post_creation_receipts_ui() -> None:
    main([])


if __name__ == "__main__":
    main()
