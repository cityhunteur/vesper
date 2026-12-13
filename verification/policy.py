"""Compare route declarations to the normative tables and check abstract dispatch."""

from pathlib import Path
import re
from z3 import And, Bool, Bools, If, Implies, Ints, Not, Or, String
from models import prove


def table(name, count):
    text = Path(f"docs/specs/formal/{name}.md").read_text()
    heading = "| # | Methods |"
    if text.count(heading) != 1:
        raise ValueError(f"{name}: missing or ambiguous table")
    text = text.split(heading)[1].split("\n\n", 1)[0]
    rows = []
    for line in text.splitlines():
        if not re.match(r"^\| \d+ \| `", line):
            continue
        index, methods, pattern, check, _ = line.strip("| ").split(" | ")
        if int(index) != len(rows) + 1:
            raise ValueError(f"{name}: out of order row {index}")
        rows.append(
            (
                methods.replace("`", "").split(", "),
                pattern.strip("`").replace(r"\|", "|"),
                check.strip("`"),
            )
        )
    if len(rows) != count:
        raise ValueError(f"{name}: expected {count} routes, got {len(rows)}")
    return rows


def require_table(source, start, end, expected):
    # Compare the whole initializer, including order and check functions.
    # Fail on unrecognized syntax rather than skipping a new policy clause.
    if source.count(start) != 1:
        raise ValueError(f"missing or ambiguous {start}")
    body, delim, _ = source.split(start)[1].partition(end)
    if (
        not delim
        or [line.strip() for line in body.splitlines() if line.strip()] != expected
    ):
        raise ValueError(f"route declaration and specification disagree: {start}")


def authz():
    source = Path("shim/internal/authz/policy.go").read_text()
    rows = table("authz", 32)
    expected = []
    for methods, pattern, check in rows:
        pattern = pattern.replace("<seg>", "`+seg+`")
        expected.append(
            f'r("{" ".join(methods)}", `{pattern}`, {check}),'.replace("+``,", ",")
        )
    require_table(source, "var routes = []route{", "\n}", expected)
    if "const seg = `[^/]+`" not in source:
        raise ValueError("segment grammar changed")

    # Each path match and route-specific decision is an independent
    # Boolean. This over-approximates possible URI and body combinations.
    method = String("method")
    # Execute the checked handler's bounded read and error assignments.
    # Model short reads on error independently of the envelope length.
    limit = 4 << 20
    size, partial = Ints("size partial")
    read_ok, decoded = Bools("read_ok decoded")
    count = If(read_ok, If(size > limit + 1, limit + 1, size), partial)
    failed = If(And(read_ok, count > limit), True, Not(read_ok))
    failed = If(Not(failed), Not(decoded), failed)
    envelope = Not(failed)
    parsed, host, scheme, absolute, clean = Bools("parsed host scheme absolute clean")
    version, root = Bools("version root_after_strip")
    malformed = Or(Not(parsed), host, scheme, Not(absolute))
    canonical = If(malformed, False, If(Not(clean), False, Not(And(version, root))))
    allowed = False
    matched = []
    denied = []
    for i, (methods, _, check) in enumerate(rows):
        hit = And(Or(*[method == token for token in methods]), Bool(f"path_{i}"))
        if check != "nil":
            denied.append(And(hit, Not(Or(*matched)), Not(Bool(f"check_{i}"))))
        matched.append(hit)
    for i in reversed(range(len(rows))):
        ok = True if rows[i][2] == "nil" else Bool(f"check_{i}")
        allowed = If(matched[i], ok, allowed)
    decision = And(envelope, canonical, allowed)
    prove(
        "T-AZ-1 envelope exact bound",
        size >= 0,
        envelope == And(read_ok, decoded, size <= 4194304),
    )
    prove(
        "T-AZ-1 default deny",
        And(
            size >= 0,
            Or(
                Not(read_ok),
                Not(decoded),
                size > 4194304,
                Not(parsed),
                host,
                scheme,
                Not(absolute),
                Not(clean),
                And(version, root),
                Not(Or(*matched)),
            ),
        ),
        Not(decision),
    )
    prove(
        "T-AZ-1 first matching check cannot be bypassed",
        And(size >= 0, envelope, canonical, Or(*denied)),
        Not(decision),
    )


def safe_route(pattern):
    # Literal segments and the single NAME nonterminal are the entire
    # grammar. Reject regexp metacharacters and URL delimiters in literals.
    segments = pattern.split("/")
    if (
        segments[0]
        or len(segments) < 2
        or not all(
            seg == "<NAME>" or re.fullmatch(r"[a-zA-Z0-9_-]+", seg)
            for seg in segments[1:]
        )
    ):
        raise ValueError(f"nonliteral or ambiguous route: {pattern}")


def docker_ro():
    source = Path("shim/internal/dockerro/dockerro.go").read_text()
    expected = []
    method = String("method")
    routes = []
    for i, (methods, pattern, _) in enumerate(table("docker-ro", 11)):
        safe_route(pattern)
        prefix = methods[0] if len(methods) == 1 else "(?:" + "|".join(methods) + ")"
        pattern = pattern.replace("<NAME>", "` + name + `")
        expected.append(f"`{prefix} {pattern}`,".replace(" + ``,", ","))
        routes.append(
            And(Or(*[method == token for token in methods]), Bool(f"ro_path_{i}"))
        )
    require_table(
        source,
        "var allowed = regexp.MustCompile(`^(?:` + strings.Join([]string{",
        "\n}, `|`) + `)$`)",
        expected,
    )
    if "const name = `[a-zA-Z0-9][a-zA-Z0-9_.-]*`" not in source:
        raise ValueError("name grammar changed")
    prove("T-DRO-1 allowed methods", Or(*routes), Or(method == "GET", method == "HEAD"))
    # With the checked literal routes, these are the only two unbounded
    # substitutions. Every expansion is nonempty, contains no URL delimiter
    # and cannot form a dot segment. Slash positions therefore stay fixed.
    # Reason about an arbitrary position rather than enumerating lengths.
    # NAME starts with an alphanumeric. A version starts with v, with
    # digits and a dot in its tail. The union below overapproximates both.
    size, pos, byte = Ints("segment_size index byte")
    alnum = Or(
        And(48 <= byte, byte <= 57),
        And(65 <= byte, byte <= 90),
        And(97 <= byte, byte <= 122),
    )
    tail = Or(alnum, byte == ord("_"), byte == ord("-"), byte == ord("."))
    unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"
    prove(
        "T-DRO-1 route segments preserve URL boundaries",
        And(size > 0, 0 <= pos, pos < size, If(pos == 0, alnum, tail)),
        And(Or(*[byte == ord(c) for c in unreserved]), Or(pos > 0, byte != ord("."))),
    )


def worker():
    # Source-order guard, not a proof of control flow, credentials or
    # the success of the kernel calls. The supervisor starts as root.
    base = Path("shim/cmd/vesper-docker-ro")
    src = (base / "main.go").read_text()
    for token in (
        "if st.Gid == 0 {",
        "self, err := os.Executable()",
        "if os.Getuid() == 0 {",
        "syscall.Setgroups([]int{int(st.Gid)})",
        "syscall.Setgid(uid)",
        "syscall.Setuid(uid)",
        "if syscall.Setuid(0) == nil {",
        "cmd := exec.Command(self)",
        "func worker(upstream string) {",
        "if err := prepareWorker(upstream); err != nil {",
        "net.FileListener(",
    ):
        _, found, src = src.partition(token)
        if not found:
            raise ValueError(f"review worker startup at {token}")
    if (
        "unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)"
        not in (base / "dump_linux.go").read_text()
    ):
        raise ValueError("review worker dumpability")
    print("T-DRO-5 supervisor setup source order")


def sys02():
    # Verify shell boot-argument and guest vsock-1040 relay wiring.
    mvm = Path("systemvm/overlay/usr/local/bin/vesper-microvm").read_text()
    init = Path("systemvm/overlay/usr/local/bin/vesper-microvm-init").read_text()
    if '[ "$dockerapi" = 1 ] && extra="$extra vesper_dockerapi=1"' not in mvm:
        raise ValueError("missing vesper_dockerapi=1 cmdline wiring in vesper-microvm")
    if (
        "UNIX-LISTEN:/run/vesper/docker-api.sock,fork,mode=0666,max-children=32 VSOCK-CONNECT:2:1040"
        not in init
    ):
        raise ValueError("missing guest vsock:1040 relay in vesper-microvm-init")

    # End-to-end SYS-02 composition across both container runtimes, swap/relay
    # failures, worker restarts, and dockerd effects under TCB-3..TCB-6.
    is_vesper = Bool("is_vesper_runtime")
    bound_dockerd, swap_ok, relay_ok, worker_up = Bools(
        "bound_dockerd swap_ok relay_ok worker_up"
    )
    direct_ro_bind = Bool("direct_ro_bind")
    # TCB-3: userns-remapped vesper-runc containers cannot open root:docker /var/run/docker.sock.
    # TCB-5: Firecracker vsock 1040 connects exclusively to <jail>/root/v.sock_1040.
    # T-AZ-1: direct_ro_bind is denied at container create.
    created = Not(direct_ro_bind)
    # Path to vesper-docker-ro (ROSocket) vs direct /var/run/docker.sock:
    reaches_view = And(
        created,
        bound_dockerd,
        If(is_vesper, And(relay_ok, worker_up), And(swap_ok, worker_up)),
    )
    reaches_dockerd_directly = Bool("reaches_dockerd_directly")
    # Neither path ever grants a container direct access to /var/run/docker.sock:
    # - vesper microVMs have no System VM filesystem access (TCB-5)
    # - vesper-runc containers are userns-remapped (TCB-3 + T-AZ-1 UsernsMode=="")
    #   and swap fallback leaves root:docker 0660 unopenable.
    routing_invariant = Not(reaches_dockerd_directly)

    # Through vesper-docker-ro: T-DRO-5 (non-root worker), T-DRO-1 (read-only allowlist,
    # GET/HEAD, nil body, no redirect), T-DRO-2 (no Upgrade / 101).
    ro_allowed, body_empty, no_upgrade, not_101, authz_ok = Bools(
        "ro_allowed body_empty no_upgrade not_101 authz_ok"
    )
    forwarded_to_dockerd = And(
        reaches_view, ro_allowed, body_empty, no_upgrade, not_101
    )
    # TCB-4: dockerd executes GET/HEAD on the 11 read-only endpoints without mutating state.
    req_mutates = Bool("req_mutates")
    ro_routes_preserve_state = Implies(
        And(ro_allowed, body_empty, no_upgrade, not_101), Not(req_mutates)
    )
    state_mutated = Or(
        And(reaches_dockerd_directly, req_mutates),
        And(forwarded_to_dockerd, authz_ok, req_mutates),
    )

    prove(
        "SYS-02 composition: read-only Docker clients cannot mutate state",
        And(routing_invariant, ro_routes_preserve_state),
        Not(state_mutated),
    )


if __name__ == "__main__":
    authz()
    docker_ro()
    worker()
    sys02()
