#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for multi-pair metadata editor and tag/metadata-key autocomplete."""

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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    today_iso = datetime.datetime.now(datetime.timezone.utc).date().isoformat()

    with sync_playwright() as p:
        browser = p.chromium.launch()

        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # 1. Seed a custom tag + custom metadata key via first expense so autocomplete verifies real group data.
        page.get_by_role("button", name="Add Expense").click()
        seed_dlg = page.locator("dialog[open]")
        seed_dlg.locator("#add-exp-payee").fill("Seed Hardware")
        seed_dlg.locator("#add-exp-desc").fill("Tools and supplies")
        seed_dlg.locator("#add-exp-date").fill(today_iso)
        seed_dlg.locator("#add-exp-amount").fill("25.00")
        more_toggle_seed = seed_dlg.get_by_role("button", name="More options")
        expect(more_toggle_seed).to_have_attribute("aria-expanded", "false")
        expect(seed_dlg.locator("#add-exp-more-options")).to_be_hidden()
        more_toggle_seed.click()
        expect(more_toggle_seed).to_have_attribute("aria-expanded", "true")
        seed_dlg.locator("#add-exp-tags").fill("diy-project")
        seed_dlg.get_by_role("button", name="+ Add pair").click()
        seed_dlg.get_by_label("Metadata key 1").fill("order_id")
        seed_dlg.get_by_label("Metadata value 1").fill("SEED-01")
        seed_dlg.get_by_role("button", name="+ Add pair").click()
        seed_dlg.get_by_label("Metadata key 2").fill("store")
        seed_dlg.get_by_label("Metadata value 2").fill("Main St")
        seed_dlg.get_by_role("button", name="Add Expense", exact=True).click()
        expect(seed_dlg).to_be_hidden()

        # 2. Open second Add Expense dialog: verify group tag + metadata key autocomplete, duplicate-key validation, and 3 pairs.
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        # Reopening resets More options back to collapsed.
        more_toggle = dialog.get_by_role("button", name="More options")
        expect(more_toggle).to_have_attribute("aria-expanded", "false")
        expect(dialog.locator("#add-exp-more-options")).to_be_hidden()
        dialog.locator("#add-exp-payee").fill("Costco Wholesale")
        dialog.locator("#add-exp-desc").fill("Bulk household run")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("142.50")

        more_toggle.click()
        expect(more_toggle).to_have_attribute("aria-expanded", "true")

        # Verify tag autocomplete shows existing group tag "diy-project" and clicking chip inserts it cleanly.
        tags_input = dialog.locator("#add-exp-tags")
        tags_input.fill("bulk, diy")
        diy_chip = dialog.get_by_role("button", name="Add tag diy-project")
        expect(diy_chip).to_be_visible()
        diy_chip.click()
        expect(tags_input).to_have_value("bulk, diy-project")

        # Verify metadata datalist contains group keys (order_id, store).
        datalist_values = dialog.locator("#add-exp-meta-datalist option").evaluate_all(
            "els => els.map(e => e.getAttribute('value'))"
        )
        assert "order_id" in datalist_values, f"Expected order_id in datalist, got {datalist_values}"
        assert "store" in datalist_values, f"Expected store in datalist, got {datalist_values}"

        # Add 3 metadata pairs using quick-add/inputs and verify duplicate-key alert blocks silent overwrite.
        dialog.get_by_role("button", name="Add metadata key order_id").click()
        dialog.get_by_label("Metadata value 1").fill("CST-9001")

        dialog.get_by_role("button", name="Add metadata key store").click()
        dialog.get_by_label("Metadata value 2").fill("San Francisco #144")

        dialog.get_by_role("button", name="+ Add pair").click()
        dialog.get_by_label("Metadata key 3").fill("order_id")
        dialog.get_by_label("Metadata value 3").fill("DUP-VALUE")

        dup_alert = dialog.locator(".metadata-error")
        expect(dup_alert).to_be_visible()
        expect(dup_alert).to_contain_text('Duplicate metadata key "order_id"')
        expect(dialog.locator(".metadata-count")).to_have_text("3/30")

        # Collapse More options, verify concise summary preserves values, and submit auto-expands on hidden error.
        more_toggle.click()
        expect(more_toggle).to_have_attribute("aria-expanded", "false")
        expect(dialog.locator("#add-exp-more-options-summary")).to_contain_text("2 tags")
        expect(dialog.locator("#add-exp-more-options-summary")).to_contain_text("3 meta")
        dialog.get_by_role("button", name="Add Expense", exact=True).click()
        expect(dialog).to_be_visible()
        expect(more_toggle).to_have_attribute("aria-expanded", "true")
        expect(dup_alert).to_be_visible()

        # Also test blank-key validation when a value is entered.
        dialog.get_by_label("Metadata key 3").fill("")
        expect(dup_alert).to_contain_text("Enter a key for every metadata row that has a value.")

        # Fix row 3 to "note" so all 3 pairs are valid.
        dialog.get_by_label("Metadata key 3").fill("note")
        dialog.get_by_label("Metadata value 3").fill("Split paper towels")
        expect(dup_alert).to_be_hidden()

        dialog.locator(".metadata-editor").scroll_into_view_if_needed()
        assert_no_horizontal_overflow(page, "desktop-metadata-add-light")
        maybe_shot(page, shot_dir, "desktop-metadata-add-light.png")

        dialog.get_by_role("button", name="Add Expense", exact=True).click()
        expect(dialog).to_be_hidden()

        # 3. Open ItemDetailView, verify all 3 metadata pairs display cleanly and survive reload.
        card = page.locator(".ledger-card").filter(has_text="Costco Wholesale").first
        expect(card).to_be_visible()
        card.get_by_role("button").first.click()

        meta_list = page.locator(".metadata-list")
        expect(meta_list).to_be_visible()
        expect(meta_list).to_contain_text("order_id")
        expect(meta_list).to_contain_text("CST-9001")
        expect(meta_list).to_contain_text("store")
        expect(meta_list).to_contain_text("San Francisco #144")
        expect(meta_list).to_contain_text("note")
        expect(meta_list).to_contain_text("Split paper towels")

        page.reload(wait_until="networkidle")
        meta_list = page.locator(".metadata-list")
        expect(meta_list).to_be_visible()
        expect(meta_list).to_contain_text("CST-9001")
        expect(meta_list).to_contain_text("San Francisco #144")
        expect(meta_list).to_contain_text("Split paper towels")

        # 4. Edit metadata pairs in ItemDetailView: modify order_id, remove note, add custom key warranty_ref.
        page.get_by_role("button", name="Edit", exact=True).click()
        edit_form = page.locator("form.edit-panel")
        expect(edit_form).to_be_visible()

        # Find row with key 'note' and remove it; modify 'order_id'.
        rows = edit_form.locator(".metadata-pair-row")
        expect(rows).to_have_count(3)
        for i in range(3):
            key_val = rows.nth(i).locator("input").first.input_value()
            if key_val == "order_id":
                rows.nth(i).locator("input").nth(1).fill("CST-9002")
        for i in range(3):
            key_val = rows.nth(i).locator("input").first.input_value()
            if key_val == "note":
                rows.nth(i).get_by_role("button", name=f"Remove metadata pair {i + 1}").click()
                break

        expect(rows).to_have_count(2)
        edit_form.get_by_role("button", name="+ Add pair").click()
        expect(rows).to_have_count(3)
        edit_form.get_by_label("Metadata key 3").fill("warranty_ref")
        edit_form.get_by_label("Metadata value 3").fill("WR-42")
        edit_form.get_by_role("button", name="Save Changes", exact=False).click()
        expect(edit_form).to_be_hidden()

        # Verify updated pairs persist and appear in detail view (dark mode screenshot).
        page.reload(wait_until="networkidle")
        meta_list = page.locator(".metadata-list")
        expect(meta_list).to_contain_text("CST-9002")
        expect(meta_list).to_contain_text("San Francisco #144")
        expect(meta_list).to_contain_text("warranty_ref")
        expect(meta_list).to_contain_text("WR-42")
        expect(meta_list).not_to_contain_text("Split paper towels")
        expect(page.locator("body")).to_contain_text("Updated metadata")

        page.emulate_media(color_scheme="dark")
        wait_for_animations(page, ".detail-card")
        assert_no_horizontal_overflow(page, "desktop-metadata-detail-dark")
        maybe_shot(page, shot_dir, "desktop-metadata-detail-dark.png")
        page.emulate_media(color_scheme="light")

        # Verify Activity Log records the metadata update too.
        page.get_by_role("button", name="Back", exact=False).first.click()
        page.get_by_role("tab", name="Activity").click()
        activity_panel = page.get_by_role("tabpanel", name="Activity")
        expect(activity_panel).to_contain_text("Costco Wholesale")
        # Expand the edited entry if collapsible.
        edited_card = activity_panel.locator("article, .activity-item, .card").filter(
            has_text="edited Costco Wholesale"
        ).first
        expect(edited_card).to_be_visible()

        # Verify warranty_ref now shows in AddExpenseDialog autocomplete suggestions!
        page.get_by_role("tab", name="Ledger").click()
        page.get_by_role("button", name="Add Expense").click()
        dlg2 = page.locator("dialog[open]")
        dlg2.get_by_role("button", name="More options").click()
        expect(dlg2.locator("#add-exp-meta-datalist option[value='warranty_ref']")).to_have_count(1)
        expect(dlg2.get_by_role("button", name="Add metadata key warranty_ref")).to_be_visible()
        dlg2.locator("#add-exp-comment").fill("Collapsed draft note")
        dlg2.get_by_role("button", name="More options").click()
        expect(dlg2.locator("#add-exp-more-options-summary")).to_contain_text("comment")
        page.keyboard.press("Escape")
        discard_dlg = page.get_by_role("dialog", name="Discard unsaved changes?")
        expect(discard_dlg).to_be_visible()
        discard_dlg.get_by_role("button", name="Discard changes").click()
        expect(dlg2).to_be_hidden()

        # 5. Mobile viewport (390x844) layout & zero horizontal overflow.
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)
        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        expect(mpage.get_by_role("button", name="Add Expense")).to_be_visible()
        mpage.get_by_role("button", name="Add Expense").click()
        mdialog = mpage.locator("dialog[open]")
        mdialog.get_by_role("button", name="More options").click()
        mdialog.locator("#add-exp-tags").fill("diy")
        expect(mdialog.get_by_role("button", name="Add tag diy-project")).to_be_visible()
        mdialog.get_by_role("button", name="Add metadata key order_id").click()
        mdialog.get_by_label("Metadata value 1").fill("MOB-123")
        mdialog.get_by_role("button", name="Add metadata key store").click()
        mdialog.get_by_label("Metadata value 2").fill("Downtown Market")
        mdialog.locator(".metadata-editor").scroll_into_view_if_needed()
        assert_no_horizontal_overflow(mpage, "mobile-metadata-add")
        maybe_shot(mpage, shot_dir, "mobile-metadata-add.png")

        mobile_ctx.close()
        desktop_ctx.close()
        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise RuntimeError(f"Binary not found at {BINARY}. Run `task build` first.")

    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-meta-e2e-") as td:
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
            run_tests(base_url, shot_dir)
            print("PASS: test_metadata_autocomplete_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
