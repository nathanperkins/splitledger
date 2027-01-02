#!/usr/bin/env python3
"""Playwright E2E tests for resuming/reactivating stopped recurring bills (#553)."""

from __future__ import annotations

import pathlib

from playwright.sync_api import Page, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def save_shot(page: Page, shot_dir: pathlib.Path, filename: str, *, full_page: bool = True) -> None:
    maybe_shot(page, shot_dir, filename, full_page=full_page)


def sign_in_demo_alex(page: Page, base_url: str) -> None:
    page.goto(base_url, wait_until="networkidle")
    page.get_by_role("button", name="Alex").click()
    expect(page.locator(".balance-amount")).to_be_visible()


def run_tests(base_url: str, shot_dir: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()
        try:
            # --- Desktop Light (1280x860): stop -> cancel/Escape -> validation -> resume -> detail -> exact split ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            sign_in_demo_alex(page, base_url)
            page.get_by_role("tab", name="Recurring").click()
            expect(page.locator("#panel-recurring")).to_be_visible()
            rec_section = page.locator("#recurring-bills-section")
            expect(rec_section).to_be_visible()

            # PG&E starts active with 3 linked expenses.
            pge_active = rec_section.locator(".recurring-row").filter(has_text="PG&E")
            expect(pge_active).to_be_visible()
            expect(pge_active.locator(".badge", has_text="3 linked")).to_be_visible()

            # Stop PG&E and verify the confirmation dialog explains linked history stays intact.
            pge_active.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog).to_be_visible()
            expect(stop_dialog).to_contain_text("Existing linked expenses will remain attached")
            expect(stop_dialog).to_contain_text("resume this schedule later")
            stop_dialog.get_by_role("button", name="Stop repeating").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # Verify PG&E moves under Stopped Recurring Bills with 3 linked badge and Resume button.
            expect(rec_section.locator(".recurring-row").filter(has_text="PG&E")).to_have_count(0)
            pge_stopped = rec_section.locator(".recurring-stopped-row").filter(has_text="PG&E")
            expect(pge_stopped).to_be_visible()
            expect(pge_stopped.locator(".badge", has_text="Stopped")).to_be_visible()
            expect(pge_stopped.locator(".badge", has_text="3 linked")).to_be_visible()
            expect(pge_stopped.get_by_role("button", name="Resume Electric & Gas — PG&E")).to_be_visible()
            # Ensure no button is nested inside another button in stopped rows.
            expect(pge_stopped.locator("button button")).to_have_count(0)
            assert_no_horizontal_overflow(page, "recurring-stopped-before-resume")
            save_shot(page, shot_dir, "recurring-stopped-before-resume.png", full_page=True)

            # Cancel and Escape dismiss Resume dialog without mutating stopped state.
            pge_stopped.get_by_role("button", name="Resume Electric & Gas — PG&E").click()
            resume_dialog = page.locator("dialog[open]")
            expect(resume_dialog).to_be_visible()
            resume_dialog.get_by_role("button", name="Cancel").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(pge_stopped).to_be_visible()

            pge_stopped.get_by_role("button", name="Resume Electric & Gas — PG&E").click()
            resume_dialog = page.locator("dialog[open]")
            expect(resume_dialog).to_be_visible()
            page.keyboard.press("Escape")
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(pge_stopped).to_be_visible()

            # Open Resume dialog, verify inline validation for blank date & malformed multi-dot amount.
            pge_stopped.get_by_role("button", name="Resume Electric & Gas — PG&E").click()
            resume_dialog = page.locator("dialog[open]")
            expect(resume_dialog).to_be_visible()
            expect(resume_dialog).to_contain_text("Keeps all 3 linked expenses on this same schedule.")

            date_input = resume_dialog.get_by_label("Next due date")
            amount_input = resume_dialog.get_by_label("Expected amount ($)")
            date_input.fill("")
            expect(resume_dialog).to_contain_text("Choose the next due date to continue this schedule.")
            resume_dialog.get_by_role("button", name="Resume repeating").click()
            expect(resume_dialog.get_by_role("alert")).to_contain_text("Enter a valid next due date")

            date_input.fill("2027-02-15")
            amount_input.fill("1.2.3")
            resume_dialog.get_by_role("button", name="Resume repeating").click()
            expect(resume_dialog.get_by_role("alert")).to_contain_text("at most one decimal point")

            # Valid date & updated amount resume cleanly.
            amount_input.fill("108.50")
            save_shot(page, shot_dir, "recurring-resume-dialog.png", full_page=False)

            resume_dialog.get_by_role("button", name="Resume repeating").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            # Status banner confirms reactivation and PG&E returns to Active with all 3 linked intact.
            expect(rec_section.get_by_role("status").filter(has_text="Resumed")).to_be_visible()
            expect(rec_section.locator(".recurring-stopped-row").filter(has_text="PG&E")).to_have_count(0)
            pge_resumed = rec_section.locator(".recurring-row").filter(has_text="PG&E")
            expect(pge_resumed).to_be_visible()
            expect(pge_resumed.locator(".badge", has_text="3 linked")).to_be_visible()
            expect(pge_resumed).to_contain_text("$108.50")
            assert_no_horizontal_overflow(page, "recurring-resumed-active")
            save_shot(page, shot_dir, "recurring-resumed-active.png", full_page=True)

            # Open detail view to confirm linked instances and updated expected amount.
            pge_resumed.locator(".recurring-row-trigger").click()
            expect(page.locator("#recurring-detail-title")).to_contain_text("Electric & Gas")
            expect(page.locator(".detail-total")).to_have_text("$108.50")
            expect(page.locator(".recurring-instance-row")).to_have_count(3)
            expect(page.locator(".detail-header .badge", has_text="Active")).to_be_visible()

            # Stop from detail view -> verify Resume repeating primary button in detail header -> resume again.
            page.get_by_role("button", name="Stop repeating").click()
            stop_dialog = page.locator("dialog[open]")
            expect(stop_dialog).to_be_visible()
            stop_dialog.get_by_role("button", name="Stop repeating").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page.locator(".detail-actions").get_by_role("button", name="Resume repeating")).to_be_visible()

            page.locator(".detail-actions").get_by_role("button", name="Resume repeating").click()
            resume_dialog = page.locator("dialog[open]")
            expect(resume_dialog).to_be_visible()
            expect(resume_dialog).to_contain_text("Keeps all 3 linked expenses on this same schedule.")
            resume_dialog.get_by_role("button", name="Resume repeating").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page.locator(".detail-header .badge", has_text="Active")).to_be_visible()
            expect(page.locator(".recurring-instance-row")).to_have_count(3)
            expect(page.get_by_role("button", name="Edit Rule")).to_be_visible()

            # Seed an exact-split recurring rule via API, stop it, and verify disabled amount + Edit Rule hint.
            groups_resp = page.request.get(f"{base_url}/api/groups")
            assert groups_resp.status == 200, f"GET /api/groups failed: {groups_resp.status}"
            groups_data = groups_resp.json()
            group_id = next(g["id"] for g in groups_data["groups"] if g["name"] == "Household")
            detail_resp = page.request.get(f"{base_url}/api/groups/{group_id}")
            assert detail_resp.status == 200, f"GET group detail failed: {detail_resp.status}"
            members = detail_resp.json()["members"]
            m1, m2 = members[0]["id"], members[1]["id"]
            exact_resp = page.request.post(
                f"{base_url}/api/groups/{group_id}/recurring",
                data={
                    "payee": "Exact Split Utility",
                    "amount_minor": 6000,
                    "paid_by_user_id": m1,
                    "split_mode": "exact",
                    "exact_minor": {m1: 4000, m2: 2000},
                    "frequency": "monthly",
                    "next_run_date": "2027-03-01",
                },
            )
            assert exact_resp.status == 201, f"create exact rule failed: {exact_resp.status} {exact_resp.text()}"
            exact_rule_id = exact_resp.json()["id"]
            stop_exact_resp = page.request.delete(f"{base_url}/api/groups/{group_id}/recurring/{exact_rule_id}")
            assert stop_exact_resp.status == 200, f"stop exact rule failed: {stop_exact_resp.status}"

            page.get_by_role("button", name="← Back to Recurring").click()
            page.reload(wait_until="networkidle")
            page.get_by_role("tab", name="Recurring").click()
            exact_stopped = page.locator(".recurring-stopped-row").filter(has_text="Exact Split Utility")
            expect(exact_stopped).to_be_visible()
            exact_stopped.get_by_role("button", name="Resume Exact Split Utility").click()
            exact_dialog = page.locator("dialog[open]")
            expect(exact_dialog).to_be_visible()
            expect(exact_dialog.get_by_label("Expected amount ($)")).to_be_disabled()
            expect(exact_dialog).to_contain_text("Edit Rule")
            exact_dialog.get_by_role("button", name="Cancel").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            ctx.close()

            # --- Mobile Light (390x844, coarse touch pointer): verify overflow & >=44px Resume button ---
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                color_scheme="light",
                has_touch=True,
                is_mobile=True,
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            sign_in_demo_alex(mpage, base_url)
            mpage.get_by_role("tab", name="Recurring").click()
            expect(mpage.locator("#panel-recurring")).to_be_visible()
            m_stopped = mpage.locator(".recurring-stopped-row").filter(has_text="Exact Split Utility")
            expect(m_stopped).to_be_visible()
            m_resume_btn = m_stopped.get_by_role("button", name="Resume Exact Split Utility")
            expect(m_resume_btn).to_be_visible()
            assert_no_horizontal_overflow(mpage, "mobile-recurring-stopped-resume")
            box = m_resume_btn.bounding_box()
            assert box is not None and box["height"] >= 44, (
                f"Expected mobile Resume button height >= 44px, got {box}"
            )
            mctx.close()

            assert not console_errors, f"Unexpected console errors: {console_errors}"
            assert not page_errors, f"Unexpected page errors: {page_errors}"
        finally:
            browser.close()


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(
        temp_prefix="splitledger-e2e-rec-resume-",
        db_name="test.db",
    ) as srv:
        run_tests(srv.base_url, shot_dir)
        print(f"PASS: e2e/test_recurring_resume.py (screenshots: {shot_dir})")


def test_recurring_resume() -> None:
    main()


if __name__ == "__main__":
    main()
