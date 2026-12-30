#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for multi-cadence recurring bills (Issue #26)."""

from __future__ import annotations

import datetime
import pathlib

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def sign_in_demo_alex(page: Page, base_url: str) -> None:
    page.goto(base_url, wait_until="networkidle")
    page.get_by_role("button", name="Alex").click()
    expect(page.locator(".balance-amount")).to_be_visible()


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    today_utc = datetime.datetime.now(datetime.timezone.utc).date()
    today_iso = today_utc.isoformat()
    today_weekday = today_utc.strftime("%A")
    # Backdate 4 months so the quarterly expense creates a due suggestion card immediately.
    backdated_quarterly = (today_utc - datetime.timedelta(days=120)).isoformat()
    # Backdate 10 days so next_run_date (+7 days = today - 3 days) surfaces as due immediately.
    backdated_weekly_date = today_utc - datetime.timedelta(days=10)
    backdated_weekly = backdated_weekly_date.isoformat()
    weekly_weekday = backdated_weekly_date.strftime("%A")

    with sync_playwright() as p:
        browser = p.chromium.launch()
        try:
            context = browser.new_context(
                viewport={"width": 1280, "height": 800},
                color_scheme="light",
            )
            page = context.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            sign_in_demo_alex(page, base_url)

            # 1. Create a Quarterly recurring expense ($120.00) backdated so it surfaces as due on Ledger.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("City Water District")
            dialog.locator("#add-exp-desc").fill("Quarterly water bill")
            dialog.locator("#add-exp-date").fill(backdated_quarterly)
            dialog.locator("#add-exp-amount").fill("120.00")
            dialog.get_by_role("button", name="More options").click()

            repeat_cb = dialog.get_by_label("Repeat")
            expect(dialog.get_by_label("Frequency")).to_have_count(0)
            repeat_cb.check()
            freq_select = dialog.get_by_label("Frequency")
            expect(freq_select).to_be_visible()
            expect(freq_select).to_have_value("monthly")
            freq_select.select_option("quarterly")
            expect(dialog.get_by_text("Surfaces as a suggested bill in 3 months")).to_be_visible()

            assert_no_horizontal_overflow(page, "desktop-add-expense-quarterly")
            maybe_shot(page, shot_dir, "desktop-recurring-add-cadence-light.png", full_page=False)

            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # 2. Create a Weekly recurring expense ($22.50) backdated so it surfaces as due on Ledger.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("Trash & Recycling")
            dialog.locator("#add-exp-desc").fill("Curbside pickup")
            dialog.locator("#add-exp-date").fill(backdated_weekly)
            dialog.locator("#add-exp-amount").fill("22.50")
            dialog.get_by_role("button", name="More options").click()
            dialog.get_by_label("Repeat").check()
            dialog.get_by_label("Frequency").select_option("weekly")
            expect(
                dialog.get_by_text(f"Surfaces as a suggested bill next week · Every {weekly_weekday}")
            ).to_be_visible()
            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # 3. Create a Biweekly recurring expense ($35.00) dated today.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("Lawn Crew")
            dialog.locator("#add-exp-desc").fill("Mowing service")
            dialog.locator("#add-exp-date").fill(today_iso)
            dialog.locator("#add-exp-amount").fill("35.00")
            dialog.get_by_role("button", name="More options").click()
            dialog.get_by_label("Repeat").check()
            dialog.get_by_label("Frequency").select_option("biweekly")
            expect(
                dialog.get_by_text(
                    f"Surfaces as a suggested bill in 2 weeks · Every other {today_weekday}"
                )
            ).to_be_visible()
            dialog.get_by_role("button", name="Add Expense").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # 4. Verify due recurring suggestion cards on Ledger display accurate cadence and weekday text
            #    and Stop repeating modal displays cadence-specific copy.
            water_due = page.locator(".ledger-card-recurring").filter(has_text="City Water District")
            expect(water_due).to_be_visible()
            expect(water_due).to_contain_text("Repeats quarterly")

            trash_due = page.locator(".ledger-card-recurring").filter(has_text="Trash & Recycling")
            expect(trash_due).to_be_visible()
            expect(trash_due).to_contain_text(f"Every {weekly_weekday}")

            water_due.locator("button.card-click").click()
            expect(page.locator(".recurring-detail-view")).to_be_visible()
            page.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog.get_by_role("heading", name="Stop repeating quarterly bill?")).to_be_visible()
            expect(stop_dialog).to_contain_text("$120.00/quarter")
            stop_dialog.get_by_role("button", name="Cancel").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            page.get_by_role("button", name="← Back to Ledger").click()

            # 5. Verify Activity tab displays Frequency + weekday Schedule cleanly on recurring_created entries.
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            page.get_by_role("search", name="Filter activity log").get_by_role(
                "button", name="Recurring rules", exact=True
            ).click()
            expect(page.locator("#panel-activity .activity-row").first).to_be_visible()
            collapsed_groups = page.locator('#panel-activity button.activity-group-toggle[aria-expanded="false"]')
            for _ in range(10):
                if collapsed_groups.count() == 0:
                    break
                collapsed_groups.first.click()
            biweekly_act = page.locator("#panel-activity .activity-row:not(.activity-group-card)").filter(
                has_text="Lawn Crew"
            ).filter(has_text="to repeat biweekly")
            expect(biweekly_act).to_be_visible()
            biweekly_act.locator("button[aria-expanded]").click()
            biweekly_panel = biweekly_act.locator(".activity-detail-panel")
            expect(biweekly_panel).to_contain_text("Biweekly")
            expect(biweekly_panel).to_contain_text(f"Every other {today_weekday}")
            expect(biweekly_panel).not_to_contain_text("Day ")
            expect(biweekly_panel).not_to_contain_text("Every month")

            # 6. Navigate to Recurring tab -> Recurring Bills and verify cadence groups & persistence across reload.
            page.get_by_role("tab", name="Recurring").click()
            expect(page.locator("#panel-recurring")).to_be_visible()
            recurring_section = page.locator("#recurring-bills-section")
            expect(recurring_section).to_be_visible()

            active_groups = recurring_section.locator(":scope > .recurring-cadence-groups")
            weekly_group = active_groups.locator(':scope > section[data-cadence="weekly"]')
            biweekly_group = active_groups.locator(':scope > section[data-cadence="biweekly"]')
            quarterly_group = active_groups.locator(':scope > section[data-cadence="quarterly"]')
            expect(weekly_group.get_by_role("heading", name="Weekly", exact=True)).to_be_visible()
            expect(biweekly_group.get_by_role("heading", name="Biweekly", exact=True)).to_be_visible()
            expect(quarterly_group.get_by_role("heading", name="Quarterly", exact=True)).to_be_visible()

            cadence_order = active_groups.locator(":scope > section[data-cadence]").evaluate_all(
                "els => els.map(el => el.getAttribute('data-cadence'))"
            )
            assert cadence_order.index("weekly") < cadence_order.index("biweekly") < cadence_order.index("quarterly"), (
                f"Expected weekly -> biweekly -> quarterly order, got {cadence_order}"
            )

            water_row = quarterly_group.locator(".recurring-row").filter(has_text="City Water District")
            trash_row = weekly_group.locator(".recurring-row").filter(has_text="Trash & Recycling")
            lawn_row = biweekly_group.locator(".recurring-row").filter(has_text="Lawn Crew")
            expect(water_row).to_be_visible()
            expect(trash_row).to_be_visible()
            expect(lawn_row).to_be_visible()
            for cadence_label in ("Weekly", "Biweekly", "Monthly", "Quarterly", "Yearly"):
                expect(water_row.locator(".badge", has_text=cadence_label)).to_have_count(0)
                expect(trash_row.locator(".badge", has_text=cadence_label)).to_have_count(0)
                expect(lawn_row.locator(".badge", has_text=cadence_label)).to_have_count(0)
            expect(trash_row).to_contain_text(f"Every {weekly_weekday}")
            expect(trash_row).not_to_contain_text("Day ")
            expect(lawn_row).to_contain_text(f"Every other {today_weekday}")
            expect(lawn_row).not_to_contain_text("Day ")

            page.reload(wait_until="domcontentloaded")
            recurring_section = page.locator("#recurring-bills-section")
            expect(recurring_section).to_be_visible()
            reloaded_active = recurring_section.locator(":scope > .recurring-cadence-groups")
            reloaded_weekly = reloaded_active.locator(':scope > section[data-cadence="weekly"]')
            reloaded_biweekly = reloaded_active.locator(':scope > section[data-cadence="biweekly"]')
            reloaded_quarterly = reloaded_active.locator(':scope > section[data-cadence="quarterly"]')
            expect(reloaded_weekly.get_by_role("heading", name="Weekly", exact=True)).to_be_visible()
            expect(reloaded_biweekly.get_by_role("heading", name="Biweekly", exact=True)).to_be_visible()
            expect(reloaded_quarterly.get_by_role("heading", name="Quarterly", exact=True)).to_be_visible()
            expect(
                reloaded_quarterly.locator(".recurring-row").filter(has_text="City Water District")
            ).to_be_visible()
            reloaded_trash = reloaded_weekly.locator(".recurring-row").filter(has_text="Trash & Recycling")
            expect(reloaded_trash).to_be_visible()
            expect(reloaded_trash).to_contain_text(f"Every {weekly_weekday}")
            reloaded_lawn = reloaded_biweekly.locator(".recurring-row").filter(has_text="Lawn Crew")
            expect(reloaded_lawn).to_be_visible()
            expect(reloaded_lawn).to_contain_text(f"Every other {today_weekday}")

            assert_no_horizontal_overflow(page, "desktop-recurring-light")
            maybe_shot(page, shot_dir, "desktop-recurring-weekday-light.png", full_page=True)

            # Dark mode desktop screenshot of Recurring Bills tab.
            page.emulate_media(color_scheme="dark")
            page.evaluate("() => document.documentElement.setAttribute('data-theme', 'dark')")
            assert_no_horizontal_overflow(page, "desktop-recurring-dark")
            maybe_shot(page, shot_dir, "desktop-recurring-settings-dark.png", full_page=True)
            maybe_shot(page, shot_dir, "desktop-recurring-weekday-dark.png", full_page=True)

            context.close()

            # 7. Mobile viewport (390x844) layout check and screenshot.
            mobile_ctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="light",
            )
            mobile_page = mobile_ctx.new_page()
            attach_error_listeners(mobile_page, console_errors, page_errors)
            sign_in_demo_alex(mobile_page, base_url)
            mobile_page.get_by_role("tab", name="Recurring").click()
            expect(mobile_page.locator("#panel-recurring")).to_be_visible()
            mobile_rec = mobile_page.locator("#recurring-bills-section")
            expect(mobile_rec).to_be_visible()
            mobile_active = mobile_rec.locator(":scope > .recurring-cadence-groups")
            expect(
                mobile_active.locator(':scope > section[data-cadence="quarterly"] .recurring-row').filter(
                    has_text="City Water District"
                )
            ).to_be_visible()
            mobile_trash = mobile_active.locator(':scope > section[data-cadence="weekly"] .recurring-row').filter(
                has_text="Trash & Recycling"
            )
            expect(mobile_trash).to_be_visible()
            expect(mobile_trash).to_contain_text(f"Every {weekly_weekday}")
            mobile_lawn = mobile_active.locator(':scope > section[data-cadence="biweekly"] .recurring-row').filter(
                has_text="Lawn Crew"
            )
            expect(mobile_lawn).to_be_visible()
            expect(mobile_lawn).to_contain_text(f"Every other {today_weekday}")
            assert_no_horizontal_overflow(mobile_page, "mobile-recurring")
            maybe_shot(mobile_page, shot_dir, "mobile-recurring-settings.png", full_page=True)
            mobile_ctx.close()

            assert not console_errors, f"Unexpected console errors: {console_errors}"
            assert not page_errors, f"Unexpected page errors: {page_errors}"
        finally:
            browser.close()


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(
        temp_prefix="splitledger-e2e-cadences-",
        db_name="test.db",
    ) as srv:
        run_tests(srv.base_url, shot_dir)
        print("PASS: e2e/test_recurring_cadences_ui.py")


def test_recurring_cadences_ui() -> None:
    main()


if __name__ == "__main__":
    main()
