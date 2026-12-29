"""Shared pytest configuration and session checks for SplitLedger Playwright E2E tests."""

from __future__ import annotations

import pathlib
import sys

import pytest

E2E_DIR = pathlib.Path(__file__).resolve().parent
ROOT = E2E_DIR.parent

if str(E2E_DIR) not in sys.path:
    sys.path.insert(0, str(E2E_DIR))


@pytest.fixture(scope="session", autouse=True)
def ensure_build_artifacts() -> None:
    """Fail fast with a clear message when compiled server/web artifacts are missing."""
    binary = ROOT / "bin" / "splitledger"
    web_dist = ROOT / "web" / "dist"
    missing: list[str] = []
    if not binary.is_file():
        missing.append(f"server binary ({binary})")
    if not web_dist.is_dir() or not any(web_dist.iterdir()):
        missing.append(f"frontend bundle ({web_dist})")
    if missing:
        pytest.exit(
            f"Missing build artifacts: {', '.join(missing)}; run `task build` first.",
            returncode=2,
        )


@pytest.fixture(scope="session")
def repo_root() -> pathlib.Path:
    return ROOT


@pytest.fixture(scope="session")
def shot_dir() -> pathlib.Path | None:
    from harness import get_shot_dir

    return get_shot_dir()
