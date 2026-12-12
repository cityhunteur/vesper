"""Check warm guest interleavings at the tmpfs operations of T-SHM-1."""

from hashlib import sha256
from pathlib import Path

CONSOLE = Path("shim/cmd/vesper-console")


def sources():
    # These anchors detect drift at the boundary of the Gobra proof. They
    # do not substitute for verification of the kernel or CLI dispatch.
    return {
        CONSOLE / "markers.go": (
            "os.OpenFile(c.lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)",
            "return f.Close()",
            "os.Link(c.lock, c.ready)",
        ),
        CONSOLE / "configure_linux.go": (
            'configureLockPath = "/run/vesper-configure.lock"',
            'configuredPath    = "/run/vesper-configured"',
            "lock: configureLockPath, ready: configuredPath,",
            "personalize: func() error { return personalizeGuest(r) }",
            "return c.execute()",
        ),
        CONSOLE / "serve_linux.go": (
            "warmStandby: warmStandby,",
            'case "CONFIGURE":',
            "s.cfgMu.Lock()\n\t\tcerr := configureGuest(io.LimitReader(br, arg3))\n\t\ts.cfgMu.Unlock()",
            'case "RUN", "EXEC":',
            "if !mayStart(s.warmStandby || fileExists(warmStandbyMarker), fileExists(configuredPath)) {",
            'writeFail(conn, "start", "guest-not-configured")\n\t\t\treturn',
            "s.handleRun(conn, br, op, port, dir, int(arg3), arg4 == 1)",
        ),
    }


def bindings():
    for path, markers in sources().items():
        src = path.read_text()
        for marker in markers:
            if src.count(marker) != 1:
                raise ValueError(f"review {path} at {marker!r}")
            src = src.split(marker, 1)[1]
        yield f"{path} {sha256(path.read_bytes()).hexdigest()}"


def standby():
    from z3 import And, Bools, If, Implies, Ints, Not, Or

    from models import prove

    # A claim is atomic. Concurrent losers, pre-claim errors and requests
    # rejected by framing have no effect. The owner may pause indefinitely
    # after any step. Observations by RUN and EXEC never change the state.
    idle, claimed, applying, publishing, failed, ready = range(6)
    pc, count = Ints("pc count")
    lock, marker, open_ok, close_ok, setup_ok, link_ok, stat_ok = Bools(
        "lock marker open_ok close_ok setup_ok link_ok stat_ok"
    )

    def invariant(p, n, held, visible):
        return And(
            p >= idle,
            p <= ready,
            held == (p != idle),
            visible == (p == ready),
            n >= 0,
            n <= 1,
            Implies(Or(p == idle, p == claimed), n == 0),
            Implies(Or(p == applying, p == publishing, p == ready), n == 1),
        )

    init = And(pc == idle, count == 0, Not(lock), Not(marker))
    inv = invariant(pc, count, lock, marker)
    prove("T-SHM-1 fresh guest", init, inv)
    steps = {
        "exclusive claim": (
            Not(lock),
            If(open_ok, claimed, idle),
            count,
            open_ok,
            marker,
        ),
        "close before setup": (
            pc == claimed,
            If(close_ok, applying, failed),
            If(close_ok, count + 1, count),
            lock,
            marker,
        ),
        "guest setup": (
            pc == applying,
            If(setup_ok, publishing, failed),
            count,
            lock,
            marker,
        ),
        "atomic publication": (
            pc == publishing,
            If(link_ok, ready, failed),
            count,
            lock,
            link_ok,
        ),
        "retry or interruption": (lock, pc, count, lock, marker),
    }
    for name, (enabled, p, n, held, visible) in steps.items():
        prove(
            f"T-SHM-1 {name}",
            And(inv, enabled),
            And(
                invariant(p, n, held, visible),
                Implies(pc == failed, And(p == failed, held, Not(visible), n == count)),
            ),
        )
    prove(
        "T-SHM-1 warm RUN and EXEC",
        And(inv, marker, stat_ok),
        And(pc == ready, count == 1, lock),
    )
    # Regression witness for the previous create-then-close implementation.
    # A successful create made the marker visible even when close failed.
    prove(
        "T-SHM-1 old close failure",
        And(inv, pc == publishing, Not(close_ok)),
        Not(invariant(failed, count, lock, True)),
    )


if __name__ == "__main__":
    for binding in bindings():
        print(binding)
    standby()
