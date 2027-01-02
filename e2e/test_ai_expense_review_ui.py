#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for pre-save AI expense review & diff card (#564)."""

from __future__ import annotations

import datetime
import json
import pathlib

from playwright.sync_api import Page, Route, expect, sync_playwright

from harness import (
    assert_no_horizontal_overflow,
    attach_error_listeners,
    get_shot_dir,
    maybe_shot,
    run_server,
)


def _api_json(page: Page, method: str, path: str, body: dict | None = None) -> dict:
    res = page.evaluate(
        """async ({ method, path, body }) => {
            const resp = await fetch(path, {
                method,
                headers: body ? { 'Content-Type': 'application/json' } : undefined,
                body: body ? JSON.stringify(body) : undefined,
            });
            const text = await resp.text();
            return { ok: resp.ok, status: resp.status, text };
        }""",
        {"method": method, "path": path, "body": body},
    )
    if not res["ok"]:
        raise AssertionError(f"{method} {path} failed ({res['status']}): {res['text']}")
    return json.loads(res["text"]) if res["text"] else {}


def _login_as_alex(page: Page, base_url: str) -> tuple[str, str, str]:
    page.goto(base_url, wait_until="networkidle")
    page.get_by_role("button", name="Alex", exact=False).first.click()
    expect(page.get_by_role("button", name="Add Expense")).to_be_visible()
    groups = _api_json(page, "GET", "/api/groups")
    group_list = groups if isinstance(groups, list) else groups.get("groups", [])
    group_id = next(g["id"] for g in group_list if g.get("name") == "Household")
    detail = _api_json(page, "GET", f"/api/groups/{group_id}")
    members = detail["members"]
    alex_id = next(m["id"] for m in members if "Alex" in m["name"])
    sam_id = next(m["id"] for m in members if "Sam" in m["name"])
    return group_id, alex_id, sam_id


def _create_expense_via_form(
    page: Page, payee: str, desc: str, date_iso: str, amount: str
) -> None:
    page.get_by_role("button", name="Add Expense").click()
    dialog = page.locator("dialog[open]")
    if payee:
        dialog.locator("#add-exp-payee").fill(payee)
    if desc:
        dialog.locator("#add-exp-desc").fill(desc)
    dialog.locator("#add-exp-date").fill(date_iso)
    dialog.locator("#add-exp-amount").fill(amount)
    dialog.get_by_role("button", name="Add Expense").click()
    expect(dialog).to_be_hidden()


def _install_hold_ai_review_fetch(page: Page) -> None:
    page.evaluate(
        """() => {
            window.__origFetch = window.fetch.bind(window);
            window.__aiReviewHoldActive = false;
            window.fetch = (input, init) => {
                const url = typeof input === 'string' ? input : (input && input.url) || '';
                if (window.__aiReviewHoldActive && url.includes('/expenses/ai-review')) {
                    return new Promise((_, reject) => {
                        const sig = init && init.signal;
                        const onAbort = () => reject(new DOMException('Aborted', 'AbortError'));
                        if (sig && sig.aborted) return onAbort();
                        if (sig) sig.addEventListener('abort', onAbort, { once: true });
                    });
                }
                return window.__origFetch(input, init);
            };
        }"""
    )


def _set_hold(page: Page, active: bool) -> None:
    page.evaluate("(a) => { window.__aiReviewHoldActive = a; }", active)


def _assert_no_ai_notice(page: Page) -> None:
    expect(page.locator("[data-testid='ai-review-card']")).to_have_count(0)
    expect(page.locator("text=/ai review/i")).to_have_count(0)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    today_iso = datetime.datetime.now(datetime.timezone.utc).date().isoformat()

    with sync_playwright() as p:
        browser = p.chromium.launch()
        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        group_id, alex_id, sam_id = _login_as_alex(page, base_url)
        _install_hold_ai_review_fetch(page)

        # Seed an existing expense and recurring rule for duplicate/match enrichment.
        dup_exp = _api_json(
            page,
            "POST",
            f"/api/groups/{group_id}/expenses",
            {
                "payee": "Trader Joe's",
                "description": "Weekly groceries",
                "expense_date": today_iso,
                "amount_minor": 4500,
                "paid_by_user_id": alex_id,
                "category": "Groceries",
            },
        )
        rr = _api_json(
            page,
            "POST",
            f"/api/groups/{group_id}/recurring",
            {
                "payee": "Trader Joe's",
                "description": "Monthly staples",
                "amount_minor": 4500,
                "paid_by_user_id": sam_id,
                "frequency": "monthly",
                "next_run_date": today_iso,
                "category": "Groceries",
            },
        )

        # 1. Fail-open on real unconfigured backend (no GEMINI_API_KEY) for create & update.
        _create_expense_via_form(page, "Corner Bakery", "Croissants", today_iso, "12.50")
        bakery_card = page.locator(".ledger-card").filter(has_text="Corner Bakery").first
        expect(bakery_card).to_be_visible()
        _assert_no_ai_notice(page)

        bakery_card.click()
        page.get_by_role("button", name="Edit").click()
        page.locator("#edit-desc").fill("Croissants and coffee")
        page.get_by_role("button", name="Save Changes").click()
        expect(page.get_by_role("heading", name="Croissants and coffee")).to_be_visible()
        _assert_no_ai_notice(page)
        page.get_by_role("button", name="Back to Ledger").click()
        expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

        # 2. Mocked 503 and abort fail open silently on create & update.
        def fail_503(route: Route) -> None:
            route.fulfill(status=503, content_type="application/json", body='{"error":"down"}')

        page.route("**/expenses/ai-review", fail_503)
        _create_expense_via_form(page, "Tea House", "Matcha", today_iso, "8.00")
        tea_card = page.locator(".ledger-card").filter(has_text="Tea House").first
        expect(tea_card).to_be_visible()
        _assert_no_ai_notice(page)
        page.unroute("**/expenses/ai-review", fail_503)

        def fail_abort(route: Route) -> None:
            route.abort("failed")

        page.route("**/expenses/ai-review", fail_abort)
        tea_card.click()
        page.get_by_role("button", name="Edit").click()
        page.locator("#edit-desc").fill("Iced matcha")
        page.get_by_role("button", name="Save Changes").click()
        expect(page.get_by_role("heading", name="Iced matcha")).to_be_visible()
        _assert_no_ai_notice(page)
        page.get_by_role("button", name="Back to Ledger").click()
        page.unroute("**/expenses/ai-review", fail_abort)

        # 3. Create + Skip & save now while review request is held in flight.
        _set_hold(page, True)
        page.evaluate(
            """() => {
                window.__createExpensePosts = 0;
                const prev = window.fetch;
                window.fetch = (input, init) => {
                    const url = typeof input === 'string' ? input : (input && input.url) || '';
                    const method = ((init && init.method) || 'GET').toUpperCase();
                    if (method === 'POST' && /\\/expenses(\\?|$)/.test(url)) {
                        window.__createExpensePosts += 1;
                    }
                    return prev(input, init);
                };
            }"""
        )
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-payee").fill("Quick Coffee")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("5.50")
        dialog.get_by_role("button", name="Add Expense").click()
        skip_btn = dialog.get_by_role("button", name="Skip & save now")
        expect(skip_btn).to_be_visible()
        expect(dialog.get_by_role("button", name="Reviewing…")).to_be_visible()
        skip_btn.click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Quick Coffee").first).to_be_visible()
        _assert_no_ai_notice(page)
        post_count = page.evaluate("() => window.__createExpensePosts")
        assert post_count == 1, f"expected exactly 1 POST /expenses after Skip & save now, got {post_count}"
        _set_hold(page, False)

        # 4. Create + rich Diff Card (financial + metadata + payee-from-description + dup + recurring).
        create_review_payload = {
            "status": "ok",
            "summary": "Caught an amount typo, payer mismatch, and payee embedded in description.",
            "duplicates": [
                {
                    "expense_id": dup_exp["id"],
                    "payee": "Trader Joe's",
                    "description": "Weekly groceries",
                    "expense_date": today_iso,
                    "amount_minor": 4500,
                    "currency": "USD",
                    "paid_by_user_id": alex_id,
                    "paid_by_name": "Alex",
                    "confidence": "high",
                    "reason": "Same merchant after fixing amount typo",
                }
            ],
            "matches": [
                {
                    "kind": "recurring_rule",
                    "target_id": rr["id"],
                    "title": "Trader Joe's — Monthly staples",
                    "subtitle": f"monthly · next {today_iso}",
                    "amount_minor": 4500,
                    "currency": "USD",
                    "frequency": "monthly",
                    "reason": "Matches your monthly Trader Joe's rule",
                }
            ],
            "proposed_changes": [
                {
                    "field": "amount_minor",
                    "financial": True,
                    "reason": "Looks like a decimal typo vs ~$45 typical run",
                    "current_minor": 450000,
                    "proposed_minor": 4500,
                },
                {
                    "field": "paid_by_user_id",
                    "financial": True,
                    "reason": "Sam usually pays this recurring bill",
                    "current_string": alex_id,
                    "proposed_string": sam_id,
                    "current_label": "Alex",
                    "proposed_label": "Sam",
                },
                {
                    "field": "split_mode",
                    "financial": True,
                    "reason": "Shared household groceries split equally",
                    "current_string": "personal",
                    "proposed_string": "equal",
                },
                {
                    "field": "payee",
                    "reason": "Extracted merchant from description",
                    "current_string": "",
                    "proposed_string": "Trader Joe's",
                },
                {
                    "field": "description",
                    "reason": "Removed duplicated merchant prefix",
                    "current_string": "Trader Joes groceries",
                    "proposed_string": "Groceries",
                },
                {
                    "field": "category",
                    "reason": "Matches past Trader Joe's expenses",
                    "current_string": "Other",
                    "proposed_string": "Groceries",
                },
                {
                    "field": "tags",
                    "reason": "Consistent household grocery tags",
                    "current_tags": [],
                    "proposed_tags": ["groceries", "weekly"],
                },
                {
                    "field": "icon",
                    "reason": "Suggested grocery icon",
                    "current_string": "",
                    "proposed_string": "🛒",
                },
                {
                    "field": "metadata",
                    "reason": "Matches usual store metadata",
                    "current_metadata": {},
                    "proposed_metadata": {"store": "101"},
                },
            ],
        }

        def fulfill_create_review(route: Route) -> None:
            route.fulfill(
                status=200,
                content_type="application/json",
                body=json.dumps(create_review_payload),
            )

        page.route("**/expenses/ai-review", fulfill_create_review)
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Trader Joes groceries")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("4500.00")
        dialog.get_by_role("button", name="Add Expense").click()

        card = dialog.locator("[data-testid='ai-review-card']")
        expect(card).to_be_visible()
        expect(card).to_contain_text("Proposed Changes (9)")
        expect(card.locator(".ai-review-pill-financial")).to_have_count(3)
        expect(card).to_contain_text("$4,500.00")
        expect(card).to_contain_text("$45.00")
        expect(card).to_contain_text("Trader Joe's")
        assert_no_horizontal_overflow(page, "ai-review-create-diff-desktop")
        maybe_shot(page, shot_dir, "ai_review_create_diff_desktop.png", full_page=False)

        # Check Select none (recurring link still checked -> Accept & Save; unchecked -> Save Anyway) -> Select all.
        card.get_by_role("button", name="Select none").click()
        expect(card.get_by_role("button", name="Accept & Save")).to_be_visible()
        recurring_cb = card.get_by_role("checkbox", name="Link to recurring rule:", exact=False)
        recurring_cb.uncheck()
        expect(card.get_by_role("button", name="Save Anyway")).to_be_visible()
        recurring_cb.check()
        card.get_by_role("button", name="Select all").click()
        expect(card.get_by_role("button", name="Accept 9 Changes & Save")).to_be_visible()

        # Uncheck Icon so we verify per-field cherry-pick.
        icon_row = card.locator(".ai-review-change-item").filter(has_text="Icon")
        icon_row.locator("input[type='checkbox']").uncheck()
        expect(card.get_by_role("button", name="Accept 8 Changes & Save")).to_be_visible()
        card.get_by_role("button", name="Accept 8 Changes & Save").click()
        expect(dialog).to_be_hidden()

        # Verify persisted values via API.
        ledger = _api_json(page, "GET", f"/api/groups/{group_id}/ledger")
        tj_item = next(
            (
                it
                for it in ledger["open_expenses"]
                if it.get("payee") == "Trader Joe's"
                and it.get("description") == "Groceries"
                and it.get("paid_by_user_id") == sam_id
            ),
            None,
        )
        assert tj_item is not None, f"Missing accepted item in open_expenses: {[(it.get('payee'), it.get('description'), it.get('amount_minor'), it.get('paid_by_user_id')) for it in ledger['open_expenses']]}"
        assert tj_item["amount_minor"] == 4500, tj_item
        assert tj_item["category"] == "Groceries", tj_item
        assert "weekly" in tj_item.get("tags", []), tj_item
        assert tj_item.get("icon", "") == "", f"expected unchecked icon omitted: {tj_item}"
        detail = _api_json(page, "GET", f"/api/groups/{group_id}/expenses/{tj_item['id']}")
        assert detail.get("split_mode") == "equal", f"expected split_mode=equal, got {detail.get('split_mode')}"
        assert detail.get("metadata", {}).get("store") == "101", detail
        assert detail.get("recurring_rule_id") == rr["id"], detail

        # 5. Create + Reject & Save As-Is.
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Keep Original Entry")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("99.00")
        dialog.get_by_role("button", name="Add Expense").click()
        card = dialog.locator("[data-testid='ai-review-card']")
        expect(card).to_be_visible()
        card.get_by_role("button", name="Reject & Save As-Is").click()
        expect(dialog).to_be_hidden()
        expect(page.locator(".ledger-card").filter(has_text="Keep Original Entry").first).to_be_visible()

        # 6. Create + Duplicate Replace -> ReplaceExpenseConfirmPanel.
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Replace Trigger")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("45.00")
        dialog.get_by_role("button", name="Add Expense").click()
        # Deterministic duplicate check pauses once for $45.00 on today_iso; click Add Anyway to reach AI review.
        expect(dialog.get_by_role("button", name="Add Anyway")).to_be_visible()
        dialog.get_by_role("button", name="Add Anyway").click()
        card = dialog.locator("[data-testid='ai-review-card']")
        expect(card).to_be_visible()
        card.get_by_role("button", name="Replace").click()
        expect(dialog.locator("text=/replace existing expense/i").first).to_be_visible()
        dialog.get_by_role("button", name="Back").first.click()
        dialog.get_by_role("button", name="Cancel").click()
        page.get_by_role("button", name="Discard changes", exact=True).click()
        expect(page.locator("dialog[open]")).to_have_count(0)

        # 7. Mobile screenshot of Create Diff Card (390x844) + >= 44px touch targets.
        page.set_viewport_size({"width": 390, "height": 844})
        page.get_by_role("button", name="Add Expense").click()
        dialog = page.locator("dialog[open]")
        dialog.locator("#add-exp-desc").fill("Trader Joes groceries")
        dialog.locator("#add-exp-date").fill(today_iso)
        dialog.locator("#add-exp-amount").fill("4500.00")
        dialog.get_by_role("button", name="Add Expense").click()
        card = dialog.locator("[data-testid='ai-review-card']")
        expect(card).to_be_visible()
        assert_no_horizontal_overflow(page, "ai-review-create-diff-mobile")
        for btn_label in ("Replace", "Select all", "Back to Edit", "Reject & Save As-Is"):
            box = card.get_by_role("button", name=btn_label).first.bounding_box()
            assert box is not None and box["height"] >= 44, f"mobile button {btn_label!r} height < 44px: {box}"
        maybe_shot(page, shot_dir, "ai_review_create_diff_mobile.png", full_page=False)
        card.get_by_role("button", name="Back to Edit").click()
        dialog.get_by_role("button", name="Cancel").click()
        page.get_by_role("button", name="Discard changes", exact=True).click()
        expect(page.locator("dialog[open]")).to_have_count(0)
        page.set_viewport_size({"width": 1280, "height": 860})
        page.unroute("**/expenses/ai-review", fulfill_create_review)

        # 8. Update + Diff Card accept (with screenshot).
        edit_review_payload = {
            "status": "ok",
            "summary": "Suggested category and typo fix for this expense.",
            "duplicates": [],
            "matches": [],
            "proposed_changes": [
                {
                    "field": "amount_minor",
                    "financial": True,
                    "reason": "Fix likely typo",
                    "current_minor": 1250,
                    "proposed_minor": 1520,
                },
                {
                    "field": "payee",
                    "reason": "Standardize merchant name",
                    "current_string": "Corner Bakery",
                    "proposed_string": "Corner Bakery Cafe",
                },
            ],
        }

        def fulfill_edit_review(route: Route) -> None:
            route.fulfill(
                status=200,
                content_type="application/json",
                body=json.dumps(edit_review_payload),
            )

        page.route("**/expenses/ai-review", fulfill_edit_review)
        page.locator(".ledger-card").filter(has_text="Corner Bakery").first.click()
        page.get_by_role("button", name="Edit").click()
        page.locator("#edit-desc").fill("Croissants, coffee & jam")
        page.get_by_role("button", name="Save Changes").click()
        edit_card = page.locator("[data-testid='ai-review-card']")
        expect(edit_card).to_be_visible()
        expect(edit_card).to_contain_text("Corner Bakery Cafe")
        assert_no_horizontal_overflow(page, "ai-review-edit-diff-desktop")
        maybe_shot(page, shot_dir, "ai_review_edit_diff_desktop.png", full_page=False)
        edit_card.get_by_role("button", name="Accept 2 Changes & Save").click()
        expect(page.locator("text=Corner Bakery Cafe").first).to_be_visible()
        expect(page.locator("text=$15.20").first).to_be_visible()
        page.unroute("**/expenses/ai-review", fulfill_edit_review)

        desktop_ctx.close()
        browser.close()

    unexpected_console = [
        err
        for err in console_errors
        if err
        not in (
            "Failed to load resource: the server responded with a status of 503 (Service Unavailable)",
            "Failed to load resource: net::ERR_FAILED",
        )
    ]
    if unexpected_console or page_errors:
        raise AssertionError(f"Browser errors:\nconsole={unexpected_console}\npage={page_errors}")
    print("test_ai_expense_review_ui passed")


def main() -> None:
    shot_dir = get_shot_dir()
    with run_server(temp_prefix="splitledger-e2e-ai-review-") as srv:
        run_tests(srv.base_url, shot_dir)


def test_ai_expense_review_ui() -> None:
    main()


if __name__ == "__main__":
    main()
