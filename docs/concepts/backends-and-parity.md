---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: users
---

# Backends and parity

Vesper separates the Firecracker-compatible control plane from the virtualisation backend that executes microVMs, and governs every parity claim against a pinned upstream Firecracker revision.

## Three backends

| Backend | Status | How it runs | Purpose |
|---|---|---|---|
| Backend A (`--backend systemvm`, default) | **Verified** on Apple M3+ / macOS 15+ | `vesperd` opens a `LAUNCHAPI` lease to `vesper-agent` and relays HTTP bytes unchanged to stock Firecracker under `jailer` inside the Alpine System VM (`ADR 0007`) | Real Firecracker microVMs, snapshots, taps, NAT egress, and Docker `--runtime vesper` |
| Model backend (`--backend model`) | **Verified** on macOS and Linux | In-memory Rust VM state machine serving all pinned OpenAPI routes with deterministic `ErrorEnvelope` responses | Fast contract tests, API matrix checks, and development on hosts without nested KVM |
| Backend B (native macOS) | **Intended** (not started) | Native macOS implementation behind the same control-plane contract without a Linux System VM | Future support without nested virtualisation ([design-v0.md](../specs/design-v0.md)) |

Run `systemvmctl backend-select` to inspect host nested-virtualisation capability and see which backend the machine supports.

## Baseline locking and parity governance

A reachable HTTP route or a `501 Not Implemented` stub is never treated as parity. Every parity claim in Vesper is anchored to four artefacts:

1. The pinned upstream Firecracker revision in [design-v0.baselines.lock.yaml](../specs/design-v0.baselines.lock.yaml) and vendored swagger at `third_party/firecracker/firecracker.yaml`.
2. Generated matrices under [docs/generated/](../generated/README.md) (`firecracker-api-surface-stub-matrix.json`, `firecracker-api-behavior-matrix.json`, and `backend-a-behavior-replay.json`) verified mechanically by `baselinectl` and `contractgen`.
3. Explicit pre-GA behavioural differences tracked in [compat-exceptions.yaml](../specs/compat-exceptions.yaml) and validated by `compatexctl` (`CE-nnnn` entries carry owners, impact, and expiry dates).
4. Hardware captures (`backend-a-parity-baseline.json`, `ctr-conformance-baseline.json`, and `docs/generated/nightly/`) validated by CI workflows.

On the model backend, every post-extraction API error is a deterministic `ErrorEnvelope` carrying the pinned baseline revision. On the System VM backend (`--backend systemvm`), HTTP error bytes come directly from stock Firecracker, while `vesperd` startup and CLI failures remain deterministic (`ADR 0007`, `CE-0006`).

## Where to read next

- For route-by-route parity status, see [firecracker-feature-parity.md](../specs/firecracker-feature-parity.md).
- For updating the baseline lock or compat registry, see [Baseline governance](../contribute/baseline-governance.md) and [Compat exceptions](../contribute/compat-exceptions.md).
- For `vesperd` flags and staging commands, see [CLI reference](../reference/cli.md).
