#!/usr/bin/env python3
"""Playwright E2E tests for zero-LLM Spending Insights (Biggest Movers, Pace & Projection, Category deltas, Trend Avg Line, Mobile Auto-Scroll) (#355)."""

from __future__ import annotations

import calendar
import datetime
import re
import time

from playwright.sync_api import Page, expect, sync_playwright

from harness import attach_error_listeners, get_shot_dir, maybe_shot, run_server


def shift_ym(year: int, month: int, delta: int) -> str:
    idx = year * 12 + (month - 1) + delta
    return f"{idx // 12:04d}-{(idx % 12) + 1:02d}"


def round_half_away_div(num: int, den: int) -> int:
    neg = num < 0
    anum = abs(num)
    q, r = divmod(anum, den)
    if r * 2 >= den:
        q += 1
    return -q if neg else q


def fmt_usd(minor: int) -> str:
    sign = "-" if minor < 0 else ""
    amt = abs(minor)
    return f"{sign}${amt // 100:,}.{amt % 100:02d}"


def assert_mobile_containment(page: Page, context: str) -> None:
    doc_overflow = page.evaluate(
        "document.documentElement.scrollWidth - document.documentElement.clientWidth"
    )
    assert doc_overflow <= 1, f"Unexpected document overflow on 390px {context}: {doc_overflow}px"
    card_overflows = page.evaluate(
        """() => Array.from(document.querySelectorAll('.card'))
            .map((el) => ({
                label: el.getAttribute('aria-labelledby') || el.querySelector('h2,h3')?.textContent?.trim() || el.className,
                overflow: el.scrollWidth - el.clientWidth
            }))
            .filter((c) => c.overflow > 1)"""
    )
    assert not card_overflows, f"Unexpected per-card overflow on 390px {context}: {card_overflows}"


def assert_avg_line_aligned(page: Page, context: str) -> None:
    layer_box = page.locator(".spending-trend-avg-layer").bounding_box()
    plot_box = page.locator(".spending-trend-plot").first.bounding_box()
    assert layer_box is not None and plot_box is not None, f"Missing chart bounds in {context}"
    assert abs(layer_box["y"] - plot_box["y"]) <= 2.0, (
        f"avg layer top {layer_box['y']} misaligned with plot top {plot_box['y']} ({context})"
    )
    assert abs(layer_box["height"] - plot_box["height"]) <= 2.0, (
        f"avg layer height {layer_box['height']} misaligned with plot height {plot_box['height']} ({context})"
    )
    cols = page.evaluate(
        """() => {
            const layer = document.querySelector('.spending-trend-avg-layer');
            const items = Array.from(document.querySelectorAll('.spending-trend-col'));
            if (!layer || items.length === 0) return null;
            const lr = layer.getBoundingClientRect();
            const rects = items.map((el) => {
                const r = el.getBoundingClientRect();
                return { left: r.left, right: r.right, width: r.width };
            });
            return {
                layerLeft: lr.left,
                layerRight: lr.right,
                firstLeft: rects[0].left,
                lastRight: rects[rects.length - 1].right,
                minWidth: Math.min(...rects.map((r) => r.width)),
                count: rects.length,
            };
        }"""
    )
    assert cols is not None, f"Missing trend columns in {context}"
    assert cols["layerLeft"] <= cols["firstLeft"] + 2.0, (
        f"avg layer left {cols['layerLeft']} starts after first col {cols['firstLeft']} ({context})"
    )
    assert cols["layerRight"] >= cols["lastRight"] - 2.0, (
        f"avg layer right {cols['layerRight']} ends before last col {cols['lastRight']} ({context})"
    )
    assert cols["minWidth"] >= 30.0, (
        f"trend column collapsed (minWidth={cols['minWidth']}) in {context}"
    )


def run() -> None:
    shot_dir = get_shot_dir()

    today = datetime.datetime.now(datetime.timezone.utc).date()
    curr_ym = today.strftime("%Y-%m")
    prev_ym = shift_ym(today.year, today.month, -1)
    prev2_ym = shift_ym(today.year, today.month, -2)
    days_elapsed = today.day
    days_in_month = calendar.monthrange(today.year, today.month)[1]
    curr_net = 28000  # Groceries $220 + Utilities $60
    daily_avg = round_half_away_div(curr_net, days_elapsed)
    projected = round_half_away_div(curr_net * days_in_month, days_elapsed)
    rolling_avg = 24000  # (12000 + 36000) / 2
    delta_vs_avg = projected - rolling_avg

    with run_server(
        temp_prefix="splitledger_e2e_spending_insights_",
        extra_env={"SEED_DEMO_DATA": "true"},
    ) as srv:
        base_url = srv.base_url
        console_errors: list[str] = []
        page_errors: list[str] = []

        with sync_playwright() as p:
            browser = p.chromium.launch()
            ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
            expect(alex_btn).to_be_visible()
            alex_btn.click()
            page.wait_for_load_state("networkidle")

            dev_users_resp = page.request.get(f"{base_url}/api/auth/dev-users")
            assert dev_users_resp.ok, dev_users_resp.text()
            dev_users = dev_users_resp.json()["users"]
            alex = next(u for u in dev_users if u["name"].startswith("Alex"))
            sam = next(u for u in dev_users if u["name"].startswith("Sam"))

            grp_resp = page.request.post(
                f"{base_url}/api/groups",
                data={
                    "name": "Insights E2E Group",
                    "member_ids": [sam["id"]],
                    "simplify_debts": False,
                },
            )
            assert grp_resp.status == 201, grp_resp.text()
            gid = grp_resp.json()["id"]

            def add_exp(payee: str, desc: str, amount_minor: int, date: str, category: str) -> None:
                r = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "payee": payee,
                        "description": desc,
                        "amount_minor": amount_minor,
                        "expense_date": date,
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "category": category,
                    },
                )
                assert r.status == 201, r.text()

            # Two prior closed months for rolling average and trend line.
            add_exp("Market", "Two months ago groceries", 12000, f"{prev2_ym}-10", "Groceries")
            add_exp("Bistro", "Prior month dining", 20000, f"{prev_ym}-05", "Dining")
            add_exp("Market", "Prior month groceries", 10000, f"{prev_ym}-12", "Groceries")
            add_exp("Power Co", "Prior month utilities", 6000, f"{prev_ym}-15", "Utilities")

            # Current month (Dining drops $200 -> $0; Groceries rises $100 -> $220; Utilities unchanged at $60).
            add_exp("Market", "Current month groceries", 22000, f"{curr_ym}-01", "Groceries")
            add_exp("Power Co", "Current month utilities", 6000, f"{curr_ym}-01", "Utilities")

            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={curr_ym}", wait_until="networkidle")

            # Pace & Projection card visible on current UTC month with exact computed values.
            pace_card = page.get_by_role("article", name="Monthly Pace")
            expect(pace_card).to_be_visible()
            expect(pace_card).to_contain_text(f"Day {days_elapsed} of {days_in_month}")
            expect(pace_card).to_contain_text(f"{fmt_usd(daily_avg)}/day")
            expect(pace_card).to_contain_text(f"on pace for {fmt_usd(projected)}")
            expect(pace_card).to_contain_text(f"vs {fmt_usd(rolling_avg)} 2-mo avg")
            if delta_vs_avg > 0:
                expect(pace_card).to_contain_text(f"(+{fmt_usd(delta_vs_avg)} above)")
            elif delta_vs_avg < 0:
                expect(pace_card).to_contain_text(f"(-{fmt_usd(abs(delta_vs_avg))} below)")
            else:
                expect(pace_card).to_contain_text("(on avg)")
            progressbar = pace_card.get_by_role("progressbar", name="Month elapsed")
            expect(progressbar).to_be_visible()
            expect(progressbar).to_have_attribute("aria-valuenow", str(days_elapsed))
            expect(progressbar).to_have_attribute("aria-valuemax", str(days_in_month))

            # Biggest Movers strip shows Dining (-$200) and Groceries (+$120) with emoji icons, excludes unchanged Utilities.
            movers_card = page.get_by_role("article", name="Biggest Movers")
            expect(movers_card).to_be_visible()
            chips = movers_card.locator(".spending-mover-chip")
            expect(chips).to_have_count(2)
            expect(chips.nth(0)).to_contain_text("🍽️")
            expect(chips.nth(0)).to_contain_text("Dining")
            expect(chips.nth(0)).to_contain_text("-$200.00")
            expect(chips.nth(0)).to_contain_text("-100.0%")
            expect(chips.nth(1)).to_contain_text("🛒")
            expect(chips.nth(1)).to_contain_text("Groceries")
            expect(chips.nth(1)).to_contain_text("+$120.00")
            expect(chips.nth(1)).to_contain_text("+120.0%")

            # Category Breakdown shows inline delta on Groceries (+$120.00).
            cat_card = page.locator("article", has=page.get_by_role("heading", name="Category Breakdown"))
            expect(cat_card).to_contain_text("+$120.00")

            # Dashed rolling-average reference line rendered inside Spending Trends chart track.
            avg_line = page.locator(".spending-trend-avg-line")
            expect(avg_line).to_be_visible()
            expect(avg_line).to_contain_text("Avg")
            assert_avg_line_aligned(page, "desktop current month")

            maybe_shot(page, shot_dir, "spending_insights_desktop.png", full_page=True)

            # Clicking Groceries mover chip filters to Groceries, hides Biggest Movers strip,
            # keeps Monthly Pace and Groceries-scoped delta visible.
            chips.nth(1).click()
            expect(page.get_by_role("article", name="Matching Expenses & Refunds")).to_contain_text(
                "Current month groceries"
            )
            expect(page.get_by_role("article", name="Biggest Movers")).to_have_count(0)
            expect(page.get_by_role("article", name="Monthly Pace")).to_be_visible()
            expect(cat_card).to_contain_text("+$120.00")

            # Clear filters restores Biggest Movers strip.
            page.get_by_role("button", name="Clear filters").click()
            expect(page.get_by_role("article", name="Biggest Movers")).to_be_visible()

            # Mobile viewport (390x844) on current month: verify zero overflow and exact avg line alignment.
            page.set_viewport_size({"width": 390, "height": 844})
            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={curr_ym}", wait_until="networkidle")
            expect(page.get_by_role("article", name="Monthly Pace")).to_be_visible()
            expect(page.get_by_role("article", name="Biggest Movers")).to_be_visible()
            assert_mobile_containment(page, "current month")
            assert_avg_line_aligned(page, "mobile current month")
            maybe_shot(page, shot_dir, "spending_insights_mobile_month.png", full_page=True)

            # Seed a December expense in the prior calendar year (after current-month pace checks so it
            # never alters rolling_avg_months) so Yearly view unconditionally overflows horizontally on
            # 390px and exercises auto-scroll year-round (even Jan–Jul).
            prev_year = today.year - 1
            add_exp("Holiday Store", "Prior year December gift", 18000, f"{prev_year}-12-15", "Shopping")
            add_exp("Market", "Prior year January groceries", 9000, f"{prev_year}-01-10", "Groceries")

            page.goto(
                f"{base_url}/groups/{gid}/spending?period=year&year={prev_year}",
                wait_until="networkidle",
            )
            scroller = page.locator(".spending-trends-scroller")
            expect(scroller).to_be_visible()
            assert_mobile_containment(page, f"yearly {prev_year}")
            assert_avg_line_aligned(page, f"mobile yearly {prev_year}")

            scroll_dims = page.evaluate(
                "(() => { const el = document.querySelector('.spending-trends-scroller'); return el ? { scrollWidth: el.scrollWidth, clientWidth: el.clientWidth } : null; })()"
            )
            assert scroll_dims is not None and scroll_dims["scrollWidth"] > scroll_dims["clientWidth"] + 1, (
                f"Expected 12-month Yearly view to overflow horizontally on 390px, got {scroll_dims}"
            )
            scroll_deadline = time.monotonic() + 5.0
            scroll_left = 0.0
            while time.monotonic() < scroll_deadline:
                scroll_left = float(
                    page.evaluate(
                        "(() => { const el = document.querySelector('.spending-trends-scroller'); return el ? el.scrollLeft : 0; })()"
                    )
                )
                if scroll_left > 0:
                    break
                time.sleep(0.05)
            assert scroll_left > 0, (
                f"Expected trend scroller to auto-scroll right on 390px, got scrollLeft={scroll_left}"
            )
            maybe_shot(page, shot_dir, "spending_insights_mobile.png", full_page=True)

            # Non-current month omits Monthly Pace card.
            page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={prev_ym}", wait_until="networkidle")
            expect(page.get_by_role("article", name="Monthly Pace")).to_have_count(0)

            assert not console_errors, f"Console errors: {console_errors}"
            assert not page_errors, f"Page errors: {page_errors}"
            browser.close()


if __name__ == "__main__":
    run()
