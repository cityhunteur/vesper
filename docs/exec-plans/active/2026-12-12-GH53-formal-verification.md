# Verify the Vesper control plane and runtime

## Purpose / Big Picture

For GH #53, track the properties of all eight subsystems under docs/specs/formal,
starting from the host UDP predicate verified in PR #342. Make each claim
reproducible and distinguish model assumptions from implementation evidence.

## Progress

- [x] (2026-12-12 06:30Z) Merge PR #342 after checking its receipts and nine CI checks.
- [ ] Map proof targets and known limitations to sources, assumptions and evidence.
- [ ] Verify UDP wire encoding, rejection and payload preservation.
- [ ] Check sizing, admission, policy and lifecycle properties.
- [ ] Close remaining implementation gaps and compose system-level theorems.

## Surprises & Discoveries

T-UNFS-1 is a prose theorem outside the tables. T-MEM-5 needs a kernel audit.
An inventory based only on table rows or theorem numbers misses these distinctions.

## Decision Log

Keep the existing Anneal proof and add complementary checks where the code
uses data types, languages or concurrency outside its scalar Rust profile.
Require an independent implementation check before crediting a model as code.

## Outcomes & Retrospective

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

Keep the CI report and proof receipts with the commit that generated them.

## Interfaces and Dependencies

Verification tools are development dependencies only. Preserve the UDP wire
format, CLI, published socket behaviour and Docker policy.
