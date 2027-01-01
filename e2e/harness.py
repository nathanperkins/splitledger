"""Shared Playwright E2E harness for SplitLedger UI test scripts."""

from __future__ import annotations

import argparse
import datetime
import os
import pathlib
import socket
import subprocess
import tempfile
import time
import urllib.request
from collections.abc import Callable, Iterator, Mapping, Sequence
from contextlib import contextmanager
from dataclasses import dataclass

from playwright.sync_api import ConsoleMessage, Page, Response

ROOT = pathlib.Path(__file__).resolve().parent.parent
BINARY = ROOT / "bin" / "splitledger"
_SHORT_MONTHS = (
    "",
    "Jan",
    "Feb",
    "Mar",
    "Apr",
    "May",
    "Jun",
    "Jul",
    "Aug",
    "Sep",
    "Oct",
    "Nov",
    "Dec",
)


def format_short_date(iso_date: str, *, reference_year: int | None = None) -> str:
    """Format YYYY-MM-DD to match web/src/lib/dates.ts formatShortDate (omits year when matching local current year)."""
    parsed = datetime.date.fromisoformat(iso_date.strip())
    ref_year = datetime.date.today().year if reference_year is None else reference_year
    base = f"{_SHORT_MONTHS[parsed.month]} {parsed.day}"
    return base if parsed.year == ref_year else f"{base}, {parsed.year}"


@dataclass(frozen=True)
class RunningServer:
    """Handle for a running SplitLedger test server instance."""

    base_url: str
    port: int
    tmp_path: pathlib.Path
    db_path: pathlib.Path
    attachments_dir: pathlib.Path
    proc: subprocess.Popen[str]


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


def get_shot_dir(
    default: pathlib.Path | None = None,
    *,
    env_vars: tuple[str, ...] = (
        "SPLITLEDGER_SCREENSHOT_DIR",
        "SCREENSHOT_DIR",
        "SHOT_DIR",
    ),
) -> pathlib.Path | None:
    for var in env_vars:
        raw = os.environ.get(var, "").strip()
        if raw:
            return pathlib.Path(raw)
    return default


def parse_screenshots_arg(argv: Sequence[str] | None = None) -> pathlib.Path | None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--screenshots-dir", type=pathlib.Path, default=None)
    args = parser.parse_args(argv)
    return args.screenshots_dir if args.screenshots_dir is not None else get_shot_dir()


def maybe_shot(
    page: Page,
    shot_dir: pathlib.Path | None,
    filename: str,
    *,
    full_page: bool = False,
) -> None:
    if shot_dir is None:
        return
    shot_dir.mkdir(parents=True, exist_ok=True)
    page.screenshot(path=str(shot_dir / filename), full_page=full_page)


def attach_error_listeners(
    page: Page,
    console_errors: list[str],
    page_errors: list[str],
    *,
    bad_responses: list[str] | None = None,
    fail_on_http_statuses: tuple[int, ...] = (403, 404),
    ignore_status_404: bool = False,
) -> None:
    def on_console(msg: ConsoleMessage) -> None:
        if msg.type != "error":
            return
        if ignore_status_404 and "404" in msg.text:
            return
        console_errors.append(msg.text)

    page.on("console", on_console)
    page.on("pageerror", lambda err: page_errors.append(str(err)))

    if bad_responses is not None and fail_on_http_statuses:
        def on_response(resp: Response) -> None:
            if resp.status in fail_on_http_statuses:
                bad_responses.append(f"{resp.status} {resp.url}")

        page.on("response", on_response)


def assert_no_horizontal_overflow(
    page: Page,
    label: str,
    *,
    tolerance: int = 0,
    check_dialog: bool = False,
    use_client_width: bool = False,
) -> None:
    if use_client_width:
        overflow = page.evaluate(
            "() => ({ scrollWidth: document.documentElement.scrollWidth, clientWidth: document.documentElement.clientWidth })"
        )
        assert overflow["scrollWidth"] <= overflow["clientWidth"] + tolerance, (
            f"{label}: horizontal overflow detected: {overflow}"
        )
    else:
        overflow = page.evaluate(
            "() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth })"
        )
        assert overflow["scrollWidth"] <= overflow["innerWidth"] + tolerance, (
            f"{label}: horizontal overflow detected: {overflow}"
        )

    if check_dialog:
        dialog_overflow = page.evaluate(
            """() => {
              const d = document.querySelector('dialog[open]');
              if (!d) return null;
              const body = d.querySelector('.modal-body');
              return {
                dialogScroll: d.scrollWidth,
                dialogClient: d.clientWidth,
                bodyScroll: body ? body.scrollWidth : 0,
                bodyClient: body ? body.clientWidth : 0,
              };
            }"""
        )
        if dialog_overflow is not None:
            assert dialog_overflow["dialogScroll"] <= dialog_overflow["dialogClient"] + 1, (
                f"{label}: dialog horizontal overflow detected: {dialog_overflow}"
            )
            assert dialog_overflow["bodyScroll"] <= dialog_overflow["bodyClient"] + 1, (
                f"{label}: dialog body horizontal overflow detected: {dialog_overflow}"
            )


def wait_for_img_loaded(
    page: Page,
    selector: str,
    *,
    require_attachment_src: bool = False,
) -> str:
    page.wait_for_function(
        """(sel) => {
            const img = document.querySelector(sel);
            return Boolean(img && img.complete && img.naturalWidth > 0);
        }""",
        arg=selector,
        timeout=10_000,
    )
    src = page.locator(selector).first.get_attribute("src") or ""
    if require_attachment_src:
        assert src.startswith("/api/attachments/"), (
            f"Expected authenticated attachment URL, got {src!r}"
        )
    return src


def wait_for_animations(page: Page, selector: str, *, timeout_ms: int = 5_000) -> None:
    page.wait_for_function(
        """(sel) => {
            const el = document.querySelector(sel);
            if (!el) return false;
            return el.getAnimations({ subtree: true }).every((a) => a.playState !== 'running');
        }""",
        arg=selector,
        timeout=timeout_ms,
    )


def _terminate_proc(proc: subprocess.Popen[str]) -> None:
    if proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=5)


@contextmanager
def run_server(
    *,
    binary: pathlib.Path = BINARY,
    temp_prefix: str = "splitledger-e2e-",
    db_name: str = "splitledger.db",
    env_mode: str = "development",
    dev_auth: bool = True,
    seed_demo: bool = True,
    extra_env: Mapping[str, str] | Callable[[str], Mapping[str, str]] | None = None,
    health_timeout_s: float = 15.0,
) -> Iterator[RunningServer]:
    if not binary.exists():
        raise SystemExit(f"Missing server binary at {binary}; run `task build` first.")

    port = find_free_port()
    base_url = f"http://127.0.0.1:{port}"

    with tempfile.TemporaryDirectory(prefix=temp_prefix) as tmp:
        tmp_path = pathlib.Path(tmp)
        db_path = tmp_path / db_name
        attachments_dir = tmp_path / "attachments"
        log_path = tmp_path / "server.log"

        env = os.environ.copy()
        env.update(
            {
                "PORT": str(port),
                "ENV": env_mode,
                "DEV_AUTH": "true" if dev_auth else "false",
                "SEED_DEMO": "true" if seed_demo else "false",
                "DATABASE_PATH": str(db_path),
                "ATTACHMENTS_DIR": str(attachments_dir),
                "SESSION_SECRET": "e2e-test-session-secret-0123456789abcdef",
                "GEMINI_API_KEY": "",
                "VAPID_PUBLIC_KEY": "",
                "VAPID_PRIVATE_KEY": "",
            }
        )
        if extra_env is not None:
            overrides = extra_env(base_url) if callable(extra_env) else extra_env
            env.update(overrides)

        with log_path.open("w", encoding="utf-8") as log_file:
            proc = subprocess.Popen(
                [str(binary)],
                cwd=str(ROOT),
                env=env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            try:
                wait_for_health(base_url, timeout_s=health_timeout_s)
                yield RunningServer(
                    base_url=base_url,
                    port=port,
                    tmp_path=tmp_path,
                    db_path=db_path,
                    attachments_dir=attachments_dir,
                    proc=proc,
                )
            except Exception:
                _terminate_proc(proc)
                log_file.flush()
                if log_path.exists():
                    tail = log_path.read_text(encoding="utf-8", errors="replace").splitlines()[-60:]
                    if tail:
                        print("=== Server output (tail) ===")
                        print("\n".join(tail))
                raise
            finally:
                _terminate_proc(proc)
