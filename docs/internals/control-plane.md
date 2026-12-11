---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: contributors
---

# Control plane

The `vesper` Rust crate (edition 2024) implements the host-side Firecracker control plane, parity governance libraries, Unix-to-vsock socket proxy, macOS port publisher, System VM launch configuration, and guest control client. Layer rules and allowed intra-crate dependency edges stay in [ARCHITECTURE.md](../../ARCHITECTURE.md).

## Crate layout

| Module | Role |
|---|---|
| `src/api.rs`, `src/api/` | Firecracker-compatible HTTP surface and in-memory VM state machine for `--backend model` |
| `src/api_matrix.rs`, `src/api_behavior_matrix.rs` | Generation and validation of pinned route surface and behaviour matrices under `docs/generated/` |
| `src/api_replay.rs` | Replay script loader and response judge for `docs/specs/firecracker-api-behavior-replay.yaml` |
| `src/baseline.rs`, `src/baseline/upstream.rs` | Baseline lock parsing, parity metadata validation, and upstream integration suite classification |
| `src/compat.rs` | Compatibility exception registry (`docs/specs/compat-exceptions.yaml`) parsing and expiry checks |
| `src/platform.rs` | Entitlement validation, host capability probing (`vesper-vmlauncher --host-capabilities`), and Backend A/B selection |
| `src/proxy.rs`, `src/proxy/relay.rs` | Owner-only socket claiming (`claim_socket`), Unix/TCP/vsock forwarding, bounded prefaces, and relay watchdogs |
| `src/ports.rs`, `src/ports/` | macOS loopback TCP and UDP port publisher following Docker container events over vsock port 2400 |
| `src/sandbox.rs` | macOS Seatbelt (`sandbox_init`) profile application and self-checks for `vesperd` and `vesper-proxy` (ADR 0012) |
| `src/spec.rs` | Vendored Firecracker OpenAPI route and version loader (`third_party/firecracker/firecracker.yaml`) |
| `src/systemvm.rs`, `src/systemvm/` | Image and package lock validation, manifest digests, launch config builder, bridge port allowlist, data-disk attachment, boot smoke checks (`boot_check.rs`) |
| `src/control.rs`, `src/control/` | Host client over the vsock bridge to `vesper-agent`, `LAUNCHAPI`/`FCAPI`, staging, and hardware verification suites |
| `src/buildinfo.rs` | Compile-time version, commit, and build date constants |
| `src/bin/` | Seven CLI binaries: `vesper`, `vesperd`, `vesper-proxy`, `systemvmctl`, `baselinectl`, `compatexctl`, `contractgen` |

## Proxy and bounded relay

`src/proxy.rs` provides two listener entry points:

- `claim_socket` (used by `vesperd` together with `bind_owner_only` in `src/bin/vesperd.rs`): creates an owner-only `0700` parent directory, takes `<socket>.lock`, refuses a live socket, removes a stale socket, binds, sets `0600` before `listen`, and serves via `proxy::serve`.
- `run_server` (used by `vesper-proxy`): removes any existing file at the listen path without `<socket>.lock`, binds and listens on the Unix socket, applies `--listen-mode` (default `0600`), and caps concurrent connections (`--max-connections`, default `256`) and handshake time (`--handshake-timeout-seconds`, default `5`).

`parse_target` accepts `unix://`, `tcp://`, and `vsock://<cid>:<port>`. A vsock upstream writes `CONNECT <port>\n` with no reply awaited.

`src/proxy/relay.rs` defaults `Bounds::default()` to unbounded; `vesperd --backend systemvm` (`src/bin/vesperd/systemvm.rs`) configures `handshake_timeout`, `max_line` (`1 KiB`, read one byte at a time so no payload past the newline is consumed), `read_buffer` (`8 KiB`), `idle_timeout` (`120 s` when upstream spoke last), `request_ceiling` (`120 s` when client spoke last), and `max_connections` (`16`). Excess clients or failed prefaces close without emitting HTTP bytes, preserving Firecracker's own byte stream on the relay.

## Port publisher

`src/ports.rs` reconciles running containers from `run/vesper/docker.sock` and follows Docker `/events`. `plan_binding` maps `0.0.0.0`, `::`, and empty host binds onto loopback (`127.0.0.1`). On macOS, unprivileged binds to loopback ports below 1024 return `PermissionDenied`; `src/ports/listen.rs` (`D-126`) falls back to binding `0.0.0.0:<port>` or `[::]:<port>` and drops every non-loopback peer in userspace via `is_loopback_peer`. Each accepted TCP or UDP flow dials the System VM port relay over vsock port 2400.

## System VM configuration and bridge allowlist

`src/systemvm/image_lock.rs` validates schema version 6 of `docs/specs/systemvm-image.lock.yaml` with `deny_unknown_fields`, checks SHA-256 digests and `expected_image_id`, and rejects missing overlays when `--require-overlay` is set. `src/systemvm/packages.rs` validates schema version 2 of `docs/specs/systemvm-packages.lock.yaml`.

`src/systemvm/bridge.rs` builds `bridge_allowed_ports` automatically for every launch config that serves a bridge: agent port (`1024`), Docker relay (`2375`), port relay (`2400`), and share notification sink (`2401`). `src/systemvm/data_disk.rs` attaches a writable persistent disk image and appends `vesper_data=/dev/vdX` to `kernel_cmdline`, matching the launcher's deterministic block-device order.

`src/platform.rs:select_backend` evaluates host capabilities without panicking: `auto` selects `BackendA` on macOS 15+ M3+ hosts with nested virtualisation and returns `BackendB` (`implemented: false`) with diagnostics otherwise; `require` fails with the same diagnostics; `off` forces `BackendB`.

## Control client and verification suites

`src/control.rs` connects to `vesper-agent` on vsock port 1024, expects `VESPER-AGENT 1 <hostname>`, and dispatches guest tools (`MICROVM`, `ROOTFS`, `WORKLOAD`, `FCPARITY`, `CTR`, `SHARE`, `DATA`, `ARCH`, `CONTAINERS`, `HOSTFREE`, `LOGPIPES`, `VESPERD`). `src/control/launchapi.rs` manages `LAUNCHAPI` leases and `FCAPI` relays (`vesperd --backend systemvm`), validating `READY <id> pid=<n> firecracker_version=<v>`. `src/control/stage.rs` validates staging specifications (`share:/PATH`, `store:NAME`, `jail:/PATH`, max 16 per launch, max path 1024 bytes, no `.` or `..` components, refusing store-to-store and jail-to-jail copies) before sending `VESPERD stage|store-list|store-rm`.

Hardware checklists live under `src/control/suites/` (14 child modules: `bundle`, `restart`, `exec`, `launchapi`, `vesperd`, `workload`, `shim`, `rootfs`, `snapshot`, `snapshot_bounds`, `sharenet`, `bounds`, `egress`, `replay`) and write structured JSON reports via `write_report`.

## Verification

```sh
make build && make lint
ulimit -n 4096 && cargo test
```

## Related

- [API state machine](api-state-machine.md)
- [CLI reference](../reference/cli.md)
- [ARCHITECTURE.md](../../ARCHITECTURE.md)
