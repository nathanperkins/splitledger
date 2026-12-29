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

        # --- Desktop light: automatic Gemini/mock extraction with no opt-in checkbox ---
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

        expect(dialog.locator('input[type="checkbox"][name="allow_gemini"]')).to_have_count(0)
        expect(dialog.get_by_text("Parse receipt with Gemini")).to_have_count(0)
        expect(dialog.get_by_text("offline mock mode", exact=False)).to_be_visible()
        assert_no_horizontal_overflow(page, "desktop-receipt-optin-light")
        maybe_shot(page, shot_dir, "desktop-receipt-optin-light.png", full_page=False)

        dialog.get_by_role("button", name="Cancel").click()
        expect(dialog).to_be_hidden()

        # --- Desktop dark: automatic extraction saving Equal split WITH stored line items ---
        page.emulate_media(color_scheme="dark")
        page.get_by_role("button", name="Scan Receipt").click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()
        expect(dialog.locator('input[type="checkbox"][name="allow_gemini"]')).to_have_count(0)

        dialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(page, "dialog[open] img.receipt-preview-img")

        expect(dialog.locator(".badge").filter(has_text="mock")).to_be_visible()
        expect(dialog.get_by_role("group", name="Split mode").get_by_role("button", name="Equal")).to_have_attribute("aria-pressed", "true")
        expect(dialog.locator('input[name="payee"]')).to_have_value("Target")
        expect(dialog.locator('input[name="amount"]')).to_have_value("44.00")
        expect(dialog.get_by_text("Stored Line Items (2)")).to_be_visible()
        expect(dialog.locator('input[name="item_name_0"]')).to_have_value("Dish Soap")
        expect(dialog.locator('input[name="item_name_1"]')).to_have_value("Running Hat")

        # Verify inline Replace opt-in checkbox is removed too.
        expect(dialog.locator('input[type="checkbox"][name="allow_gemini_replace"]')).to_have_count(0)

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

        # --- Config fetch error context: never falsely claims offline mock mode when unverified ---
        err_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        epage = err_ctx.new_page()
        epage.route("**/api/receipts/config", lambda route: route.abort())
        epage.goto(base_url, wait_until="networkidle")
        epage.get_by_role("button", name="Alex", exact=False).first.click()
        with epage.expect_event("requestfailed", lambda r: "/api/receipts/config" in r.url):
            epage.get_by_role("button", name="Scan Receipt").click()
        edialog = epage.locator("dialog[open]")
        expect(edialog).to_be_visible()
        expect(edialog.locator('input[type="checkbox"][name="allow_gemini"]')).to_have_count(0)
        expect(edialog).not_to_contain_text("Offline mock mode:")
        err_ctx.close()

        # --- Graceful attach_only fallback context: warning shown once, fields empty, receipt preserved ---
        fb_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        fbpage = fb_ctx.new_page()
        attach_error_listeners(fbpage, console_errors, page_errors)
        fallback_msg = "Automatic receipt parsing failed — your receipt was saved and attached. Enter the details manually below."
        fbpage.route(
            "**/api/attachments/fb-1.jpg",
            lambda route: route.fulfill(
                status=200,
                content_type="image/jpeg",
                body=receipt_jpg.read_bytes(),
            ),
        )
        fbpage.route(
            "**/api/groups/*/receipts/scan",
            lambda route: route.fulfill(
                status=201,
                content_type="application/json",
                body=(
                    '{"attachment_id":"fb-1.jpg","receipt_uri":"local://fb-1.jpg",'
                    '"preview_url":"/api/attachments/fb-1.jpg","content_type":"image/jpeg","size_bytes":123,'
                    '"merchant":"","suggested_payee":"","suggested_description":"","date":"",'
                    '"icon":"","suggested_category":"","suggested_tags":[],"items":[],'
                    '"tax_minor":0,"tip_minor":0,"total_minor":0,"parser_mode":"attach_only",'
                    f'"warnings":["{fallback_msg}"]}}'
                ),
            ),
        )
        fbpage.goto(base_url, wait_until="networkidle")
        fbpage.get_by_role("button", name="Alex", exact=False).first.click()
        fbpage.get_by_role("button", name="Scan Receipt").click()
        fbdialog = fbpage.locator("dialog[open]")
        expect(fbdialog).to_be_visible()
        fbdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        fb_banner = fbdialog.locator(".alert-warn").filter(has_text="Photo attached:")
        expect(fb_banner).to_be_visible()
        expect(fb_banner).to_contain_text(fallback_msg)
        # Ensure fallback warning is NOT duplicated by extraWarnings.
        expect(fbdialog.locator(".alert-warn").filter(has_text=fallback_msg)).to_have_count(1)
        expect(fbdialog.locator(".badge").filter(has_text="attach_only")).to_be_visible()
        expect(fbdialog.locator('input[name="payee"]')).to_have_value("")
        expect(fbdialog.locator('input[name="amount"]')).to_have_value("")
        expect(fbdialog.get_by_text("Stored Line Items (0)")).to_be_visible()
        fbdialog.get_by_role("button", name="Cancel").click()
        fb_confirm = fbpage.locator("dialog[open]").last
        expect(fb_confirm.get_by_role("button", name="Discard receipt")).to_be_visible()
        fb_confirm.get_by_role("button", name="Discard receipt").click()
        expect(fbdialog).to_be_hidden()
        fb_ctx.close()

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

        # --- Discounted non-itemized expense: capped default refund hint & over-refund validation ---
        cap_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
        cpage = cap_ctx.new_page()
        attach_error_listeners(cpage, console_errors, page_errors)
        cpage.goto(base_url, wait_until="networkidle")
        cpage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(cpage.get_by_role("button", name="Scan Receipt")).to_be_visible()

        # Seed a $44.00 equal-split expense ($40 items + $4 tax) with a $6.00 prior refund -> $38.00 refundable.
        created = cpage.evaluate(
            """async () => {
                const gResp = await fetch('/api/groups');
                const gData = await gResp.json();
                const list = gData.groups ?? gData;
                const g = list.find(x => x.name && x.name.includes('Household')) ?? list[0];
                const dResp = await fetch(`/api/groups/${g.id}`);
                const gDetail = await dResp.json();
                const memberIds = gDetail.members.map(m => m.id);
                const alex = gDetail.members.find(m => m.name === 'Alex');
                const resp = await fetch(`/api/groups/${g.id}/expenses`, {
                    method: 'POST',
                    headers: {'Content-Type': 'application/json'},
                    body: JSON.stringify({
                        payee: 'Target',
                        description: 'Coupon Receipt Cap Test',
                        expense_date: '2026-12-20',
                        amount_minor: 4400,
                        paid_by_user_id: alex.id,
                        split_mode: 'equal',
                        participants: memberIds,
                        tax_minor: 400,
                        items: [
                            {name: 'Dish Soap', amount_minor: 1000, quantity: 1},
                            {name: 'Running Hat', amount_minor: 3000, quantity: 1},
                        ],
                    }),
                });
                const body = await resp.json();
                if (resp.status !== 201) {
                    return {status: resp.status, body};
                }
                const rResp = await fetch(`/api/groups/${g.id}/expenses/${body.id}/refunds`, {
                    method: 'POST',
                    headers: {'Content-Type': 'application/json'},
                    body: JSON.stringify({
                        description: 'Store coupon adjustment',
                        refund_date: '2026-12-20',
                        mode: 'proportional',
                        status: 'confirmed',
                        amount_minor: 600,
                    }),
                });
                if (rResp.status !== 201) {
                    return {status: rResp.status, body: await rResp.json()};
                }
                return {status: resp.status, body};
            }"""
        )
        assert created["status"] == 201, f"Failed to seed capped expense fixture: {created}"

        cpage.reload(wait_until="networkidle")
        cap_card = cpage.locator(".ledger-card").filter(has_text="Coupon Receipt Cap Test").first
        expect(cap_card).to_be_visible()
        cap_card.locator("button.card-click").click()

        cpage.get_by_role("button", name="Add Refund").click()
        cdialog = cpage.locator("dialog[open]")
        expect(cdialog).to_be_visible()

        # Single item ($10 + $1 tax = $11.00) stays uncapped with no cap hint.
        cdialog.get_by_label("Dish Soap", exact=False).check()
        expect(cdialog.locator("#refund-items-amount")).to_have_value("11.00")
        expect(cdialog.get_by_text("Capped at remaining refundable amount")).to_have_count(0)

        # Selecting both items (raw $44.00) caps default at $38.00 and shows inline cap hint.
        cdialog.get_by_label("Running Hat", exact=False).check()
        expect(cdialog.locator("#refund-items-amount")).to_have_value("38.00")
        expect(cdialog).to_contain_text(
            "Capped at remaining refundable amount ($38.00) because of discount/prior refunds."
        )
        assert_no_horizontal_overflow(cpage, "desktop-refund-cap-hint")
        maybe_shot(cpage, shot_dir, "desktop-refund-cap-hint.png", full_page=False)

        # Manually entering $44.00 shows clear validation error and blocks submission.
        cdialog.locator("#refund-items-amount").fill("44.00")
        expect(cdialog).to_contain_text(
            "Refund amount ($44.00) exceeds remaining refundable balance ($38.00)."
        )
        cdialog.get_by_role("button", name="Add Refund", exact=True).click()
        expect(cdialog.get_by_role("alert")).to_contain_text(
            "exceeds remaining refundable balance ($38.00)"
        )
        assert_no_horizontal_overflow(cpage, "desktop-refund-cap-error")
        maybe_shot(cpage, shot_dir, "desktop-refund-cap-error.png", full_page=False)

        # Clicking Reset restores the capped $38.00 default and submits cleanly.
        cdialog.get_by_role("button", name="Reset to $38.00").click()
        expect(cdialog.locator("#refund-items-amount")).to_have_value("38.00")
        cdialog.get_by_role("button", name="Add Refund", exact=True).click()
        expect(cdialog).to_be_hidden()
        expect(cpage.get_by_text("Linked Refunds (2)")).to_be_visible()
        expect(cpage.locator(".detail-card")).to_contain_text("$38.00")

        cap_ctx.close()

        # --- Personal split mode: scan & replace receipt preserves items[], tax_minor, tip_minor, categories, and validation ---
        personal_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
        ppage = personal_ctx.new_page()
        attach_error_listeners(ppage, console_errors, page_errors)
        ppage.goto(base_url, wait_until="networkidle")
        ppage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(ppage.get_by_role("button", name="Scan Receipt")).to_be_visible()

        bal_banner = ppage.locator(".balance-amount").first
        expect(bal_banner).to_be_visible()
        initial_balance = bal_banner.inner_text().strip()

        ppage.get_by_role("button", name="Scan Receipt").click()
        pdialog = ppage.locator("dialog[open]")
        expect(pdialog).to_be_visible()
        pdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(ppage, "dialog[open] img.receipt-preview-img")

        pdialog.get_by_role("group", name="Split mode").get_by_role("button", name="Personal").click()
        expect(pdialog.get_by_text("Stored Line Items (2)")).to_be_visible()
        expect(pdialog.get_by_label("Category for Dish Soap")).to_be_visible()
        expect(pdialog.locator(".mixed-category-summary")).to_contain_text("2 categories:")

        # Validation: items + tax + tip != total is enforced in personal mode.
        pdialog.locator('input[name="payee"]').fill("Solo Market")
        pdialog.locator('input[name="description"]').fill("Receipt Personal Test")
        pdialog.locator('input[name="amount"]').fill("45.00")
        pdialog.get_by_role("button", name="Save Expense ($45.00)").click()
        expect(pdialog.get_by_role("alert")).to_contain_text(
            "Line items + tax + tip ($44.00) must match total amount ($45.00)."
        )

        # Adding $1.00 tip balances $40 items + $4 tax + $1 tip = $45.00.
        pdialog.locator('input[name="tip"]').fill("1.00")
        assert_no_horizontal_overflow(ppage, "desktop-receipt-personal-light")
        maybe_shot(ppage, shot_dir, "desktop-receipt-personal-light.png", full_page=False)

        pdialog.get_by_role("button", name="Save Expense ($45.00)").click()
        expect(pdialog).to_be_hidden()
        expect(bal_banner).to_have_text(initial_balance)

        pcard = ppage.locator(".ledger-card").filter(has_text="Receipt Personal Test").first
        expect(pcard).to_be_visible()
        pcard.locator("button.card-click").click()
        expect(ppage.get_by_text("Personal · No balance impact")).to_be_visible()
        ptable = ppage.locator(".itemized-table")
        expect(ptable).to_be_visible()
        expect(ptable).to_contain_text("Dish Soap")
        expect(ptable).to_contain_text("Running Hat")
        expect(ptable).to_contain_text("Personal ($0.00 balance impact)")
        expect(ptable).to_contain_text("Tax (on receipt)")
        expect(ptable).to_contain_text("Tip (on receipt)")

        # Return to ledger and test Replace in personal mode preserves items, tax, and tip.
        ppage.get_by_role("button", name="← Back to Ledger").click()
        ppage.get_by_role("button", name="Scan Receipt").click()
        rdialog = ppage.locator("dialog[open]")
        expect(rdialog).to_be_visible()
        rdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(ppage, "dialog[open] img.receipt-preview-img")

        rdialog.get_by_role("group", name="Split mode").get_by_role("button", name="Personal").click()
        rdialog.locator('input[name="payee"]').fill("Solo Market")
        rdialog.locator('input[name="description"]').fill("Receipt Personal Replaced")
        rdialog.locator('input[name="tip"]').fill("1.00")
        rdialog.locator('input[name="amount"]').fill("45.00")

        dup_banner = rdialog.locator(".dup-warning-banner")
        expect(dup_banner).to_be_visible()
        dup_banner.get_by_role("button", name="Replace", exact=False).click()
        confirm_panel = rdialog.locator(".replace-confirm-panel")
        expect(confirm_panel).to_be_visible()
        confirm_panel.get_by_role("button", name="Confirm Replace").click()
        expect(rdialog).to_be_hidden()
        expect(bal_banner).to_have_text(initial_balance)

        replaced_card = ppage.locator(".ledger-card").filter(has_text="Receipt Personal Replaced").first
        expect(replaced_card).to_be_visible()
        replaced_card.locator("button.card-click").click()
        expect(ppage.get_by_text("Personal · No balance impact")).to_be_visible()
        rtable = ppage.locator(".itemized-table")
        expect(rtable).to_be_visible()
        expect(rtable).to_contain_text("Dish Soap")
        expect(rtable).to_contain_text("Running Hat")
        expect(rtable).to_contain_text("Tax (on receipt)")
        expect(rtable).to_contain_text("Tip (on receipt)")

        personal_ctx.close()
        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing server binary at {BINARY}; run `task build` first.")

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
