#!/usr/bin/env python3
"""Enforce file size caps and codebase hygiene metrics via a ratchet baseline."""

from __future__ import annotations

import argparse
from dataclasses import dataclass
import json
import os
import pathlib
import re
import subprocess
import sys
from typing import Any

ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_BASELINE_PATH = pathlib.Path(__file__).resolve().parent / "hygiene_baseline.json"

SCHEMA_VERSION = 1
HARD_FREEZE_LINES = 1000

DEFAULT_CAPS: dict[str, int] = {
    "go_prod": 800,
    "go_test": 1000,
    "web_ts": 800,
    "web_css": 1000,
    "e2e_py": 600,
}

CATEGORY_LABELS: dict[str, str] = {
    "go_prod": "Go source",
    "go_test": "Go test",
    "web_ts": "frontend TS/TSX",
    "web_css": "frontend CSS",
    "e2e_py": "E2E Python",
}

EXCLUDED_DIR_PREFIXES: tuple[str, ...] = (
    ".git",
    "vendor",
    "internal/db/sqlc",
    "web/node_modules",
    "web/dist",
)

EXCLUDED_EXACT_FILES: frozenset[str] = frozenset({
    "web/src/api/schema.d.ts",
})

RAW_SQL_RE = re.compile(
    r"(?:\.(?:Exec|QueryRow)(?:Context)?|\.QueryContext|(?<!URL)(?<!url)\.Query)\((?!\s*\))"
)
STATUS_ERR_RE = re.compile(r"errors\.As\([^,]+,\s*&statusErr\)")
WAIT_FOR_TIMEOUT_RE = re.compile(r"wait_for_timeout\(")

METRIC_REMEDIATIONS: dict[str, str] = {
    "internal_api_prod_files": (
        "Extract new domain/service packages under internal/ instead of adding more files to monolithic internal/api/."
    ),
    "internal_api_prod_lines": (
        "Move domain logic out of internal/api/ into focused packages under internal/ rather than growing total package lines."
    ),
    "web_components_flat_files": (
        "Organize components into feature subdirectories under web/src/components/<feature>/ instead of adding more flat files."
    ),
    "internal_api_raw_sql_calls": (
        "Add typed queries in internal/db/queries/*.sql and regenerate sqlc instead of adding raw Exec/Query/QueryRow calls in internal/api/."
    ),
    "internal_api_status_err_blocks": (
        "Reuse a shared HTTP status-error mapping helper instead of adding more inline errors.As(..., &statusErr) blocks in internal/api/."
    ),
    "e2e_wait_for_timeout_calls": (
        "Use Playwright auto-waiting locators/assertions (e.g. expect(...).to_be_visible()) instead of fixed wait_for_timeout() sleeps."
    ),
}


@dataclass(frozen=True)
class FileInfo:
    rel_path: str
    category: str
    default_cap: int
    lines: int


@dataclass(frozen=True)
class ScanResult:
    files: dict[str, FileInfo]
    metrics: dict[str, int]


def _is_excluded_dir(rel_dir: str) -> bool:
    for prefix in EXCLUDED_DIR_PREFIXES:
        if rel_dir == prefix or rel_dir.startswith(prefix + "/"):
            return True
    return False


def classify_file(rel_path: str) -> tuple[str, int] | None:
    """Return (category, default_cap) for tracked hand-written files, else None."""
    if rel_path in EXCLUDED_EXACT_FILES:
        return None
    for prefix in EXCLUDED_DIR_PREFIXES:
        if rel_path == prefix or rel_path.startswith(prefix + "/"):
            return None

    if rel_path.endswith("_test.go"):
        return ("go_test", DEFAULT_CAPS["go_test"])
    if rel_path.endswith(".go"):
        return ("go_prod", DEFAULT_CAPS["go_prod"])
    if rel_path.startswith("web/src/") and rel_path.endswith((".ts", ".tsx")):
        return ("web_ts", DEFAULT_CAPS["web_ts"])
    if rel_path.startswith("web/src/") and rel_path.endswith(".css"):
        return ("web_css", DEFAULT_CAPS["web_css"])
    if rel_path.startswith("e2e/") and "/" not in rel_path[4:] and rel_path.endswith(".py"):
        return ("e2e_py", DEFAULT_CAPS["e2e_py"])
    return None


def _count_lines(text: str) -> int:
    return len(text.splitlines())


def _count_matches(pattern: re.Pattern[str], text: str) -> int:
    return sum(1 for _ in pattern.finditer(text))


def scan_repo(root: pathlib.Path) -> ScanResult:
    """Scan repository for tracked file line counts and aggregate hygiene metrics."""
    files: dict[str, FileInfo] = {}
    api_prod_files = 0
    api_prod_lines = 0
    api_raw_sql_calls = 0
    api_status_err_blocks = 0
    e2e_wait_for_timeout_calls = 0

    for dirpath, dirnames, filenames in os.walk(root):
        rel_dir_path = pathlib.Path(dirpath).relative_to(root)
        rel_dir = "" if rel_dir_path == pathlib.Path(".") else rel_dir_path.as_posix()

        # Prune excluded directories in-place for speed (e.g. .git, web/node_modules).
        kept_dirs: list[str] = []
        for d in sorted(dirnames):
            child_rel = d if not rel_dir else f"{rel_dir}/{d}"
            if not _is_excluded_dir(child_rel):
                kept_dirs.append(d)
        dirnames[:] = kept_dirs

        for fname in sorted(filenames):
            rel_path = fname if not rel_dir else f"{rel_dir}/{fname}"
            classified = classify_file(rel_path)
            is_api_prod = (
                rel_dir == "internal/api"
                and fname.endswith(".go")
                and not fname.endswith("_test.go")
            )
            is_e2e_py = rel_dir == "e2e" and fname.endswith(".py")

            if classified is None and not is_api_prod and not is_e2e_py:
                continue

            fpath = pathlib.Path(dirpath) / fname
            text = fpath.read_text(encoding="utf-8")
            line_count = _count_lines(text)

            if classified is not None:
                category, default_cap = classified
                files[rel_path] = FileInfo(
                    rel_path=rel_path,
                    category=category,
                    default_cap=default_cap,
                    lines=line_count,
                )

            if is_api_prod:
                api_prod_files += 1
                api_prod_lines += line_count
                api_raw_sql_calls += _count_matches(RAW_SQL_RE, text)
                api_status_err_blocks += _count_matches(STATUS_ERR_RE, text)

            if is_e2e_py:
                e2e_wait_for_timeout_calls += _count_matches(WAIT_FOR_TIMEOUT_RE, text)

    components_dir = root / "web" / "src" / "components"
    web_components_flat_files = (
        sum(1 for p in components_dir.iterdir() if p.is_file())
        if components_dir.is_dir()
        else 0
    )

    metrics = {
        "e2e_wait_for_timeout_calls": e2e_wait_for_timeout_calls,
        "internal_api_prod_files": api_prod_files,
        "internal_api_prod_lines": api_prod_lines,
        "internal_api_raw_sql_calls": api_raw_sql_calls,
        "internal_api_status_err_blocks": api_status_err_blocks,
        "web_components_flat_files": web_components_flat_files,
    }
    return ScanResult(files=files, metrics=metrics)


def _extract_limit(entry: Any, label: str) -> tuple[int, str | None]:
    if isinstance(entry, int) and not isinstance(entry, bool):
        return entry, None
    if isinstance(entry, dict) and isinstance(entry.get("limit"), int) and not isinstance(entry.get("limit"), bool):
        reason = entry.get("reason")
        return entry["limit"], str(reason) if reason is not None else None
    raise ValueError(f"Invalid baseline entry for {label!r}: expected int or {{\"limit\": int, \"reason\": str}}")


def _format_entry(limit: int, reason: str | None) -> int | dict[str, Any]:
    if reason is not None:
        return {"limit": limit, "reason": reason}
    return limit


def load_baseline(baseline_path: pathlib.Path) -> dict[str, Any]:
    data = json.loads(baseline_path.read_text(encoding="utf-8"))
    if not isinstance(data, dict):
        raise ValueError(f"{baseline_path} must contain a JSON object")
    return data


def _is_missing_git_path_error(stderr: str) -> bool:
    return "does not exist in" in stderr or "exists on disk, but not in" in stderr


def load_baseline_from_git(
    root: pathlib.Path, baseline_path: pathlib.Path, base_ref: str
) -> dict[str, Any] | None:
    """Load baseline JSON from a git ref.

    Returns None only when the baseline file did not exist on base_ref.
    Raises ValueError or RuntimeError on invalid refs, git errors, or malformed JSON.
    """
    if not base_ref or base_ref.startswith("-"):
        raise ValueError(f"Invalid git base ref: {base_ref!r}")
    if not baseline_path.is_relative_to(root):
        raise ValueError(
            f"Baseline path {baseline_path} must be inside repository root {root} when using --base-ref."
        )

    rel_baseline = baseline_path.relative_to(root).as_posix()

    rev_proc = subprocess.run(
        ["git", "-C", str(root), "rev-parse", "--verify", f"{base_ref}^{{commit}}"],
        capture_output=True,
        text=True,
        check=False,
    )
    if rev_proc.returncode != 0:
        detail = rev_proc.stderr.strip() or f"exit code {rev_proc.returncode}"
        raise RuntimeError(f"Failed to resolve git base ref {base_ref!r}: {detail}")

    show_proc = subprocess.run(
        ["git", "-C", str(root), "show", f"{base_ref}:{rel_baseline}"],
        capture_output=True,
        text=True,
        check=False,
    )
    if show_proc.returncode != 0:
        stderr = show_proc.stderr.strip()
        if _is_missing_git_path_error(stderr):
            return None
        detail = stderr or f"exit code {show_proc.returncode}"
        raise RuntimeError(f"Failed to read {rel_baseline} from git ref {base_ref!r}: {detail}")

    try:
        data = json.loads(show_proc.stdout)
    except json.JSONDecodeError as exc:
        raise ValueError(f"Invalid JSON in {base_ref}:{rel_baseline}: {exc}") from exc
    if not isinstance(data, dict):
        raise ValueError(f"{base_ref}:{rel_baseline} must contain a JSON object")
    return data


def check_frozen_ceilings(
    current_ceilings: dict[str, int],
    base_baseline: dict[str, Any],
    base_ref: str,
) -> list[str]:
    """Ensure >= HARD_FREEZE_LINES file ceilings are never raised or newly added vs base_ref."""
    raw_base_ceilings = base_baseline.get("file_line_ceilings")
    if not isinstance(raw_base_ceilings, dict):
        return [
            f"Malformed baseline on git ref {base_ref!r}: expected 'file_line_ceilings' object."
        ]

    errors: list[str] = []
    parsed_base_ceilings: dict[str, int] = {}
    for rel_path, raw_entry in sorted(raw_base_ceilings.items()):
        try:
            limit, _ = _extract_limit(raw_entry, f"{base_ref}:file_line_ceilings.{rel_path}")
        except ValueError as exc:
            errors.append(str(exc))
            continue
        parsed_base_ceilings[rel_path] = limit

    for rel_path, new_limit in sorted(current_ceilings.items()):
        if rel_path not in parsed_base_ceilings:
            if new_limit >= HARD_FREEZE_LINES:
                errors.append(
                    f"{rel_path}: cannot add new scripts/hygiene_baseline.json ceiling of {new_limit} lines "
                    f"(>= {HARD_FREEZE_LINES:,}) relative to {base_ref}. "
                    f"Files at or above {HARD_FREEZE_LINES:,} lines are hard-frozen and must be split first."
                )
            continue

        old_limit = parsed_base_ceilings[rel_path]
        if old_limit >= HARD_FREEZE_LINES and new_limit > old_limit:
            errors.append(
                f"{rel_path}: cannot raise scripts/hygiene_baseline.json ceiling from {old_limit} to {new_limit} "
                f"(+{new_limit - old_limit} lines) relative to {base_ref}. "
                f"Files at or above {HARD_FREEZE_LINES:,} lines are hard-frozen (even with a \"reason\" entry) — "
                "split this file into smaller cohesive modules instead."
            )
        elif old_limit < HARD_FREEZE_LINES and new_limit >= HARD_FREEZE_LINES:
            errors.append(
                f"{rel_path}: cannot raise scripts/hygiene_baseline.json ceiling from {old_limit} to {new_limit} "
                f"across the {HARD_FREEZE_LINES:,}-line hard freeze threshold relative to {base_ref}. "
                "Split this file into smaller cohesive modules instead."
            )

    return errors


def write_baseline(
    baseline_path: pathlib.Path,
    metrics: dict[str, int | dict[str, Any]],
    file_line_ceilings: dict[str, int | dict[str, Any]],
) -> None:
    payload = {
        "schema_version": SCHEMA_VERSION,
        "metrics": {k: metrics[k] for k in sorted(metrics)},
        "file_line_ceilings": {k: file_line_ceilings[k] for k in sorted(file_line_ceilings)},
    }
    baseline_path.parent.mkdir(parents=True, exist_ok=True)
    baseline_path.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")


def update_baseline(root: pathlib.Path, baseline_path: pathlib.Path) -> ScanResult:
    """Rewrite baseline with current oversized files and aggregate metrics."""
    scan = scan_repo(root)
    existing_metrics: dict[str, Any] = {}
    existing_ceilings: dict[str, Any] = {}
    if baseline_path.exists():
        existing = load_baseline(baseline_path)
        existing_metrics = existing.get("metrics", {}) if isinstance(existing.get("metrics"), dict) else {}
        existing_ceilings = (
            existing.get("file_line_ceilings", {})
            if isinstance(existing.get("file_line_ceilings"), dict)
            else {}
        )

    new_metrics: dict[str, int | dict[str, Any]] = {}
    for key, value in scan.metrics.items():
        reason = None
        if key in existing_metrics:
            _, reason = _extract_limit(existing_metrics[key], f"metrics.{key}")
        new_metrics[key] = _format_entry(value, reason)

    new_ceilings: dict[str, int | dict[str, Any]] = {}
    for rel_path, info in sorted(scan.files.items()):
        if info.lines > info.default_cap:
            reason = None
            if rel_path in existing_ceilings:
                _, reason = _extract_limit(existing_ceilings[rel_path], f"file_line_ceilings.{rel_path}")
            new_ceilings[rel_path] = _format_entry(info.lines, reason)

    write_baseline(baseline_path, new_metrics, new_ceilings)
    return scan


def ratchet_down_baseline(root: pathlib.Path, baseline_path: pathlib.Path) -> tuple[ScanResult, int]:
    """Lower baseline ceilings/metrics when improved; never raise existing limits."""
    if not baseline_path.exists():
        raise FileNotFoundError(
            f"Baseline not found at {baseline_path}. Run 'python3 scripts/check_hygiene.py --update' first."
        )

    existing = load_baseline(baseline_path)
    existing_metrics = existing.get("metrics")
    existing_ceilings = existing.get("file_line_ceilings")
    if not isinstance(existing_metrics, dict) or not isinstance(existing_ceilings, dict):
        raise ValueError(f"Malformed baseline {baseline_path}: missing 'metrics' or 'file_line_ceilings'")

    scan = scan_repo(root)
    improvements = 0

    new_metrics: dict[str, int | dict[str, Any]] = {}
    for key, current_val in scan.metrics.items():
        if key in existing_metrics:
            old_limit, reason = _extract_limit(existing_metrics[key], f"metrics.{key}")
            next_limit = min(old_limit, current_val)
            if next_limit < old_limit:
                improvements += 1
            new_metrics[key] = _format_entry(next_limit, reason)
        else:
            new_metrics[key] = current_val

    new_ceilings: dict[str, int | dict[str, Any]] = {}
    for rel_path, raw_entry in sorted(existing_ceilings.items()):
        old_limit, reason = _extract_limit(raw_entry, f"file_line_ceilings.{rel_path}")
        info = scan.files.get(rel_path)
        if info is None or info.lines <= info.default_cap:
            improvements += 1
            continue
        next_limit = min(old_limit, info.lines)
        if next_limit < old_limit:
            improvements += 1
        new_ceilings[rel_path] = _format_entry(next_limit, reason)

    write_baseline(baseline_path, new_metrics, new_ceilings)
    return scan, improvements


def check_hygiene(
    root: pathlib.Path,
    baseline_path: pathlib.Path,
    base_ref: str | None = None,
) -> tuple[ScanResult, list[str], int]:
    """Check repository against default caps and baseline ceilings.

    Returns (scan_result, errors, ratchetable_improvements).
    """
    if not baseline_path.exists():
        return (
            scan_repo(root),
            [
                f"Baseline file missing: {baseline_path}. "
                "Run 'python3 scripts/check_hygiene.py --update' to generate it."
            ],
            0,
        )

    try:
        baseline = load_baseline(baseline_path)
    except (OSError, ValueError, json.JSONDecodeError) as exc:
        return scan_repo(root), [f"Failed to load baseline {baseline_path}: {exc}"], 0

    baseline_metrics = baseline.get("metrics")
    baseline_ceilings = baseline.get("file_line_ceilings")
    if not isinstance(baseline_metrics, dict) or not isinstance(baseline_ceilings, dict):
        return (
            scan_repo(root),
            [f"Malformed baseline {baseline_path}: expected 'metrics' and 'file_line_ceilings' objects."],
            0,
        )

    scan = scan_repo(root)
    errors: list[str] = []
    improvements = 0

    # Parse all baseline file ceilings first so we catch deleted/improved entries too.
    parsed_ceilings: dict[str, int] = {}
    for rel_path, raw_entry in sorted(baseline_ceilings.items()):
        try:
            limit, _ = _extract_limit(raw_entry, f"file_line_ceilings.{rel_path}")
        except ValueError as exc:
            errors.append(str(exc))
            continue
        parsed_ceilings[rel_path] = limit
        info = scan.files.get(rel_path)
        if info is None or info.lines <= info.default_cap or info.lines < limit:
            improvements += 1

    if base_ref is not None:
        try:
            base_baseline = load_baseline_from_git(root, baseline_path, base_ref)
        except (OSError, ValueError, RuntimeError) as exc:
            errors.append(str(exc))
        else:
            if base_baseline is not None:
                errors.extend(check_frozen_ceilings(parsed_ceilings, base_baseline, base_ref))

    for rel_path, info in sorted(scan.files.items()):
        if rel_path in parsed_ceilings:
            ceiling = parsed_ceilings[rel_path]
            if info.lines > ceiling:
                over = info.lines - ceiling
                if ceiling >= HARD_FREEZE_LINES:
                    errors.append(
                        f"{rel_path}: {info.lines} lines exceeds baselined ceiling of {ceiling} "
                        f"(+{over} lines; default {CATEGORY_LABELS[info.category]} cap is {info.default_cap}). "
                        f"Files at or above {HARD_FREEZE_LINES:,} lines are frozen and cannot grow "
                        "(even by raising scripts/hygiene_baseline.json). "
                        "Split this file into smaller cohesive modules first."
                    )
                else:
                    errors.append(
                        f"{rel_path}: {info.lines} lines exceeds baselined ceiling of {ceiling} "
                        f"(+{over} lines; default {CATEGORY_LABELS[info.category]} cap is {info.default_cap}). "
                        "Split cohesive helpers or extract a subpackage instead of growing this file; "
                        "if intentionally extracting a subpackage/helper temporarily requires a bump, "
                        "document why in scripts/hygiene_baseline.json."
                    )
        elif info.lines > info.default_cap:
            over = info.lines - info.default_cap
            if info.lines >= HARD_FREEZE_LINES:
                errors.append(
                    f"{rel_path}: {info.lines} lines exceeds default {CATEGORY_LABELS[info.category]} "
                    f"cap of {info.default_cap} (+{over} lines). "
                    f"Files at or above {HARD_FREEZE_LINES:,} lines are frozen and cannot be "
                    "grandfathered into scripts/hygiene_baseline.json. "
                    "Split this file into smaller focused modules first."
                )
            else:
                errors.append(
                    f"{rel_path}: {info.lines} lines exceeds default {CATEGORY_LABELS[info.category]} "
                    f"cap of {info.default_cap} (+{over} lines). "
                    "Split this file into smaller focused modules before committing; "
                    "if intentionally extracting a subpackage/helper temporarily requires an exception, "
                    "document why in scripts/hygiene_baseline.json."
                )

    for metric_key, current_val in sorted(scan.metrics.items()):
        if metric_key not in baseline_metrics:
            errors.append(
                f"Metric '{metric_key}' is missing from scripts/hygiene_baseline.json "
                "(run 'python3 scripts/check_hygiene.py --update' or add it to baseline)."
            )
            continue
        try:
            limit, _ = _extract_limit(baseline_metrics[metric_key], f"metrics.{metric_key}")
        except ValueError as exc:
            errors.append(str(exc))
            continue
        if current_val > limit:
            remediation = METRIC_REMEDIATIONS.get(
                metric_key,
                "Reduce this metric back to or below its baseline ceiling.",
            )
            errors.append(
                f"Metric '{metric_key}' regressed: {current_val} > baseline {limit} "
                f"(+{current_val - limit}). {remediation} "
                "If intentionally extracting a subpackage/helper temporarily increases this count, "
                "document why in scripts/hygiene_baseline.json."
            )
        elif current_val < limit:
            improvements += 1

    return scan, errors, improvements


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Check file line-count caps and monolith hygiene metrics against baseline."
    )
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument(
        "--update",
        action="store_true",
        help="Rewrite scripts/hygiene_baseline.json from current repository state.",
    )
    mode.add_argument(
        "--ratchet-down",
        action="store_true",
        help="Only lower baseline ceilings/metrics when current values improved (never raise).",
    )
    parser.add_argument(
        "--base-ref",
        type=str,
        default=None,
        help=(
            "Git ref whose scripts/hygiene_baseline.json is compared to block raising or adding "
            f"file_line_ceilings >= {HARD_FREEZE_LINES:,} lines."
        ),
    )
    parser.add_argument(
        "--root",
        type=pathlib.Path,
        default=ROOT,
        help=argparse.SUPPRESS,
    )
    parser.add_argument(
        "--baseline",
        type=pathlib.Path,
        default=DEFAULT_BASELINE_PATH,
        help=argparse.SUPPRESS,
    )
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.base_ref is not None and (args.update or args.ratchet_down):
        parser.error("--base-ref can only be used in check mode.")
    root: pathlib.Path = args.root.resolve()
    baseline_path: pathlib.Path = args.baseline.resolve()

    if args.update:
        scan = update_baseline(root, baseline_path)
        over_count = sum(1 for info in scan.files.values() if info.lines > info.default_cap)
        rel_baseline = baseline_path.relative_to(root) if baseline_path.is_relative_to(root) else baseline_path
        print(
            f"Updated {rel_baseline}: {over_count} grandfathered file(s), "
            f"{len(scan.metrics)} aggregate metrics across {len(scan.files)} tracked files."
        )
        return 0

    if args.ratchet_down:
        try:
            scan, improvements = ratchet_down_baseline(root, baseline_path)
        except (OSError, ValueError) as exc:
            print(f"ERROR: {exc}", file=sys.stderr)
            return 1
        rel_baseline = baseline_path.relative_to(root) if baseline_path.is_relative_to(root) else baseline_path
        print(
            f"Ratcheted down {rel_baseline}: tightened {improvements} ceiling(s)/metric(s) "
            f"across {len(scan.files)} tracked files."
        )
        return 0

    scan, errors, improvements = check_hygiene(root, baseline_path, base_ref=args.base_ref)
    if errors:
        for err in errors:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1

    msg = f"OK: checked {len(scan.files)} files and {len(scan.metrics)} hygiene metrics."
    if improvements:
        msg += (
            f" ({improvements} ceiling(s)/metric(s) improved; run "
            "'python3 scripts/check_hygiene.py --ratchet-down' to lock in gains.)"
        )
    print(msg)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
