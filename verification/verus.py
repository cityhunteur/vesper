"""Attach contracts to the production codec without replacing any executable body."""

import hashlib
import json
from pathlib import Path
import subprocess

from toolchain import TOOLS, VERSION, verus

OUT = Path("target/verification")
SOURCE = Path("src/ports/udp")


def annotate(source, result, contract):
    signature = f"-> {result} {{"
    if source.count(signature) != 1:
        raise ValueError(f"review codec signature {signature}")
    return source.replace(signature, f"-> {contract}\n{{")


def module(name, text):
    doc, body = text.split("\n", 1)
    if not doc.startswith("//!"):
        raise ValueError("expected module documentation")
    return f"mod {name} {{\n{doc}\nuse super::*;\nverus! {{\n{body}\n}}\n}}\n"


def harness(header, codec, contracts):
    header = annotate(header, "bool", "(ok: bool) ensures ok == admits(kind, len)")
    codec = annotate(
        codec,
        "[u8; HEADER_LEN]",
        "(h: [u8; HEADER_LEN]) ensures h@ == octets(kind, flow, len)",
    )
    codec = annotate(
        codec,
        "Result<(u8, u32, u16), (u8, u16)>",
        "(r: Result<(u8, u32, u16), (u8, u16)>) ensures r == parse(head@)",
    )
    codec = annotate(
        codec,
        "Vec<u8>",
        """(wire: Vec<u8>)
    requires payload@.len() <= 65507, admits(kind, payload@.len() as u16)
    ensures wire@ == octets(kind, flow, payload@.len() as u16) + payload@""",
    )
    return (
        "use vstd::prelude::*;\nverus! {\n"
        + contracts
        + "\n}\n"
        + module("header", header)
        + module("codec", codec)
    )


def check(exe, text, mutant):
    name = "codec_mutant" if mutant else "codec"
    path = OUT / f"{name}.rs"
    path.write_text(text)
    res = subprocess.run(
        [exe, "--no-cheating", "--crate-type=lib", "--output-json", path],
        capture_output=True,
        text=True,
        timeout=150,
    )
    if not res.stdout:
        raise SystemExit(res.stderr)
    data = json.loads(res.stdout)
    validate_result(data, mutant)
    if res.returncode != int(mutant) or (
        mutant
        and (
            "postcondition not satisfied" not in res.stderr
            or "ensures wire@" not in res.stderr
        )
    ):
        raise SystemExit(res.stderr)
    data["input_sha256"] = hashlib.sha256(path.read_bytes()).hexdigest()
    (OUT / f"{name}.json").write_text(json.dumps(data, indent=2) + "\n")
    print(
        name,
        "expected payload postcondition failure" if mutant else "all lengths verified",
        data["verification-results"],
    )


def validate_result(data, mutant):
    result = data["verification-results"]
    if (
        data["verus"]["version"] != VERSION
        or not result["is-verifying-entire-crate"]
        or result["encountered-vir-error"]
    ):
        raise SystemExit(f"unexpected Verus configuration {result}")
    if mutant:
        ok = not result["success"] and result["errors"] == 1
    else:
        names = {
            "header::valid_header",
            "codec::pack",
            "codec::unpack",
            "codec::encode",
            "round_trip",
            "split_input",
            "reject",
            "inverse",
            "go_to_rust",
            "rust_to_go",
            "network_order",
        }
        ok = (
            result["success"]
            and not result["encountered-error"]
            and result["errors"] == 0
            and result["verified"] >= len(names)
            and all(f"codec::{fn}" in data["func-details"] for fn in names)
        )
    if not ok:
        raise ValueError(f"unexpected Verus result {result}")


def inputs():
    source = harness(
        (SOURCE / "header.rs").read_text(),
        (SOURCE / "codec.rs").read_text(),
        Path("verification/udp/contracts.rs").read_text(),
    )
    copy = "out.extend_from_slice(payload);"
    if source.count(copy) != 1:
        raise SystemExit("update the payload negative control")
    return source, source.replace(copy, "out.extend_from_slice(&[]);")


if __name__ == "__main__":
    TOOLS.mkdir(parents=True, exist_ok=True)
    exe = verus()
    OUT.mkdir(parents=True, exist_ok=True)
    source, mutant = inputs()
    check(exe, source, False)
    check(exe, mutant, True)
