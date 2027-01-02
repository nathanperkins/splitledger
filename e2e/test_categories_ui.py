#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Exclusive Categories alongside freeform Tags (Issue #21)."""

from __future__ import annotations

import pathlib
import re

from playwright.sync_api import expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    bad_responses: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Desktop light & dark: Group Settings categories, Ledger CRUD/filter, Spending breakdown/filter ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(
                page,
                console_errors,
                page_errors,
                bad_responses=bad_responses,
                fail_on_http_statuses=(403, 404),
            )

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(page.locator(".balance-card")).to_be_visible()

            # 1a. Open Group Settings -> verify starter + seeded Pets categories (12) and add custom category "Hobbies".
            page.get_by_role("tab", name="Settings").click()
            settings_panel = page.locator("#panel-settings")
            expect(settings_panel.get_by_role("heading", name="Categories")).to_be_visible()

            cat_list = settings_panel.get_by_role("list", name="Group categories")
            expect(cat_list.locator(".settings-category-chip")).to_have_count(12)
            expect(cat_list.locator(".settings-category-name", has_text="Groceries")).to_be_visible()
            expect(cat_list.locator(".settings-category-name", has_text="Pets")).to_be_visible()
            expect(cat_list.locator(".settings-category-name", has_text="Other")).to_be_visible()
            expect(cat_list.get_by_role("button", name="Remove Other category")).to_have_count(0)

            add_cat_input = settings_panel.get_by_label("Add Category")
            add_icon_input = settings_panel.get_by_label("Category Emoji")
            add_cat_input.fill("Hobbies")
            # Submitting without an emoji is rejected client-side.
            settings_panel.get_by_role("button", name="+ Add Category").click()
            expect(settings_panel.get_by_role("alert")).to_contain_text("Choose an emoji icon for this category.")
            expect(add_icon_input).to_have_attribute("aria-invalid", "true")
            add_icon_input.fill("🎨")
            settings_panel.get_by_role("button", name="+ Add Category").click()
            expect(settings_panel.get_by_role("status").filter(has_text='Added category "Hobbies".')).to_be_visible()
            expect(cat_list.locator(".settings-category-chip")).to_have_count(13)
            expect(cat_list.get_by_role("button", name="Remove Hobbies category")).to_be_visible()

            # Built-in and Other category emojis can be edited and persisted.
            cat_list.get_by_role("button", name="Edit Groceries emoji").click()
            edit_form = settings_panel.get_by_role("form", name='Edit emoji for Groceries')
            expect(edit_form).to_be_visible()
            edit_form.get_by_label('Emoji for "Groceries"').fill("🥕")
            edit_form.get_by_role("button", name="Save Emoji").click()
            expect(settings_panel.get_by_role("status").filter(has_text='Updated "Groceries" icon to 🥕.')).to_be_visible()

            cat_list.get_by_role("button", name="Edit Other emoji").click()
            other_edit_form = settings_panel.get_by_role("form", name='Edit emoji for Other')
            expect(other_edit_form).to_be_visible()
            other_edit_form.get_by_label('Emoji for "Other"').fill("📦")
            other_edit_form.get_by_role("button", name="Save Emoji").click()
            expect(settings_panel.get_by_role("status").filter(has_text='Updated "Other" icon to 📦.')).to_be_visible()

            # Duplicate category validation rejects case-insensitive match client-side.
            add_cat_input.fill("hobbies")
            add_icon_input.fill("🎯")
            settings_panel.get_by_role("button", name="+ Add Category").click()
            expect(settings_panel.get_by_role("alert")).to_contain_text('Category "hobbies" already exists')
            expect(add_cat_input).to_have_attribute("aria-invalid", "true")
            expect(add_cat_input).to_be_focused()
            add_cat_input.fill("")
            add_icon_input.fill("")

            # Reload and verify "Hobbies" and edited emojis persist.
            page.reload(wait_until="networkidle")
            settings_panel = page.locator("#panel-settings")
            cat_list = settings_panel.get_by_role("list", name="Group categories")
            expect(cat_list.locator(".settings-category-chip")).to_have_count(13)
            expect(cat_list.locator(".settings-category-name", has_text="Hobbies")).to_be_visible()
            expect(cat_list.get_by_role("button", name="Edit Groceries emoji")).to_contain_text("🥕")
            expect(cat_list.get_by_role("button", name="Edit Other emoji")).to_contain_text("📦")
            expect(cat_list.get_by_role("button", name="Edit Hobbies emoji")).to_contain_text("🎨")
            assert_no_horizontal_overflow(page, "desktop-light-settings-categories")
            page.mouse.move(0, 0)
            maybe_shot(page, shot_dir, "desktop-categories-settings-light.png", full_page=True)

            # 1b. Verify categories-only group_updated edits burst-group and record the category addition.
            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            cat_group = (
                page.locator(".activity-group-card")
                .filter(has_text="Alex updated group categories (3 changes)")
                .first
            )
            expect(cat_group).to_be_visible()
            expect(cat_group).to_contain_text("3× group updated")
            cat_group.get_by_role("button", name=re.compile(r"^Show 3 items")).click()
            cat_children = cat_group.locator(".activity-group-child")
            expect(cat_children).to_have_count(3)
            # Items are newest-first; the 3rd child is the original "Hobbies" category addition diff.
            add_row = cat_children.nth(2).locator(".activity-row")
            add_row.get_by_role("button", name=re.compile(r"^View details for ")).click()
            grp_panel = add_row.locator(".activity-detail-panel")
            diff_row = grp_panel.locator(".activity-diff-row")
            expect(diff_row).to_contain_text("Categories")
            expect(diff_row.locator(".activity-diff-before")).not_to_contain_text("Hobbies")
            expect(diff_row.locator(".activity-diff-after")).to_contain_text("Hobbies")

            # 1c. Switch to Ledger -> add an Auto-category expense ("Trader Joe's Groceries" -> Groceries).
            page.get_by_role("tab", name="Ledger").click()
            expect(page.locator("#panel-ledger")).to_be_visible()

            page.locator(".balance-card").get_by_role("button", name="+ Add Expense").click()
            add_dialog = page.locator("dialog[open]")
            expect(add_dialog).to_be_visible()
            add_dialog.get_by_label("Description").fill("Trader Joe's Groceries")
            add_dialog.get_by_label("Amount ($)").fill("48.50")
            # Keep Category as "" (Auto suggest) and submit.
            expect(add_dialog.locator("#add-exp-category")).to_have_value("")
            add_dialog.get_by_role("button", name="Add Expense").click()
            expect(add_dialog).to_have_count(0)

            tj_card = page.locator(".ledger-card").filter(has_text="Trader Joe's Groceries").first
            expect(tj_card).to_be_visible()
            expect(tj_card.locator(".badge-category")).to_have_text("Groceries")
            expect(tj_card).to_contain_text("🥕")

            # 1d. Add an expense with custom category "Hobbies" + freeform tag "#paint".
            page.locator(".balance-card").get_by_role("button", name="+ Add Expense").click()
            add_dialog = page.locator("dialog[open]")
            expect(add_dialog).to_be_visible()
            add_dialog.get_by_label("Description").fill("Watercolor Paint Kit")
            add_dialog.get_by_label("Amount ($)").fill("65.00")
            add_dialog.locator("#add-exp-category").select_option("Hobbies")
            add_dialog.get_by_role("button", name="More options").click()
            add_dialog.get_by_label("Tags (optional, comma-separated)").fill("paint")
            add_dialog.get_by_role("button", name="Add Expense").click()
            expect(add_dialog).to_have_count(0)

            hobby_card = page.locator(".ledger-card").filter(has_text="Watercolor Paint Kit").first
            expect(hobby_card).to_be_visible()
            expect(hobby_card.locator(".badge-category")).to_have_text("Hobbies")
            expect(hobby_card).to_contain_text("🎨")
            expect(hobby_card.locator(".badge").filter(has_text="#paint")).to_have_count(0)
            assert_no_horizontal_overflow(page, "desktop-light-ledger-categories")
            page.mouse.move(0, 0)
            maybe_shot(page, shot_dir, "desktop-categories-ledger-light.png", full_page=True)

            hobby_card.locator(".card-click").click()
            expect(page.get_by_role("heading", name="Watercolor Paint Kit")).to_be_visible()
            expect(page.locator(".detail-card .badge").filter(has_text="#paint")).to_be_visible()
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(hobby_card).to_be_visible()

            # 1e. Filter Ledger by Category "Hobbies" via unified multi-select popover and clear back to all.
            cat_filter = page.locator("#ledger-category-filter")
            cat_filter.click()
            ledger_cat_popover = page.get_by_role("dialog", name="Filter by category")
            ledger_cat_popover.get_by_role("checkbox", name="Hobbies").check()
            expect(page.locator(".ledger-card:not(.ledger-card-refund)").filter(has_text="Watercolor Paint Kit")).to_be_visible()
            expect(page.locator(".ledger-card:not(.ledger-card-refund)").filter(has_text="Trader Joe's Groceries")).to_have_count(0)

            ledger_cat_popover.get_by_role("button", name="Clear").click()
            expect(ledger_cat_popover).to_have_count(0)
            expect(page.locator(".ledger-card:not(.ledger-card-refund)").filter(has_text="Trader Joe's Groceries")).to_be_visible()
            expect(page.locator(".ledger-card:not(.ledger-card-refund)").filter(has_text="Watercolor Paint Kit")).to_be_visible()

            # 1f. Spending tab: verify Category Breakdown + Tag Breakdown, light & dark shots, interactive filtering.
            page.get_by_role("tab", name="Spending").click()
            spending_panel = page.locator("#panel-spending")
            expect(spending_panel.get_by_role("heading", name="Rolling Net Spending")).to_be_visible()
            expect(spending_panel.get_by_role("heading", name="Category Breakdown")).to_be_visible()
            expect(spending_panel.get_by_role("heading", name="Tag Breakdown")).to_be_visible()

            cat_trigger = spending_panel.locator("button.spending-category-trigger")
            tag_trigger = spending_panel.locator("button.spending-tag-trigger")
            expect(cat_trigger).to_be_visible()
            expect(tag_trigger).to_be_visible()

            cat_trigger.click()
            cat_popover = page.get_by_role("dialog", name="Filter by category")
            expect(cat_popover.get_by_role("checkbox", name="Hobbies")).to_be_visible()
            expect(cat_popover.get_by_role("checkbox", name="Groceries")).to_be_visible()
            page.keyboard.press("Escape")
            expect(cat_popover).to_be_hidden()

            tag_trigger.click()
            tag_popover = page.get_by_role("dialog", name="Filter by tag")
            expect(tag_popover.get_by_role("checkbox", name="#paint")).to_be_visible()
            page.keyboard.press("Escape")
            expect(tag_popover).to_be_hidden()

            net_stat = spending_panel.locator(".spending-stat-card-net .spending-stat-value")
            unfiltered_net = net_stat.inner_text()
            assert unfiltered_net != "$0.00", f"Expected non-zero unfiltered net spend, got {unfiltered_net}"

            assert_no_horizontal_overflow(page, "desktop-light-spending-categories")
            page.mouse.move(0, 0)
            maybe_shot(page, shot_dir, "desktop-categories-spending-light.png", full_page=True)

            # Dark mode check & screenshot on Spending tab.
            page.emulate_media(color_scheme="dark")
            page.wait_for_function("() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'")
            assert_no_horizontal_overflow(page, "desktop-dark-spending-categories")
            maybe_shot(page, shot_dir, "desktop-categories-spending-dark.png", full_page=True)
            page.emulate_media(color_scheme="light")
            page.wait_for_function("() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'")

            # Filter Spending by Category "Hobbies" -> Net Spend becomes $65.00 while other options remain selectable.
            cat_trigger.click()
            hobbies_checkbox = cat_popover.get_by_role("checkbox", name="Hobbies")
            hobbies_checkbox.click()
            expect(hobbies_checkbox).to_be_checked()
            expect(net_stat).to_have_text("$65.00")
            expect(spending_panel.get_by_role("button", name="Clear filters")).to_be_visible()
            # Filter options stay populated across the full unfiltered month.
            expect(cat_popover.get_by_role("checkbox", name="Groceries")).to_be_visible()
            page.keyboard.press("Escape")
            expect(cat_popover).to_be_hidden()

            # Combine with Tag filter "#paint" -> still $65.00.
            tag_trigger.click()
            paint_checkbox = tag_popover.get_by_role("checkbox", name="#paint")
            paint_checkbox.click()
            expect(paint_checkbox).to_be_checked()
            expect(net_stat).to_have_text("$65.00")
            if tag_popover.is_visible():
                page.keyboard.press("Escape")

            # Clear filters -> restores full unfiltered Net Spend.
            spending_panel.get_by_role("button", name="Clear filters").click()
            expect(cat_trigger).to_have_text("All categories")
            expect(tag_trigger).to_have_text("All tags")
            expect(spending_panel.get_by_role("button", name="Clear filters")).to_have_count(0)
            expect(net_stat).to_have_text(unfiltered_net)

            # Clicking bars inside Category Breakdown and Tag Breakdown toggles filtering via aria-pressed.
            cat_breakdown_card = spending_panel.locator("article.card").filter(
                has=page.get_by_role("heading", name="Category Breakdown")
            )
            tag_breakdown_card = spending_panel.locator("article.card").filter(
                has=page.get_by_role("heading", name="Tag Breakdown")
            )
            hobbies_cat_bar = cat_breakdown_card.locator(".spending-bar-btn").filter(has_text="Hobbies").first
            hobbies_cat_bar.click()
            expect(hobbies_cat_bar).to_have_attribute("aria-pressed", "true")
            expect(net_stat).to_have_text("$65.00")

            paint_tag_bar = tag_breakdown_card.locator(".spending-bar-btn").filter(has_text="#paint").first
            paint_tag_bar.click()
            expect(paint_tag_bar).to_have_attribute("aria-pressed", "true")
            expect(net_stat).to_have_text("$65.00")

            spending_panel.get_by_role("button", name="Clear filters").click()
            expect(hobbies_cat_bar).to_have_attribute("aria-pressed", "false")
            expect(paint_tag_bar).to_have_attribute("aria-pressed", "false")
            expect(net_stat).to_have_text(unfiltered_net)

            # 1g. Edit an expense's category in ItemDetailView ("Trader Joe's Groceries": Groceries -> Dining).
            page.get_by_role("tab", name="Ledger").click()
            page.get_by_role("button", name="Trader Joe's Groceries").first.click()
            expect(page.get_by_role("heading", name="Complete Item History")).to_be_visible()
            expect(page.locator(".badge-category").first).to_have_text("Groceries")
            page.get_by_role("button", name="Edit", exact=True).click()
            page.locator("#edit-category").select_option("Dining")
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Edit Expense, Payer & Split")).to_have_count(0)
            expect(page.locator(".badge-category").first).to_have_text("Dining")
            page.get_by_role("button", name="← Back to Ledger").click()

            expect(
                page.locator(".ledger-card").filter(has_text="Trader Joe's Groceries").first.locator(".badge-category")
            ).to_have_text("Dining")

            # 1h. Remove custom category "Hobbies" from Group Settings, then edit an unrelated field on
            #     "Watercolor Paint Kit" to verify its archived "Hobbies" category is preserved!
            page.get_by_role("tab", name="Settings").click()
            settings_panel = page.locator("#panel-settings")
            settings_panel.get_by_role("button", name="Remove Hobbies category").click()
            confirm_cat = page.get_by_role("dialog", name="Remove category?")
            expect(confirm_cat).to_be_visible()
            expect(confirm_cat.get_by_role("button", name="Cancel")).to_be_focused()
            confirm_cat.get_by_role("button", name="Cancel").click()
            expect(confirm_cat).to_be_hidden()
            expect(settings_panel.get_by_role("button", name="Remove Hobbies category")).to_be_visible()
            settings_panel.get_by_role("button", name="Remove Hobbies category").click()
            confirm_cat = page.get_by_role("dialog", name="Remove category?")
            confirm_cat.get_by_role("button", name="Remove Category").click()
            expect(confirm_cat).to_be_hidden()
            expect(settings_panel.get_by_role("status").filter(has_text='Removed category "Hobbies".')).to_be_visible()
            expect(settings_panel.get_by_role("button", name="Remove Hobbies category")).to_have_count(0)

            page.get_by_role("tab", name="Ledger").click()
            hobby_card = page.locator(".ledger-card").filter(has_text="Watercolor Paint Kit").first
            expect(hobby_card.locator(".badge-category")).to_have_text("Hobbies")
            page.get_by_role("button", name="Watercolor Paint Kit").first.click()
            expect(page.get_by_role("heading", name="Complete Item History")).to_be_visible()
            page.get_by_role("button", name="Edit", exact=True).click()

            edit_cat_select = page.locator("#edit-category")
            expect(edit_cat_select).to_have_value("Hobbies")
            expect(edit_cat_select.locator('option[value="Hobbies"]')).to_have_text("Hobbies (archived)")

            # Change description without touching category -> category stays "Hobbies".
            page.get_by_label("Description").fill("Watercolor Brushes & Kit")
            page.get_by_role("button", name="Save Changes").click()
            expect(page.get_by_text("Edit Expense, Payer & Split")).to_have_count(0)
            expect(page.get_by_role("heading", name="Watercolor Brushes & Kit")).to_be_visible()
            expect(page.locator(".badge-category").first).to_have_text("Hobbies")
            page.get_by_role("button", name="← Back to Ledger").click()

            updated_hobby = page.locator(".ledger-card").filter(has_text="Watercolor Brushes & Kit").first
            expect(updated_hobby).to_be_visible()
            expect(updated_hobby.locator(".badge-category")).to_have_text("Hobbies")

            # Verify removed category "Hobbies" still appears in SpendingView for the older expense.
            page.get_by_role("tab", name="Spending").click()
            spending_panel = page.locator("#panel-spending")
            expect(spending_panel.get_by_role("heading", name="Category Breakdown")).to_be_visible()
            cat_breakdown_card = spending_panel.locator("article.card").filter(
                has=page.get_by_role("heading", name="Category Breakdown")
            )
            expect(cat_breakdown_card.locator(".spending-bar-btn").filter(has_text="Hobbies").first).to_contain_text(
                "$65.00"
            )
            cat_trigger = spending_panel.locator("button.spending-category-trigger")
            cat_trigger.click()
            cat_popover = page.get_by_role("dialog", name="Filter by category")
            expect(cat_popover.get_by_role("checkbox", name="Hobbies")).to_be_visible()
            page.keyboard.press("Escape")
            expect(cat_popover).to_be_hidden()

            ctx.close()

            # --- 2. Mobile (390x844): zero horizontal overflow across Ledger, Settings, and Spending ---
            mob_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mob_page = mob_ctx.new_page()
            attach_error_listeners(
                mob_page,
                console_errors,
                page_errors,
                bad_responses=bad_responses,
                fail_on_http_statuses=(403, 404),
            )

            mob_page.goto(base_url, wait_until="networkidle")
            mob_page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(mob_page.locator(".balance-card")).to_be_visible()
            assert_no_horizontal_overflow(mob_page, "mobile-ledger-categories")

            mob_page.get_by_role("tab", name="Settings").click()
            expect(mob_page.locator("#panel-settings").get_by_role("heading", name="Categories")).to_be_visible()
            assert_no_horizontal_overflow(mob_page, "mobile-settings-categories")

            mob_page.get_by_role("tab", name="Spending").click()
            mob_spending = mob_page.locator("#panel-spending")
            expect(mob_spending.get_by_role("heading", name="Category Breakdown")).to_be_visible()
            expect(mob_spending.get_by_role("heading", name="Tag Breakdown")).to_be_visible()
            assert_no_horizontal_overflow(mob_page, "mobile-spending-categories")
            maybe_shot(mob_page, shot_dir, "mobile-categories-spending.png", full_page=True)

            mob_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"
    assert not bad_responses, f"Unexpected 403/404 responses: {bad_responses}"


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-categories-") as srv:
        run_tests(srv.base_url, shot_dir)
        print("OK: Exclusive Categories & Spending Filter E2E passed.")


def test_categories_ui() -> None:
    main()


if __name__ == "__main__":
    main()
