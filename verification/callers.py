"""Rebuild the control-flow proof from this checkout, including during audit."""

from hashlib import sha256
import os
from pathlib import Path
import subprocess

INPUTS = {
    "T-DRO-5": (
        6,
        "shim/cmd/vesper-docker-ro/main.go",
        "shim/cmd/vesper-docker-ro/dump_linux.go",
        "shim/cmd/vesper-docker-ro/identity.go",
    ),
    "T-MEM-4": (
        7,
        "shim/internal/bundle/size.go",
        "shim/internal/bundle/memory.go",
        "verification/memory.gobra",
    ),
}


def receipt(key):
    mutations, *paths = INPUTS[key]
    if key == "T-DRO-5":
        files = subprocess.check_output(
            ["go", "list", "-f", '{{join .GoFiles " "}}', "./cmd/vesper-docker-ro"],
            cwd="shim",
            env=dict(os.environ, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0"),
            text=True,
        ).split()
        if sorted(files) != sorted(Path(p).name for p in paths):
            raise ValueError("unexpected Linux worker inputs")
    checker = sorted(Path("verification/control").glob("*.go"))
    line = subprocess.check_output(
        ["go", "run", *[f"../{p}" for p in checker], key], cwd="shim", text=True
    ).strip()
    if line != f"{key} call paths checked, {mutations} mutations rejected":
        raise ValueError(f"unexpected {key} proof result")
    sources = [*checker, Path("verification/callers.py"), *map(Path, paths)]
    hashes = [f"{p} {sha256(p.read_bytes()).hexdigest()}" for p in sources]
    digest = sha256("\n".join(hashes).encode()).hexdigest()
    return f"{line}, inputs {digest}"


def replay(key, output):
    line = receipt(key)
    if output.splitlines().count(line) != 1:
        raise ValueError(f"stale or missing {key} caller evidence")
    assumptions = ["TCB-3", "TCB-4", "TCB-6"] if key == "T-DRO-5" else ["TCB-4"]
    return {"inputs_sha256": line.split()[-1], "assumptions": assumptions}


if __name__ == "__main__":
    import sys

    print(receipt(sys.argv[1]))
