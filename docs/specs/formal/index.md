---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification suite

This directory holds self-contained, proof-ready normative specifications for Vesper's security-critical and concurrency-critical subsystems. Every constant, regex, BNF grammar, arithmetic formula, state transition, and known bound is extracted directly from the implementation on `main` (verified 2026-12-11) so that a verification engineer can encode each subsystem in TLA+, Lean 4, Kani, or Verus without guessing undocumented behaviour.

All specifications rely on the shared trusted computing base axioms (`TCB-1` through `TCB-8`) and adversary classes (`ADV-1` through `ADV-5`) defined in [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes). All accepted assumptions, conditional guarantees, and residual bounds are indexed in [assumptions.md](assumptions.md) and machine-checked via [assumptions.toml](../../../verification/assumptions.toml).

## Verification status

[Reproduction instructions and scope](../../contribute/formal-verification.md) describe the
checks in CI. Run `make verification-report` for the [registry](../../../verification/obligations.toml)
of 31 targets, 16 bounds and ten proposed system goals. The catalogue lists
candidate tools. A verified documentation status refers to source review only.

## Specification catalogue (proof-priority order)

| Tier | Specification | Subsystem scope | Primary proof targets |
|---|---|---|---|
| 1 | [docker-ro.md](docker-ro.md) | `vesper-docker-ro` allow-list proxy, `dockersock/relay`, `vesper-runc` socket swap | Lean 4 / Verus (URI canonicalisation, allow-list soundness), TLA+ (slot caps, half-close liveness) |
| 1 | [memadmit.md](memadmit.md) | `vesper-memadmit` budget ledger, `SizeOf` / `ceiling_of` / `idle_of`, OOM classes, lock-ordering DAG | TLA+ (deadlock freedom, budget conservation, atomic handoff), Lean 4 / Kani (sizing arithmetic) |
| 1 | [authz.md](authz.md) | `vesper-authz` 32-route policy, honesty checks, `checkCreate`/`checkStart` predicates, TOCTOU bounds | Lean 4 / Verus (default-deny soundness), TLA+ (runtime-class volume disjointness) |
| 2 | [volumes.md](volumes.md) | Named volume lifecycle, `st_nlink == 2` exclusivity, ext4 superblock verify, `volsync` barrier, thin admission | TLA+ (single-writer exclusion, `COR-01` preservation), Lean 4 / Verus (disk admission, superblock parser) |
| 2 | [ports-and-proxy.md](ports-and-proxy.md) | Host bind planner, loopback enforcement, TCP/UDP wire framing, `/events` reconciliation, socket claiming | Anneal / Lean 4 (UDP header admission), Kani / Verus (remaining codec, loopback filter), TLA+ (flow-table bounds, session liveness) |
| 2 | [vesperd-api.md](vesperd-api.md) | `vesperd` 38-route model state machine, `--backend systemvm` relay automaton, `vesper-agent` v1 BNF, ADR 0008 egress | Lean 4 / Kani (error precedence, BNF, RFC 1918/6890 CIDR rules), TLA+ (turn clock, handler reserve) |
| 3 | [unfs-shares.md](unfs-shares.md) | `vesper-unfs` inline `ID.prot.list` grammar, NFSv3 mutating-RPC predicates, 6 bounded stores, 8 `unfs3` patches, conditional RO theorem | TLA+ (told-before-attached atomicity), Kani / Verus (fail-closed parser, seccomp/cap bounds) |
| 4 | [shim-and-warmpool.md](shim-and-warmpool.md) | Containerd Task v3 5x17 matrix, port-1025 BNF, warm standby pool, `FastDeleteDocker`, crash recovery, drive cache, `D-136` DNS | TLA+ (one-shot `CONFIGURE`, port non-aliasing, `ErrBeforeExec` drive safety), Verus (`SO_PEERCRED`, `tc` rules) |

## Notation and conventions

- Integer arithmetic: `/` denotes integer floor division (`floor(a / b)`); `mod` denotes non-negative remainder; `align64k(x) = (x / 65536) * 65536`; `even(x) = x + (x mod 2)`.
- Slice and integer ranges: `[a..b)` denotes a half-open slice or integer interval `{x | a <= x < b}` (matching Go `s[a:b]`); `a..=b` denotes a closed inclusive interval `{x | a <= x <= b}`.
- Logical operators: `&&` (and), `||` (or), `!` (not), `in` / `not in` (set membership), `->` (transition or implication), `<=>` (if and only if).
- Wire grammars: RFC 5234 ABNF inside fenced `abnf` blocks; exact byte widths and endianness stated for binary headers.
- Global lock ordering: all System VM file locks obey the strict partial order `{L_mvm, L_vpd, L_wb} < L_warm < L_mem`, with `L_stat` as a non-nesting leaf (proved in [memadmit.md](memadmit.md#6-global-lock-ordering-dag)) and `AdmitLock` (`/var/lib/vesper/state/microvm/drives/.admit`) independent of the memory/lifecycle locks ([volumes.md](volumes.md)).
- Explicit known bounds: every specification separates verification obligations (`T-*`) from documented residual bounds and accepted TOCTOU windows so model checkers encode exact preconditions rather than over-claiming unverified properties.
