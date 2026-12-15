"""Run finite models and demand invariant-specific counterexamples."""

import hashlib
from pathlib import Path
import subprocess
import tempfile

JAR = Path("target/formal-tools/tla2tools.jar")
SHA = "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"


def check(model, guard, invariant, *, mutant_only=False, temporal=False):
    base = Path(__file__).parent / model
    config = base.with_suffix(".cfg").read_text()
    line = f"{guard} = TRUE"
    if config.count(line) != 1:
        raise ValueError(f"missing guard {line}")
    for remove_guard in (False, True):
        if mutant_only and not remove_guard:
            continue
        name = model + (f"-{guard}-mutant" if remove_guard else "")
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp)
            cfg = path / f"{model}.cfg"
            cfg.write_text(
                config.replace(line, f"{guard} = FALSE") if remove_guard else config
            )
            tla = path / f"{model}.tla"
            tla.write_bytes(base.with_suffix(".tla").read_bytes())
            result = subprocess.run(
                [
                    "java",
                    "-cp",
                    str(JAR.resolve()),
                    "tlc2.TLC",
                    "-workers",
                    "1",
                    "-metadir",
                    str(path / "states"),
                    "-config",
                    cfg.name,
                    tla.name,
                ],
                cwd=tmp,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
                timeout=120,
            )
        out = result.stdout
        Path(f"target/verification/{name}.log").write_text(out)
        if remove_guard:
            if temporal:
                passed = result.returncode in (11, 12, 13) and (
                    "Temporal properties were violated." in out
                    or "Deadlock reached." in out
                )
            else:
                passed = (
                    result.returncode == 12
                    and f"Invariant {invariant} is violated" in out
                )
        else:
            passed = (
                result.returncode == 0 and "Model checking completed. No error" in out
            )
        if not passed:
            raise SystemExit(
                f"{name}: unexpected TLC result {result.returncode}\n{out}"
            )
        print(
            name,
            "expected temporal counterexample"
            if (remove_guard and temporal)
            else ("expected counterexample" if remove_guard else "passed"),
            next(line for line in out.splitlines() if "distinct states found" in line),
        )


if __name__ == "__main__":
    if hashlib.sha256(JAR.read_bytes()).hexdigest() != SHA:
        raise SystemExit("TLC archive digest mismatch")
    check("Lifecycle", "CheckLinks", "SingleWriter")
    check("Ownership", "EnforceCreate", "Disjoint")
    check("Session", "RequireRelease", "NoAlias")
    check("Session", "KeepAmbiguous", "Preserve", mutant_only=True)
    check("Progress", "GraceReclaims", "StreamReclamation", temporal=True)
    check("Progress", "EnforceStreamCap", "FiniteProgress", mutant_only=True, temporal=True)
    check("Progress", "EnforceControlReserve", "ControlProgress", mutant_only=True, temporal=True)
    check("Progress", "EnforceLockOrder", "LockProgress", mutant_only=True, temporal=True)
    check("Progress", "EnforceDeadline", "DeadlineBound", mutant_only=True, temporal=False)
