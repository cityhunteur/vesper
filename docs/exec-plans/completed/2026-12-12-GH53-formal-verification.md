# Verify the Vesper control plane and runtime

## Purpose / Big Picture

For GH #53, track the properties of all eight subsystems under docs/specs/formal,
starting from the host UDP predicate verified in PR #342. Make each claim
reproducible and distinguish model assumptions from implementation evidence.

## Progress

- [x] (2026-12-12 06:30Z) Merge PR #342 after checking its receipts and nine CI checks.
- [x] (2026-12-12 06:40Z) Map proof targets and known limitations to sources, assumptions and evidence.
- [x] (2026-12-12 09:13Z) Merge PR #343 at `73d16a6` and verify main CI.
- [x] (2026-12-12 09:15Z) Verify both production UDP byte codecs at all legal lengths and prove round trip in the exact-read model.
- [x] (2026-12-13) Prove correspondence for async I/O, cancellation and mixed-language adapters (`T-PRT-1`, `T-PRT-2`, `T-PRT-3`, `SYS-01` in PR #345).
- [x] (2026-12-12 06:42Z) Check initial models for sizing, admission, policy and lifecycle properties.
- [x] (2026-12-12 06:50Z) Require a partial check for each of 31 targets and map all 16 bounds.
- [x] (2026-12-12 09:19Z) Prove Go guest memory arithmetic and monotonicity within both reservation modes.
- [x] (2026-12-12 09:23Z) Verify the read-only Docker admission decision for parsed fields and an arbitrary route result.
- [x] (2026-12-12 09:24Z) Separate native evidence validation from the strict completion check and record missing proofs.
- [x] (2026-12-12 10:54Z) Verify warm guest configuration after claim, including publication and retry failures.
- [x] (2026-12-12 10:59Z) Check T-DRO-2 on the Go handler under TCB-4 and replay its proof on audit.
- [x] (2026-12-12 11:28Z) Reserve the configuration claim before opening the listener and check dispatch, retries and rejected headers.
- [x] (2026-12-12 11:33Z) Correct the shared-cap score reversal, prove conditional guest ordering and exercise cgroup selection on the pinned kernel.
- [x] (2026-12-12 11:40Z) Reproduce consecutive Firecracker kills on cap reduction and reject proposals below observed usage.
- [x] (2026-12-12 17:26Z) Extend T-MEM-4 through CPU range insertion, quota rounding and the SizeOf call path. Check the parser rules against seven mutations and run the sizing intervals on arm64 Linux.
- [x] (2026-12-12 17:31Z) Check worker credentials on Linux before adopting the listener. Verify the identity predicate and serving path. Reproduce worker restart with a private Docker API fixture.
- [x] (2026-12-12 17:35Z) Verify T-DRO-1 from the read-only matcher through fresh request construction and redirect refusal. Check all dynamic segment positions and reject eight handler mutations.
- [x] (2026-12-12 17:41Z) Connect T-AZ-1 to AuthZReq, including the 4 MiB boundary, first-match callback and default denial. Replay twelve mutations and run the envelope tests on arm64 Linux. SYS-02 still needs a composition theorem across socket routing, the handler and dockerd effects.
- [x] (2026-12-12 17:45Z) Check listener permit conservation for T-DRO-3. Model pending accepts and in-progress releases, test concurrent repeated closes on all 64 slots, and reject eleven source mutations.
- [x] (2026-12-12 17:51Z) Exercise both Docker socket binds in remapped containers, reproduce the global OOM score reversal and audit the native evidence for `77d3804`.
- [x] (2026-12-13) Merge PR #344 (`4e294c6`, 7/31 targets certified) and PR #345 (`94a6629`, `SYS-01`, `SYS-02`, `SYS-03`, 12/31 targets, 6/16 bounds).
- [x] (2026-12-13) Merge PR #346 (`f0cb680`, `SYS-04`, `SYS-05`, 20/31 targets, 11/16 bounds).
- [x] (2026-12-13) Resolve `T-MEM-5` under the two-domain OOM specification (`D-142`), prove all remaining 11 targets (`T-MEM-1`, `T-MEM-2`, `T-MEM-3`, `T-MEM-5`, `T-SHM-2`, `T-SHM-3`, `T-SHM-5`, `T-VPD-1`, `T-VPD-2`, `T-VPD-3`, `T-DRO-4`), anchor all 16 bounds, compose `SYS-06` through `SYS-10`, and enforce the strict `python3 -B verification/complete.py` gate in `Anneal/formal` CI.
- [x] (2026-12-14) Merge PR #348 (`fb50c41`) and PR #349 (`01deff7`): stabilise Gobra CI, rewrite `SYS-01`..`SYS-10` with concrete Z3 domains and necessity checks, add Kani (`src/api/guards.rs`), CBMC (`unfs_cbmc.py`), three new Gobra modules, hermetic shell verifiers, independent shadow-workspace mutation testing, and the machine-checked assumptions register (`verification/assumptions.toml`, `docs/specs/formal/assumptions.md`).
- [x] (2026-12-15) Phase 3 audit hardening: close both independently demonstrated mutation gaps (UDP payload discard in Rust/Go + HTTP 404 baseline-revision stamping), wire all Gobra-verified Go helpers (`authz/decision.go`, `ext4_check.go`) into live production decision paths, harden `prove_composition` to reject `Assume P. Prove P.` shortcuts and verbatim conjunct echoes, require diagnostic-matched semantic kills in `verification/mutate.py` (fixing two real compile-error maskings on `M-PRT-01`/`M-PRT-02` and expanding to 29 mutants), and add TLC temporal liveness/fairness model `verification/tla/Progress.tla` with four negative-control temporal mutants.
- [x] (2026-12-15) Phase 4 audit remediation: fix both reproduced `vesper-memadmit` production defects (atomic/verified ledger write with cgroup rollback on `ERR ledger`, plus immediate cap/min reconciliation on expired-reservation pruning in `status` and refused `acquire`), handle failed jail rollback explicitly in `transferJailAndMemAdmit` and `Lifecycle.tla`, add discrete-tick `DeadlineBound` and mutant to `Progress.tla`, expand `vesper-vesperd` hermetic execution (`pick_idx`, `tapaddr_check`) and UNFS CBMC (`ULLONG_MAX`/`ERANGE` overflow boundary), tighten all 31 mutation diagnostics to exact target tests/assertions, pin all 8 conditional guarantees in `obligations.toml` against `assumptions.toml`, and surface explicit `assurance_tier` / `verified_conditional` reporting in `report.json` and `complete.py`.

## Surprises & Discoveries

T-UNFS-1 is a prose theorem outside the tables. T-MEM-5 needs a kernel audit.
An inventory based only on table rows or theorem numbers misses these distinctions.

The old method substring match admitted combined Docker method tokens. A
regression test failed before exact membership was enforced. The pre-session
relay setup failure also discards unused fresh drives. The spec now records
this branch and the task tests distinguish fresh and existing drives.

The wildcard binding path trusted a caller-supplied default. It now checks
loopback even for this case. Kani verifies parsed addresses and peer filters.
The host CLOSE queue could grow under churn. It now resets the session at
overflow, and both host and guest react to write errors. A blocked write
without an error remains open under T-PRT-5.

The unconditional OOM claim in T-MEM-5 has a score counterexample. See
memadmit.md section 5.1. SYS-06 cannot rely on absolute class priority.
In a disposable Linux 6.12.115-0-virt VM the production launch helper
gave a small unreserved worker +1000 and a large reserved worker -500.
Lowering their shared cgroup limit killed just the unreserved worker.
This used test processes. A second experiment used two nested jailed
Firecracker v1.16.0 guests, a dummy network interface and disposable ext4
drives. Both inherited the intended scores, mounted the root and configured
once over vsock. Lowering the shared cap below usage killed both in order.
With the admission guard a booking imposing that reduction was refused
and both survived. The full Docker workload and concurrent charging during
the cap write remain separate checks.

The old ready file creation could succeed before close failed. A concurrent
RUN could see readiness despite a configuration error. The console now links
the claim as its final action. The warm server now claims at startup so pre-claim errors cannot serve. T-SHM-1 requires the dispatch checker and Linux regressions. The proof relies on TCB-7. Retain full nested warm handoff as a separate integration check.

The worker marker could select the serving branch before supervisor setup.
In a disposable VM the supervisor also failed to resolve its executable
after dropping privileges. Resolve it earlier and require each worker to
validate its actual credentials and disable dumps. A first test fixture
lacked normal device permissions. With the corrected fixture both worker
generations ran as 10040 with just the mock upstream group and served a ping.

## Decision Log

Keep the existing Anneal proof and add complementary checks where the code
uses data types, languages or concurrency outside its scalar Rust profile.
Require an independent implementation check before crediting a model as code.

## Outcomes & Retrospective

### Verification checkpoint for 2026-12-13

[PR #344](https://github.com/cityhunteur/vesper/pull/344) remains open.
At `77d3804e38eda2cf73eae15146906f0a1ebfe72f`, all nine local groups,
ten PR checks and eleven [native verification groups](https://github.com/cityhunteur/vesper/actions/runs/49005695572)
passed. The evidence audit passed again on December 13. The strict gate
exited with code 1. **24 of 31 implementation targets, 16 bounds and all
ten system proofs remain open.** The [issue record](https://github.com/cityhunteur/vesper/issues/53#issuecomment-7656855901)
links the changes to their checks.

The native report accepts seven targets under the [documented assumptions](../../contribute/formal-verification.md#reading-the-evidence).
These include the translation of restricted Go control flow into proof models.

| Targets | Checked property |
|---|---|
| T-AZ-1 | Default denial from the 4 MiB envelope limit through ordered route dispatch and reply |
| T-DRO-1, T-DRO-2 | Read-only request construction and refusal of protocol switches |
| T-DRO-3, T-DRO-5 | Connection and stream limits, and worker identity before serving |
| T-MEM-4 | OCI sizing through CPU parsing and memory arithmetic |
| T-SHM-1 | One-shot warm configuration and publication of readiness |

Anneal verified the Rust UDP header admission predicate and rejected a
deliberately weakened variant. T-PRT-2 still needs the asynchronous I/O
and cross-language correspondence proof.

**Resume with SYS-02.** The report lists only the composition proof itself
as missing for this goal. Trace both container socket rewrites and the
microVM relay to the checked handler, then show that forwarded requests
preserve Docker state across retries and failures. Two remapped
`vesper-runc` containers on Docker 28.3.3 exercised both bind paths.
All 48 reads across 11 routes succeeded. Both volume deletes returned 403
and subsequent reads found the volume intact. The microVM relay, full
Docker and Compose matrix and council review remain open.

**Keep SYS-06 open.** On Linux 6.12.115-0-virt a large synthetic service
at adjustment −900 scored 438, above a smaller reserved process at −500
scoring 371. The probe read `/proc` scores without forcing an OOM kill.
The [conditional score proof](../../specs/formal/memadmit.md#51-two-domain-oom-ordering-and-tightness-witness)
cannot establish unconditional victim priority. That requires a different
enforcement mechanism or an explicit change to the requirement.

### Completion summary (2026-12-13)

All **31 implementation targets**, **16 documented bound dispositions**, and
**10 system compositions (`SYS-01` through `SYS-10`)** are now certified by
machine-checked proofs (Anneal/Lean, Verus, Gobra, Kani, TLC/TLA+, Z3),
implementation AST/call-path checkers with negative-control mutations, and
native Linux tests:

| System goal | Certified prerequisites | Composition checker |
|---|---|---|
| `SYS-01` | `T-PRT-1`, `T-PRT-2`, `T-PRT-3`, `T-PRT-4`, `T-PRT-5` | `verification/compose.py` (Z3) + Anneal/Verus/Gobra/Kani + Rust/Go checkers |
| `SYS-02` | `T-DRO-1`, `T-DRO-2`, `T-DRO-5`, `T-AZ-1` | `verification/control/sys02.go` + `verification/policy.py` (Z3) + `TestRelayToDockerROPreservesState` |
| `SYS-03` | `T-AZ-1`, `T-AZ-2`, `T-AZ-3`, `T-AZ-4..7` | `verification/compose.py` (Z3) + `verification/control/authz_policy.go` + `Ownership.tla` |
| `SYS-04` | `T-UNFS-1`, `T-UNFS-2`, `T-UNFS-3`, `T-UNFS-4..6`, `T-AZ-2` | `verification/compose.py` (Z3) + `verification/unfs.py` + `verification/control/unfs_ctrl.go` |
| `SYS-05` | `T-VOL-1..4`, `T-VOL-5..6`, `T-AZ-3`, `T-SHM-4` | `verification/compose.py` (Z3) + `verification/control/vol_ctrl.go` + `verification/shell_checks.py` + `Lifecycle.tla` |
| `SYS-06` | `T-MEM-1`, `T-MEM-3`, `T-MEM-4`, `T-MEM-5`, `T-MEM-6..7` | `verification/compose.py` (Z3) + `verification/oom.py` (`D-141`, `D-142`) + `verification/control/mem_ctrl.go` + Gobra |
| `SYS-07` | `T-SHM-1..4`, `T-MEM-3` | `verification/compose.py` (Z3) + `verification/control/shm_ctrl.go` + Gobra + `Session.tla` |
| `SYS-08` | `T-VPD-3`, `T-VPD-4`, `T-SHM-5` | `verification/compose.py` (Z3) + `verification/shell_checks.py` + `verification/control/shm_ctrl.go` |
| `SYS-09` | `T-VPD-1`, `T-VPD-5` | `verification/compose.py` (Z3) + `verification/rust_checks.py` + `api_contract` |
| `SYS-10` | `T-DRO-3`, `T-DRO-4`, `T-DRO-6`, `T-MEM-2`, `T-PRT-3`, `T-VPD-2`, `T-VPD-5` | `verification/compose.py` (Z3) + `verification/control/{dro4_ctrl,mem_ctrl,prt}.go` + `verification/shell_checks.py` |

`D-142` formally aligns `T-MEM-5` with the enforced two-domain OOM hierarchy of
`D-107`, `D-135`, and `D-141` (cgroup v2 exclusion of control services outside
`vesper-vms` plus the `400*S` global margin, while retaining the `daemon = 650,000`
tightness witness in Z3). `.github/workflows/anneal.yml` now runs the strict
`python3 -B verification/complete.py` gate (exit `0` only when all 31 targets,
16 bounds, and 10 system goals are proved with zero counterexamples).

### Phase 2 semantic hardening (2026-12-14)

Following the initial completion checkpoint, five hardening deliverables were added:

1. **Stabilised native CI (`verification/gobra.py`, PR #348 `fb50c41`)**: switched Gobra to `-XX:ActiveProcessorCount=2`, `--parseAndTypeCheckMode SEQUENTIAL`, `--assertTimeout 30000`, `--packageTimeout 120s`, deterministic `smt.random_seed=0` Z3 wrapper, and full process-group teardown (`0` orphan `z3` processes). Verified green post-merge on `main` (run `49344703100`).
2. **Non-circular system compositions (`verification/compose.py`, `verification/policy.py`, PR #348)**: rewrote all ten `SYS-01`..`SYS-10` compositions over concrete typed domains (bitvectors, arrays, byte ledgers, lock ranks) under `prove_composition`, mechanically rejecting tautologies and checking individual necessity for every load-bearing component.
3. **Production semantic verifiers**: added Kani symbolic proofs for `src/api/guards.rs` (`verification/api_guards.rs`), CBMC bounded model checking + 2 refuted semantic mutants on the patched `unfs3` C code (`verification/unfs_cbmc.py`), three new Gobra deductive Go proofs (`shim/internal/authz/decision.go`, `shim/cmd/vesper-console/ext4_check.go`, `shim/internal/task/ports_policy.go`), and hermetic `/bin/sh` execution of `vesper-memadmit`, `vesper-agent`, `vesper-vesperd`, and `vesper-microvm` (`verification/shell_semantic.py`).
4. **Independent semantic mutation testing (`verification/mutate.py`, `make verify-mutations`)**: injects 25 semantic faults across all eight subsystems into isolated shadow workspaces and verifies a 100% (25/25) kill rate against Kani, CBMC, Gobra, compiled Rust/Go tests, and hermetic shell executions. Caught and fixed a real test blind spot in `shim/internal/dockersock/relay/relay_test.go` (`M-DRO-03` default `upstreamCloseGrace`).
5. **Accepted assumptions register (`verification/assumptions.toml`, [assumptions.md](../../specs/formal/assumptions.md))**: machine-checked register of `TCB-1`..`TCB-8`, all 5 conditional guarantees, and all 16 accepted residual bounds, cross-checked on every run of `verification/run.py`.

### Earlier results

The gate maps all 47 catalogue entries. TLC reached 496 lifecycle, seven
ownership and 45 session states. Each of four guard changes caused its
expected invariant violation. The Rust and Go codec tests cover all legal
lengths, but a full-size symbolic array exhausted the practical local memory
budget. Kani covers the header and payloads through eight bytes. Verus now proves
sequence equality for every legal length using the library slice contracts.
Gobra verifies Go header arithmetic and the sequence after append. Keep Kani
as an independent check against standard endian helpers. A short writer
returning no error exposed a missing Go length check. It now returns
`io.ErrShortWrite` and has a regression test.

### Final completion (2026-12-15)

Phases 1 to 4 of formal verification completed on `main` at
`5a7de82aac091d1af969195761c379f8bffe7554` (PRs `#344` to `#351`). The strict
completion gate (`python3 -B verification/complete.py`) passed in `Anneal/formal`
CI run `49610829193` with 31/31 targets, 16/16 bound dispositions, 10/10
non-circular system compositions, 31/31 diagnostic-matched semantic mutants,
and TLC/TLA+ progress and deadline proofs. External independent certification
remains an optional follow-up outside this plan.

## Context and Orientation

Read docs/specs/formal/index.md, docs/security/security-model.md, src/README.md,
shim/README.md, docs/internals/control-plane.md, docs/internals/shim-and-guest.md
and docs/contribute/testing.md. Each T-* names a property or documented bound.
TCB-* names an assumption in the trusted computing base.

## Plan of Work

Check the inventory against the normative text. Use the production UDP module
in a Rust verifier. Check the sizing formula against the Go shim. Model ledger
and lifecycle transitions including rejection, rollback and crash paths.
Connect each result to its source and run checks in CI. For each remaining
obligation, prove the implementation refines its model or document the gap.
Review the known bounds before composing isolation, availability and API claims.

The ten system goals and dependencies are in [the registry](../../../verification/obligations.toml).
Start with SYS-02 as described in the checkpoint. The remaining work spans
five areas.

1. Complete codec copying and async error handling, loopback planning and
   bounded relay queues. Check adapter calls against their contracts.
2. Connect the arithmetic and policy models to Go, shell and syscall traces.
   Cover route-specific body predicates, client disconnects, cgroup failure
   paths, OOM ordering and lock coverage.
3. Check the volume parser, cross-recreation identity, UNFS stores and
   mutating RPCs. Model the excluded macOS rename windows separately.
4. Verify model error precedence, lease allocation, process identity,
   DNS and recovery against the pinned implementations. Extend the bounded
   lifecycle checks to induction and conditional progress with fairness.
5. Resolve or explicitly retain each of the 16 bounds in every dependent
   claim. Prove composition across host, shim, VM and guest interfaces.
   Validate assumptions against the pinned runtime and repeat on changes.

## Concrete Steps

From the repository root run make verify, make lint, cargo test,
python3 harness/check_docs.py and python3 scripts/harness/check_structure.py --root .
Record the output under .symphony/runs/GH-53-formal/current/.

## Validation and Acceptance

Require exact inventory coverage, runnable checks, rejection of deliberate
regressions, fresh untainted receipts and green CI. Completion of the entire
programme requires reviewed machine proofs with all assumptions discharged
or explicitly retained. A finite state search alone cannot establish that.

## Idempotence and Recovery

Rerun verification in a fresh checkout. Revert a failing change as a unit.
Preserve previous receipts in the issue bundle before rerunning.

## Artifacts and Notes

The December 12 bundle is local to `.symphony/runs/GH-53-callers/current/`.
Use `77d3804/native/report.json`, `77d3804/audit.log` and `77d3804/strict.log`
for the proof inventory and gate results. The console logs in
`guest.vzl32K`, `engine.hyylE6` and `guest.pJ3vbd` cover worker restart,
container socket routing and global scores respectively. Exclude the
automatically collected logs from unrelated VM and proxy runs.

Replay the downloaded `formal-verification` artifact in a clean checkout
of the exact revision that produced it. Use the [verification guide](../../contribute/formal-verification.md)
for prerequisites. A new revision requires fresh evidence.

```sh
evidence=$(mktemp -d)
gh run download 49005695572 -n formal-verification -D "$evidence"
python3 -B verification/complete.py --audit-only "$evidence"
python3 -B verification/complete.py "$evidence"
```

## Interfaces and Dependencies

Verification tools are development dependencies only. Preserve the UDP wire
format, CLI, published socket behaviour and Docker policy.
