#!/usr/bin/env python3
"""Playwright E2E tests for Rolling 30/90/365-day Spending period and Rolling 30d default view."""

from __future__ import annotations

import datetime
import re
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def run() -> None:
    shot_dir = get_shot_dir()

    with run_server(
        temp_prefix="splitledger_e2e_spending_rolling_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()
            ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="dark")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
            expect(alex_btn).to_be_visible()
            alex_btn.click()
            page.wait_for_load_state("networkidle")

            local_today_str = page.evaluate(
                "() => { const d = new Date(); return `${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,'0')}-${String(d.getDate()).padStart(2,'0')}`; }"
            )
            today = datetime.date.fromisoformat(local_today_str)
            d_recent = (today - datetime.timedelta(days=3)).isoformat()
            d_old_60 = (today - datetime.timedelta(days=60)).isoformat()
            d_old_200 = (today - datetime.timedelta(days=200)).isoformat()

            dev_users = page.request.get(f"{base_url}/api/auth/dev-users").json()["users"]
            alex = next(u for u in dev_users if u["name"].startswith("Alex"))
            sam = next(u for u in dev_users if u["name"].startswith("Sam"))

            grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={
                    "name": "Rolling E2E",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            for payee, amt, dt, cat in [
                ("Fresh Market", 5000, d_recent, "Groceries"),
                ("Hotel Pine", 8000, d_old_60, "Travel"),
                ("Hardware Co", 12000, d_old_200, "Household"),
            ]:
                r = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "payee": payee,
                        "description": payee,
                        "amount_minor": amt,
                        "expense_date": dt,
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "category": cat,
                    },
                )
                assert r.status == 201, r.text()

            # 1. Default landing is Rolling 30 days ending today.
            page.goto(f"{base_url}/groups/{gid}/spending", wait_until="networkidle")
            expect(page.locator("#spending-heading")).to_have_text("Rolling Net Spending")
            expect(page.get_by_role("button", name="Rolling", exact=True)).to_have_attribute("aria-pressed", "true")
            expect(page.get_by_role("button", name="30d", exact=True)).to_have_attribute("aria-pressed", "true")
            expect(page.locator(".month-picker-label strong")).to_have_text("Last 30 days")
            expect(page.get_by_role("button", name="Next rolling period")).to_be_disabled()
            assert urlparse(page.url).path == f"/groups/{gid}/spending"
            assert urlparse(page.url).query == ""
            expect(page.locator(".spending-stat-card-net .spending-stat-value")).to_have_text("$50.00")
            expect(page.locator('[data-spending-card-id="wrapped"]')).to_have_count(0)
            # Non-clickable range bars (6 buckets for 30d).
            static_bars = page.locator("div.spending-trend-col.is-static[role='img']")
            expect(static_bars).to_have_count(6)
            expect(page.locator("button.spending-trend-col")).to_have_count(0)

            # 2. Switch to 90d -> Highlights visible, $130.00 net, 6 static bars.
            page.get_by_role("button", name="90d", exact=True).click()
            page.wait_for_load_state("networkidle")
            expect(page.locator(".month-picker-label strong")).to_have_text("Last 90 days")
            expect(page.locator(".spending-stat-card-net .spending-stat-value")).to_have_text("$130.00")
            expect(page.locator('[data-spending-card-id="wrapped"]')).to_be_visible()
            qs90 = parse_qs(urlparse(page.url).query)
            assert qs90.get("period") == ["rolling"] and qs90.get("days") == ["90"], qs90

            # 3. Step back one 90d block -> heading changes to Rolling 90 days, Next enabled, net spend updates to $0.00.
            page.get_by_role("button", name="Previous rolling period").click()
            page.wait_for_load_state("networkidle")
            expect(page.locator(".month-picker-label strong")).to_have_text("Rolling 90 days")
            expect(page.locator(".spending-stat-card-net .spending-stat-value")).to_have_text("$0.00")
            expect(page.get_by_role("button", name="Next rolling period")).to_be_enabled()
            qs_prev = parse_qs(urlparse(page.url).query)
            expected_prev_to = (today - datetime.timedelta(days=90)).isoformat()
            assert qs_prev.get("to") == [expected_prev_to], qs_prev
            # Step forward back to today -> Next disabled again.
            page.get_by_role("button", name="Next rolling period").click()
            page.wait_for_load_state("networkidle")
            expect(page.locator(".month-picker-label strong")).to_have_text("Last 90 days")
            expect(page.get_by_role("button", name="Next rolling period")).to_be_disabled()

            # 4. Switch to 365d -> $250.00 net, 12 static bars with aria-label, Highlights visible.
            page.get_by_role("button", name="365d", exact=True).click()
            page.wait_for_load_state("networkidle")
            expect(page.locator(".spending-stat-card-net .spending-stat-value")).to_have_text("$250.00")
            bars_365 = page.locator("div.spending-trend-col.is-static[role='img']")
            expect(bars_365).to_have_count(12)
            assert bars_365.first.get_attribute("aria-label"), "Expected aria-label on static trend bar"
            bars_365.first.focus()
            expect(bars_365.first).to_be_focused()
            expect(page.locator('[data-spending-card-id="wrapped"]')).to_be_visible()
            maybe_shot(page, shot_dir, "spending-rolling-365d-desktop.png", full_page=False)

            # 5. Export dialog sends rolling days + to in CSV download request.
            page.get_by_role("button", name="30d", exact=True).click()
            page.wait_for_load_state("networkidle")
            export_urls: list[str] = []
            page.on("request", lambda req: export_urls.append(req.url) if "/spending/export?" in req.url else None)
            page.get_by_role("button", name=re.compile(r"^Export\b")).click()
            page.get_by_role("button", name="Export CSV").click()
            expect(page.get_by_role("dialog", name="Export Spending CSV")).to_be_visible()
            with page.expect_download():
                page.get_by_role("button", name="Download CSV").click()
            assert export_urls, "Expected /spending/export request"
            exp_qs = parse_qs(urlparse(export_urls[-1]).query)
            assert exp_qs.get("period") == ["rolling"] and exp_qs.get("days") == ["30"] and exp_qs.get("to") == [local_today_str], exp_qs

            # 6. Future ?to= clamps out of the URL bar on bootstrap and popstate.
            page.goto(f"{base_url}/groups/{gid}/spending?period=rolling&days=30&to=2099-01-01", wait_until="networkidle")
            expect(page.locator(".month-picker-label strong")).to_have_text("Last 30 days")
            assert urlparse(page.url).query == "", f"Expected future ?to= clamped from URL, got {page.url}"

            # 7. Legacy ?month=, ?quarter=, and ?year= omitting period= infer correctly.
            page.goto(f"{base_url}/groups/{gid}/spending?month=2026-12", wait_until="networkidle")
            expect(page.locator("#spending-heading")).to_have_text("Monthly Net Spending")
            expect(page.get_by_role("button", name="Monthly", exact=True)).to_have_attribute("aria-pressed", "true")
            page.goto(f"{base_url}/groups/{gid}/spending?quarter=2026-Q3", wait_until="networkidle")
            expect(page.locator("#spending-heading")).to_have_text("Quarterly Net Spending")
            page.goto(f"{base_url}/groups/{gid}/spending?year=2026", wait_until="networkidle")
            expect(page.locator("#spending-heading")).to_have_text("Yearly Net Spending")
            page.go_back(wait_until="networkidle")
            expect(page.locator("#spending-heading")).to_have_text("Quarterly Net Spending")
            ctx.close()

            # 8. Mobile viewport (390px) with touch targets and zero horizontal overflow on 30d and 365d.
            mctx = browser.new_context(
                viewport={"width": 390, "height": 844},
                has_touch=True,
                is_mobile=True,
                color_scheme="dark",
            )
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name=re.compile(r"^Alex\b")).click()
            mpage.wait_for_load_state("networkidle")
            mpage.goto(f"{base_url}/groups/{gid}/spending", wait_until="networkidle")
            expect(mpage.locator("#spending-heading")).to_have_text("Rolling Net Spending")
            for btn in [
                mpage.get_by_role("button", name="Rolling", exact=True),
                mpage.get_by_role("button", name="30d", exact=True),
                mpage.get_by_role("button", name="90d", exact=True),
                mpage.get_by_role("button", name="365d", exact=True),
                mpage.get_by_role("button", name="Previous rolling period"),
                mpage.get_by_role("button", name="Next rolling period"),
            ]:
                box = btn.bounding_box()
                assert box is not None and box["height"] >= 43.5, f"Touch target too small: {box}"
            overflow = mpage.evaluate("() => document.documentElement.scrollWidth - window.innerWidth")
            assert overflow <= 0, f"Mobile horizontal overflow on 30d: {overflow}px"
            maybe_shot(mpage, shot_dir, "spending-rolling-mobile.png", full_page=False)
            mpage.get_by_role("button", name="365d", exact=True).click()
            mpage.wait_for_load_state("networkidle")
            overflow365 = mpage.evaluate("() => document.documentElement.scrollWidth - window.innerWidth")
            assert overflow365 <= 0, f"Mobile horizontal overflow on 365d: {overflow365}px"
            mctx.close()
            browser.close()

        assert not console_errors, f"Console errors: {console_errors}"
        assert not page_errors, f"Page errors: {page_errors}"


if __name__ == "__main__":
    run()
