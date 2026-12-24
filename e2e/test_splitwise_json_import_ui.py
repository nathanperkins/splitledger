#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Splitwise JSON export import UI (Issue #28)."""

from __future__ import annotations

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


def attach_error_listeners(
    page: Page,
    console_errors: list[str],
    page_errors: list[str],
) -> None:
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


def maybe_shot(
    page: Page,
    shot_dir: pathlib.Path | None,
    filename: str,
    *,
    full_page: bool = True,
) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def api_json(page: Page, method: str, path: str, body: dict | None = None) -> tuple[int, dict]:
    result = page.evaluate(
        """async ({ method, path, body }) => {
            const opts = {
                method,
                credentials: 'same-origin',
                cache: 'no-store',
                headers: { Accept: 'application/json' },
            };
            if (body !== null) {
                opts.headers['Content-Type'] = 'application/json';
                opts.body = JSON.stringify(body);
            }
            const res = await fetch(path, opts);
            const data = await res.json().catch(() => ({}));
            return { status: res.status, data };
        }""",
        {"method": method, "path": path, "body": body},
    )
    return int(result["status"]), result["data"]


def build_synthetic_splitwise_export(alex_email: str, sam_email: str) -> dict:
    """100% synthetic anonymized Splitwise export fixture with >25 rows for compact UI."""
    expenses: list[dict] = [
        # Pre-cutoff expense (triggers opening balance carry-forward when date_from is set)
        {
            "id": 9001,
            "group_id": 777,
            "description": "Prior Month Rent Split",
            "details": "November utility share",
            "payment": False,
            "cost": "60.00",
            "currency_code": "USD",
            "date": "2026-11-18T12:00:00Z",
            "deleted_at": None,
            "category": {"id": 5, "name": "Utilities"},
            "repayments": [{"from": 202, "to": 201, "amount": "30.00"}],
            "users": [
                {"user_id": 201, "paid_share": "60.00", "owed_share": "30.00"},
                {"user_id": 202, "paid_share": "0.00", "owed_share": "30.00"},
            ],
        },
        # Historical settlement (Splitwise encodes reversed debt direction: from=Alex, to=Sam -> Sam paid Alex)
        {
            "id": 9002,
            "group_id": 777,
            "description": "Payment",
            "details": "Settled prior balance",
            "payment": True,
            "cost": "30.00",
            "currency_code": "USD",
            "date": "2026-11-25T15:00:00Z",
            "deleted_at": None,
            "transaction_method": "venmo",
            "transaction_id": "SYNTH-TX-001",
            "category": {"id": 0, "name": "General"},
            "repayments": [{"from": 201, "to": 202, "amount": "30.00"}],
            "users": [
                {"user_id": 202, "paid_share": "30.00", "owed_share": "0.00"},
                {"user_id": 201, "paid_share": "0.00", "owed_share": "30.00"},
            ],
        },
        # Deleted row (should be skipped)
        {
            "id": 9003,
            "group_id": 777,
            "description": "Deleted Erroneous Entry",
            "payment": False,
            "cost": "99.00",
            "currency_code": "USD",
            "date": "2026-12-01T12:00:00Z",
            "deleted_at": "2026-12-02T00:00:00Z",
            "repayments": [{"from": 202, "to": 201, "amount": "49.50"}],
            "users": [
                {"user_id": 201, "paid_share": "99.00", "owed_share": "49.50"},
                {"user_id": 202, "paid_share": "0.00", "owed_share": "49.50"},
            ],
        },
        # Non-USD row (should be skipped)
        {
            "id": 9004,
            "group_id": 777,
            "description": "Airport Coffee EUR",
            "payment": False,
            "cost": "12.00",
            "currency_code": "EUR",
            "date": "2026-12-02T08:00:00Z",
            "deleted_at": None,
            "repayments": [{"from": 202, "to": 201, "amount": "6.00"}],
            "users": [
                {"user_id": 201, "paid_share": "12.00", "owed_share": "6.00"},
                {"user_id": 202, "paid_share": "0.00", "owed_share": "6.00"},
            ],
        },
        # Duplicate of seeded expense in Household
        {
            "id": 9005,
            "group_id": 777,
            "description": "Neighborhood Market Run",
            "details": "Matches existing ledger expense",
            "payment": False,
            "cost": "84.00",
            "currency_code": "USD",
            "date": "2026-12-04T18:00:00Z",
            "deleted_at": None,
            "category": {"id": 12, "name": "Groceries"},
            "repayments": [{"from": 202, "to": 201, "amount": "42.00"}],
            "users": [
                {"user_id": 201, "paid_share": "84.00", "owed_share": "42.00"},
                {"user_id": 202, "paid_share": "0.00", "owed_share": "42.00"},
            ],
        },
        # 3-person expense involving stub user Jordan
        {
            "id": 9006,
            "group_id": 777,
            "description": "Synthetic Trio Dinner",
            "details": "Includes placeholder friend",
            "payment": False,
            "cost": "90.00",
            "currency_code": "USD",
            "date": "2026-12-05T19:30:00Z",
            "deleted_at": None,
            "category": {"id": 13, "name": "Dining out"},
            "repayments": [
                {"from": 202, "to": 201, "amount": "30.00"},
                {"from": 203, "to": 201, "amount": "30.00"},
            ],
            "users": [
                {"user_id": 201, "paid_share": "90.00", "owed_share": "30.00"},
                {"user_id": 202, "paid_share": "0.00", "owed_share": "30.00"},
                {"user_id": 203, "paid_share": "0.00", "owed_share": "30.00"},
            ],
        },
        # Second settlement post-cutoff so draft has a visible settlement row even when starting mid-cycle
        {
            "id": 9007,
            "group_id": 777,
            "description": "Payment",
            "details": "Mid-month Venmo payback",
            "payment": True,
            "cost": "40.00",
            "currency_code": "USD",
            "date": "2026-12-10T10:00:00Z",
            "deleted_at": None,
            "transaction_method": "venmo",
            "transaction_id": "SYNTH-TX-002",
            "category": {"id": 0, "name": "General"},
            "repayments": [{"from": 201, "to": 202, "amount": "40.00"}],
            "users": [
                {"user_id": 202, "paid_share": "40.00", "owed_share": "0.00"},
                {"user_id": 201, "paid_share": "0.00", "owed_share": "40.00"},
            ],
        },
    ]

    # Add 24 more synthetic expenses so the draft automatically opens in compact mode (>25 rows).
    for i in range(1, 25):
        day = (i % 15) + 1
        cost_minor = 1000 + i * 200
        half_minor = cost_minor // 2
        expenses.append(
            {
                "id": 9100 + i,
                "group_id": 777,
                "description": f"Synthetic Household Item #{i:02d}",
                "details": f"Batch note {i}" if i == 1 else "",
                "payment": False,
                "cost": f"{cost_minor // 100}.{cost_minor % 100:02d}",
                "currency_code": "USD",
                "date": f"2026-12-{day:02d}T12:00:00Z",
                "deleted_at": None,
                "category": {"id": 12, "name": "Groceries" if i % 2 == 0 else "Household supplies"},
                "repayments": [
                    {
                        "from": 202,
                        "to": 201,
                        "amount": f"{half_minor // 100}.{half_minor % 100:02d}",
                    }
                ],
                "users": [
                    {
                        "user_id": 201,
                        "paid_share": f"{cost_minor // 100}.{cost_minor % 100:02d}",
                        "owed_share": f"{(cost_minor - half_minor) // 100}.{(cost_minor - half_minor) % 100:02d}",
                    },
                    {
                        "user_id": 202,
                        "paid_share": "0.00",
                        "owed_share": f"{half_minor // 100}.{half_minor % 100:02d}",
                    },
                ],
            }
        )

    # Non-group expense with a friend so the friend multi-select filter can be tested in setup UI.
    expenses.append(
        {
            "id": 9901,
            "group_id": 0,
            "description": "Shared Concert Ticket",
            "payment": False,
            "cost": "50.00",
            "currency_code": "USD",
            "date": "2026-12-03T20:00:00Z",
            "deleted_at": None,
            "category": {"id": 14, "name": "Entertainment"},
            "repayments": [{"from": 204, "to": 201, "amount": "25.00"}],
            "users": [
                {"user_id": 201, "paid_share": "50.00", "owed_share": "25.00"},
                {"user_id": 204, "paid_share": "0.00", "owed_share": "25.00"},
            ],
        }
    )

    return {
        "user": {"id": 201, "first_name": "Alex", "last_name": "", "email": alex_email},
        "groups": [
            {
                "id": 777,
                "name": "Oak Street Apt",
                "members": [
                    {"id": 201, "first_name": "Alex", "last_name": "", "email": alex_email},
                    {"id": 202, "first_name": "Sam", "last_name": "", "email": sam_email},
                    {"id": 203, "first_name": "Jordan", "last_name": "Ex", "email": "jordan@example.test"},
                ],
            }
        ],
        "friends": [
            {"id": 204, "first_name": "Casey", "last_name": "Friend", "email": "casey@example.test"}
        ],
        "expenses": expenses,
    }


def seed_duplicate_expense(page: Page) -> tuple[str, str, str]:
    st, groups_resp = api_json(page, "GET", "/api/groups")
    assert st == 200
    household = next(g for g in groups_resp["groups"] if g["name"] == "Household")
    group_id = household["id"]

    st, detail = api_json(page, "GET", f"/api/groups/{group_id}")
    assert st == 200
    members = detail["members"]
    alex = next(m for m in members if m["name"].startswith("Alex"))
    sam = next(m for m in members if m["name"].startswith("Sam"))

    st, created = api_json(
        page,
        "POST",
        f"/api/groups/{group_id}/expenses",
        {
            "description": "Neighborhood Market Run",
            "expense_date": "2026-12-04",
            "amount_minor": 8400,
            "paid_by_user_id": alex["id"],
            "split_mode": "equal",
            "participants": [alex["id"], sam["id"]],
            "tags": ["groceries"],
        },
    )
    assert st == 201, f"seed duplicate expense failed: {st} {created}"
    return group_id, alex["email"], sam["email"]


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()

        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("tab", name="Import")).to_be_visible()

        group_id, alex_email, sam_email = seed_duplicate_expense(page)
        export_path = tmp_path / "splitwise-synthetic-export.json"
        export_path.write_text(
            json.dumps(build_synthetic_splitwise_export(alex_email, sam_email), indent=2),
            encoding="utf-8",
        )

        page.reload(wait_until="networkidle")
        page.get_by_role("tab", name="Import").click()
        panel = page.get_by_role("tabpanel", name="Import")
        expect(panel).to_be_visible()

        file_input = panel.locator('input[type="file"][name="statement"]')
        assert ".json" in (file_input.get_attribute("accept") or ""), "Expected .json in accept attribute"

        # 1. Upload synthetic Splitwise JSON -> Setup Panel appears.
        file_input.set_input_files(str(export_path))
        setup_card = panel.locator(".splitwise-setup-card")
        expect(setup_card).to_be_visible()
        expect(setup_card.get_by_text("Existing group history detected:")).to_be_visible()
        expect(setup_card.get_by_text("1 deleted skipped")).to_be_visible()
        expect(setup_card.get_by_text("1 non-USD skipped")).to_be_visible()

        # Verify Non-group friend filter works and then switch back to Oak Street Apt.
        group_select = setup_card.get_by_label("Splitwise group to import")
        group_select.select_option("0")
        expect(setup_card.get_by_text("Filter non-group expenses by friend")).to_be_visible()
        expect(setup_card.get_by_text("Casey Friend (1)")).to_be_visible()
        group_select.select_option("777")

        # Rename stub placeholder member Jordan -> "Jordan (Guest)"
        stub_select = setup_card.locator("#sw-map-203")
        expect(stub_select).to_have_value("__create_stub__")
        stub_name_input = setup_card.locator("#sw-stub-203")
        expect(stub_name_input).to_be_visible()
        stub_name_input.fill("Jordan Guest")

        # Verify checkboxes default checked and test "Since last Splitwise settlement" preset.
        expect(setup_card.get_by_label("Include historical settlement payments")).to_be_checked()
        expect(
            setup_card.get_by_label("Include opening balance carry-forward if starting mid-cycle")
        ).to_be_checked()
        since_btn = setup_card.get_by_role("button", name="Since last Splitwise settlement", exact=False)
        expect(since_btn).to_be_visible()
        since_btn.click()
        # Latest settlement in Oak Street Apt is 2026-12-10 -> next day 2026-12-11.
        expect(setup_card.get_by_label("From date (optional)")).to_have_value("2026-12-11")
        # Reset from_date to 2026-12-01 so draft includes opening balance + duo dinner + duplicate + settlement.
        setup_card.get_by_label("From date (optional)").fill("2026-12-01")

        assert_no_horizontal_overflow(page, "desktop-splitwise-setup")
        maybe_shot(page, shot_dir, "desktop-light-splitwise-setup.png", full_page=True)

        # 2. Create Review Draft -> should auto-open in Compact view (>25 rows).
        setup_card.get_by_role("button", name="Create Review Draft").click()
        review_card = panel.locator(".import-review-card")
        expect(review_card).to_be_visible()
        expect(review_card.get_by_role("button", name="Detailed view")).to_be_visible()
        expect(review_card.locator(".import-compact-row").first).to_be_visible()
        expect(review_card.get_by_text("Pending placeholder members:")).to_be_visible()
        expect(review_card.get_by_text("Jordan Guest").first).to_be_visible()

        # Verify filter chips, filter-scoped bulk select, & inline settlement expand.
        review_card.get_by_role("button", name="Settlements (1)").click()
        expect(review_card.locator(".import-compact-row")).to_have_count(1)
        expect(review_card.get_by_text("Sam → Alex", exact=True)).to_be_visible()
        # Bulk action buttons must be scoped to visible filtered rows.
        expect(review_card.get_by_role("button", name="Deselect visible (1)", exact=True)).to_be_visible()
        review_card.get_by_role("button", name="Deselect visible (1)", exact=True).click()
        expect(review_card.locator(".import-compact-row input[type='checkbox']").first).not_to_be_checked(timeout=10000)
        review_card.get_by_role("button", name="Select visible (1)", exact=True).click()
        expect(review_card.locator(".import-compact-row input[type='checkbox']").first).to_be_checked(timeout=10000)
        review_card.get_by_role("button", name="Edit Sam → Alex").click()
        expect(review_card.locator("input[value='Mid-month Venmo payback'], textarea").first).to_be_visible()
        review_card.get_by_role("button", name="Collapse", exact=False).click()

        review_card.get_by_role("button", name="Duplicates (1)").click()
        expect(review_card.locator(".import-compact-row")).to_have_count(1)
        expect(review_card.locator(".import-compact-title", has_text="Neighborhood Market Run")).to_be_visible()

        review_card.get_by_role("button", name="All (", exact=False).click()
        assert review_card.locator(".import-compact-row").count() >= 26, (
            f"Expected >= 26 compact rows, got {review_card.locator('.import-compact-row').count()}"
        )

        # Test bulk actions on All: Select all -> Deselect duplicates -> verify duplicate stays unchecked.
        dup_row_checkbox = review_card.locator(".import-compact-row.is-duplicate input[type='checkbox']").first
        expect(dup_row_checkbox).not_to_be_checked()
        review_card.get_by_role("button", name="Select all", exact=True).click()
        expect(dup_row_checkbox).to_be_checked(timeout=10000)
        review_card.get_by_role("button", name="Deselect duplicates", exact=True).click()
        expect(dup_row_checkbox).not_to_be_checked(timeout=10000)

        assert_no_horizontal_overflow(page, "desktop-splitwise-compact-review")
        maybe_shot(page, shot_dir, "desktop-light-splitwise-review.png", full_page=True)

        # Open commit confirmation modal and screenshot before committing.
        commit_btn = review_card.get_by_role("button", name="Commit Selected (", exact=False)
        commit_btn.click()
        dialog = page.get_by_role("dialog")
        expect(dialog).to_be_visible()
        expect(dialog.get_by_text("Jordan Guest").first).to_be_visible()
        maybe_shot(page, shot_dir, "desktop-light-splitwise-confirm.png", full_page=False)

        # Verify dark mode and 390x844 mobile on the review draft before committing!
        dialog.get_by_role("button", name="Cancel").click()
        expect(dialog).not_to_be_visible()

        dark_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="dark")
        dpage = dark_ctx.new_page()
        attach_error_listeners(dpage, console_errors, page_errors)
        dpage.goto(base_url, wait_until="networkidle")
        dpage.get_by_role("button", name="Alex", exact=False).first.click()
        dpage.get_by_role("tab", name="Import").click()
        dpage.get_by_role("button", name="Open Draft", exact=False).first.click()
        expect(dpage.locator(".import-review-card")).to_be_visible()
        assert_no_horizontal_overflow(dpage, "desktop-dark-splitwise-review")
        maybe_shot(dpage, shot_dir, "desktop-dark-splitwise-review.png", full_page=True)
        dark_ctx.close()

        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)
        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        mpage.get_by_role("tab", name="Import").click()
        mpage.get_by_role("button", name="Open Draft", exact=False).first.click()
        expect(mpage.locator(".import-review-card")).to_be_visible()
        assert_no_horizontal_overflow(mpage, "mobile-splitwise-review")
        maybe_shot(mpage, shot_dir, "mobile-light-splitwise-review.png", full_page=True)
        mobile_ctx.close()

        # Verify stub user Jordan Guest is NOT in Household yet before commit.
        st, pre_detail = api_json(page, "GET", f"/api/groups/{group_id}")
        assert st == 200
        assert not any(m["name"] == "Jordan Guest" for m in pre_detail["members"]), (
            "Placeholder member should not be in group before commit"
        )

        # Now commit on desktop page!
        commit_btn.click()
        expect(page.get_by_role("dialog")).to_be_visible()
        page.get_by_role("dialog").get_by_role("button", name="Confirm Commit").click()
        expect(panel.get_by_role("status").filter(has_text="Committed").first).to_be_visible(timeout=15000)

        # Navigate to Settings tab and verify exact Jordan Guest + Placeholder member row without reload.
        page.get_by_role("tab", name="Settings").click()
        settings_panel = page.get_by_role("tabpanel", name="Settings")
        expect(settings_panel).to_be_visible()
        stub_member_row = settings_panel.locator("li, .member-row, .settings-member-row").filter(
            has_text="Jordan Guest"
        ).filter(has_text="Placeholder")
        expect(stub_member_row).to_have_count(1)
        expect(stub_member_row.get_by_text("Placeholder", exact=True)).to_be_visible()
        assert_no_horizontal_overflow(page, "desktop-settings-placeholder-badge")
        maybe_shot(page, shot_dir, "desktop-light-settings-placeholder.png", full_page=True)

        # Verify Jordan Guest is marked is_stub=true and committed settlement has inverted direction.
        st, post_detail = api_json(page, "GET", f"/api/groups/{group_id}")
        assert st == 200
        members_by_name = {m["name"]: m for m in post_detail["members"]}
        stub_member = members_by_name.get("Jordan Guest")
        assert stub_member is not None and stub_member.get("is_stub") is True, (
            f"Expected Jordan Guest with is_stub=True, got {post_detail['members']}"
        )
        alex_member = next(m for m in post_detail["members"] if m["name"].startswith("Alex"))
        sam_member = next(m for m in post_detail["members"] if m["name"].startswith("Sam"))

        st, ledger_resp = api_json(page, "GET", f"/api/groups/{group_id}/ledger?include_settled=true")
        assert st == 200
        open_settlements = ledger_resp.get("open_settlements") or []
        settled_items = ledger_resp.get("settled_items") or []
        all_settlements = open_settlements + [
            item for item in settled_items if item.get("item_type") == "settlement"
        ]
        found_sw_settlement = any(
            s.get("from_user_id") == sam_member["id"]
            and s.get("to_user_id") == alex_member["id"]
            and (s.get("amount_minor") == 4000 or s.get("total_minor") == 4000)
            and s.get("method") == "venmo"
            for s in all_settlements
        )
        assert found_sw_settlement, (
            f"Expected inverted Venmo settlement Sam->Alex $40.00 in ledger, got open={open_settlements} settled={settled_items}"
        )

        desktop_ctx.close()
        browser.close()

    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing server binary at {BINARY}; run `task build` first.")

    shot_env = (
        os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
        or os.environ.get("SCREENSHOT_DIR", "").strip()
    )
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-sw-") as tmp:
        tmp_path = pathlib.Path(tmp)
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "DATABASE_PATH": str(tmp_path / "splitledger.db"),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
                "GEMINI_API_KEY": "",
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
            run_tests(base_url, shot_dir, tmp_path)
            print("OK: Splitwise JSON import Playwright E2E passed (desktop light/dark + mobile + settings badge).")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
