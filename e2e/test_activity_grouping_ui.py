#!/usr/bin/env python3
"""Tier 2 Playwright E2E tests for consecutive activity burst grouping (Issue #226)."""

from __future__ import annotations

import datetime as dt
import json
import os
import pathlib
import re
import socket
import sqlite3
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


def maybe_shot(page: Page, shot_dir: pathlib.Path | None, filename: str, *, full_page: bool = False) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def parse_iso_utc(raw: str) -> dt.datetime:
    normalized = raw.strip()
    if normalized.endswith("Z"):
        normalized = normalized[:-1] + "+00:00"
    parsed = dt.datetime.fromisoformat(normalized)
    if parsed.tzinfo is None:
        return parsed.replace(tzinfo=dt.timezone.utc)
    return parsed.astimezone(dt.timezone.utc)


def seed_activity_burst(db_path: pathlib.Path) -> dict[str, str]:
    """Seeds 5 consecutive category edits within 2 min plus 1 older edit >12 min earlier."""
    conn = sqlite3.connect(str(db_path))
    try:
        cur = conn.cursor()
        user_row = cur.execute(
            "SELECT id, name FROM users WHERE LOWER(name) LIKE '%alex%' AND is_stub = 0 ORDER BY created_at LIMIT 1"
        ).fetchone()
        assert user_row is not None, "Seeded Alex user not found"
        actor_id, actor_name = str(user_row[0]), str(user_row[1])

        group_row = cur.execute(
            "SELECT gm.group_id FROM group_members gm WHERE gm.user_id = ? ORDER BY gm.joined_at LIMIT 1",
            (actor_id,),
        ).fetchone()
        assert group_row is not None, "Seeded group for Alex not found"
        group_id = str(group_row[0])

        exp_row = cur.execute(
            "SELECT id, description, amount_minor, currency FROM expenses WHERE group_id = ? AND deleted_at IS NULL ORDER BY expense_date DESC LIMIT 1",
            (group_id,),
        ).fetchone()
        assert exp_row is not None, "Seeded expense not found in demo group"
        expense_id = str(exp_row[0])
        base_amount = int(exp_row[2])
        currency = str(exp_row[3] or "USD")

        max_row = cur.execute(
            "SELECT MAX(created_at) FROM activity_logs WHERE group_id = ?",
            (group_id,),
        ).fetchone()
        now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
        newest = now
        if max_row and max_row[0]:
            max_ts = parse_iso_utc(str(max_row[0]))
            if max_ts + dt.timedelta(minutes=20) > newest:
                newest = max_ts + dt.timedelta(minutes=20)
        # Keep all 6 timestamps in the same UTC calendar month.
        month_start = newest.replace(day=1, hour=0, minute=0, second=0, microsecond=0)
        if newest - dt.timedelta(minutes=16) < month_start:
            newest = month_start + dt.timedelta(minutes=20)

        fmt = lambda ts: ts.strftime("%Y-%m-%dT%H:%M:%S.000000000Z")

        burst_specs = [
            ("Streaming Plan A", "Entertainment", 0),
            ("Cloud Backup", "Utilities", 25),
            ("Music Pass", "", 50),
            ("News Digest", "Shopping", 75),
            ("Password Vault", "Dining", 100),
        ]
        for idx, (label, old_cat, offset_s) in enumerate(burst_specs):
            before = {
                "payee": label,
                "description": label,
                "amount_minor": base_amount,
                "currency": currency,
                "category": old_cat,
            }
            after = {
                "payee": label,
                "description": label,
                "amount_minor": base_amount,
                "currency": currency,
                "category": "Subscriptions",
            }
            cur.execute(
                """
                INSERT INTO activity_logs
                  (id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at)
                VALUES (?, ?, 'expense', ?, 'edited', ?, ?, ?, ?, ?)
                """,
                (
                    f"grp-burst-edit-{idx}",
                    group_id,
                    expense_id,
                    actor_id,
                    f"{actor_name} edited {label}",
                    json.dumps(before),
                    json.dumps(after),
                    fmt(newest - dt.timedelta(seconds=offset_s)),
                ),
            )

        older_label = "Earlier Grocery Update"
        cur.execute(
            """
            INSERT INTO activity_logs
              (id, group_id, entity_type, entity_id, action, actor_user_id, summary, before_json, after_json, created_at)
            VALUES (?, ?, 'expense', ?, 'edited', ?, ?, ?, ?, ?)
            """,
            (
                "grp-burst-older-0",
                group_id,
                expense_id,
                actor_id,
                f"{actor_name} edited {older_label}",
                json.dumps(
                    {
                        "payee": older_label,
                        "description": older_label,
                        "amount_minor": base_amount,
                        "currency": currency,
                        "category": "Food",
                    }
                ),
                json.dumps(
                    {
                        "payee": older_label,
                        "description": older_label,
                        "amount_minor": base_amount,
                        "currency": currency,
                        "category": "Groceries",
                    }
                ),
                fmt(newest - dt.timedelta(minutes=15)),
            ),
        )
        conn.commit()
        return {"actor_name": actor_name, "older_label": older_label}
    finally:
        conn.close()


def run_tests(base_url: str, shot_dir: pathlib.Path | None, meta: dict[str, str]) -> None:
    console_errors: list[str] = []
    page_errors: list[str] = []
    actor_name = meta["actor_name"]
    older_label = meta["older_label"]

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        try:
            # --- 1. Desktop light (1280x800): collapsed view ---
            ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="light", timezone_id="UTC")
            page = ctx.new_page()
            attach_error_listeners(page, console_errors, page_errors)

            page.goto(base_url, wait_until="networkidle")
            page.get_by_role("button", name="Alex", exact=False).first.click()
            expect(page.get_by_role("button", name="Add Expense")).to_be_visible()

            page.get_by_role("tab", name="Activity").click()
            expect(page.locator("#panel-activity")).to_be_visible()
            expect(page.get_by_text("Recent Activity")).to_be_visible()

            group_card = page.locator(".activity-group-card").filter(
                has_text="Category → Subscriptions"
            )
            expect(group_card).to_have_count(1)
            expect(group_card).to_contain_text("5× edited")
            expect(group_card).to_contain_text(f"{actor_name} edited 5 expenses")
            expect(group_card).to_contain_text("Category → Subscriptions")
            toggle_btn = group_card.get_by_role("button", name="Show 5 items")
            expect(toggle_btn).to_have_attribute("aria-expanded", "false")
            expect(group_card.locator(".activity-group-child")).to_have_count(0)

            # Separate older edit (>12 min earlier) renders as its own ungrouped row.
            older_row = page.locator(".activity-row").filter(has_text=older_label)
            expect(older_row).to_have_count(1)
            expect(older_row).to_be_visible()

            assert_no_horizontal_overflow(page, "desktop light grouped collapsed")
            maybe_shot(page, shot_dir, "desktop-activity-grouped-light.png", full_page=False)
            ctx.close()

            # --- 2. Desktop dark (1280x800): expanded view + child View/Details ---
            dark_ctx = browser.new_context(viewport={"width": 1280, "height": 800}, color_scheme="dark", timezone_id="UTC")
            dark_page = dark_ctx.new_page()
            attach_error_listeners(dark_page, console_errors, page_errors)

            dark_page.goto(base_url, wait_until="networkidle")
            dark_page.get_by_role("button", name="Alex", exact=False).first.click()
            dark_page.get_by_role("tab", name="Activity").click()
            dark_group = dark_page.locator(".activity-group-card").filter(
                has_text="Category → Subscriptions"
            )
            expect(dark_group).to_be_visible()

            dark_toggle = dark_group.get_by_role("button", name="Show 5 items")
            dark_toggle.click()
            dark_hide_btn = dark_group.get_by_role("button", name="Hide items")
            expect(dark_hide_btn).to_be_visible()
            expect(dark_hide_btn).to_have_attribute("aria-expanded", "true")

            children = dark_group.locator(".activity-group-child")
            expect(children).to_have_count(5)
            first_child = children.first
            expect(first_child).to_contain_text("Streaming Plan A")
            details_btn = first_child.get_by_role("button", name=re.compile(r"^Details for "))
            expect(details_btn).to_be_visible()
            details_btn.click()
            expect(first_child.locator(".activity-detail-panel")).to_be_visible()
            expect(first_child.locator(".activity-detail-panel")).to_contain_text("Subscriptions")

            assert_no_horizontal_overflow(dark_page, "desktop dark grouped expanded")
            maybe_shot(dark_page, shot_dir, "desktop-activity-expanded-dark.png", full_page=False)

            # Verify child View button navigates to the expense detail view.
            first_child.get_by_role("button", name=re.compile(r"^View expense for ")).click()
            expect(dark_page.get_by_role("button", name="← Back to Activity")).to_be_visible()
            dark_page.get_by_role("button", name="← Back to Activity").click()
            dark_group_after = dark_page.locator(".activity-group-card").filter(
                has_text="Category → Subscriptions"
            )
            expect(dark_group_after).to_be_visible()

            # Verify collapse toggle works cleanly.
            dark_group_after.get_by_role("button", name="Show 5 items").click()
            expect(dark_group_after.locator(".activity-group-child")).to_have_count(5)
            dark_group_after.get_by_role("button", name="Hide items").click()
            expect(dark_group_after.locator(".activity-group-child")).to_have_count(0)
            dark_ctx.close()

            # --- 3. Mobile (390x844) + narrow (320x740) ---
            mob_ctx = browser.new_context(viewport={"width": 390, "height": 844}, color_scheme="light", timezone_id="UTC")
            mob_page = mob_ctx.new_page()
            attach_error_listeners(mob_page, console_errors, page_errors)

            mob_page.goto(base_url, wait_until="networkidle")
            mob_page.get_by_role("button", name="Alex", exact=False).first.click()
            mob_page.get_by_role("tab", name="Activity").click()
            mob_group = mob_page.locator(".activity-group-card").filter(
                has_text="Category → Subscriptions"
            )
            expect(mob_group).to_be_visible()
            expect(mob_group).to_contain_text("Category → Subscriptions")
            assert_no_horizontal_overflow(mob_page, "mobile 390 grouped collapsed")
            maybe_shot(mob_page, shot_dir, "mobile-activity-grouped.png", full_page=False)

            mob_group.get_by_role("button", name="Show 5 items").click()
            expect(mob_group.locator(".activity-group-child")).to_have_count(5)
            assert_no_horizontal_overflow(mob_page, "mobile 390 grouped expanded")

            mob_page.set_viewport_size({"width": 320, "height": 740})
            assert_no_horizontal_overflow(mob_page, "mobile 320 grouped expanded")
            mob_ctx.close()
        finally:
            browser.close()

    assert not console_errors, f"Console errors detected: {console_errors}"
    assert not page_errors, f"Page errors detected: {page_errors}"


def main() -> None:
    if not BINARY.exists():
        raise SystemExit(f"Binary not found at {BINARY}; run `go build -o bin/splitledger ./cmd/server` first.")

    shot_env = os.environ.get("SPLITLEDGER_SCREENSHOT_DIR", "").strip()
    shot_dir = pathlib.Path(shot_env) if shot_env else None
    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix="splitledger-activity-grouping-e2e-") as tmp:
        tmp_path = pathlib.Path(tmp)
        db_path = tmp_path / "activity_grouping_e2e.db"
        log_path = tmp_path / "server.log"
        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": "development",
                "DEV_AUTH": "true",
                "SEED_DEMO": "true",
                "SESSION_SECRET": "test-session-secret-32-bytes-minimum-1234",
                "DATABASE_PATH": str(db_path),
                "ATTACHMENTS_DIR": str(tmp_path / "attachments"),
                "VAPID_PUBLIC_KEY": "",
                "VAPID_PRIVATE_KEY": "",
            }
        )
        with log_path.open("w", encoding="utf-8") as log_file:
            proc = subprocess.Popen(
                [str(BINARY)],
                cwd=str(ROOT),
                env=env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            try:
                wait_for_health(base_url)
                meta = seed_activity_burst(db_path)
                run_tests(base_url, shot_dir, meta)
                print("PASS: test_activity_grouping_ui.py")
            except Exception:
                log_file.flush()
                if log_path.exists():
                    tail = log_path.read_text(encoding="utf-8", errors="replace")[-2000:]
                    print(f"--- server.log tail ---\n{tail}\n--- end server.log ---")
                raise
            finally:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)


if __name__ == "__main__":
    main()
