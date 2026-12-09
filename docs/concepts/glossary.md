---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: reference
audience: users
---

# Glossary

Authoritative definitions of terms and registry prefixes used across Vesper documentation and specifications.

| Term | Definition |
|---|---|
| `ADR nnnn` | An Architecture Decision Record under [docs/design-docs/adr/](../design-docs/adr/index.md). |
| Baseline | The pinned upstream Firecracker revision recorded in [docs/specs/design-v0.baselines.lock.yaml](../specs/design-v0.baselines.lock.yaml). |
| Backend A | The shipping System VM backend: stock Firecracker running under KVM inside an Alpine Linux guest on Apple Silicon M3+ (nested virtualisation). |
| Backend B | Planned native macOS backend behind the same control-plane contract without nested KVM (not started). |
| `CE-nnnn` | A compatibility exception entry in [docs/specs/compat-exceptions.yaml](../specs/compat-exceptions.yaml). |
| `D-nnn` | A numbered decision row in [docs/design-docs/decision-log.md](../design-docs/decision-log.md). |
| `GH #n` | A GitHub issue in the `cityhunteur/vesper` repository. |
| Harness | The documentation checks, Python sensors, verification bundle helpers, and CI workflows that keep agent and human changes verifiable. |
| MicroVM | One Firecracker virtual machine running under `jailer` inside the System VM. |
| Model backend | `vesperd --backend model`: an in-memory Rust VM state machine used for contract tests and host-side development without booting a VM. |
| Parity | Matching upstream Firecracker's observable behaviour at the pinned baseline revision, backed by tests or runtime evidence rather than route reachability alone. |
| Route family | The set of `vesperd` handlers for one Firecracker API path prefix. |
| Share | A macOS host directory explicitly mounted into the System VM over virtio-fs via `VESPER_SHARES` or `systemvmctl launch-config --share`. |
| Share server | The per-microVM sandboxed NFSv3 server (`vesper-unfs` supervising patched `unfsd`) that exposes a task's bind mounts from the System VM's virtio-fs shares over an isolated share network (`ADR 0009`). |
| Surface stub matrix | The generated per-route semantics table at [docs/generated/firecracker-api-surface-stub-matrix.json](../generated/firecracker-api-surface-stub-matrix.json). |
| Symphony | The issue-execution orchestrator driven by [WORKFLOW.md](../../WORKFLOW.md). |
| System VM | The reproducible Alpine Linux guest booted on macOS via Apple Virtualization.framework that hosts `vesper-agent`, `containerd`, `dockerd`, and Firecracker. |
| `TD-nnn` | A numbered row in [docs/exec-plans/tech-debt-tracker.md](../exec-plans/tech-debt-tracker.md). |
| Warm pool | Pre-booted idle standby Firecracker microVMs held by `containerd-shim-vesper-v2` so `docker run --runtime vesper` starts in about 585 ms p50 (`TD-100`, `D-133`). |
| `WOR-nnn` | An issue identifier in the Linear tracker, recorded per verified slice in [docs/progress/symphony-milestones.md](../progress/symphony-milestones.md). |
