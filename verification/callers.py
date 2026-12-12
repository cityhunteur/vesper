"""Rebuild the control-flow proof from this checkout, including during audit."""

from hashlib import sha256
from pathlib import Path
import subprocess

INPUTS = {
    "T-MEM-4": (
        7,
        "shim/internal/bundle/size.go",
        "shim/internal/bundle/memory.go",
        "verification/memory.gobra",
    ),
}


def receipt(key):
    mutations, *paths = INPUTS[key]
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
    return {"inputs_sha256": line.split()[-1], "assumptions": ["TCB-4"]}


if __name__ == "__main__":
    import sys

    print(receipt(sys.argv[1]))
