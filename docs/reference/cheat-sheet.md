---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: reference
audience: operators
---

# Cheat sheet

Common commands for building, running, diagnosing, and testing Vesper from a repository checkout.

## Build and unit tests

```sh
make build && make lint
ulimit -n 4096 && cargo test
make shim-test
```

## System VM and Docker lifecycle

```sh
make systemvm-prepare
vesper start
docker run --rm --runtime vesper alpine:3.22 true
vesper status
vesper doctor
vesper stop
```

Start with extra RAM, host shares, and the BuildKit builder microVM:

```sh
vesper start --cpus 4 --memory-mib 4096 --share "$PWD" --builder
```

## Firecracker API (`vesperd`)

Start `vesperd` against a real jailed microVM in the System VM:

```sh
vesperd --id demo --socket run/vesperd.sock
```

Start `vesperd` against the in-memory model backend (no microVM):

```sh
vesperd --backend model --socket run/vesperd.sock
```

Manage staged files and snapshots in the System VM store:

```sh
vesperd store list
vesperd stage --id demo share:/path/on/mac /dest-in-jail
```

## Governance and documentation checks

```sh
make contract-check && make contract-test
make surface-matrix-check && make behavior-matrix-check
make validate-entitlements
python3 harness/check_docs.py --strict
python3 -m unittest discover -s harness/tests
python3 scripts/harness/check_structure.py --root .
```
