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

            # 1. Create a custom 3-month recurring expense ($120.00) backdated so it surfaces as due on Ledger.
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
            option_values = freq_select.locator("option").evaluate_all("els => els.map(el => el.value)")
            assert option_values == ["weekly", "monthly", "yearly", "custom"], (
                f"Expected preset + custom options, got {option_values}"
            )
            freq_select.select_option("custom")
            dialog.get_by_label("Repeat interval count").fill("3")
            dialog.get_by_label("Repeat interval unit").select_option("months")
            expect(dialog.get_by_text("Surfaces as a suggested bill in 3 months")).to_be_visible()

            assert_no_horizontal_overflow(page, "desktop-add-expense-custom-3m")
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

            # 3. Create a custom 2-week recurring expense ($35.00) dated today.
            page.get_by_role("button", name="+ Add Expense").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#add-exp-payee").fill("Lawn Crew")
            dialog.locator("#add-exp-desc").fill("Mowing service")
            dialog.locator("#add-exp-date").fill(today_iso)
            dialog.locator("#add-exp-amount").fill("35.00")
            dialog.get_by_role("button", name="More options").click()
            dialog.get_by_label("Repeat").check()
            dialog.get_by_label("Frequency").select_option("custom")
            dialog.get_by_label("Repeat interval count").fill("2")
            dialog.get_by_label("Repeat interval unit").select_option("weeks")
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
            expect(water_due).to_contain_text("Repeats every 3 months")

            trash_due = page.locator(".ledger-card-recurring").filter(has_text="Trash & Recycling")
            expect(trash_due).to_be_visible()
            expect(trash_due).to_contain_text(f"Every {weekly_weekday}")

            water_due.locator("button.card-click").click()
            expect(page.locator(".recurring-detail-view")).to_be_visible()
            page.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog.get_by_role("heading", name="Stop repeating quarterly bill?")).to_be_visible()
            expect(stop_dialog).to_contain_text("$120.00/3 months")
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
            lawn_act = (
                page.locator("#panel-activity .activity-row:not(.activity-group-card)")
                .filter(has_text="Lawn Crew")
                .filter(has_text="to repeat every 2 weeks")
            )
            expect(lawn_act).to_be_visible()
            lawn_act.locator("button[aria-expanded]").click()
            lawn_panel = lawn_act.locator(".activity-detail-panel")
            expect(lawn_panel).to_contain_text("Every 2 weeks")
            expect(lawn_panel).to_contain_text(f"Every other {today_weekday}")
            expect(lawn_panel).not_to_contain_text("Day ")
            expect(lawn_panel).not_to_contain_text("Every month")

            # 6. Navigate to Recurring tab -> create 6-month Goose Insurance + canonical 1-month rule via dialog.
            page.get_by_role("tab", name="Recurring").click()
            expect(page.locator("#panel-recurring")).to_be_visible()
            recurring_section = page.locator("#recurring-bills-section")
            expect(recurring_section).to_be_visible()

            page.get_by_role("button", name="+ New Recurring Bill").click()
            create_dialog = page.locator("dialog[open]")
            expect(create_dialog).to_be_visible()
            create_freq = create_dialog.get_by_label("Frequency")
            expect(create_freq).to_be_visible()
            create_opts = create_freq.locator("option").evaluate_all(
                "els => els.map(el => el.value)"
            )
            assert create_opts == ["weekly", "monthly", "yearly", "custom"], (
                f"Expected create dialog preset + custom options, got {create_opts}"
            )
            goose_start_date = (today_utc + datetime.timedelta(days=180)).replace(day=15).isoformat()
            create_dialog.get_by_label("Payee (optional)").fill("Goose Insurance")
            create_dialog.get_by_label("Description (optional)").fill("6-month auto policy")
            create_dialog.get_by_label("Expected amount ($)").fill("2458.68")
            create_freq.select_option("custom")
            # Invalid non-numeric input triggers custom accessible role="alert" validation (no native pattern hijack).
            create_dialog.get_by_label("Repeat interval count").fill("1.5")
            create_dialog.get_by_label("Start / next due date").fill(goose_start_date)
            create_dialog.get_by_role("button", name="Create Recurring Bill").click()
            expect(create_dialog.locator(".recurring-custom-cadence [role='alert']")).to_contain_text(
                "whole number"
            )
            create_dialog.get_by_label("Repeat interval count").fill("6")
            create_dialog.get_by_label("Repeat interval unit").select_option("months")
            create_dialog.get_by_role("button", name="Create Recurring Bill").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            page.get_by_role("button", name="+ New Recurring Bill").click()
            create_dialog = page.locator("dialog[open]")
            expect(create_dialog).to_be_visible()
            create_freq = create_dialog.get_by_label("Frequency")
            expect(create_freq).to_be_visible()
            create_dialog.get_by_label("Payee (optional)").fill("Canon Monthly")
            create_dialog.get_by_label("Description (optional)").fill("Auto-canonicalized monthly")
            create_dialog.get_by_label("Expected amount ($)").fill("15.00")
            create_freq.select_option("custom")
            create_dialog.get_by_label("Repeat interval count").fill("1")
            create_dialog.get_by_label("Repeat interval unit").select_option("months")
            expect(
                create_dialog.get_by_text("Matches Monthly — will save as Monthly.")
            ).to_be_visible()
            create_dialog.get_by_role("button", name="Create Recurring Bill").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # Also create a short "Every 3 days" custom rule to verify it sorts before Weekly.
            three_day_date = (today_utc + datetime.timedelta(days=3)).isoformat()
            page.get_by_role("button", name="+ New Recurring Bill").click()
            create_dialog = page.locator("dialog[open]")
            expect(create_dialog).to_be_visible()
            create_freq = create_dialog.get_by_label("Frequency")
            expect(create_freq).to_be_visible()
            create_dialog.get_by_label("Payee (optional)").fill("Pool Service")
            create_dialog.get_by_label("Description (optional)").fill("Chemical check")
            create_dialog.get_by_label("Expected amount ($)").fill("18.00")
            create_freq.select_option("custom")
            create_dialog.get_by_label("Repeat interval count").fill("3")
            create_dialog.get_by_label("Repeat interval unit").select_option("days")
            create_dialog.get_by_label("Start / next due date").fill(three_day_date)
            create_dialog.get_by_role("button", name="Create Recurring Bill").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            active_groups = recurring_section.locator(":scope > .recurring-cadence-groups")
            three_days_group = active_groups.locator(':scope > section[data-cadence="custom-3-days"]')
            weekly_group = active_groups.locator(':scope > section[data-cadence="weekly"]')
            biweekly_group = active_groups.locator(':scope > section[data-cadence="custom-2-weeks"]')
            monthly_group = active_groups.locator(':scope > section[data-cadence="monthly"]')
            quarterly_group = active_groups.locator(':scope > section[data-cadence="custom-3-months"]')
            semiannual_group = active_groups.locator(':scope > section[data-cadence="custom-6-months"]')
            yearly_group = active_groups.locator(':scope > section[data-cadence="yearly"]')
            expect(three_days_group.get_by_role("heading", name="Every 3 days", exact=True)).to_be_visible()
            expect(weekly_group.get_by_role("heading", name="Weekly", exact=True)).to_be_visible()
            expect(biweekly_group.get_by_role("heading", name="Every 2 weeks", exact=True)).to_be_visible()
            expect(monthly_group.get_by_role("heading", name="Monthly", exact=True)).to_be_visible()
            expect(quarterly_group.get_by_role("heading", name="Every 3 months", exact=True)).to_be_visible()
            expect(semiannual_group.get_by_role("heading", name="Every 6 months", exact=True)).to_be_visible()
            expect(yearly_group.get_by_role("heading", name="Yearly", exact=True)).to_be_visible()

            cadence_order = active_groups.locator(":scope > section[data-cadence]").evaluate_all(
                "els => els.map(el => el.getAttribute('data-cadence'))"
            )
            expected_order = [
                "custom-3-days",
                "weekly",
                "custom-2-weeks",
                "monthly",
                "custom-3-months",
                "custom-6-months",
                "yearly",
            ]
            indices = [cadence_order.index(k) for k in expected_order]
            assert indices == sorted(indices), (
                f"Expected shortest-to-longest order {expected_order}, got {cadence_order}"
            )

            expect(monthly_group.locator(".recurring-row").filter(has_text="Canon Monthly")).to_be_visible()
            pool_row = three_days_group.locator(".recurring-row").filter(has_text="Pool Service")
            goose_row = semiannual_group.locator(".recurring-row").filter(has_text="Goose Insurance")
            water_row = quarterly_group.locator(".recurring-row").filter(has_text="City Water District")
            trash_row = weekly_group.locator(".recurring-row").filter(has_text="Trash & Recycling")
            lawn_row = biweekly_group.locator(".recurring-row").filter(has_text="Lawn Crew")
            expect(pool_row).to_be_visible()
            expect(pool_row).not_to_contain_text("Every 3 days")
            expect(goose_row).to_be_visible()
            expect(goose_row).to_contain_text("Day 15")
            expect(goose_row).not_to_contain_text("Every 6 months")
            expect(water_row).to_be_visible()
            expect(water_row).to_contain_text("Day ")
            expect(water_row).not_to_contain_text("Every 3 months")
            expect(trash_row).to_be_visible()
            expect(trash_row).to_contain_text(f"Every {weekly_weekday}")
            expect(trash_row).not_to_contain_text("Day ")
            expect(lawn_row).to_be_visible()
            expect(lawn_row).to_contain_text(f"Every other {today_weekday}")
            expect(lawn_row).not_to_contain_text("Day ")

            # 7. Edit Goose Insurance custom interval (6 -> 12 months) via RecurringEditForm and verify it moves after Yearly.
            goose_row.get_by_role("button", name="Edit").click()
            expect(page.locator(".recurring-detail-view")).to_be_visible()
            count_input = page.get_by_label("Repeat interval count")
            expect(count_input).to_have_value("6")
            count_input.fill("12")
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Repeats every 12 months (day 15)")).to_be_visible()

            page.get_by_role("button", name="← Back to Recurring").click()
            page.reload(wait_until="domcontentloaded")
            recurring_section = page.locator("#recurring-bills-section")
            expect(recurring_section).to_be_visible()
            reloaded_active = recurring_section.locator(":scope > .recurring-cadence-groups")
            reloaded_order = reloaded_active.locator(":scope > section[data-cadence]").evaluate_all(
                "els => els.map(el => el.getAttribute('data-cadence'))"
            )
            assert reloaded_order.index("yearly") < reloaded_order.index("custom-12-months"), (
                f"Expected Every 12 months after Yearly, got {reloaded_order}"
            )
            assert reloaded_order.index("custom-3-days") < reloaded_order.index("weekly"), (
                f"Expected Every 3 days before Weekly, got {reloaded_order}"
            )
            reloaded_twelve = reloaded_active.locator(':scope > section[data-cadence="custom-12-months"]')
            expect(reloaded_twelve.get_by_role("heading", name="Every 12 months", exact=True)).to_be_visible()
            expect(reloaded_twelve.locator(".recurring-row").filter(has_text="Goose Insurance")).to_contain_text("Day 15")
            expect(reloaded_twelve.locator(".recurring-row").filter(has_text="Goose Insurance")).not_to_contain_text("Every 12 months")
            expect(
                reloaded_active.locator(':scope > section[data-cadence="monthly"] .recurring-row').filter(
                    has_text="Canon Monthly"
                )
            ).to_be_visible()
            expect(
                reloaded_active.locator(':scope > section[data-cadence="custom-3-months"] .recurring-row').filter(
                    has_text="City Water District"
                )
            ).to_contain_text("Day ")
            expect(
                reloaded_active.locator(':scope > section[data-cadence="weekly"] .recurring-row').filter(
                    has_text="Trash & Recycling"
                )
            ).to_contain_text(f"Every {weekly_weekday}")
            expect(
                reloaded_active.locator(':scope > section[data-cadence="custom-2-weeks"] .recurring-row').filter(
                    has_text="Lawn Crew"
                )
            ).to_contain_text(f"Every other {today_weekday}")

            # 8. Verify Recurring search bar filters by payee, amount, cadence, and recovers from no matches.
            search_input = recurring_section.get_by_label("Search recurring bills")
            expect(search_input).to_be_visible()
            status_region = recurring_section.locator(".filter-bar").get_by_role("status")

            search_input.fill("Goose")
            expect(status_region).to_contain_text("Showing 1 of")
            expect(recurring_section.locator(".recurring-row").filter(has_text="Goose Insurance")).to_be_visible()
            expect(recurring_section.locator(".recurring-row").filter(has_text="Pool Service")).to_have_count(0)

            search_input.fill("2458.68")
            expect(status_region).to_contain_text("Showing 1 of")
            expect(recurring_section.locator(".recurring-row").filter(has_text="Goose Insurance")).to_be_visible()

            search_input.fill("every 3 days")
            expect(status_region).to_contain_text("Showing 1 of")
            expect(recurring_section.locator(".recurring-row").filter(has_text="Pool Service")).to_be_visible()

            search_input.fill("zzzz-no-match")
            expect(status_region).to_contain_text("Showing 0 of")
            expect(recurring_section.get_by_text('No recurring bills match')).to_be_visible()
            recurring_section.get_by_role("button", name="Clear search").click()
            expect(search_input).to_have_value("")
            expect(search_input).to_be_focused()
            expect(recurring_section.locator(".recurring-row").filter(has_text="Goose Insurance")).to_be_visible()
            expect(recurring_section.locator(".recurring-row").filter(has_text="Pool Service")).to_be_visible()

            assert_no_horizontal_overflow(page, "desktop-recurring-light")
            maybe_shot(page, shot_dir, "desktop-recurring-weekday-light.png", full_page=True)

            # Dark mode desktop screenshot of Recurring Bills tab.
            page.emulate_media(color_scheme="dark")
            page.evaluate("() => document.documentElement.setAttribute('data-theme', 'dark')")
            assert_no_horizontal_overflow(page, "desktop-recurring-dark")
            maybe_shot(page, shot_dir, "desktop-recurring-settings-dark.png", full_page=True)
            maybe_shot(page, shot_dir, "desktop-recurring-weekday-dark.png", full_page=True)

            context.close()

            # 9. Mobile viewport (390x844) layout check and screenshot.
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
            expect(mobile_rec.get_by_label("Search recurring bills")).to_be_visible()
            mobile_active = mobile_rec.locator(":scope > .recurring-cadence-groups")
            expect(
                mobile_active.locator(':scope > section[data-cadence="custom-12-months"] .recurring-row').filter(
                    has_text="Goose Insurance"
                )
            ).to_contain_text("Day 15")
            expect(
                mobile_active.locator(':scope > section[data-cadence="custom-3-months"] .recurring-row').filter(
                    has_text="City Water District"
                )
            ).to_contain_text("Day ")
            expect(
                mobile_active.locator(':scope > section[data-cadence="weekly"] .recurring-row').filter(
                    has_text="Trash & Recycling"
                )
            ).to_contain_text(f"Every {weekly_weekday}")
            expect(
                mobile_active.locator(':scope > section[data-cadence="custom-2-weeks"] .recurring-row').filter(
                    has_text="Lawn Crew"
                )
            ).to_contain_text(f"Every other {today_weekday}")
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
