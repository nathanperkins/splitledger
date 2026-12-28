#!/usr/bin/env python3
"""Playwright E2E tests for 'Convert to refund' action on expense detail view (#369)."""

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


def assert_no_horizontal_overflow(page: Page, label: str) -> None:
    overflow = page.evaluate(
        "() => document.documentElement.scrollWidth > window.innerWidth + 1"
    )
    assert not overflow, f"Horizontal overflow detected on {label}"


def assert_dialog_no_horizontal_overflow(dlg_locator, page: Page, label: str) -> None:
    overflow = dlg_locator.evaluate(
        "(el) => el.scrollWidth > el.clientWidth + 1 || document.documentElement.scrollWidth > window.innerWidth + 1"
    )
    assert not overflow, f"Horizontal overflow detected inside dialog on {label}"


def api_post(page: Page, base_url: str, path: str, body: dict) -> dict:
    resp = page.request.post(
        f"{base_url}{path}",
        data=body,
        headers={"Content-Type": "application/json", "Origin": base_url},
    )
    assert resp.ok, f"POST {path} failed: {resp.status} {resp.text()}"
    return resp.json()


def api_get(page: Page, base_url: str, path: str) -> dict:
    resp = page.request.get(f"{base_url}{path}")
    assert resp.ok, f"GET {path} failed: {resp.status} {resp.text()}"
    return resp.json()


def run() -> None:
    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    if shot_dir is not None:
        shot_dir.mkdir(parents=True, exist_ok=True)

    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory(prefix="splitledger_e2e_convert_refund_") as tmpdir:
        db_path = os.path.join(tmpdir, "test.db")
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "DATABASE_PATH": db_path,
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
            }
        )
        proc = subprocess.Popen(
            [str(BINARY)],
            cwd=str(ROOT),
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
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

                # Explicitly select the seeded Household group by name (not groups[0]).
                groups = api_get(page, base_url, "/api/groups")["groups"]
                household = next((g for g in groups if "Household" in g["name"]), None)
                assert household is not None, f"Expected Household group in {groups}"
                group_id = household["id"]
                group = api_get(page, base_url, f"/api/groups/{group_id}")
                members = group["members"]
                alex_id = next(m["id"] for m in members if m["name"].startswith("Alex"))
                sam_id = next(m["id"] for m in members if m["name"].startswith("Sam"))

                # Seed unsettled parent, unrelated non-REI parent, same-payer expense, reverse expense, and zero-net personal expense.
                parent = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "REI Co-op",
                        "description": "Camping tent",
                        "expense_date": "2026-03-01",
                        "amount_minor": 10000,
                        "paid_by_user_id": alex_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                unrelated = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "Trader Joe's",
                        "description": "Weekly groceries",
                        "expense_date": "2026-03-01",
                        "amount_minor": 10000,
                        "paid_by_user_id": alex_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                same_payer = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "REI Co-op",
                        "description": "Extra stakes same payer",
                        "expense_date": "2026-03-02",
                        "amount_minor": 10000,
                        "paid_by_user_id": sam_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                rev = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "REI Co-op",
                        "description": "Camping tent refund",
                        "expense_date": "2026-03-05",
                        "amount_minor": 10000,
                        "paid_by_user_id": sam_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                        "metadata": {"splitwise_id": "sw-e2e-42"},
                    },
                )
                zero_net = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "Personal Coffee",
                        "description": "Zero net item",
                        "expense_date": "2026-03-06",
                        "amount_minor": 1000,
                        "paid_by_user_id": sam_id,
                        "split_mode": "personal",
                    },
                )

                # Capture initial ledger balance banner before converting.
                page.goto(f"{base_url}/groups/{group_id}/ledger", wait_until="networkidle")
                bal_banner = page.locator(".balance-amount").first
                expect(bal_banner).to_be_visible()
                initial_balance = (bal_banner.text_content() or "").strip()

                # Navigate to reverse expense detail view.
                page.goto(f"{base_url}/groups/{group_id}/expenses/{rev['id']}", wait_until="networkidle")
                expect(page.get_by_role("heading", name=re.compile(r"Camping tent refund"))).to_be_visible()

                # Verify button lives in secondary utility row, NOT primary .detail-actions.
                convert_btn = page.locator(".item-recurring-bar").get_by_role("button", name=re.compile(r"Convert to refund", re.I))
                expect(convert_btn).to_be_visible()
                expect(page.locator(".detail-actions").get_by_role("button", name=re.compile(r"Convert to refund", re.I))).to_have_count(0)

                maybe_shot(page, shot_dir, "convert_refund_detail_button.png")
                convert_btn.click()

                dlg = page.get_by_role("dialog", name="Convert to Refund")
                expect(dlg).to_be_visible()

                # Initially unrelated Trader Joe's expense is visible; searching "REI" waits for response and hides it.
                expect(dlg.get_by_text(unrelated["description"])).to_be_visible()
                opp_cb = dlg.get_by_label("Opposite payer only")
                expect(opp_cb).to_be_checked()
                search_input = dlg.get_by_role("searchbox", name="Parent expense")
                with page.expect_response(
                    lambda r: "/convert-to-refund/candidates" in r.url and "q=REI" in r.url and r.ok
                ):
                    search_input.fill("REI")
                expect(dlg.get_by_text("Camping tent", exact=False).first).to_be_visible()
                expect(dlg.get_by_text(unrelated["description"])).to_have_count(0)
                expect(dlg.get_by_text(same_payer["description"])).to_have_count(0)

                # Unchecking reveals same-payer expense; re-checking hides it again.
                with page.expect_response(
                    lambda r: "/convert-to-refund/candidates" in r.url and "opposite_payer=false" in r.url and r.ok
                ):
                    opp_cb.uncheck()
                expect(dlg.get_by_text(same_payer["description"])).to_be_visible()
                with page.expect_response(
                    lambda r: "/convert-to-refund/candidates" in r.url and "opposite_payer=true" in r.url and r.ok
                ):
                    opp_cb.check()
                expect(dlg.get_by_text(same_payer["description"])).to_have_count(0)

                # Select the parent candidate and verify dry-run preview.
                dlg.get_by_label(re.compile(r"Camping tent")).first.check()
                preview_box = dlg.get_by_label("Conversion preview")
                expect(preview_box).to_be_visible()
                expect(preview_box).to_contain_text("$100.00")
                expect(preview_box).to_contain_text("full")
                expect(preview_box).to_contain_text("$0.00 balance impact")
                expect(preview_box).to_contain_text("Alex")

                # Verify auto-built note includes splitwise_id and edit it.
                note_input = dlg.get_by_label("Note")
                expect(note_input).to_have_value(re.compile(r"sw-e2e-42"))
                note_input.fill("Converted via E2E test")
                expect(dlg.get_by_text(re.compile(r"22 / 500"))).to_be_visible()

                maybe_shot(page, shot_dir, "convert_refund_dialog_preview.png")

                # Submit conversion and verify navigation lands on parent expense with ?refund= and linked refund.
                dlg.get_by_role("button", name="Convert to Refund").click()
                expect(dlg).to_be_hidden()
                expect(page).to_have_url(
                    re.compile(rf"/groups/{re.escape(group_id)}/expenses/{re.escape(parent['id'])}\?refund=.+")
                )
                expect(page.get_by_role("heading", name=re.compile(r"Linked Refunds \(1\)"))).to_be_visible()
                expect(page.get_by_text("Converted via E2E test")).to_be_visible()
                expect(page.get_by_text(re.compile(r"converted .* to a \$100\.00 refund", re.I))).to_be_visible()

                maybe_shot(page, shot_dir, "convert_refund_parent_result.png")

                # Verify ledger balance stayed bit-for-bit identical using text_content().
                page.goto(f"{base_url}/groups/{group_id}/ledger", wait_until="networkidle")
                actual_balance = (page.locator(".balance-amount").first.text_content() or "").strip()
                assert actual_balance == initial_balance, f"Balance changed: before={initial_balance!r} after={actual_balance!r}"

                # Verify converted reverse expense shows Deleted + notice + parent link, hides Restore & empty detail-actions & internal metadata pills.
                page.goto(f"{base_url}/groups/{group_id}/expenses/{rev['id']}", wait_until="networkidle")
                expect(page.get_by_text("Deleted", exact=True)).to_be_visible()
                expect(page.get_by_text(re.compile(r"converted into a linked refund", re.I))).to_be_visible()
                expect(page.get_by_role("link", name=re.compile(r"View linked refund on parent expense"))).to_be_visible()
                expect(page.locator(".detail-actions")).to_have_count(0)
                expect(page.get_by_role("button", name="Restore")).to_have_count(0)
                expect(page.get_by_text("converted_to_refund_id")).to_have_count(0)
                expect(page.get_by_text("converted_to_parent_expense_id")).to_have_count(0)

                # Verify zero-net personal expense shows ineligible alert and disables submit.
                page.goto(f"{base_url}/groups/{group_id}/expenses/{zero_net['id']}", wait_until="networkidle")
                page.locator(".item-recurring-bar").get_by_role("button", name=re.compile(r"Convert to refund", re.I)).click()
                dlg_inel = page.get_by_role("dialog", name="Convert to Refund")
                expect(dlg_inel).to_be_visible()
                expect(dlg_inel.get_by_text(re.compile(r"cannot be converted", re.I))).to_be_visible()
                expect(dlg_inel.get_by_role("button", name="Convert to Refund")).to_be_disabled()
                dlg_inel.get_by_role("button", name="Cancel").click()
                expect(dlg_inel).to_be_hidden()

                # #380 + #381: Seed a prior-year pair (2024) and verify year displays on DateBadge, detail, and convert dialog.
                parent_2024 = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "IKEA",
                        "description": "Bookshelf",
                        "expense_date": "2024-06-20",
                        "amount_minor": 14000,
                        "paid_by_user_id": alex_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                rev_2024 = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "IKEA",
                        "description": "Bookshelf return",
                        "expense_date": "2024-06-22",
                        "amount_minor": 14000,
                        "paid_by_user_id": sam_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                page.goto(f"{base_url}/groups/{group_id}/ledger", wait_until="networkidle")
                bookshelf_card = page.locator(".ledger-card").filter(has_text=parent_2024["description"]).filter(has_not_text=rev_2024["description"]).first
                bookshelf_card.scroll_into_view_if_needed()
                expect(bookshelf_card).to_be_visible()
                badge_2024 = bookshelf_card.locator(".date-badge")
                expect(badge_2024).to_contain_text("JUN")
                expect(badge_2024).to_contain_text("20")
                expect(badge_2024.locator(".date-badge-year")).to_have_text("2024")
                current_card = page.locator(".ledger-card").filter(has_text="Parking Ticket").first
                expect(current_card.locator(".date-badge-year")).to_have_count(0)
                maybe_shot(page, shot_dir, "380-381-after-ledger-date-badge.png")

                page.goto(f"{base_url}/groups/{group_id}/expenses/{rev_2024['id']}", wait_until="networkidle")
                expect(page.get_by_text("Jun 22, 2024")).to_be_visible()
                page.locator(".item-recurring-bar").get_by_role("button", name=re.compile(r"Convert to refund", re.I)).click()
                dlg_2024 = page.get_by_role("dialog", name="Convert to Refund")
                expect(dlg_2024).to_be_visible()
                expect(dlg_2024.locator(".refund-parent-summary")).to_contain_text("Jun 22, 2024")
                cand_2024 = dlg_2024.locator(".convert-refund-candidate").filter(has_text=parent_2024["description"])
                expect(cand_2024).to_contain_text("Jun 20, 2024")
                dlg_2024.get_by_label(re.compile(re.escape(parent_2024["description"]))).first.check()
                preview_2024 = dlg_2024.get_by_label("Conversion preview")
                expect(preview_2024).to_contain_text("Jun 20, 2024")
                expect(dlg_2024.get_by_label("Use minimal form")).to_have_count(0)
                expect(dlg_2024.get_by_text(re.compile(r"minimal form", re.I))).to_have_count(0)
                maybe_shot(page, shot_dir, "380-381-after-convert-dialog.png")
                dlg_2024.get_by_role("button", name="Cancel").click()
                expect(dlg_2024).to_be_hidden()

                # #380: Automatic minimal_form_required scenario shows plain-English notice with no checkbox and converts cleanly.
                min_parent = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "Target",
                        "description": "Lamp order",
                        "expense_date": "2024-07-10",
                        "amount_minor": 6000,
                        "paid_by_user_id": alex_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                min_rev = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "Target",
                        "description": "Lamp return",
                        "expense_date": "2024-07-12",
                        "amount_minor": 8000,
                        "paid_by_user_id": sam_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                page.goto(f"{base_url}/groups/{group_id}/expenses/{min_rev['id']}", wait_until="networkidle")
                page.locator(".item-recurring-bar").get_by_role("button", name=re.compile(r"Convert to refund", re.I)).click()
                dlg_min = page.get_by_role("dialog", name="Convert to Refund")
                expect(dlg_min).to_be_visible()
                expect(dlg_min.get_by_label("Use minimal form")).to_have_count(0)
                expect(dlg_min.get_by_text(re.compile(r"minimal form", re.I))).to_have_count(0)
                min_cand = dlg_min.locator(".convert-refund-candidate").filter(has_text=min_parent["description"])
                expect(min_cand).to_contain_text("net transfer only")
                dlg_min.get_by_label(re.compile(re.escape(min_parent["description"]))).first.check()
                min_preview = dlg_min.get_by_label("Conversion preview")
                expect(min_preview).to_contain_text("$40.00")
                expect(min_preview).to_contain_text(
                    "Only the net transfer amount ($40.00) is credited because the full amount exceeds this expense's remaining refundable balance."
                )
                dlg_min.get_by_role("button", name="Convert to Refund").click()
                expect(dlg_min).to_be_hidden()
                expect(page).to_have_url(
                    re.compile(rf"/groups/{re.escape(group_id)}/expenses/{re.escape(min_parent['id'])}\?refund=.+")
                )
                expect(page.get_by_role("heading", name=re.compile(r"Linked Refunds \(1\)"))).to_be_visible()
                expect(page.get_by_text("Jul 12, 2024")).to_be_visible()
                expect(page.get_by_text("$40.00").first).to_be_visible()

                # Seed a settled pair (equal & opposite settles both users to $0) to check mobile badge wrapping at 390x844.
                settled_parent = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "Patagonia",
                        "description": "Settled jacket",
                        "expense_date": "2026-04-01",
                        "amount_minor": 12000,
                        "paid_by_user_id": alex_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                settled_rev = api_post(
                    page,
                    base_url,
                    f"/api/groups/{group_id}/expenses",
                    {
                        "payee": "Patagonia",
                        "description": "Settled jacket refund",
                        "expense_date": "2026-04-02",
                        "amount_minor": 12000,
                        "paid_by_user_id": sam_id,
                        "split_mode": "equal",
                        "participants": [alex_id, sam_id],
                    },
                )
                # Settle the group using its exact current net transfer suggestion so both users get checkpoints.
                ledger = api_get(page, base_url, f"/api/groups/{group_id}/ledger")
                transfers = ledger.get("simplified_transfers") or []
                if transfers:
                    tr = transfers[0]
                    api_post(
                        page,
                        base_url,
                        f"/api/groups/{group_id}/settlements",
                        {
                            "from_user_id": tr["from_user_id"],
                            "to_user_id": tr["to_user_id"],
                            "amount_minor": tr["amount_minor"],
                            "settled_date": "2026-04-03",
                            "method": "venmo",
                        },
                    )

                # Mobile viewport overflow check (390x844) inside open ConvertToRefundDialog with settled badges.
                page.set_viewport_size({"width": 390, "height": 844})
                page.goto(f"{base_url}/groups/{group_id}/expenses/{settled_rev['id']}", wait_until="networkidle")
                page.locator(".item-recurring-bar").get_by_role("button", name=re.compile(r"Convert to refund", re.I)).click()
                dlg_mobile = page.get_by_role("dialog", name="Convert to Refund")
                expect(dlg_mobile).to_be_visible()
                expect(dlg_mobile.get_by_label(re.compile(re.escape(settled_parent["description"]))).first).to_be_visible()
                dlg_mobile.get_by_label(re.compile(re.escape(settled_parent["description"]))).first.check()
                mobile_preview = dlg_mobile.get_by_label("Conversion preview")
                expect(mobile_preview).to_contain_text("Snapshots swapped in place")
                expect(mobile_preview).to_contain_text("$0.00 balance impact")
                assert_dialog_no_horizontal_overflow(dlg_mobile, page, "ConvertToRefundDialog settled preview (390px)")
                maybe_shot(page, shot_dir, "convert_refund_mobile_settled_dialog.png")
                dlg_mobile.get_by_role("button", name="Cancel").click()

                page.goto(f"{base_url}/groups/{group_id}/expenses/{parent['id']}", wait_until="networkidle")
                assert_no_horizontal_overflow(page, "parent expense detail (390px)")

                browser.close()

            assert console_errors == [], f"Browser console errors: {console_errors}"
            assert page_errors == [], f"Browser page errors: {page_errors}"
            print("PASS: e2e/test_convert_to_refund_ui.py")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    run()
