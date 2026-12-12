"""Check mathematical obligations by searching for counterexamples with Z3.

Each precondition needs a witness. Unknown, timeout and a satisfiable
negation are failures. The formulae are models, not lifted Go or shell.
"""

from graphlib import TopologicalSorter
from pathlib import Path
import re

from oom import adjustments
from z3 import (
    And,
    Array,
    BitVecSort,
    Bool,
    If,
    Implies,
    Int,
    Ints,
    IntSort,
    Not,
    Or,
    Select,
    Solver,
    sat,
    unsat,
)


def prove(label, requires, ensures):
    solver = Solver()
    solver.set(timeout=15000)
    solver.add(requires)
    if solver.check() != sat:
        raise ValueError(f"{label}: preconditions have no demonstrated witness")
    solver.add(Not(ensures))
    result = solver.check()
    if result != unsat:
        reason = solver.model() if result == sat else solver.reason_unknown()
        raise ValueError(f"{label}: {result} {reason}")
    print(f"proved (model) {label}")


def sizing():
    # memadmit.md §3.1, positive 1-byte through 1-TiB limits.
    unit = 1 << 20
    v, limit, w, higher = Ints("v limit w higher")

    def size(cpu, length):
        extra = 8 * (cpu - 1)
        rounded = (length + unit - 1) / unit
        base = rounded + 160 + (rounded + 31) / 32 + extra
        high = If(base > 2048, base + 112, base)
        floor = 256 + extra
        machine = If(high > floor, high, floor)
        return machine + machine % 2, [
            cpu - 1,
            extra,
            length + unit,
            rounded,
            rounded + 31,
            base,
            base + 112,
            floor,
            machine + 1,
        ]

    m, intermediates = size(v, limit)
    domain = And(1 <= v, v <= 32, 1 <= limit, limit <= 1 << 40)
    prove(
        "T-MEM-4 range, evenness and signed 64-bit arithmetic",
        domain,
        And(
            m >= 256 + 8 * (v - 1),
            m % 2 == 0,
            *[And(0 <= x, x < 1 << 63) for x in intermediates],
        ),
    )
    prove(
        "T-MEM-4 monotonicity in both inputs",
        And(domain, v <= w, w <= 32, limit <= higher, higher <= 1 << 40),
        m <= size(w, higher)[0],
    )


def ledger():
    # memadmit.md §4. The unmodified entries are summarized by (c,o,s,v).
    # Add a booking for either owner, or remove it. Replacing an expired
    # entry composes removal and admission. Rename preserves these totals.
    budget, c, o, s, v, book, outside, reserve = Ints(
        "budget c o s v book outside reserve"
    )
    shim = Bool("shim")

    def align(x):
        return (x / 65536) * 65536

    def valid(total, out, rs, rv):
        return And(
            0 <= out,
            0 <= rs,
            0 <= rv,
            out + rs + rv <= total,
            total <= budget,
            align(budget - out) > 0,
        )

    booking = And(outside >= 0, reserve >= 0, outside + reserve <= book)
    new = (c + book, o + outside, s + If(shim, reserve, 0), v + If(shim, 0, reserve))
    prove("T-MEM-1 empty ledger", budget >= 65536, valid(0, 0, 0, 0))
    prove(
        "T-MEM-1 successful acquire",
        And(
            valid(c, o, s, v),
            booking,
            c + book <= budget,
            align(budget - o - outside) > 0,
        ),
        valid(*new),
    )
    prove(
        "T-MEM-1 remove one existing entry",
        And(valid(*new), booking, o >= 0, s >= 0, v >= 0, o + s + v <= c),
        valid(c, o, s, v),
    )
    # A refused reduction keeps the old cap. This is an observation made
    # under the ledger lock. Workloads can still allocate after the read.
    used = Int("used")
    cap = align(budget - o)
    proposed = align(budget - o - outside)
    result = If(And(proposed < cap, used > proposed), cap, proposed)
    prove(
        "T-MEM-1 preserve observed headroom on acquire",
        And(
            valid(c, o, s, v),
            booking,
            c + book <= budget,
            used >= 0,
            used <= cap,
            proposed > 0,
        ),
        And(
            used <= result,
            result <= cap,
            Implies(used + outside + 65535 <= cap, result == proposed),
        ),
    )
    top = If(align(s) + align(v) > cap, cap, align(s) + align(v))
    prove(
        "T-MEM-1 successful setup",
        valid(c, o, s, v),
        And(align(s) + align(v) <= top, top <= cap),
    )


def wire():
    # Arbitrary input bytes and arbitrary point in a stream. The adapter
    # assumptions are exact-length reads and faithful concatenation.
    n, i, available = Ints("length i available")
    payload = Array("payload", IntSort(), BitVecSort(8))
    head = Array("header", IntSort(), BitVecSort(8))
    trailer = Array("trailer", IntSort(), BitVecSort(8))

    def stream(pos):
        return If(
            pos < 7,
            Select(head, pos),
            If(pos < 7 + n, Select(payload, pos - 7), Select(trailer, pos - 7 - n)),
        )

    valid = And(0 <= n, n <= 65507)
    prove(
        "T-PRT-2 arbitrary payload byte",
        And(valid, i >= 0, i < n),
        And(stream(i + 7) == Select(payload, i), i + 7 < n + 7),
    )
    prove(
        "T-PRT-2 next frame untouched",
        And(valid, i >= 0),
        stream(7 + n + i) == Select(trailer, i),
    )
    prove(
        "T-PRT-2 truncation",
        And(valid, available >= 0),
        (available < 7 + n)
        == Or(available < 7, And(available >= 7, available - 7 < n)),
    )


def capacity():
    # One acquisition/release step with counts for a distinguished peer.
    # A finite peer can consume a slot but never decrements the stream count.
    total, streams, held, rejecting = Ints("total streams held rejecting")
    peer = Bool("peer")
    stream = Bool("stream")

    def inv(t, s, h, r):
        return And(
            0 <= s,
            s <= 48,
            s <= t,
            t <= 64,
            0 <= h,
            h <= 16,
            h <= t,
            r >= 0,
            r <= 16,
            Implies(t == s, 64 - t >= 16),
        )

    before = inv(total, streams, held, rejecting)
    prove(
        "T-DRO-3 accept",
        And(before, total < 64, Implies(peer, held < 16)),
        inv(total + 1, streams, held + If(peer, 1, 0), rejecting),
    )
    prove(
        "T-DRO-3 start stream",
        And(before, streams < total, streams < 48),
        inv(total, streams + 1, held, rejecting),
    )
    prove(
        "T-DRO-3 release stream",
        And(before, streams > 0),
        inv(total, streams - 1, held, rejecting),
    )
    prove(
        "T-DRO-3 close once",
        And(
            before,
            total > 0,
            If(peer, held > 0, held < total),
            If(stream, streams > 0, streams < total),
        ),
        inv(total - 1, streams - If(stream, 1, 0), held - If(peer, 1, 0), rejecting),
    )
    for delta in (-1, 1):
        prove(
            f"T-DRO-3 reject pool {delta:+d}",
            And(before, rejecting > 0 if delta < 0 else rejecting < 16),
            inv(total, streams, held, rejecting + delta),
        )


def locks():
    # The argument depends on the listed waits being complete. Do not
    # silently add a reverse edge when warm_drain preempts the builder.
    text = Path("docs/specs/formal/memadmit.md").read_text()
    section = text.split("Verified lock-nesting paths:")[1].split("## 7.")[0]
    chains = re.findall(r"`(L_\w+(?: -> L_\w+)+)`", section)
    graph = TopologicalSorter()
    for chain in chains:
        nodes = chain.split(" -> ")
        for earlier, later in zip(nodes, nodes[1:]):
            graph.add(later, earlier)
    order = list(graph.static_order())
    if len(chains) != 11 or set(order) != {"L_mvm", "L_wb", "L_vpd", "L_mem", "L_warm"}:
        raise ValueError(f"review lock paths: {chains}")
    print("T-MEM-2 documented blocking order", order)


def relay():
    # These are counts of permits, table entries and enqueued frames. A
    # dequeue frees the slot before I/O. In-flight frames are separate.
    rust = Path("src/ports.rs").read_text()
    host = Path("src/ports/udp.rs").read_text()
    guest = Path("shim/cmd/vesper-udp-relay/main.go").read_text()
    for source, pattern in [
        (rust, r"const MAX_CONNECTIONS_PER_PORT: usize = 64;"),
        (host, r"const MAX_FLOWS: usize = 1024;"),
        (host, r"const QUEUE: usize = 256;"),
        (host, r"mpsc::channel::<Vec<u8>>\(QUEUE\)"),
        (host, r"mpsc::channel::<Vec<u8>>\(MAX_FLOWS\)"),
        (guest, r"^\s*MaxFlows\s*= 1280\b"),
    ]:
        if len(re.findall(pattern, source, re.M)) != 1:
            raise ValueError(f"review relay capacity: {pattern}")
    t, h, g, d, c, expired = Ints("tcp host guest data close expired")

    def inv(t, h, g, d, c):
        return And(
            *[
                And(0 <= x, x <= cap)
                for x, cap in ((t, 64), (h, 1024), (g, 1280), (d, 256), (c, 1024))
            ]
        )

    valid = inv(t, h, g, d, c)

    def step(label, guard, *after):
        prove("T-PRT-3 " + label, And(valid, guard), inv(*after))

    step("acquire", t < 64, t + 1, h, g, d, c)
    step("release", t > 0, t - 1, h, g, d, c)
    # A new peer evicts exactly one live flow at capacity. A full CLOSE
    # channel terminates the session, discarding the per-session state.
    new_h = If(h < 1024, h + 1, h)
    new_c = If(h < 1024, c, c + 1)
    step("receive and evict", new_c <= 1024, t, new_h, g, If(d < 256, d + 1, d), new_c)
    step(
        "expire",
        And(0 <= expired, expired <= h, c + expired <= 1024),
        t,
        h - expired,
        g,
        d,
        c + expired,
    )
    step("reset", True, t, 0, 0, 0, 0)
    step("guest open", g < 1280, t, h, g + 1, d, c)
    step("guest close", g > 0, t, h, g - 1, d, c)
    step("host close", h > 0, t, h - 1, g, d, c)
    step("dequeue close", c > 0, t, h, g, d, c - 1)
    step("dequeue data", And(c == 0, d > 0), t, h, g, d - 1, c)


def oom():
    # Linux v6.12 mm/oom_kill.c, oom_badness(). The base is RSS, swap
    # and page table pages. Only compare two eligible, ordinary candidates
    # in the same scoring domain, with no machine integer overflow.
    total, normal, reserved, daemon = Ints("pages normal reserved daemon")
    scale = total / 1000
    unreserved_adj, reserved_adj = adjustments()
    n = normal + unreserved_adj * scale
    r = reserved + reserved_adj * scale
    d = daemon - 900 * scale
    pair = And(total >= 2000, normal >= 0, reserved >= 0)
    prove(
        "T-MEM-5 shared-cap guest scores",
        And(pair, reserved <= total),
        n > r,
    )
    domain = And(pair, daemon >= 0)
    prove(
        "T-MEM-5 sufficient base-score margins",
        And(domain, reserved - normal < 1500 * scale, daemon - reserved < 400 * scale),
        And(n > r, r > d),
    )
    prove(
        "T-MEM-5 former guest reversal corrected",
        And(pair, total == 1000000, normal == 50000, reserved == 650000),
        And(r == 150000, r > normal, n > r),
    )
    # Control services are outside the shared cap. A global score ordering
    # still fails for an eligible service with a large enough base.
    prove(
        "T-MEM-5 global service counterexample",
        And(
            domain,
            total == 1000000,
            normal == 20000,
            reserved == 50000,
            daemon == 650000,
        ),
        And(normal + reserved + daemon <= total, d > r),
    )


def dns():
    # Admission by either of the two documented DNS reply rules alone.
    # Neither traffic-control redirection nor conntrack truth is modeled.
    source = Path("systemvm/overlay/usr/local/bin/vesper-microvm").read_text()
    rules = re.findall(
        r"iptables -w -A VESPER_DNS_REPLY -p (\w+) --sport (\d+) --dport (\d+):(\d+) -m conntrack --ctstate (\w+) -j ACCEPT",
        source,
    )
    if len(rules) != 2 or source.count("-A VESPER_DNS_REPLY ") != 2:
        raise ValueError("review DNS reply rules")
    proto, sport, dport = Ints("proto sport dport")
    established = Bool("established")
    hits = []
    for name, sp, lo, hi, state in rules:
        if state != "ESTABLISHED":
            raise ValueError(state)
        hits.append(
            And(
                proto == {"udp": 17, "tcp": 6}[name],
                sport == int(sp),
                int(lo) <= dport,
                dport <= int(hi),
                established,
            )
        )
    valid = And(sport >= 0, sport <= 65535, dport >= 0, dport <= 65535)
    prove(
        "T-SHM-5 DNS reply rule projection",
        valid,
        Or(*hits)
        == And(
            Or(proto == 6, proto == 17),
            sport == 53,
            dport >= 61000,
            dport <= 61999,
            established,
        ),
    )
    prove(
        "T-SHM-5 disjoint guest ephemeral range",
        And(valid, Or(*hits)),
        Not(And(32768 <= dport, dport <= 60999)),
    )


def network():
    # vesper-vesperd veth_ip: one /30 per distinct lease index.
    i, j, endpoint = Ints("i j endpoint")

    def offset(slot):
        return 256 * (slot / 64) + 4 * (slot % 64)

    prove(
        "T-VPD-3 endpoints inside the /16",
        And(i >= 0, i < 16384, Or(endpoint == 1, endpoint == 2)),
        And(offset(i) + endpoint < 65536, (offset(i) + endpoint) / 4 == i),
    )
    prove(
        "T-VPD-3 disjoint /30s",
        And(0 <= i, i < j, j < 16384),
        offset(i) + 3 < offset(j),
    )
    long, other = Ints("long other")
    # handlers() counts the current request and any already open handlers.
    prove(
        "T-VPD-2 long-handler admission",
        And(long >= 0, other >= 0, long + other + 1 <= 64 - 8),
        64 - (long + 1) >= 8,
    )


if __name__ == "__main__":
    sizing()
    ledger()
    wire()
    capacity()
    locks()
    relay()
    oom()
    dns()
    network()
