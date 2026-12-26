#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for Phase 4 Ephemeral Statement Import & Private Drafts UI."""

from __future__ import annotations

import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from nav_helpers import close_app_menu, open_app_menu, open_profile, switch_demo_user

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


def ensure_seed_expenses(page: Page) -> str:
    """Ensure Household has Costco Wholesale Run ($142.00, 2026-12-20) and Trader Joe's — Groceries ($120.00, 2026-12-05)."""
    status, groups_resp = api_json(page, "GET", "/api/groups")
    assert status == 200, f"list groups failed: {status} {groups_resp}"
    groups = groups_resp.get("groups") or []
    household = next((g for g in groups if g["name"] == "Household"), groups[0])
    group_id = household["id"]

    status, group_detail = api_json(page, "GET", f"/api/groups/{group_id}")
    assert status == 200, f"get group detail failed: {status} {group_detail}"
    member_ids = [m["id"] for m in (group_detail.get("members") or [])]

    status, me = api_json(page, "GET", "/api/auth/me")
    assert status == 200
    alex_id = me["id"]

    status, ledger = api_json(page, "GET", f"/api/groups/{group_id}/ledger?include_settled=true")
    assert status == 200, f"get ledger failed: {status} {ledger}"

    open_exps = ledger.get("open_expenses") or []
    settled_items = ledger.get("settled_items") or []

    def has_expense(desc: str, date: str, amount_minor: int, payee: str = "") -> bool:
        for e in open_exps:
            if (
                e.get("payee", "") == payee
                and e.get("description") == desc
                and e.get("expense_date") == date
                and e.get("amount_minor") == amount_minor
            ):
                return True
        for s in settled_items:
            if (
                not s.get("removed_above_line")
                and s.get("payee", "") == payee
                and s.get("description") == desc
                and s.get("expense_date") == date
                and s.get("total_minor") == amount_minor
            ):
                return True
        return False

    if not has_expense("Costco Wholesale Run", "2026-12-20", 14200):
        st, created = api_json(
            page,
            "POST",
            f"/api/groups/{group_id}/expenses",
            {
                "description": "Costco Wholesale Run",
                "expense_date": "2026-12-20",
                "amount_minor": 14200,
                "paid_by_user_id": alex_id,
                "split_mode": "equal",
                "participants": member_ids,
                "tags": ["groceries"],
            },
        )
        assert st == 201, f"create Costco Wholesale Run failed: {st} {created}"

    if not has_expense("Groceries", "2026-12-05", 12000, payee="Trader Joe's"):
        st, created = api_json(
            page,
            "POST",
            f"/api/groups/{group_id}/expenses",
            {
                "payee": "Trader Joe's",
                "description": "Groceries",
                "expense_date": "2026-12-05",
                "amount_minor": 12000,
                "paid_by_user_id": alex_id,
                "split_mode": "equal",
                "participants": member_ids,
                "tags": ["groceries"],
            },
        )
        assert st == 201, f"create Trader Joe's — Groceries failed: {st} {created}"

    return group_id


def run_tests(base_url: str, shot_dir: pathlib.Path | None, tmp_path: pathlib.Path) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    expected_403_count = 0
    expected_422_count = 0

    citi_csv = tmp_path / "citi-december.csv"
    citi_csv.write_text(
        "Status,Date,Description,Debit,Credit\n"
        "Cleared,12/21/2026,COSTCO WHSE #0421,142.00,\n"
        "Cleared,12/19/2026,TRADER JOE'S #122,,-18.00\n"
        "Cleared,12/22/2026,BLUE BOTTLE COFFEE,14.75,\n"
        "Cleared,12/22/2026,UNMATCHED BOUTIQUE,,-25.00\n"
        "Cleared,12/23/2026,AUTOPAY PAYMENT - THANK YOU,,-500.00\n",
        encoding="utf-8",
    )

    unstructured_pdf = tmp_path / "bilt.pdf"
    unstructured_pdf.write_bytes(
        b"%PDF-1.4\n1 0 obj\n<< /Length 22 >>\nstream\nBT (No table rows) Tj ET\nendstream\nendobj\n%%EOF\n"
    )

    with sync_playwright() as p:
        browser = p.chromium.launch()

        # --- Desktop flow (1280x860) ---
        desktop_ctx = browser.new_context(viewport={"width": 1280, "height": 860})
        page = desktop_ctx.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("tab", name="Import")).to_be_visible()

        # 1. Seed required Household expenses if not present in demo data.
        group_id = ensure_seed_expenses(page)
        page.reload(wait_until="networkidle")
        expect(page.get_by_role("tab", name="Import")).to_be_visible()

        # 2. Open Import tab, verify zero-retention privacy banner, unchecked Gemini opt-in, clipped file input.
        page.get_by_role("tab", name="Import").click()
        panel = page.get_by_role("tabpanel", name="Import")
        expect(panel).to_be_visible()
        expect(panel.get_by_text("parsed strictly in memory and immediately discarded")).to_be_visible()
        expect(panel.get_by_text("Zero-retention")).to_be_visible()

        gemini_optin = panel.locator('input[type="checkbox"][name="allow_gemini_pdf"]')
        expect(gemini_optin).to_be_visible()
        expect(gemini_optin).not_to_be_checked()

        file_input = panel.locator('input[type="file"][name="statement"]')
        assert ".csv" in (file_input.get_attribute("accept") or "")
        assert ".pdf" in (file_input.get_attribute("accept") or "")
        box = file_input.bounding_box()
        assert box is not None and box["width"] <= 2 and box["height"] <= 2, (
            f"Expected permanently clipped sr-only file input, got bounding box {box}"
        )

        # Verify keyboard arrow-key navigation moves from Import -> Settings -> Ledger and back.
        import_tab = page.get_by_role("tab", name="Import")
        import_tab.focus()
        page.keyboard.press("ArrowRight")
        expect(page.get_by_role("tab", name="Settings")).to_have_attribute("aria-selected", "true")
        page.keyboard.press("ArrowRight")
        expect(page.get_by_role("tab", name="Ledger")).to_have_attribute("aria-selected", "true")
        page.keyboard.press("ArrowLeft")
        expect(page.get_by_role("tab", name="Settings")).to_have_attribute("aria-selected", "true")
        page.keyboard.press("ArrowLeft")
        expect(import_tab).to_have_attribute("aria-selected", "true")

        assert_no_horizontal_overflow(page, "desktop-import-upload")
        maybe_shot(page, shot_dir, "desktop-import-upload.png", full_page=True)

        # 3. Upload Citi CSV statement.
        file_input.set_input_files(str(citi_csv))

        review_card = panel.locator(".import-review-card")
        expect(review_card).to_be_visible()
        expect(review_card.locator(".import-review-header .badge").filter(has_text="CITI")).to_be_visible()
        expect(review_card.locator(".import-review-header .badge").filter(has_text="local_csv")).to_be_visible()
        # Focus moves to review heading on parse.
        expect(review_card.locator("h2.import-heading")).to_be_focused()

        # Verify autopay row is NOT present.
        expect(review_card.get_by_text("AUTOPAY PAYMENT")).to_have_count(0)
        expect(review_card.get_by_text("THANK YOU")).to_have_count(0)

        # 4. Assert Costco duplicate flagged & unchecked with duplicate #groceries tag omitted; Trader Joe's refund linked;
        # Blue Bottle checked; Unmatched Boutique unlinked refund unchecked with warning note.
        costco_row = review_card.locator(".import-row-card").filter(has_text="COSTCO WHSE #0421")
        tj_row = review_card.locator(".import-row-card").filter(has_text="TRADER JOE'S #122")
        bb_row = review_card.locator(".import-row-card").filter(has_text="BLUE BOTTLE COFFEE")
        unmatched_row = review_card.locator(".import-row-card").filter(has_text="UNMATCHED BOUTIQUE")

        expect(costco_row).to_be_visible()
        expect(costco_row.get_by_text("Possible Duplicate", exact=True)).to_be_visible()
        expect(costco_row.get_by_text("Costco Wholesale Run")).to_be_visible()
        expect(costco_row.locator('input[type="checkbox"]').first).not_to_be_checked()
        expect(costco_row.get_by_label("Category")).to_have_value("Groceries")
        expect(costco_row.get_by_label("Tags")).to_have_value("")

        expect(tj_row).to_be_visible()
        expect(tj_row.locator(".badge").filter(has_text="Refund")).to_be_visible()
        expect(tj_row.locator('input[type="checkbox"]').first).to_be_checked()
        tj_parent_select = tj_row.get_by_label("Link Parent Expense")
        expect(tj_parent_select).to_be_visible()
        selected_parent_label = tj_parent_select.evaluate(
            "(el) => el.options[el.selectedIndex]?.textContent || ''"
        )
        assert "Trader Joe's" in selected_parent_label, (
            f"Expected a Trader Joe's parent expense pre-selected, got {selected_parent_label!r}"
        )
        if "Trader Joe's — Groceries" not in selected_parent_label:
            tj_groceries_val = tj_parent_select.evaluate(
                """(el) => {
                    const opt = Array.from(el.options).find(o => o.textContent && o.textContent.includes("Trader Joe's — Groceries"));
                    return opt ? opt.value : '';
                }"""
            )
            assert tj_groceries_val, "Expected Trader Joe's — Groceries option in Link Parent Expense select"
            tj_parent_select.select_option(tj_groceries_val)
            tj_row.get_by_role("button", name="Save Row", exact=False).click()
            expect(tj_row.get_by_text("Saved", exact=True)).to_be_visible()

        expect(bb_row).to_be_visible()
        expect(bb_row.locator('input[type="checkbox"]').first).to_be_checked()

        # Unlinked refund: unchecked by default, calm note visible BEFORE checking, blocking warning when checked.
        expect(unmatched_row).to_be_visible()
        expect(unmatched_row.locator('input[type="checkbox"]').first).not_to_be_checked()
        expect(unmatched_row.get_by_text("Unlinked refund:")).to_be_visible()
        unmatched_row.locator('input[type="checkbox"]').first.check()
        expect(unmatched_row.get_by_text("Parent expense required:")).to_be_visible()
        expect(unmatched_row).to_have_class(
            __import__("re").compile(r"\bis-warning\b")
        )
        unmatched_row.locator('input[type="checkbox"]').first.uncheck()
        expect(unmatched_row.get_by_text("Unlinked refund:")).to_be_visible()

        # Discard Row confirmation modal: Cancel focused by default & keeps row; Discard Row removes it.
        unmatched_row.get_by_role("button", name="Discard Row", exact=False).click()
        dialog = page.locator("dialog[open]")
        expect(dialog).to_be_visible()
        expect(dialog.get_by_role("button", name="Cancel")).to_be_focused()
        dialog.get_by_role("button", name="Cancel").click()
        expect(dialog).to_be_hidden()
        expect(unmatched_row).to_be_visible()

        unmatched_row.get_by_role("button", name="Discard Row", exact=False).click()
        expect(dialog).to_be_visible()
        dialog.get_by_role("button", name="Discard Row").click()
        expect(dialog).to_be_hidden()
        expect(unmatched_row).to_have_count(0)

        assert_no_horizontal_overflow(page, "desktop-import-draft-review")
        maybe_shot(page, shot_dir, "desktop-import-draft-review.png", full_page=True)

        # Grab draft ID via API for cross-user 403 check later (filtering past seeded demo draft).
        st, drafts_resp = api_json(page, "GET", f"/api/import-drafts?group_id={group_id}")
        citi_drafts = [d for d in (drafts_resp.get("drafts") or []) if d.get("filename_hint") == "citi-december.csv"]
        assert st == 200 and len(citi_drafts) == 1
        draft_id = citi_drafts[0]["id"]

        # 5. Edit BLUE BOTTLE COFFEE -> Blue Bottle Morning Latte, tags -> coffee, dining,
        # AND override Split mode to Shares (Alex: 2, Sam: 0) -> save -> assert Sam stays 0 -> reload -> verify persistence!
        bb_row_id = bb_row.get_attribute("data-row-id")
        assert bb_row_id, "Expected data-row-id on import row card"
        bb_by_id = review_card.locator(f'.import-row-card[data-row-id="{bb_row_id}"]')
        bb_by_id.get_by_label("Description").fill("Blue Bottle Morning Latte")
        bb_by_id.get_by_label("Tags").fill("coffee, dining")
        bb_by_id.get_by_label("Split mode").select_option("shares")
        bb_by_id.get_by_label("Alex shares").fill("2")
        bb_by_id.get_by_label("Sam shares").fill("0")
        expect(bb_by_id.locator(".split-summary-box")).to_contain_text("Alex: $14.75")
        expect(bb_by_id.locator(".split-summary-box")).to_contain_text("Sam: $0.00")
        expect(bb_by_id.get_by_text("Unsaved changes")).to_be_visible()
        bb_by_id.get_by_role("button", name="Save Row", exact=False).click()
        expect(bb_by_id.get_by_text("Saved", exact=True)).to_be_visible()
        # Critical regression check: 0-weight member must stay "0", not reset to "1".
        expect(bb_by_id.get_by_label("Alex shares")).to_have_value("2")
        expect(bb_by_id.get_by_label("Sam shares")).to_have_value("0")

        page.reload(wait_until="networkidle")
        expect(page.get_by_role("tab", name="Import")).to_contain_text("2")
        page.get_by_role("tab", name="Import").click()
        panel.get_by_role("button", name="Open Draft citi-december.csv").click()
        expect(review_card).to_be_visible()
        resumed_bb = review_card.locator(".import-row-card").filter(has_text="Blue Bottle Morning Latte")
        expect(resumed_bb).to_be_visible()
        expect(resumed_bb.get_by_label("Tags")).to_have_value("coffee, dining")
        expect(resumed_bb.get_by_label("Split mode")).to_have_value("shares")
        expect(resumed_bb.get_by_label("Alex shares")).to_have_value("2")
        expect(resumed_bb.get_by_label("Sam shares")).to_have_value("0")

        # 6. Strict privacy: switch to Sam -> sees zero drafts + direct GET /api/import-drafts/{draftId} returns 403.
        switch_demo_user(page, "Sam")
        menu_panel = open_app_menu(page)
        expect(menu_panel.get_by_role("button", name="Sam (You)")).to_be_visible()
        close_app_menu(page)
        page.get_by_role("tab", name="Import").click()
        expect(page.get_by_text("No open private drafts")).to_be_visible()
        expect(page.get_by_role("tab", name="Import")).not_to_contain_text("1")

        # Bracket ONLY the intentional cross-user 403 check.
        before_403 = len(console_errors)
        st_sam, err_sam = api_json(page, "GET", f"/api/import-drafts/{draft_id}")
        assert st_sam == 403, f"Expected 403 for Sam reading Alex's draft, got {st_sam}: {err_sam}"
        new_403 = [m for m in console_errors[before_403:] if "403" in m]
        assert len(new_403) == 1, f"Expected exactly 1 403 console error, got {console_errors[before_403:]}"
        expected_403_count += 1
        console_errors[before_403:] = [m for m in console_errors[before_403:] if m not in new_403]

        # Switch back to Alex.
        switch_demo_user(page, "Alex")
        menu_panel = open_app_menu(page)
        expect(menu_panel.get_by_role("button", name="Alex (You)")).to_be_visible()
        close_app_menu(page)
        page.get_by_role("tab", name="Import").click()
        panel.get_by_role("button", name="Open Draft citi-december.csv").click()
        expect(review_card).to_be_visible()

        # 7. Mobile 390x844 layout check & screenshot BEFORE committing, then commit selected and inspect Ledger.
        mobile_ctx = browser.new_context(viewport={"width": 390, "height": 844})
        mpage = mobile_ctx.new_page()
        attach_error_listeners(mpage, console_errors, page_errors)
        mpage.goto(base_url, wait_until="networkidle")
        mpage.get_by_role("button", name="Alex", exact=False).first.click()
        mpage.get_by_role("tab", name="Import").click()
        mpage.get_by_role("button", name="Open Draft citi-december.csv").click()
        expect(mpage.locator(".import-review-card")).to_be_visible()
        assert_no_horizontal_overflow(mpage, "mobile-import-draft-review")
        maybe_shot(mpage, shot_dir, "mobile-import-draft-review.png", full_page=True)
        mobile_ctx.close()

        # Back on desktop: commit selected (Blue Bottle Morning Latte + Trader Joe's refund).
        commit_btn = review_card.get_by_role("button", name="Commit Selected", exact=False)
        expect(commit_btn).to_contain_text("2:")
        commit_btn.click()

        success_banner = panel.locator(".import-commit-banner")
        expect(success_banner).to_be_visible()
        expect(success_banner).to_contain_text("1 expense")
        expect(success_banner).to_contain_text("1 linked refund")

        # Partial commit state: committed rows show Committed badge; Costco remains uncommitted & editable across reload.
        expect(review_card.locator(".import-row-card.is-committed")).to_have_count(2)
        expect(costco_row.get_by_label("Description")).to_be_enabled()
        page.reload(wait_until="networkidle")
        page.get_by_role("tab", name="Import").click()
        panel.get_by_role("button", name="Open Draft citi-december.csv").click()
        expect(review_card.locator(".import-row-card.is-committed")).to_have_count(2)
        expect(review_card.locator(".import-row-card").filter(has_text="COSTCO WHSE #0421").get_by_label("Description")).to_be_enabled()

        # Navigate to Ledger and verify committed expense (with 2:0 shares split!) & confirmed linked refund above settlement line.
        page.get_by_role("tab", name="Ledger").click()
        expect(page.get_by_role("tabpanel", name="Ledger")).to_be_visible()

        bb_card = page.locator(".ledger-card").filter(has_text="Blue Bottle Morning Latte").filter(has_text="$14.75")
        expect(bb_card).to_be_visible()
        expect(bb_card.locator(".badge-category")).to_have_text("Dining")
        expect(bb_card).not_to_contain_text("#coffee")
        expect(bb_card).not_to_contain_text("#dining")
        expect(bb_card).not_to_contain_text("Shares (Alex 2)")
        expect(bb_card).to_contain_text("You paid $14.75")
        expect(bb_card).to_contain_text("No balance impact")

        refund_card = page.locator(".ledger-card-refund-confirmed").filter(has_text="TRADER JOE'S #122").filter(has_text="$18.00")
        expect(refund_card).to_be_visible()
        expect(refund_card).to_contain_text("Linked refund")
        expect(refund_card).to_contain_text("Trader Joe's — Groceries")

        # Strictly require .settlement-line exists AND committed items appear above it.
        order_result = page.evaluate(
            """() => {
                const sep = document.querySelector('.settlement-line');
                if (!sep) return { ok: false, reason: 'missing .settlement-line' };
                const cards = Array.from(document.querySelectorAll('.ledger-card'));
                const bb = cards.find(c => c.textContent?.includes('Blue Bottle Morning Latte'));
                const rf = cards.find(c => c.textContent?.includes("TRADER JOE'S #122") && c.textContent?.includes('Linked refund'));
                if (!bb || !rf) return { ok: false, reason: 'missing committed card(s)' };
                const above = Boolean(
                    (bb.compareDocumentPosition(sep) & Node.DOCUMENT_POSITION_FOLLOWING) &&
                    (rf.compareDocumentPosition(sep) & Node.DOCUMENT_POSITION_FOLLOWING)
                );
                return { ok: above, reason: above ? '' : 'committed item below settlement line' };
            }"""
        )
        assert order_result["ok"], f"Settlement line ordering failed: {order_result}"

        # 8. Unstructured PDF upload: opt-in unchecked -> retry callout (bracketed 422, no draft created), then retry -> mock_pdf draft!
        page.get_by_role("tab", name="Import").click()
        st_before, drafts_before = api_json(page, "GET", f"/api/import-drafts?group_id={group_id}")
        assert st_before == 200
        count_before = len(drafts_before.get("drafts") or [])

        gemini_optin = panel.locator('input[type="checkbox"][name="allow_gemini_pdf"]')
        gemini_optin.uncheck()

        # Bracket ONLY the intentional unchecked-PDF 422 response.
        before_422 = len(console_errors)
        panel.locator('input[type="file"][name="statement"]').set_input_files(str(unstructured_pdf))
        retry_callout = panel.locator(".import-retry-callout")
        expect(retry_callout).to_be_visible()
        expect(retry_callout).to_contain_text("Local PDF parsing could not extract transactions")
        expect(retry_callout).to_contain_text("bilt.pdf")
        new_422 = [m for m in console_errors[before_422:] if "422" in m]
        assert len(new_422) == 1, f"Expected exactly 1 422 console error, got {console_errors[before_422:]}"
        expected_422_count += 1
        console_errors[before_422:] = [m for m in console_errors[before_422:] if m not in new_422]

        st_mid, drafts_mid = api_json(page, "GET", f"/api/import-drafts?group_id={group_id}")
        assert st_mid == 200 and len(drafts_mid.get("drafts") or []) == count_before, (
            "No draft should be created when local PDF parsing fails with opt-in disabled"
        )

        # Click Retry with Gemini opt-in -> succeeds in mock mode (mock_pdf badge!) and resets checkbox unchecked!
        retry_callout.get_by_role("button", name="Retry with Gemini opt-in").click()
        expect(review_card).to_be_visible()
        expect(review_card.locator(".import-review-header .badge").filter(has_text="mock_pdf")).to_be_visible()
        expect(review_card.locator(".import-review-header").get_by_text("PDF", exact=True)).to_be_visible()
        expect(gemini_optin).not_to_be_checked()

        # 9. Discard Draft confirmation modal: Cancel keeps draft, Discard removes it.
        review_card.get_by_role("button", name="Discard Draft").click()
        expect(dialog).to_be_visible()
        expect(dialog.get_by_role("button", name="Cancel")).to_be_focused()
        dialog.get_by_role("button", name="Cancel").click()
        expect(dialog).to_be_hidden()
        expect(review_card).to_be_visible()

        review_card.get_by_role("button", name="Discard Draft").click()
        expect(dialog).to_be_visible()
        dialog.get_by_role("button", name="Discard Draft").click()
        expect(dialog).to_be_hidden()
        expect(review_card).to_be_hidden()

        # 10. Logout clears Import tab draft state cleanly (re-signing in as Sam shows no badge).
        open_profile(page, "Alex (@alex-demo)")
        dialog.get_by_role("button", name="Sign Out").click()
        expect(page.get_by_text("Local Dev Sign-In")).to_be_visible()
        page.get_by_role("button", name="Sam", exact=False).first.click()
        expect(page.get_by_role("tab", name="Import")).not_to_contain_text("1")

        desktop_ctx.close()

        # 11. Dark mode contrast / layout sanity check (desktop 1280px + mobile 390px).
        dark_ctx = browser.new_context(
            viewport={"width": 1280, "height": 860},
            color_scheme="dark",
        )
        dpage = dark_ctx.new_page()
        attach_error_listeners(dpage, console_errors, page_errors)
        dpage.goto(base_url, wait_until="networkidle")
        dpage.get_by_role("button", name="Alex", exact=False).first.click()
        dpage.get_by_role("tab", name="Import").click()
        expect(dpage.get_by_role("tabpanel", name="Import")).to_be_visible()
        assert_no_horizontal_overflow(dpage, "desktop-dark-import-upload")
        dpage.get_by_role("button", name="Open Draft", exact=False).first.click()
        expect(dpage.locator(".import-review-card")).to_be_visible()
        assert_no_horizontal_overflow(dpage, "desktop-dark-import-draft-review")
        bg_check = dpage.evaluate(
            """() => {
                const bodyBg = getComputedStyle(document.body).backgroundColor;
                const privacy = document.querySelector('.import-privacy-banner');
                const privacyColor = privacy ? getComputedStyle(privacy).color : '';
                return { bodyBg, privacyColor };
            }"""
        )
        assert bg_check["bodyBg"] != "rgb(255, 255, 255)", f"Dark mode background not applied: {bg_check}"
        dark_ctx.close()

        dark_mobile_ctx = browser.new_context(
            viewport={"width": 390, "height": 844},
            color_scheme="dark",
        )
        dmpage = dark_mobile_ctx.new_page()
        attach_error_listeners(dmpage, console_errors, page_errors)
        dmpage.goto(base_url, wait_until="networkidle")
        dmpage.get_by_role("button", name="Alex", exact=False).first.click()
        dmpage.get_by_role("tab", name="Import").click()
        expect(dmpage.get_by_role("tabpanel", name="Import")).to_be_visible()
        assert_no_horizontal_overflow(dmpage, "mobile-dark-import-upload")
        dmpage.get_by_role("button", name="Open Draft", exact=False).first.click()
        expect(dmpage.locator(".import-review-card")).to_be_visible()
        assert_no_horizontal_overflow(dmpage, "mobile-dark-import-draft-review")
        dark_mobile_ctx.close()

        browser.close()

    assert expected_403_count == 1, f"Expected 1 bracketed 403 check, got {expected_403_count}"
    assert expected_422_count == 1, f"Expected 1 bracketed 422 check, got {expected_422_count}"
    assert not console_errors, f"Unexpected console errors: {console_errors}"
    assert not page_errors, f"Unexpected page errors: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Missing server binary at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-p4-") as tmp:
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
            print("OK: Phase 4 statement import Playwright E2E passed (desktop + mobile + dark mode).")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    main()
