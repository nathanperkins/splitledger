#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for share / copy link buttons on detail cards (Issue #327)."""

from __future__ import annotations

import json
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


def assert_no_horizontal_overflow(page: Page, label: str) -> None:
    overflow = page.evaluate(
        "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
    )
    assert overflow["scrollWidth"] <= overflow["innerWidth"], (
        f"{label}: horizontal overflow detected: {overflow}"
    )


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def seed_demo_entities(page: Page, base_url: str) -> dict[str, str]:
    """Use authenticated dev browser context to seed an expense, refund, settlement checkpoint, adjustment, and recurring bill."""
    page.goto(base_url, wait_until="networkidle")
    alex_btn = page.get_by_role("button", name=re.compile(r"^Alex\b"))
    expect(alex_btn).to_be_visible(timeout=10000)
    alex_btn.click()
    page.wait_for_url("**/groups/*/ledger", timeout=10000)

    return page.evaluate(
        """async (baseUrl) => {
            const postJson = async (path, body) => {
                const r = await fetch(`${baseUrl}${path}`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(body),
                });
                const txt = await r.text();
                if (!r.ok) throw new Error(`${path} failed (${r.status}): ${txt}`);
                return JSON.parse(txt);
            };
            const patchJson = async (path, body) => {
                const r = await fetch(`${baseUrl}${path}`, {
                    method: 'PATCH',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(body),
                });
                const txt = await r.text();
                if (!r.ok) throw new Error(`${path} failed (${r.status}): ${txt}`);
                return JSON.parse(txt);
            };

            const usersResp = await fetch(`${baseUrl}/api/groups`);
            const existingGroups = (await usersResp.json()).groups;
            const dResp = await fetch(`${baseUrl}/api/groups/${existingGroups[0].id}`);
            const d = await dResp.json();
            const alex = d.members.find(m => m.name.toLowerCase().includes('alex')) || d.members[0];
            const sam = d.members.find(m => m.name.toLowerCase().includes('sam')) || d.members.find(m => m.id !== alex.id);

            const g = await postJson('/api/groups', {
                name: 'Share Test',
                currency: 'USD',
                member_ids: [sam.id],
            });

            // 1. Seed a shared expense and settle it to create a checkpoint.
            const exp1 = await postJson(`/api/groups/${g.id}/expenses`, {
                payee: 'Share Test Grocery',
                description: 'Weekly groceries',
                expense_date: '2026-12-10',
                amount_minor: 8000,
                currency: 'USD',
                paid_by_user_id: alex.id,
                split_mode: 'equal',
                participants: [alex.id, sam.id],
                category: 'Groceries',
            });

            // Check Sam's balance and settle to zero.
            const ledResp = await fetch(`${baseUrl}/api/groups/${g.id}/ledger?include_settled=false`);
            const led = await ledResp.json();
            const samBal = led.balances.find(b => b.user_id === sam.id)?.balance_minor ?? 0;
            const fromId = samBal < 0 ? sam.id : alex.id;
            const toId = samBal < 0 ? alex.id : sam.id;
            const amt = Math.abs(samBal);
            const settled = await postJson(`/api/groups/${g.id}/settlements`, {
                from_user_id: fromId,
                to_user_id: toId,
                amount_minor: amt,
                method: 'cash',
                settled_date: '2026-12-12',
            });
            const cp = settled.new_checkpoints.find(c => c.user_id === alex.id) || settled.new_checkpoints[0];

            // 2. Edit the settled expense to generate an open post-settlement Adjustment card.
            await patchJson(`/api/groups/${g.id}/expenses/${exp1.id}`, {
                amount_minor: 9000,
                currency: 'USD',
                split_mode: 'equal',
                participants: [alex.id, sam.id],
            });

            // 3. Add a linked refund to the expense.
            const rf = await postJson(`/api/groups/${g.id}/expenses/${exp1.id}/refunds`, {
                mode: 'proportional',
                amount_minor: 1000,
                refund_date: '2026-12-15',
                description: 'Damaged milk credit',
                received_by_user_id: alex.id,
                status: 'confirmed',
            });

            // 4. Create a recurring bill.
            const rec = await postJson(`/api/groups/${g.id}/recurring`, {
                payee: 'Share Fiber',
                description: 'Internet',
                amount_minor: 7000,
                currency: 'USD',
                paid_by_user_id: alex.id,
                split_mode: 'equal',
                participants: [alex.id, sam.id],
                category: 'Utilities',
                frequency: 'monthly',
                next_run_date: '2027-01-15',
            });

            return {
                groupId: g.id,
                expenseId: exp1.id,
                refundId: rf.id,
                checkpointId: cp.id,
                ruleId: rec.id,
            };
        }""",
        base_url,
    )


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            ctx = browser.new_context(
                viewport={"width": 1280, "height": 800},
                permissions=["clipboard-read", "clipboard-write"],
            )
            page = ctx.new_page()
            page.on("console", lambda m: console_errors.append(m.text) if m.type == "error" else None)
            page.on("pageerror", lambda err: page_errors.append(str(err)))

            ids = seed_demo_entities(page, base_url)
            gid = ids["groupId"]
            exp_id = ids["expenseId"]
            rf_id = ids["refundId"]
            cp_id = ids["checkpointId"]
            rule_id = ids["ruleId"]

            # 1. Ledger open Adjustment card share button
            page.goto(f"{base_url}/groups/{gid}/ledger", wait_until="networkidle")
            adj_copy_btn = page.get_by_role("button", name="Copy link to adjustment Share Test Grocery — Weekly groceries").first
            expect(adj_copy_btn).to_be_visible(timeout=10000)
            adj_copy_btn.click()
            adj_bubble = adj_copy_btn.locator("xpath=..").locator(".share-link-tip-bubble")
            expect(adj_bubble).to_contain_text("Copied")
            copied_adj = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_adj == f"{base_url}/groups/{gid}/expenses/{exp_id}", f"adj link = {copied_adj}"
            adj_bg = adj_copy_btn.evaluate("el => getComputedStyle(el).backgroundColor")
            assert adj_bg == "rgb(20, 83, 45)", f"copied hover bg mismatch: {adj_bg}"
            assert_no_horizontal_overflow(page, "ledger-adjustment-desktop")
            maybe_shot(page, shot_dir, "ledger_adjustment_desktop.png")

            # 2. Expense detail + Refund card share button
            page.goto(f"{base_url}/groups/{gid}/expenses/{exp_id}", wait_until="networkidle")
            exp_copy_btn = page.locator(".detail-nav .share-link-btn")
            expect(exp_copy_btn).to_contain_text("Copy link", timeout=10000)
            exp_aria = exp_copy_btn.get_attribute("aria-label") or ""
            assert "Copy link" in exp_aria and "Share Test Grocery" in exp_aria, f"exp aria-label = {exp_aria!r}"
            exp_copy_btn.click()
            expect(exp_copy_btn).to_contain_text("Copied")
            assert exp_copy_btn.get_attribute("aria-label") is None
            copied_exp = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_exp == f"{base_url}/groups/{gid}/expenses/{exp_id}", f"exp link = {copied_exp}"

            rf_card = page.locator(f"#refund-{rf_id}")
            expect(rf_card).to_be_visible(timeout=10000)
            rf_copy_btn = rf_card.locator(".share-link-btn")
            expect(rf_copy_btn).to_contain_text("Copy link")
            rf_copy_btn.click()
            expect(rf_copy_btn).to_contain_text("Copied")
            rf_bg = rf_copy_btn.evaluate("el => getComputedStyle(el).backgroundColor")
            assert rf_bg == "rgb(20, 83, 45)", f"refund copied hover bg mismatch: {rf_bg}"
            copied_rf = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_rf == f"{base_url}/groups/{gid}/expenses/{exp_id}?refund={rf_id}", f"rf link = {copied_rf}"
            assert_no_horizontal_overflow(page, "expense-detail-desktop")
            maybe_shot(page, shot_dir, "expense_refund_desktop.png", full_page=True)

            # 3. Navigating directly to copied refund deep link highlights the refund card
            page.goto(copied_rf, wait_until="networkidle")
            expect(page.locator(f"#refund-{rf_id}")).to_have_attribute("data-highlighted", "true")

            # 4. Settlement checkpoint detail share button
            page.goto(f"{base_url}/groups/{gid}/settlements/{cp_id}", wait_until="networkidle")
            st_copy_btn = page.locator(".settlement-detail-nav .share-link-btn")
            expect(st_copy_btn).to_contain_text("Copy link", timeout=10000)
            st_copy_btn.click()
            expect(st_copy_btn).to_contain_text("Copied")
            copied_st = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_st == f"{base_url}/groups/{gid}/settlements/{cp_id}", f"settlement link = {copied_st}"
            st_bg = st_copy_btn.evaluate("el => getComputedStyle(el).backgroundColor")
            assert st_bg == "rgb(20, 83, 45)", f"settlement copied hover bg mismatch: {st_bg}"
            assert_no_horizontal_overflow(page, "settlement-detail-desktop")
            maybe_shot(page, shot_dir, "settlement_detail_desktop.png")

            # 5. Recurring bill detail share button
            page.goto(f"{base_url}/groups/{gid}/recurring/{rule_id}", wait_until="networkidle")
            rec_copy_btn = page.locator(".detail-nav .share-link-btn")
            expect(rec_copy_btn).to_contain_text("Copy link", timeout=10000)
            rec_copy_btn.click()
            expect(rec_copy_btn).to_contain_text("Copied")
            copied_rec = page.evaluate("() => navigator.clipboard.readText()")
            assert copied_rec == f"{base_url}/groups/{gid}/recurring/{rule_id}", f"recurring link = {copied_rec}"
            assert_no_horizontal_overflow(page, "recurring-detail-desktop")

            # 6. Activity detail panel share buttons (exact URLs for refund, settlement, and expense)
            page.goto(f"{base_url}/groups/{gid}/activity", wait_until="networkidle")
            expect(page.locator(".activity-row").first).to_be_visible(timeout=10000)

            def check_activity_share(row_text: str, expected_url: str) -> None:
                row = page.locator(".activity-row", has_text=row_text).first
                expect(row).to_be_visible(timeout=10000)
                toggle = row.locator("button[aria-expanded]").first
                toggle.click()
                btn = row.locator(".activity-detail-actions .share-link-btn")
                expect(btn).to_contain_text("Copy link", timeout=10000)
                btn.click()
                expect(btn).to_contain_text("Copied")
                got = page.evaluate("() => navigator.clipboard.readText()")
                assert got == expected_url, f"activity ({row_text}) link = {got}, want {expected_url}"
                # Collapse row before checking the next row.
                toggle.click()

            check_activity_share("refund", f"{base_url}/groups/{gid}/expenses/{exp_id}?refund={rf_id}")
            check_activity_share("settled", f"{base_url}/groups/{gid}/settlements/{cp_id}")
            check_activity_share("added Share Test Grocery", f"{base_url}/groups/{gid}/expenses/{exp_id}")

            # 7. Mobile layout check on expense detail + refund card
            page.set_viewport_size({"width": 390, "height": 844})
            page.goto(copied_rf, wait_until="networkidle")
            expect(page.locator(f"#refund-{rf_id}")).to_have_attribute("data-highlighted", "true")
            assert_no_horizontal_overflow(page, "expense-refund-mobile")
            maybe_shot(page, shot_dir, "expense_refund_mobile.png", full_page=True)

            ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors: {console_errors}"
    assert not page_errors, f"Page errors: {page_errors}"
    print("OK: all share link E2E checks passed.")


def main() -> None:
    shot_dir_env = os.environ.get("SHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_dir_env) if shot_dir_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory() as tmp:
        env = os.environ.copy()
        env.update(
            {
                "ENV": "development",
                "DEV_AUTH": "true",
                "PORT": str(port),
                "DB_PATH": str(pathlib.Path(tmp) / "test.db"),
                "ATTACHMENTS_DIR": str(pathlib.Path(tmp) / "attachments"),
                "SESSION_SECRET": "e2e-share-links-secret-key-32-bytes!",
                "WEB_DIST_DIR": str(ROOT / "web" / "dist"),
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
            run_tests(base_url, shot_dir)
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


if __name__ == "__main__":
    main()
