"""Check warm guest interleavings at the tmpfs operations of T-SHM-1."""

from hashlib import sha256
from pathlib import Path
import subprocess

CONSOLE = Path("shim/cmd/vesper-console")


def bindings():
    startup = Path("systemvm/overlay/usr/local/bin/vesper-microvm-init")
    anchors = {
        startup: [
            "  : > /run/vesper-warm-standby\n  exec /sbin/tini-static -- /usr/bin/vesper-console serve --warm-standby\n"
        ],
        CONSOLE / "main_linux.go": [
            'warm := len(os.Args) > 2 && os.Args[2] == "--warm-standby"\n\t\tif err := serveControl(warm); err != nil {'
        ],
        CONSOLE / "configure_linux.go": [
            'configureLockPath = "/run/vesper-configure.lock"',
            'configuredPath    = "/run/vesper-configured"',
        ],
    }
    for path in [
        *anchors,
        CONSOLE / "markers.go",
        CONSOLE / "once.go",
        CONSOLE / "serve_linux.go",
        Path("verification/configuration.gobra"),
        Path("verification/standby/main.go"),
        Path(__file__).relative_to(Path.cwd()),
    ]:
        if any(path.read_text().count(item) != 1 for item in anchors.get(path, [])):
            raise ValueError(f"review standby startup in {path}")
        yield f"{path} {sha256(path.read_bytes()).hexdigest()}"


def check_dispatch(output):
    replay = subprocess.check_output(
        ["go", "run", "../verification/standby/main.go"], cwd="shim", text=True
    )
    proof = list(bindings())
    if replay.strip() != "T-SHM-1 dispatch checked, four mutations rejected" or any(
        output.splitlines().count(item) != 1 for item in [*proof, replay.strip()]
    ):
        raise ValueError("missing or stale T-SHM-1 proof bindings")
    return {
        "inputs_sha256": sha256("\n".join(proof).encode()).hexdigest(),
        "assumptions": ["TCB-7"],
    }


def standby():
    from z3 import And, Bools, If, Implies, Ints, Not

    from models import prove

    # Before accepting clients, the guest reserves its claim. cfgMu
    # serializes attempts and mount operations. RUN can observe any step.
    idle, aborted, armed, applying, publishing, failed, ready = range(7)
    pc, count = Ints("pc count")
    lock, pending, marker, open_ok, close_ok, setup_ok, link_ok, stat_ok = Bools(
        "lock pending marker open_ok close_ok setup_ok link_ok stat_ok"
    )

    def invariant(p, n, held, token, visible):
        return And(
            p >= idle,
            p <= ready,
            Implies(p >= armed, held),
            Implies(p == idle, Not(held)),
            token == (p == armed),
            visible == (p == ready),
            n == If(p >= applying, 1, 0),
        )

    init = And(pc == idle, count == 0, Not(lock), Not(pending), Not(marker))
    inv = invariant(pc, count, lock, pending, marker)
    prove("T-SHM-1 fresh guest", init, inv)
    boot_ok = And(open_ok, close_ok)
    steps = {
        "arm before listen": (
            pc == idle,
            If(boot_ok, armed, aborted),
            0,
            open_ok,
            boot_ok,
            False,
        ),
        "consume before validation": (
            pending,
            applying,
            count + 1,
            lock,
            False,
            marker,
        ),
        "guest setup or bad request": (
            pc == applying,
            If(setup_ok, publishing, failed),
            count,
            lock,
            pending,
            marker,
        ),
        "atomic publication": (
            pc == publishing,
            If(link_ok, ready, failed),
            count,
            lock,
            pending,
            link_ok,
        ),
        "retry or interruption": (Not(pending), pc, count, lock, pending, marker),
    }
    for name, (enabled, p, n, held, token, visible) in steps.items():
        prove(
            f"T-SHM-1 {name}",
            And(inv, enabled),
            And(
                invariant(p, n, held, token, visible),
                Implies(
                    pc == failed,
                    And(p == failed, held, Not(visible), Not(token), n == count),
                ),
                Implies(pc == aborted, p == aborted),
            ),
        )
    prove(
        "T-SHM-1 warm RUN and EXEC",
        And(inv, marker, stat_ok),
        And(pc == ready, count == 1, lock),
    )
    prove(
        "T-SHM-1 preclaim errors cannot serve",
        And(inv, pc == aborted),
        And(Not(pending), Not(marker), count == 0),
    )
    # Regression witness for the previous create-then-close implementation.
    # A successful create made the marker visible even when close failed.
    prove(
        "T-SHM-1 old close failure",
        And(inv, pc == publishing, Not(close_ok)),
        Not(invariant(failed, count, lock, pending, True)),
    )


if __name__ == "__main__":
    for binding in bindings():
        print(binding)
    standby()
