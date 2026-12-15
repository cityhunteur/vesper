"""Verify executable Go source including its inline Gobra contracts."""

import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import signal
import stat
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
    "authz": (
        "internal/authz/decision.go",
        None,
        "return !owned && !vesperStored",
        "return !owned",
        "Assertion ok ==",
    ),
    "ext4": (
        "cmd/vesper-console/ext4_check.go",
        None,
        "if readOnly && dirty {",
        "if false {",
        "Assertion ok ==",
    ),
    "ports_policy": (
        "internal/task/ports_policy.go",
        None,
        "if guestKnows && !releaseOK {",
        "if false {",
        "Assertion ok ==",
    ),
}
OUT = Path("target/verification")


def _deterministic_z3(tmp_dir):
    z3 = shutil.which("z3")
    if not z3:
        raise SystemExit("Activate the z3-solver environment first")
    wrapper = Path(tmp_dir) / "z3-deterministic"
    wrapper.write_text(f'#!/bin/sh\nexec "{z3}" smt.random_seed=0 "$@"\n')
    wrapper.chmod(wrapper.stat().st_mode | stat.S_IXUSR)
    return str(wrapper)


def _run_once(command, timeout=150):
    proc = subprocess.Popen(
        command,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        start_new_session=True,
    )
    try:
        stdout, _ = proc.communicate(timeout=timeout)
        return proc.returncode, stdout
    except subprocess.TimeoutExpired as error:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        try:
            tail, _ = proc.communicate(timeout=5)
        except subprocess.TimeoutExpired:
            tail = ""
        partial = error.stdout or ""
        if isinstance(partial, bytes):
            partial = partial.decode(errors="replace")
        error.output = partial + (tail or "")
        raise
    finally:
        # Reap any lingering child (e.g. z3) in the session process group.
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass


def check(jar, paths, violation=None, tmp_dir=None):
    z3_exe = _deterministic_z3(tmp_dir or paths[0].parent)
    command = [
        "java",
        # Two JVM cores prevent Akka/Silicon I/O thread starvation on Java 25
        # while sequential parsing/typechecking and a fixed Z3 seed keep runs
        # deterministic without weakening any proof obligation.
        "-XX:ActiveProcessorCount=2",
        "-Xss32m",
        "-Xmx3g",
        "-jar",
        str(jar),
        "--overflow",
        "--parseAndTypeCheckMode",
        "SEQUENTIAL",
        "--assertTimeout",
        "30000",
        "--packageTimeout",
        "45s",
        "--z3Exe",
        z3_exe,
        "-i",
        *map(str, paths),
    ]
    last_timeout = None
    for attempt in (1, 2):
        try:
            returncode, log = _run_once(command, timeout=90)
        except subprocess.TimeoutExpired as error:
            last_timeout = error
            print(error.output or "", flush=True)
            if attempt == 1:
                print(
                    "Gobra timed out (transient JVM/Silicon stall); retrying once with clean process group",
                    flush=True,
                )
            continue
        if attempt == 1 and "timed out after" in log:
            print(
                "Gobra package timed out (transient JVM/Silicon stall); retrying once with clean process group",
                flush=True,
            )
            continue
        break
    else:
        if last_timeout is not None:
            raise last_timeout
    print(log, flush=True)
    if violation:
        ok = (
            returncode == 1
            and "Gobra found 1 error." in log
            and "Postcondition might not hold" in log
            and violation in log
        )
    else:
        ok = (
            returncode == 0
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
        check(jar, paths, tmp_dir=tmp)
        print(f"Go {name} verified")
        file.write_text(source.replace(before, after))
        check(jar, paths, violation, tmp_dir=tmp)
        print(f"Go {name} mutant rejected")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("check", choices=CHECKS)
    run(parser.parse_args().check)
