#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for universal duplicate expense warnings."""

from __future__ import annotations

import datetime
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
    receipt_jpg = generate_receipt_jpeg(tmp_path / "target-dup-receipt.jpg")

    # Compute UTC today dynamically to match mockExtract's receipt date forever.
    today_utc = datetime.datetime.now(datetime.timezone.utc).date()
    today_iso = today_utc.isoformat()
    costco_existing_date = (today_utc - datetime.timedelta(days=4)).isoformat()
    costco_candidate_date = (today_utc - datetime.timedelta(days=3)).isoformat()
    long_merchant = "SupercalifragilisticexpialidociousMegaWholesaleClubOrderWithoutAnySpacesAtAll2026"

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # --- Desktop flow (1280x860) ---
        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # 1. Seed Costco, Target (UTC today to match mockExtract), and a long unbreakable merchant name.
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Costco Wholesale Run")
        dialog.locator("#add-exp-date").fill(costco_existing_date)
        dialog.locator("#add-exp-amount").fill("142.00")
        dialog.get_by_role("button", name="Add Expense").click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Costco Wholesale Run").first).to_be_visible()

        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Target Household Run")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("44.00")
        dialog.get_by_role("button", name="Add Expense").click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Target Household Run").first).to_be_visible()

        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill(long_merchant)
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("77.77")
        dialog.get_by_role("button", name="Add Expense").click()
        expect(dialog).to_be_hidden()

        # 2. Open Add Expense with matching Costco variant -> live polite banner + "Add Anyway".
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("COSTCO WHSE #0421")
        dialog.locator("#add-exp-date").fill(costco_candidate_date)
        dialog.locator("#add-exp-amount").fill("142.00")

        dup_alert = dialog.locator(".dup-warning-banner[role='status']")
        expect(dup_alert).to_be_visible(timeout=5_000)
        expect(dup_alert).to_contain_text("Possible duplicate expense")
        expect(dup_alert).to_contain_text("Costco Wholesale Run")
        expect(dup_alert).to_contain_text("$142.00")
        expect(dup_alert).to_contain_text("1 day apart")
        expect(dialog.get_by_role("button", name="Add Anyway")).to_be_visible()

        assert_no_horizontal_overflow(page, "desktop-add-expense-duplicate")
        maybe_shot(page, shot_dir, "desktop-add-expense-duplicate.png", full_page=False)

        # Editing amount clears warning and resets button label to "Add Expense".
        dialog.locator("#add-exp-amount").fill("142.01")
        expect(dup_alert).to_be_hidden(timeout=5_000)
        expect(dialog.get_by_role("button", name="Add Expense")).to_be_visible()

        # Restore matching amount -> warning returns -> clicking "Add Anyway" ONCE saves directly!
        dialog.locator("#add-exp-amount").fill("142.00")
        expect(dup_alert).to_be_visible(timeout=5_000)
        dialog.get_by_role("button", name="Add Anyway").click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="COSTCO WHSE #0421").first).to_be_visible()

        # 2b. Unrelated description with same amount 1 day apart triggers "Same amount, 1 day apart".
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Trader Joe's")
        dialog.locator("#add-exp-date").fill(costco_existing_date)
        dialog.locator("#add-exp-amount").fill("56.19")
        dialog.get_by_role("button", name="Add Expense").click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Trader Joe's").filter(has_text="$56.19").first).to_be_visible()

        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Groceries for dinner")
        dialog.locator("#add-exp-date").fill(costco_candidate_date)
        dialog.locator("#add-exp-amount").fill("56.19")

        unrelated_dup = dialog.locator(".dup-warning-banner[role='status']")
        expect(unrelated_dup).to_be_visible(timeout=5_000)
        expect(unrelated_dup).to_contain_text("Trader Joe's")
        expect(unrelated_dup).to_contain_text("$56.19")
        expect(unrelated_dup).to_contain_text("Same amount, 1 day apart")
        expect(unrelated_dup).not_to_contain_text("similar payee")
        expect(dialog.get_by_role("button", name="Add Anyway")).to_be_visible()
        dialog.get_by_role("button", name="Add Anyway").click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Groceries for dinner").filter(has_text="$56.19").first).to_be_visible()

        # 3. Verify Scan Receipt dialog detects matching Target ($44.00 on UTC today) and "Save Anyway" saves.
        page.get_by_role("button", name="Scan Receipt").click()
        sdialog = page.locator("dialog[open]")
        expect(sdialog).to_be_visible()
        sdialog.locator('input[type="checkbox"][name="allow_gemini"]').check()
        sdialog.locator('input[type="file"][name="receipt"]').set_input_files(str(receipt_jpg))
        wait_for_img_loaded(page, "dialog[open] img.receipt-preview-img")

        scan_dup_alert = sdialog.locator(".dup-warning-banner[role='status']")
        expect(scan_dup_alert).to_be_visible(timeout=5_000)
        expect(scan_dup_alert).to_contain_text("Target Household Run")
        expect(scan_dup_alert).to_contain_text("$44.00")
        expect(sdialog.get_by_role("button", name="Save Anyway")).to_be_visible()

        sdialog.locator(".modal-body").evaluate("(el) => { el.scrollTop = el.scrollHeight; }")
        assert_no_horizontal_overflow(page, "desktop-scan-receipt-duplicate")
        maybe_shot(page, shot_dir, "desktop-scan-receipt-duplicate.png", full_page=False)

        sdialog.get_by_role("button", name="Save Anyway").click()
        expect(sdialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Target").filter(has_text="$44.00").first).to_be_visible()

        desktop_ctx.close()

        # --- Mobile flow (390x844) ---
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)

        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mpage.get_by_role("button", name="Add Expense")).to_be_visible()

        mpage.get_by_role("button", name="Add Expense").click()
        mdialog = mpage.locator("dialog[open]")
        mdialog.locator("#add-exp-desc").fill("COSTCO WHSE #0421")
        mdialog.locator("#add-exp-date").fill(costco_candidate_date)
        mdialog.locator("#add-exp-amount").fill("142.00")

        mdup_alert = mdialog.locator(".dup-warning-banner[role='status']")
        expect(mdup_alert).to_be_visible(timeout=5_000)
        expect(mdialog.get_by_role("button", name="Add Anyway")).to_be_visible()

        mdialog.locator(".modal-body").evaluate("(el) => { el.scrollTop = el.scrollHeight; }")
        assert_no_horizontal_overflow(mpage, "mobile-add-expense-duplicate")
        body_overflow = mdialog.locator(".modal-body").evaluate(
            "(el) => ({ scrollWidth: el.scrollWidth, clientWidth: el.clientWidth })"
        )
        assert body_overflow["scrollWidth"] <= body_overflow["clientWidth"] + 1, (
            f"mobile modal-body overflow: {body_overflow}"
        )
        maybe_shot(mpage, shot_dir, "mobile-add-expense-duplicate.png", full_page=False)

        # Long unbreakable merchant string wraps cleanly with 0 horizontal overflow on mobile.
        mdialog.locator("#add-exp-desc").fill(long_merchant)
        mdialog.locator("#add-exp-date").fill(today_iso)
        mdialog.locator("#add-exp-amount").fill("77.77")
        expect(mdup_alert).to_contain_text(long_merchant, timeout=5_000)
        assert_no_horizontal_overflow(mpage, "mobile-long-merchant-duplicate")
        long_overflow = mdialog.locator(".modal-body").evaluate(
            "(el) => ({ scrollWidth: el.scrollWidth, clientWidth: el.clientWidth })"
        )
        assert long_overflow["scrollWidth"] <= long_overflow["clientWidth"] + 1, (
            f"mobile long merchant modal-body overflow: {long_overflow}"
        )

        mobile_ctx.close()

        # --- Dark mode verification (1280x860, prefers-color-scheme: dark) ---
        dark_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="dark")
        dpage = dark_ctx.new_page()
        attach_error_listeners(dpage, console_errors, page_errors)

        dpage.goto(base_url, wait_until="networkidle")
        dpage.get_by_role("button", name="Alex", exact=False).first.click()
        dpage.get_by_role("button", name="Add Expense").click()
        ddialog = dpage.locator("dialog[open]")
        ddialog.locator("#add-exp-desc").fill("COSTCO WHSE #0421")
        ddialog.locator("#add-exp-date").fill(costco_candidate_date)
        ddialog.locator("#add-exp-amount").fill("142.00")
        ddup = ddialog.locator(".dup-warning-banner[role='status']")
        expect(ddup).to_be_visible(timeout=5_000)
        assert_no_horizontal_overflow(dpage, "dark-add-expense-duplicate")
        dark_ctx.close()

        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing server binary at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-dup-") as tmp:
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
            print("OK: Universal duplicate warning Playwright E2E passed (desktop + mobile + dark).")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
