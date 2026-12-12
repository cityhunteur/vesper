"""Verify executable Go source including its inline Gobra contracts."""

import hashlib
from pathlib import Path
import shutil
import subprocess
import tempfile

from toolchain import TOOLS, JAR, gobra

SOURCE = Path("shim/internal/udpframe/codec.go")
OUT = Path("target/verification")


def check(jar, path, mutant):
    z3 = shutil.which("z3")
    if not z3:
        raise SystemExit("Activate the z3-solver environment first")
    result = subprocess.run(
        [
            "java",
            "-XX:ActiveProcessorCount=4",
            "-Xss32m",
            "-Xmx3g",
            "-jar",
            jar,
            "--overflow",
            "--z3Exe",
            z3,
            "-i",
            path,
        ],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        timeout=150,
    )
    log = result.stdout
    print(log, flush=True)
    if mutant:
        ok = (
            result.returncode == 1
            and "Gobra found 1 error." in log
            and "Postcondition might not hold" in log
            and "Assertion ok ==" in log
        )
    else:
        ok = (
            result.returncode == 0
            and "Gobra found 0 errors." in log
            and "Verifying package" in log
        )
    if not ok:
        raise SystemExit("unexpected Gobra result")
    print("Go admission mutant rejected" if mutant else "Go codec verified")


if __name__ == "__main__":
    TOOLS.mkdir(parents=True, exist_ok=True)
    OUT.mkdir(parents=True, exist_ok=True)
    jar = gobra()
    source = SOURCE.read_text()
    if source.count("n <= MaxPayload") != 1:
        raise SystemExit("review the Go admission negative control")
    check(jar, SOURCE, False)
    with tempfile.TemporaryDirectory(dir=OUT) as tmp:
        mutant = Path(tmp) / SOURCE.name
        mutant.write_text(source.replace("n <= MaxPayload", "n <= MaxPayload + 1"))
        check(jar, mutant, True)
    print("Gobra", JAR, "source", hashlib.sha256(source.encode()).hexdigest())
