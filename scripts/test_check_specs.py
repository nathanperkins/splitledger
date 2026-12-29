#!/usr/bin/env python3
"""Unit tests for scripts/check_specs.py."""

from __future__ import annotations

import contextlib
import io
import pathlib
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import check_specs  # noqa: E402


def write_text(path: pathlib.Path, content: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8")


class CheckSpecsTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)

    def run_cli(self, *args: str) -> tuple[int, str, str]:
        stdout = io.StringIO()
        stderr = io.StringIO()
        full_args = ["--root", str(self.root), *args]
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = check_specs.main(full_args)
        return code, stdout.getvalue(), stderr.getvalue()

    def seed_valid_feature(self) -> None:
        write_text(
            self.root / "specs" / "01_sample.feature",
            "@phase1 @api\n"
            "Feature: Sample\n"
            "  Scenario: Basic check\n"
            "    Given a valid state\n"
            "    Then it passes\n",
        )

    def test_fragment_anchors_valid_and_broken(self) -> None:
        self.seed_valid_feature()
        write_text(
            self.root / "README.md",
            "# Main Guide\n\n"
            "## 7.6 Data Visibility (`mcp_window`)\n\n"
            "## Duplicate Heading\n\n"
            "## Duplicate Heading\n\n"
            "```markdown\n"
            "## Fenced Only Heading\n"
            "```\n\n"
            "- [Window](#76-data-visibility-mcp_window)\n"
            "- [Dup 0](#duplicate-heading)\n"
            "- [Dup 1](#duplicate-heading-1)\n"
            "- [Other](./docs/other.md#sub-section)\n",
        )
        write_text(
            self.root / "docs" / "other.md",
            "# Other Doc\n\n"
            "## Sub-Section!\n\n"
            "Back to [Main](../README.md#duplicate-heading-1).\n",
        )

        code, out, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)
        self.assertEqual(err, "")
        self.assertIn("OK:", out)

        # Introduce broken same-file, fenced-only, duplicate-overflow, and cross-file anchors.
        write_text(
            self.root / "README.md",
            "# Main Guide\n\n"
            "## Duplicate Heading\n\n"
            "```markdown\n"
            "## Fenced Only Heading\n"
            "```\n\n"
            "- [Bad same](#missing-anchor)\n"
            "- [Fenced](#fenced-only-heading)\n"
            "- [Dup overflow](#duplicate-heading-1)\n"
            "- [Bad cross](./docs/other.md#nonexistent)\n"
            "- [Empty](#)\n",
        )
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("README.md:9: broken anchor link '#missing-anchor'", err)
        self.assertIn("README.md:10: broken anchor link '#fenced-only-heading'", err)
        self.assertIn("README.md:11: broken anchor link '#duplicate-heading-1'", err)
        self.assertIn("README.md:12: broken anchor link './docs/other.md#nonexistent'", err)
        self.assertIn("README.md:13: broken anchor link '#'", err)

    def test_root_and_deploy_markdown_scanning(self) -> None:
        self.seed_valid_feature()
        write_text(
            self.root / "AGENTS.md",
            "# Agents\n\nSee [Deploy](deploy/README.md#overview) and `/home/ignored/in/backticks`.\n",
        )
        write_text(
            self.root / "deploy" / "README.md",
            "# Deployment\n\n## Overview\n\nBack to [Agents](../AGENTS.md#agents).\n",
        )

        code, out, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)
        self.assertIn("2 Markdown files", out)

        # Break link in AGENTS.md and add forbidden local path in deploy/nested/runbook.md.
        write_text(
            self.root / "AGENTS.md",
            "# Agents\n\nBroken [Missing](deploy/missing.md).\n",
        )
        write_text(
            self.root / "deploy" / "nested" / "runbook.md",
            "# Runbook\n\nBad path /Users/alice/secret.txt\n",
        )
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("AGENTS.md:3: broken relative link 'deploy/missing.md'", err)
        self.assertIn("deploy/nested/runbook.md:3: forbidden local path reference", err)

    def test_gemini_skills_parity(self) -> None:
        self.seed_valid_feature()
        skill_content = (
            "---\n"
            "name: alpha-skill\n"
            "description: Alpha workflow.\n"
            "---\n\n"
            "# Alpha Skill\n\n"
            "Call `list_groups` then `add_expenses`.\n"
        )
        write_text(
            self.root / "docs" / "gemini-skills" / "alpha-skill" / "SKILL.md",
            skill_content,
        )
        guide_template = (
            "# Gemini Skills\n\n"
            "SplitLedger's `/mcp` server exposes **2 tools** across two OAuth scopes:\n\n"
            "| Scope | Tools |\n"
            "|---|---|\n"
            "| **`ledger:read` (1 tools)** | `list_groups` |\n"
            "| **`ledger:write` (1 tools)** | `add_expenses` |\n\n"
            "## 3. Setup\n\n"
            "| Skill | Canonical | Trigger |\n"
            "|---|---|---|\n"
            "| Alpha | [`alpha-skill/SKILL.md`](./gemini-skills/alpha-skill/SKILL.md) | `Run alpha` |\n\n"
            "## 4. Copy-Pasteable Skill Prompts\n\n"
            "### 4.1 Alpha\n\n"
            "Canonical file: [`docs/gemini-skills/alpha-skill/SKILL.md`](./gemini-skills/alpha-skill/SKILL.md)\n\n"
            "```markdown\n"
            "{prompt_body}\n"
            "```\n"
        )
        write_text(
            self.root / "docs" / "gemini-skills.md",
            guide_template.format(prompt_body="1. Call `list_groups`.\n2. Call `add_expenses`."),
        )

        code, out, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)
        self.assertIn("1 Gemini skills", out)

        # Prompt omits `add_expenses` that SKILL.md references -> parity mismatch.
        write_text(
            self.root / "docs" / "gemini-skills.md",
            guide_template.format(prompt_body="1. Call `list_groups`."),
        )
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("alpha-skill", err)
        self.assertIn("missing tool(s): add_expenses", err)

        # Restore prompt, break SKILL.md frontmatter name mismatch.
        write_text(
            self.root / "docs" / "gemini-skills.md",
            guide_template.format(prompt_body="1. Call `list_groups`.\n2. Call `add_expenses`."),
        )
        write_text(
            self.root / "docs" / "gemini-skills" / "alpha-skill" / "SKILL.md",
            skill_content.replace("name: alpha-skill", "name: wrong-name"),
        )
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("frontmatter name 'wrong-name' != directory 'alpha-skill'", err)

    def test_gherkin_tag_inheritance_and_conflicts(self) -> None:
        write_text(
            self.root / "specs" / "01_auth.feature",
            "@phase1\n"
            "Feature: Auth & Layout\n"
            "  @api\n"
            "  Scenario: API check\n"
            "    Given a user\n"
            "    Then ok\n\n"
            "  @ui @mobile\n"
            "  Scenario: Mobile layout check\n"
            "    Given a mobile viewport\n"
            "    Then no horizontal overflow\n",
        )
        write_text(
            self.root / "specs" / "02_scan.feature",
            "@phase3 @api @ui\n"
            "Feature: Scanning\n"
            "  @mobile\n"
            "  Scenario: Mobile receipt upload\n"
            "    Given a photo\n"
            "    Then parsed\n",
        )

        code, out, err = self.run_cli("--verbose")
        self.assertEqual(code, 0, msg=err)
        self.assertIn("OK: validated 3 Gherkin scenarios (2 @api, 1 @ui-only, 2 @mobile)", out)
        self.assertIn("specs/01_auth.feature: 2 scenarios (1 @api, 1 @ui-only, 1 @mobile)", out)

        # Conflicting phase tags, missing @api/@ui on @mobile-only, and tags on Background.
        write_text(
            self.root / "specs" / "03_bad.feature",
            "@phase1\n"
            "Feature: Bad tags\n"
            "  @api\n"
            "  Background:\n"
            "    Given setup\n\n"
            "  @mobile\n"
            "  Scenario: Orphan mobile\n"
            "    Given a tap\n"
            "    Then fail\n\n"
            "  @phase2 @api\n"
            "  Scenario: Phase conflict\n"
            "    Given a state\n"
            "    Then fail\n",
        )
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("tags cannot be applied to Background", err)
        self.assertIn("scenario has @mobile without @api or @ui", err)
        self.assertIn("scenario has conflicting phase tags: @phase1, @phase2", err)


if __name__ == "__main__":
    unittest.main()
