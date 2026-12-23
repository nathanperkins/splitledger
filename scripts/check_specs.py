#!/usr/bin/env python3
"""Validate Gherkin BDD feature files and Markdown documentation links."""

from __future__ import annotations

import pathlib
import re
import sys
from urllib.parse import unquote

ROOT = pathlib.Path(__file__).resolve().parent.parent

VALID_GHERKIN_PREFIXES = (
    "@",
    "#",
    "Feature:",
    "Rule:",
    "Background:",
    "Scenario:",
    "Example:",
    "Scenario Outline:",
    "Scenario Template:",
    "Examples:",
    "Scenarios:",
    "Given ",
    "When ",
    "Then ",
    "And ",
    "But ",
    "* ",
    "|",
    '"""',
    "```",
)

INLINE_CODE_RE = re.compile(r"`+[^`]*`+")
MD_LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)]+)\)")
FORBIDDEN_PATH_RE = re.compile(r"(file://|/home/|/Users/|[A-Za-z]:\\)")
ESCAPED_PIPE_SPLIT_RE = re.compile(r"(?<!\\)\|")


def check_gherkin(specs_dir: pathlib.Path) -> tuple[int, list[str]]:
    errors: list[str] = []
    feature_files = sorted(specs_dir.rglob("*.feature"))
    if not feature_files:
        return 0, ["No .feature files found under specs/"]

    total_scenarios = 0
    for fpath in feature_files:
        rel = fpath.relative_to(ROOT)
        lines = fpath.read_text(encoding="utf-8").splitlines()
        has_feature = False
        in_description = False
        docstring_delim: str | None = None
        table_cols: int | None = None
        scenarios = 0

        for lineno, raw in enumerate(lines, 1):
            s = raw.strip()
            if docstring_delim is not None:
                if s.startswith(docstring_delim):
                    docstring_delim = None
                continue
            if s.startswith('"""') or s.startswith("```"):
                docstring_delim = s[:3]
                table_cols = None
                continue
            if not s or s.startswith("#"):
                table_cols = None
                continue

            if s.startswith("Feature:"):
                if has_feature:
                    errors.append(f"{rel}:{lineno}: duplicate Feature header")
                has_feature = True
                in_description = True
                table_cols = None
                continue

            if s.startswith(
                (
                    "Background:",
                    "Rule:",
                    "Scenario:",
                    "Example:",
                    "Scenario Outline:",
                    "Scenario Template:",
                    "@",
                )
            ):
                in_description = False
                table_cols = None
                if s.startswith(("Scenario:", "Example:", "Scenario Outline:", "Scenario Template:")):
                    scenarios += 1
                continue

            if in_description:
                if s.startswith(("Given ", "When ", "Then ")):
                    errors.append(f"{rel}:{lineno}: step found outside Scenario/Background: {s}")
                continue

            if not s.startswith(VALID_GHERKIN_PREFIXES):
                errors.append(f"{rel}:{lineno}: unexpected Gherkin line: {s}")
                table_cols = None
                continue

            if s.startswith("|"):
                if not s.endswith("|") or s.endswith(r"\|"):
                    errors.append(f"{rel}:{lineno}: table row must end with unescaped '|'")
                cols = len(ESCAPED_PIPE_SPLIT_RE.split(s)) - 2
                if table_cols is None:
                    table_cols = cols
                elif cols != table_cols:
                    errors.append(
                        f"{rel}:{lineno}: table row has {cols} column(s), expected {table_cols}"
                    )
            else:
                table_cols = None

        if docstring_delim is not None:
            errors.append(f"{rel}: unclosed docstring block ({docstring_delim})")
        if not has_feature:
            errors.append(f"{rel}: missing Feature: header")
        if scenarios == 0:
            errors.append(f"{rel}: contains 0 scenarios")
        total_scenarios += scenarios

    return total_scenarios, errors


def check_markdown(root: pathlib.Path) -> tuple[int, list[str]]:
    errors: list[str] = []
    md_files: list[pathlib.Path] = []
    readme = root / "README.md"
    if readme.exists():
        md_files.append(readme)
    for sub in ("docs", "specs"):
        sub_dir = root / sub
        if sub_dir.exists():
            md_files.extend(sorted(sub_dir.rglob("*.md")))

    for md in md_files:
        rel = md.relative_to(ROOT)
        fence_char: str | None = None
        fence_len = 0
        for lineno, line in enumerate(md.read_text(encoding="utf-8").splitlines(), 1):
            stripped = line.lstrip()
            if fence_char is not None:
                if stripped.startswith(fence_char * fence_len) and stripped.strip(fence_char) == "":
                    fence_char = None
                continue
            if stripped.startswith(("```", "~~~")):
                ch = stripped[0]
                n = len(stripped) - len(stripped.lstrip(ch))
                if n >= 3:
                    fence_char = ch
                    fence_len = n
                    continue

            prose = INLINE_CODE_RE.sub("", line)
            if FORBIDDEN_PATH_RE.search(prose):
                errors.append(f"{rel}:{lineno}: forbidden local path reference in {line.strip()!r}")

            for raw_target in MD_LINK_RE.findall(prose):
                cleaned = raw_target.strip()
                if not cleaned:
                    errors.append(f"{rel}:{lineno}: empty markdown link target")
                    continue
                if cleaned.startswith("<") and ">" in cleaned:
                    target = cleaned[1 : cleaned.index(">")]
                else:
                    parts = cleaned.split()
                    if not parts:
                        continue
                    target = parts[0]

                if target.startswith(("http://", "https://", "mailto:", "#")):
                    continue
                if "\\" in target:
                    errors.append(f"{rel}:{lineno}: backslash in relative link {target!r}")
                    continue

                path_part = unquote(target.split("#", 1)[0].split("?", 1)[0])
                if not path_part:
                    continue

                if path_part.startswith("/"):
                    resolved = (ROOT / path_part.lstrip("/")).resolve()
                else:
                    resolved = (md.parent / path_part).resolve()

                if not resolved.is_relative_to(ROOT):
                    errors.append(f"{rel}:{lineno}: relative link escapes repo root: {target!r}")
                    continue
                if not resolved.exists():
                    errors.append(f"{rel}:{lineno}: broken relative link {target!r}")

        if fence_char is not None:
            errors.append(f"{rel}: unclosed fenced code block")

    return len(md_files), errors


def main() -> int:
    scenarios, gherkin_errors = check_gherkin(ROOT / "specs")
    md_count, md_errors = check_markdown(ROOT)
    all_errors = gherkin_errors + md_errors

    if all_errors:
        for err in all_errors:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1

    print(f"OK: validated {scenarios} Gherkin scenarios and {md_count} Markdown files.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
