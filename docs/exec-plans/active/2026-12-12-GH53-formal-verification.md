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
- [ ] Prove correspondence for async I/O, cancellation and mixed-language adapters.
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
- [ ] Prove SYS-02 across socket routing, forwarding, authorization and Docker effects. All four prerequisite targets have evidence.
- [ ] Resolve the T-MEM-5 counterexample before relying on global victim priority in SYS-06.
- [ ] Close remaining implementation gaps and compose system-level theorems.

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
The [conditional score proof](../../specs/formal/memadmit.md#51-counterexample-to-strict-class-ordering)
cannot establish unconditional victim priority. That requires a different
enforcement mechanism or an explicit change to the requirement.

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

This plan remains active while any subsystem lacks implementation proofs.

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
