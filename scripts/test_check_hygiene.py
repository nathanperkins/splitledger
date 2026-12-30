#!/usr/bin/env python3
"""Unit tests for scripts/check_hygiene.py."""

from __future__ import annotations

import contextlib
import io
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import check_hygiene  # noqa: E402


def write_lines(path: pathlib.Path, count: int, line_text: str = "// line") -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    if count <= 0:
        path.write_text("", encoding="utf-8")
        return
    path.write_text("\n".join([line_text] * count) + "\n", encoding="utf-8")


class CheckHygieneTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)
        self.baseline = self.root / "scripts" / "hygiene_baseline.json"

    def run_cli(self, *args: str) -> tuple[int, str, str]:
        stdout = io.StringIO()
        stderr = io.StringIO()
        full_args = ["--root", str(self.root), "--baseline", str(self.baseline), *args]
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = check_hygiene.main(full_args)
        return code, stdout.getvalue(), stderr.getvalue()

    def seed_sample_repo(self) -> None:
        # Compliant files across all categories.
        write_lines(self.root / "internal" / "api" / "small.go", 100, "package api")
        write_lines(self.root / "internal" / "api" / "small_test.go", 120, "package api")
        write_lines(self.root / "web" / "src" / "components" / "Button.tsx", 80, "export const B = 1;")
        write_lines(self.root / "web" / "src" / "styles" / "app.css", 90, "body {}")
        write_lines(self.root / "e2e" / "test_smoke.py", 50, "pass")

        # Grandfathered oversized file.
        write_lines(self.root / "internal" / "api" / "legacy.go", 950, "package api")

        # Generated / vendor files exceeding caps must be excluded.
        write_lines(self.root / "internal" / "db" / "sqlc" / "big.sql.go", 5000, "package sqlc")
        write_lines(self.root / "web" / "src" / "api" / "schema.d.ts", 5000, "export type X = string;")
        write_lines(self.root / "web" / "node_modules" / "pkg" / "index.ts", 5000, "export {};")
        write_lines(self.root / "web" / "dist" / "assets" / "app.css", 5000, "body {}")
        write_lines(self.root / ".git" / "hooks.go", 5000, "package git")
        write_lines(self.root / "vendor" / "example.com" / "big.go", 5000, "package vendorpkg")

    def test_passing_baseline(self) -> None:
        self.seed_sample_repo()
        code, out, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        self.assertIn("1 grandfathered file(s)", out)

        code, out, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)
        self.assertEqual(err, "")
        self.assertIn("OK:", out)

        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        self.assertEqual(data["file_line_ceilings"], {"internal/api/legacy.go": 950})
        self.assertEqual(data["metrics"]["internal_api_prod_files"], 2)
        self.assertEqual(data["metrics"]["internal_api_prod_lines"], 1050)
        self.assertEqual(data["metrics"]["web_components_flat_files"], 1)

    def test_fails_on_new_oversized_file(self) -> None:
        self.seed_sample_repo()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        # Add new unbaselined files exceeding each category default cap.
        write_lines(self.root / "internal" / "ledger" / "too_big.go", 801, "package ledger")
        write_lines(self.root / "internal" / "ledger" / "too_big_test.go", 1001, "package ledger")
        write_lines(self.root / "web" / "src" / "lib" / "huge.ts", 801, "export const x = 1;")
        write_lines(self.root / "web" / "src" / "styles" / "huge.css", 1001, "a {}")
        write_lines(self.root / "e2e" / "test_huge.py", 601, "pass")

        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        for path in (
            "internal/ledger/too_big.go",
            "internal/ledger/too_big_test.go",
            "web/src/lib/huge.ts",
            "web/src/styles/huge.css",
            "e2e/test_huge.py",
        ):
            self.assertIn(path, err)
        self.assertIn("Split this file", err)
        self.assertIn("hygiene_baseline.json", err)

    def test_fails_on_grandfathered_file_growing_by_one_line(self) -> None:
        self.seed_sample_repo()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        # Grow grandfathered file from 950 -> 951 lines (1 line over ceiling).
        write_lines(self.root / "internal" / "api" / "legacy.go", 951, "package api")

        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("internal/api/legacy.go: 951 lines exceeds baselined ceiling of 950 (+1 lines", err)
        self.assertIn("Metric 'internal_api_prod_lines' regressed: 1051 > baseline 1050 (+1)", err)

    def test_fails_on_aggregate_metric_regression(self) -> None:
        self.seed_sample_repo()
        (self.root / "internal" / "api" / "small.go").write_text(
            "package api\nfunc f() {\n  _ = db.ExecContext(ctx, q)\n}\n",
            encoding="utf-8",
        )
        (self.root / "e2e" / "test_smoke.py").write_text(
            "page.wait_for_timeout(100)\n",
            encoding="utf-8",
        )
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        # Regress every aggregate metric.
        (self.root / "internal" / "api" / "small.go").write_text(
            "package api\n"
            "func f() {\n"
            "  _ = db.ExecContext(ctx, q)\n"
            "  _ = db.QueryRow(q2)\n"
            "  if errors.As(err, &statusErr) {}\n"
            "}\n",
            encoding="utf-8",
        )
        write_lines(self.root / "internal" / "api" / "extra.go", 10, "package api")
        write_lines(self.root / "web" / "src" / "components" / "Card.tsx", 20, "export const C = 1;")
        (self.root / "e2e" / "test_smoke.py").write_text(
            "page.wait_for_timeout(100)\npage.wait_for_timeout(200)\n",
            encoding="utf-8",
        )

        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        for metric in (
            "internal_api_prod_files",
            "internal_api_prod_lines",
            "web_components_flat_files",
            "internal_api_raw_sql_calls",
            "internal_api_status_err_blocks",
            "e2e_wait_for_timeout_calls",
        ):
            self.assertIn(f"Metric '{metric}' regressed", err)

    def test_ratchet_down_only_lowers_never_raises(self) -> None:
        self.seed_sample_repo()
        write_lines(self.root / "internal" / "api" / "big_a.go", 900, "package api")
        write_lines(self.root / "internal" / "api" / "big_b.go", 900, "package api")
        (self.root / "internal" / "api" / "small.go").write_text(
            "package api\n"
            "_ = db.Exec(q)\n"
            "_ = db.Query(q)\n"
            "if errors.As(err, &statusErr) {}\n",
            encoding="utf-8",
        )
        (self.root / "e2e" / "test_smoke.py").write_text(
            "page.wait_for_timeout(50)\n",
            encoding="utf-8",
        )

        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        # Improve legacy.go below default cap (950 -> 700), improve big_a (900 -> 850),
        # remove raw SQL calls (2 -> 0) and wait_for_timeout (1 -> 0).
        # At the same time, regress big_b (900 -> 920), add an unbaselined oversized file,
        # and regress statusErr (1 -> 2).
        write_lines(self.root / "internal" / "api" / "legacy.go", 700, "package api")
        write_lines(self.root / "internal" / "api" / "big_a.go", 850, "package api")
        write_lines(self.root / "internal" / "api" / "big_b.go", 920, "package api")
        write_lines(self.root / "internal" / "ledger" / "unbaselined.go", 810, "package ledger")
        (self.root / "internal" / "api" / "small.go").write_text(
            "package api\n"
            "if errors.As(err, &statusErr) {}\n"
            "if errors.As(err, &statusErr) {}\n",
            encoding="utf-8",
        )
        (self.root / "e2e" / "test_smoke.py").write_text("pass\n", encoding="utf-8")

        code, out, err = self.run_cli("--ratchet-down")
        self.assertEqual(code, 0, msg=err)
        self.assertIn("Ratcheted down", out)

        # Baseline ceilings were ONLY lowered, NEVER raised, and new oversized files were NOT added.
        updated = json.loads(self.baseline.read_text(encoding="utf-8"))
        self.assertNotIn("internal/api/legacy.go", updated["file_line_ceilings"])
        self.assertNotIn("internal/ledger/unbaselined.go", updated["file_line_ceilings"])
        self.assertEqual(updated["file_line_ceilings"]["internal/api/big_a.go"], 850)
        self.assertEqual(updated["file_line_ceilings"]["internal/api/big_b.go"], 900)
        self.assertEqual(updated["metrics"]["internal_api_raw_sql_calls"], 0)
        self.assertEqual(updated["metrics"]["e2e_wait_for_timeout_calls"], 0)
        self.assertEqual(updated["metrics"]["internal_api_status_err_blocks"], 1)

        # Regressions must still fail default check mode.
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("internal/api/big_b.go", err)
        self.assertIn("internal/ledger/unbaselined.go", err)
        self.assertIn("internal_api_status_err_blocks", err)

        # Fix the regressions so the ratcheted baseline now passes cleanly.
        write_lines(self.root / "internal" / "api" / "big_b.go", 900, "package api")
        (self.root / "internal" / "ledger" / "unbaselined.go").unlink()
        (self.root / "internal" / "api" / "small.go").write_text(
            "package api\n"
            "if errors.As(err, &statusErr) {}\n",
            encoding="utf-8",
        )
        code, out, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)
        self.assertIn("OK:", out)

    def test_url_query_ignored_and_non_err_status_err_matched(self) -> None:
        self.seed_sample_repo()
        (self.root / "internal" / "api" / "small.go").write_text(
            "package api\n"
            "func f(r *http.Request) {\n"
            "  _ = r.URL.Query()\n"
            "  _ = r.URL.Query( )\n"
            "  _ = redirectURL.Query()\n"
            "  _ = u.Query()\n"
            "  _ = db.Query(q)\n"
            "  _ = db.QueryRowContext(ctx, q)\n"
            '  _, _ = conn.ExecContext(ctx, "BEGIN IMMEDIATE")\n'
            "  if errors.As(readErr, &statusErr) {}\n"
            "}\n",
            encoding="utf-8",
        )
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        self.assertEqual(data["metrics"]["internal_api_raw_sql_calls"], 3)
        self.assertEqual(data["metrics"]["internal_api_status_err_blocks"], 1)

    def test_reason_entries_parsed_preserved_and_malformed_rejected(self) -> None:
        self.seed_sample_repo()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        data["file_line_ceilings"]["internal/api/legacy.go"] = {
            "limit": 950,
            "reason": "Temporary split in progress",
        }
        data["metrics"]["internal_api_prod_files"] = {
            "limit": 2,
            "reason": "Extracting handler subpackage",
        }
        self.baseline.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")

        # Passing check with reason dicts.
        code, _, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)

        # Exceeding ceiling with reason dict fails.
        write_lines(self.root / "internal" / "api" / "legacy.go", 951, "package api")
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("internal/api/legacy.go: 951 lines exceeds baselined ceiling of 950", err)

        # --update preserves reason strings.
        write_lines(self.root / "internal" / "api" / "legacy.go", 940, "package api")
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        after_update = json.loads(self.baseline.read_text(encoding="utf-8"))
        self.assertEqual(
            after_update["file_line_ceilings"]["internal/api/legacy.go"],
            {"limit": 940, "reason": "Temporary split in progress"},
        )
        self.assertEqual(
            after_update["metrics"]["internal_api_prod_files"],
            {"limit": 2, "reason": "Extracting handler subpackage"},
        )

        # --ratchet-down preserves reason strings while lowering limit.
        write_lines(self.root / "internal" / "api" / "legacy.go", 920, "package api")
        code, _, err = self.run_cli("--ratchet-down")
        self.assertEqual(code, 0, msg=err)
        after_ratchet = json.loads(self.baseline.read_text(encoding="utf-8"))
        self.assertEqual(
            after_ratchet["file_line_ceilings"]["internal/api/legacy.go"],
            {"limit": 920, "reason": "Temporary split in progress"},
        )

        # Reject bool and malformed entries.
        for bad_entry in (True, {"limit": True, "reason": "bool"}, {"reason": "missing limit"}, "920"):
            bad = json.loads(self.baseline.read_text(encoding="utf-8"))
            bad["file_line_ceilings"]["internal/api/legacy.go"] = bad_entry
            self.baseline.write_text(json.dumps(bad, indent=2) + "\n", encoding="utf-8")
            code, _, err = self.run_cli()
            self.assertEqual(code, 1)
            self.assertIn("Invalid baseline entry", err)

    def test_deleted_grandfathered_file_passes_and_pruned_on_ratchet_down(self) -> None:
        self.seed_sample_repo()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        (self.root / "internal" / "api" / "legacy.go").unlink()

        # Check passes and hints that a ceiling can be ratcheted down.
        code, out, err = self.run_cli()
        self.assertEqual(code, 0, msg=err)
        self.assertIn("ratchet-down", out)

        # --ratchet-down removes stale deleted ceiling and lowers prod file/line metrics.
        code, _, err = self.run_cli("--ratchet-down")
        self.assertEqual(code, 0, msg=err)
        updated = json.loads(self.baseline.read_text(encoding="utf-8"))
        self.assertNotIn("internal/api/legacy.go", updated["file_line_ceilings"])
        self.assertEqual(updated["metrics"]["internal_api_prod_files"], 1)
        self.assertEqual(updated["metrics"]["internal_api_prod_lines"], 100)

    def test_missing_or_malformed_baseline_returns_exit_one(self) -> None:
        self.seed_sample_repo()

        # Missing baseline in check mode and --ratchet-down mode.
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("Baseline file missing", err)

        code, _, err = self.run_cli("--ratchet-down")
        self.assertEqual(code, 1)
        self.assertIn("Baseline not found", err)

        # Malformed JSON.
        self.baseline.parent.mkdir(parents=True, exist_ok=True)
        self.baseline.write_text("{not valid json", encoding="utf-8")
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("Failed to load baseline", err)

        # Wrong top-level JSON type.
        self.baseline.write_text("[]", encoding="utf-8")
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("must contain a JSON object", err)

        # Missing required sections.
        self.baseline.write_text('{"schema_version": 1}', encoding="utf-8")
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        self.assertIn("Malformed baseline", err)

    def _git(self, *args: str) -> None:
        proc = subprocess.run(
            ["git", "-C", str(self.root), *args],
            capture_output=True,
            text=True,
            check=False,
        )
        if proc.returncode != 0:
            raise AssertionError(f"git {' '.join(args)} failed: {proc.stderr or proc.stdout}")

    def _init_git_repo_with_commit(self) -> None:
        self._git("init")
        self._git("config", "user.email", "test@example.com")
        self._git("config", "user.name", "Test User")
        self._git("add", ".")
        self._git("commit", "-m", "base")

    def test_base_ref_blocks_raising_frozen_ceiling_even_with_reason(self) -> None:
        self.seed_sample_repo()
        write_lines(self.root / "internal" / "api" / "monolith.go", 1200, "package api")
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        self._init_git_repo_with_commit()

        # Grow monolith and attempt to raise its ceiling with a reason dict.
        write_lines(self.root / "internal" / "api" / "monolith.go", 1205, "package api")
        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        data["file_line_ceilings"]["internal/api/monolith.go"] = {
            "limit": 1205,
            "reason": "Just a few more lines",
        }
        data["metrics"]["internal_api_prod_lines"] += 5
        self.baseline.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")

        code, _, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 1)
        self.assertIn("internal/api/monolith.go", err)
        self.assertIn("cannot raise", err)
        self.assertIn("1200 to 1205", err)
        self.assertIn("split", err.lower())

    def test_base_ref_blocks_adding_new_frozen_ceiling(self) -> None:
        self.seed_sample_repo()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        self._init_git_repo_with_commit()

        write_lines(self.root / "internal" / "api" / "brand_new.go", 1000, "package api")
        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        data["file_line_ceilings"]["internal/api/brand_new.go"] = 1000
        data["metrics"]["internal_api_prod_files"] += 1
        data["metrics"]["internal_api_prod_lines"] += 1000
        self.baseline.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")

        code, _, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 1)
        self.assertIn("internal/api/brand_new.go", err)
        self.assertIn("cannot add new", err)
        self.assertIn("1000 lines", err)
        self.assertIn("split", err.lower())

    def test_base_ref_blocks_crossing_freeze_threshold_from_below(self) -> None:
        self.seed_sample_repo()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        self._init_git_repo_with_commit()

        write_lines(self.root / "internal" / "api" / "legacy.go", 1005, "package api")
        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        data["file_line_ceilings"]["internal/api/legacy.go"] = 1005
        data["metrics"]["internal_api_prod_lines"] += 55
        self.baseline.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")

        code, _, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 1)
        self.assertIn("internal/api/legacy.go", err)
        self.assertIn("950 to 1005", err)
        self.assertIn("hard freeze threshold", err)

    def test_base_ref_allows_lowering_or_removing_frozen_ceiling(self) -> None:
        self.seed_sample_repo()
        write_lines(self.root / "internal" / "api" / "monolith_a.go", 1300, "package api")
        write_lines(self.root / "internal" / "api" / "monolith_b.go", 1100, "package api")
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        self._init_git_repo_with_commit()

        # Lower monolith_a (1300 -> 1150) and remove monolith_b (1100 -> 600).
        write_lines(self.root / "internal" / "api" / "monolith_a.go", 1150, "package api")
        write_lines(self.root / "internal" / "api" / "monolith_b.go", 600, "package api")
        code, _, err = self.run_cli("--ratchet-down")
        self.assertEqual(code, 0, msg=err)

        code, out, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 0, msg=err)
        self.assertIn("OK:", out)

    def test_base_ref_allows_bumping_sub_1000_ceiling(self) -> None:
        self.seed_sample_repo()
        write_lines(self.root / "internal" / "api" / "medium.go", 850, "package api")
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        self._init_git_repo_with_commit()

        write_lines(self.root / "internal" / "api" / "medium.go", 860, "package api")
        data = json.loads(self.baseline.read_text(encoding="utf-8"))
        data["file_line_ceilings"]["internal/api/medium.go"] = {
            "limit": 860,
            "reason": "Temporary bump while extracting helper",
        }
        data["metrics"]["internal_api_prod_lines"] += 10
        self.baseline.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")

        code, out, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 0, msg=err)
        self.assertIn("OK:", out)

    def test_base_ref_skips_when_baseline_missing_on_ref_and_fails_on_errors(self) -> None:
        self.seed_sample_repo()
        self._init_git_repo_with_commit()

        # Baseline did not exist on HEAD -> gracefully skipped.
        write_lines(self.root / "internal" / "api" / "monolith.go", 1200, "package api")
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        code, out, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 0, msg=err)
        self.assertIn("OK:", out)

        # Nonexistent git ref -> fails loudly.
        code, _, err = self.run_cli("--base-ref", "no-such-ref")
        self.assertEqual(code, 1)
        self.assertIn("Failed to resolve git base ref", err)

        # Malformed JSON on git ref -> fails loudly.
        self.baseline.write_text("{not json", encoding="utf-8")
        self._git("add", "scripts/hygiene_baseline.json")
        self._git("commit", "-m", "bad baseline")
        self.baseline.unlink()
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)
        code, _, err = self.run_cli("--base-ref", "HEAD")
        self.assertEqual(code, 1)
        self.assertIn("Invalid JSON", err)

    def test_frozen_file_over_ceiling_error_forbids_baseline_bump(self) -> None:
        self.seed_sample_repo()
        write_lines(self.root / "internal" / "api" / "monolith.go", 1200, "package api")
        code, _, err = self.run_cli("--update")
        self.assertEqual(code, 0, msg=err)

        # Grow frozen file by 1 line without touching baseline.
        write_lines(self.root / "internal" / "api" / "monolith.go", 1201, "package api")
        code, _, err = self.run_cli()
        self.assertEqual(code, 1)
        file_errors = [line for line in err.splitlines() if "internal/api/monolith.go:" in line]
        self.assertEqual(len(file_errors), 1, msg=err)
        file_err = file_errors[0]
        self.assertIn("internal/api/monolith.go: 1201 lines exceeds baselined ceiling of 1200 (+1 lines", file_err)
        self.assertIn("frozen", file_err.lower())
        self.assertIn("split this file", file_err.lower())
        self.assertNotIn("document why in scripts/hygiene_baseline.json", file_err)


if __name__ == "__main__":
    unittest.main()
