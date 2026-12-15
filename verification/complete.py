"""Reconcile a native verification bundle with a clean checkout of its revision."""

import argparse
import json
from pathlib import Path
import tomllib

import gobra
import verus
from standby import bindings
from run import CHECKS, OUT, build_report, inventory, log_record
from toolchain import JAR
from udp.check import accepts, digest


def validate_report(actual, expected):
    if actual["mode"] != "all" or actual["skipped"] or actual["dirty"]:
        raise ValueError("require all native checks on a clean revision")
    if actual != expected:
        raise ValueError(
            "report differs from current sources, revision, logs or proof coverage"
        )


def validate_components(folder):
    for name, status in (
        ("udp", "selected_unit_verified"),
        ("udp-mutant", "proof_failed"),
    ):
        if not accepts(
            json.loads((folder / f"{name}.json").read_text()), status, Path.cwd()
        ):
            raise ValueError(f"invalid Anneal receipt for {name}")
    for name, source in zip(("codec", "codec_mutant"), verus.inputs(), strict=True):
        path = folder / f"{name}.rs"
        record = json.loads((folder / f"{name}.json").read_text())
        if path.read_bytes() != source.encode() or record["input_sha256"] != digest(
            path
        ):
            raise ValueError(f"Verus input mismatch for {name}")
        verus.validate_result(record, name == "codec_mutant")
    gobra_groups = {
        "worker": "policy",
        "policy": "policy",
        "authz": "policy",
        "ext4": "contracts",
        "ports_policy": "contracts",
    }
    for check, (src, companion, _, _, violation) in gobra.CHECKS.items():
        group = gobra_groups.get(check, check)
        output = (folder / f"verify-{group}.log").read_text()
        if group in ("policy", "contracts"):
            # Separate solver invocations share the group log.
            start = output.index(f"python3 -B verification/gobra.py {check}\n")
            stop = output.index(f"Go {check} mutant rejected", start)
            output = output[start:stop]
        paths = [Path("shim") / src]
        if companion:
            paths.append(Path("verification") / companion)
        markers = [f"{p.name} {digest(p)}" for p in paths]
        if check == "standby":
            markers.extend(bindings())
        markers.extend(
            [
                f"Gobra jar {JAR}",
                "Gobra found 0 errors.",
                "Gobra found 1 error.",
                violation,
            ]
        )
        if not all(marker in output for marker in markers):
            raise ValueError(f"Gobra evidence mismatch for {check}")
    # Verify TLC Progress timed-deadline & temporal-liveness artifacts directly.
    progress_log = (folder / "Progress.log").read_text()
    if "Model checking completed. No error" not in progress_log:
        raise ValueError("TLC Progress.log missing clean completion")
    for mutant, expect in (
        ("Progress-GraceReclaims-mutant.log", ("Temporal properties were violated.",)),
        ("Progress-EnforceStreamCap-mutant.log", ("Temporal properties were violated.",)),
        ("Progress-EnforceControlReserve-mutant.log", ("Temporal properties were violated.",)),
        ("Progress-EnforceLockOrder-mutant.log", ("Temporal properties were violated.", "Deadlock reached.")),
        ("Progress-EnforceDeadline-mutant.log", ("Invariant DeadlineBound is violated",)),
    ):
        text = (folder / mutant).read_text()
        if not any(tok in text for tok in expect):
            raise ValueError(f"TLC mutant artifact mismatch for {mutant}")


def audit(folder):
    registry = tomllib.loads(Path("verification/obligations.toml").read_text())
    entries = inventory(registry, sorted(Path("docs/specs/formal").glob("*.md")))
    logs = {c: log_record(c, folder / f"verify-{c}.log", registry) for c in CHECKS}
    expected = build_report("all", registry, entries, logs)
    validate_report(json.loads((folder / "report.json").read_text()), expected)
    validate_components(folder)
    return expected


def require_complete(report):
    gaps = report["outstanding"]
    if any(gaps.values()) or report["counterexamples"]:
        for key, task in gaps["targets"].items():
            print(key, task)
        print("Unresolved bounds", *gaps["bounds"])
        for key, missing in gaps["system"].items():
            print(key, "requires proofs or scoped dispositions for", *missing)
        for key, finding in report["counterexamples"].items():
            print(key, finding)
        raise SystemExit("Complete verification remains open")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("folder", type=Path, nargs="?", default=OUT)
    parser.add_argument("--audit-only", action="store_true")
    options = parser.parse_args()
    report = audit(options.folder)
    tiers = report.get("coverage_summary", {}).get("tier_counts", {})
    cgs = len(report.get("assumptions_register", {}).get("conditional_guarantees", ()))
    print(
        "Native evidence matches",
        report["revision"],
        f"(conditional assurance; tiers={tiers}, conditional_guarantees={cgs}, accepted_bounds={len(report.get('bound_dispositions', {}))})",
    )
    if not options.audit_only:
        require_complete(report)
