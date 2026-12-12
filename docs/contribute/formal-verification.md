---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-12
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
| verify-kani | Parsed bind and peer addresses, both directions of the seven-byte production header codec and arbitrary payloads up to eight bytes. | This harness bounds payload size. Use verify-codec for longer payloads. |
| verify-codec | Verus and Gobra check [UDP byte operations](../specs/formal/ports-and-proxy.md#42-udp-framing-grammar-7-byte-header) for every valid length, including independent negative controls. | Requires standard collection contracts, an exact-read model and correspondence of the two verifiers’ specifications. |
| verify-wire | One Rust-to-Go example per legal length plus CLOSE, EOF, Rust reader tests and a real Go relay round trip. | Test vectors sample payload contents. |
| verify-models | Z3 checks satisfiable premises and unsatisfiable negations for sizing, ledger steps, proxy slots, relay queue and flow transitions, stream arithmetic, handler reserve and lease offsets, DNS reply rules and conditional OOM score ordering. Also sorts the documented wait graph. | Exact reads, successful setup, complete lock paths, accurate counts and distinct leases are assumptions. The formulas model the code by hand. |
| verify-sizing | Gobra checks quota rounding, CPU ranges, memory sizing, overflow and monotonicity. The caller checker covers the OCI adapter and seven mutations. | [T-MEM-4 assumptions](../specs/formal/memadmit.md#31-oci-bundle-sizing-shiminternalbundlesizego) include stable inputs, 64-bit Go and standard library contracts. Shell and cgroup operations are separate. |
| verify-policy | The [Go checker](../../verification/upgrade.go) verifies T-DRO-2 under [the handler assumptions](../specs/formal/docker-ro.md#4-http-request-evaluation-state-machine). Gobra checks the Go read-only admission decision and refusal order. The Linux worker proof connects verified credential checks to service entry. The T-AZ-1 checker connects bounded reads, URI guards, method matching and response construction to the ordered dispatch proof. | T-DRO-1 trusts the Go regexp and HTTP contracts. Authz path matches and callback results remain abstract. |
| verify-contracts | Rust API contracts, Go bind, volume, upgrade and stream tests. Compiles the UNFS patch's parser and identity stores with a small C driver. | Test examples only. Excludes RPC dispatch, real path resolution, host replacement races and OS credential enforcement. |
| verify-linux | Linux worker rejection, non-root ledger cap regression, warm control, stale-volume, ext4 metadata and live Unix peer credential tests. | Excludes real guest mounts, process reuse and verification of every caller. |
| verify-standby | Gobra checks the configuration decision and retries. Z3 checks intermediate states. Go checks dispatch and races 32 callers. Startup cannot serve before acquiring the lock. | Requires [TCB-7 and the warm boot assumptions](../specs/formal/shim-and-warmpool.md#one-shot-configuration-evidence). |
| verify-tla | TLC checks three tasks competing for two reservations and one volume, sequential ownership for two classes, and one serialized exec port plus first start. Go tests check session boundaries. | Assumes rollback succeeds, a truthful guest, successful flush and atomic policy decisions. No unbounded liveness, filesystem or crash-recovery proof. |

TLC must also report the specific counterexamples for permitting a second
writer, mixing ownership, recycling a held port and discarding an uncertain
drive. A tool error or timeout fails the gate.

The [OOM counterexample](../specs/formal/memadmit.md#51-counterexample-to-strict-class-ordering)
is a required regression check. The model verifies the corrected guest ranking under its
shared-cap assumptions and reproduces the remaining global service counterexample.
The launcher check exercises the shell helper with a stand-in score file and checks
the warm, cold and vesperd settings. Kernel selection remains outside that proof.

## Completion criteria

On native Linux, `make verify-complete` runs `make verify`, audits the
evidence and returns a failure while any proof, disposition of a bound,
composition theorem or counterexample remains unresolved. This failure is
expected today. Normal CI runs the audit alone after verification.

To review an extracted `formal-verification` artifact on either supported
host, use a clean checkout of the job's commit and run the following.

```sh
python3 -B verification/complete.py --audit-only /path/to/extracted-artifact
python3 -B verification/complete.py /path/to/extracted-artifact
```

The audit rebuilds the inventory, checks the revision, checks all log digests
and required markers, validates Anneal receipts and compares Verus and Gobra
inputs with the checkout. Use a trusted CI artifact. Digests alone cannot
authenticate its origin. The audit reruns the Go caller and dispatch checkers and their mutations. It does not replay the solvers.

The report separates `checked_components` from `checked_targets`. The latter
requires an exact proof adapter. T-DRO-2 records its source and checker
digests and TCB-4 after both policy and contract checks succeed. T-SHM-1 additionally requires Linux control tests and replay of the Go dispatch checker under TCB-7. T-MEM-4 requires both the sizing proof and the arithmetic models. T-DRO-5 requires the worker proof, checked credential path and Linux tests. T-DRO-1 requires the matcher, segment proof, admission, request use and contract tests. T-AZ-1 requires both the checked policy path and authorization contract tests. T-DRO-3 requires the listener proof, the handler and the contract tests. A native run still has 24 outstanding targets and ten open system goals. The inventory
alone gives no proof credit.

The `outstanding` section
lists the next proof needed for each target, residual bounds and missing
dependencies including each system theorem itself. Only a checker for an
exact theorem can discharge that ID. Add a proof adapter and a negative
control when expanding coverage. Editing registry descriptions or deleting
a remaining task cannot close a target.

Each proposed system goal lists required targets and residual bounds. All
remain open. For each goal, trace the real entry points to the modeled
transitions, prove each caller establishes its callee's premises and check
that the guarantees hold across failures, retries and concurrent operations.
Eliminate each bound or explicitly scope the claim around it. Require a
reviewed composition proof under the [trust assumptions](../security/security-model.md),
plus System VM evidence for the pinned build. The
[active plan](../exec-plans/active/2026-12-12-GH53-formal-verification.md)
records follow-up work.
