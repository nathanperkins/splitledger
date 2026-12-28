#!/usr/bin/env python3
"""Playwright E2E tests for Spending visuals, Calendar Heatmap, Stacked Trends, and Wrapped Highlights (#355)."""

from __future__ import annotations

import calendar
import datetime
import os
import pathlib
import re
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is not None:
        page.screenshot(path=str(shot_dir / filename), full_page=full_page)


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


def run() -> None:
    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    if shot_dir is not None:
        shot_dir.mkdir(parents=True, exist_ok=True)

    today = datetime.datetime.now(datetime.timezone.utc).date()
    prev_year = today.year - 1
    # Use a deterministic completed month inside the prior year for monthly heatmap checks.
    month_ym = f"{prev_year}-10"
    days_in_oct = calendar.monthrange(prev_year, 10)[1]
    # Active days in Oct: 3rd, 10th, 15th, 22nd (4 active days -> 27 no-spend days).
    expected_no_spend = f"{days_in_oct - 4} no-spend days"

    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="splitledger_e2e_spending_visuals_") as tmpdir:
        db_path = os.path.join(tmpdir, "test.db")
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "DATABASE_PATH": db_path,
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO_DATA": "true",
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
            console_errors: list[str] = []
            page_errors: list[str] = []

            with sync_playwright() as p:
                browser = p.chromium.launch()
                ctx = browser.new_context(viewport={"width": 1280, "height": 900}, color_scheme="light")
                page = ctx.new_page()
                page.on("console", lambda msg: console_errors.append(msg.text) if msg.type == "error" else None)
                page.on("pageerror", lambda err: page_errors.append(str(err)))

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
                        "name": "Visuals E2E Group",
                        "member_ids": [sam["id"]],
                        "simplify_debts": False,
                    },
                )
                assert grp_resp.status == 201, grp_resp.text()
                gid = grp_resp.json()["id"]

                def add_exp(
                    payee: str,
                    desc: str,
                    amount_minor: int,
                    date: str,
                    category: str,
                    tags: list[str] | None = None,
                ) -> str:
                    payload: dict[str, object] = {
                        "payee": payee,
                        "description": desc,
                        "amount_minor": amount_minor,
                        "expense_date": date,
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "category": category,
                    }
                    if tags is not None:
                        payload["tags"] = tags
                    r = page.request.post(f"{base_url}/api/groups/{gid}/expenses", data=payload)
                    assert r.status == 201, r.text()
                    return str(r.json()["id"])

                def add_refund(exp_id: str, desc: str, amount_minor: int, date: str) -> None:
                    r = page.request.post(
                        f"{base_url}/api/groups/{gid}/expenses/{exp_id}/refunds",
                        data={
                            "description": desc,
                            "refund_date": date,
                            "mode": "proportional",
                            "status": "confirmed",
                            "received_by_user_id": alex["id"],
                            "amount_minor": amount_minor,
                        },
                    )
                    assert r.status == 201, r.text()

                # Seed deterministic Jan–Dec data in prev_year so Stacked Trends and Wrapped are rich year-round.
                add_exp("Blue Bottle", "Jan coffee", 1200, f"{prev_year}-01-08", "Dining", ["annual-trip"])
                add_exp("Market", "Feb groceries", 18000, f"{prev_year}-02-14", "Groceries")
                add_exp("City Power", "Mar utilities", 9500, f"{prev_year}-03-20", "Utilities")
                add_exp("Blue Bottle", "Apr coffee", 1400, f"{prev_year}-04-11", "Dining")
                add_exp("Blue Bottle", "May latte", 1300, f"{prev_year}-05-12", "Dining")
                hotel_id = add_exp("Grand Hotel", "Summer stay", 62000, f"{prev_year}-06-15", "Travel", ["annual-trip"])
                add_refund(hotel_id, "Resort credit", 8000, f"{prev_year}-06-20")
                add_exp("Blue Bottle", "Jul espresso", 1100, f"{prev_year}-07-05", "Dining")
                add_exp("Bookstore", "Aug gifts", 6500, f"{prev_year}-08-19", "Shopping")
                add_exp("Market", "Oct groceries 1", 20000, f"{prev_year}-10-03", "Groceries")
                add_exp("Bistro", "Oct dinner", 12000, f"{prev_year}-10-10", "Dining", ["annual-trip"])
                add_exp("Metro", "Oct transit", 6000, f"{prev_year}-10-15", "Transport")
                add_exp("City Power", "Oct electric", 8000, f"{prev_year}-10-22", "Utilities")
                add_exp("Market", "Dec feast", 24000, f"{prev_year}-12-18", "Groceries")

                # --- 1. Monthly View: Enriched Category Breakdown, Bar|Donut, Calendar Heatmap ---
                page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={month_ym}", wait_until="networkidle")

                cat_card = page.locator("article", has=page.get_by_role("heading", name="Category Breakdown"))
                expect(cat_card).to_be_visible()
                expect(cat_card).to_contain_text("🛒")
                expect(cat_card).to_contain_text("Groceries")
                expect(cat_card).to_contain_text("%")

                # Toggle Composition chart to Donut mode.
                donut_btn = cat_card.get_by_role("button", name="Donut")
                expect(donut_btn).to_be_visible()
                donut_btn.click()
                expect(donut_btn).to_have_attribute("aria-pressed", "true")
                donut_svg = cat_card.locator(".spending-donut-svg")
                expect(donut_svg).to_be_visible()

                # Calendar Heatmap shows no-spend days counter and clickable day buttons.
                heatmap = page.get_by_role("article", name="Daily Activity")
                expect(heatmap).to_be_visible()
                expect(heatmap).to_contain_text(expected_no_spend)

                maybe_shot(page, shot_dir, "355-after-visuals-monthly.png", full_page=True)

                # Click Oct 10 day cell -> filters Matching Expenses & Refunds to Bistro dinner.
                oct_10_btn = heatmap.locator(f'button[data-heatmap-date="{prev_year}-10-10"]')
                expect(oct_10_btn).to_be_visible()
                oct_10_btn.click()
                expect(oct_10_btn).to_have_attribute("aria-pressed", "true")
                matching_card = page.get_by_role("article", name="Matching Expenses & Refunds")
                expect(matching_card).to_be_visible()
                expect(matching_card).to_contain_text(f"Oct 10, {prev_year}")
                expect(matching_card).to_contain_text("Oct dinner")
                expect(matching_card).not_to_contain_text("Oct groceries 1")

                # Clear day restores unfiltered state and removes Clear day button.
                clear_day_btn = matching_card.get_by_role("button", name="Clear day")
                clear_day_btn.click()
                expect(oct_10_btn).to_have_attribute("aria-pressed", "false")
                expect(clear_day_btn).to_have_count(0)
                expect(page.get_by_role("article", name="Matching Expenses & Refunds")).to_have_count(0)

                # Activate Groceries Donut slice via keyboard focus + Enter (avoid clicking center of hollow SVG circle).
                groceries_slice = donut_svg.get_by_role("button", name=re.compile(r"^Groceries:"))
                expect(groceries_slice).to_be_visible()
                groceries_slice.focus()
                groceries_slice.press("Enter")
                expect(groceries_slice).to_have_attribute("aria-pressed", "true")
                expect(matching_card).to_be_visible()
                expect(matching_card).to_contain_text("Groceries")
                expect(matching_card).to_contain_text("Oct groceries 1")
                expect(matching_card).not_to_contain_text("Oct dinner")
                page.get_by_role("button", name="Clear filters").click()
                expect(groceries_slice).to_have_attribute("aria-pressed", "false")

                # --- 2. Yearly View: Stacked Trends (Total | By Category) + Wrapped Card ---
                page.goto(f"{base_url}/groups/{gid}/spending?period=year&year={prev_year}", wait_until="networkidle")

                wrapped_card = page.locator("article.spending-wrapped-card")
                expect(wrapped_card).to_be_visible()
                expect(wrapped_card).to_contain_text("Biggest Expense")
                expect(wrapped_card).to_contain_text("Grand Hotel")
                expect(wrapped_card).to_contain_text("Most Visited Merchant")
                expect(wrapped_card).to_contain_text("Blue Bottle")
                expect(wrapped_card).to_contain_text("4 visits")
                expect(wrapped_card).to_contain_text("Highest Spend Month")
                expect(wrapped_card).to_contain_text(f"June {prev_year}")
                expect(wrapped_card).to_contain_text("Refunds Recovered")
                expect(wrapped_card).to_contain_text("$80.00")

                # Toggle Spending Trends to By Category stacked mode and verify segments, legend, and avg-layer span.
                trends_card = page.locator("article.spending-trends-card")
                total_btn = trends_card.get_by_role("button", name="Total")
                by_cat_btn = trends_card.get_by_role("button", name="By Category")
                expect(by_cat_btn).to_be_visible()
                by_cat_btn.click()
                expect(by_cat_btn).to_have_attribute("aria-pressed", "true")
                expect(total_btn).to_have_attribute("aria-pressed", "false")
                expect(trends_card.locator(".spending-trend-bar-stacked").first).to_be_visible()
                seg_count = trends_card.locator(".spending-trend-seg").count()
                assert seg_count >= 2, f"Expected >= 2 stacked trend segments, got {seg_count}"
                legend = trends_card.locator(".spending-trend-legend")
                expect(legend).to_be_visible()
                expect(legend).to_contain_text("Travel")
                expect(legend).to_contain_text("Groceries")

                span_check = page.evaluate(
                    """() => {
                        const layer = document.querySelector('.spending-trend-avg-layer');
                        const chart = document.querySelector('.spending-trends-chart-dynamic');
                        if (!layer || !chart) return null;
                        const lr = layer.getBoundingClientRect();
                        const cr = chart.getBoundingClientRect();
                        return { layerW: lr.width, chartW: cr.width, diff: Math.abs(lr.width - cr.width) };
                    }"""
                )
                assert span_check is not None and span_check["diff"] <= 2.0, (
                    f"Expected avg-layer width to match chart width, got {span_check}"
                )

                maybe_shot(page, shot_dir, "355-after-visuals-yearly.png", full_page=True)

                # Toggle back to Total and verify stacked bars/legend disappear.
                total_btn.click()
                expect(total_btn).to_have_attribute("aria-pressed", "true")
                expect(trends_card.locator(".spending-trend-bar-stacked")).to_have_count(0)
                expect(trends_card.locator(".spending-trend-legend")).to_have_count(0)

                # Clicking Biggest Expense navigates to expense detail view.
                wrapped_card.get_by_role("button", name=re.compile(r"Grand Hotel")).click()
                expect(wrapped_card).to_have_count(0)
                expect(page.get_by_role("button", name="Back to Spending")).to_be_visible()
                assert hotel_id in page.url, f"Expected expense id {hotel_id} in URL {page.url}"
                expect(page.get_by_text("Resort credit").first).to_be_visible()

                # --- 3. Tags View: Tag Wrapped card + Category emoji icons + no duplicated Per-Member Share ---
                page.goto(
                    f"{base_url}/groups/{gid}/spending?view=tags&tag=annual-trip",
                    wait_until="networkidle",
                )
                tag_wrapped = page.locator("article.spending-wrapped-card")
                expect(tag_wrapped).to_be_visible()
                expect(tag_wrapped).to_contain_text("Grand Hotel")
                expect(tag_wrapped).to_contain_text("$80.00")
                expect(tag_wrapped).not_to_contain_text("Per-Member Share")
                expect(page.get_by_text("Per-Member Share")).to_have_count(1)
                tag_cat_card = page.locator("article", has=page.get_by_role("heading", name="Category Breakdown"))
                expect(tag_cat_card).to_contain_text("✈️")
                expect(tag_cat_card).to_contain_text("Travel")

                maybe_shot(page, shot_dir, "355-after-visuals-tags.png", full_page=True)

                # --- 4. Mobile 390x844 Containment Checks (Monthly & Yearly) ---
                page.set_viewport_size({"width": 390, "height": 844})

                page.goto(f"{base_url}/groups/{gid}/spending?period=month&month={month_ym}", wait_until="networkidle")
                page.locator("article", has=page.get_by_role("heading", name="Category Breakdown")).get_by_role(
                    "button", name="Donut"
                ).click()
                expect(page.locator(".spending-donut-svg")).to_be_visible()
                expect(page.get_by_role("article", name="Daily Activity")).to_be_visible()
                assert_mobile_containment(page, f"monthly {month_ym} with heatmap & donut")
                maybe_shot(page, shot_dir, "355-after-visuals-mobile.png", full_page=True)

                page.goto(f"{base_url}/groups/{gid}/spending?period=year&year={prev_year}", wait_until="networkidle")
                page.locator("article.spending-trends-card").get_by_role("button", name="By Category").click()
                expect(page.locator(".spending-trend-bar-stacked").first).to_be_visible()
                expect(page.locator("article.spending-wrapped-card")).to_be_visible()
                assert_mobile_containment(page, f"yearly {prev_year} with stacked trends & wrapped")

                # Confirm scroller still auto-scrolls on narrow mobile viewport with stacked bars.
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
                assert scroll_left > 0, f"Expected mobile trend scroller to auto-scroll, got {scroll_left}"

                assert not console_errors, f"Console errors: {console_errors}"
                assert not page_errors, f"Page errors: {page_errors}"
                browser.close()
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


if __name__ == "__main__":
    run()
