"""Regression checks for false positives in the verification gate."""

import json
from pathlib import Path
import tomllib
import unittest

from z3 import BoolVal

from callers import replay
from complete import require_complete, validate_report
from models import prove
from oom import BIN, launchers
from policy import require_table, safe_route
from run import check_protocol, inventory, proof_gaps, validate_log
from standby import check_dispatch
from udp.check import accepts, digest


class GateTests(unittest.TestCase):
    def setUp(self):
        self.registry = tomllib.loads(Path("verification/obligations.toml").read_text())
        self.specs = sorted(Path("docs/specs/formal").glob("*.md"))

    def test_oom_launcher_drift(self):
        shim = (BIN / "vesper-microvm").read_text()
        api = (BIN / "vesper-vesperd").read_text()
        for old, new in (
            ("guest_adj=1000", "guest_adj=0"),
            ("exec_guest 0", "exec_guest 1"),
            ('exec_guest "$reserve"', "exec_guest 0"),
        ):
            with self.subTest(old=old), self.assertRaises(ValueError):
                launchers(shim.replace(old, new), api)
        with self.assertRaises(ValueError):
            launchers(shim, api.replace("echo -500", "echo 0"))

    def test_oom_log_requires_tightness_witness(self):
        from oom import replay as replay_oom

        partial = """
proved (model) T-MEM-1 preserve observed headroom on acquire
T-MEM-5 guest launch settings checked
proved (model) T-MEM-5 shared-cap guest scores
proved (model) T-MEM-5 sufficient base-score margins
proved (model) T-MEM-5 former guest reversal corrected
"""
        with self.assertRaisesRegex(
            ValueError, "T-MEM-5 global runaway-daemon tightness witness"
        ):
            validate_log("models", partial)
        with self.assertRaisesRegex(ValueError, "T-MEM-5"):
            replay_oom("stale output")

    def test_sizing_needs_caller_proof(self):
        with self.assertRaisesRegex(ValueError, "T-MEM-4"):
            replay("T-MEM-4", "Go sizing verified")
        gaps = proof_gaps(self.registry, {"T-MEM-4/guest-memory"})
        self.assertIn("T-MEM-4", gaps["targets"])
        self.assertIn("T-MEM-4", gaps["system"]["SYS-06"])

    def test_worker_requires_linux_and_identity_proof(self):
        with self.assertRaisesRegex(ValueError, "T-DRO-5"):
            replay("T-DRO-5", "Go worker verified")
        with self.assertRaisesRegex(ValueError, "Go worker verified"):
            validate_log("policy", "Go policy verified\nGo policy mutant rejected")

    def test_abstract_dispatch_is_insufficient(self):
        with self.assertRaisesRegex(ValueError, "T-AZ-1"):
            replay("T-AZ-1", "proved (model) T-AZ-1 default deny")
        gaps = proof_gaps(self.registry, {"T-AZ-1/dispatch"})
        self.assertIn("T-AZ-1", gaps["system"]["SYS-02"])
        self.assertIn("T-AZ-1", gaps["system"]["SYS-03"])

    def test_listener_model_needs_go_evidence(self):
        with self.assertRaisesRegex(ValueError, "T-DRO-3"):
            replay("T-DRO-3", "proved (model) T-DRO-3 finite reserve")
        gaps = proof_gaps(self.registry, {"T-DRO-3/slots"})
        self.assertIn("T-DRO-3", gaps["system"]["SYS-10"])

    def test_unchecked_url_segments(self):
        for path in ("/a?query", "/a#fragment", "/%2e", "/a/..", "/.*", "rel", "/a//b"):
            with self.subTest(path=path), self.assertRaises(ValueError):
                safe_route(path)
        with self.assertRaisesRegex(ValueError, "T-DRO-1"):
            replay("T-DRO-1", "Go policy verified")

    def test_duplicate(self):
        with self.assertRaisesRegex(ValueError, "duplicate"):
            inventory(self.registry, self.specs * 2)

    def test_missing_prose_theorem(self):
        del self.registry["targets"]["T-UNFS-1"]
        del self.registry["checks"]["contracts"]["T-UNFS-1"]
        with self.assertRaisesRegex(ValueError, "T-UNFS-1"):
            inventory(self.registry, self.specs)

    def test_bound_cannot_be_a_proof(self):
        self.registry["targets"]["T-AZ-4"] = self.registry["bounds"].pop("T-AZ-4")
        with self.assertRaisesRegex(ValueError, "T-AZ-4"):
            inventory(self.registry, self.specs)

    def test_missing_dependency(self):
        del self.registry["system"]["SYS-01"]
        with self.assertRaisesRegex(ValueError, "dependencies"):
            inventory(self.registry, self.specs)

    def test_loss_of_evidence(self):
        del self.registry["checks"]["contracts"]["T-VPD-1"]
        with self.assertRaisesRegex(ValueError, "missing evidence"):
            inventory(self.registry, self.specs)

    def test_missing_followup(self):
        del self.registry["remaining"]["T-AZ-1"]
        with self.assertRaisesRegex(ValueError, "remaining"):
            inventory(self.registry, self.specs)

    def test_component_does_not_close_parent_or_system(self):
        gaps = proof_gaps(self.registry, {"T-PRT-2/header", "SYS-01"})
        self.assertIn("T-PRT-2", gaps["targets"])
        self.assertIn("T-PRT-2", gaps["system"]["SYS-01"])
        self.assertIn("T-PRT-5", gaps["system"]["SYS-01"])

    def test_composition_needs_its_own_proof(self):
        certified = self.registry["targets"].keys() | self.registry["bounds"].keys()
        gaps = proof_gaps(self.registry, certified)
        self.assertEqual(gaps["system"]["SYS-01"], ["SYS-01"])
        certified.update(self.registry["system"])
        closed = dict(
            outstanding=proof_gaps(self.registry, certified), counterexamples={}
        )
        require_complete(closed)
        closed["counterexamples"]["T-MEM-5"] = "refuted"
        with self.assertRaises(SystemExit):
            require_complete(closed)

    def test_reject_partial_stale_and_fabricated_reports(self):
        expected = dict(
            mode="all",
            dirty=False,
            skipped=[],
            revision="abc",
            passed={"sizing": "digest"},
            outstanding={"targets": ["T-MEM-4"]},
        )
        validate_report(expected, expected)
        for change in (
            dict(mode="local"),
            dict(dirty=True),
            dict(skipped=["linux"]),
            dict(revision="old"),
            dict(passed={}),
            dict(outstanding={}),
        ):
            with self.subTest(change=change), self.assertRaises(ValueError):
                validate_report(expected | change, expected)

    def test_protocol_receipt_is_bound_to_handler(self):
        with self.assertRaisesRegex(ValueError, "stale"):
            check_protocol("T-DRO-2 handler deadbeef, rejected five protocol mutations")

    def test_protocol_does_not_prove_mutation_exclusion(self):
        gaps = proof_gaps(self.registry, {"T-DRO-2"})
        self.assertNotIn("T-DRO-2", gaps["targets"])
        self.assertIn("T-DRO-1", gaps["system"]["SYS-02"])
        self.assertIn("SYS-02", gaps["system"]["SYS-02"])

    def test_sys02_requires_composition_receipt(self):
        with self.assertRaisesRegex(ValueError, "SYS-02"):
            replay("SYS-02", "proved (model) T-DRO-1 allowed methods")
        gaps = proof_gaps(self.registry, {"T-DRO-1", "T-DRO-2", "T-DRO-5", "T-AZ-1"})
        self.assertEqual(gaps["system"]["SYS-02"], ["SYS-02"])
        gaps_done = proof_gaps(
            self.registry, {"T-DRO-1", "T-DRO-2", "T-DRO-5", "T-AZ-1", "SYS-02"}
        )
        self.assertNotIn("SYS-02", gaps_done["system"])

    def test_prt_and_authz_receipts_fail_closed(self):
        from rust_checks import replay as replay_rust

        for key in ("T-PRT-1", "T-PRT-2", "T-PRT-3"):
            with self.subTest(rust=key), self.assertRaisesRegex(ValueError, key):
                replay_rust(key, "stale output")
        for key in ("T-PRT-2", "T-PRT-3", "T-AZ-2", "T-AZ-3"):
            with self.subTest(go=key), self.assertRaisesRegex(ValueError, key):
                replay(key, "stale output")

    def test_unfs_and_vol_receipts_fail_closed(self):
        from shell_checks import replay as replay_shell
        from unfs import replay_c as replay_unfs_c

        for key in ("T-UNFS-1", "T-UNFS-2"):
            with self.subTest(c=key), self.assertRaisesRegex(ValueError, key):
                replay_unfs_c(key, "stale output")
        with self.assertRaisesRegex(ValueError, "T-VOL-1"):
            replay_shell("T-VOL-1", "stale output")
        for key in ("T-UNFS-1", "T-UNFS-3", "T-VOL-2", "T-VOL-3", "T-VOL-4", "T-SHM-4"):
            with self.subTest(go=key), self.assertRaisesRegex(ValueError, key):
                replay(key, "stale output")

    def test_sys06_through_sys10_receipts_fail_closed(self):
        from rust_checks import replay as replay_rust
        from shell_checks import replay as replay_shell

        for key in ("T-MEM-1", "T-MEM-2", "T-SHM-5", "T-VPD-2", "T-VPD-3"):
            with self.subTest(shell=key), self.assertRaisesRegex(ValueError, key):
                replay_shell(key, "stale output")
        with self.assertRaisesRegex(ValueError, "T-VPD-1"):
            replay_rust("T-VPD-1", "stale output")
        for key in ("T-MEM-2", "T-MEM-3", "T-SHM-2", "T-SHM-3", "T-SHM-5", "T-DRO-4"):
            with self.subTest(go=key), self.assertRaisesRegex(ValueError, key):
                replay(key, "stale output")

    def test_standby_needs_source_bindings(self):
        with self.assertRaisesRegex(ValueError, "stale"):
            check_dispatch("T-SHM-1 dispatch checked, four mutations rejected")

    def test_standby_component_cannot_certify_dispatch(self):
        gaps = proof_gaps(self.registry, {"T-SHM-1/claimed-configuration"})
        self.assertIn("T-SHM-1", gaps["system"]["SYS-07"])

    def test_missing_harness(self):
        with self.assertRaises(ValueError):
            validate_log("kani", "Complete - 0 successfully verified harnesses")

    def test_failed_mutation_must_reach_proof(self):
        record = dict(
            status="proof_failed",
            schema_version=3,
            taint_reasons=[],
            phase="audit",
            detail="compiler missing",
        )
        self.assertFalse(accepts(record, "proof_failed", Path.cwd()))

    def test_receipt_must_bind_sources(self):
        root = Path.cwd()
        status = "selected_unit_verified"
        record = dict(
            status=status,
            schema_version=3,
            taint_reasons=[],
            scope=json.loads(Path("verification/udp/request.json").read_text())[
                "scope"
            ],
            selected=[dict(path="valid_header")],
            configuration=dict(target="x86_64-unknown-linux-gnu"),
            elaboration_sandbox="linux_landlock_seccomp",
            sources=[
                dict(
                    relative_path="header.rs",
                    sha256=digest(root / "src/ports/udp/header.rs"),
                )
            ],
            audit=dict(
                theorem="Proof.verify",
                axioms=["propext"],
                kernelsPassed=["con-ron"],
                sorryDeclarations=[],
                specWarnings=[],
                sources=[
                    dict(
                        module=m,
                        sourceSha256=digest(root / f"verification/udp/{m}.lean"),
                    )
                    for m in ("Spec", "Proof")
                ],
            ),
        )
        self.assertTrue(accepts(record, status, root))
        for item, key in [
            (record["audit"], "axioms"),
            (record["sources"][0], "sha256"),
            (record["audit"]["sources"][0], "sourceSha256"),
        ]:
            with self.subTest(key=key):
                old = item[key]
                item[key] = "changed"
                self.assertFalse(accepts(record, status, root))
                item[key] = old

    def test_added_route(self):
        with self.assertRaises(ValueError):
            require_table(
                "routes {\nextra,\nnormal,\n}", "routes {", "\n}", ["normal,"]
            )

    def test_unsatisfiable_domain_or_counterexample(self):
        for condition in [False, True]:
            with self.assertRaises(ValueError):
                prove("control", BoolVal(condition), BoolVal(False))

    def test_composition_rejects_tautology_and_circular_premise(self):
        from z3 import And, Bool
        from compose import prove_composition

        p, q, r = Bool("p"), Bool("q"), Bool("r")
        # Single-component Assume P => Prove P must be rejected immediately.
        with self.assertRaisesRegex(ValueError, "at least 2 interacting components"):
            prove_composition("assume_p_prove_p", [], [("assume_P", p)], p)
        # Tautological goal (holds from domain alone) must be rejected.
        with self.assertRaisesRegex(ValueError, "tautological"):
            prove_composition("taut", [p], [("c1", q), ("c2", r)], p)
        # Redundant / duplicate premise must be rejected.
        with self.assertRaisesRegex(ValueError, "redundant component"):
            prove_composition("dup", [], [("c1", p), ("c2", p)], p)
        # Disguised shortcut `[P, Q] => P` (one component already implies goal) must be rejected.
        with self.assertRaisesRegex(ValueError, "circular shortcut"):
            prove_composition("shortcut", [], [("assume_P", p), ("filler", q)], p)
        # Verbatim conjunct restatement `[P, Q] => And(P, Q)` must be rejected.
        with self.assertRaisesRegex(ValueError, "circular restatement"):
            prove_composition("echo", [], [("c1", p), ("c2", q)], And(p, q))

    def test_semantic_and_mutation_receipts_fail_closed(self):
        from mutate import replay as replay_mutate
        from run import validate_assumptions_register
        from shell_semantic import replay as replay_shell_sem
        from unfs_cbmc import replay as replay_cbmc

        with self.assertRaisesRegex(ValueError, "T-UNFS-CBMC"):
            replay_cbmc("stale output")
        with self.assertRaisesRegex(ValueError, "SHELL-SEMANTIC"):
            replay_shell_sem("stale output")
        with self.assertRaisesRegex(ValueError, "MUTATION-SUITE"):
            replay_mutate("stale output")
        reg_meta = validate_assumptions_register(self.registry, {}, {})
        self.assertEqual(len(reg_meta["accepted_bounds"]), 16)
        with self.assertRaisesRegex(ValueError, "undeclared assumption"):
            validate_assumptions_register(
                self.registry, {"T-VPD-1": {"assumptions": ["TCB-999"]}}, {}
            )
        # Dropping ANY conditional guarantee from assumptions.toml must fail register validation.
        import tomllib
        reg_copy = tomllib.loads(Path("verification/assumptions.toml").read_text())
        reg_copy["conditional_guarantees"].pop("CG-MEM-5")
        with self.assertRaisesRegex(ValueError, "conditional_guarantees differs"):
            validate_assumptions_register(self.registry, {}, {}, reg_data=reg_copy)

    def test_mutation_classifier_rejects_compile_and_infra_errors(self):
        from mutate import classify_result

        # Rust compile error must NEVER count as a semantic kill.
        cls, _ = classify_result(
            "rust-lib",
            101,
            "",
            "error[E0425]: cannot find value `foo`\nerror: could not compile `vesper`",
            ("test result: FAILED.",),
        )
        self.assertEqual(cls, "infra_error")

        # Go build failure must NEVER count as a semantic kill.
        cls, _ = classify_result(
            "go-authz",
            2,
            "FAIL\tgithub.com/cityhunteur/vesper/shim/internal/authz [build failed]",
            "",
            ("--- FAIL: TestVesperNamedVolumes",),
        )
        self.assertEqual(cls, "infra_error")

        # Wrong failing test in the same package must NEVER be credited as a semantic kill.
        cls, _ = classify_result(
            "go-authz",
            1,
            "--- FAIL: TestUnrelatedFlake (0.00s)\nFAIL\tgithub.com/cityhunteur/vesper/shim/internal/authz",
            "",
            ("--- FAIL: TestVesperNamedVolumes",),
        )
        self.assertEqual(cls, "infra_error")

        # Missing verifier binary (exit 127) must NEVER count as a semantic kill.
        cls, _ = classify_result(
            "kani-api-guards",
            127,
            "",
            "kani: command not found",
            ("VERIFICATION:- FAILED",),
        )
        self.assertEqual(cls, "infra_error")

        # Nonzero exit without expected verifier diagnostic must be infra_error.
        cls, _ = classify_result(
            "gobra-authz",
            1,
            "unexpected internal exception",
            "",
            ("Gobra found 1 error.", "Assertion ok =="),
        )
        self.assertEqual(cls, "infra_error")

        # Genuine semantic failure matching expected diagnostic is a semantic_kill.
        cls, detail = classify_result(
            "rust-api-404",
            101,
            "test unknown_route_404_stamps_baseline_revision ... FAILED\ntest result: FAILED. 0 passed; 1 failed",
            "",
            ("test result: FAILED.", "unknown_route_404_stamps_baseline_revision ... FAILED"),
        )
        self.assertEqual(cls, "semantic_kill")
        self.assertIn("test result: FAILED.", detail)
