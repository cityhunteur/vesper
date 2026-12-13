"""Verify executable Go source including its inline Gobra contracts."""

import argparse
import hashlib
import re
from pathlib import Path
import shutil
import subprocess
import tempfile

from toolchain import TOOLS, JAR, gobra

# Source, companion proof (if any), and a targeted negative control.
CHECKS = {
    "codec": (
        "internal/udpframe/codec.go",
        None,
        "n <= MaxPayload",
        "n <= MaxPayload + 1",
        "Assertion ok ==",
    ),
    "worker": (
        "cmd/vesper-docker-ro/identity.go",
        None,
        "count == 1 && supplementary == docker && docker > 0\n}",
        "count == 1 && supplementary == docker\n}",
        "Assertion ok ==",
    ),
    "policy": (
        "internal/dockerro/admission.go",
        None,
        "if length != 0 || transfers > 0",
        "if length > 0 || transfers > 0",
        "decision ==",
    ),
    "standby": (
        "cmd/vesper-console/once.go",
        "configuration.gobra",
        "return c.publish()",
        "return nil",
        "c.ready == (err == nil)",
    ),
    "sizing": (
        "internal/bundle/memory.go",
        "memory.gobra",
        "return m + m%2",
        "return m",
        "m%2 == 0 might not hold",
    ),
}
OUT = Path("target/verification")


def check(jar, paths, violation=None):
    z3 = shutil.which("z3")
    if not z3:
        raise SystemExit("Activate the z3-solver environment first")
    command = [
        "java",
        # Limit JVM parallelism to reduce timing variance on the
        # quantified UDP payload proof. Keep the full solver checks.
        "-XX:ActiveProcessorCount=1",
        "-Xss32m",
        "-Xmx3g",
        "-jar",
        jar,
        "--overflow",
        "--z3Exe",
        z3,
        "-i",
        *paths,
    ]
    try:
        result = subprocess.run(
            command,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            timeout=150,
        )
    except subprocess.TimeoutExpired as error:
        print((error.stdout or b"").decode(errors="replace"), flush=True)
        raise
    log = result.stdout
    print(log, flush=True)
    if violation:
        ok = (
            result.returncode == 1
            and "Gobra found 1 error." in log
            and "Postcondition might not hold" in log
            and violation in log
        )
    else:
        ok = (
            result.returncode == 0
            and "Gobra found 0 errors." in log
            and "Verifying package" in log
        )
    if not ok:
        raise SystemExit("unexpected Gobra result")


def run(name):
    TOOLS.mkdir(parents=True, exist_ok=True)
    OUT.mkdir(parents=True, exist_ok=True)
    jar = gobra()
    path, companion, before, after, violation = CHECKS[name]
    src = Path("shim") / path
    with tempfile.TemporaryDirectory(dir=OUT) as tmp:
        # Gobra requires package members in one directory. Copy the
        # source byte-for-byte, without interpreting Go annotations.
        file = Path(tmp) / src.name
        shutil.copyfile(src, file)
        paths = [file]
        if companion:
            paths.append(Path(tmp) / companion)
            shutil.copyfile(Path("verification") / companion, paths[-1])
        print("Gobra jar", JAR)
        for item in paths:
            if re.search(
                r"\b(trusted|assume|inhale)\b|decreases\s*_", item.read_text()
            ):
                raise ValueError(f"unexpected proof assumption in {item.name}")
            print(item.name, hashlib.sha256(item.read_bytes()).hexdigest())
        source = file.read_text()
        if source.count(before) != 1:
            raise ValueError(f"review the {name} negative control")
        check(jar, paths)
        print(f"Go {name} verified")
        file.write_text(source.replace(before, after))
        check(jar, paths, violation)
        print(f"Go {name} mutant rejected")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("check", choices=CHECKS)
    run(parser.parse_args().check)
