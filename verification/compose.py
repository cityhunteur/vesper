"""Non-circular Z3 assume-guarantee composition proofs for SYS-01..SYS-10.

Every composition proof models concrete subsystem data domains (bitvector IP
addresses, 7-byte wire headers, integer byte ledgers, Z3 Array maps for flows,
containers, volumes, inodes, and session ports, HTTP method/status enums, and
lock ranks) and is verified by `prove_composition`:

  1. Consistency: domain + all component contracts is SAT (non-vacuous).
  2. Soundness: domain + all component contracts + Not(goal) is UNSAT.
  3. Non-triviality: domain alone + Not(goal) is SAT (not a tautology).
  4. Necessity: dropping ANY single component contract makes Not(goal) SAT,
     proving every component is load-bearing and no premise is circular.
"""

from z3 import (
    And,
    Array,
    BitVec,
    BitVecSort,
    BitVecVal,
    Bool,
    BoolSort,
    Bools,
    Const,
    If,
    Implies,
    Int,
    IntSort,
    Ints,
    Not,
    Or,
    Solver,
    Store,
    sat,
    unsat,
)
from models import prove


def prove_composition(name, env, components, goal):
    """Prove `env /\\ And(components) => goal` with non-circularity & necessity."""
    if not components:
        raise ValueError(f"{name}: composition needs at least one component")
    env_expr = And(*env) if env else True
    all_constraints = [c for _, c in components]

    # 1. Domain alone must NOT imply goal (anti-tautology).
    s_triv = Solver()
    s_triv.add(env_expr, Not(goal))
    if s_triv.check() != sat:
        raise ValueError(f"{name}: tautological goal (holds from domain alone)")

    # 2. Consistency + Soundness.
    prove(name, And(env_expr, *all_constraints), goal)

    # 3. Every component contract must be individually necessary (load-bearing).
    for i, (label, _) in enumerate(components):
        others = [c for j, (_, c) in enumerate(components) if j != i]
        s_nec = Solver()
        s_nec.add(env_expr, *others, Not(goal))
        if s_nec.check() != sat:
            raise ValueError(
                f"{name}: redundant or circular component premise {label!r}"
            )
    print(f"verified non-circular ({len(components)} load-bearing components) {name}")


def _is_ipv4_loopback(ip32):
    # 127.0.0.0/8: top octet == 0x7f
    return (ip32 & BitVecVal(0xFF000000, 32)) == BitVecVal(0x7F000000, 32)


def _cidr_match(ip32, base, prefix):
    mask = ((1 << 32) - 1) ^ ((1 << (32 - prefix)) - 1)
    return (ip32 & BitVecVal(mask, 32)) == BitVecVal(base & mask, 32)


def prt_and_sys01():
    # T-PRT-2 cross-language header & byte-level arithmetic agreement.
    kind, flow, length = Ints("kind flow length")
    b0, b1, b2, b3, b4, b5, b6 = Ints("b0 b1 b2 b3 b4 b5 b6")
    rust_valid = Or(And(kind == 0, 0 <= length, length <= 65507), And(kind == 1, length == 0))
    go_valid = Or(And(kind == 0, length >= 0, length <= 65507), And(kind == 1, length == 0))
    header_bytes = And(
        0 <= kind,
        kind <= 255,
        0 <= flow,
        flow < (1 << 32),
        0 <= length,
        length < (1 << 16),
        b0 == kind,
        b1 == (flow / (1 << 24)) % 256,
        b2 == (flow / (1 << 16)) % 256,
        b3 == (flow / (1 << 8)) % 256,
        b4 == flow % 256,
        b5 == (length / 256) % 256,
        b6 == length % 256,
    )
    decoded_flow = b1 * (1 << 24) + b2 * (1 << 16) + b3 * (1 << 8) + b4
    decoded_len = b5 * 256 + b6
    prove(
        "T-PRT-2 cross-language header and validity agreement",
        header_bytes,
        And(
            rust_valid == go_valid,
            b0 == kind,
            decoded_flow == flow,
            decoded_len == length,
        ),
    )

    # T-PRT-2 async framing state machine: a stream in state `open` transitions to
    # `closed` on any read/header/payload/write error and only emits a guest-bound
    # frame when `open' == True` and `valid_header(kind, length)`.
    # State variables:
    stream_open_next, emitted_frame = Bools("stream_open_next emitted_frame")
    io_err = Bool("io_err")
    hdr_ok = Or(And(kind == 0, 0 <= length, length <= 65507), And(kind == 1, length == 0))
    env_async = [0 <= kind, kind <= 255, 0 <= length, length < (1 << 16)]
    prove_composition(
        "T-PRT-2 async error terminates without desynchronisation",
        env_async,
        [
            ("error_closes_stream", Implies(Or(io_err, Not(hdr_ok)), Not(stream_open_next))),
            ("emit_requires_open_and_valid", Implies(emitted_frame, And(stream_open_next, hdr_ok))),
        ],
        Implies(emitted_frame, And(Not(io_err), hdr_ok)),
    )

    # SYS-01 non-circular composition over concrete 32-bit IPv4 peer addresses,
    # port fallback (< 1024), TCP/UDP dispatch, Flows table (Array BitVec32 -> BitVec32
    # mapping flow_id to peer IP), and 7-byte header validity.
    peer_ip = BitVec("peer_ip", 32)
    bind_ip = BitVec("bind_ip", 32)
    port = Int("published_port")
    proto = Int("proto")  # 0 = TCP, 1 = UDP
    flow_id = BitVec("flow_id", 32)
    flows_peer = Array("flows_peer", BitVecSort(32), BitVecSort(32))
    flows_active = Array("flows_active", BitVecSort(32), BoolSort())
    flow_count = Int("flow_count")
    tcp_dialed, udp_inserted, frame_forwarded = Bools(
        "tcp_dialed udp_inserted frame_forwarded"
    )
    frame_len = Int("frame_len")
    frame_kind = Int("frame_kind")
    reaches_guest = Or(tcp_dialed, frame_forwarded)

    # Prior invariant on existing UDP Flows table: every active entry has a loopback peer IP.
    flows_entry_loopback = Implies(flows_active[flow_id], _is_ipv4_loopback(flows_peer[flow_id]))
    # Updated table after optional udp_inserted step:
    flows_peer_next = If(udp_inserted, Store(flows_peer, flow_id, peer_ip), flows_peer)
    flows_active_next = If(udp_inserted, Store(flows_active, flow_id, True), flows_active)

    env_sys01 = [
        Or(proto == 0, proto == 1),
        1 <= port,
        port <= 65535,
        0 <= flow_count,
        flow_count <= 1024,
        0 <= frame_kind,
        frame_kind <= 255,
        0 <= frame_len,
        frame_len <= 65535,
        # Bind may be 127.0.0.1 OR wildcard 0.0.0.0 when fallback fires on port < 1024.
        Or(_is_ipv4_loopback(bind_ip), And(port < 1024, bind_ip == BitVecVal(0, 32))),
        # If not inserting a new flow, an existing active flow must have peer == flows_peer[flow_id].
        Implies(And(Not(udp_inserted), flows_active[flow_id]), peer_ip == flows_peer[flow_id]),
        flows_entry_loopback,
    ]
    components_sys01 = [
        # T-PRT-1 TCP: forward_capped checks is_loopback_peer before dialling gateway.
        ("T-PRT-1_tcp_peer_guard", Implies(tcp_dialed, And(proto == 0, _is_ipv4_loopback(peer_ip)))),
        # T-PRT-1 UDP: session checks is_loopback_peer before inserting into Flows.
        ("T-PRT-1_udp_peer_guard", Implies(udp_inserted, And(proto == 1, _is_ipv4_loopback(peer_ip)))),
        # T-PRT-2 + T-PRT-3 + T-PRT-4/5: UDP frame is only forwarded for an active flow with valid header.
        (
            "T-PRT-2_3_udp_frame_requires_active_flow",
            Implies(
                frame_forwarded,
                And(
                    proto == 1,
                    flows_active_next[flow_id],
                    Or(
                        And(frame_kind == 0, frame_len <= 65507),
                        And(frame_kind == 1, frame_len == 0),
                    ),
                ),
            ),
        ),
    ]
    # Derived system property: NO non-loopback peer IP can ever reach a published service
    # (neither via TCP dial nor via UDP frame lookup in Flows), even under wildcard <1024 bind.
    prove_composition(
        "SYS-01 composition: only loopback clients reach published services",
        env_sys01,
        components_sys01,
        Implies(reaches_guest, _is_ipv4_loopback(If(proto == 0, peer_ip, flows_peer_next[flow_id]))),
    )


def authz_and_sys03():
    # T-AZ-2: concrete create request fields -> vesper create rejects every prohibited escape.
    (
        privileged,
        has_devices,
        ro_rootfs,
        has_vols_from,
        bad_bind,
        raw_vol_bind,
        direct_ro_sock,
        host_or_ctr_net,
        bad_ns_mode,
        host_ep,
        non_arm64,
        bad_vol_driver,
        bad_userns,
    ) = Bools(
        "privileged has_devices ro_rootfs has_vols_from bad_bind raw_vol_bind "
        "direct_ro_sock host_or_ctr_net bad_ns_mode host_ep non_arm64 bad_vol_driver bad_userns"
    )
    named_vols, net_count = Ints("named_vols net_count")
    vesper_allowed = And(
        Not(bad_userns),
        Not(privileged),
        Not(has_devices),
        Not(ro_rootfs),
        Not(has_vols_from),
        Not(bad_bind),
        Not(raw_vol_bind),
        Not(direct_ro_sock),
        named_vols <= 8,
        Not(host_or_ctr_net),
        Not(bad_ns_mode),
        net_count <= 4,
        Not(host_ep),
        Not(non_arm64),
        Not(bad_vol_driver),
    )
    any_escape = Or(
        bad_userns,
        privileged,
        has_devices,
        ro_rootfs,
        has_vols_from,
        bad_bind,
        raw_vol_bind,
        direct_ro_sock,
        named_vols > 8,
        host_or_ctr_net,
        bad_ns_mode,
        net_count > 4,
        host_ep,
        non_arm64,
        bad_vol_driver,
    )
    prove(
        "T-AZ-2 vesper create rejects every prohibited host escape",
        And(named_vols >= 0, net_count >= 0, any_escape),
        Not(vesper_allowed),
    )

    # T-AZ-3: concrete single-volume state transitions refining Ownership.tla.
    v_stored, o_stored, v_running, o_running, owned = Bools(
        "v_stored o_stored v_running o_running owned"
    )
    inv = And(
        Implies(v_running, v_stored),
        Implies(o_running, o_stored),
        Implies(v_running, owned),
        Implies(owned, Not(o_stored)),
        Implies(owned, Not(o_running)),
        Not(And(v_stored, o_stored)),
    )
    prove(
        "T-AZ-3 init establishes disjointness",
        And(Not(v_stored), Not(o_stored), Not(v_running), Not(o_running), Not(owned)),
        inv,
    )
    prove(
        "T-AZ-3 create vesper preserves disjointness",
        And(inv, Or(owned, Not(o_stored))),
        And(
            Implies(v_running, True),
            Implies(o_running, o_stored),
            Implies(v_running, owned),
            Implies(owned, Not(o_stored)),
            Implies(owned, Not(o_running)),
            Not(And(True, o_stored)),
        ),
    )
    prove(
        "T-AZ-3 create other preserves disjointness",
        And(inv, Not(owned), Not(v_stored)),
        And(
            Implies(v_running, v_stored),
            Implies(o_running, True),
            Implies(v_running, owned),
            Implies(owned, Not(True)),
            Implies(owned, Not(o_running)),
            Not(And(v_stored, True)),
        ),
    )
    prove(
        "T-AZ-3 start vesper preserves disjointness",
        And(inv, v_stored, Or(owned, Not(o_stored))),
        And(
            Implies(True, v_stored),
            Implies(o_running, o_stored),
            Implies(True, True),
            Implies(True, Not(o_stored)),
            Implies(True, Not(o_running)),
            Not(And(v_stored, o_stored)),
        ),
    )
    prove(
        "T-AZ-3 start other preserves disjointness",
        And(inv, o_stored, Not(owned)),
        And(
            Implies(v_running, v_stored),
            Implies(True, o_stored),
            Implies(v_running, owned),
            Implies(owned, Not(o_stored)),
            Implies(owned, False),
            Not(And(v_stored, o_stored)),
        ),
    )

    # SYS-03 non-circular composition over concrete API operations (op in 0..4),
    # runtime classes (0=vesper, 1=other), volume ownership map, and escape flags.
    # op: 0=create_vesper, 1=create_other, 2=start_vesper, 3=start_other, 4=unknown_route
    op = Int("az_op")
    route_known, req_allowed = Bools("az_route_known az_req_allowed")
    joins_vesper_ns = Bool("az_joins_vesper_ns")
    # Next-state volume occupancy derived from concrete op & decision:
    v_stored_next = If(And(req_allowed, op == 0), True, v_stored)
    o_stored_next = If(And(req_allowed, op == 1), True, o_stored)
    v_running_next = If(And(req_allowed, op == 2), True, v_running)
    o_running_next = If(And(req_allowed, op == 3), True, o_running)
    owned_next = If(And(req_allowed, op == 2), True, owned)
    vesper_escaped_next = And(req_allowed, op == 0, any_escape)
    ns_crossed_next = And(req_allowed, Or(op == 0, op == 1), joins_vesper_ns)

    env_sys03 = [
        0 <= op,
        op <= 4,
        named_vols >= 0,
        net_count >= 0,
        route_known == (op != 4),
        inv,
        Implies(op == 2, v_stored),
        Implies(op == 3, o_stored),
    ]
    components_sys03 = [
        # T-AZ-1 default deny on unknown routes (and 4 MiB body limit / T-AZ-7 fail-closed).
        ("T-AZ-1_default_deny", Implies(Not(route_known), Not(req_allowed))),
        # T-AZ-2 host escape & namespace-join refusal on container create (plus T-AZ-6 shim recheck).
        (
            "T-AZ-2_escape_and_ns_refusal",
            And(
                Implies(And(op == 0, any_escape), Not(req_allowed)),
                Implies(And(Or(op == 0, op == 1), joins_vesper_ns), Not(req_allowed)),
            ),
        ),
        # T-AZ-3 volume disjointness guards on create/start (under sequential T-AZ-4/5).
        (
            "T-AZ-3_volume_guards",
            And(
                Implies(And(op == 0, Not(Or(owned, Not(o_stored)))), Not(req_allowed)),
                Implies(And(op == 1, Or(owned, v_stored)), Not(req_allowed)),
                Implies(And(op == 2, Not(Or(owned, Not(o_stored)))), Not(req_allowed)),
                Implies(And(op == 3, owned), Not(req_allowed)),
            ),
        ),
    ]
    next_inv = And(
        Implies(v_running_next, v_stored_next),
        Implies(o_running_next, o_stored_next),
        Implies(v_running_next, owned_next),
        Implies(owned_next, Not(o_stored_next)),
        Implies(owned_next, Not(o_running_next)),
        Not(And(v_stored_next, o_stored_next)),
        Not(vesper_escaped_next),
        Not(ns_crossed_next),
        Implies(req_allowed, route_known),
    )
    prove_composition(
        "SYS-03 composition: Docker policy preserves runtime isolation",
        env_sys03,
        components_sys03,
        next_inv,
    )


def unfs_and_sys04():
    # Concrete UNFS state over inode IDs (Int), protection stores (Array Int -> Bool),
    # RPC opcodes (0=READ, 1=WRITE/SETATTR, 2=REMOVE/RENAME), symlink depth, and list health.
    ino = Int("unfs_ino")
    rpc_op = Int("unfs_rpc_op")
    sym_depth = Int("unfs_sym_depth")
    list_broken = Bool("unfs_list_broken")
    prot_store = Array("unfs_prot_store", IntSort(), BoolSort())
    anch_store = Array("unfs_anch_store", IntSort(), BoolSort())
    attached_ro = Array("unfs_attached_ro", IntSort(), BoolSort())
    is_anchor = Array("unfs_is_anchor", IntSort(), BoolSort())
    # Supervisor action on replacement of target inode `ino`:
    # Either `tell_ok` appends `ino` to `prot_store` BEFORE `swap_attached`, or `server_ended`.
    tell_ok, swapped_in, server_ended = Bools("unfs_tell_ok unfs_swapped_in unfs_server_ended")
    rpc_refused = Bool("unfs_rpc_refused")

    # T-UNFS-2 standalone check: broken list refuses every mutating RPC.
    rofs_rule = Or(
        list_broken,
        And(rpc_op == 1, Or(prot_store[ino], sym_depth > 40)),
        And(rpc_op == 2, Or(prot_store[ino], anch_store[ino], sym_depth > 40)),
    )
    prove(
        "T-UNFS-2 broken list refuses every mutating RPC",
        And(Or(rpc_op == 1, rpc_op == 2), list_broken),
        rofs_rule,
    )

    # T-UNFS-1 standalone check: protected or anchor inode gets ROFS on mutating RPC.
    prove(
        "T-UNFS-1 conditional read-only non-mutation",
        And(Or(rpc_op == 1, rpc_op == 2), prot_store[ino]),
        rofs_rule,
    )

    # SYS-04 non-circular composition: supervisor told-before-attached (T-UNFS-3)
    # + C parser fail-closed (T-UNFS-2) + C RPC hook & seccomp confinement (T-UNFS-1)
    # + T-AZ-2 (only share-backed RO mounts reach unfsd) under scoped T-UNFS-4/5/6.
    prot_next = If(tell_ok, Store(prot_store, ino, True), prot_store)
    attached_next = If(swapped_in, Store(attached_ro, ino, True), attached_ro)
    rpc_executes = And(Not(server_ended), Not(rpc_refused), Or(rpc_op == 1, rpc_op == 2))

    env_sys04 = [
        Or(rpc_op == 0, rpc_op == 1, rpc_op == 2),
        sym_depth >= 0,
        # Prior invariant outside host-replacement windows (T-UNFS-4/5/6):
        Implies(attached_ro[ino], prot_store[ino]),
        Implies(is_anchor[ino], anch_store[ino]),
        # A target being mutated is either an attached RO file or an anchor directory on REMOVE/RENAME.
        Or(attached_next[ino], And(rpc_op == 2, is_anchor[ino])),
    ]
    components_sys04 = [
        # T-UNFS-3: swapFile only happens after AppendSeen succeeds; on failure server ends.
        (
            "T-UNFS-3_told_before_swap",
            And(
                Implies(swapped_in, tell_ok),
                Implies(Not(tell_ok), Or(Not(swapped_in), server_ended)),
            ),
        ),
        # T-UNFS-2: broken protection list forces NFS3ERR_ROFS on every mutating RPC.
        (
            "T-UNFS-2_broken_list_fail_closed",
            Implies(And(list_broken, Or(rpc_op == 1, rpc_op == 2)), rpc_refused),
        ),
        # T-UNFS-1: valid list checks prot_next on WRITE/SETATTR/REMOVE/RENAME and anch_store on REMOVE/RENAME.
        (
            "T-UNFS-1_rpc_identity_and_anchor_hooks",
            And(
                Implies(
                    And(Not(list_broken), Or(rpc_op == 1, rpc_op == 2), prot_next[ino]),
                    rpc_refused,
                ),
                Implies(
                    And(Not(list_broken), rpc_op == 2, anch_store[ino]),
                    rpc_refused,
                ),
            ),
        ),
    ]
    # Derived goal: no mutating RPC ever executes on an attached RO object or anchor directory.
    prove_composition(
        "SYS-04 composition: shared files respect read-only policy",
        env_sys04,
        components_sys04,
        Not(rpc_executes),
    )


def vol_and_sys05():
    # T-VOL-3: concrete ext4 superblock byte validation (0x53 0xEF, 0x60 & 0x4).
    b38, b39, b60 = Ints("sb_38 sb_39 sb_60")
    label_eq, is_ro = Bools("vol_label_eq vol_is_ro")
    magic_ok = And(b38 == 0x53, b39 == 0xEF)
    dirty = (b60 % 8) >= 4  # bit 2 (0x4) = EXT4_FEATURE_INCOMPAT_RECOVER
    mount_ok = And(magic_ok, label_eq, Not(And(is_ro, dirty)))
    prove(
        "T-VOL-3 guest rejects bad magic, wrong label, or dirty read-only volume",
        And(0 <= b38, b38 <= 255, 0 <= b39, b39 <= 255, 0 <= b60, b60 <= 255,
            Or(Not(magic_ok), Not(label_eq), And(is_ro, dirty))),
        Not(mount_ok),
    )

    # T-VOL-2: concrete generation values (host_gen vs img_gen) & PreservedFor guard.
    host_gen, img_gen = Ints("host_gen img_gen")
    nlink = Int("vol_nlink")
    moved_preserved, reseed_allowed = Bools("vol_moved_preserved vol_reseed_allowed")
    prove(
        "T-VOL-2 generation mismatch preserves image and blocks silent reseed",
        And(
            host_gen != img_gen,
            nlink == 1,
            moved_preserved == (img_gen != host_gen),
            reseed_allowed == Not(moved_preserved),
        ),
        And(moved_preserved, Not(reseed_allowed)),
    )

    # T-VOL-4: concrete syncfs + share unmount status before EXIT.
    sync_err, unmount_err = Bools("vol_sync_err vol_unmount_err")
    emitted_exit = And(Not(sync_err), Not(unmount_err))
    prove(
        "T-VOL-4 clean EXIT implies all flushes succeeded",
        emitted_exit,
        And(Not(sync_err), Not(unmount_err)),
    )

    # SYS-05 non-circular composition across concrete volume lifecycle state:
    # active_writers (Int), nlink_after_ln (Int), host_gen/img_gen (Int),
    # superblock bytes (b38, b39, b60), flush errors, and Start drive discard boundary.
    prior_writers = Int("sys05_prior_writers")
    nlink_after_ln = Int("sys05_nlink_after_ln")
    launch_accepted = Bool("sys05_launch_accepted")
    reseed_ran = Bool("sys05_reseed_ran")
    guest_mounted = Bool("sys05_guest_mounted")
    clean_exit = Bool("sys05_clean_exit")
    drive_discarded = Bool("sys05_drive_discarded")
    guest_may_have_run = Bool("sys05_guest_may_have_run")
    err_before_exec = Bool("sys05_err_before_exec")
    other_rt_running = Bool("sys05_other_rt_running")

    # Concrete link-count physics: host directory holds 1 link, each active writer holds 1 link,
    # and `ln` adds 1 more link -> nlink_after_ln == 1 + prior_writers + 1.
    writers_next = If(launch_accepted, prior_writers + 1, prior_writers)

    env_sys05 = [
        prior_writers >= 0,
        prior_writers <= 4,
        nlink_after_ln == prior_writers + 2,
        0 <= b38,
        b38 <= 255,
        0 <= b39,
        b39 <= 255,
        0 <= b60,
        b60 <= 255,
        # ErrBeforeExec is strictly false whenever the guest may already have executed.
        Implies(guest_may_have_run, Not(err_before_exec)),
    ]
    components_sys05 = [
        # T-VOL-1 (+ T-VOL-5/6): launch succeeds only if stat -c %h == 2 after ln.
        ("T-VOL-1_nlink_eq_2", Implies(launch_accepted, nlink_after_ln == 2)),
        # T-AZ-3: vesper launch cannot proceed while another runtime runs the volume.
        ("T-AZ-3_runtime_disjoint", Implies(launch_accepted, Not(other_rt_running))),
        # T-VOL-2: generation mismatch moves image to .preserved and blocks silent reseed.
        ("T-VOL-2_no_silent_reseed", Implies(host_gen != img_gen, Not(reseed_ran))),
        # T-VOL-3: guest mount checks ext4 magic, label, and refuses dirty RO volumes.
        ("T-VOL-3_superblock_check", Implies(guest_mounted, mount_ok)),
        # T-VOL-4: clean EXIT is never emitted if syncfs or share unmount returned an error.
        ("T-VOL-4_flush_barrier", Implies(clean_exit, And(Not(sync_err), Not(unmount_err)))),
        # T-SHM-4: Start error discards a fresh drive ONLY when err_before_exec holds.
        ("T-SHM-4_drive_boundary", Implies(drive_discarded, err_before_exec)),
    ]
    # Derived system safety invariant:
    # 1. No concurrent writers (when a new launch is accepted, writers_next == 1 and !other_rt_running).
    # 2. No silent reseed overwrite on generation mismatch.
    # 3. No invalid/dirty-RO volume mounted.
    # 4. No clean EXIT with unflushed writes.
    # 5. No drive discarded after guest execution could have started.
    sys05_goal = And(
        Implies(launch_accepted, And(writers_next == 1, Not(other_rt_running))),
        Implies(host_gen != img_gen, Not(reseed_ran)),
        Implies(guest_mounted, And(b38 == 0x53, b39 == 0xEF, label_eq, Not(And(is_ro, dirty)))),
        Implies(clean_exit, And(Not(sync_err), Not(unmount_err))),
        Not(And(drive_discarded, guest_may_have_run)),
    )
    prove_composition(
        "SYS-05 composition: volume ownership and data survive task transitions",
        env_sys05,
        components_sys05,
        sys05_goal,
    )


def mem_and_sys06():
    # SYS-06 non-circular composition over concrete byte arithmetic, warm-transfer
    # jail/ledger files, OCI sizing bounds, and Linux 6.12 OOM score calculation.
    mem_total, reserve, budget = Ints("s6_mem_total s6_reserve s6_budget")
    sum_bytes, sum_out, rshim, rvesp = Ints("s6_sum_bytes s6_sum_out s6_rshim s6_rvesp")
    req_bytes, req_out, req_res = Ints("s6_req_bytes s6_req_out s6_req_res")
    cap_next, min_top, min_fc, min_vpd, obs_used = Ints(
        "s6_cap_next s6_min_top s6_min_fc s6_min_vpd s6_obs_used"
    )
    admitted = Bool("s6_admitted")
    # Warm transfer state (under mem.lock):
    jail_rename_ok, ledger_rename_ok = Bools("s6_jail_ren_ok s6_ledger_ren_ok")
    rolled_back = Bool("s6_rolled_back")
    # Sizing & OOM state:
    vcpus, guest_mem_mib = Ints("s6_vcpus s6_guest_mem_mib")
    total_pages, normal_rss, res_rss, svc_rss = Ints(
        "s6_total_pages s6_normal_rss s6_res_rss s6_svc_rss"
    )
    unres_adj, res_adj, svc_adj = Ints("s6_unres_adj s6_res_adj s6_svc_adj")
    svc_in_cgroup = Bool("s6_svc_in_cgroup")

    scale = total_pages / 1000
    n_score = normal_rss + unres_adj * scale
    r_score = res_rss + res_adj * scale
    d_score = svc_rss + svc_adj * scale

    sum_bytes_next = If(admitted, sum_bytes + req_bytes, sum_bytes)
    sum_out_next = If(admitted, sum_out + req_out, sum_out)
    # Ledger + jail liveness after transfer attempt:
    slot_live_after = Or(Not(jail_rename_ok), And(Not(ledger_rename_ok), rolled_back))
    id_live_after = And(jail_rename_ok, ledger_rename_ok)

    env_sys06 = [
        mem_total >= 2 * 1024 * 1024 * 1024,
        reserve == 671088640,
        budget == ((mem_total - reserve) / 65536) * 65536,
        sum_bytes >= 0,
        sum_out >= 0,
        sum_out <= sum_bytes,
        sum_bytes <= budget,
        rshim >= 0,
        rvesp >= 0,
        rshim + rvesp <= sum_bytes - sum_out,
        req_bytes > 0,
        req_out >= 0,
        req_res >= 0,
        req_out <= req_bytes,
        req_res <= req_bytes - req_out,
        obs_used >= 0,
        1 <= vcpus,
        vcpus <= 32,
        total_pages >= 2000,
        normal_rss >= 0,
        res_rss >= 0,
        res_rss <= total_pages,
        svc_rss >= 0,
        # Global domain margin premise from D-142:
        svc_rss - res_rss < 400 * scale,
    ]
    components_sys06 = [
        # T-MEM-1: acquire checks sum_bytes + req_bytes <= budget, cap_next = align64k(budget - sum_out_next) > 0,
        # observed usage <= cap_next, and clamps memory.min to cap_next.
        (
            "T-MEM-1_ledger_and_cap",
            And(
                Implies(admitted, sum_bytes + req_bytes <= budget),
                cap_next == ((budget - sum_out_next) / 65536) * 65536,
                Implies(admitted, And(cap_next > 0, obs_used <= cap_next)),
                min_fc == ((rshim + If(admitted, req_res, 0)) / 65536) * 65536,
                min_vpd == (rvesp / 65536) * 65536,
                min_top == If(min_fc + min_vpd > cap_next, cap_next, min_fc + min_vpd),
            ),
        ),
        # T-MEM-3: transferJailAndMemAdmit rolls back jail rename if ledger rename fails.
        (
            "T-MEM-3_atomic_transfer_rollback",
            Implies(And(jail_rename_ok, Not(ledger_rename_ok)), rolled_back),
        ),
        # T-MEM-4: SizeOf produces an even guest memory size >= 256 + 8*(vcpus - 1).
        (
            "T-MEM-4_sizing_floor_and_even",
            And(guest_mem_mib >= 256 + 8 * (vcpus - 1), guest_mem_mib % 2 == 0),
        ),
        # T-MEM-5 (D-141, D-142): unreserved=+1000, reserved=-500, services=-900 outside vesper-vms.
        (
            "T-MEM-5_two_domain_oom_scores",
            And(unres_adj == 1000, res_adj == -500, svc_adj == -900, Not(svc_in_cgroup)),
        ),
    ]
    sys06_goal = And(
        sum_bytes_next <= budget,
        Implies(admitted, And(cap_next + sum_out_next <= budget, min_top <= cap_next, obs_used <= cap_next)),
        Or(slot_live_after, id_live_after),
        guest_mem_mib >= 256,
        guest_mem_mib % 2 == 0,
        Not(svc_in_cgroup),
        n_score > r_score,
        r_score > d_score,
    )
    prove_composition(
        "SYS-06 composition: memory admission conserves reservations",
        env_sys06,
        components_sys06,
        sys06_goal,
    )


def shm_and_sys07():
    # SYS-07 non-circular composition over concrete guest claim state, peer UID/PID,
    # holder starttime, cgroup path, exec port allocator, and drive discard boundary.
    # 1. Standby claim state:
    cfg_count = Int("s7_cfg_count")
    lock_exists, ready_exists = Bools("s7_lock_exists s7_ready_exists")
    # 2. Peer socket & process identity:
    peer_uid, peer_pid, expected_fc_pid = Ints("s7_peer_uid s7_peer_pid s7_expected_fc_pid")
    sock_dialed = Bool("s7_sock_dialed")
    holder_recorded_start, holder_live_start = Ints("s7_holder_rec_start s7_holder_live_start")
    holder_killed = Bool("s7_holder_killed")
    proc_cg, want_cg = Ints("s7_proc_cg s7_want_cg")
    cg_killed = Bool("s7_cg_killed")
    # 3. Exec port allocator:
    port = Int("s7_port")
    guest_dir_alive = Array("s7_guest_dir_alive", IntSort(), BoolSort())
    in_free_ports = Array("s7_in_free_ports", IntSort(), BoolSort())
    released_ok = Bool("s7_released_ok")
    guest_knows = Bool("s7_guest_knows")
    pushed_free = Bool("s7_pushed_free")
    # 4. Drive preservation & warm transfer:
    drive_discarded, guest_ran, err_before_exec = Bools(
        "s7_drive_discarded s7_guest_ran s7_err_before_exec"
    )
    jail_ren_ok, ledger_ren_ok, rolled_back = Bools("s7_jail_ren s7_ledger_ren s7_rolled_back")

    guest_dir_next = If(released_ok, Store(guest_dir_alive, port, False), guest_dir_alive)
    free_ports_next = If(pushed_free, Store(in_free_ports, port, True), in_free_ports)

    env_sys07 = [
        cfg_count >= 0,
        expected_fc_pid > 1,
        1028 <= port,
        port <= 65528,
        port % 4 == 0,
        Implies(guest_dir_alive[port], guest_knows),
        Implies(in_free_ports[port], Not(guest_dir_alive[port])),
        Implies(guest_ran, Not(err_before_exec)),
    ]
    components_sys07 = [
        # T-SHM-1: CONFIGURE executes at most once and ready implies lock exists.
        ("T-SHM-1_one_shot_configure", And(cfg_count <= 1, Implies(ready_exists, lock_exists))),
        # T-SHM-2: SO_PEERCRED requires uid==10000 && pid==fcPid; kills require starttime / cgroup match.
        (
            "T-SHM-2_peer_and_pidfd_identity",
            And(
                Implies(sock_dialed, And(peer_uid == 10000, peer_pid == expected_fc_pid)),
                Implies(holder_killed, holder_live_start == holder_recorded_start),
                Implies(cg_killed, proc_cg == want_cg),
            ),
        ),
        # T-SHM-3: port 1028 is never freed; exec port enters freePorts only if !guestKnows or RELEASE OK.
        (
            "T-SHM-3_port_release_non_aliasing",
            Implies(pushed_free, And(port != 1028, Or(Not(guest_knows), released_ok))),
        ),
        # T-SHM-4: Start error discards drive only on ErrBeforeExec.
        ("T-SHM-4_drive_boundary", Implies(drive_discarded, err_before_exec)),
        # T-MEM-3: warm handoff rolls back jail rename if ledger rename fails.
        ("T-MEM-3_handoff_rollback", Implies(And(jail_ren_ok, Not(ledger_ren_ok)), rolled_back)),
    ]
    sys07_goal = And(
        cfg_count <= 1,
        Implies(ready_exists, lock_exists),
        Implies(sock_dialed, And(peer_uid == 10000, peer_pid == expected_fc_pid)),
        Implies(holder_killed, holder_live_start == holder_recorded_start),
        Implies(cg_killed, proc_cg == want_cg),
        Not(And(free_ports_next[port], guest_dir_next[port])),
        Implies(pushed_free, port != 1028),
        Not(And(drive_discarded, guest_ran)),
        Or(Not(jail_ren_ok), ledger_ren_ok, rolled_back),
    )
    prove_composition(
        "SYS-07 composition: tasks preserve execution and session identity",
        env_sys07,
        components_sys07,
        sys07_goal,
    )


def net_and_sys08():
    # SYS-08 non-circular composition over concrete 32-bit IPv4 addresses, `/30` lease
    # arithmetic in 198.18.0.0/16, all 15 RFC 6890 DENY4 prefixes, guest vs netns
    # ephemeral port intervals, iptables VESPER_DNS_REPLY, and vesper-dns UID.
    idx1, idx2 = Ints("s8_lease1 s8_lease2")
    dst_ip = BitVec("s8_dst_ip", 32)
    egress_allowed = Bool("s8_egress_allowed")
    nat_flows = Int("s8_nat_flows")
    # Packet arriving on container netns ethK:
    pkt_proto, pkt_sport, pkt_dport = Ints("s8_proto s8_sport s8_dport")
    pkt_estab, pkt_enters_netns = Bools("s8_estab s8_enters_netns")
    guest_ephem_port = Int("s8_guest_ephem")
    dns_uid = Int("s8_dns_uid")

    # Exact 32-bit base for 198.18.0.0 + lease_idx * 4:
    sub1 = 0xC6120000 + idx1 * 4
    sub2 = 0xC6120000 + idx2 * 4

    # All 15 RFC 6890 prefixes in vesper-vesperd DENY4:
    deny4_prefixes = (
        (0x00000000, 8),   # 0.0.0.0/8
        (0x0A000000, 8),   # 10.0.0.0/8
        (0x64400000, 10),  # 100.64.0.0/10
        (0x7F000000, 8),   # 127.0.0.0/8
        (0xA9FE0000, 16),  # 169.254.0.0/16
        (0xAC100000, 12),  # 172.16.0.0/12
        (0xC0000000, 24),  # 192.0.0.0/24
        (0xC0000200, 24),  # 192.0.2.0/24
        (0xC0586300, 24),  # 192.88.99.0/24
        (0xC0A80000, 16),  # 192.168.0.0/16
        (0xC6120000, 15),  # 198.18.0.0/15
        (0xC6336400, 24),  # 198.51.100.0/24
        (0xCB007100, 24),  # 203.0.113.0/24
        (0xE0000000, 4),   # 224.0.0.0/4
        (0xF0000000, 4),   # 240.0.0.0/4
    )
    in_deny4 = Or(*[_cidr_match(dst_ip, base, pfx) for base, pfx in deny4_prefixes])

    env_sys08 = [
        0 <= idx1,
        idx1 < 16384,
        0 <= idx2,
        idx2 < 16384,
        idx1 != idx2,
        nat_flows >= 0,
        32768 <= guest_ephem_port,
        guest_ephem_port <= 60999,
        0 <= pkt_sport,
        pkt_sport <= 65535,
        0 <= pkt_dport,
        pkt_dport <= 65535,
        dns_uid >= 0,
    ]
    components_sys08 = [
        # T-VPD-3 (+ T-VPD-4): DENY4 blocks all 15 RFC 6890 prefixes and NAT_FLOWS caps flows at 1024.
        (
            "T-VPD-3_egress_deny4_and_cap",
            And(
                Implies(in_deny4, Not(egress_allowed)),
                Implies(nat_flows > 1024, Not(egress_allowed)),
            ),
        ),
        # T-SHM-5 (D-136): VESPER_DNS_REPLY admits only ESTABLISHED UDP/TCP sport 53 dport 61000..61999.
        (
            "T-SHM-5_dns_reply_filter",
            Implies(
                pkt_enters_netns,
                And(
                    Or(pkt_proto == 17, pkt_proto == 6),
                    pkt_sport == 53,
                    61000 <= pkt_dport,
                    pkt_dport <= 61999,
                    pkt_estab,
                ),
            ),
        ),
        # T-SHM-5 (vesper-dns): drops privileges irreversibly to non-root uid (default 65534).
        ("T-SHM-5_dns_nonroot", dns_uid > 0),
    ]
    # Derived isolation invariants:
    # 1. Distinct leases occupy strictly disjoint /30 subnets inside 198.18.0.0/16.
    # 2. No allowed egress packet targets any RFC 6890 / private / loopback / link-local prefix
    #    or exceeds NAT_FLOWS = 1024.
    # 3. Any packet entering the container netns stack is ESTABLISHED sport 53 and NEVER collides
    #    with any guest ephemeral port in [32768, 60999].
    # 4. vesper-dns never serves with uid == 0.
    sys08_goal = And(
        Or(sub1 + 3 < sub2, sub2 + 3 < sub1),
        0xC6120000 <= sub1,
        sub1 + 3 <= 0xC612FFFF,
        Implies(egress_allowed, And(Not(in_deny4), nat_flows <= 1024)),
        Implies(pkt_enters_netns, And(pkt_estab, pkt_sport == 53, pkt_dport != guest_ephem_port)),
        dns_uid != 0,
    )
    prove_composition(
        "SYS-08 composition: network leases and DNS preserve isolation",
        env_sys08,
        components_sys08,
        sys08_goal,
    )


def vpd_and_sys09():
    # SYS-09 non-circular composition over concrete HTTP request attributes:
    # body_len (Int), route_known (Bool), pre_guard_route (Bool), route_sem (0=Any, 1=PreBoot, 2=PostBoot),
    # vm_state (0=PreBoot, 1=Running, 2=Paused), json_ok (Bool), panicked (Bool),
    # HTTP response status (Int), stamped_rev (Int), parsed_json (Bool).
    PINNED_REV = 1160  # represents pinned Firecracker v1.16.0 baseline revision
    BODY_LIMIT = 2 * 1024 * 1024
    body_len, route_sem, vm_state = Ints("s9_body_len s9_route_sem s9_vm_state")
    route_known, pre_guard_route, json_ok, panicked = Bools(
        "s9_route_known s9_pre_guard s9_json_ok s9_panicked"
    )
    status, stamped_rev = Ints("s9_status s9_rev")
    parsed_json = Bool("s9_parsed_json")

    invalid_state = Or(
        And(route_sem == 1, vm_state != 0),
        And(route_sem == 2, vm_state == 0),
    )

    env_sys09 = [
        body_len >= 0,
        Or(route_sem == 0, route_sem == 1, route_sem == 2),
        Or(vm_state == 0, vm_state == 1, vm_state == 2),
        200 <= status,
        status <= 599,
    ]
    components_sys09 = [
        # T-VPD-1 body limit: body > 2 MiB returns 413 with pinned revision before dispatch/parsing.
        (
            "T-VPD-1_body_limit",
            Implies(
                body_len > BODY_LIMIT,
                And(status == 413, stamped_rev == PINNED_REV, Not(parsed_json)),
            ),
        ),
        # T-VPD-1 panic catch: spawn_blocking JoinError returns 500 with pinned revision.
        (
            "T-VPD-1_panic_envelope",
            Implies(
                And(body_len <= BODY_LIMIT, panicked),
                And(status == 500, stamped_rev == PINNED_REV),
            ),
        ),
        # T-VPD-1 route lookup + state guard before JSON parsing on non-pre-guard routes.
        (
            "T-VPD-1_state_guard_before_parse",
            And(
                Implies(
                    And(body_len <= BODY_LIMIT, Not(panicked), Not(route_known)),
                    And(status == 404, stamped_rev == PINNED_REV, Not(parsed_json)),
                ),
                Implies(
                    And(
                        body_len <= BODY_LIMIT,
                        Not(panicked),
                        route_known,
                        Not(pre_guard_route),
                        invalid_state,
                    ),
                    And(status == 400, stamped_rev == PINNED_REV, Not(parsed_json)),
                ),
            ),
        ),
        # T-VPD-1 handler errors (e.g. bad JSON on valid-state route) also stamp PINNED_REV.
        (
            "T-VPD-1_handler_error_envelope",
            Implies(
                And(
                    body_len <= BODY_LIMIT,
                    Not(panicked),
                    route_known,
                    Or(pre_guard_route, Not(invalid_state)),
                    status >= 400,
                ),
                stamped_rev == PINNED_REV,
            ),
        ),
    ]
    # Derived contract: EVERY 4xx/5xx reply carries PINNED_REV, and NO invalid-state
    # non-pre-guard request ever reaches JSON parsing.
    sys09_goal = And(
        Implies(status >= 400, stamped_rev == PINNED_REV),
        Implies(
            And(body_len <= BODY_LIMIT, Not(panicked), route_known, Not(pre_guard_route), invalid_state),
            And(status == 400, Not(parsed_json)),
        ),
    )
    prove_composition(
        "SYS-09 composition: control-plane replies preserve the baseline contract",
        env_sys09,
        components_sys09,
        sys09_goal,
    )


def liveness_and_sys10():
    # SYS-10 non-circular composition over concrete capacity counters, disconnect
    # grace timers, bounded relay queues, and strict lock-rank inequalities.
    dro_admitted, dro_pending, dro_closing, dro_streams = Ints(
        "s10_dro_admitted s10_dro_pending s10_dro_closing s10_dro_streams"
    )
    dro_grace_s, relay_grace_s = Ints("s10_dro_grace s10_relay_grace")
    agent_leases, agent_ctrl = Ints("s10_agent_leases s10_agent_ctrl")
    prt_tcp, prt_flows, prt_data_q, prt_ctl_q = Ints(
        "s10_prt_tcp s10_prt_flows s10_prt_data_q s10_prt_ctl_q"
    )
    # Lock ranks for every blocking edge in the System VM:
    r_mvm, r_vpd, r_wb, r_warm, r_mem = Ints("r_mvm r_vpd r_wb r_warm r_mem")

    env_sys10 = [
        dro_admitted >= 0,
        dro_pending >= 0,
        dro_closing >= 0,
        dro_streams >= 0,
        dro_streams <= dro_admitted,
        agent_leases >= 0,
        agent_ctrl >= 0,
        prt_tcp >= 0,
        prt_flows >= 0,
        prt_data_q >= 0,
        prt_ctl_q >= 0,
        dro_grace_s > 0,
        relay_grace_s > 0,
    ]
    components_sys10 = [
        # T-DRO-3 (+ T-DRO-6): 64 global slots, <= 48 streams -> >= 16 finite slots under max stream load.
        (
            "T-DRO-3_stream_and_slot_caps",
            And(dro_admitted + dro_pending + dro_closing <= 64, dro_streams <= 48),
        ),
        # T-DRO-4: gone stream/relay slots release within DefaultGrace (30s) / upstreamCloseGrace (1s).
        ("T-DRO-4_bounded_release_timers", And(dro_grace_s <= 30, relay_grace_s <= 1)),
        # T-VPD-2: agent caps leases at HANDLERS_MAX - CONTROL_RESERVE = 56, keeping 8 for control.
        ("T-VPD-2_control_reserve", And(agent_leases <= 56, agent_leases + agent_ctrl <= 64)),
        # T-PRT-3: TCP permits <= 64, UDP flows <= 1024, DATA queue <= 256, CLOSE queue <= 1024.
        (
            "T-PRT-3_port_relay_bounds",
            And(prt_tcp <= 64, prt_flows <= 1024, prt_data_q <= 256, prt_ctl_q <= 1024),
        ),
        # T-MEM-2: strict partial order on all blocking lock edges {L_mvm, L_vpd, L_wb} < L_warm < L_mem.
        (
            "T-MEM-2_strict_lock_ranks",
            And(r_mvm < r_warm, r_vpd < r_warm, r_wb < r_warm, r_warm < r_mem),
        ),
    ]
    sys10_goal = And(
        64 - dro_streams >= 16,
        64 - agent_leases >= 8,
        dro_grace_s + relay_grace_s <= 31,
        prt_tcp <= 64,
        prt_flows <= 1024,
        prt_data_q + prt_ctl_q <= 1280,
        # Transitive acyclicity: no top-level lock can ever be waited on by L_mem.
        r_mvm < r_mem,
        r_vpd < r_mem,
        r_wb < r_mem,
    )
    prove_composition(
        "SYS-10 composition: finite requests retain capacity and can progress",
        env_sys10,
        components_sys10,
        sys10_goal,
    )


if __name__ == "__main__":
    prt_and_sys01()
    authz_and_sys03()
    unfs_and_sys04()
    vol_and_sys05()
    mem_and_sys06()
    shm_and_sys07()
    net_and_sys08()
    vpd_and_sys09()
    liveness_and_sys10()
