"""Tests for harness/check_docs.py. Run: python3 -m unittest discover -s harness/tests"""

from __future__ import annotations

import datetime as dt
import sys
import tempfile
import textwrap
import tomllib
import unittest
from pathlib import Path

HARNESS = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(HARNESS))

import check_docs  # noqa: E402

TODAY = dt.date(2026, 10, 20)
FRONT = "---\nstatus: draft\nowner: team\nlast_reviewed: 2026-10-01\n---\n"

CONFIG = {
    "scope": ["AGENTS.md", "ARCHITECTURE.md", "docs/*.md"],
    "agents_md": {"path": "AGENTS.md", "target_lines": 5, "max_lines": 10},
    "required": {"files": ["AGENTS.md", "docs/README.md"]},
    "front_matter": {
        "required_keys": ["status", "owner", "last_reviewed"],
        "statuses": ["template", "draft", "verified"],
        "stale_after_days": 90,
        "exempt": ["AGENTS.md", "docs/exec-plans/active/*", "docs/exec-plans/completed/*"],
    },
    "exec_plans": {
        "dirs": ["docs/exec-plans/active", "docs/exec-plans/completed"],
        "completed_dir": "docs/exec-plans/completed",
        "required_sections": ["Purpose / Big Picture", "Progress", "Decision Log"],
    },
}


class CheckDocsTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name)
        self.write("AGENTS.md", "# Agents\n\nSee [docs](docs/README.md).\n")
        self.write("docs/README.md", FRONT + "# Docs\n")

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def write(self, rel: str, text: str) -> None:
        path = self.root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(textwrap.dedent(text), encoding="utf-8")

    def findings(self, strict: bool = False) -> list[check_docs.Finding]:
        return check_docs.check(self.root, CONFIG, strict=strict, today=TODAY)

    def messages(self, severity: str = "error", strict: bool = False) -> list[str]:
        return [f"{f.path}: {f.message}" for f in self.findings(strict) if f.severity == severity]

    def assertFinding(self, fragment: str, severity: str = "error", strict: bool = False) -> None:
        messages = self.messages(severity, strict)
        self.assertTrue(any(fragment in m for m in messages), f"{fragment!r} not in {messages}")

    def test_minimal_repository_is_clean(self) -> None:
        self.assertEqual(self.findings(), [])

    def test_missing_required_file(self) -> None:
        (self.root / "docs/README.md").unlink()
        self.assertFinding("docs/README.md: required document is missing")

    def test_agents_md_length(self) -> None:
        self.write("AGENTS.md", "[docs](docs/README.md)\n" + "line\n" * 6)
        self.assertFinding("exceeds the 5-line target", severity="warning")
        self.write("AGENTS.md", "[docs](docs/README.md)\n" + "line\n" * 12)
        self.assertFinding("exceeds the 10-line limit")

    def test_broken_link_and_anchor(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n[x](missing.md) [y](#nope) [z](../AGENTS.md#agents)\n")
        self.assertFinding("broken link to missing.md")
        self.assertFinding("anchor #nope not found in this document")
        self.assertEqual(len(self.messages()), 2)

    def test_anchor_slugs_follow_github(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n## Surprises & Discoveries\n\n## Notes\n\n## Notes\n\n"
                   "[a](#surprises--discoveries) [b](#notes-1)\n")
        self.assertEqual(self.messages(), [])

    def test_links_in_code_are_ignored(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n`[x](missing.md)`\n\n```\n[y](missing.md)\n```\n")
        self.assertEqual(self.messages(), [])

    def test_orphan_and_index_coverage(self) -> None:
        self.write("docs/guide.md", FRONT + "# Guide\n")
        self.assertFinding("docs/guide.md: document is not reachable from AGENTS.md")
        self.assertFinding("docs/README.md: index does not link guide.md")

    def test_subdirectory_needs_index(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n[specs](specs/)\n")
        self.write("docs/specs/a.md", FRONT + "# A\n")
        self.assertFinding("docs/specs: directory has no index.md")

    def test_subdirectory_linked_via_index(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n[specs](specs/index.md)\n")
        self.write("docs/specs/index.md", FRONT + "# Specs\n\n[a](a.md)\n")
        self.write("docs/specs/a.md", FRONT + "# A\n")
        self.assertEqual(self.messages(), [])

    def test_front_matter(self) -> None:
        self.write("docs/README.md", "# Docs\n")
        self.assertFinding("missing front matter")
        self.write("docs/README.md", "---\nstatus: bogus\nlast_reviewed: 2026-13-01\n---\n# Docs\n")
        self.assertFinding("front matter lacks owner")
        self.assertFinding("unknown status 'bogus'")
        self.assertFinding("is not a YYYY-MM-DD date")

    def test_stale_review_warns(self) -> None:
        self.write("docs/README.md", FRONT.replace("2026-10-01", "2026-01-01") + "# Docs\n")
        self.assertFinding("last reviewed 292 days ago", severity="warning")

    def test_template_content_warns_then_fails_in_strict(self) -> None:
        self.write("docs/README.md", FRONT.replace("draft", "template") + "# Docs\n\n> TODO(harness): fill\n")
        self.assertFinding("unfilled template", severity="warning")
        self.assertEqual(self.messages(), [])
        self.assertFinding("unfilled TODO(harness) marker", strict=True)
        self.assertFinding("status is still `template`", strict=True)

    def test_template_files_are_exempt(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n[t](TEMPLATE.md)\n")
        self.write("docs/TEMPLATE.md", "---\nstatus: draft\nlast_reviewed: YYYY-MM-DD\n---\nTODO(harness)\n")
        self.assertEqual(self.messages(strict=True), [])

    def test_exec_plan_sections_and_progress(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n[plans](exec-plans/index.md)\n")
        self.write("docs/exec-plans/index.md", FRONT + "[a](active/index.md) [c](completed/index.md)\n")
        self.write("docs/exec-plans/active/index.md", "[p](plan.md)\n")
        self.write("docs/exec-plans/active/plan.md", "# P\n\n## Progress\n\n- [ ] todo\n")
        self.write("docs/exec-plans/completed/index.md", "[d](done.md)\n")
        self.write("docs/exec-plans/completed/done.md",
                   "# D\n\n## Purpose / Big Picture\n\n## Progress\n\n- [x] a\n- [ ] b\n\n## Decision Log\n")
        self.assertFinding("plan.md: ExecPlan lacks section '## Purpose / Big Picture'")
        self.assertFinding("done.md: completed ExecPlan has an unchecked Progress item")
        self.assertEqual(len(self.messages()), 3)  # plan.md lacks two sections; done.md has one unchecked item

    def test_active_exec_plan_all_checked_warns(self) -> None:
        self.write("docs/README.md", FRONT + "# Docs\n\n[plans](exec-plans/index.md)\n")
        self.write("docs/exec-plans/index.md", FRONT + "[a](active/index.md) [c](completed/index.md)\n")
        self.write("docs/exec-plans/active/index.md", "[p](done-active.md)\n")
        self.write("docs/exec-plans/active/done-active.md",
                   "# P\n\n## Purpose / Big Picture\n\n## Progress\n\n- [x] done\n\n## Decision Log\n")
        self.write("docs/exec-plans/completed/index.md", "# Completed\n")
        self.assertFinding("done-active.md: active ExecPlan has all Progress items checked", severity="warning")
        self.assertEqual(self.messages(), [])

    def test_every_finding_has_a_fix_hint(self) -> None:
        self.write("docs/README.md", "# Docs\n\n[x](missing.md)\n")
        self.write("docs/orphan.md", "# Orphan\n")
        findings = self.findings(strict=True)
        self.assertTrue(findings)
        self.assertTrue(all("(fix: " in f.message for f in findings))

    def test_page_metadata_only_in_configured_dirs(self) -> None:
        cfg = {
            **CONFIG,
            "front_matter": {
                **CONFIG["front_matter"],
                "page_metadata_dirs": ["docs/contribute"],
                "page_types": ["tutorial", "how-to", "explanation", "reference"],
                "audiences": ["users", "operators", "security-reviewers", "contributors"],
            },
        }
        self.write("docs/README.md", FRONT + "# Docs\n\n[c](contribute/index.md) [g](guide.md)\n")
        self.write("docs/guide.md", FRONT + "# Guide\n")
        self.write("docs/contribute/index.md", FRONT + "# Contribute\n\n[w](writing.md)\n")
        self.write("docs/contribute/writing.md", FRONT + "# Writing\n")
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("writing.md: front matter lacks page_type" in m for m in msgs), msgs)
        self.assertTrue(any("writing.md: front matter lacks audience" in m for m in msgs), msgs)
        self.assertFalse(any("guide.md" in m for m in msgs), msgs)
        self.assertFalse(any("contribute/index.md" in m for m in msgs), msgs)

        self.write(
            "docs/contribute/writing.md",
            FRONT.replace("---\n", "---\npage_type: reference\naudience: contributors\n", 1) + "# Writing\n",
        )
        self.assertEqual([f for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"], [])

    def test_readmes_policy_and_line_cap(self) -> None:
        cfg = {
            **CONFIG,
            "readmes": {
                "allowed": ["README.md", "docs/README.md"],
                "pointers": ["src/README.md", "shim/README.md"],
                "max_lines": 60,
                "ignore_dirs": ["third_party", "run", "build", "target"],
            },
        }
        self.write("README.md", "# Root\n\nSee [docs](docs/README.md).\n")
        self.write("src/README.md", "\n".join(f"line {i}" for i in range(60)) + "\n")
        self.write("src/api/README.md", "# Stray\n")
        self.write("build/vendor/README.md", "# Ignored\n")
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("src/api/README.md: code-adjacent README.md is not in [readmes].allowed" in m for m in msgs), msgs)
        self.assertTrue(any("shim/README.md: required subsystem pointer README.md is missing" in m for m in msgs), msgs)
        self.assertFalse(any("build/vendor/README.md" in m for m in msgs), msgs)
        self.assertFalse(any("src/README.md" in m for m in msgs), msgs)

        # 61 lines fails; broken link in pointer fails.
        (self.root / "src/api/README.md").unlink()
        self.write("src/README.md", "\n".join(f"line {i}" for i in range(61)) + "\n")
        self.write("shim/README.md", "# Shim\n\n[broken](../missing.md)\n")
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("src/README.md: subsystem pointer README.md has 61 lines (limit 60)" in m for m in msgs), msgs)
        self.assertTrue(any("shim/README.md: broken link to ../missing.md" in m for m in msgs), msgs)

    def test_make_targets_check(self) -> None:
        cfg = {
            **CONFIG,
            "maintained": ["README.md", "docs/guide.md"],
            "make_targets": {"makefile": "Makefile", "paths": "maintained"},
        }
        self.write("Makefile", ".PHONY: build test\nbuild:\n\t@true\ntest:\n\t@true\n")
        self.write("docs/README.md", FRONT + "# Docs\n\n[g](guide.md)\n")
        self.write(
            "docs/guide.md",
            FRONT
            + "# Guide\n\nRun `make build test` or `FOO=1 make systemvm-*`.\n\n"
            + "```sh\nmake build && make nope\n```\n",
        )
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertEqual(len(msgs), 1, msgs)
        self.assertIn("unknown make target 'nope'", msgs[0])

    def test_cli_check_multiline_clap(self) -> None:
        cfg = {
            **CONFIG,
            "maintained": ["docs/guide.md"],
            "cli": {"paths": "maintained", "binaries": {"vesper": "src/bin/vesper.rs"}},
        }
        self.write(
            "src/bin/vesper.rs",
            """
            #[derive(Parser)]
            #[command(name = "vesper", version)]
            struct Cli {
                #[arg(
                    long,
                    global = true
                )]
                root: Option<String>,
                #[arg(long = "share")]
                shares: Vec<String>,
            }
            #[derive(Subcommand)]
            enum Commands {
                Start {},
                Doctor {},
            }
            """,
        )
        self.write("docs/README.md", FRONT + "# Docs\n\n[g](guide.md)\n")
        self.write(
            "docs/guide.md",
            FRONT
            + "# Guide\n\n```sh\n"
            + "vesper start --root /tmp --share /a\n"
            + "cargo run --bin vesper -- doctor --version\n"
            + "vesper bogus --unknown-flag\n"
            + "```\n",
        )
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("unknown vesper subcommand 'bogus'" in m for m in msgs), msgs)
        self.assertTrue(any("unknown vesper flag '--unknown-flag'" in m for m in msgs), msgs)
        self.assertEqual(len(msgs), 2, msgs)

    def test_registry_ids_check_and_run_path_exemption(self) -> None:
        cfg = {
            **CONFIG,
            "registry_ids": {
                "compat": "docs/specs/compat-exceptions.yaml",
                "tech_debt": "docs/exec-plans/tech-debt-tracker.md",
                "decisions": "docs/design-docs/decision-log.md",
                "adr_dir": "docs/design-docs/adr",
            },
        }
        self.write("docs/specs/compat-exceptions.yaml", "exceptions:\n  - id: CE-0001\n")
        self.write("docs/exec-plans/tech-debt-tracker.md", FRONT + "| TD-001 | open |\n")
        self.write("docs/design-docs/decision-log.md", FRONT + "| D-001 | 2026-01-01 | see `run/TD-130/x.md` |\n")
        self.write("docs/design-docs/adr/0001-first.md", FRONT + "# 0001\n")
        self.write("docs/design-docs/adr/index.md", FRONT + "[0001](0001-first.md)\n")
        self.write("docs/design-docs/index.md", FRONT + "[d](decision-log.md) [a](adr/index.md)\n")
        self.write("docs/exec-plans/index.md", FRONT + "[t](tech-debt-tracker.md)\n")
        self.write("docs/README.md", FRONT + "[d](design-docs/index.md) [e](exec-plans/index.md) [g](guide.md)\n")
        self.write("docs/guide.md", FRONT + "Valid: CE-0001, TD-001, D-001, ADR 0001. Bad: TD-999, CE-9999.\n")
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("unknown registry reference 'TD-999'" in m for m in msgs), msgs)
        self.assertTrue(any("unknown registry reference 'CE-9999'" in m for m in msgs), msgs)
        self.assertFalse(any("TD-130" in m for m in msgs), msgs)
        self.assertEqual(len(msgs), 2, msgs)

    def test_threat_model_fact_box_check(self) -> None:
        cfg = {
            **CONFIG,
            "make_targets": {"makefile": "Makefile", "paths": "maintained"},
            "threat_model": {"path": "docs/security/threat-model.md"},
        }
        self.write("Makefile", "sec-test:\n\t@true\n")
        self.write("src/guard.rs", "// guard\n")
        self.write("docs/README.md", FRONT + "[s](security/index.md)\n")
        self.write("docs/security/index.md", FRONT + "[t](threat-model.md)\n")
        self.write(
            "docs/security/threat-model.md",
            FRONT
            + "# Threat model\n\n## Threats\n\n### Escape\n\n"
            + "| Field | Value |\n|---|---|\n"
            + "| Adversary | Guest |\n"
            + "| Enforced at | `src/guard.rs:10` |\n"
            + "| Refusal | `EPERM` |\n"
            + "| Tests | `make sec-test` |\n"
            + "| Residual | none |\n\n"
            + "### Bad threat\n\n"
            + "| Field | Value |\n|---|---|\n"
            + "| Adversary | Guest |\n"
            + "| Enforced at | `src/missing.rs` |\n"
            + "| Refusal | `EPERM` |\n"
            + "| Tests | `make nope` |\n"
            + "| Residual | none |\n",
        )
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("src/missing.rs" in m for m in msgs), msgs)
        self.assertTrue(any("unknown make target 'nope'" in m for m in msgs), msgs)
        self.assertEqual(len(msgs), 2, msgs)

    def test_prose_lint_warnings_and_evidence_exception(self) -> None:
        cfg = {**CONFIG, "maintained": ["docs/guide.md"]}
        self.write("docs/README.md", FRONT + "[g](guide.md)\n")
        self.write(
            "docs/guide.md",
            FRONT
            + "# Guide\n\n"
            + "- **Verified** against code.\n"
            + "- **Bad label** on a bullet.\n"
            + "This is simply seamless — ok.\n"
            + "Inline `simply` stays quiet.\n",
        )
        findings = check_docs.check(self.root, cfg, today=TODAY, prose_lint=True)
        warns = [f.message for f in findings if f.severity == "warning"]
        self.assertEqual([f for f in findings if f.severity == "error"], [])
        self.assertTrue(any("bold lead-in label" in w for w in warns), warns)
        self.assertTrue(any("filler/promotional word" in w for w in warns), warns)
        self.assertTrue(any("banned symbol" in w for w in warns), warns)
        self.assertEqual(len(warns), 3, warns)

    def test_missing_configured_source_reports_table_name(self) -> None:
        cfg = {**CONFIG, "make_targets": {"makefile": "MissingMakefile", "paths": "maintained"}}
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("[make_targets] source file is missing" in m for m in msgs), msgs)

    def test_legacy_paths_check_rejects_retired_doc_paths(self) -> None:
        cfg = {
            **CONFIG,
            "legacy_paths": {
                "paths": ["docs/guide.md"],
                "disallowed": ["docs/SECURITY.md", "src/bin/README.md"],
            },
        }
        self.write("docs/README.md", FRONT + "[g](guide.md)\n")
        self.write("docs/guide.md", FRONT + "# Guide\n\nSee docs/SECURITY.md and src/bin/README.md.\n")
        msgs = [f"{f.path}: {f.message}" for f in check_docs.check(self.root, cfg, today=TODAY) if f.severity == "error"]
        self.assertTrue(any("docs/SECURITY.md" in m for m in msgs), msgs)
        self.assertTrue(any("src/bin/README.md" in m for m in msgs), msgs)
        self.assertEqual(len(msgs), 2, msgs)


class TemplateRepositoryTest(unittest.TestCase):
    """The template itself must pass the non-strict check with its shipped config."""

    def test_shipped_template_has_no_errors(self) -> None:
        root = HARNESS.parent
        config = tomllib.loads((HARNESS / "config.toml").read_text(encoding="utf-8"))
        errors = [str(f) for f in check_docs.check(root, config) if f.severity == "error"]
        self.assertEqual(errors, [])


if __name__ == "__main__":
    unittest.main()
