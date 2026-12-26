# V1 adoption, distribution, and Backend A Parity GA programme

This ExecPlan is a living document. The sections Progress, Surprises & Discoveries, Decision Log, and
Outcomes & Retrospective must be kept up to date as work proceeds. It is maintained in accordance with
docs/contribute/plans.md.

Trackers: GitHub #59 (Phase 0 packaging and API contract), #53 (Phase 4 Docker UX), #103 (Phase 3 shim), and
#56 (Phase 5 Backend B, gated). Compat exceptions: CE-0001, CE-0003, CE-0007, CE-0008, CE-0009, CE-0011,
CE-0012, CE-0013 (all expiring 2027-03-31).

## Purpose / Big Picture

Vesper already delivers Phases 0 to 4 on Apple silicon M3+ (Backend A): `vesperd` relays all 38 pinned
Firecracker v1.16.0 routes to jailed microVMs by default (D-063), `vesper` is `dockerd`'s default microVM
runtime with a warm standby pool under 600 ms p50 (D-133, D-140), and internal formal verification Phases 1 to
4 pass strict `Anneal/formal` CI (PRs #344 to #351, archived in
[2026-12-12-GH53-formal-verification.md](../completed/2026-12-12-GH53-formal-verification.md)).

The bottleneck is no longer internal assurance. Continuing to harden internal proofs or jumping straight into a
ground-up Hypervisor.framework rewrite (Phase 5 Backend B, #56) would invest months before resolving three
urgent gaps:

1. Nightly owner-hardware evidence is stale and omits the default microVM runtime and memory-admission suites
   (`docs/generated/nightly/manifest.json` is from `333ff2ce`, 7.9 days old, with 7 unverified runtime commits
   since it ran, causing `python3 -I scripts/ci/nightly_evidence.py --check docs/generated/nightly` to exit 1).
2. Vesper cannot yet be installed cleanly outside a git checkout (`TD-046`, `TD-121`), and
   [design-v0.md](../../specs/design-v0.md) records zero external consumers of `vesperd`.
3. Eight compat exceptions expire on 2027-03-31 without a Linux aarch64 KVM reference baseline (`CE-0003`,
   `CE-0001`) or final GA disposition (`CE-0007` to `CE-0013`).

Vesper's strongest differentiation on macOS is a formally verified, Firecracker-API-compatible, sub-600 ms
hardware-isolated microVM sandbox runtime (`vesperd` plus the `vesper` containerd/Docker runtime). This
programme turns that technical asset into an installable product with external consumer proof and a closed
Backend A Parity GA checklist before deciding whether to fund Backend B.

## Progress

- [x] (2026-12-19) Archive completed formal-verification ExecPlan, write this strategic plan, and land three
      reusable harness safeguards: runtime-commit drift warnings in `scripts/ci/nightly_evidence.py`, default
      `vesper` microVM and bounds suites in `scripts/systemvm/nightly.sh`, and stale-active ExecPlan warnings
      in `harness/check_docs.py`.
- [x] (2026-12-19) M1.1: Merged PR #352 (`docs/319-vesper-diagrams`) into `main` at `8ff51ea7`.
- [x] (2026-12-19) M1.2 (Apple silicon): Ran `make nightly PUBLISH=1` at clean SHA `ba03049dcc4eda5ecb05afc4f0fa2d8c62141d67` (11/11 suites passed, including `systemvm-bounds-suite` 8/8 and `systemvm-docker-microvm-suite` 34/34; `nightly_evidence.py --check` exited 0 with 0 warnings) and committed refreshed `docs/generated/nightly/`.
- [x] (2026-12-19) M1.3: Closed open epics #103 (Phase 3) and #53 (Phase 4) as completed after `main` CI (`51e0815230b8787726e34f1e008573b5137bee01`) went 6/6 green.
- [x] (2026-12-21) M2.1 (`TD-121`, `TD-046`): Implemented `vesper init` (`--from-bundle` directory/tarball or upstream scripts) and standalone binary resolution (`scripts/systemvm/resolve-bin.sh`, `build-overlay.sh` prebuilt `build/shim/` support, Homebrew `pkgshare` layout in `packaging/homebrew/vesper.rb`); live-proven from `/tmp/vesper-clean.OkPLcW` outside any git checkout (`docker run --rm alpine:3.22 true` passed on default `vesper` runtime, warm-pool hit `1`, miss `0`).
- [x] (2026-12-21) M2.2 (`TD-046`, #59): Implemented `vesper install` and `vesper uninstall` around `com.vesper.systemvm.plist` (`plutil -lint` verified, idempotent uninstall, data preserved unless `--purge-data`, invalid labels rejected with exit `2`); tested in `tests/vesper_cli.rs` and live in `/tmp/vesper-clean.OkPLcW` (`NO_STRAY_PROCESSES=true`).
- [x] (2026-12-26) M2.3 (owner-approved ad-hoc pre-release): Cut tag `v0.1.0-rc.1` on `ea896373`, published
      GitHub pre-release with ad-hoc hardened-runtime `vesper-v0.1.0-rc.1-darwin-arm64.tar.gz`
      (`sha256=fd3f0027b93765a766637b5d2ea28e1e04913c05af92e72a883a4e83fb9b713f`), wired tag archive `url` +
      `sha256` (`f8bbd50ed7e7b113251254ec0d3ee8ecbd440f652667ed26c5c760e40dc662ff`) into
      `packaging/homebrew/vesper.rb`, and added `scripts/release/build-release.sh` with Developer ID +
      `notarytool` automation ready for when a `Developer ID Application` cert is installed (`TD-046` stays open
      for Developer ID signing/notarisation; `TD-121` resolved).
- [x] (2026-12-21) M2.4 (external consumer proof 1): Added standalone stdlib Python client
      `examples/firecracker-client/run_microvm.py` and CI test `tests/external_firecracker_client.rs`;
      passed 11/11 steps against real jailed Firecracker v1.16.0 via `vesperd --backend systemvm`
      (`GET /version` through `PUT /snapshot/create` and `PATCH /vm` `Resumed`).
- [x] (2026-12-21) M2.5 (external consumer proof 2): Added `scripts/examples/vesper-sandbox.sh` and
      [microvm-sandbox.md](../../operate/microvm-sandbox.md); live `--self-test` passed with exit `0` both
      with and without a read-only host workspace bind after fixing `O_PATH` `syncfs` `EBADF` in
      `shim/internal/shares/guest_linux.go` (`make systemvm-docker-microvm-suite` 34/34 pass).
- [x] (2026-12-26) M3.1 (owner-approved spend): Executed
      [2026-11-12-CE0003-linux-reference-run.md](../completed/2026-11-12-CE0003-linux-reference-run.md) on bare-metal
      GCP `c4a-highmem-96-metal` (`debian-13-trixie-arm64-v20261027`, Linux `6.12.113`, `d83d72b`), producing the
      official 816-test Linux aarch64 KVM pass set, `3.16–3.18 ms` boot p50 / `6,055–6,108/min` create-rate perf
      baseline, and 980-test comparison (`897/980` match, `747/816` pass-set agreement, `0` unexplained) committed in
      [linux-aarch64-reference-baseline.json](../../specs/linux-aarch64-reference-baseline.json) and
      [linux-vs-backend-a-comparison.md](../../specs/linux-vs-backend-a-comparison.md); host and disk deleted (`0`
      leftovers). `CE-0001` and `CE-0003` remain open only for owner GA waiver of the 69 Apple-vCPU/nested-KVM diffs
      and provisional 20% bare-metal perf threshold.
- [x] (2026-12-26) M3.2 (owner decision `D-144`): Accepted `CE-0007`, `CE-0008`, `CE-0009`, `CE-0011`, `CE-0012`,
      and `CE-0013` as permanent documented Backend A GA semantics (keeping the stock pinned Alpine `virt`
      kernel, `TD-054` resolved), closed all six in `docs/specs/compat-exceptions.yaml`, and re-captured
      `docs/specs/backend-a-parity-baseline.json` (`open=2`: `CE-0001`, `CE-0003`).
- [x] (2026-12-26) M3.3 (`TD-047`, `TD-051`, `TD-005`): Added and ran `make systemvm-ga-suite` (7/7 PASS on Apple
      M3 Pro: idle System VM memory `1345 MiB` <= `1536 MiB`, virtio-blk rate-limiter `108x` throttle at `2 MiB/s`
      plus runtime `PATCH`, logger & metrics pipes with 50 `FlushMetrics` bursts, `fio` sequential/random-4k fsync
      baselines, `iperf3` `6.33 Gbps` / `0.95 ms` RTT baseline, and `SIGKILL` launcher crash recovery preserving
      4 MiB volume SHA-256) and `make systemvm-soak-suite` (validated live in 122 s / 57 mixed-lifecycle containers,
      `0` failures, `0` daemon failures, `0` leftovers; 24-hour / 100-container unattended command ready);
      completed pre-GA threat-model and Firecracker containment audit (`TD-051` resolved in
      [pre-ga-security-review.md](../../security/pre-ga-security-review.md), `make systemvm-confine-suite` 17/17);
      and documented the `TD-005` self-hosted Apple silicon CI runner assessment in
      [nightly-evidence.md](../../operate/nightly-evidence.md).
- [ ] M4 (owner strategic gate): Revisit Phase 5 Backend B (#56) only after M2 produces adoption evidence;
      if approved, write the shim-to-Backend-B boundary ADR (D-017) and build the differential harness (#87)
      before any hypervisor port code.

## Surprises & Discoveries

- Observation: `python3 -I scripts/ci/nightly_evidence.py --check docs/generated/nightly` currently fails
  (exit 1) because `docs/generated/nightly/manifest.json` was captured on 2026-12-11 (`333ff2ce`, 7.9 days
  old against the 7-day limit), and 7 runtime commits landed under `src/`, `shim/`, `systemvm/`, and
  `launcher/` afterward (including the `#351` fixes to `vesper-memadmit` and `transferJailAndMemAdmit`).
  Evidence: `git log --oneline 333ff2ce..main -- src/ shim/ systemvm/ launcher/` and
  `python3 -I scripts/ci/nightly_evidence.py --check docs/generated/nightly`.
- Observation: After D-140 flipped `dockerd`'s default runtime to `vesper`, `scripts/systemvm/nightly.sh`
  still omitted `systemvm-docker-microvm-suite` and `systemvm-bounds-suite`, so `make nightly` did not
  exercise either the default runtime or the memory-admission path patched in `#351`.
  Evidence: `scripts/systemvm/nightly.sh` before this plan's safeguard commit.
- Observation: Running `scripts/examples/vesper-sandbox.sh --workspace ... --self-test` exposed two real
  findings: (1) `vesper-authz` refuses `--read-only` on the `vesper` runtime per ADR 0011, so the sandbox
  wrapper omits it and relies on `--rm` disposal plus `--user 65534:65534`; (2) `shim/internal/shares/guest_linux.go`
  called `unix.Syncfs(fd)` directly on an `O_PATH` descriptor in `unmountList`, which always returns `EBADF`
  on Linux and made `vesper-console serve` report exit `137` after cleanly exiting bind-mounted containers.
  Fixed via `syncPathFD` (reopen `/proc/self/fd/<fd>` as `O_RDONLY|O_NONBLOCK|O_CLOEXEC`) with Linux
  regression test `TestSyncPathFDWorksOnOPathDescriptors`.
  Evidence: `shim/internal/shares/guest_linux.go`, `shim/internal/shares/guest_linux_test.go`, live
  `vesper-sandbox.sh --workspace ... --self-test` (exit `0`), and `make systemvm-docker-microvm-suite`
  (34/34 pass).
- Observation: Running the clean-install E2E proof under minimal macOS `PATH` (resolving `/bin/bash` 3.2)
  exposed an unbound empty-array expansion (`SHARE_ARGS[@]`, `DATA_ARGS[@]`) in
  `scripts/systemvm/generate-launch-config.sh` under `set -u`. Fixed with `${arr[@]+"${arr[@]}"}` and
  re-verified end to end in `/tmp/vesper-clean.OkPLcW`.
  Evidence: `scripts/systemvm/generate-launch-config.sh` line 43 and clean-install transcript (43 s, exit 0).
- Observation: `docs/exec-plans/active/2026-12-12-GH53-formal-verification.md` had every `Progress` box
  checked and completion recorded on `main`, yet remained under `docs/exec-plans/active/` because
  `harness/check_docs.py` only checked completed plans for unchecked boxes, not active plans for all-checked
  boxes.
  Evidence: `harness/check_docs.py` (`check_exec_plans`).

## Decision Log

- Decision: Accept `CE-0007`, `CE-0008`, `CE-0009`, `CE-0011`, `CE-0012`, and `CE-0013` as permanent documented
  Backend A GA semantics and keep the stock pinned Alpine `virt` kernel (`D-144`).
  Rationale: All six represent intentional safety/operational boundaries (`ADR 0007`, `ADR 0012`, `ADR 0002`);
  keeping the stock kernel avoids a separate custom kernel build pipeline while `File` snapshots and warm
  microVMs meet GA targets. Only `CE-0001` and `CE-0003` remain open pending the Linux aarch64 KVM run (`M3.1`).
  Date/Author: 2026-12-26, cityhunteur (owner).
- Decision: Defer Phase 5 Backend B (#56) behind M1 to M3 rather than starting a Hypervisor.framework port
  immediately (D-143).
  Rationale: Backend B is larger than Phases 0 to 4 combined, still lacks the shim-boundary ADR (D-017) and
  the Linux reference baseline (`CE-0003`) required for differential verification (#87), and would not address
  zero-friction distribution or external consumer validation.
  Date/Author: 2026-12-19, confirmed by cityhunteur (owner) as D-143.
- Decision: Keep runtime-commit drift in `scripts/ci/nightly_evidence.py` as a warning only, never a blocking
  error when `docs/specs/` cites `docs/generated/nightly/`.
  Rationale: Owner-hardware suites cannot run in GitHub-hosted CI (`TD-005`), so making drift blocking would
  stall every runtime PR until a Mac ran `make nightly PUBLISH=1`. Calendar age, dirty tree, and failed suites
  remain blocking when cited.
  Date/Author: 2026-12-19, maintainer agent.

## Outcomes & Retrospective

Not yet completed. Initial planning and all three harness safeguards landed on local branch
`plan/2026-12-19-next-phase-and-safeguards` on 2026-12-19; M1 through M4 await execution and owner-gated
decisions.

## Context and Orientation

Key files governing this programme:

    docs/specs/design-v0.md                                 normative design, status, and release checklist
    docs/specs/compat-exceptions.yaml                       8 open compat exceptions expiring 2027-03-31
    docs/exec-plans/tech-debt-tracker.md                    open debt (P1: TD-120; packaging: TD-046, TD-121)
    docs/exec-plans/active/2026-11-12-CE0003-linux-reference-run.md
                                                            gated paid GCP aarch64 KVM run plan
    docs/operate/nightly-evidence.md                        owner-hardware nightly evidence procedure
    packaging/homebrew/vesper.rb                            pre-release Homebrew formula template
    packaging/macos/com.vesper.systemvm.plist               LaunchAgent template
    scripts/ci/nightly_evidence.py                          bundle validator (now checks runtime commit drift)
    scripts/systemvm/nightly.sh                             owner-hardware nightly runner
    harness/check_docs.py                                   knowledge-base checker (now warns on stale plans)

All runtime evidence currently comes from one Apple M3 Pro developer machine (`TD-005`). GitHub-hosted macOS
runners cannot boot Virtualization.framework guests with nested virtualisation.

## Plan of Work

Execute milestones in order; stop at every owner-gated step for explicit approval.

In **M1** (truthful evidence and clean tracker state), merge PR #352, run `make nightly PUBLISH=1` on a clean
checkout of `main` on Apple silicon (which now includes `systemvm-bounds-suite` and
`systemvm-docker-microvm-suite`), commit the refreshed `docs/generated/nightly/` bundle, and close epics #103
and #53 with links to the commit SHA and CI run.

In **M2** (installable product and external consumer proof), replace repo-local `make` prerequisites with a
verified asset bootstrap (`vesper init` or automatic download/verification in `vesper start`), add
`vesper install` and `vesper uninstall` wrapping `com.vesper.systemvm.plist` without widening entitlements or
sockets, and prepare the Homebrew formula for an owner-signed release tag. Alongside packaging, prove two
real external consumer paths: an unmodified external Firecracker API client running against `vesperd`, and a
turnkey disposable microVM sandbox recipe for untrusted builds or AI coding agents.

In **M3** (Backend A Parity GA before 2027-03-31), obtain owner approval for the ~$30 GCP
`c4a-highmem-96-metal` run (`CE-0003`/`CE-0001`), record GA dispositions for `CE-0007` to `CE-0013` (and
decide on a dedicated pinned microVM kernel for `CE-0011`, `TD-033`, and `TD-120`), run the remaining `TD-047`
suites (24-hour soak, crash recovery, back-pressure, rate limiter, `fio`, `iperf3`), complete the `TD-051`
security review, and assess a self-hosted Apple silicon runner (`TD-005`).

In **M4** (Backend B strategic gate), evaluate M2 adoption telemetry and M1/M2 demand before deciding whether
to start Phase 5 Backend B (#56). Do not write Backend B hypervisor code without the D-017 boundary ADR and
the differential parity harness (#87).

## Concrete Steps

From the repository root on `main` (after PR #352 merges):

    make nightly PUBLISH=1
    python3 -I scripts/ci/nightly_evidence.py --check docs/generated/nightly
    python3 harness/check_docs.py --strict
    python3 scripts/harness/check_structure.py --root .

For M2 packaging development, run targeted Rust tests (`cargo test --test vesper_cli`,
`cargo test --test listeners`), entitlement validation (`make validate-entitlements`), and live macOS checks
in a clean directory outside the git checkout.

## Validation and Acceptance

Potential failure points and measurable success criteria:

| Milestone | Key failure point | Measurable success criterion |
|---|---|---|
| M1 | Stale nightly evidence masks runtime regressions from `#351` or default `vesper` runtime | `python3 -I scripts/ci/nightly_evidence.py --check docs/generated/nightly` exits 0 with 0 warnings on `main`, and `manifest.json` includes passing `systemvm-bounds-suite` and `systemvm-docker-microvm-suite` reports at the current runtime SHA |
| M2 | Clean-install fails without git checkout, `make`, or source toolchains; zero external users test `vesperd` | On a clean macOS M3+ user directory with no git checkout, `vesper init && vesper start && docker run --rm alpine:3.22 true` succeeds with exit 0; uninstall removes services cleanly; at least 1 external Firecracker API client and 1 disposable sandbox workflow run end to end with saved transcripts |
| M3 | Compat exceptions expire past 2027-03-31 or Linux baseline diverges from Backend A | `compatexctl` reports `open=0` (or owner-renewed target dates) before 2027-03-31; `CE-0003` comparison cites `d83d72b`; 24-hour soak with 100 containers completes with 0 unrecoverable daemon failures; `TD-051` review signed off |
| M4 | Premature months-long Backend B port with no M1/M2 consumer demand or unstable shim boundary | Recorded owner go/no-go decision in `docs/design-docs/decision-log.md`; if go, D-017 ADR accepted and differential harness (#87) running against the `CE-0003` Linux capture before #83 starts |

## Idempotence and Recovery

All planning and safeguard edits live on a local branch and can be reverted cleanly without affecting `main`
or PR #352. Running `make nightly` writes timestamped bundles under `run/nightly/` without overwriting prior
runs; `PUBLISH=1` replaces `docs/generated/nightly/` only after building the new bundle. Clean-install tests
in M2 must use isolated directories and never alter an existing user Docker context unless requested.

## Artifacts and Notes

Baseline check outputs captured on 2026-12-19:

    python3 -I scripts/ci/nightly_evidence.py --check docs/generated/nightly
    warning: the bundle is 7.9 days old (limit 7)
    error: docs/specs/firecracker-feature-parity.md cite docs/generated/nightly/ while the bundle is 7.9 days old (limit 7)

    git log --oneline 333ff2ce..main -- src/ shim/ systemvm/ launcher/
    5a7de82a fix(memadmit,verify): resolve all eight formal-review defects and assurance gaps (#53) (#351)
    d7854142 verify: close mutation gaps, wire Gobra helpers, harden composition and prove temporal progress (#53) (#350)
    01deff7a verify: add semantic Kani/CBMC/Gobra/shell proofs, independent mutation suite, and assumptions register (#53) (#349)
    94a66293 verify: prove SYS-01, SYS-02, and SYS-03 targets, bounds, and composition (#53) (#345)
    4e294c67 Verify Docker and warm configuration guards and strengthen guest memory admission (#53) (#344)
    73d16a62 Gate formal evidence for Vesper and fix policy and relay checks (#53) (#343)
    6e825c9f Verify UDP header admission with Anneal (T-PRT-2, part of #53) (#342)

## Interfaces and Dependencies

This ExecPlan changes no runtime API, socket, entitlement, or dependency. M2.3 (signed release and Homebrew
publish), M3.1 (paid GCP compute), M3.2 (dedicated kernel or exception waivers), and M4 (Backend B start)
each require explicit owner confirmation under AGENTS.md.
