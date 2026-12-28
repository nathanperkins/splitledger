#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Phase 2 Recurring Monthly Bills & CSV/JSON Export."""

from __future__ import annotations

import calendar
import csv
import datetime
import io
import json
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = True) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def advance_one_month_clamped(d: datetime.date) -> datetime.date:
    year = d.year + (1 if d.month == 12 else 0)
    month = 1 if d.month == 12 else d.month + 1
    last_day = calendar.monthrange(year, month)[1]
    return datetime.date(year, month, min(d.day, last_day))


def format_date_with_year(d: datetime.date) -> str:
    months = (
        "",
        "Jan",
        "Feb",
        "Mar",
        "Apr",
        "May",
        "Jun",
        "Jul",
        "Aug",
        "Sep",
        "Oct",
        "Nov",
        "Dec",
    )
    return f"{months[d.month]} {d.day}, {d.year}"


def navigate_spending_to_month(page: Page, target_ym: str) -> None:
    """Click Previous/Next on the Spending month picker until target YYYY-MM is shown."""
    label = page.locator(".month-picker-label .mono")
    expect(label).to_be_visible()
    for _ in range(120):
        current = (label.text_content() or "").strip()
        if current == target_ym:
            return
        if current > target_ym:
            page.get_by_role("button", name="Previous month").click()
        else:
            page.get_by_role("button", name="Next month").click()
        page.wait_for_function(
            "(prev) => document.querySelector('.month-picker-label .mono')?.textContent?.trim() !== prev",
            arg=current,
        )
    raise AssertionError(f"Failed to navigate Spending month picker to {target_ym}")


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    today_utc = datetime.datetime.now(datetime.timezone.utc).date()
    today_iso = today_utc.isoformat()
    spotify_next = advance_one_month_clamped(today_utc)
    spotify_next_label = format_date_with_year(spotify_next)

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Mobile viewport (390x844): verify Suggested Recurring Bill & Spending layout ---
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Alex").click()

            expect(mpage.locator(".balance-amount")).to_have_text("$158.10 owed to you")
            m_rec = mpage.locator(".ledger-card-recurring").filter(
                has_text="Fiber Internet"
            )
            expect(m_rec).to_be_visible()
            expect(m_rec.get_by_text("Recurring due")).to_be_visible()
            expect(m_rec.get_by_text("$0.00 impact until confirmed")).to_be_visible()
            expect(m_rec).to_contain_text("Repeats monthly (day 1)")

            # Verify Category badge sits on the same row as Recurring due on 390px mobile, and tag pills are hidden on list cards
            rec_badge = m_rec.locator(".badge", has_text="Recurring due").bounding_box()
            cat_badge = m_rec.locator(".badge-category", has_text="Utilities").bounding_box()
            assert rec_badge is not None and cat_badge is not None, "Recurring badges missing on mobile"
            assert abs(rec_badge["y"] - cat_badge["y"]) < 6, (
                f"Expected Recurring due and Utilities badges on same line on 390px mobile, got {rec_badge} vs {cat_badge}"
            )
            expect(m_rec.locator(".badge", has_text="#utilities")).to_have_count(0)
            expect(m_rec.locator(".badge", has_text="#internet")).to_have_count(0)
            expect(m_rec.locator("input, form")).to_have_count(0)
            expect(m_rec.locator("button")).to_have_count(1)

            assert_no_horizontal_overflow(mpage, "mobile-recurring-suggestion")
            maybe_shot(mpage, shot_dir, "mobile-recurring-suggestion.png", full_page=True)

            # Verify tapping the full card opens RecurringDetailView with due controls and non-duplicate #internet tag
            m_rec.locator("button.card-click").click()
            rec_detail = mpage.locator(".recurring-detail-view")
            expect(rec_detail).to_be_visible()
            expect(rec_detail.locator(".badge-category", has_text="Utilities")).to_be_visible()
            expect(rec_detail.locator(".badge", has_text="#internet")).to_be_visible()
            expect(rec_detail.locator(".badge", has_text="#utilities")).to_have_count(0)
            m_due_panel = rec_detail.locator(".recurring-due-panel")
            expect(m_due_panel).to_be_visible()
            expect(m_due_panel.get_by_label("Adjust ($)")).to_have_value("50.00")
            expect(m_due_panel.get_by_role("button", name="Confirm")).to_be_visible()
            expect(m_due_panel.get_by_role("button", name="Skip")).to_be_visible()
            assert_no_horizontal_overflow(mpage, "mobile-recurring-detail-due")
            mpage.get_by_role("button", name="← Back to Ledger").click()
            expect(m_rec).to_be_visible()

            # Mobile Spending view check (Export buttons only; Recurring Bills moved to Recurring tab)
            mpage.get_by_role("tab", name="Spending").click()
            expect(mpage.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            navigate_spending_to_month(mpage, "2026-12")
            expect(mpage.get_by_role("button", name="Export CSV")).to_be_visible()
            expect(mpage.get_by_role("button", name="Export JSON")).to_be_visible()
            expect(mpage.locator("#recurring-bills-section")).to_have_count(0)
            assert_no_horizontal_overflow(mpage, "mobile-spending-export")

            mpage.get_by_role("tab", name="Recurring").click()
            expect(mpage.locator("#panel-recurring")).to_be_visible()
            expect(mpage.locator("#recurring-bills-section")).to_be_visible()
            expect(mpage.locator(".recurring-row").filter(has_text="Fiber Internet")).to_be_visible()
            assert_no_horizontal_overflow(mpage, "mobile-recurring")
            maybe_shot(mpage, shot_dir, "mobile-spending-export-recurring.png", full_page=True)
            mctx.close()

            # --- 2. Desktop viewport (1280x800): inspect, validate, confirm, skip, repeat-monthly, export ---
            ctx = browser.new_context(
                viewport={"width": 1280, "height": 800},
                color_scheme="light",
                accept_downloads=True,
            )
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex").click()

            expect(page.locator(".balance-amount")).to_have_text("$158.10 owed to you")
            expect(page.get_by_text("Open sum: +$158.10 ✓ matches balance")).to_be_visible()

            rec_card = page.locator(".ledger-card-recurring").filter(
                has_text="Fiber Internet"
            )
            expect(rec_card).to_be_visible()
            expect(rec_card.locator(".card-amount")).to_have_text("$50.00")
            expect(rec_card.get_by_text("$0.00 impact until confirmed")).to_be_visible()
            expect(rec_card).to_contain_text("Repeats monthly (day 1)")
            expect(rec_card.locator("input, form")).to_have_count(0)
            expect(rec_card.locator("button")).to_have_count(1)

            # Verify suggestion card appears visually above the personal settlement line
            sep = page.locator(".settlement-line").first
            rec_box = rec_card.bounding_box()
            sep_box = sep.bounding_box()
            assert (
                rec_box is not None and sep_box is not None and rec_box["y"] < sep_box["y"]
            ), "Suggested recurring bill must appear above the personal settlement line"

            assert_no_horizontal_overflow(page, "desktop-recurring-suggestion")
            maybe_shot(page, shot_dir, "desktop-recurring-suggestion.png", full_page=True)

            # Click the simplified ledger card to open RecurringDetailView
            rec_card.locator("button.card-click").click()
            rec_detail = page.locator(".recurring-detail-view")
            expect(rec_detail).to_be_visible()
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            due_panel = rec_detail.locator(".recurring-due-panel")
            expect(due_panel).to_be_visible()
            adjust_input = due_panel.get_by_label("Adjust ($)")
            expect(adjust_input).to_have_value("50.00")

            # Invalid amount checks on Adjust ($) input inside RecurringDetailView: inline error text + focus
            adjust_input.fill("0.00")
            due_panel.get_by_role("button", name="Confirm").click()
            err_msg = due_panel.locator(".error-msg")
            expect(err_msg).to_be_visible()
            expect(err_msg).to_contain_text("Enter an amount greater than $0.00.")
            expect(adjust_input).to_be_focused()

            adjust_input.fill("12.345")
            due_panel.get_by_role("button", name="Confirm").click()
            expect(err_msg).to_be_visible()
            expect(err_msg).to_contain_text("Enter at most 2 decimal places.")
            expect(adjust_input).to_be_focused()

            # Adjust amount $50.00 -> $55.00 and tap Confirm
            adjust_input.fill("55.00")
            due_panel.get_by_role("button", name="Confirm").click()

            # Detail view refreshes: due panel disappears, confirmation banner shows, instance is linked
            expect(rec_detail.locator(".alert-ok")).to_contain_text("Confirmed $55.00")
            expect(due_panel).to_have_count(0)
            expect(rec_detail.locator(".badge", has_text="Due now")).to_have_count(0)

            # Navigate back to Ledger: balance updates +$158.10 + $27.50 = +$185.60; Fiber Internet suggestion disappears
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".balance-amount")).to_have_text("$185.60 owed to you")
            expect(page.get_by_text("Open sum: +$185.60 ✓ matches balance")).to_be_visible()
            expect(page.locator(".ledger-card-recurring").filter(has_text="Fiber Internet")).to_have_count(0)

            # Confirmed expense appears above the settlement line
            confirmed_exp = page.locator(".ledger-card").filter(
                has_text="Fiber Internet"
            ).first
            expect(confirmed_exp).to_be_visible()
            expect(confirmed_exp.locator(".card-amount")).to_have_text("$55.00")

            # --- 2b. Skip flow: seed a second due recurring rule via API and skip it from RecurringDetailView ---
            me_resp = ctx.request.get(f"{base_url}/api/auth/me")
            assert me_resp.status == 200
            me_data = me_resp.json()
            alex_id = me_data["id"]

            groups_resp = ctx.request.get(f"{base_url}/api/groups")
            assert groups_resp.status == 200
            household_id = next(
                g["id"] for g in groups_resp.json()["groups"] if g["name"] == "Household"
            )

            create_due_resp = ctx.request.post(
                f"{base_url}/api/groups/{household_id}/recurring",
                data={
                    "description": "Water Bill",
                    "icon": "💧",
                    "tags": ["utilities"],
                    "amount_minor": 4000,
                    "currency": "USD",
                    "paid_by_user_id": alex_id,
                    "split_mode": "default",
                    "day_of_month": 5,
                    "next_run_date": "2026-12-05",
                },
            )
            assert create_due_resp.status == 201, f"Failed to seed Water Bill rule: {create_due_resp.text()}"

            page.reload(wait_until="networkidle")
            water_card = page.locator(".ledger-card-recurring").filter(has_text="Water Bill")
            expect(water_card).to_be_visible()
            expect(water_card).to_contain_text("Repeats monthly (day 5)")
            expect(page.locator(".balance-amount")).to_have_text("$185.60 owed to you")

            water_card.locator("button.card-click").click()
            water_detail = page.locator(".recurring-detail-view")
            expect(water_detail).to_be_visible()
            expect(page.get_by_role("button", name="← Back to Ledger")).to_be_visible()
            water_due_panel = water_detail.locator(".recurring-due-panel")
            expect(water_due_panel).to_be_visible()

            water_due_panel.get_by_role("button", name="Skip").click()
            confirm_skip = page.get_by_role("dialog", name="Skip this occurrence?")
            expect(confirm_skip).to_be_visible()
            expect(confirm_skip.get_by_role("button", name="Cancel")).to_be_focused()
            confirm_skip.get_by_role("button", name="Cancel").click()
            expect(confirm_skip).to_be_hidden()
            expect(water_due_panel).to_be_visible()

            water_due_panel.get_by_role("button", name="Skip").click()
            confirm_skip = page.get_by_role("dialog", name="Skip this occurrence?")
            confirm_skip.get_by_role("button", name="Skip Occurrence").click()
            expect(confirm_skip).to_be_hidden()
            expect(water_detail.locator(".alert-ok")).to_contain_text("Skipped occurrence")
            expect(water_due_panel).to_have_count(0)

            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".ledger-card-recurring").filter(has_text="Water Bill")).to_have_count(0)
            expect(page.locator(".balance-amount")).to_have_text("$185.60 owed to you")
            expect(page.locator(".ledger-card").filter(has_text="Water Bill")).to_have_count(0)

            # --- 3. Create a new expense with "Repeat monthly" checked ---
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()

            # Verify Repeat is disabled when itemized split mode is selected
            dialog.get_by_role("button", name="More options").click()
            dialog.get_by_label("Override group default split").check()
            dialog.get_by_role("button", name="Itemized").click()
            repeat_cb = dialog.get_by_label("Repeat")
            expect(repeat_cb).to_be_disabled()
            expect(dialog.get_by_text("Itemized receipts cannot repeat automatically.")).to_be_visible()

            # Switch back to default split and enable Repeat (default Monthly, dynamic date = today UTC)
            dialog.get_by_label("Override group default split").uncheck()
            expect(repeat_cb).to_be_enabled()
            dialog.get_by_label("Description").fill("Spotify Duo")
            dialog.get_by_label("Amount ($)").fill("16.99")
            dialog.locator("#add-exp-date").fill(today_iso)
            repeat_cb.check()
            expect(dialog.get_by_label("Frequency")).to_have_value("monthly")
            expect(
                dialog.get_by_text("Surfaces as a suggested bill next month")
            ).to_be_visible()
            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            spotify_card = page.locator(".ledger-card").filter(has_text="Spotify Duo").first
            expect(spotify_card).to_be_visible()
            expect(spotify_card.locator(".card-amount")).to_have_text("$16.99")
            expect(page.locator(".ledger-card-recurring").filter(has_text="Spotify Duo")).to_have_count(0)

            # --- 4. Spending tab: scoped Export CSV & Export JSON confirmation dialog + full exports in Settings ---
            page.get_by_role("tab", name="Spending").click()
            expect(page.get_by_role("heading", name="Monthly Net Spending")).to_be_visible()
            export_ym = "2026-12"
            navigate_spending_to_month(page, export_ym)
            expect(page.locator("#recurring-bills-section")).to_have_count(0)

            csv_btn = page.get_by_role("button", name="Export CSV")
            json_btn = page.get_by_role("button", name="Export JSON")
            expect(csv_btn).to_be_visible()
            expect(json_btn).to_be_visible()

            assert_no_horizontal_overflow(page, "desktop-spending-export")
            maybe_shot(page, shot_dir, "desktop-spending-export-recurring.png", full_page=True)

            # Open Export CSV confirmation dialog, check active filter summary & Group Settings note, then download scoped CSV
            csv_btn.click()
            export_csv_dialog = page.get_by_role("dialog", name="Export Spending CSV")
            expect(export_csv_dialog).to_be_visible()
            expect(export_csv_dialog).to_contain_text(export_ym)
            expect(
                export_csv_dialog.locator(".export-summary-row")
                .filter(has=page.locator("dt", has_text="Scope"))
                .locator("dd")
            ).to_have_text("Group")
            expect(export_csv_dialog).to_contain_text("Matching expenses & confirmed/pending refunds (no settlements)")
            expect(export_csv_dialog).to_contain_text("Group Settings")
            expect(export_csv_dialog.get_by_role("button", name="Go to Group Settings")).to_be_visible()
            with (
                page.expect_download() as sc_csv_dl_info,
                page.expect_response(
                    lambda r: "/spending/export?" in r.url and "format=csv" in r.url and r.request.method == "GET"
                ) as sc_csv_resp_info,
            ):
                export_csv_dialog.get_by_role("button", name="Download CSV").click()
            expect(export_csv_dialog).to_be_hidden()

            sc_csv_resp = sc_csv_resp_info.value
            assert sc_csv_resp.status == 200, f"Scoped Export CSV status={sc_csv_resp.status}"
            assert sc_csv_resp.headers.get("content-type", "").startswith("text/csv"), (
                f"Unexpected scoped CSV Content-Type: {sc_csv_resp.headers.get('content-type')}"
            )
            assert "attachment;" in sc_csv_resp.headers.get("content-disposition", ""), (
                f"Missing scoped CSV attachment Content-Disposition: {sc_csv_resp.headers.get('content-disposition')}"
            )
            assert sc_csv_resp.headers.get("cache-control") == "private, no-store", (
                f"Unexpected scoped CSV Cache-Control: {sc_csv_resp.headers.get('cache-control')}"
            )
            assert sc_csv_resp.headers.get("x-content-type-options") == "nosniff", (
                f"Unexpected scoped CSV X-Content-Type-Options: {sc_csv_resp.headers.get('x-content-type-options')}"
            )

            sc_csv_dl = sc_csv_dl_info.value
            assert sc_csv_dl.suggested_filename.endswith(f"-{export_ym}.csv"), (
                f"Unexpected scoped CSV filename: {sc_csv_dl.suggested_filename}"
            )
            sc_csv_path = sc_csv_dl.path()
            assert sc_csv_path is not None
            sc_csv_records = list(csv.DictReader(io.StringIO(pathlib.Path(sc_csv_path).read_text(encoding="utf-8"))))
            assert len(sc_csv_records) >= 1, f"Expected >= 1 scoped CSV record, got {len(sc_csv_records)}"
            sc_types = {r["record_type"] for r in sc_csv_records}
            assert sc_types.issubset({"expense", "refund"}), (
                f"Scoped Spending CSV must exclude settlements/settlement_line, got {sc_types}"
            )
            assert any("Fiber Internet" in r["description"] for r in sc_csv_records), (
                "Scoped CSV missing confirmed Fiber Internet expense"
            )

            # Open Export JSON confirmation dialog and download scoped SpendingReportExport JSON
            json_btn.click()
            export_json_dialog = page.get_by_role("dialog", name="Export Spending JSON")
            expect(export_json_dialog).to_be_visible()
            expect(export_json_dialog).to_contain_text(
                "Summary aggregates + matching expenses & confirmed/pending refunds"
            )
            with (
                page.expect_download() as sc_json_dl_info,
                page.expect_response(
                    lambda r: "/spending/export?" in r.url and "format=json" in r.url and r.request.method == "GET"
                ) as sc_json_resp_info,
            ):
                export_json_dialog.get_by_role("button", name="Download JSON").click()
            expect(export_json_dialog).to_be_hidden()

            sc_json_resp = sc_json_resp_info.value
            assert sc_json_resp.status == 200, f"Scoped Export JSON status={sc_json_resp.status}"
            assert sc_json_resp.headers.get("content-type", "").startswith("application/json"), (
                f"Unexpected scoped JSON Content-Type: {sc_json_resp.headers.get('content-type')}"
            )
            assert sc_json_resp.headers.get("x-content-type-options") == "nosniff", (
                f"Unexpected scoped JSON X-Content-Type-Options: {sc_json_resp.headers.get('x-content-type-options')}"
            )

            sc_json_dl = sc_json_dl_info.value
            assert sc_json_dl.suggested_filename.endswith(f"-{export_ym}-spending.json"), (
                f"Unexpected scoped JSON filename: {sc_json_dl.suggested_filename}"
            )
            sc_json_path = sc_json_dl.path()
            assert sc_json_path is not None
            report = json.loads(pathlib.Path(sc_json_path).read_text(encoding="utf-8"))
            for key in ("exported_at", "group_id", "group_name", "currency", "filters", "summary", "items"):
                assert key in report, f"Scoped JSON report missing key {key!r}"
            assert report["filters"]["period"] == "month"
            assert report["filters"]["scope"] == "group"

            # Follow "Go to Group Settings" from the Spending export dialog -> focuses Data & Backups heading
            csv_btn.click()
            export_csv_dialog = page.get_by_role("dialog", name="Export Spending CSV")
            expect(export_csv_dialog).to_be_visible()
            export_csv_dialog.get_by_role("button", name="Go to Group Settings").click()
            expect(export_csv_dialog).to_be_hidden()
            settings_panel = page.locator("#panel-settings")
            expect(settings_panel).to_be_visible()
            backups_heading = settings_panel.get_by_role("heading", name="Data & Backups")
            expect(backups_heading).to_be_visible()
            expect(backups_heading).to_be_focused()

            full_csv_btn = settings_panel.get_by_role("button", name="Full Export CSV")
            full_json_btn = settings_panel.get_by_role("button", name="Full Backup JSON")
            with (
                page.expect_download() as csv_dl_info,
                page.expect_response(
                    lambda r: "/export?format=csv" in r.url and "/spending/" not in r.url and r.request.method == "GET"
                ) as csv_resp_info,
            ):
                full_csv_btn.click()

            csv_resp = csv_resp_info.value
            assert csv_resp.status == 200, f"Full Export CSV status={csv_resp.status}"
            assert csv_resp.headers.get("content-type", "").startswith("text/csv"), (
                f"Unexpected CSV Content-Type: {csv_resp.headers.get('content-type')}"
            )
            assert "attachment;" in csv_resp.headers.get("content-disposition", ""), (
                f"Missing attachment Content-Disposition: {csv_resp.headers.get('content-disposition')}"
            )
            assert csv_resp.headers.get("cache-control") == "private, no-store", (
                f"Unexpected CSV Cache-Control: {csv_resp.headers.get('cache-control')}"
            )
            assert csv_resp.headers.get("x-content-type-options") == "nosniff", (
                f"Unexpected CSV X-Content-Type-Options: {csv_resp.headers.get('x-content-type-options')}"
            )

            csv_dl = csv_dl_info.value
            assert csv_dl.suggested_filename.endswith(".csv"), (
                f"Unexpected CSV download filename: {csv_dl.suggested_filename}"
            )
            csv_path = csv_dl.path()
            assert csv_path is not None
            csv_text = pathlib.Path(csv_path).read_text(encoding="utf-8")
            csv_records = list(csv.DictReader(io.StringIO(csv_text)))
            assert len(csv_records) >= 5, f"Expected >= 5 CSV records, got {len(csv_records)}"
            record_types = {r["record_type"] for r in csv_records}
            assert {"expense", "refund", "settlement", "settlement_line"}.issubset(record_types), (
                f"CSV missing record types: {record_types}"
            )
            assert any("Fiber Internet" in r["description"] for r in csv_records), (
                "CSV missing confirmed Fiber Internet expense"
            )

            # Trigger real browser JSON download via Full Backup JSON button + assert response headers
            with (
                page.expect_download() as json_dl_info,
                page.expect_response(
                    lambda r: "/export?format=json" in r.url and "/spending/" not in r.url and r.request.method == "GET"
                ) as json_resp_info,
            ):
                full_json_btn.click()

            json_resp = json_resp_info.value
            assert json_resp.status == 200, f"Full Backup JSON status={json_resp.status}"
            assert json_resp.headers.get("content-type", "").startswith("application/json"), (
                f"Unexpected JSON Content-Type: {json_resp.headers.get('content-type')}"
            )
            assert "attachment;" in json_resp.headers.get("content-disposition", ""), (
                f"Missing JSON attachment Content-Disposition: {json_resp.headers.get('content-disposition')}"
            )
            assert json_resp.headers.get("cache-control") == "private, no-store", (
                f"Unexpected JSON Cache-Control: {json_resp.headers.get('cache-control')}"
            )
            assert json_resp.headers.get("x-content-type-options") == "nosniff", (
                f"Unexpected JSON X-Content-Type-Options: {json_resp.headers.get('x-content-type-options')}"
            )

            json_dl = json_dl_info.value
            assert json_dl.suggested_filename.endswith(".json"), (
                f"Unexpected JSON download filename: {json_dl.suggested_filename}"
            )
            json_path = json_dl.path()
            assert json_path is not None
            backup = json.loads(pathlib.Path(json_path).read_text(encoding="utf-8"))
            assert backup.get("schema_version") == 2, f"Unexpected schema_version: {backup.get('schema_version')}"
            for key in (
                "exported_at",
                "group",
                "members",
                "expenses",
                "refunds",
                "settlements",
                "checkpoints",
                "settlement_user_checkpoints",
                "snapshots",
                "adjustments",
                "recurring_rules",
                "activity_logs",
            ):
                assert key in backup, f"JSON backup missing key {key!r}"
            assert len(backup["recurring_rules"]) >= 3, (
                f"Expected >= 3 recurring_rules in backup, got {len(backup['recurring_rules'])}"
            )

            # --- 5. Recurring tab: Recurring Bills list & "Stop repeating" confirmation modal ---
            page.get_by_role("tab", name="Recurring").click()
            expect(page.locator("#panel-recurring")).to_be_visible()
            expect(page.get_by_role("heading", name="Recurring Bills")).to_be_visible()
            sonic_row = page.locator(".recurring-row").filter(has_text="Fiber Internet")
            water_row = page.locator(".recurring-row").filter(has_text="Water Bill")
            spotify_row = page.locator(".recurring-row").filter(has_text="Spotify Duo")
            expect(sonic_row).to_be_visible()
            expect(water_row).to_be_visible()
            expect(spotify_row).to_be_visible()
            expect(sonic_row).to_contain_text("Jan 1, 2027")
            expect(water_row).to_contain_text("Jan 5, 2027")
            expect(spotify_row).to_contain_text(spotify_next_label)

            spotify_row.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog).to_be_visible()
            expect(stop_dialog).to_contain_text("Spotify Duo")
            cancel_btn = stop_dialog.get_by_role("button", name="Cancel")
            expect(cancel_btn).to_be_focused()
            cancel_btn.click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(spotify_row).to_be_visible()

            spotify_row.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog).to_be_visible()
            stop_dialog.get_by_role("button", name="Stop repeating").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page.locator(".recurring-row").filter(has_text="Spotify Duo")).to_have_count(0)
            expect(sonic_row).to_be_visible()
            expect(water_row).to_be_visible()

            ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    if not BINARY.exists():
        raise FileNotFoundError(f"Binary not found at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-p2-rec-") as tmp:
        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
        env = os.environ.copy()
        env.update(
            {
                "ENV": "development",
                "DEV_AUTH": "true",
                "PORT": str(port),
                "DATABASE_PATH": os.path.join(tmp, "test.db"),
                "ATTACHMENTS_DIR": os.path.join(tmp, "attachments"),
                "SESSION_SECRET": "playwright-e2e-p2-rec-secret-0123456789",
            }
        )
        log_path = os.path.join(tmp, "server.log")
        with open(log_path, "w", encoding="utf-8") as log_file:
            proc = subprocess.Popen(
                [str(BINARY)],
                cwd=str(ROOT),
                env=env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            try:
                wait_for_health(base_url)
                run_tests(base_url, shot_dir)
                print("PASS: All Phase 2 Recurring & Export Playwright E2E checks passed with 0 console/page errors.")
                if shot_dir:
                    print(f"Screenshots saved under {shot_dir}")
            except Exception:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)
                print("=== Server output ===")
                print(pathlib.Path(log_path).read_text(encoding="utf-8"))
                raise
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    try:
                        proc.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait(timeout=5)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
