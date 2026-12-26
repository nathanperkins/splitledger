#!/usr/bin/env python3
"""Tier 2 Playwright E2E test for multi-pair metadata in statement import drafts."""

from __future__ import annotations

import datetime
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


def wait_for_animations(page: Page, selector: str) -> None:
    page.wait_for_function(
        """(sel) => {
            const el = document.querySelector(sel);
            if (!el) return false;
            return el.getAnimations({ subtree: true }).every((a) => a.playState !== 'running');
        }""",
        arg=selector,
        timeout=5_000,
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    today = datetime.datetime.now(datetime.timezone.utc).date()
    today_iso = today.isoformat()
    coffee_date = (today - datetime.timedelta(days=1)).isoformat()

    with sync_playwright() as p:
        browser = p.chromium.launch()
        ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
        page = ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # 1. Seed an existing expense with metadata so ImportView has real group autocomplete keys
        #    and a duplicate replacement target.
        page.get_by_role("button", name="Add Expense").click()
        dlg = page.locator("dialog[open]")
        dlg.locator("#add-exp-payee").fill("Costco Wholesale")
        dlg.locator("#add-exp-desc").fill("Bulk run")
        dlg.locator("#add-exp-date").fill(today_iso)
        dlg.locator("#add-exp-amount").fill("120.00")
        dlg.get_by_role("button", name="More options").click()
        dlg.get_by_role("button", name="+ Add pair").click()
        dlg.get_by_label("Metadata key 1").fill("receipt_ref")
        dlg.get_by_label("Metadata value 1").fill("ORIG-REF")
        dlg.get_by_role("button", name="+ Add pair").click()
        dlg.get_by_label("Metadata key 2").fill("store")
        dlg.get_by_label("Metadata value 2").fill("SF #144")
        dlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(dlg).to_be_hidden()

        # 2. Switch to Import tab and upload a CSV containing a duplicate and a new expense.
        page.get_by_role("tab", name="Import").click()
        csv_content = "\n".join(
            [
                "Date,Description,Amount",
                f"{today_iso},COSTCO WHSE #0421,-120.00",
                f"{coffee_date},BLUE BOTTLE HAYES,-14.75",
            ]
        )
        file_input = page.locator('input[type="file"][name="statement"]')
        file_input.set_input_files(
            {
                "name": "meta-draft.csv",
                "mimeType": "text/csv",
                "buffer": csv_content.encode("utf-8"),
            }
        )
        expect(page.locator(".import-review-card")).to_be_visible()

        # Locate the two editable row cards.
        bb_row = page.locator(".import-row-card").filter(has_text="BLUE BOTTLE HAYES").first
        costco_row = page.locator(".import-row-card").filter(has_text="COSTCO WHSE #0421").first
        expect(bb_row).to_be_visible()
        expect(costco_row).to_be_visible()

        # Verify datalist pulls existing group metadata keys from GET /api/groups/{groupId}/suggestions.
        bb_datalist_vals = bb_row.locator("datalist option").evaluate_all(
            "els => els.map(e => e.getAttribute('value'))"
        )
        assert "receipt_ref" in bb_datalist_vals, f"Expected receipt_ref in datalist, got {bb_datalist_vals}"
        assert "store" in bb_datalist_vals, f"Expected store in datalist, got {bb_datalist_vals}"

        # 3. Add 3 metadata pairs on Blue Bottle, check duplicate-key validation, edit & remove one.
        bb_row.get_by_role("button", name="Add metadata key order_id").click()
        bb_row.get_by_label("Metadata value 1").fill("BB-100")

        bb_row.get_by_role("button", name="Add metadata key store").click()
        bb_row.get_by_label("Metadata value 2").fill("Hayes Valley")

        bb_row.get_by_role("button", name="+ Add pair").click()
        bb_row.get_by_label("Metadata key 3").fill("order_id")
        bb_row.get_by_label("Metadata value 3").fill("DUP")
        expect(bb_row.locator(".metadata-error")).to_contain_text('Duplicate metadata key "order_id"')
        expect(bb_row.locator(".metadata-count")).to_have_text("3/30")

        # Attempting Save Row with duplicate key shows error and keeps row unsaved.
        bb_row.get_by_role("button", name="Save Row", exact=False).click()
        expect(bb_row.locator(".alert-danger")).to_contain_text('Duplicate metadata key "order_id"')

        # Remove duplicate row 3 and update order_id value to BB-200.
        bb_row.get_by_role("button", name="Remove metadata pair 3").click()
        expect(bb_row.locator(".metadata-pair-row")).to_have_count(2)
        bb_row.get_by_label("Metadata value 1").fill("BB-200")
        bb_row.get_by_role("button", name="Save Row", exact=False).click()
        expect(bb_row.get_by_text("Saved", exact=True)).to_be_visible()
        expect(bb_row.locator(".import-row-footer")).to_contain_text("2 metadata pairs")

        # Also enable Replace existing on Costco duplicate row and add import_ref metadata pair.
        costco_row.get_by_label("Replace existing").check()
        expect(costco_row.locator(".import-dup-note")).to_contain_text("existing metadata")
        costco_row.get_by_role("button", name="+ Add pair").click()
        costco_row.get_by_label("Metadata key 1").fill("import_ref")
        costco_row.get_by_label("Metadata value 1").fill("STMT-DEC-2026")
        costco_row.get_by_role("button", name="Save Row", exact=False).click()
        expect(costco_row.get_by_text("Saved", exact=True)).to_be_visible()
        expect(costco_row.locator(".import-row-footer")).to_contain_text("1 metadata pair")

        # 4. Reload browser, reopen draft, verify persistence!
        page.reload(wait_until="networkidle")
        page.get_by_role("tab", name="Import").click()
        page.get_by_role("button", name="Open Draft meta-draft.csv").click()
        expect(page.locator(".import-review-card")).to_be_visible()

        bb_row = page.locator(".import-row-card").filter(has_text="BLUE BOTTLE HAYES").first
        costco_row = page.locator(".import-row-card").filter(has_text="COSTCO WHSE #0421").first
        expect(bb_row.locator(".metadata-pair-row")).to_have_count(2)
        bb_pairs = bb_row.locator(".metadata-pair-row").evaluate_all(
            "els => Object.fromEntries(els.map(el => [el.querySelectorAll('input')[0].value, el.querySelectorAll('input')[1].value]))"
        )
        assert bb_pairs == {"order_id": "BB-200", "store": "Hayes Valley"}, f"Unexpected reloaded bb_pairs: {bb_pairs}"
        expect(costco_row.locator(".metadata-pair-row")).to_have_count(1)
        expect(costco_row.get_by_label("Metadata value 1")).to_have_value("STMT-DEC-2026")

        # Screenshots: desktop light & desktop dark.
        bb_row.scroll_into_view_if_needed()
        assert_no_horizontal_overflow(page, "desktop-import-draft-meta-light")
        maybe_shot(page, shot_dir, "desktop-import-draft-meta-light.png")

        page.emulate_media(color_scheme="dark")
        wait_for_animations(page, ".import-review-card")
        assert_no_horizontal_overflow(page, "desktop-import-draft-meta-dark")
        maybe_shot(page, shot_dir, "desktop-import-draft-meta-dark.png")
        page.emulate_media(color_scheme="light")

        # Screenshot: mobile 390x844 light.
        page.set_viewport_size({"width": 390, "height": 844})
        bb_row.locator(".metadata-editor").scroll_into_view_if_needed()
        wait_for_animations(page, ".import-review-card")
        assert_no_horizontal_overflow(page, "mobile-import-draft-meta-light")
        maybe_shot(page, shot_dir, "mobile-import-draft-meta-light.png")
        page.set_viewport_size({"width": 1280, "height": 860})

        # 5. Commit selected rows (1 new + 1 replacement) and confirm modal.
        page.get_by_role("button", name="Commit Selected", exact=False).click()
        confirm_dlg = page.locator("dialog[open]")
        expect(confirm_dlg).to_be_visible()
        expect(confirm_dlg).to_contain_text("existing metadata")
        confirm_dlg.get_by_role("button", name="Confirm Commit").click()
        expect(confirm_dlg).to_be_hidden()
        expect(page.locator(".import-commit-banner")).to_be_visible()

        # Verify committed rows display metadata counts.
        bb_committed = page.locator(".import-row-card.is-committed").filter(has_text="BLUE BOTTLE HAYES").first
        expect(bb_committed).to_contain_text("2 metadata pairs")

        # 6. Navigate to Ledger and verify metadata on both ItemDetailViews.
        page.get_by_role("button", name="View Ledger").click()
        bb_card = page.locator(".ledger-card").filter(has_text="BLUE BOTTLE HAYES").first
        expect(bb_card).to_be_visible()
        bb_card.get_by_role("button").first.click()

        meta_list = page.locator(".metadata-list")
        expect(meta_list).to_be_visible()
        expect(meta_list).to_contain_text("order_id")
        expect(meta_list).to_contain_text("BB-200")
        expect(meta_list).to_contain_text("store")
        expect(meta_list).to_contain_text("Hayes Valley")
        assert_no_horizontal_overflow(page, "desktop-import-meta-detail-light")
        maybe_shot(page, shot_dir, "desktop-import-meta-detail-light.png")

        # Back to Ledger and inspect replaced Costco expense: existing keys preserved + import_ref merged.
        page.get_by_role("button", name="Back", exact=False).first.click()
        costco_card = page.locator(".ledger-card").filter(has_text="COSTCO WHSE #0421").first
        expect(costco_card).to_be_visible()
        costco_card.get_by_role("button").first.click()
        meta_list = page.locator(".metadata-list")
        expect(meta_list).to_be_visible()
        expect(meta_list).to_contain_text("receipt_ref")
        expect(meta_list).to_contain_text("ORIG-REF")
        expect(meta_list).to_contain_text("store")
        expect(meta_list).to_contain_text("SF #144")
        expect(meta_list).to_contain_text("import_ref")
        expect(meta_list).to_contain_text("STMT-DEC-2026")

        ctx.close()
        browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Page errors encountered: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing binary at {BINARY}; run `task build` first.")
    shot_dir_raw = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_dir_raw) if shot_dir_raw else None

    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-draft-meta-") as tmp:
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "DEV_AUTH": "true",
                "DB_PATH": str(pathlib.Path(tmp) / "splitledger.db"),
                "ATTACHMENTS_DIR": str(pathlib.Path(tmp) / "attachments"),
                "PUBLIC_BASE_URL": base_url,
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
            run_tests(base_url, shot_dir)
            print("OK: import draft metadata E2E test passed.")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


if __name__ == "__main__":
    main()
