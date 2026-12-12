"""Regression checks for false positives in the verification gate."""

import json
from pathlib import Path
import tomllib
import unittest

from z3 import BoolVal

from models import prove
from policy import require_table
from run import inventory, validate_log
from udp.check import accepts, digest


class GateTests(unittest.TestCase):
    def setUp(self):
        self.registry = tomllib.loads(Path("verification/obligations.toml").read_text())
        self.specs = sorted(Path("docs/specs/formal").glob("*.md"))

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
