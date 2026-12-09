---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
---

# Internals

Architecture and subsystem contracts for engineers changing Vesper's Rust control plane, Go shim, Swift launcher, and Alpine System VM overlay. Top-level component boundaries and dependency rules stay in [ARCHITECTURE.md](../../ARCHITECTURE.md).

- [Control plane](control-plane.md): Rust crate contracts, socket proxy, port publisher, System VM config, and guest control client.
- [API state machine](api-state-machine.md): `src/api` route-family handlers, pre-boot and post-boot guards, `AppState`, and `ErrorEnvelope`.
- [Shim and guest execution](shim-and-guest.md): `containerd-shim-vesper-v2`, `vesper-authz`, `vesper-docker-ro`, `vesper-unfs`, warm pool, volumes, shares, and guest session protocol.
- [Launcher and bridge](launcher-and-bridge.md): `vesper-vmlauncher`, Virtualization.framework policy, sandbox profile, vsock bridge, and host share watcher.
- [System VM overlay](systemvm-overlay.md): Alpine `apkovl`, OpenRC services, `vesper-agent`, `vesper-microvm`, `vesper-vesperd`, `vesper-memadmit`, and `vesper-data`.
