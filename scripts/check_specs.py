#!/usr/bin/env python3
"""Validate Gherkin BDD feature files, Markdown links/anchors, and Gemini skill parity."""

from __future__ import annotations

import argparse
from dataclasses import dataclass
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

SCENARIO_PREFIXES = ("Scenario:", "Example:", "Scenario Outline:", "Scenario Template:")

INLINE_CODE_RE = re.compile(r"`+[^`]*`+")
INLINE_CODE_CAPTURE_RE = re.compile(r"(`+)(.*?)\1")
MD_LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)]+)\)")
MD_LINK_TEXT_RE = re.compile(r"!?\[([^\]]*)\]\([^)]*\)")
HTML_TAG_RE = re.compile(r"<[^>]+>")
EMPHASIS_UNDERSCORE_RE = re.compile(r"(?<!\w)_+|_+(?!\w)")
HEADING_RE = re.compile(r"^ {0,3}#{1,6}[ \t]+(.+?)\s*$")
ATX_CLOSING_HASHES_RE = re.compile(r"\s+#+\s*$")
SLUG_STRIP_RE = re.compile(r"[^\w\s-]")
FORBIDDEN_PATH_RE = re.compile(r"(file://|/home/|/Users/|[A-Za-z]:\\)")
ESCAPED_PIPE_SPLIT_RE = re.compile(r"(?<!\\)\|")
PHASE_TAG_RE = re.compile(r"^@phase\d+$")
FRONTMATTER_RE = re.compile(r"\A---\r?\n(.*?)\r?\n---\r?\n", re.DOTALL)


@dataclass(frozen=True)
class GherkinAudit:
    scenarios: int
    api_scenarios: int
    ui_only_scenarios: int
    mobile_scenarios: int
    per_file: list[tuple[str, int, int, int, int]]
    errors: list[str]


def check_gherkin(specs_dir: pathlib.Path, root: pathlib.Path | None = None) -> GherkinAudit:
    errors: list[str] = []
    if not specs_dir.exists():
        return GherkinAudit(0, 0, 0, 0, [], ["No .feature files found under specs/"])

    base_root = (root or specs_dir.parent).resolve()
    feature_files = sorted(specs_dir.rglob("*.feature"))
    if not feature_files:
        return GherkinAudit(0, 0, 0, 0, [], ["No .feature files found under specs/"])

    total_scenarios = 0
    total_api = 0
    total_ui_only = 0
    total_mobile = 0
    per_file: list[tuple[str, int, int, int, int]] = []

    for fpath in feature_files:
        rel = fpath.resolve().relative_to(base_root).as_posix()
        lines = fpath.read_text(encoding="utf-8").splitlines()
        has_feature = False
        in_description = False
        docstring_delim: str | None = None
        table_cols: int | None = None
        scenarios = 0
        file_api = 0
        file_ui_only = 0
        file_mobile = 0
        feature_tags: list[str] = []
        rule_tags: list[str] = []
        pending_tags: list[str] = []
        pending_tag_lineno: int | None = None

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

            if s.startswith("@"):
                in_description = False
                table_cols = None
                if pending_tag_lineno is None:
                    pending_tag_lineno = lineno
                for tok in s.split():
                    if not tok.startswith("@") or len(tok) == 1:
                        errors.append(f"{rel}:{lineno}: invalid Gherkin tag {tok!r}")
                    else:
                        pending_tags.append(tok)
                continue

            if s.startswith("Feature:"):
                if has_feature:
                    errors.append(f"{rel}:{lineno}: duplicate Feature header")
                has_feature = True
                feature_tags = pending_tags
                rule_tags = []
                pending_tags = []
                pending_tag_lineno = None
                in_description = True
                table_cols = None
                continue

            if s.startswith("Rule:"):
                in_description = True
                rule_tags = pending_tags
                pending_tags = []
                pending_tag_lineno = None
                table_cols = None
                continue

            if s.startswith("Background:"):
                if pending_tags:
                    errors.append(
                        f"{rel}:{pending_tag_lineno}: tags cannot be applied to Background"
                    )
                    pending_tags = []
                    pending_tag_lineno = None
                in_description = False
                table_cols = None
                continue

            if s.startswith(SCENARIO_PREFIXES):
                in_description = False
                table_cols = None
                scenarios += 1
                effective_tags = set(feature_tags) | set(rule_tags) | set(pending_tags)
                has_api = "@api" in effective_tags
                has_ui = "@ui" in effective_tags
                has_mobile = "@mobile" in effective_tags

                if not has_api and not has_ui:
                    if has_mobile:
                        errors.append(
                            f"{rel}:{lineno}: scenario has @mobile without @api or @ui"
                        )
                    else:
                        errors.append(
                            f"{rel}:{lineno}: scenario has neither @api nor @ui tag (inherited or local)"
                        )

                phases = sorted(t for t in effective_tags if PHASE_TAG_RE.match(t))
                if len(phases) > 1:
                    errors.append(
                        f"{rel}:{lineno}: scenario has conflicting phase tags: {', '.join(phases)}"
                    )

                if has_api:
                    file_api += 1
                elif has_ui:
                    file_ui_only += 1
                if has_mobile:
                    file_mobile += 1

                pending_tags = []
                pending_tag_lineno = None
                continue

            if s.startswith(("Examples:", "Scenarios:")):
                in_description = False
                table_cols = None
                pending_tags = []
                pending_tag_lineno = None
                continue

            if in_description:
                if s.startswith(("Given ", "When ", "Then ")):
                    errors.append(f"{rel}:{lineno}: step found outside Scenario/Background: {s}")
                continue

            if pending_tags:
                errors.append(
                    f"{rel}:{pending_tag_lineno}: dangling Gherkin tags before {s!r}"
                )
                pending_tags = []
                pending_tag_lineno = None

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

        if pending_tags:
            errors.append(
                f"{rel}:{pending_tag_lineno}: trailing Gherkin tags with no target element"
            )
        if docstring_delim is not None:
            errors.append(f"{rel}: unclosed docstring block ({docstring_delim})")
        if not has_feature:
            errors.append(f"{rel}: missing Feature: header")
        if scenarios == 0:
            errors.append(f"{rel}: contains 0 scenarios")

        total_scenarios += scenarios
        total_api += file_api
        total_ui_only += file_ui_only
        total_mobile += file_mobile
        per_file.append((rel, scenarios, file_api, file_ui_only, file_mobile))

    return GherkinAudit(
        scenarios=total_scenarios,
        api_scenarios=total_api,
        ui_only_scenarios=total_ui_only,
        mobile_scenarios=total_mobile,
        per_file=per_file,
        errors=errors,
    )


def github_slug(heading_text: str) -> str:
    """Convert a Markdown ATX heading body into a GitHub-compatible anchor slug."""
    text = ATX_CLOSING_HASHES_RE.sub("", heading_text)
    text = MD_LINK_TEXT_RE.sub(r"\1", text)
    text = INLINE_CODE_CAPTURE_RE.sub(lambda m: m.group(2), text)
    text = HTML_TAG_RE.sub("", text)
    text = EMPHASIS_UNDERSCORE_RE.sub("", text)
    text = text.strip().lower()
    text = SLUG_STRIP_RE.sub("", text)
    return text.replace(" ", "-")


def extract_heading_anchors(text: str) -> set[str]:
    """Return GitHub-style heading anchor slugs for a Markdown document."""
    anchors: set[str] = set()
    lines = text.splitlines()
    idx = 0

    # Skip YAML frontmatter at top of file so '#' comments inside YAML aren't parsed as headings.
    if lines and lines[0].strip() == "---":
        for end_idx in range(1, len(lines)):
            if lines[end_idx].strip() == "---":
                idx = end_idx + 1
                break

    fence_char: str | None = None
    fence_len = 0
    for line in lines[idx:]:
        stripped = line.lstrip()
        if fence_char is not None:
            if stripped.startswith(fence_char * fence_len) and stripped.rstrip().strip(fence_char) == "":
                fence_char = None
            continue
        if stripped.startswith(("```", "~~~")):
            ch = stripped[0]
            n = len(stripped) - len(stripped.lstrip(ch))
            if n >= 3:
                fence_char = ch
                fence_len = n
                continue

        match = HEADING_RE.match(line)
        if not match:
            continue
        base = github_slug(match.group(1))
        if not base:
            continue
        slug = base
        suffix = 0
        while slug in anchors:
            suffix += 1
            slug = f"{base}-{suffix}"
        anchors.add(slug)

    return anchors


def collect_markdown_files(root: pathlib.Path) -> list[pathlib.Path]:
    resolved_root = root.resolve()
    seen: set[pathlib.Path] = set()
    md_files: list[pathlib.Path] = []

    for candidate in sorted(resolved_root.glob("*.md")):
        resolved = candidate.resolve()
        if resolved not in seen and resolved.is_file():
            seen.add(resolved)
            md_files.append(resolved)

    for sub in ("docs", "specs", "deploy"):
        sub_dir = resolved_root / sub
        if sub_dir.is_dir():
            for candidate in sorted(sub_dir.rglob("*.md")):
                resolved = candidate.resolve()
                if resolved not in seen and resolved.is_file():
                    seen.add(resolved)
                    md_files.append(resolved)

    return md_files


def check_markdown(root: pathlib.Path) -> tuple[int, list[str]]:
    resolved_root = root.resolve()
    errors: list[str] = []
    md_files = collect_markdown_files(resolved_root)
    anchors_cache: dict[pathlib.Path, set[str]] = {}

    def get_anchors(md_path: pathlib.Path) -> set[str]:
        cached = anchors_cache.get(md_path)
        if cached is None:
            cached = extract_heading_anchors(md_path.read_text(encoding="utf-8"))
            anchors_cache[md_path] = cached
        return cached

    for md in md_files:
        rel = md.relative_to(resolved_root).as_posix()
        fence_char: str | None = None
        fence_len = 0
        for lineno, line in enumerate(md.read_text(encoding="utf-8").splitlines(), 1):
            stripped = line.lstrip()
            if fence_char is not None:
                if stripped.startswith(fence_char * fence_len) and stripped.rstrip().strip(fence_char) == "":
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

                if target.startswith(("http://", "https://", "mailto:")):
                    continue
                if "\\" in target:
                    errors.append(f"{rel}:{lineno}: backslash in relative link {target!r}")
                    continue

                if target.startswith("#"):
                    fragment = unquote(target[1:])
                    if not fragment or fragment not in get_anchors(md):
                        errors.append(f"{rel}:{lineno}: broken anchor link {target!r}")
                    continue

                path_and_query, has_hash, frag_raw = target.partition("#")
                path_part = unquote(path_and_query.split("?", 1)[0])
                fragment = unquote(frag_raw) if has_hash else None
                if not path_part:
                    continue

                if path_part.startswith("/"):
                    resolved = (resolved_root / path_part.lstrip("/")).resolve()
                else:
                    resolved = (md.parent / path_part).resolve()

                if not resolved.is_relative_to(resolved_root):
                    errors.append(f"{rel}:{lineno}: relative link escapes repo root: {target!r}")
                    continue
                if not resolved.exists():
                    errors.append(f"{rel}:{lineno}: broken relative link {target!r}")
                    continue

                if fragment is not None:
                    if resolved.is_dir():
                        errors.append(
                            f"{rel}:{lineno}: broken anchor link {target!r} (target is a directory)"
                        )
                    elif resolved.suffix.lower() == ".md":
                        if not fragment or fragment not in get_anchors(resolved):
                            errors.append(f"{rel}:{lineno}: broken anchor link {target!r}")

        if fence_char is not None:
            errors.append(f"{rel}: unclosed fenced code block")

    return len(md_files), errors


def _parse_frontmatter(text: str) -> dict[str, str] | None:
    match = FRONTMATTER_RE.match(text)
    if not match:
        return None
    fields: dict[str, str] = {}
    for raw_line in match.group(1).splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#") or ":" not in line:
            continue
        key, value = line.split(":", 1)
        fields[key.strip()] = value.strip().strip("\"'")
    return fields


def check_gemini_skills(root: pathlib.Path) -> tuple[int, list[str]]:
    resolved_root = root.resolve()
    skills_dir = resolved_root / "docs" / "gemini-skills"
    guide_path = resolved_root / "docs" / "gemini-skills.md"

    if not skills_dir.exists() and not guide_path.exists():
        return 0, []
    if not skills_dir.is_dir():
        return 0, ["docs/gemini-skills.md exists without docs/gemini-skills/ directory"]
    if not guide_path.is_file():
        return 0, ["docs/gemini-skills/ directory exists without docs/gemini-skills.md"]

    errors: list[str] = []
    skill_dirs = sorted(p for p in skills_dir.iterdir() if p.is_dir())
    if not skill_dirs:
        return 0, ["docs/gemini-skills/ contains no skill subdirectories"]

    skill_texts: dict[str, str] = {}
    for sdir in skill_dirs:
        slug = sdir.name
        skill_file = sdir / "SKILL.md"
        if not skill_file.is_file():
            errors.append(f"docs/gemini-skills/{slug}: missing SKILL.md")
            continue
        text = skill_file.read_text(encoding="utf-8")
        fm = _parse_frontmatter(text)
        if fm is None:
            errors.append(f"docs/gemini-skills/{slug}/SKILL.md: missing YAML frontmatter")
        else:
            if fm.get("name") != slug:
                errors.append(
                    f"docs/gemini-skills/{slug}/SKILL.md: frontmatter name {fm.get('name')!r} != directory {slug!r}"
                )
            if not fm.get("description"):
                errors.append(
                    f"docs/gemini-skills/{slug}/SKILL.md: missing frontmatter description"
                )
        skill_texts[slug] = text

    guide_text = guide_path.read_text(encoding="utf-8")

    # 1. Extract and validate MCP tool inventory in Section 1.
    read_match = re.search(r"\*\*`ledger:read` \((\d+) tools\)\*\*\s*\|\s*([^\n|]+)", guide_text)
    write_match = re.search(r"\*\*`ledger:write` \((\d+) tools\)\*\*\s*\|\s*([^\n|]+)", guide_text)
    if not read_match or not write_match:
        errors.append("docs/gemini-skills.md: missing ledger:read/ledger:write tool inventory table")
        return len(skill_dirs), errors

    declared_read = int(read_match.group(1))
    declared_write = int(write_match.group(1))
    read_tools = set(re.findall(r"`([a-z][a-z0-9_]*)`", read_match.group(2).split("*(")[0]))
    write_tools = set(re.findall(r"`([a-z][a-z0-9_]*)`", write_match.group(2).split("*(")[0]))
    if len(read_tools) != declared_read:
        errors.append(
            f"docs/gemini-skills.md: ledger:read declares {declared_read} tools but lists {len(read_tools)}"
        )
    if len(write_tools) != declared_write:
        errors.append(
            f"docs/gemini-skills.md: ledger:write declares {declared_write} tools but lists {len(write_tools)}"
        )
    total_match = re.search(r"exposes \*\*(\d+) tools\*\*", guide_text)
    if total_match and int(total_match.group(1)) != declared_read + declared_write:
        errors.append(
            f"docs/gemini-skills.md: total tools header ({total_match.group(1)}) != {declared_read} + {declared_write}"
        )
    known_tools = read_tools | write_tools

    # 2. Validate Section 3 table covers the exact set of SKILL.md directories.
    sec3_match = re.search(r"^## 3\..*?(?=^## |\Z)", guide_text, re.MULTILINE | re.DOTALL)
    if not sec3_match:
        errors.append("docs/gemini-skills.md: missing Section 3 setup table")
    else:
        sec3_slugs = re.findall(r"\(\./gemini-skills/([^/]+)/SKILL\.md\)", sec3_match.group(0))
        if len(sec3_slugs) != len(set(sec3_slugs)):
            errors.append("docs/gemini-skills.md: duplicate SKILL.md links in Section 3 table")
        missing_sec3 = sorted(set(skill_texts) - set(sec3_slugs))
        extra_sec3 = sorted(set(sec3_slugs) - set(skill_texts))
        if missing_sec3:
            errors.append(
                f"docs/gemini-skills.md: Section 3 table missing skills: {', '.join(missing_sec3)}"
            )
        if extra_sec3:
            errors.append(
                f"docs/gemini-skills.md: Section 3 table references unknown skills: {', '.join(extra_sec3)}"
            )

    # 3. Validate Section 4 subsections + inline copy-pasteable prompts vs canonical SKILL.md.
    sec4_match = re.search(r"^## 4\..*?(?=^## |\Z)", guide_text, re.MULTILINE | re.DOTALL)
    if not sec4_match:
        errors.append("docs/gemini-skills.md: missing Section 4 copy-pasteable prompts")
        return len(skill_dirs), errors

    subsections = re.split(r"(?=^### 4\.\d+\s+)", sec4_match.group(0), flags=re.MULTILINE)
    sub_blocks = [s for s in subsections if s.startswith("### 4.")]
    sec4_slugs: list[str] = []

    for block in sub_blocks:
        heading_line = block.splitlines()[0]
        canon_match = re.search(
            r"Canonical file:\s*\[[^\]]+\]\(\./gemini-skills/([^/]+)/SKILL\.md\)",
            block,
        )
        if not canon_match:
            errors.append(
                f"docs/gemini-skills.md: subsection {heading_line!r} missing Canonical file link"
            )
            continue
        slug = canon_match.group(1)
        sec4_slugs.append(slug)

        fence_match = re.search(r"```(?:markdown|md)\n(.*?)\n```", block, re.DOTALL)
        if not fence_match:
            errors.append(
                f"docs/gemini-skills.md: subsection {heading_line!r} ({slug}) missing markdown prompt block"
            )
            continue
        prompt_text = fence_match.group(1)
        if slug not in skill_texts:
            continue

        skill_tools = {
            tok for tok in re.findall(r"`([^`]+)`", skill_texts[slug]) if tok in known_tools
        }
        prompt_tools = {
            tok for tok in re.findall(r"`([^`]+)`", prompt_text) if tok in known_tools
        }
        only_in_skill = sorted(skill_tools - prompt_tools)
        only_in_prompt = sorted(prompt_tools - skill_tools)
        if only_in_skill:
            errors.append(
                f"docs/gemini-skills.md ({slug}): prompt out of sync with SKILL.md — missing tool(s): {', '.join(only_in_skill)}"
            )
        if only_in_prompt:
            errors.append(
                f"docs/gemini-skills/{slug}/SKILL.md: out of sync with docs/gemini-skills.md — missing tool(s): {', '.join(only_in_prompt)}"
            )

    if len(sec4_slugs) != len(set(sec4_slugs)):
        errors.append("docs/gemini-skills.md: duplicate skill subsections in Section 4")
    missing_sec4 = sorted(set(skill_texts) - set(sec4_slugs))
    extra_sec4 = sorted(set(sec4_slugs) - set(skill_texts))
    if missing_sec4:
        errors.append(
            f"docs/gemini-skills.md: Section 4 missing skills: {', '.join(missing_sec4)}"
        )
    if extra_sec4:
        errors.append(
            f"docs/gemini-skills.md: Section 4 references unknown skills: {', '.join(extra_sec4)}"
        )

    return len(skill_dirs), errors


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="Validate Gherkin specs, Markdown links/anchors, and Gemini skill parity."
    )
    parser.add_argument(
        "--root",
        type=pathlib.Path,
        default=ROOT,
        help="Repository root directory (defaults to parent of scripts/)",
    )
    parser.add_argument(
        "--verbose",
        "-v",
        action="store_true",
        help="Print per-feature Gherkin tag audit breakdown",
    )
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    root = args.root.resolve()

    audit = check_gherkin(root / "specs", root=root)
    md_count, md_errors = check_markdown(root)
    skill_count, skill_errors = check_gemini_skills(root)
    all_errors = audit.errors + md_errors + skill_errors

    if all_errors:
        for err in all_errors:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1

    if args.verbose:
        for rel, total, api, ui_only, mobile in audit.per_file:
            print(
                f"  {rel}: {total} scenarios ({api} @api, {ui_only} @ui-only, {mobile} @mobile)"
            )

    summary = (
        f"OK: validated {audit.scenarios} Gherkin scenarios "
        f"({audit.api_scenarios} @api, {audit.ui_only_scenarios} @ui-only, {audit.mobile_scenarios} @mobile)"
    )
    if skill_count > 0:
        summary += f", {md_count} Markdown files, and {skill_count} Gemini skills"
    else:
        summary += f" and {md_count} Markdown files"
    print(f"{summary}.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
