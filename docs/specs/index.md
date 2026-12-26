---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-26
---

# Specifications and baselines

The normative sources for Vesper's behaviour and parity claims. [CLAUDE.md](../../CLAUDE.md) names the two
Markdown documents as the authoritative design and parity references; the YAML files are read by the binaries.

Both Markdown documents are `status: draft`. The design states requirements and current implementation status as of
2026-12-11; ongoing milestone history is recorded in the [milestone log](../progress/symphony-milestones.md).

| File | Role | Read by |
|---|---|---|
| [design-v0.md](design-v0.md) | Normative product and architecture design (draft): requirements, implementation status, backends, phases, verification and test strategy, security model | humans, council rubric |
| [formal/](formal/index.md) | Self-contained, proof-ready formal specifications (Tier 1 to Tier 4: `docker-ro`, `memadmit`, `authz`, `volumes`, `ports-and-proxy`, `vesperd-api`, `unfs-shares`, `shim-and-warmpool`) for TLA+, Lean 4, Kani, and Verus | formal verification engineers, auditors |
| [firecracker-feature-parity.md](firecracker-feature-parity.md) | Parity matrix (draft; route and field level) and the GitHub issue eval audit with successor issues | humans, milestone reports |
| [design-v0.baselines.lock.yaml](design-v0.baselines.lock.yaml) | Pinned upstream revisions for Firecracker, containerd and Apple Containerization, plus required parity metadata keys | `vesperd`, `baselinectl` (`src/baseline.rs`) |
| [backend-a-parity-baseline.json](backend-a-parity-baseline.json) | Committed Backend A parity and performance capture (GH #21): lock revisions, Firecracker release and API version, compat exception summary, 19 conformance checks, two performance runs. Re-captured on 2026-12-26 at the v1.16.0 pin `d83d72b` (`CE-0007`..`CE-0009`, `CE-0011`..`CE-0013` closed by `D-144`). | `make parity-baseline-check`; `Parity Baseline` workflow validates and publishes it |
| [linux-aarch64-reference-baseline.json](linux-aarch64-reference-baseline.json) | Committed bare-metal Linux aarch64 KVM reference capture (`c4a-highmem-96-metal`, Linux `6.12.113`, `d83d72b`, 2026-12-26): 20-cycle × 2 perf runs (`3.16–3.18 ms` boot p50, `6,055–6,108 / min` create rate) and official 816-test upstream pass set (`CE-0001`, `CE-0003`). | `scripts/linux-ref/compare-linux-ref.py` |
| [linux-vs-backend-a-comparison.md](linux-vs-backend-a-comparison.md) | Normative comparison of Linux aarch64 KVM vs Backend A across all 980 upstream tests (`897/980` exact match, `747/816` pass-set agreement, `0` unexplained) and performance baselines (`CE-0001`, `CE-0003`). | humans, GA review |
| [ctr-conformance-baseline.json](ctr-conformance-baseline.json) | Committed ctr conformance capture for the Vesper runtime (GH #26): lock revisions, 75 steps in four suites (`shim` 22, `bundle` 15, `restart` 18, `exec` 20), checklist mapping (14 items including `exec_ports_reused`); re-captured on 2026-12-11 at the v1.16.0 pin `d83d72b`. | `make ctr-conformance-check`; `ctr Conformance` workflow validates and publishes it |
| [compat-exceptions.yaml](compat-exceptions.yaml) | Registry of allowed behaviour deviations before GA (`CE-0001`, `CE-0003` open, expiry 2027-03-31; `CE-0002` closed by GH #162, `CE-0004` closed by `D-140`, `CE-0006` closed by `D-063`, `CE-0010` closed by `D-027`, `CE-0007`..`CE-0009` and `CE-0011`..`CE-0013` closed as permanent Backend A GA semantics by `D-144`) | `compatexctl` (`src/compat.rs`) |
| [firecracker-api-baseline-captures.yaml](firecracker-api-baseline-captures.yaml) | Empty placeholder (`captures: []`) for matrix-backed placeholder routes; no route uses it and generation requires it to stay empty | `baselinectl` (`src/api_matrix.rs`) |
| [firecracker-api-behavior-captures.yaml](firecracker-api-behavior-captures.yaml) | Upstream evidence for route-level status and error behaviour (173 cases across 38 operations) | `baselinectl` (`src/api_behavior_matrix.rs`) |
| [firecracker-api-behavior-replay.yaml](firecracker-api-behavior-replay.yaml) | Executable request scripts for all 173 behaviour-matrix cases (`tests/api_replay.rs`, `make systemvm-replay-suite`) | `src/api_replay.rs`, `systemvmctl control replay-suite` |
| [upstream-suite-classes.yaml](upstream-suite-classes.yaml) | Classification rules for judging upstream Firecracker pytest suite results (`baselinectl --mode upstream-compare`) | `src/baseline/upstream.rs` |
| [upstream-suite-artifacts.sha256](upstream-suite-artifacts.sha256) | Pinned SHA-256 digests for upstream Firecracker integration suite artifacts (`baselinectl --mode upstream-pins`) | `src/baseline/upstream.rs`, `scripts/systemvm/upstream-suite/` |
| [systemvm-packages.lock.yaml](systemvm-packages.lock.yaml) | Pinned Alpine packages (schema 2; URL, SHA-256, size) installed into the System VM at boot through the overlay: 13 requested packages (`socat`, `containerd`, `containerd-ctr`, `docker-engine`, `docker-cli`, `e2fsprogs`, `e2fsprogs-extra`, `qemu-x86_64`, `runc`, `tini-static`, `setpriv`, `unfs3`, `iproute2-tc`) and their dependency closure (35 `.apk` files), plus 1 digest-pinned binary archive entry (`archives`: Firecracker and jailer v1.16.0 from `systemvm/archives.yaml`) | `systemvmctl package-list` / `verify-packages` (`src/systemvm/packages.rs`), `scripts/systemvm/fetch-packages.sh`, `build-overlay.sh` |
| [systemvm-image.lock.yaml](systemvm-image.lock.yaml) | Pinned System VM boot image (schema 6; Alpine virt ISO): URL and SHA-256, kernel and initramfs members with unpack method and digests, boot media, kernel command line, console ready pattern, 5 s boot threshold, nested-virtualization policy (`auto`), guest probe (NAT proof, installed packages, agent up, KVM presence, power-off), overlay section (ADR 0002), control channel (bridge dir, cid, agent port; ADR 0003), expected `image_id` | `systemvmctl lock-env` / `verify-image` / `launch-config --from-lock` (`src/systemvm/image_lock.rs`), `scripts/systemvm/fetch-image.sh`, `systemvm-image.yml` |
| `assets/` | Mermaid sources and PNG renders of the design-v0 component and lifecycle diagrams. Both show the as-built flow of 2026-11-11; regenerate a PNG with `mmdc -i <name>.mmd -o <name>.png -b white -s 2` after changing its source | design-v0.md |

Changing any YAML file follows [baseline-governance.md](../contribute/baseline-governance.md),
[compat-exceptions.md](../contribute/compat-exceptions.md) or, for the image lock,
[systemvm-bringup.md](../operate/systemvm-bringup.md).
