#!/usr/bin/env python3
"""Playwright E2E test for local drafts (settlement, refund, edit, delete, optional expense) and LRU offline cache (#404)."""

from __future__ import annotations

from collections.abc import Sequence
import json
import pathlib
import urllib.request

from playwright.sync_api import expect, sync_playwright

from harness import attach_error_listeners, parse_screenshots_arg, run_server


def wait_dialog_ready(page) -> None:
    dlg = page.locator("dialog[open]").last
    expect(dlg).to_be_visible(timeout=10_000)
    page.wait_for_function(
        """() => {
            const ds = document.querySelectorAll('dialog[open]');
            if (!ds.length) return false;
            const el = ds[ds.length - 1];
            return getComputedStyle(el).opacity === '1';
        }""",
        timeout=5_000,
    )


def capture(page, shot_dir: pathlib.Path | None, filename: str) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=True)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch()
        context = browser.new_context(viewport={"width": 1280, "height": 900})
        page = context.new_page()
        attach_error_listeners(page, console_errors, page_errors)

        page.goto(base_url, wait_until="networkidle")
        page.get_by_role("button", name="Alex", exact=False).first.click()
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible(timeout=10_000)

        # Wait for SW + offline snapshot.
        page.wait_for_function(
            "() => Boolean(localStorage.getItem('splitledger:offline_snapshot_v1'))",
            timeout=10_000,
        )
        page.evaluate(
            """async () => {
                if ('serviceWorker' in navigator) {
                    await navigator.serviceWorker.ready;
                }
            }"""
        )

        # Create 3 clean open expenses so we can test:
        # - Expense A (visited online -> LRU cached -> draft refund offline)
        # - Expense B (unvisited online -> summary fallback -> draft edit offline -> server mutate -> conflict banner online)
        # - Expense C (draft delete offline)
        for payee, amount in [("Cached Bakery", "40.00"), ("Summary Bistro", "60.00"), ("Temp Parking", "15.00")]:
            page.get_by_role("button", name="+ Add Expense").click()
            dlg = page.locator("dialog[open]")
            dlg.get_by_label("Payee (optional)").fill(payee)
            dlg.get_by_label("Amount ($)").fill(amount)
            dlg.get_by_role("button", name="Add Expense").click()
            expect(dlg).not_to_be_visible(timeout=10_000)
            expect(page.locator("article").filter(has_text=payee).first).to_be_visible(timeout=10_000)

        # Visit Expense A online to populate LRU cache.
        page.locator("article").filter(has_text="Cached Bakery").first.get_by_role("button").first.click()
        expect(page.get_by_role("button", name="Add Refund", exact=True)).to_be_visible(timeout=10_000)
        page.wait_for_function(
            "() => Object.keys(localStorage).some(k => k.startsWith('splitledger:offline_expense_cache_v1:') && (localStorage.getItem(k) || '').includes('Cached Bakery'))",
            timeout=10_000,
        )
        page.get_by_role("button", name="Back to Ledger").click()
        expect(page.get_by_role("button", name="+ Add Expense")).to_be_visible(timeout=10_000)

        # Ensure snapshot includes all 3 expenses + wait for idle chunk prefetch.
        page.wait_for_function(
            """() => {
                const raw = localStorage.getItem('splitledger:offline_snapshot_v1') || '';
                return raw.includes('Cached Bakery') && raw.includes('Summary Bistro') && raw.includes('Temp Parking');
            }""",
            timeout=10_000,
        )
        # Wait for idle chunk prefetch deterministically (SettleUpDialog & ItemDetailView chunks).
        page.wait_for_function(
            """() => {
                const entries = performance.getEntriesByType('resource').map(e => e.name);
                return entries.some(n => n.includes('SettleUpDialog')) && entries.some(n => n.includes('ItemDetailView')) && entries.some(n => n.includes('AddRefundDialog'));
            }""",
            timeout=10_000,
        )

        # Capture group_id & Expense B id for later server-side mutation conflict test.
        group_id, expense_b_id = page.evaluate(
            """() => {
                const snap = JSON.parse(localStorage.getItem('splitledger:offline_snapshot_v1') || '{}');
                const exp = (snap.ledger?.open_expenses || []).find(e => e.payee === 'Summary Bistro');
                return [snap.group?.id || '', exp?.id || ''];
            }"""
        )
        assert group_id and expense_b_id, "failed to locate group_id or Summary Bistro id"
        assert not console_errors, f"Pre-offline console errors: {console_errors}"

        # Grab session cookies to mutate Expense B directly via API later.
        cookies = context.cookies()
        cookie_header = "; ".join(f"{c['name']}={c['value']}" for c in cookies)

        # --- Go Offline & Reload ---
        context.set_offline(True)
        page.reload(wait_until="domcontentloaded")
        expect(page.get_by_text("Offline mode.", exact=False)).to_be_visible(timeout=10_000)

        # 1. Draft Settlement offline (Settle Up / Record Payment enabled offline!).
        settle_btn = page.get_by_role("button", name="Record Payment").or_(
            page.get_by_role("button", name="Settle Up")
        ).first
        expect(settle_btn).to_be_enabled(timeout=10_000)
        settle_btn.click()
        wait_dialog_ready(page)
        sdlg = page.locator("dialog[open]")
        expect(sdlg.get_by_text("Offline mode — balances reflect your last cached snapshot", exact=False)).to_be_visible()
        sdlg.get_by_role("button", name="Save Settlement Draft").click()
        expect(sdlg).not_to_be_visible(timeout=10_000)

        # 2. Draft Refund from LRU-cached Expense A.
        page.locator("article").filter(has_text="Cached Bakery").first.get_by_role("button").first.click()
        expect(page.get_by_text("Offline (cached details)", exact=False)).to_be_visible(timeout=10_000)
        page.get_by_role("button", name="Draft Refund").click()
        wait_dialog_ready(page)
        rdlg = page.locator("dialog[open]")
        rdlg.get_by_role("button", name="Partial Order").click()
        rdlg.get_by_label("Refund Amount", exact=False).fill("10.00")
        rdlg.get_by_role("button", name="Save Refund Draft").click()
        expect(rdlg).not_to_be_visible(timeout=10_000)
        expect(page.get_by_text("Refund draft saved", exact=False)).to_be_visible(timeout=10_000)
        page.get_by_role("button", name="Back to Ledger").click()

        # 3. Draft Edit from unvisited Expense B (cached summary fallback!).
        page.locator("article").filter(has_text="Summary Bistro").first.get_by_role("button").first.click()
        expect(page.get_by_text("Offline (cached summary)", exact=False)).to_be_visible(timeout=10_000)
        page.get_by_role("button", name="Draft Edit").click()
        page.get_by_label("Description", exact=False).fill("Dinner with team (draft edit)")
        page.get_by_role("button", name="Save Edit Draft").click()
        expect(page.get_by_text("Edit draft saved", exact=False)).to_be_visible(timeout=10_000)
        page.get_by_role("button", name="Back to Ledger").click()

        # 4. Draft Delete on Expense C.
        page.locator("article").filter(has_text="Temp Parking").first.get_by_role("button").first.click()
        page.get_by_role("button", name="Draft Delete").click()
        wait_dialog_ready(page)
        page.locator("dialog[open]").get_by_role("button", name="Save Delete Draft").click()
        expect(page.get_by_text("Delete draft saved", exact=False)).to_be_visible(timeout=10_000)
        page.get_by_role("button", name="Back to Ledger").click()

        # 5. Optional New Expense draft via "Save as Draft" (distinct from #399 auto-sync).
        page.get_by_role("button", name="+ Add Expense").click()
        wait_dialog_ready(page)
        edlg = page.locator("dialog[open]")
        edlg.get_by_label("Payee (optional)").fill("Offline Draft Cafe")
        edlg.get_by_label("Amount ($)").fill("12.75")
        edlg.get_by_role("button", name="Save as Draft").click()
        expect(edlg).not_to_be_visible(timeout=10_000)

        # Verify all 5 drafts appear in the Drafts tray, none leaked to #399 auto-sync queue,
        # and ZERO emails or receipt URIs are leaked in localStorage.
        drafts_section = page.locator("section.local-drafts-card")
        expect(drafts_section.get_by_role("heading", name="Drafts (5)")).to_be_visible(timeout=10_000)
        capture(page, shot_dir, "drafts-tray-offline-desktop.png")

        leaked = page.evaluate(
            """() => {
                const hits = [];
                for (let i = 0; i < localStorage.length; i++) {
                    const k = localStorage.key(i) || '';
                    if (k.startsWith('splitledger:offline_queue_v1:')) {
                        hits.push(`unexpected-queue:${k}`);
                    }
                    if (k.startsWith('splitledger:local_drafts_v1:') || k.startsWith('splitledger:offline_expense_cache_v1:')) {
                        const v = localStorage.getItem(k) || '';
                        if (v.includes('@example.com')) hits.push(`email:${k}`);
                    }
                    if (k.startsWith('splitledger:local_drafts_v1:')) {
                        const v = localStorage.getItem(k) || '';
                        if (v.includes('receipt_uri')) hits.push(`receipt_uri:${k}`);
                    }
                }
                return hits;
            }"""
        )
        assert leaked == [], f"unexpected localStorage entries/leaks: {leaked}"

        # Mobile 390px overflow + screenshot check.
        page.set_viewport_size({"width": 390, "height": 844})
        overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
        assert overflow <= 1, f"Mobile horizontal overflow with Drafts tray: {overflow}px"
        capture(page, shot_dir, "drafts-tray-offline-mobile.png")
        page.set_viewport_size({"width": 1280, "height": 900})

        # --- Mutate Expense B server-side while client still offline to test conflict detection ---
        req = urllib.request.Request(
            f"{base_url}/api/groups/{group_id}/expenses/{expense_b_id}",
            data=json.dumps({"description": "Updated remotely before review"}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "Cookie": cookie_header,
                "Origin": base_url,
            },
            method="PATCH",
        )
        with urllib.request.urlopen(req, timeout=10) as resp:
            assert resp.status == 200, f"Expected 200 updating Expense B, got {resp.status}"

        # --- Come back online & reload ---
        context.set_offline(False)
        page.reload(wait_until="networkidle")
        drafts_section = page.locator("section.local-drafts-card")
        expect(drafts_section.get_by_role("heading", name="Drafts (5)")).to_be_visible(timeout=10_000)
        capture(page, shot_dir, "drafts-tray-online-desktop.png")

        # Review & Post 1: Edit draft (must show modified-since-drafted conflict banner!).
        drafts_section.locator("[data-draft-kind='edit_expense']").get_by_role("button", name="Review & Post").click()
        expect(
            page.get_by_text("This expense was modified since you saved this draft", exact=False)
        ).to_be_visible(timeout=10_000)
        capture(page, shot_dir, "draft-edit-conflict-desktop.png")
        page.get_by_role("button", name="Post Changes").click()
        expect(
            page.get_by_role("heading", name="Dinner with team (draft edit)", exact=False)
        ).to_be_visible(timeout=10_000)
        page.get_by_role("button", name="Back to Ledger").click()

        # Review & Post 2: Refund draft.
        expect(drafts_section.get_by_role("heading", name="Drafts (4)")).to_be_visible(timeout=10_000)
        drafts_section.locator("[data-draft-kind='refund']").get_by_role("button", name="Review & Post").click()
        wait_dialog_ready(page)
        page.locator("dialog[open]").get_by_role("button", name="Post Refund").click()
        expect(page.locator("dialog[open]")).to_have_count(0, timeout=10_000)

        # Review & Post 3: Delete draft.
        expect(drafts_section.get_by_role("heading", name="Drafts (3)")).to_be_visible(timeout=10_000)
        drafts_section.locator("[data-draft-kind='delete_expense']").get_by_role("button", name="Review & Post").click()
        wait_dialog_ready(page)
        page.locator("dialog[open]").get_by_role("button", name="Confirm & Delete").click()
        expect(page.locator("dialog[open]")).to_have_count(0, timeout=10_000)

        # Review & Post 4: New Expense draft.
        expect(drafts_section.get_by_role("heading", name="Drafts (2)")).to_be_visible(timeout=10_000)
        drafts_section.locator("[data-draft-kind='expense']").get_by_role("button", name="Review & Post").click()
        wait_dialog_ready(page)
        page.locator("dialog[open]").get_by_role("button", name="Post Expense").click()
        expect(page.locator("dialog[open]")).to_have_count(0, timeout=10_000)
        expect(page.locator("article").filter(has_text="Offline Draft Cafe").first).to_be_visible(timeout=10_000)

        # Review & Post 5: Settlement draft (balance DID change after refund + delete + new expense!).
        expect(drafts_section.get_by_role("heading", name="Drafts (1)")).to_be_visible(timeout=10_000)
        drafts_section.locator("[data-draft-kind='settlement']").get_by_role("button", name="Review & Post").click()
        wait_dialog_ready(page)
        sdlg = page.locator("dialog[open]")
        expect(
            sdlg.get_by_text("Balance changed since this draft was saved", exact=False)
        ).to_be_visible(timeout=10_000)
        capture(page, shot_dir, "draft-settlement-review-desktop.png")
        sdlg.get_by_role("button", name="Post Settlement").click()
        expect(page.locator("dialog[open]")).to_have_count(0, timeout=10_000)

        # Drafts tray disappears once empty!
        expect(page.locator("section.local-drafts-card")).to_have_count(0, timeout=10_000)

        # Also test mobile Review & Post dialog screenshot with a fresh online "Save as Draft" expense.
        page.set_viewport_size({"width": 390, "height": 844})
        page.get_by_role("button", name="+ Add Expense").click()
        wait_dialog_ready(page)
        mdlg = page.locator("dialog[open]")
        mdlg.get_by_label("Payee (optional)").fill("Mobile Draft Snack")
        mdlg.get_by_label("Amount ($)").fill("7.50")
        mdlg.get_by_role("button", name="Save as Draft").click()
        expect(page.locator("section.local-drafts-card").get_by_role("heading", name="Drafts (1)")).to_be_visible(timeout=10_000)
        page.locator("section.local-drafts-card").get_by_role("button", name="Review & Post").click()
        wait_dialog_ready(page)
        capture(page, shot_dir, "draft-expense-review-mobile.png")
        page.locator("dialog[open]").get_by_role("button", name="Post Expense").click()
        expect(page.locator("section.local-drafts-card")).to_have_count(0, timeout=10_000)

        # Verify discard confirmation dialog works cleanly.
        page.get_by_role("button", name="+ Add Expense").click()
        wait_dialog_ready(page)
        mdlg = page.locator("dialog[open]")
        mdlg.get_by_label("Payee (optional)").fill("Discard Me Draft")
        mdlg.get_by_label("Amount ($)").fill("5.00")
        mdlg.get_by_role("button", name="Save as Draft").click()
        expect(page.locator("section.local-drafts-card").get_by_role("heading", name="Drafts (1)")).to_be_visible(timeout=10_000)
        page.locator("section.local-drafts-card").get_by_role(
            "button", name="Discard Expense draft: Discard Me Draft", exact=True
        ).click()
        wait_dialog_ready(page)
        page.locator("dialog[open]").get_by_role("button", name="Discard Draft").click()
        expect(page.locator("section.local-drafts-card")).to_have_count(0, timeout=10_000)

        context.close()
        browser.close()

    assert not page_errors, f"Page errors: {page_errors}"
    print("PASS: test_offline_local_drafts_ui.py")


def main(argv: Sequence[str] | None = None) -> None:
    shot_dir = parse_screenshots_arg(argv)
    with run_server(
        temp_prefix="splitledger-e2e-local-drafts-",
        db_name="test.db",
        env_mode="test",
        extra_env=lambda base_url: {"PUBLIC_URL": base_url},
    ) as srv:
        run_tests(srv.base_url, shot_dir)


def test_offline_local_drafts_ui() -> None:
    main([])


if __name__ == "__main__":
    main()
