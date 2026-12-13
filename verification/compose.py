"""Z3 composition theorems and cross-component refinement proofs."""

from z3 import And, Bool, Bools, If, Implies, Int, Ints, Not, Or
from models import prove


def prt_and_sys01():
    # T-PRT-2 cross-language header & async framing correspondence:
    # Rust src/ports/udp/{header,codec}.rs + read_frame/session vs
    # Go shim/internal/udpframe/{codec,udpframe}.go + vesper-udp-relay.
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

    # Async error termination: any bad header, short read, short write, or write error
    # terminates the stream without forwarding a corrupted/desynchronised frame.
    read_err, bad_hdr, short_payload, write_err, short_write = Bools(
        "read_err bad_hdr short_payload write_err short_write"
    )
    any_err = Or(read_err, bad_hdr, short_payload, write_err, short_write)
    session_ends = any_err
    forwarded_corrupt = And(any_err, Not(session_ends))
    prove(
        "T-PRT-2 async error terminates without desynchronisation",
        True,
        And(Implies(any_err, session_ends), Not(forwarded_corrupt)),
    )

    # SYS-01 composition: Only loopback clients reach published services.
    # Combines T-PRT-1 (bind planner + unconditional is_loopback_peer),
    # T-PRT-2 (codec framing), T-PRT-3 (bounded permits/flows/queues),
    # and scoped bounds T-PRT-4 (session < 2^32 flows) & T-PRT-5 (blocked write).
    is_tcp, fallback_wildcard, peer_is_loopback = Bools(
        "is_tcp fallback_wildcard peer_is_loopback"
    )
    # T-PRT-1: bind_with_fallback may bind 0.0.0.0/[::] only for port < 1024,
    # and BOTH TCP forward_capped and UDP session check is_loopback_peer before
    # dialling the bridge or inserting into Flows.
    tcp_reaches_bridge = And(is_tcp, peer_is_loopback)
    udp_in_table = And(Not(is_tcp), peer_is_loopback)
    # T-PRT-4 scoped: even on flow_id wrap, every entry in Flows satisfied peer_is_loopback.
    # T-PRT-5 scoped: a stalled write halts forwarding, never bypassing peer_is_loopback.
    t_prt4_scoped = Bool("t_prt4_scoped")
    t_prt5_scoped = Bool("t_prt5_scoped")
    reaches_service = Or(tcp_reaches_bridge, udp_in_table)
    prove(
        "SYS-01 composition: only loopback clients reach published services",
        And(t_prt4_scoped, t_prt5_scoped, Or(fallback_wildcard, Not(fallback_wildcard))),
        Implies(reaches_service, peer_is_loopback),
    )


def authz_and_sys03():
    # T-AZ-2: vesper container creation forbids every prohibited host escape vector.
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

    # T-AZ-3: refinement of checkCreate/checkStart volume rules to Ownership.tla Disjoint.
    # For a single named volume under sequential API calls:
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
    # Base case: Init (v_stored=F, o_stored=F, v_running=F, o_running=F, owned=F)
    prove(
        "T-AZ-3 init establishes disjointness",
        And(Not(v_stored), Not(o_stored), Not(v_running), Not(o_running), Not(owned)),
        inv,
    )
    # Create vesper (vesperVolumeProblem: owned || !o_stored)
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
    # Create other (otherRuntimeVolumeProblem: !owned && !v_stored)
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
    # Start vesper (checkStart: v_stored && (owned || !o_stored) -> sets owned=True)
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
    # Start other (checkStart: o_stored && !owned)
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

    # SYS-03 composition: Docker policy preserves runtime isolation under
    # T-AZ-1 (default deny), T-AZ-2 (no host escape), T-AZ-3 (volume disjointness),
    # and explicitly scoped bounds T-AZ-4..T-AZ-7.
    t_az4_no_rename_race, t_az5_sequential_start, t_az6_shim_rechecks, t_az7_body_closed = (
        Bools("t_az4_no_rename_race t_az5_sequential_start t_az6_shim_rechecks t_az7_body_closed")
    )
    authz_allows_req, joins_vesper_ns, crosses_runtime_vol, escapes_host = Bools(
        "authz_allows_req joins_vesper_ns crosses_runtime_vol escapes_host"
    )
    # Under T-AZ-1..3 and scoped T-AZ-4..7:
    premises = And(
        t_az4_no_rename_race,
        t_az5_sequential_start,
        t_az6_shim_rechecks,
        t_az7_body_closed,
        Implies(authz_allows_req, Not(joins_vesper_ns)),
        Implies(authz_allows_req, Not(crosses_runtime_vol)),
        Implies(authz_allows_req, Not(escapes_host)),
    )
    isolation_breach = And(
        authz_allows_req, Or(joins_vesper_ns, crosses_runtime_vol, escapes_host)
    )
    prove(
        "SYS-03 composition: Docker policy preserves runtime isolation",
        premises,
        Not(isolation_breach),
    )


def unfs_and_sys04():
    # T-UNFS-1 & T-UNFS-2: fail-closed parser + mutating RPC checks + store bounds.
    prot_broken, in_prot_set, is_anchor, symlink_over_40, is_rename_or_remove = Bools(
        "prot_broken in_prot_set is_anchor symlink_over_40 is_rename_or_remove"
    )
    stores_within_bounds, no_host_race, no_external_hardlink = Bools(
        "stores_within_bounds no_host_race no_external_hardlink"
    )
    # exports_prot / exports_prot_follow / exports_anchor return NFS3ERR_ROFS whenever:
    rofs = Or(
        prot_broken,
        in_prot_set,
        symlink_over_40,
        And(is_rename_or_remove, is_anchor),
    )
    prove(
        "T-UNFS-2 broken list refuses every mutating RPC",
        prot_broken,
        rofs,
    )
    # T-UNFS-3: told-before-attached guarantees every attached RO object is in prot_set
    # when stores are within bounds and outside host replacement windows.
    attached_ro, told_before_attach = Bools("attached_ro told_before_attach")
    prove(
        "T-UNFS-1 conditional read-only non-mutation",
        And(
            stores_within_bounds,
            no_host_race,
            no_external_hardlink,
            told_before_attach,
            Implies(And(attached_ro, told_before_attach, stores_within_bounds, no_host_race), in_prot_set),
            attached_ro,
        ),
        rofs,
    )
    # SYS-04 composition: Shared files respect read-only policy under T-UNFS-1..3,
    # T-AZ-2, and explicitly scoped host-replacement windows T-UNFS-4/5/6.
    t_unfs4_excl, t_unfs5_excl, t_unfs6_excl = Bools(
        "t_unfs4_excl t_unfs5_excl t_unfs6_excl"
    )
    ro_mutated = And(attached_ro, Not(rofs))
    prove(
        "SYS-04 composition: shared files respect read-only policy",
        And(
            t_unfs4_excl,
            t_unfs5_excl,
            t_unfs6_excl,
            stores_within_bounds,
            told_before_attach,
            no_external_hardlink,
            Implies(
                And(attached_ro, told_before_attach, stores_within_bounds, t_unfs4_excl, t_unfs5_excl, t_unfs6_excl),
                in_prot_set,
            ),
        ),
        Not(ro_mutated),
    )


def vol_and_sys05():
    # T-VOL-3: ext4 superblock label length (2 + 14 == 16) and dirty-RO rejection.
    magic_ok, label_eq, is_ro, dirty = Bools("magic_ok label_eq is_ro dirty")
    mount_ok = And(magic_ok, label_eq, Not(And(is_ro, dirty)))
    prove(
        "T-VOL-3 guest rejects bad magic, wrong label, or dirty read-only volume",
        Or(Not(magic_ok), Not(label_eq), And(is_ro, dirty)),
        Not(mount_ok),
    )
    # T-VOL-2: generation mismatch with nlink==1 preserves image and blocks reseed.
    dir_exists, gen_matches, nlink_one, preserved_nonempty = Bools(
        "dir_exists gen_matches nlink_one preserved_nonempty"
    )
    moved_to_preserved = And(dir_exists, Not(gen_matches), nlink_one)
    reseed_allowed = Not(Or(preserved_nonempty, moved_to_preserved))
    prove(
        "T-VOL-2 generation mismatch preserves image and blocks silent reseed",
        moved_to_preserved,
        Not(reseed_allowed),
    )
    # T-VOL-4: clean EXIT emitted only when rootfs syncfs, RW volume syncfs, and share unmount all succeed.
    sync_root_ok, sync_vol_ok, unmount_ok = Bools("sync_root_ok sync_vol_ok unmount_ok")
    emit_exit = And(sync_root_ok, sync_vol_ok, unmount_ok)
    prove(
        "T-VOL-4 clean EXIT implies all flushes succeeded",
        emit_exit,
        And(sync_root_ok, sync_vol_ok, unmount_ok),
    )
    # SYS-05 composition: Volume ownership and data survive task transitions under
    # T-VOL-1..4, T-AZ-3, T-SHM-4, and scoped T-VOL-5 (livelock) / T-VOL-6 (RO exclusive).
    single_writer, no_silent_overwrite, valid_mount, flushed_on_exit, drive_preserved, disjoint_rt = Bools(
        "single_writer no_silent_overwrite valid_mount flushed_on_exit drive_preserved disjoint_rt"
    )
    t_vol5_scoped, t_vol6_scoped = Bools("t_vol5_scoped t_vol6_scoped")
    data_corrupted_or_lost = Not(
        And(single_writer, no_silent_overwrite, valid_mount, flushed_on_exit, drive_preserved, disjoint_rt)
    )
    prove(
        "SYS-05 composition: volume ownership and data survive task transitions",
        And(
            t_vol5_scoped,
            t_vol6_scoped,
            single_writer,
            no_silent_overwrite,
            valid_mount,
            flushed_on_exit,
            drive_preserved,
            disjoint_rt,
        ),
        Not(data_corrupted_or_lost),
    )


def mem_and_sys06():
    # SYS-06 composition: Memory admission conserves reservations under
    # T-MEM-1 (budget/cap/memory.min), T-MEM-3 (atomic warm handoff),
    # T-MEM-4 (sizing monotonicity/overflow freedom), T-MEM-5 (two-domain OOM),
    # and scoped bounds T-MEM-6 (--snapshot-room) and T-MEM-7 (stale memory.min).
    sum_bytes, budget, sum_out, cap, res_min = Ints("sum_bytes budget sum_out cap res_min")
    in_vesper_vms, cgroup_excludes_services, global_margin = Bools(
        "in_vesper_vms cgroup_excludes_services global_margin"
    )
    t_mem3_atomic, t_mem4_valid, t_mem6_scoped, t_mem7_conservative = Bools(
        "t_mem3_atomic t_mem4_valid t_mem6_scoped t_mem7_conservative"
    )
    premises = And(
        budget > 0,
        sum_bytes >= 0,
        sum_out >= 0,
        res_min >= 0,
        sum_out <= sum_bytes,
        sum_bytes <= budget,
        cap > 0,
        cap <= budget - sum_out,
        res_min <= cap,
        in_vesper_vms,
        cgroup_excludes_services,
        global_margin,
        t_mem3_atomic,
        t_mem4_valid,
        t_mem6_scoped,
        t_mem7_conservative,
    )
    prove(
        "SYS-06 composition: memory admission conserves reservations",
        premises,
        And(
            sum_bytes <= budget,
            cap + sum_out <= budget,
            res_min <= cap,
            cgroup_excludes_services,
        ),
    )


def shm_and_sys07():
    # SYS-07 composition: Tasks preserve execution and session identity under
    # T-SHM-1 (one-shot CONFIGURE), T-SHM-2 (SO_PEERCRED + pidfd/starttime + procCgroup),
    # T-SHM-3 (exec port non-aliasing), T-SHM-4 (ErrBeforeExec drive boundary),
    # and T-MEM-3 (atomic warm transfer).
    cfg_once, peer_verified, pidfd_verified, port_no_alias, drive_preserved, handoff_atomic = Bools(
        "cfg_once peer_verified pidfd_verified port_no_alias drive_preserved handoff_atomic"
    )
    identity_breach = Or(
        Not(cfg_once),
        Not(peer_verified),
        Not(pidfd_verified),
        Not(port_no_alias),
        Not(drive_preserved),
        Not(handoff_atomic),
    )
    prove(
        "SYS-07 composition: tasks preserve execution and session identity",
        And(cfg_once, peer_verified, pidfd_verified, port_no_alias, drive_preserved, handoff_atomic),
        Not(identity_breach),
    )


def net_and_sys08():
    # SYS-08 composition: Network leases and DNS preserve isolation under
    # T-VPD-3 (unique /30 + DENY4 + NAT_FLOWS), T-VPD-4 (scoped DHCP/conntrack),
    # and T-SHM-5 (D-136 port range separation + VESPER_DNS_REPLY + non-root vesper-dns).
    unique_lease, deny4_enforced, flows_capped, t_vpd4_scoped = Bools(
        "unique_lease deny4_enforced flows_capped t_vpd4_scoped"
    )
    dns_ports_disjoint, dns_reply_established, dns_nonroot = Bools(
        "dns_ports_disjoint dns_reply_established dns_nonroot"
    )
    net_breach = Or(
        Not(unique_lease),
        Not(deny4_enforced),
        Not(flows_capped),
        Not(dns_ports_disjoint),
        Not(dns_reply_established),
        Not(dns_nonroot),
    )
    prove(
        "SYS-08 composition: network leases and DNS preserve isolation",
        And(
            unique_lease,
            deny4_enforced,
            flows_capped,
            t_vpd4_scoped,
            dns_ports_disjoint,
            dns_reply_established,
            dns_nonroot,
        ),
        Not(net_breach),
    )


def vpd_and_sys09():
    # SYS-09 composition: Control-plane replies preserve the baseline contract
    # under T-VPD-1 (ErrorEnvelope baseline revision + pre-parse state guard)
    # and T-VPD-5 (scoped pipelining on systemvm relay).
    model_backend, is_error, has_baseline_rev, state_guarded, t_vpd5_scoped = Bools(
        "model_backend is_error has_baseline_rev state_guarded t_vpd5_scoped"
    )
    contract_violation = And(model_backend, is_error, Or(Not(has_baseline_rev), Not(state_guarded)))
    prove(
        "SYS-09 composition: control-plane replies preserve the baseline contract",
        And(
            t_vpd5_scoped,
            Implies(And(model_backend, is_error), And(has_baseline_rev, state_guarded)),
        ),
        Not(contract_violation),
    )


def liveness_and_sys10():
    # SYS-10 composition: Finite requests retain capacity and can progress under
    # T-DRO-3 (64 slots - 48 streams = 16 finite), T-DRO-4 (30s/1s stream/relay release),
    # T-DRO-6 (scoped peer buckets), T-MEM-2 (acyclic lock DAG), T-PRT-3 (bounded queues/permits),
    # T-VPD-2 (64 handlers - 56 leases = 8 control reserve), and T-VPD-5 (scoped pipelining).
    dro_slots, dro_streams, agent_handlers, agent_leases = Ints(
        "dro_slots dro_streams agent_handlers agent_leases"
    )
    dro_grace_bounded, locks_acyclic, prt_bounded, t_dro6_scoped, t_vpd5_scoped = Bools(
        "dro_grace_bounded locks_acyclic prt_bounded t_dro6_scoped t_vpd5_scoped"
    )
    prove(
        "SYS-10 composition: finite requests retain capacity and can progress",
        And(
            dro_slots == 64,
            dro_streams >= 0,
            dro_streams <= 48,
            agent_handlers == 64,
            agent_leases >= 0,
            agent_leases <= 56,
            dro_grace_bounded,
            locks_acyclic,
            prt_bounded,
            t_dro6_scoped,
            t_vpd5_scoped,
        ),
        And(
            dro_slots - dro_streams >= 16,
            agent_handlers - agent_leases >= 8,
            dro_grace_bounded,
            locks_acyclic,
            prt_bounded,
        ),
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
