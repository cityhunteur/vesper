# src/

Rust library crate (`vesper`, edition 2024) and seven CLI binaries implementing the Firecracker-compatible control plane, socket proxy, port publisher, System VM configuration, guest control client, and governance tooling.

## Layout

| Path | Role |
|---|---|
| `lib.rs` | Public module exports |
| `api.rs`, `api/` | Model-backend HTTP dispatch, route handlers, `AppState`, `ErrorEnvelope` |
| `api_matrix.rs`, `api_behavior_matrix.rs`, `api_replay.rs` | Pinned OpenAPI surface/behaviour matrices and replay judge |
| `baseline.rs`, `compat.rs`, `platform.rs`, `spec.rs` | Lock files, compat exceptions, entitlements, host probe, OpenAPI loader |
| `proxy.rs`, `proxy/`, `ports.rs`, `ports/`, `sandbox.rs` | Bounded Unix/vsock proxy, macOS port publisher, Seatbelt profiles |
| `systemvm.rs`, `systemvm/`, `control.rs`, `control/` | System VM locks/configs, guest agent client, hardware suites |
| `bin/` | `vesper`, `vesperd`, `vesper-proxy`, `systemvmctl`, `baselinectl`, `compatexctl`, `contractgen` |

## Build and test

```sh
make build && make lint
ulimit -n 4096 && cargo test
```

## Documentation

- Crate contracts and invariants: [docs/internals/control-plane.md](../docs/internals/control-plane.md)
- Model API state machine: [docs/internals/api-state-machine.md](../docs/internals/api-state-machine.md)
- CLI flags and subcommands: [docs/reference/cli.md](../docs/reference/cli.md)
- Layer rules and dependencies: [ARCHITECTURE.md](../ARCHITECTURE.md)
