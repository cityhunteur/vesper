---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-19
page_type: reference
audience: contributors
---

# Reproducing the verification checks

Run from the repository root. [The formal specifications](../specs/formal/index.md)
define 31 targets and 16 known bounds or exclusions. [The registry](../../verification/obligations.toml)
maps each to its principal source file and lists the evidence for each target.
The gate rejects an empty mapping. No target automatically becomes
a theorem when the job passes.

## Commands

Use the repository Rust toolchain, Go from shim/go.mod, Java 25,
curl, unzip, a C compiler, Python 3.11 or later and an activated virtual environment.

```sh
make verification-report
python3 -m pip install z3-solver==4.15.4.0
rustup toolchain install 1.100.1 --profile minimal
cargo install --locked kani-verifier@0.68.0
cargo kani setup
make verify-local
```

The local run skips Anneal and, on other platforms, Linux-only tests. On native x86-64 Linux with Landlock and seccomp,
run all available checks as in [CI](../../.github/workflows/anneal.yml).

```sh
cargo install --locked --debug cargo-anneal@0.2.0-alpha.18
cargo anneal setup </dev/null
make verify
```

The first TLC run downloads the TLA+ 1.7.4 jar. The runner checks its SHA-256
before execution. Kani installs its own nightly. The [tool installer](../../verification/toolchain.py)
checks SHA-256 before using Verus 0.2026.12.06.d8ac11a or the Gobra v26.09
jar from its public container image. The codec proof supports Apple silicon
macOS and x86-64 Linux. Keep the virtual environment active so Gobra finds
the installed Z3 executable. Rust 1.100.1 is for Verus only. Vesper builds
with its pinned 1.100.0 toolchain. No verifier ships in Vesper.

## Reading the evidence

`make verification-report` generates only `target/verification/inventory.json`.
Both verification runs remove the previous report before checking anything,
then write `target/verification/report.json` only after success. Check the mode,
revision, dirty flag and log digests before citing a result. The `passed` section
lists what ran. The `skipped` list identifies missing checks. The `checks` fields describe available checks even in inventory
mode. CI publishes the report, logs and Anneal receipts as `formal-verification`.

| Target | What the check establishes | Remaining assumption or gap |
|---|---|---|
| verify-anneal | Lean proof of the production header decision. Requires the pinned audit, source hashes and an audit failure for 65508. | Standalone selected unit under Anneal semantics. |
| verify-kani | Parsed bind and peer addresses (`T-PRT-1`), both directions of the seven-byte production header codec and symbolic payloads through eight bytes (`T-PRT-2`), and control-plane `BODY_LIMIT`, state-guard, and memory-hotplug bounds (`T-VPD-1`, `src/api/guards.rs`). | Hotplug divisibility harness bounds inputs to `u16` MiB (`64 GiB`); zero-divisor rejection is unbounded. |
| verify-codec | Verus and Gobra check [UDP byte operations](../specs/formal/ports-and-proxy.md#42-udp-framing-grammar-7-byte-header) for every valid length, including independent negative controls. | Requires standard collection contracts, an exact-read model and correspondence of the two verifiers’ specifications. |
| verify-wire | One Rust-to-Go example per legal length plus CLOSE, EOF, Rust reader tests and a real Go relay round trip. | Test vectors sample payload contents. |
| verify-models | Z3 checks satisfiable premises and unsatisfiable negations for sizing, ledger steps, proxy slots, relay queue and flow transitions, stream arithmetic, handler reserve and lease offsets, DNS reply rules, conditional OOM score ordering, and non-circular `SYS-01`..`SYS-10` compositions with automated anti-tautology and necessity witnesses. Also runs hermetic `/bin/sh` execution of `vesper-memadmit`, `vesper-agent`, `vesper-vesperd`, and `vesper-microvm` (`verification/shell_semantic.py`). | Accepted kernel/runtime assumptions are indexed in [assumptions.md](../specs/formal/assumptions.md) and `verification/assumptions.toml`. |
| verify-sizing | Gobra checks quota rounding, CPU ranges, memory sizing, overflow and monotonicity. The caller checker covers the OCI adapter and seven mutations. | [T-MEM-4 assumptions](../specs/formal/memadmit.md#31-oci-bundle-sizing-shiminternalbundlesizego) include stable inputs, 64-bit Go and standard library contracts. Shell and cgroup operations are separate. |
| verify-policy | The [Go checker](../../verification/upgrade.go) verifies T-DRO-2 under [the handler assumptions](../specs/formal/docker-ro.md#4-http-request-evaluation-state-machine). Gobra checks the Go read-only admission decision, Linux worker identity predicate, and `authz` volume-transition and escape-rejection predicates (`shim/internal/authz/decision.go`). `policy.py` proves non-circular `SYS-02` with necessity witnesses. | Trusts Go regexp/HTTP contracts (`TCB-4`) and Linux kernel credentials (`TCB-3`). |
| verify-contracts | Rust API contracts, Go bind, volume, upgrade and stream tests, Gobra deductive proofs for `ext4_check.go` (`T-VOL-3`) and `ports_policy.go` (`T-SHM-3`/`T-SHM-4`), CBMC symbolic model checking of the patched `unfs3` C identity stores and parser (`verification/unfs_cbmc.py`), and the compiled C driver (`verification/unfs.py`). | Host replacement windows (`T-UNFS-4`/`5`/`6`) remain explicitly scoped in [assumptions.md](../specs/formal/assumptions.md). |
| verify-mutations | Independent shadow-workspace mutation suite (`verification/mutate.py`) injecting 31 semantic faults across all eight subsystems and requiring exact target-test, Gobra-assertion, or CBMC-assertion diagnostic kills. | Compilation, tooling, and wrong-test failures are classified as `infra_error` and fail the gate; requires 100% semantic kill rate (31/31); writes `target/verification/mutation-report.json`. |
| verify-linux | Linux worker rejection, non-root ledger cap regression, warm control, stale-volume, ext4 metadata and live Unix peer credential tests. | Excludes real guest mounts, process reuse and verification of every caller. |
| verify-standby | Gobra checks the configuration decision and retries. Z3 checks intermediate states. Go checks dispatch and races 32 callers. Startup cannot serve before acquiring the lock. | Requires [TCB-7 and the warm boot assumptions](../specs/formal/shim-and-warmpool.md#one-shot-configuration-evidence). |
| verify-tla | TLC checks safety models (`Lifecycle.tla` including failed warm-handoff rollback, `Ownership.tla`, `Session.tla`) and timed deadline/liveness (`Progress.tla`: discrete-tick `DeadlineBound`, stream reclamation, finite/control starvation freedom, and strict lock-rank progress under weak fairness), plus five negative-control mutants. Go tests check session boundaries. | Finite-state models under weak fairness and discrete urgent timer ticks; wall-clock timer jitter remains `TCB-3`/`TCB-4`. |

TLC must also report the specific counterexamples for permitting a second
writer, mixing ownership, recycling a held port and discarding an uncertain
drive. A tool error or timeout fails the gate.

The [OOM ordering model](../specs/formal/memadmit.md#51-two-domain-oom-ordering-and-tightness-witness)
verifies both the shared-cap guest ranking (`+1000` over `-500` inside `vesper-vms`,
with control services outside the cgroup) and the global `daemon - reserved < 400*S`
margin, while retaining the global runaway-daemon tightness witness (`daemon = 650,000`)
as a required regression check. The launcher and init-script verifier exercises the
shell helper with a stand-in score file and checks the warm, cold, `vesperd`, and
seven `init.d/vesper-*` settings against six mutations. Kernel selection remains
outside that proof (`TCB-3`).

## Completion criteria

On native Linux, `make verify-complete` runs `make verify` and then runs
`python3 -B verification/complete.py`, which audits the native evidence and exits
non-zero if any of the 31 targets, 16 bound dispositions, 10 system compositions,
or counterexamples remain unresolved. Native `Anneal/formal` CI enforces this
strict gate on every pull request and push to `main`.

To review an extracted `formal-verification` artifact on either supported
host, use a clean checkout of the job's commit and run the following.

```sh
python3 -B verification/complete.py --audit-only /path/to/extracted-artifact
python3 -B verification/complete.py /path/to/extracted-artifact
```

The audit rebuilds the inventory, checks the revision, checks all log digests
and required markers, validates Anneal receipts and compares Verus and Gobra
inputs with the checkout. Use a trusted CI artifact. Digests alone cannot
authenticate its origin. The audit replays every Go, Rust, shell, C-patch,
OOM, and bound-disposition checker and its negative-control mutations. It does
not replay the solvers.

The report separates `checked_components` from `checked_targets`,
`bound_dispositions`, and `checked_system`. Each target requires an exact proof
adapter and negative-control mutations: for example, `T-DRO-2` records its
source and checker digests under `TCB-4` after both policy and contract checks
succeed, and `T-SHM-1` also requires Linux control tests and replay of the Go
dispatch checker under `TCB-7`. Every documented bound in `obligations.toml`
is anchored to its normative spec row, source code, and dependent system
composition in `verification/bounds.py`. The inventory alone gives no proof
credit.

The `outstanding` section lists any target, bound, or system composition that
lacks a verified receipt in the current run. Only a checker for an exact
theorem can discharge that ID. Add a proof adapter and a negative control when
expanding coverage. Editing registry descriptions or deleting a remaining task
cannot close a target.

Each system goal (`SYS-01` through `SYS-10`) depends on its required targets
and scoped bounds, plus its own composition proof (`verification/control/sys02.go`
for `SYS-02` and `verification/compose.py` for `SYS-01` and `SYS-03` through
`SYS-10`) under the [trust assumptions](../security/security-model.md). The
[completed plan](../exec-plans/completed/2026-12-12-GH53-formal-verification.md)
records programme milestones and artifact replay commands.
