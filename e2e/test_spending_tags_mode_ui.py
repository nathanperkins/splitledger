#!/usr/bin/env python3
"""Playwright E2E tests for dedicated Tags summary mode in Spending view (#351)."""

from __future__ import annotations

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


def run() -> None:
    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    if shot_dir is not None:
        shot_dir.mkdir(parents=True, exist_ok=True)

    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="splitledger_e2e_spending_tags_") as tmpdir:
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
                if alex_btn.is_visible():
                    alex_btn.click()
                    page.wait_for_load_state("networkidle")

                # Discover dev users and seed a dedicated deterministic group via the authenticated session.
                dev_users_resp = page.request.get(f"{base_url}/api/auth/dev-users")
                assert dev_users_resp.ok, dev_users_resp.text()
                dev_users = dev_users_resp.json()["users"]
                alex = next(u for u in dev_users if u["name"].startswith("Alex"))
                sam = next(u for u in dev_users if u["name"].startswith("Sam"))

                grp_resp = page.request.post(
                    f"{base_url}/api/groups",
                    data={
                        "name": "Tags E2E Group",
                        "member_ids": [sam["id"]],
                        "simplify_debts": False,
                    },
                )
                assert grp_resp.status == 201, grp_resp.text()
                gid = grp_resp.json()["id"]

                # Shared mixed-category itemized expense (Nov 2025): $100.00 (Travel $60, Dining $40), exact 60/40.
                exp_resp = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "description": "Tokyo Booking",
                        "amount_minor": 10000,
                        "tax_minor": 0,
                        "tip_minor": 0,
                        "expense_date": "2025-11-20",
                        "paid_by_user_id": alex["id"],
                        "split_mode": "exact",
                        "exact_minor": {alex["id"]: 6000, sam["id"]: 4000},
                        "category": "Travel",
                        "tags": ["japan-2026", "vacation"],
                        "items": [
                            {
                                "name": "Rail pass",
                                "amount_minor": 6000,
                                "quantity": 1,
                                "category": "Travel",
                                "assigned_user_ids": [alex["id"], sam["id"]],
                            },
                            {
                                "name": "Ramen dinner",
                                "amount_minor": 4000,
                                "quantity": 1,
                                "category": "Dining",
                                "assigned_user_ids": [alex["id"], sam["id"]],
                            },
                        ],
                    },
                )
                assert exp_resp.status == 201, exp_resp.text()
                mixed_exp_id = exp_resp.json()["id"]

                # Cross-year confirmed refund (Jan 2026) received by SAM, credited 1500 Alex / 500 Sam.
                ref_resp = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses/{mixed_exp_id}/refunds",
                    data={
                        "description": "Hotel fee rebate",
                        "refund_date": "2026-01-15",
                        "mode": "custom",
                        "status": "confirmed",
                        "received_by_user_id": sam["id"],
                        "amount_minor": 2000,
                        "custom_credits": {alex["id"]: 1500, sam["id"]: 500},
                    },
                )
                assert ref_resp.status == 201, ref_resp.text()

                # Pending refund (Feb 2026): $10.00 (500 Alex / 500 Sam).
                pend_resp = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses/{mixed_exp_id}/refunds",
                    data={
                        "description": "Transit credit",
                        "refund_date": "2026-02-02",
                        "mode": "custom",
                        "status": "pending",
                        "received_by_user_id": alex["id"],
                        "amount_minor": 1000,
                        "custom_credits": {alex["id"]: 500, sam["id"]: 500},
                    },
                )
                assert pend_resp.status == 201, pend_resp.text()

                # Personal expense by Sam under the same tag (Dec 2025): $50.00.
                pers_resp = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "description": "Sam Camera Lens",
                        "amount_minor": 5000,
                        "expense_date": "2025-12-10",
                        "paid_by_user_id": sam["id"],
                        "split_mode": "personal",
                        "category": "Shopping",
                        "tags": ["japan-2026"],
                    },
                )
                assert pers_resp.status == 201, pers_resp.text()

                # Large untagged expense: $500.00 -> must appear LAST in tag directory.
                unt_resp = page.request.post(
                    f"{base_url}/api/groups/{gid}/expenses",
                    data={
                        "description": "Monthly Rent",
                        "amount_minor": 50000,
                        "expense_date": "2026-01-01",
                        "paid_by_user_id": alex["id"],
                        "split_mode": "equal",
                        "participants": [alex["id"], sam["id"]],
                        "category": "Housing",
                    },
                )
                assert unt_resp.status == 201, unt_resp.text()

                base_spending_url = f"{base_url}/groups/{gid}/spending"
                page.goto(base_spending_url, wait_until="networkidle")

                view_group = page.get_by_role("group", name="Spending view mode")
                scope_group = page.get_by_role("group", name="Spending scope")
                expect(view_group.get_by_role("button", name="Periods")).to_have_attribute("aria-pressed", "true")
                expect(view_group.get_by_role("button", name="Tags", exact=True)).to_be_visible()
                expect(page.get_by_text("Trips & Tags")).to_have_count(0)

                # Switch to Tags mode -> period picker & export buttons hide, top real tag auto-selects.
                view_group.get_by_role("button", name="Tags", exact=True).click()
                expect(page.get_by_role("heading", name="Tag Spending Summaries")).to_be_visible()
                expect(page.get_by_role("group", name="Spending period")).to_have_count(0)
                expect(page.get_by_role("group", name="Export group data")).to_have_count(0)
                expect(page).to_have_url(re.compile(r"[?&]view=tags\b"))
                expect(page).to_have_url(re.compile(r"[?&]tag=japan-2026\b"))

                # Verify untagged item is listed last in the tag directory.
                tag_buttons = page.locator(".spending-tags-list .spending-tags-item")
                expect(tag_buttons).to_have_count(3)
                expect(tag_buttons.first).to_contain_text("#japan-2026")
                expect(tag_buttons.last).to_contain_text("No tag")

                # Verify All-Time totals, exact date span, Shared vs. Personal, and Per-Member Share.
                detail = page.locator(".spending-tags-detail")
                expect(detail).to_contain_text("Nov 20, 2025 – Feb 2, 2026")
                stat_cards = detail.locator(".spending-stat-card")
                expect(stat_cards).to_have_count(4)
                expect(stat_cards.filter(has_text="Gross Spend")).to_contain_text("$150.00")
                expect(stat_cards.filter(has_text="Confirmed Refunds")).to_contain_text("-$20.00")
                expect(stat_cards.nth(2)).to_contain_text("$130.00")
                expect(stat_cards.filter(has_text="Pending Returns")).to_contain_text("$10.00")

                split_card = page.get_by_role("article", name="Shared vs. Personal")
                expect(split_card).to_contain_text("$80.00")
                expect(split_card).to_contain_text("$50.00")

                members_card = page.get_by_role("article", name="Per-Member Share")
                member_rows = members_card.locator(".spending-member-row")
                expect(member_rows).to_have_count(2)
                expect(member_rows.nth(0)).to_contain_text("Sam")
                expect(member_rows.nth(0)).to_contain_text("$85.00")
                expect(member_rows.nth(1)).to_contain_text("Alex")
                expect(member_rows.nth(1)).to_contain_text("$45.00")
                maybe_shot(page, shot_dir, "spending_tags_group.png", full_page=True)

                # Searchable tag directory filters cleanly.
                search_input = page.get_by_label("Search tags")
                search_input.fill("vac")
                expect(tag_buttons).to_have_count(1)
                expect(tag_buttons.first).to_contain_text("#vacation")
                search_input.fill("")
                expect(tag_buttons).to_have_count(3)

                # Category breakdown click filters inline item list below (and toggles back off).
                cat_card = page.get_by_role("article", name="Category Breakdown")
                dining_btn = cat_card.get_by_role("button", name=re.compile(r"^Dining\b"))
                dining_btn.click()
                expect(dining_btn).to_have_attribute("aria-pressed", "true")
                items_card = page.get_by_role("article", name="Matching Expenses & Refunds")
                expect(items_card).to_contain_text("Tokyo Booking")
                expect(items_card).not_to_contain_text("Sam Camera Lens")
                dining_btn.click()
                expect(dining_btn).to_have_attribute("aria-pressed", "false")
                expect(items_card).to_contain_text("Sam Camera Lens")

                # Item drill-down -> click the Tokyo Booking expense row (not a linked refund row) -> Back preserves #japan-2026.
                expense_rows = items_card.locator(
                    "article.ledger-card:not(.ledger-card-refund-confirmed):not(.ledger-card-refund-pending)"
                )
                tokyo_expense_btn = expense_rows.get_by_role("button", name=re.compile(r"Tokyo Booking"))
                expect(tokyo_expense_btn).to_have_count(1)
                tokyo_expense_btn.click()
                expect(page).to_have_url(re.compile(rf"/groups/{re.escape(gid)}/expenses/{re.escape(mixed_exp_id)}\b"))
                page.get_by_role("button", name="Back to Spending").click()
                expect(page).to_have_url(re.compile(r"[?&]view=tags\b"))
                expect(page).to_have_url(re.compile(r"[?&]tag=japan-2026\b"))
                expect(page.locator(".spending-tags-detail-title")).to_have_text("#japan-2026")

                # Switch to My Share -> Alex's exact share (credit from Sam-received refund included, Sam's personal excluded).
                scope_group.get_by_role("button", name="My Share").click()
                expect(page).to_have_url(re.compile(r"[?&]scope=my_share\b"))
                expect(stat_cards.filter(has_text="Gross Spend")).to_contain_text("$60.00")
                expect(stat_cards.filter(has_text="Confirmed Refunds")).to_contain_text("-$15.00")
                expect(stat_cards.nth(2)).to_contain_text("$45.00")
                expect(stat_cards.filter(has_text="Pending Returns")).to_contain_text("$5.00")
                my_member_rows = page.get_by_role("article", name="Your Share Breakdown").locator(".spending-member-row")
                expect(my_member_rows).to_have_count(1)
                expect(my_member_rows.first).to_contain_text("Alex")
                expect(my_member_rows.first).to_contain_text("$45.00")

                # Reload preserves view=tags, tag=japan-2026, and scope=my_share.
                page.reload(wait_until="networkidle")
                expect(view_group.get_by_role("button", name="Tags", exact=True)).to_have_attribute("aria-pressed", "true")
                expect(scope_group.get_by_role("button", name="My Share")).to_have_attribute("aria-pressed", "true")
                expect(page.locator(".spending-tags-detail-title")).to_have_text("#japan-2026")

                # Real browser Back (popstate): Periods -> ?view=tags&untagged=1 -> Back restores Periods cleanly.
                page.goto(base_spending_url, wait_until="networkidle")
                expect(view_group.get_by_role("button", name="Periods")).to_have_attribute("aria-pressed", "true")
                page.goto(f"{base_spending_url}?view=tags&untagged=1", wait_until="networkidle")
                expect(page.locator(".spending-tags-detail-title")).to_have_text("No tag")
                expect(stat_cards.nth(2)).to_contain_text("$500.00")
                page.go_back(wait_until="networkidle")
                expect(view_group.get_by_role("button", name="Periods")).to_have_attribute("aria-pressed", "true")
                expect(page.get_by_role("group", name="Spending period")).to_be_visible()

                # Mobile viewport (390x844): verify no document-level or Tags-layout horizontal overflow.
                page.set_viewport_size({"width": 390, "height": 844})
                view_group.get_by_role("button", name="Tags", exact=True).click()
                expect(page.locator(".spending-tags-detail-title")).to_have_text("#japan-2026")
                doc_overflow = page.evaluate(
                    "document.documentElement.scrollWidth - document.documentElement.clientWidth"
                )
                assert doc_overflow <= 1, f"Unexpected document overflow on 390px Tags view: {doc_overflow}px"
                layout_overflow = page.evaluate(
                    "(() => { const el = document.querySelector('.spending-tags-layout'); return el ? el.scrollWidth - el.clientWidth : -1; })()"
                )
                assert 0 <= layout_overflow <= 1, (
                    f"Unexpected .spending-tags-layout overflow on 390px Tags view: {layout_overflow}px"
                )
                maybe_shot(page, shot_dir, "spending_tags_mobile.png", full_page=True)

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
