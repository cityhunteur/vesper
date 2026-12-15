---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-15
---

# Formal verification: accepted assumptions and conditional guarantees

This document is the normative index of every trust assumption, conditional
guarantee, and accepted residual bound referenced by Vesper's formal
verification suite. [assumptions.toml](../../../verification/assumptions.toml)
mirrors every entry in machine-checked form and is validated on every run of
[run.py](../../../verification/run.py) and
[complete.py](../../../verification/complete.py).

## 1. Trusted computing base axioms (`TCB-1`..`TCB-8`)

Every machine-checked proof operates under the explicit TCB axioms defined in
[security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes):

| ID | Scope |
|---|---|
| `TCB-1` | macOS host kernel, `Virtualization.framework`, APFS, and loopback networking |
| `TCB-2` | Signed Vesper host binaries (`vesper-vmlauncher`, `vesper-proxy`, `vesperd`) |
| `TCB-3` | System VM Linux 6.12 kernel (KVM, cgroup v2, namespaces, netfilter, `tc`, seccomp, `flock`, `openat2`, `SO_PEERCRED`, `pidfd`, OOM badness) |
| `TCB-4` | Pinned System VM userspace, Go/Rust standard libraries, `dockerd`, `containerd`, `runc`, `socat`, `iptables`, OpenRC |
| `TCB-5` | Firecracker v1.16.0 VMM and jailer isolation boundary (`vsock` CID routing, virtio devices, chroot UID `10000`/`20000`) |
| `TCB-6` | Reproducible System VM rootfs image and pinned `unfs3`/Go/Rust binaries |
| `TCB-7` | Guest Linux kernel and pre-workload `vesper-console`/initrd running on `/run` tmpfs |
| `TCB-8` | macOS `virtio-fs` host share transport |

## 2. Conditional guarantees

Where a property is proved under an explicit runtime precondition rather than
unconditionally, the precondition is encoded directly in the corresponding
non-circular `SYS-*` composition proof in
[compose.py](../../../verification/compose.py) and
[policy.py](../../../verification/policy.py):

| ID | Target | Decision | Condition and rationale | Status |
|---|---|---|---|---|
| `CG-MEM-5` | `T-MEM-5` | `D-141`, `D-142` | Inside `/sys/fs/cgroup/vesper-vms`, control services are excluded by cgroup v2 (`TCB-3`) and unreserved guests (`+1000`) unconditionally outscore reserved guests (`-500`) for `totalpages >= 2000` and `reserved <= totalpages`. Under global OOM, services (`-900`) outrank reserved guests while `daemon - reserved < 400*S`; runaway leaking daemons above that margin stay killable instead of triggering a kernel panic. | Accepted |
| `CG-DRO-3` | `T-DRO-3` | `D-127` | At least 16 finite slots remain free under maximum `/events` stream load (`48/64`). Four colluding non-stream clients holding 16 keep-alive connections each can still saturate all 64 slots. | Accepted |
| `CG-DRO-4` | `T-DRO-4` | `D-127` | `Progress.tla` proves discrete-tick deadline reclamation (`age <= GraceTicks` under urgent timer expiry) and starvation-free eventual progress under weak fairness; physical wall-clock timer accuracy (`time.NewTimer` and Linux scheduling jitter) remains `TCB-3`/`TCB-4`. | Accepted |
| `CG-SHM-1` | `T-SHM-1` | `D-139` | One-shot `CONFIGURE` finality assumes guest tmpfs `O_CREAT \| O_EXCL` atomicity and pre-workload `vesper-console` execution (`TCB-7`). | Accepted |
| `CG-UNFS-1` | `T-UNFS-1` | `D-140` | Read-only non-mutation holds within the fixed C store capacities (`PROT_FIXED=256`, `PROT_SEEN=768`, `PROT_PATHS=64`, `PROT_ANCHORS=2048`, `PROT_LINKS=40`), absent external host hardlinks, and outside the 1 s macOS replacement windows (`T-UNFS-4`/`5`/`6`). | Accepted |
| `CG-UNFS-2` | `T-UNFS-2` | `D-140` | CBMC symbolically verifies `prot_pair` over all 0..7-byte strings plus 20-digit `ULLONG_MAX`/`ERANGE` overflow boundaries and `prot_broken` fail-closed behaviour; stdio line framing and truncation in `prot_read` are verified by the compiled C suite (`verification/unfs.py`) under `TCB-4`/`TCB-6`. | Accepted |
| `CG-MEM-1` | `T-MEM-1` | `D-108`, `D-135` | Budget conservation excludes the `test-reserve` test hook, enforces atomic ledger write with cgroup rollback on failure (`ERR ledger`), and reconciles `cap == align64k(budget - sum_out)` on every `vesper-memadmit` command (`acquire`, `release`, `setup`, `status`). Between passive `PENDING_S` expiry and the next `vesper-memadmit` reconciliation, `cap <= align64k(budget - sum_out)` stays conservatively bounded; concurrent guest allocations remain `TCB-3`. | Accepted |
| `CG-MEM-3` | `T-MEM-3` | `D-135` | `transferJailAndMemAdmit` attempts jail rollback on ledger rename failure; if rollback also fails, it refreshes `shim.<slot>` `mtime` under `mem.lock` and returns an error so `tryWarmLaunch` never starts the guest and cleans up both `newJail` and the standby slot (explicitly modelled in `Lifecycle.tla`). | Accepted |

## 3. Accepted residual bounds (`16/16`)

All 16 bounds in [obligations.toml](../../../verification/obligations.toml) are
machine-checked against their specification rows, source anchors, and dependent
`SYS-*` compositions by [bounds.py](../../../verification/bounds.py):

| Bound | Subsystem | Decision | Accepted scope |
|---|---|---|---|
| `T-PRT-4` | Ports & proxy | `D-077` | Uninterrupted UDP session bounded below `2^32` flow creations; session reset clears `Flows` and ABA never bypasses `is_loopback_peer`. |
| `T-PRT-5` | Ports & proxy | `D-077` | Indefinite kernel-blocked write without error affects liveness only, never loopback isolation. |
| `T-AZ-4` | Authz | `D-120` | Unresolved rename-in-progress start fails closed whenever any non-vesper container holds an owned volume. |
| `T-AZ-5` | Authz | `D-120` | Concurrent `vesper` vs `vesper-runc` start is outside sequential API linearization; create enforces stored disjointness and launch enforces `st_nlink == 2`. |
| `T-AZ-6` | Authz | `D-120` | Authz `statfs` check is advisory; actual confinement is enforced by shim symlink checks and `vesper-unfs` `openat2(RESOLVE_NO_SYMLINKS\|RESOLVE_NO_XDEV)`. |
| `T-AZ-7` | Authz | `D-120` | Dockerd `>= 1 MiB` or non-JSON body omission fails closed on empty body; implicit restart policies are covered at create across stored containers. |
| `T-UNFS-4` | UNFS shares | `D-140` | Excluded 1 s macOS host-replacement window for RO file inside RW bind (`TD-074`). |
| `T-UNFS-5` | UNFS shares | `D-140` | Excluded 1 s macOS host-replacement window for anchor-chain directory (`TD-080`). |
| `T-UNFS-6` | UNFS shares | `D-140` | Excluded 1 s macOS host-replacement window for RO directory inside RW bind (`TD-081`). |
| `T-VOL-5` | Volumes | `D-120` | Simultaneous mount contention can livelock racers (`st_nlink >= 3` aborts all); single-writer safety holds unconditionally. |
| `T-VOL-6` | Volumes | `D-120` | RO named volume mounts claim the same `st_nlink == 2` link as RW mounts, preventing concurrent multi-reader mounts while preserving safety. |
| `T-DRO-6` | Docker RO | `D-127` | Unnamed Unix peers share one 16-slot bucket; non-container host processes use `pid:<pid>` (microVM relays remain bounded by `8`). |
| `T-MEM-6` | Memory admission | `D-135` | `--snapshot-room` books `ceiling + outside` against admission budget with `memory.min = 0` by design. |
| `T-MEM-7` | Memory admission | `D-135` | `FastDeleteDocker` unlinks `shim.<id>` immediately (updating `sum_bytes`) and reconciles `memory.min` on the next `vesper-memadmit` call. |
| `T-VPD-4` | Vesperd API | `D-117` | Upstream DHCP changes apply on the next `net=nat` launch; established conntrack flows follow Linux timeout defaults. |
| `T-VPD-5` | Vesperd API | `D-139` | HTTP pipelining on `--backend systemvm` resets the turn-clock heuristic on the first response; sequential Firecracker clients and `--backend model` are unaffected. |

## 4. Semantic verifier coverage, temporal progress, and independent mutation testing

Production code is checked directly by semantic verifiers rather than relying on
static string matching alone, and every Gobra-verified Go helper is called on the
live production decision path:

- **Rust**: Anneal/Lean (`src/ports/udp/header.rs`), Verus (`src/ports/udp/codec.rs`), Kani (`src/ports/address.rs`, `src/ports/udp/codec.rs`, `src/api/guards.rs`), and compiled contract suites covering all HTTP error paths including 404 baseline-revision stamping (`tests/api_contract.rs`).
- **Go**: Gobra (`udpframe/codec.go`, `vesper-docker-ro/identity.go`, `dockerro/admission.go`, `vesper-console/once.go`, `bundle/memory.go`, `authz/decision.go` called by `authz/policy.go`, `vesper-console/ext4_check.go` called by `volumes_linux.go`, `task/ports_policy.go` called by `task/service.go`).
- **C**: CBMC bounded model checking (`verification/unfs_cbmc.py`: `prot_pair` on 0..7-byte strings plus 20-digit `ULLONG_MAX`/`ERANGE` overflow boundaries, `prot_remember`, `prot_anchor`, `prot_match`, `prot_broken`) and compiled C driver (`verification/unfs.py` covering `prot_read` line framing and truncation) on `third_party/unfs3/patches/0006-protect-by-identity.patch`.
- **Shell**: Hermetic execution (`verification/shell_semantic.py` and `verification/oom.py`) of `vesper-memadmit` (10 scenarios including failed ledger-write rollback and expired-reservation cap reconciliation), `vesper-agent`, `vesper-vesperd` (`valid_tap`, `tapaddr_check`, `pick_idx` rotation/collision/wrap/exhaustion, `veth_ip`, 15 `DENY4` prefixes), and `vesper-microvm`.
- **Concurrency, temporal progress, and composition**: TLC/TLA+ safety models (`Lifecycle.tla` including failed warm-handoff rollback, `Ownership.tla`, `Session.tla`), TLC timed deadline & liveness model (`Progress.tla` proving `DeadlineBound`, `StreamReclamation`, `FiniteProgress`, `ControlProgress`, and `LockProgress` under weak fairness with five negative-control mutants), and Z3 assume-guarantee proofs (`verification/compose.py`, `verification/policy.py`) enforcing multi-component interaction, anti-tautology, individual necessity, anti-shortcut, anti-echo, and coupling. `report.json` classifies all 31 targets by explicit `assurance_tier` (`deductive_and_smt`, `bounded_symbolic`, `hermetic_execution_and_smt`, `model_and_contract_checks`) and marks system goals `verified_conditional` rather than claiming unconditional full-system proof.
- **Independent mutation testing**: [mutate.py](../../../verification/mutate.py) injects 31 semantic faults across all eight subsystems into isolated shadow copies of the production sources and requires a 100% kill rate matched against the exact expected test name, Gobra postcondition, or CBMC assertion (compilation, build, infrastructure, and wrong-test failures are classified as `infra_error` and fail the gate rather than counting as kills).
