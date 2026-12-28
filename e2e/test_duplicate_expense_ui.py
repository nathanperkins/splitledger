#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Duplicate Expense action (#346)."""

from __future__ import annotations

import datetime
import json
import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.parse
import urllib.request

from PIL import Image, ImageDraw
from playwright.sync_api import Page, Route, expect, sync_playwright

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
        (46, 168, "1  DISH SOAP                 $10.00", (30, 27, 24)),
        (46, 206, "1  RUNNING HAT               $30.00", (30, 27, 24)),
        (46, 334, "SALES TAX                     $4.00", (60, 54, 48)),
        (46, 452, "TOTAL                        $44.00", (21, 94, 77)),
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
    receipt_jpg = generate_receipt_jpeg(tmp_path / "target-dup-src.jpg")

    today_utc = datetime.datetime.now(datetime.timezone.utc).date()
    today_iso = today_utc.isoformat()
    older_iso = (today_utc - datetime.timedelta(days=14)).isoformat()

    with sync_playwright() as p:
        browser = p.chromium.launch()

        desktop_ctx = browser.new_context(
            viewport={"width": 1280, "height": 860},
            timezone_id="UTC",
            color_scheme="light",
        )
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        fx_requested_dates: list[str] = []

        def handle_fx_rate(route: Route) -> None:
            parsed = urllib.parse.urlparse(route.request.url)
            qs = urllib.parse.parse_qs(parsed.query)
            base = (qs.get("base") or ["JPY"])[0].upper()
            quote = (qs.get("quote") or ["USD"])[0].upper()
            req_date = (qs.get("date") or [today_iso])[0]
            fx_requested_dates.append(req_date)
            route.fulfill(
                status=200,
                content_type="application/json",
                body=json.dumps(
                    {
                        "base": base,
                        "quote": quote,
                        "requested_date": req_date,
                        "effective_date": req_date,
                        "rate": "0.006500",
                        "source": "frankfurter_v2",
                    }
                ),
            )

        suggest_tags_requests: list[str] = []

        def handle_suggest_tags(route: Route) -> None:
            # Return adversarial suggestion values and track requests to verify
            # Duplicate mode skips auto-suggest entirely.
            suggest_tags_requests.append(route.request.url)
            route.fulfill(
                status=200,
                content_type="application/json",
                body=json.dumps(
                    {
                        "category": "Other",
                        "tags": ["wrong-auto-tag"],
                    }
                ),
            )

        page.route("**/api/fx/rate*", handle_fx_rate)
        page.route("**/api/groups/*/tags/suggest*", handle_suggest_tags)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # ------------------------------------------------------------------
        # 1. Seed a shared expense paid by Sam with custom icon, tags,
        #    metadata, custom percent split, comment, recurring rule, and refund.
        # ------------------------------------------------------------------
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-payee").fill("Costco Wholesale")
        dialog.locator("#add-exp-desc").fill("Monthly bulk stock-up")
        dialog.locator("#add-exp-date").fill(older_iso)
        dialog.locator("#add-exp-amount").fill("142.00")
        dialog.locator("#add-exp-paid-by").select_option(label="Sam")
        dialog.locator("#add-exp-category").select_option(label="Groceries")
        dialog.get_by_role("button", name="More options").click()
        dialog.locator("#add-exp-icon").fill("🛒")
        dialog.locator("#add-exp-tags").fill("bulk, household")
        dialog.get_by_label("Override group default split", exact=False).check()
        dialog.get_by_role("button", name="Percent (%)", exact=True).click()
        pct_inputs = dialog.locator("input[id^='add-exp-split-pct-']")
        expect(pct_inputs).to_have_count(2)
        pct_inputs.nth(0).fill("70")
        pct_inputs.nth(1).fill("30")
        dialog.locator("#add-exp-comment").fill("Original receipt note")
        dialog.get_by_role("button", name="+ Add pair").click()
        dialog.get_by_label("Metadata key 1").fill("warehouse")
        dialog.get_by_label("Metadata value 1").fill("421")
        dialog.locator("#add-exp-repeat-monthly").check()
        dialog.get_by_role("button", name="Add Expense", exact=True).click()
        expect(dialog).to_be_hidden()

        # Open original expense and add a linked refund.
        orig_card = page.locator(".ledger-card").filter(has_text="Monthly bulk stock-up").first
        expect(orig_card).to_be_visible()
        orig_card.get_by_role("button").first.click()
        expect(page.get_by_role("button", name="Duplicate")).to_be_visible()
        orig_url = page.url

        # Quick Edit smoke check covering the extracted shared buildSavedSplitDraft helper.
        page.get_by_role("button", name="Edit", exact=True).click()
        edit_pcts = page.locator("input[id^='edit-split-pct-']")
        expect(edit_pcts).to_have_count(2)
        expect(edit_pcts.nth(0)).to_have_value("70")
        expect(edit_pcts.nth(1)).to_have_value("30")
        page.locator(".edit-panel").get_by_role("button", name="Cancel", exact=True).click()
        expect(page.locator(".edit-panel")).to_have_count(0)

        page.get_by_role("button", name="Add Refund").click()
        rdlg = page.locator("dialog[open]")
        rdlg.get_by_role("button", name="Add Refund", exact=True).click()
        expect(rdlg).to_be_hidden()
        expect(page.locator("#linked-refunds-heading")).to_be_visible()

        # Click Duplicate on the original expense and verify auto-suggest never fires.
        suggest_tags_requests.clear()
        page.get_by_role("button", name="Duplicate").click()
        dup_dlg = page.locator("dialog[open]")
        expect(dup_dlg).to_be_visible()
        expect(dup_dlg.locator(".modal-title")).to_have_text("Duplicate Expense")

        # Verify pre-filled fields before opening More options.
        expect(dup_dlg.locator("#add-exp-payee")).to_have_value("Costco Wholesale")
        expect(dup_dlg.locator("#add-exp-desc")).to_have_value("Monthly bulk stock-up")
        expect(dup_dlg.locator("#add-exp-date")).to_have_value(today_iso)
        expect(dup_dlg.locator("#add-exp-amount")).to_have_value("142.00")
        expect(dup_dlg.locator("#add-exp-paid-by option:checked")).to_have_text("Sam")
        expect(dup_dlg.locator("#add-exp-category")).to_have_value("Groceries")

        # Also wait past the 250ms debounce and confirm zero suggest_tags requests occurred.
        page.wait_for_timeout(400)
        assert not suggest_tags_requests, f"Expected no auto-suggest calls in Duplicate mode, got {suggest_tags_requests}"
        dup_dlg.get_by_role("button", name="More options").click()
        expect(dup_dlg.locator("#add-exp-icon")).to_have_value("🛒")
        expect(dup_dlg.locator("#add-exp-tags")).to_have_value("bulk, household")
        expect(dup_dlg.get_by_label("Metadata key 1")).to_have_value("warehouse")
        expect(dup_dlg.get_by_label("Metadata value 1")).to_have_value("421")
        expect(dup_dlg.locator("#add-exp-comment")).to_have_value("")
        expect(dup_dlg.locator("#add-exp-repeat-monthly")).not_to_be_checked()
        expect(dup_dlg.locator("input[id^='add-exp-split-pct-']").nth(0)).to_have_value("70")
        expect(dup_dlg.locator("input[id^='add-exp-split-pct-']").nth(1)).to_have_value("30")
        assert_no_horizontal_overflow(page, "desktop-duplicate-expense-dialog")
        maybe_shot(page, shot_dir, "desktop-duplicate-expense-dialog.png")

        # Closing unchanged duplicate must NOT create a new expense or prompt discard.
        dup_dlg.get_by_role("button", name="Cancel").click()
        expect(dup_dlg).to_be_hidden()
        assert page.url == orig_url

        # Re-open Duplicate, edit amount, and submit.
        page.get_by_role("button", name="Duplicate").click()
        dup_dlg = page.locator("dialog[open]")
        dup_dlg.locator("#add-exp-amount").fill("155.00")
        dup_dlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(dup_dlg).to_be_hidden()

        # Verify navigation landed on a separate new expense with copied fields and stripped attachments.
        expect(page).not_to_have_url(orig_url)
        body = page.locator(".detail-card")
        expect(body).to_contain_text("$155.00")
        expect(body).to_contain_text("Sam paid")
        expect(body).to_contain_text("percent")
        expect(body).to_contain_text("#bulk")
        expect(body).to_contain_text("#household")
        expect(body).to_contain_text("warehouse")
        expect(body).to_contain_text("421")
        expect(body).not_to_contain_text("Original receipt note")
        expect(body).not_to_contain_text("Recurring:")
        expect(page.locator("#linked-refunds-heading")).to_have_count(0)
        expect(page.locator("#detail-receipt-heading")).to_have_count(0)

        # Duplicate detection still fires on submit when duplicating a same-day expense unchanged.
        page.get_by_role("button", name="Duplicate").click()
        dup_same_day = page.locator("dialog[open]")
        expect(dup_same_day.locator(".dup-warning-banner[role='status']")).to_be_visible(timeout=5_000)
        expect(dup_same_day.get_by_role("button", name="Add Anyway")).to_be_visible()
        dup_same_day.get_by_role("button", name="Cancel").click()
        expect(dup_same_day).to_be_hidden()

        # Go back to Ledger and confirm both original (untouched) and duplicate exist.
        page.get_by_role("button", name="Back", exact=False).first.click()
        costco_expense_cards = (
            page.locator(".ledger-card")
            .filter(has_text="Monthly bulk stock-up")
            .filter(has_not_text="Linked refund")
        )
        expect(costco_expense_cards).to_have_count(2)
        expect(costco_expense_cards.filter(has_text="$142.00")).to_have_count(1)
        expect(costco_expense_cards.filter(has_text="$155.00")).to_have_count(1)

        # Verify original expense still has its comment, refund, and recurring link.
        page.locator(".ledger-card").filter(has_text="Monthly bulk stock-up").filter(has_text="$142.00").get_by_role("button").first.click()
        expect(page.locator(".detail-card")).to_contain_text("Original receipt note")
        expect(page.locator(".detail-card")).to_contain_text("Recurring:")
        expect(page.locator("#linked-refunds-heading")).to_be_visible()
        page.get_by_role("button", name="Back", exact=False).first.click()

        # ------------------------------------------------------------------
        # 2. Itemized receipt expense (with negative proportional coupon)
        #    and receipt-backed duplicate strips receipt photo.
        # ------------------------------------------------------------------
        page.get_by_role("button", name="Add Expense").click()
        idlg = page.locator("dialog[open]")
        idlg.locator("#add-exp-payee").fill("Whole Foods")
        idlg.locator("#add-exp-desc").fill("Weekly itemized shop")
        idlg.locator("#add-exp-date").fill(older_iso)
        idlg.locator("#add-exp-paid-by").select_option(label="Sam")
        idlg.get_by_role("button", name="More options").click()
        idlg.get_by_label("Override group default split", exact=False).check()
        idlg.get_by_role("button", name="Itemized", exact=True).click()
        idlg.get_by_placeholder("Item name").first.fill("Organic Milk")
        idlg.get_by_label("Organic Milk line total (USD)").fill("20.00")
        idlg.get_by_role("button", name="+ Add Discount / Fee").click()
        idlg.get_by_placeholder("Item name").nth(1).fill("Member Coupon")
        idlg.get_by_label("Member Coupon line total (USD)").fill("-5.00")
        idlg.locator("#add-exp-split-tax").fill("1.50")
        idlg.locator("#add-exp-split-tip").fill("2.00")
        expect(idlg.locator("#add-exp-amount")).to_have_value("18.50")
        idlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(idlg).to_be_hidden()

        item_card = page.locator(".ledger-card").filter(has_text="Weekly itemized shop").first
        item_card.get_by_role("button").first.click()
        item_orig_url = page.url
        page.get_by_role("button", name="Duplicate").click()
        idup = page.locator("dialog[open]")
        # More options auto-expands for itemized expenses so line items are immediately editable.
        expect(idup.locator("#add-exp-more-options")).to_be_visible()
        expect(idup.locator("#add-exp-date")).to_have_value(today_iso)
        expect(idup.locator("#add-exp-amount")).to_have_value("18.50")
        expect(idup.get_by_label("Organic Milk line total (USD)")).to_have_value("20.00")
        expect(idup.get_by_label("Member Coupon line total (USD)")).to_have_value("-5.00")
        expect(idup.locator("#add-exp-split-tax")).to_have_value("1.50")
        expect(idup.locator("#add-exp-split-tip")).to_have_value("2.00")
        idup.get_by_role("button", name="Add Expense", exact=True).click()
        expect(idup).to_be_hidden()
        expect(page).not_to_have_url(item_orig_url)
        expect(page.locator(".detail-card")).to_contain_text("Member Coupon")
        expect(page.locator(".detail-card")).to_contain_text("$18.50")
        page.get_by_role("button", name="Back", exact=False).first.click()

        # Receipt photo stripping check via Scan Receipt.
        page.get_by_role("button", name="Scan Receipt").click()
        sdialog = page.locator("dialog[open]")
        sdialog.locator('input[type="checkbox"][name="allow_gemini"]').check()
        sdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(page, "dialog[open] img.receipt-preview-img")
        sdialog.get_by_role("button", name="Save Expense", exact=False).click()
        expect(sdialog).to_be_hidden()
        rcard = page.locator(".ledger-card").filter(has_text="Target").filter(has_text="$44.00").first
        rcard.get_by_role("button").first.click()
        expect(page.locator("#detail-receipt-heading")).to_be_visible()
        page.get_by_role("button", name="Duplicate").click()
        rdup = page.locator("dialog[open]")
        rdup.locator("#add-exp-desc").fill("Target repeat run")
        add_anyway_btn = rdup.get_by_role("button", name="Add Anyway")
        expect(add_anyway_btn).to_be_visible(timeout=5_000)
        add_anyway_btn.click()
        expect(rdup).to_be_hidden()
        expect(page.locator("#detail-receipt-heading")).to_have_count(0)
        page.get_by_role("button", name="Back", exact=False).first.click()

        # ------------------------------------------------------------------
        # 3. Duplicate -> Replace preserves target's icon & tags when the
        #    source duplicate had blank icon/tags (Bug #2 regression),
        #    and soft-deleted expenses hide the Duplicate button.
        # ------------------------------------------------------------------
        page.get_by_role("button", name="Add Expense").click()
        target_dlg = page.locator("dialog[open]")
        target_dlg.locator("#add-exp-payee").fill("Blue Bottle")
        target_dlg.locator("#add-exp-desc").fill("Morning coffee")
        target_dlg.locator("#add-exp-date").fill(today_iso)
        target_dlg.locator("#add-exp-amount").fill("8.50")
        target_dlg.get_by_role("button", name="More options").click()
        target_dlg.locator("#add-exp-icon").fill("☕")
        target_dlg.locator("#add-exp-tags").fill("caffeine")
        target_dlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(target_dlg).to_be_hidden()

        page.get_by_role("button", name="Add Expense").click()
        src_dlg = page.locator("dialog[open]")
        src_dlg.locator("#add-exp-payee").fill("Blue Bottle")
        src_dlg.locator("#add-exp-desc").fill("Morning coffee")
        src_dlg.locator("#add-exp-date").fill(older_iso)
        src_dlg.locator("#add-exp-amount").fill("8.50")
        src_dlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(src_dlg).to_be_hidden()

        # Duplicate older blank-icon/blank-tags source -> Replace today's Blue Bottle target.
        src_card = page.locator(".ledger-card").filter(has_text="Blue Bottle").filter(has_text="$8.50").last
        src_card.get_by_role("button").first.click()
        suggest_tags_requests.clear()
        page.get_by_role("button", name="Duplicate").click()
        rpl_dlg = page.locator("dialog[open]")
        banner = rpl_dlg.locator(".dup-warning-banner[role='status']")
        expect(banner).to_be_visible(timeout=5_000)
        assert not suggest_tags_requests, f"Expected no auto-suggest calls for blank-field duplicate, got {suggest_tags_requests}"
        banner.get_by_role("button", name="Replace", exact=False).click()
        confirm_panel = rpl_dlg.locator(".replace-confirm-panel")
        expect(confirm_panel).to_be_visible()
        confirm_panel.get_by_role("button", name="Confirm Replace").click()
        expect(rpl_dlg).to_be_hidden()
        expect(page.locator(".detail-card")).to_contain_text("☕")
        expect(page.locator(".detail-card")).to_contain_text("#caffeine")
        page.get_by_role("button", name="Back", exact=False).first.click()

        # Soft-delete the older Blue Bottle source expense and verify Duplicate is hidden.
        src_card = page.locator(".ledger-card").filter(has_text="Blue Bottle").filter(has_text="$8.50").last
        src_card.get_by_role("button").first.click()
        page.get_by_role("button", name="Delete", exact=True).click()
        del_dlg = page.locator("dialog[open]")
        del_dlg.get_by_role("button", name="Delete Expense", exact=True).click()
        expect(del_dlg).to_be_hidden()
        expect(page.get_by_role("button", name="Restore", exact=True)).to_be_visible()
        expect(page.get_by_role("button", name="Duplicate")).to_have_count(0)
        page.get_by_role("button", name="Back", exact=False).first.click()

        # ------------------------------------------------------------------
        # 4. Foreign-currency (JPY) duplicate keeps currency/amount and
        #    fetches today's fresh FX rate instead of copying stale manual rate.
        # ------------------------------------------------------------------
        fx_requested_dates.clear()
        page.get_by_role("button", name="Add Expense").click()
        fdlg = page.locator("dialog[open]")
        fdlg.locator("#add-exp-payee").fill("Ichiran Ramen")
        fdlg.locator("#add-exp-desc").fill("Tokyo dinner")
        fdlg.locator("#add-exp-date").fill(older_iso)
        fdlg.get_by_role("button", name="More options").click()
        fdlg.locator("#add-exp-currency").select_option(value="JPY")
        fdlg.locator("#add-exp-amount").fill("5000")
        fdlg.locator("#add-exp-fx-manual-rate").fill("0.007100")
        fdlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(fdlg).to_be_hidden()

        fx_requested_dates.clear()
        fx_card = page.locator(".ledger-card").filter(has_text="Ichiran Ramen").first
        expect(fx_card).to_be_visible()
        fx_card.get_by_role("button").first.click()
        page.get_by_role("button", name="Duplicate").click()
        fx_dup = page.locator("dialog[open]")
        expect(fx_dup.locator("#add-exp-date")).to_have_value(today_iso)
        expect(fx_dup.locator("#add-exp-amount")).to_have_value("5000")
        expect(fx_dup.locator("#add-exp-fx-manual-rate")).to_have_value("")
        expect(fx_dup.locator(".fx-panel")).to_contain_text("0.006500", timeout=5_000)
        assert today_iso in fx_requested_dates, f"Expected FX lookup for {today_iso}, got {fx_requested_dates}"
        assert older_iso not in fx_requested_dates, f"Must not fetch stale FX date {older_iso}: {fx_requested_dates}"
        fx_dup.get_by_role("button", name="More options").click()
        expect(fx_dup.locator("#add-exp-currency")).to_have_value("JPY")
        fx_dup.get_by_role("button", name="Cancel").click()
        expect(fx_dup).to_be_hidden()

        # ------------------------------------------------------------------
        # 5. Mobile (390x844) layout check for Duplicate button on detail view.
        # ------------------------------------------------------------------
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844}, timezone_id="UTC")
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)
        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mpage.get_by_role("button", name="Add Expense")).to_be_visible()
        mpage.locator(".ledger-card").filter(has_text="Monthly bulk stock-up").first.get_by_role("button").first.click()
        expect(mpage.get_by_role("button", name="Duplicate")).to_be_visible()
        assert_no_horizontal_overflow(mpage, "mobile-item-detail-duplicate-btn")
        maybe_shot(mpage, shot_dir, "mobile-item-detail-duplicate-btn.png")

        mobile_ctx.close()
        desktop_ctx.close()
        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Binary not found at {BINARY}. Run `task build` first.")

    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-dup-expense-e2e-") as td:
        tmp_path = pathlib.Path(td)
        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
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
            print("PASS: test_duplicate_expense_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
