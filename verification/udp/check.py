"""Check the selected-unit receipt and reject a one-byte relaxation of T-PRT-2."""

import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tempfile


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def accepts(record, status, root):
    if (
        record["schema_version"] != 3
        or record["status"] != status
        or record["taint_reasons"] != []
    ):
        return False
    if status == "proof_failed":
        detail = record.get("detail", "")
        return (
            record.get("phase") == "audit"
            and record.get("reason") is None
            and "Type mismatch" in detail
            and "symRunSteps" in detail
        )

    audit = record["audit"]
    return (
        status == "selected_unit_verified"
        and record["scope"] == {"kind": "selected_unit", "roots": ["valid_header"]}
        and [item["path"] for item in record["selected"]] == ["valid_header"]
        and record["configuration"]["target"] == "x86_64-unknown-linux-gnu"
        and record["elaboration_sandbox"] == "linux_landlock_seccomp"
        and record["sources"]
        == [
            {
                "relative_path": "header.rs",
                "sha256": digest(root / "src/ports/udp/header.rs"),
            }
        ]
        and audit["theorem"] == "Proof.verify"
        and audit["axioms"] == ["propext"]
        and audit["kernelsPassed"] == ["con-ron"]
        and audit["sorryDeclarations"] == []
        and audit["specWarnings"] == []
        and all(
            [
                item["sourceSha256"]
                for item in audit["sources"]
                if item["module"] == module
            ]
            == [digest(root / f"verification/udp/{module}.lean")]
            for module in ("Spec", "Proof")
        )
    )


def verify(root, name, expected_code, status):
    receipt = Path("target/verification") / name
    result = subprocess.run(
        [
            "cargo",
            "anneal",
            "verify",
            "--request",
            str(root / "verification/udp/request.json"),
            "--receipt-out",
            str(receipt),
        ]
    )
    if not receipt.is_file():
        raise SystemExit(f"Anneal exited {result.returncode} without writing {receipt}")
    record = json.loads(receipt.read_text())
    if result.returncode != expected_code or not accepts(record, status, root):
        raise SystemExit(f"Expected {status}, inspect {receipt}")
    print(f"{name}: {status}", flush=True)


if __name__ == "__main__":
    for name in ("udp.json", "udp-mutant.json"):
        (Path("target/verification") / name).unlink(missing_ok=True)
    verify(Path.cwd(), "udp.json", 0, "selected_unit_verified")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        shutil.copytree("verification/udp", root / "verification/udp")
        source = Path("src/ports/udp/header.rs")
        (root / source).parent.mkdir(parents=True)
        original = source.read_text()
        if original.count("65507") != 1:
            raise SystemExit("Update the negative control for the UDP payload limit")
        (root / source).write_text(original.replace("65507", "65508"))
        verify(root, "udp-mutant.json", 1, "proof_failed")
