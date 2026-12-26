---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-26
page_type: reference
audience: security-reviewers
---

# Pre-GA security and threat-model review (TD-051)

This review evaluates Vesper's macOS host, Alpine System VM, and jailed Firecracker microVM containment boundaries against [Security model](security-model.md), [Threat model](threat-model.md), [Entitlements and sandbox](entitlements-and-sandbox.md), and Firecracker's upstream containment design at the pinned revision `d83d72b710361a10294480131377b1b00b163af8` (`v1.16.0`).

- **Review date**: 2026-12-26
- **Commit audited**: `c0c7aa6a` (plus live Apple M3 Pro verification on macOS 27.2.1)
- **Scope**: Backend A Parity GA (`vesperd`, `vesper-proxy`, `vesper-vmlauncher`, `vesper`, System VM overlay, Go shim, `vesper-unfs`, `vesper-authz`, `vesper-docker-ro`, `vesper-dns`, `vesper-memadmit`)
- **Formal assurance baseline**: `Anneal/formal` CI Phases 1 to 4 (`31/31` targets, `16/16` bound dispositions, `10/10` Z3 compositions, `31/31` semantic mutants, TLA+/TLC progress proofs; `D-142`)

## Control-by-control audit matrix

Every threat row in [Threat model](threat-model.md) and every containment pillar of Firecracker's design was verified against code and live test execution on 2026-12-26:

| Domain | Requirement / threat | Enforcement boundary | Live verification evidence (2026-12-26) | Status | Accepted residuals |
|---|---|---|---|---|---|
| Host entitlements | Minimal macOS entitlements; zero widening | `packaging/macos/*.entitlements` (`vesperd` and `vesper-proxy` empty `<dict/>`; `vesper-vmlauncher` only `com.apple.security.virtualization`) | `make validate-entitlements` PASS (`plutil` + Python exact key-set check) | Verified | `TD-046` (Developer ID signing / notarisation pending cert) |
| Host listeners & raw sockets | `vesperd` is the sole public control-plane endpoint; raw Firecracker/containerd sockets never reach macOS | `tests/listeners.rs`, `src/systemvm/bridge.rs` (`bridge_allowed_ports`: `1024`, `2375`, `2400`, `2401`), `0600`/`0700` socket creation | `cargo test --test listeners --test vesperd_socket --test vsock_peer` (`15/15` PASS); `make docker-conformance` (`26/26` PASS) | Verified | `TD-089` (single bridge socket shared across host clients) |
| Host Seatbelt sandboxes | Compromised host daemon cannot read user files (`$HOME`) or reach unauthorised endpoints (`ADR 0012`) | `src/sandbox.rs`, `launcher/Sources/vesper-vmlauncher/Sandbox.swift` (deny-by-default Seatbelt profile verified before serving) | `cargo test --test proxy_sandbox --test vesperd_sandbox` (`11/11` PASS); `scripts/macos/launcher-sandbox-probe.sh` (`7/7` denied under profile, SBPL metacharacter & `/` share refusals PASS) | Verified | `TD-090` (`sandbox_init` deprecation watch); `CE-0013` closed (`D-144`) |
| Published ports (LAN isolation) | Remote LAN peer cannot reach `-p` ports including `< 1024` bound on `0.0.0.0` (`D-126`) | `src/ports/listen.rs` (`is_loopback_peer` drop before bridge dial), 64-conn TCP cap (`D-093`), 1,024-flow UDP table (`D-077`) | `make ports-suite` (`20/20` PASS in nightly bundle `29f59a90`); `verify-udp` / `verify-anneal` formal proofs (`T-PRT-1..3`) | Verified | `TD-037` (loopback-only; non-loopback requires owner opt-in); `TD-118` |
| System VM confinement (`ADR 0010`) | No container runs as System VM root; privileged/host-namespace/unlisted Docker routes refused | `userns-remap` (`100000`), `vesper-authz` default-deny route allow-list, BuildKit isolated in rootless microVM (`D-122`) | `make systemvm-confine-suite` (`17/17` PASS); `verify-policy` (`T-AZ-1..3`, Gobra + Z3 proofs) | Verified | `TD-062` (`docker exec -u` refresh); `TD-112` (builder trust domain) |
| Mounted `/var/run/docker.sock` | Container binding Docker socket gets filtered read-only view with per-client caps (`D-127`) | `vesper-docker-ro` allow-list (`GET` only, no logs/exec/attach/mutations), 64/48/16 caps (`8` per microVM) | `make systemvm-docker-microvm-suite` (`34/34` PASS); `verify-policy` (`T-DRO-1..5`) | Verified | `TD-110` (read-only view exposes container environment); `TD-118` |
| Host shares into microVMs (`ADR 0009`) | Hostile guest cannot escape share, traverse symlinks, or mutate `:ro` binds | Per-microVM sandboxed `vesper-unfs` (namespaces, seccomp, `noexec`/`nosuid`/`nodev`), inode-identity & anchor-chain RO protection (`D-053`..`D-061`), isolated share tap | `make systemvm-docker-microvm-suite` (`34/34` PASS); `verify-contracts` (`T-UNFS-1..3`, CBMC proofs) | Verified | `TD-074` (~1 s reattach window on host atomic save, accepted at G4 `D-140`); `TD-038`, `TD-067` |
| Firecracker jailer & egress (`ADR 0007`, `ADR 0008`) | MicroVM runs unprivileged (`uid 10000` / `20000`), chrooted, seccomp mode 2, isolated netns, egress restricted to public IPv4 when `--network nat` | `jailer` pivot-root + cgroup v2, `vesper-stream-relay unix-chroot` (`Openat2` `RESOLVE_NO_SYMLINKS`), dual-layer `iptables` (`mangle`/`raw` + netns `DROP`), 1,024-flow cap | `make systemvm-launchapi-suite` (`20/20`), `make systemvm-vesperd-suite` (`19/19`), `make systemvm-snapshot-suite` (`27/27`), `make systemvm-egress-suite` | Verified | `TD-058` (VPN-routed public prefixes & DNS tunnelling); `CE-0007..0009`, `CE-0011..0012` closed (`D-144`) |
| Guest OCI posture & memory/CPU ceilings | Workload capabilities, `NoNewPrivileges`, and seccomp honoured; hostile guest cannot OOM-kill System VM daemons | `shim/internal/bundle/guest.go` (`CE-0004` closed `D-140`), `/sys/fs/cgroup/vesper-vms` cap (`D-107`), `vesper-memadmit` ledger, `memory.min` + `oom_score_adj` hierarchy (`-900` daemons / `-500` reserved / `+1000` unreserved, `D-135`, `D-141`, `D-142`) | `make systemvm-bounds-suite` (`8/8`), `make systemvm-docker-microvm-suite` (`34/34`), `Anneal/formal` (`T-MEM-1..5`, `SYS-06`) | Verified | `TD-116` (odd `vesperd` `mem_size_mib`); `TD-117` (default 2 GiB sizing guidance) |

## Firecracker containment model comparison (`d83d72b`)

Backend A executes stock Firecracker `v1.16.0` under stock `jailer` inside the System VM, inheriting Firecracker's own seccomp mode 2 filters, `pivot_root` jail, unprivileged UID separation (`10000` for shim workloads, `20000` for `vesperd` leases), and cgroup v2 resource limits. On macOS, Vesper layers Apple's `Virtualization.framework` VM isolation and deny-by-default Seatbelt profiles (`ADR 0012`) around all three host binaries (`vesperd`, `vesper-proxy`, `vesper-vmlauncher`) with zero kernel extensions and minimal entitlements (`com.apple.security.virtualization` on `vesper-vmlauncher` only).

## Review findings and GA disposition

- **Blockers**: None. Every enforced security boundary passed automated static, formal (`Anneal/formal`), and live Apple silicon runtime verification on 2026-12-26.
- **Open security debt (non-blocking for Backend A Parity GA, tracked in [tech-debt-tracker.md](../exec-plans/tech-debt-tracker.md))**:
  - `TD-007`: Structured per-API audit log records and host metrics emission beyond `tracing` request/connection logs.
  - `TD-046`: Apple Developer ID signing and notarisation of release binaries (awaiting a `Developer ID Application` certificate; ad-hoc hardened-runtime signing is active in pre-release builds).
  - `TD-089`: Splitting the launcher's vsock bridge into per-client sockets so `vesper-proxy` cannot reach port `1024`.
  - `TD-074`, `TD-058`, `TD-110`, `TD-118`: Documented, owner-accepted residuals (`D-127`, `D-140`).
- **Sign-off**: Internal pre-GA threat-model and security review (`TD-051`) complete on 2026-12-26; external third-party penetration testing remains optional post-GA.
