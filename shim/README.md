# shim/

Go module (Go 1.27.2, containerd 2.1.5) building `containerd-shim-vesper-v2` and nine companion static Linux arm64 binaries (ten binaries in total) installed inside the System VM for Docker confinement, DNS, NFSv3 shares, stream/UDP relaying, warm-pool handoff, and guest console execution.

## Layout

| Path | Role |
|---|---|
| `cmd/containerd-shim-vesper-v2/` | containerd runtime v2 shim (`io.containerd.vesper.v2`) |
| `cmd/vesper-console/` | Guest `runc` runner and vsock port 1025 control daemon (`serve`, `configure`, `wait-dns`, `prepare`, `resize`, `RUN`, `EXEC`) |
| `cmd/vesper-warm/` | Standby warm-pool namespace holder and jail handoff helper |
| `cmd/vesper-authz/`, `cmd/vesper-docker-ro/` | `dockerd` authorisation plugin and read-only Docker API filter |
| `cmd/vesper-dns/`, `cmd/vesper-runc/`, `cmd/vesper-unfs/` | Container DNS forwarder, `runc` wrapper, sandboxed NFSv3 share server |
| `cmd/vesper-stream-relay/`, `cmd/vesper-udp-relay/` | Byte-stream Unix/TCP relay (`unix-chroot`, `tcp`) and guest UDP frame relay (`MaxFlows = 1280`) |
| `internal/` | 17 internal package trees (19 Go packages): task lifecycle, OCI bundle sizing, thin drives, drive cache, warm handoff, volumes, shares, DNS, authz, relays |

## Build and test

```sh
make shim-test
make shim-build
```

## Documentation

- Shim contracts and guest session protocol: [docs/internals/shim-and-guest.md](../docs/internals/shim-and-guest.md)
- Operational runbook: [docs/operate/shim-operations.md](../docs/operate/shim-operations.md)
- Decision records: [ADR 0004](../docs/design-docs/adr/0004-containerd-shim-in-go.md), [ADR 0006](../docs/design-docs/adr/0006-guest-exec-via-runc-delegation.md), [ADR 0011](../docs/design-docs/adr/0011-docker-containers-in-microvms.md)
