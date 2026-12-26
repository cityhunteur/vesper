---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-26
page_type: reference
audience: contributors
---

# Scripts and Make targets

Lookup table for `Makefile` targets and operational scripts under `scripts/`. None of these scripts is part of the public GA API surface.

## Common Makefile targets

### Build, lint, and unit checks

| Target | Command / script | Purpose |
|---|---|---|
| `make build` | `cargo build --bins` | Build all seven Rust binaries |
| `make lint` | `rustfmt --check` + `clippy --all-targets -D warnings` | CI Rust formatting and lint check |
| `make test` | `cargo test` | Run Rust unit and integration tests (`ulimit -n 4096` recommended on macOS) |
| `make shim-test` | `go vet` + `go test` in `shim/` | Validate Go shim, authz, dockerro, unfs, warmpool, and bundle packages |
| `make shim-build` | `scripts/systemvm/build-shim.sh` | Cross-compile static Linux arm64 Go binaries under `build/shim/` |
| `make vmlauncher-build` | `scripts/macos/build-vmlauncher.sh` | Build and ad-hoc sign `build/vmlauncher/vesper-vmlauncher` |
| `make sign` | `scripts/macos/sign.sh` | Ad-hoc sign host binaries (`vesperd`, `vesper-proxy`) with hardened runtime |

### Contracts, governance, and licences

| Target | Purpose |
|---|---|
| `make contract-check`, `make contract-test` | Verify golden Firecracker route list and API contract tests |
| `make surface-matrix-check`, `make behavior-matrix-check` | Verify generated JSON matrices under `docs/generated/` match pinned swagger and captures |
| `make validate-entitlements` | Lint all three macOS entitlement plists (`scripts/ci/validate-entitlements.sh`; set `VALIDATE_ENTITLEMENTS_FORCE_PYTHON=1` to force Python key checks) |
| `make third-party-notices`, `make third-party-notices-check` | Regenerate or verify `THIRD_PARTY_NOTICES.md` (`scripts/licenses/third_party_notices.py`) |
| `make parity-baseline-check`, `make ctr-conformance-check` | Run Python self-tests and validate committed baseline JSON files under `docs/specs/` |
| `make share-watch-selftest`, `make share-notify-selftest`, `make launcher-config-contract` | Offline self-tests for FSEvents watcher, `vesper-share` path policy, and Rust-to-Swift config decoding |

### Local dev loop and System VM lifecycle

| Target | Purpose |
|---|---|
| `make dev-up`, `make dev-down` | Start/stop local `vesperd --backend model` (`run/vesperd.sock`) and `vesper-proxy` (`run/docker.sock`) |
| `make systemvm-fetch`, `make systemvm-overlay`, `make systemvm-build`, `make systemvm-launch-config` | Fetch and verify pinned Alpine image and packages, build overlay initramfs, write manifest and launch config |
| `make systemvm-prepare` | Run `systemvm-fetch`, `systemvm-overlay`, `systemvm-launch-config`, and `vmlauncher-build` |
| `make systemvm-up`, `make systemvm-up-shares`, `make systemvm-down` | Boot or cleanly shut down the System VM (`scripts/systemvm/up.sh`, `down.sh`) |
| `make docker-up`, `make docker-down` | Start or stop `vesper-proxy --publish-ports` on `run/vesper/docker.sock` |
| `make docker-builder-up`, `make docker-builder-down` | Start or stop the rootless `vesper-buildkit` microVM builder (`scripts/systemvm/builder-up.sh`) |

### Hardware verification suites (Apple Silicon M3+)

| Target | Suite / report |
|---|---|
| `make systemvm-boot-smoke`, `make systemvm-reliability` | Repeated boot smoke and `CYCLES`-iteration reliability + leak check (`run/systemvm/reliability-report.json`) |
| `make systemvm-control-suite`, `make systemvm-services-suite` | Agent protocol, keepalive, reconnect, and daemon crash-recovery checks |
| `make systemvm-microvm-suite`, `make systemvm-rootfs-suite`, `make systemvm-workload-suite`, `make systemvm-parity-baseline` | Jailed Firecracker microVM lifecycle, deterministic ext4 rootfs, concurrent workloads, and Backend A parity baseline |
| `make systemvm-launchapi-suite`, `make systemvm-vesperd-suite`, `make systemvm-snapshot-suite`, `make systemvm-replay-suite`, `make systemvm-bounds-suite`, `make systemvm-egress-suite` | `vesperd --backend systemvm` lease lifecycle, staging, snapshots, replay matrix, bounds, and NAT egress |
| `make systemvm-shim-suite`, `make systemvm-bundle-suite`, `make systemvm-restart-suite`, `make systemvm-exec-suite`, `make ctr-conformance` | `containerd-shim-vesper-v2` task lifecycle, layer cache, restart resilience, exec/TTY, and ctr conformance |
| `make docker-smoke`, `make docker-conformance`, `make ports-suite`, `make binds-suite`, `make data-disk-suite`, `make dns-suite`, `make workflow-suite`, `make crossarch-suite` | macOS Docker UX, published ports, virtio-fs binds, persistent data disk, DNS, workflows, and amd64 emulation |
| `make systemvm-confine-suite`, `make systemvm-unfs-suite`, `make systemvm-microvm-shares-suite`, `make systemvm-microvm-binds-suite`, `make systemvm-microvm-size-suite` | Container confinement (`ADR 0010`), `vesper-unfs` sandbox escapes, microVM shares, and guest sizing |
| `make systemvm-docker-microvm-suite`, `make systemvm-builder-suite`, `make vesper-overcommit-check`, `make vesper-default-gate`, `make systemvm-ga-suite`, `make systemvm-soak-suite`, `make systemvm-upstream-suite`, `make nightly` | Docker `--runtime vesper` suite (34 steps), BuildKit builder suite, overcommit protection, G1–G3 gate, pre-GA rate-limiter/pipes/crash/fio/iperf3 suite, mixed-lifecycle soak harness, upstream Firecracker suite, and nightly bundle |

## Scripts directory map

| Subdirectory | Contents and invariants |
|---|---|
| `scripts/ci/` | `validate-entitlements.sh` (plist syntax via `plutil` or key validation via Python `plistlib`), `nightly_evidence.py` (`--self-test` in CI) |
| `scripts/harness/` | Python sensors (`check_structure.py`, `compute_quality_score.py`, `janitor_scan.py`) and Bash bundle helpers (`init_issue_run.sh`, `collect_verification_bundle.sh`). Note: documentation link and front-matter checks live solely in `harness/check_docs.py` (`TD-012`). |
| `scripts/licenses/` | `third_party_notices.py` (Python 3.11+ stdlib; reads `cargo tree` and `go list -deps` in `shim/`) |
| `scripts/linux-ref/` | GCP `c4a-highmem-96-metal` Linux aarch64 KVM reference runner (`run-gcp-ref.sh`, `remote-run.sh`) and outcome comparator (`compare-linux-ref.py`, `--self-test`) for `CE-0001`/`CE-0003` |
| `scripts/macos/` | `dev-up.sh`, `dev-down.sh`, `build-vmlauncher.sh`, `sign.sh`, `share-watch-selftest.sh`, `launcher-config-contract.sh`, `launcher-sandbox-probe.sh`, `sandbox-spike/run.sh` |
| `scripts/release/` | Release tarball builder with hardened-runtime ad-hoc or Apple Developer ID signing and optional `notarytool` notarisation (`build-release.sh`) |
| `scripts/systemvm/` | Image/package fetchers (`fetch-image.sh`, `fetch-packages.sh`, `unpack-zboot.py`, `resolve-apks.py`), overlay builder (`build-overlay.sh`, `build-initramfs.py`, `build-shim.sh`, `build-unfs3.sh`), VM/Docker lifecycle (`up.sh`, `down.sh`, `docker-up.sh`, `docker-down.sh`, `builder-up.sh`, `builder-down.sh`), suites, and `upstream-suite/` (`run.sh`, `collect.py`) |
| `scripts/update-issue-checklists.sh` | One-shot GitHub issue checklist appender (no dry-run; mutates GitHub issues via `gh`) |
