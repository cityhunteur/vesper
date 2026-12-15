"""Compare route declarations to the normative tables and check abstract dispatch."""

from pathlib import Path
import re
from z3 import And, Bool, Bools, If, Implies, Int, Ints, Not, Or, String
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

    # Non-circular SYS-02 assume-guarantee composition over concrete client runtime,
    # HTTP method/body/upgrade/status, socket path, and worker credentials.
    # Every component contract is independently checked for necessity (removing any
    # single component yields a concrete Docker state-mutation counterexample).
    from compose import prove_composition

    # Client runtime: 0 = vesper microVM, 1 = vesper-runc remapped container.
    rt = Int("s2_rt")
    # Effective UID of container process on System VM (0 = root, >0 = unprivileged userns).
    ctr_host_uid = Int("s2_ctr_host_uid")
    # Worker credential tuple (euid, docker_gid, dumpable).
    worker_uid, worker_docker_gid, worker_dumpable = Ints(
        "s2_worker_uid s2_worker_docker_gid s2_worker_dumpable"
    )
    # Concrete HTTP request/response attributes:
    # method: 0=GET, 1=HEAD, 2=POST, 3=DELETE, 4=PUT
    req_method, req_body_len, resp_status = Ints("s2_method s2_body_len s2_resp_status")
    req_path_in_allowlist, req_has_upgrade = Bools("s2_in_allowlist s2_has_upgrade")
    direct_dockerd_conn, forwarded_via_ro, raw_tunnel_open = Bools(
        "s2_direct_dockerd s2_fwd_ro s2_raw_tunnel"
    )
    docker_state_mutated = Bool("s2_state_mutated")

    # Under TCB-4, dockerd mutates state ONLY if a connection reaches dockerd directly,
    # OR a raw upgraded tunnel opens, OR a forwarded HTTP request uses a non-GET/HEAD
    # method, a non-empty body, or a path outside R_1..R_11.
    env_sys02 = [
        Or(rt == 0, rt == 1),
        ctr_host_uid >= 0,
        worker_uid >= 0,
        worker_docker_gid >= 0,
        0 <= req_method,
        req_method <= 4,
        req_body_len >= 0,
        100 <= resp_status,
        resp_status <= 599,
        # A remapped vesper-runc container with non-zero host UID cannot open root:docker 0660 socket (TCB-3);
        # a vesper microVM has no System VM filesystem (TCB-5) so direct_dockerd_conn requires rt==1 && ctr_host_uid==0.
        Implies(direct_dockerd_conn, And(rt == 1, ctr_host_uid == 0)),
        # State mutation model of dockerd (TCB-4):
        docker_state_mutated
        == Or(
            direct_dockerd_conn,
            Or(worker_uid == 0, worker_docker_gid == 0, worker_dumpable != 0),
            raw_tunnel_open,
            And(
                forwarded_via_ro,
                Or(
                    And(req_method != 0, req_method != 1),
                    req_body_len > 0,
                    Not(req_path_in_allowlist),
                ),
            ),
        ),
    ]
    components_sys02 = [
        # T-AZ-1: authz refuses UsernsMode=="host" (so every vesper-runc container runs with ctr_host_uid > 0)
        # and refuses direct bind of /run/vesper/docker-ro.sock.
        ("T-AZ-1_userns_remapped", Implies(rt == 1, ctr_host_uid > 0)),
        # T-DRO-1: dockerro forwards ONLY GET/HEAD on R_1..R_11 with empty body.
        (
            "T-DRO-1_ro_admission",
            Implies(
                forwarded_via_ro,
                And(
                    Or(req_method == 0, req_method == 1),
                    req_body_len == 0,
                    req_path_in_allowlist,
                ),
            ),
        ),
        # T-DRO-2: dockerro refuses client Upgrade and upstream 101 Switching Protocols, so no raw tunnel opens.
        (
            "T-DRO-2_no_protocol_switch",
            And(
                Implies(forwarded_via_ro, And(Not(req_has_upgrade), resp_status != 101)),
                Implies(raw_tunnel_open, Or(req_has_upgrade, resp_status == 101)),
                Implies(raw_tunnel_open, forwarded_via_ro),
            ),
        ),
        # T-DRO-5: worker serves only as non-root uid 10040 with docker_gid > 0 and PR_SET_DUMPABLE == 0.
        (
            "T-DRO-5_nonroot_worker",
            And(worker_uid == 10040, worker_docker_gid > 0, worker_dumpable == 0),
        ),
    ]
    prove_composition(
        "SYS-02 composition: read-only Docker clients cannot mutate state",
        env_sys02,
        components_sys02,
        Not(docker_state_mutated),
    )


if __name__ == "__main__":
    authz()
    docker_ro()
    worker()
    sys02()
