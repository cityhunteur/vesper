---
status: verified
owner: cityhunteur
last_reviewed: 2026-11-14
---

# Architecture decision records

An ADR records one significant decision: its context, the options considered, what was chosen and the consequences.
ADRs are never edited after acceptance except to change their status. A new decision supersedes an old one through a
new ADR, and the old ADR then links forward to it. The repository had no ADR series before 2026-11-05.

## Records

| ADR | Title | Status | Date | Supersedes |
|---|---|---|---|---|
| [0001](0001-systemvm-launcher-swift-helper.md) | Boot the System VM through a thin Swift Virtualization.framework helper | accepted | 2026-11-06 | none |
| [0002](0002-systemvm-overlay-via-initramfs.md) | Customise the System VM with an Alpine overlay delivered through the initramfs | accepted | 2026-11-06 | none |
| [0003](0003-systemvm-control-channel.md) | Control channel: launcher-served vsock bridge and a socat-backed guest agent | accepted | 2026-11-06 | none |
| [0004](0004-containerd-shim-in-go.md) | containerd shim v2 in Go, cross-built on the host and shipped in the System VM overlay | accepted | 2026-11-06 | none |
| [0005](0005-published-ports-via-vsock-gateway.md) | Published container ports reach localhost through vesper-proxy and a vsock gateway in the System VM | accepted | 2026-11-08 | none |
| [0006](0006-guest-exec-via-runc-delegation.md) | Guest container execution through runc, driven over vsock | accepted | 2026-11-09 | none |
| [0007](0007-vesperd-to-backend-a.md) | Connect `vesperd` to Backend A as a relay to one jailed Firecracker per socket | accepted | 2026-11-11 | none |
| [0008](0008-vesperd-microvm-egress.md) | Egress for `vesperd` microVMs: opt-in NAT to public addresses only | accepted | 2026-11-13 | none |
| [0009](0009-shares-into-microvms-over-nfs.md) | Host shares into shim microVMs: one `unfs3` server per microVM, inside that microVM's network namespace | accepted | 2026-11-13 | none |
| [0010](0010-no-container-is-systemvm-root.md) | No container is root on the System VM: dockerd remaps every container to an unprivileged user namespace | accepted | 2026-11-14 | none |
| [0011](0011-docker-containers-in-microvms.md) | Docker containers in microVMs: an opt-in `vesper` runtime that takes over dockerd's network namespace | accepted | 2026-11-22 | none |
| [0012](0012-sandbox-and-signing.md) | Host binaries apply a seatbelt profile to themselves at start (`sandbox_init`), fail closed, and are ad-hoc signed with the hardened runtime | accepted | 2026-11-22 | none |

## Candidates

Decisions that are visible in the code but whose history and reasoning are not recorded. No retrospective ADRs are
written for them; the people who made them should.

- **Rewrite from Go to Rust** (2026-03-01). Visible in [devlog.md](../../references/devlog.md) and `Cargo.toml`. Who: the
  repository owner.
- **Two-backend parity strategy** (Backend A stock Firecracker in a Linux System VM, Backend B native macOS). Visible in
  [design-v0.md](../../specs/design-v0.md). Rationale is in the spec but no alternatives are recorded.
- **Single fallback handler dispatch** instead of per-route axum routes: `AppState::router` registers one
  `fallback(any(handle_all))` and matches templates by hand ([src/api.rs](../../../src/api.rs)). Why: unknown.
- **Data-driven route gating** through `RouteSemantics` in the generated surface stub matrix rather than per-handler
  guards, with `PUT /actions` and `PATCH /vm` as the two per-handler exceptions ([src/api_matrix.rs](../../../src/api_matrix.rs),
  [src/api.rs](../../../src/api.rs)). Why: unknown.
- **Phase 0 vsock bridge as host Unix socket plus `CONNECT <port>` preface** (GitHub #9, WOR-71). Visible in
  [src/proxy.rs](../../../src/proxy.rs) and [systemvm-bringup.md](../../operate/systemvm-bringup.md).
- **Tracker truth split between Linear (planning) and GitHub (evidence)**. Visible in
  [harness-engineering.md](../../contribute/harness-engineering.md). Why: unknown.
- **Retiring optimistic issue-promotion workflows** (`eval-on-review.yml`, `promote-implemented-issues.yml`). The
  files are gone; the decision is recorded only in the tech-debt tracker (TD-002), while
  `docs/specs/firecracker-feature-parity.md` and `docs/references/archive/install.md` still describe `eval-on-review.yml` as present.

## Writing an ADR

1. Copy [TEMPLATE.md](TEMPLATE.md) to `NNNN-short-title.md`, using the next free four-digit number.
2. Set status `proposed`, and add a row above.
3. On agreement, set status `accepted` and the date. If rejected, keep the file with status `rejected`.
4. To change a decision, write a new ADR. Set the old one to `superseded`, and link each ADR to the other.
