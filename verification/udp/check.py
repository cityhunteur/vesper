"""Check the selected-unit receipt and reject a one-byte relaxation of T-PRT-2."""

import json
from pathlib import Path
import shutil
import subprocess
import tempfile


def verify(root, name, expected_code, status):
    receipt = Path("target/verification") / name
    result = subprocess.run([
        "cargo", "anneal", "verify",
        "--request", str(root / "verification/udp/request.json"),
        "--receipt-out", str(receipt),
    ])
    if not receipt.is_file():
        raise SystemExit(f"Anneal exited {result.returncode} without writing {receipt}")
    record = json.loads(receipt.read_text())
    # Schema v3 reports scope on success and the failing phase on rejection.
    if expected_code == 0:
        matches = record.get("scope") == {"kind": "selected_unit", "roots": ["valid_header"]}
    else:
        matches = record.get("phase") == "audit" and record.get("reason") is None
    if (
        result.returncode != expected_code
        or record["schema_version"] != 3
        or record["status"] != status
        or record["taint_reasons"]
        or not matches
    ):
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
