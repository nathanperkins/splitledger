#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for multi-cycle settlement lines & payment history (Issue #16)."""

from __future__ import annotations

import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import Page, expect, sync_playwright

from nav_helpers import close_app_menu, open_app_menu, select_group, switch_demo_user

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


def attach_error_listeners(page: Page, console_errors: list[str], page_errors: list[str]) -> None:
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = True) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def run_tests(base_url: str, shot_dir: pathlib.Path | None) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Sam").click()
            menu_panel = open_app_menu(page)
            expect(menu_panel.get_by_role("group", name="Groups").get_by_role("button", name="Household")).to_be_visible()
            close_app_menu(page)
            expect(page.locator(".balance-amount")).to_have_text("$158.10 you owe")

            # Verify C3 top settlement line already shows its triggering payment summary and is not masked by role="separator".
            top_line = page.locator(".settlement-line").first
            assert top_line.get_attribute("role") is None, "settlement-line must not use role=separator"
            expect(top_line).to_contain_text("Settled up · Dec 15 · You paid Alex $90.00 via Venmo")
            expect(top_line).not_to_contain_text("C3")
            top_pill_aria = top_line.locator("button.settlement-pill-btn").get_attribute("aria-label") or ""
            assert "C3" not in top_pill_aria, f"Expected no cycle label in aria-label, got: {top_pill_aria!r}"

            # 1. Record an earlier partial payment ($58.10 via Zelle) -> stays open, no C4 yet.
            page.get_by_role("button", name="Settle Up (Venmo)").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            dialog.locator("#settle-amount").fill("58.10")
            dialog.locator("#settle-method").select_option("zelle")
            dialog.locator("#settle-date").fill("2026-12-22")
            dialog.locator("#settle-note").fill("Partial Zelle transfer")
            dialog.get_by_role("button", name="Mark as Settled").click()
            expect(page.locator("dialog[open]")).to_have_count(0)
            expect(page.locator(".balance-amount")).to_have_text("$100.00 you owe")
            open_zelle = page.locator(".ledger-card-settlement").filter(has_text="$58.10")
            expect(open_zelle).to_be_visible()
            expect(open_zelle).not_to_contain_text("Partial Zelle transfer")
            expect(open_zelle).to_contain_text("Open until balance hits $0.00")

            # 2. Record final closing payment ($100.00 via Bank) -> stamps C4 closing BOTH payments + settled adjustment.
            page.get_by_role("button", name="Settle Up (Venmo)").click()
            dialog = page.locator("dialog[open]")
            expect(dialog).to_be_visible()
            expect(dialog.locator("#settle-amount")).to_have_value("100.00")
            dialog.locator("#settle-method").select_option("bank")
            dialog.locator("#settle-date").fill("2026-12-23")
            dialog.locator("#settle-note").fill("Final closing payment")
            dialog.get_by_role("button", name="Mark as Settled").click()
            expect(page.locator("dialog[open]")).to_have_count(0)

            expect(page.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
            c4_line = page.locator(".settlement-line").first
            expect(c4_line).to_contain_text("Settled up · Dec 23 · You paid Alex $100.00 via Bank")
            expect(c4_line).not_to_contain_text("C4")

            # 3. Expand Show more with exact count (22 settled items = 13 prior + 8 open expenses + 1 confirmed refund).
            show_more_btn = page.get_by_role("button", name="Show more (22 settled items) ▾")
            expect(show_more_btn).to_be_visible()
            expect(show_more_btn).to_have_attribute("aria-expanded", "false")
            show_more_btn.click()

            hide_btn = page.get_by_role("button", name="Hide settled items ▴")
            expect(hide_btn).to_be_visible()
            expect(hide_btn).to_have_attribute("aria-expanded", "true")

            cycle_sections = page.locator(".settled-cycle-group")
            expect(cycle_sections).to_have_count(4)
            expect(cycle_sections.nth(0)).to_have_attribute("data-cycle-label", "C4")
            expect(cycle_sections.nth(1)).to_have_attribute("data-cycle-label", "C3")
            expect(cycle_sections.nth(2)).to_have_attribute("data-cycle-label", "C2")
            expect(cycle_sections.nth(3)).to_have_attribute("data-cycle-label", "C1")

            c4_section = cycle_sections.nth(0)
            c3_section = cycle_sections.nth(1)

            # C4 section has both closing $100.00 Bank payment and earlier $58.10 Zelle payment (without subtitle rows).
            c4_bank = c4_section.locator(".ledger-card-settlement-closed").filter(has_text="$100.00")
            c4_zelle = c4_section.locator(".ledger-card-settlement-closed").filter(has_text="$58.10")
            expect(c4_bank).not_to_contain_text("Settled in")
            expect(c4_bank).not_to_contain_text("Closed cycle")
            expect(c4_bank).not_to_contain_text("C4")
            expect(c4_bank).not_to_contain_text("Final closing payment")
            expect(c4_bank.locator(".card-left .card-meta")).to_have_count(0)
            expect(c4_zelle).not_to_contain_text("Partial Zelle transfer")
            expect(c4_zelle).not_to_contain_text("Earlier payment")
            expect(c4_zelle.locator(".card-left .card-meta")).to_have_count(0)
            expect(c4_zelle).not_to_contain_text("C4")

            # C4 has settled Sushi Dinner adjustment, Target, and confirmed refund.
            c4_sushi = c4_section.locator(".ledger-card-adj-settled").filter(has_text="Sushi Dinner")
            expect(c4_sushi).not_to_contain_text("C4")
            expect(c4_sushi).not_to_contain_text("C3")
            expect(c4_sushi).to_contain_text("From Dec 15 → settled Dec 23")
            expect(c4_sushi.locator(".adj-col-label").first).to_have_text("Baseline")
            expect(c4_section.locator(".ledger-card-settled").filter(has_text="Target")).to_be_visible()
            expect(c4_section.locator(".ledger-card-settled").filter(has_text="Returned spoiled avocados & olive oil")).to_be_visible()

            # Issues #136 & #154: Month dividers are scoped strictly to chronological timelines.
            # Pinned non-chronological due_recurring cards in the open cycle do not emit a month divider
            # (only the open pending refund in openTimeline emits one below them); in settled history,
            # December 2026 appears once right above CLOSING:$100.00 in C4, C3 has no duplicate December 2026
            # divider, and November 2026 / October 2026 appear at the real month boundaries in C2 / C1.
            open_order = page.evaluate(
                """() => Array.from(document.querySelectorAll('.feed-list .month-divider, .feed-list .ledger-card')).map((node) => {
                    if (node.classList.contains('month-divider')) return 'DIV:' + (node.textContent || '').trim();
                    if (node.classList.contains('ledger-card-recurring')) return 'REC';
                    if (node.classList.contains('ledger-card-refund-pending')) return 'PENDING_REFUND';
                    return 'OTHER';
                })"""
            )
            assert open_order == ["REC", "REC", "PENDING_REFUND"], (
                f"Expected no leading month divider in open cycle, got: {open_order!r}"
            )
            month_dividers = page.locator(".settled-history-groups .month-divider").evaluate_all(
                "els => els.map(e => (e.textContent || '').trim())"
            )
            assert month_dividers == ["November 2026", "October 2026"], (
                f"Expected month dividers only at month transitions (no top December 2026), got: {month_dividers!r}"
            )

            c4_order = c4_section.evaluate(
                """(el) => Array.from(el.querySelectorAll('.month-divider, .ledger-card')).map((node) => {
                    if (node.classList.contains('month-divider')) return 'DIV:' + (node.textContent || '').trim();
                    if (node.classList.contains('ledger-card-settlement-closed')) {
                        return (node.textContent || '').includes('$100.00') ? 'CLOSING:$100.00' : 'EARLIER:$58.10';
                    }
                    if ((node.textContent || '').includes('Sushi Dinner')) return 'ADJ:Sushi';
                    if ((node.textContent || '').includes('Walgreens')) return 'EXP:Walgreens';
                    if ((node.textContent || '').includes('Order · Amazon')) return 'EXP:Amazon';
                    return 'OTHER';
                })"""
            )
            assert all(not entry.startswith("DIV:") for entry in c4_order), (
                f"Expected no December 2026 divider in C4, got: {c4_order!r}"
            )
            assert c4_order.index("CLOSING:$100.00") < c4_order.index("ADJ:Sushi") < c4_order.index("EXP:Walgreens") < c4_order.index("EARLIER:$58.10") < c4_order.index("EXP:Amazon"), (
                f"Expected closing payment before adjustment and earlier payment interleaved chronologically after Walgreens, got: {c4_order!r}"
            )

            # Assert NO cross-cycle duplication.
            expect(c4_section.locator(".ledger-card-settled").filter(has_text="Groceries · Trader Joe's")).to_have_count(0)
            expect(c4_section.get_by_text("Electric Bill")).to_have_count(0)
            expect(c3_section.get_by_text("Target")).to_have_count(0)
            expect(c3_section.get_by_text("Returned spoiled avocados & olive oil")).to_have_count(0)

            # C3 section has its own settlement line divider, closing $90.00 Venmo payment, and untouched C3 items.
            expect(c3_section.locator(".settlement-line")).to_contain_text("Settled up · Dec 15 · You paid Alex $90.00 via Venmo")
            c3_venmo = c3_section.locator(".ledger-card-settlement-closed").filter(has_text="$90.00")
            expect(c3_venmo).not_to_contain_text("Settled in")
            expect(c3_venmo).not_to_contain_text("Closed cycle")
            expect(c3_venmo).not_to_contain_text("C3")
            expect(c3_section.locator(".ledger-card-settled").filter(has_text="Groceries · Trader Joe's")).to_be_visible()
            expect(c3_section.locator(".ledger-card-settled").filter(has_text="Electric Bill")).to_be_visible()
            c3_order = c3_section.evaluate(
                """(el) => Array.from(el.querySelectorAll('.month-divider, .ledger-card')).map((node) => {
                    if (node.classList.contains('month-divider')) return 'DIV:' + (node.textContent || '').trim();
                    if (node.classList.contains('ledger-card-settlement-closed')) return 'CLOSING';
                    return 'ITEM';
                })"""
            )
            assert all(not entry.startswith("DIV:") for entry in c3_order), (
                f"Expected no duplicate December 2026 divider in C3, got: {c3_order!r}"
            )
            assert c3_order.index("CLOSING") < c3_order.index("ITEM"), (
                f"Expected single-payment C3 closing payment before C3 items, got: {c3_order!r}"
            )

            c2_section = cycle_sections.nth(2)
            c2_order = c2_section.evaluate(
                """(el) => Array.from(el.querySelectorAll('.month-divider, .settlement-line, .ledger-card')).map((node) => {
                    if (node.classList.contains('month-divider')) return 'DIV:' + (node.textContent || '').trim();
                    if (node.classList.contains('settlement-line')) return 'LINE';
                    if (node.classList.contains('ledger-card-settlement-closed')) return 'CLOSING';
                    return 'ITEM';
                })"""
            )
            assert c2_order.index("DIV:November 2026") < c2_order.index("LINE") < c2_order.index("CLOSING") < c2_order.index("ITEM"), (
                f"Expected November 2026 divider above C2 settlement line at December -> November transition, got: {c2_order!r}"
            )

            assert_no_horizontal_overflow(page, "desktop-multi-settlement-light")
            maybe_shot(page, shot_dir, "desktop-multi-settlement-ledger.png", full_page=True)

            # 4. Dark mode sanity check.
            page.emulate_media(color_scheme="dark")
            page.wait_for_function(
                "() => getComputedStyle(document.body).backgroundColor === 'rgb(22, 20, 18)'"
            )
            assert_no_horizontal_overflow(page, "desktop-multi-settlement-dark")
            page.emulate_media(color_scheme="light")
            page.wait_for_function(
                "() => getComputedStyle(document.body).backgroundColor === 'rgb(250, 247, 242)'"
            )

            # 5. Click settled Sushi Dinner adjustment -> opens unified Item Detail & History view.
            c4_section.locator(".ledger-card-adj-settled").filter(has_text="Sushi Dinner").click()
            expect(page.get_by_role("heading", name="Complete Item History")).to_be_visible()
            expect(page.get_by_text("Settled in checkpoint C3")).to_be_visible()
            expect(page.get_by_text("Settled in checkpoint C4")).to_be_visible()
            page.get_by_role("button", name="← Back to Ledger").click()
            expect(page.locator(".settled-cycle-group")).to_have_count(4)

            # 6. Tag filter (#groceries) hides closed settlement payments; search filter "zelle" matches only C4.
            page.get_by_role("group", name="Filter by tag").get_by_role("button", name="#groceries").click()
            expect(page.locator(".ledger-card-settlement-closed")).to_have_count(0)
            expect(page.locator(".ledger-card-settled").filter(has_text="Household & Pantry Stock-Up")).to_be_visible()
            page.get_by_role("group", name="Filter by tag").get_by_role("button", name="#all").click()
            expect(page.locator(".ledger-card-settlement-closed")).to_have_count(5)

            search_box = page.locator("#ledger-search")
            search_box.fill("zelle")
            expect(page.locator(".settled-cycle-group")).to_have_count(1)
            expect(page.locator(".settled-cycle-group").first).to_have_attribute("data-cycle-label", "C4")
            expect(page.locator(".ledger-card-settlement-closed")).to_have_count(1)
            expect(page.locator(".ledger-card-settlement-closed")).to_contain_text("$58.10")
            search_box.fill("")
            expect(page.locator(".settled-cycle-group")).to_have_count(4)

            # 7. Collapse round-trip (Hide settled items -> aria-expanded=false & cards removed).
            page.get_by_role("button", name="Hide settled items ▴").click()
            collapsed_btn = page.get_by_role("button", name="Show more (22 settled items) ▾")
            expect(collapsed_btn).to_be_visible()
            expect(collapsed_btn).to_have_attribute("aria-expanded", "false")
            expect(page.locator(".settled-cycle-group")).to_have_count(0)

            # 8. Switch to Alex to verify "Sam paid you" phrasing on both settlement lines and closed cards.
            switch_demo_user(page, "Alex", exact=True)
            expect(page.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
            expect(page.locator(".settlement-line").first).to_contain_text("Sam paid you $100.00 via Bank")
            page.get_by_role("button", name="Show more (22 settled items) ▾").click()
            expect(page.locator(".settled-cycle-group").nth(1).locator(".settlement-line")).to_contain_text("Sam paid you $90.00 via Venmo")
            expect(page.locator(".ledger-card-settlement-closed").first).to_contain_text("Sam paid you")
            ctx.close()

            # 9. Mobile viewport (390x844) with expanded multi-cycle settlement history -> 0 horizontal overflow.
            mctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light")
            mpage = mctx.new_page()
            attach_error_listeners(mpage, console_errors, page_errors)
            mpage.goto(base_url, wait_until="networkidle")
            mpage.get_by_role("button", name="Sam").click()
            expect(mpage.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
            mpage.get_by_role("button", name="Show more (22 settled items) ▾").click()
            expect(mpage.locator(".settled-cycle-group")).to_have_count(4)
            expect(mpage.locator(".settlement-line")).to_have_count(4)
            expect(mpage.locator(".settlement-line").nth(0)).not_to_contain_text("C4")
            expect(mpage.locator(".settlement-line").nth(1)).not_to_contain_text("C3")
            expect(mpage.locator(".settlement-line").nth(2)).not_to_contain_text("C2")
            expect(mpage.locator(".settlement-line").nth(3)).not_to_contain_text("C1")
            expect(mpage.locator(".settled-cycle-group").nth(0)).to_have_attribute("data-cycle-label", "C4")
            expect(mpage.locator(".settled-cycle-group").nth(1)).to_have_attribute("data-cycle-label", "C3")
            expect(mpage.locator(".settled-cycle-group").nth(2)).to_have_attribute("data-cycle-label", "C2")
            expect(mpage.locator(".settled-cycle-group").nth(3)).to_have_attribute("data-cycle-label", "C1")
            assert_no_horizontal_overflow(mpage, "mobile-multi-settlement")
            maybe_shot(mpage, shot_dir, "mobile-multi-settlement-ledger.png", full_page=True)
            mctx.close()

            # 10. Clean settled group with zero open items omits redundant settled copy, empty box, and $0.00 open-sum badge.
            clean_ctx = browser.new_context(viewport={"width": 1280, "height": 860}, color_scheme="light")
            cpage = clean_ctx.new_page()
            attach_error_listeners(cpage, console_errors, page_errors)
            cpage.goto(base_url, wait_until="networkidle")
            cpage.get_by_role("button", name="Alex").first.click()
            cmenu = open_app_menu(cpage)
            expect(cmenu.get_by_role("group", name="Groups").get_by_role("button", name="Household")).to_be_visible()
            close_app_menu(cpage)
            cpage.evaluate(
                """async () => {
                    const postJson = async (url, body) => {
                        const res = await fetch(url, {
                            method: 'POST',
                            headers: { 'Content-Type': 'application/json' },
                            body: JSON.stringify(body),
                        });
                        if (!res.ok) throw new Error(`${url} failed: ${res.status} ${await res.text()}`);
                        return res.json();
                    };
                    const me = await (await fetch('/api/auth/me')).json();
                    const gData = await (await fetch('/api/groups')).json();
                    const hh = gData.groups.find((g) => g.name === 'Household');
                    const hhDetail = await (await fetch(`/api/groups/${hh.id}`)).json();
                    const sam = hhDetail.members.find((m) => m.name === 'Sam');
                    const grp = await postJson('/api/groups', {
                        name: 'Clean Settled',
                        default_split_mode: 'equal',
                        simplify_debts: true,
                        member_ids: [sam.id],
                    });
                    await postJson(`/api/groups/${grp.id}/expenses`, {
                        description: 'Coffee',
                        expense_date: '2026-12-20',
                        amount_minor: 2000,
                        paid_by_user_id: me.id,
                        split_mode: 'equal',
                        participants: [me.id, sam.id],
                        tags: [],
                    });
                    await postJson(`/api/groups/${grp.id}/settlements`, {
                        from_user_id: sam.id,
                        to_user_id: me.id,
                        amount_minor: 1000,
                        method: 'venmo',
                        settled_date: '2026-12-21',
                    });
                }"""
            )
            cpage.reload(wait_until="networkidle")
            select_group(cpage, "Clean Settled")
            expect(cpage.locator(".balance-amount")).to_have_text("Settled up ($0.00)")
            expect(cpage.get_by_text("✓ All settled up")).to_be_visible()
            expect(cpage.locator(".settlement-line")).to_have_count(1)
            expect(cpage.locator(".balance-note")).to_have_count(0)
            expect(cpage.locator(".empty-cycle")).to_have_count(0)
            expect(cpage.locator(".open-sum-badge")).to_have_count(0)
            clean_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors encountered: {console_errors}"
    assert not page_errors, f"Uncaught page errors encountered: {page_errors}"


def main() -> int:
    if not BINARY.exists():
        raise FileNotFoundError(f"Binary not found at {BINARY}; run `task build` first.")

    shot_env = os.environ.get("SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None

    with tempfile.TemporaryDirectory(prefix="splitledger-e2e-settlements-") as tmp:
        tmp_path = pathlib.Path(tmp)
        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "DATABASE_PATH": str(tmp_path / "splitledger.db"),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
                "SESSION_SECRET": "e2e-settlement-history-secret-value-123456",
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
                proc.wait(timeout=5)

    print("E2E multi-cycle settlement history tests PASSED.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
