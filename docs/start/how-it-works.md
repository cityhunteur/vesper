---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: users
---

# How Vesper works

Vesper brings Firecracker microVMs and microVM-isolated Docker containers to macOS by pairing a small set of sandboxed macOS host processes with a reproducible Alpine Linux System VM running on Apple Virtualization.framework.

## Three layers

1. The macOS host control plane runs `vesper` (lifecycle), `vesperd` (Firecracker-compatible HTTP API over a Unix socket), `vesper-proxy` (Docker socket forwarding and loopback published ports), and `vesper-vmlauncher` (System VM boot, vsock bridge, and shared directory watcher). Every host daemon applies a deny-by-default macOS Seatbelt profile before serving (`ADR 0012`).
2. The Alpine Linux System VM boots from a digest-pinned Alpine virt ISO plus a reproducible overlay initramfs (`ADR 0002`) and exposes `/dev/kvm` via Apple Silicon nested virtualisation (M3+, macOS 15+). It runs `vesper-agent` on vsock port 1024, supervised `containerd` and `dockerd`, the `vesper-authz` authorisation plugin, `vesper` (`containerd-shim-vesper-v2`) as default runtime with `vesper-runc` as fallback (`D-140`), `vesper-docker-ro` for read-only Docker socket mounts, and a persistent ext4 data disk.
3. Jailed Firecracker microVMs execute workloads inside stock Firecracker processes started under Firecracker's `jailer` (unprivileged UID, pivot-root jail, cgroup v2 ceiling, and seccomp) inside the System VM.

```mermaid
flowchart LR
  accTitle: Vesper runtime architecture
  accDescr: macOS host clients and sandboxed daemons talking through the launcher vsock bridge to the Alpine System VM and jailed Firecracker microVMs.

  subgraph Mac["macOS Host"]
    cli["vesper / docker / curl"]
    proxy["vesper-proxy
Seatbelt sandbox"]
    vesperd["vesperd
Seatbelt sandbox"]
    launcher["vesper-vmlauncher
Virtualization.framework"]
  end

  subgraph SysVM["Alpine System VM (/dev/kvm)"]
    agent["vesper-agent
vsock 1024"]
    dockerd["dockerd + vesper-authz
vsock 2375"]
    shim["containerd-shim-vesper-v2
warm pool & shares"]
    mvm1["Firecracker microVM
default runtime (vesper)"]
    mvm2["Firecracker microVM
vesperd API lease"]
  end

  cli --> proxy
  cli --> vesperd
  proxy --> launcher
  vesperd --> launcher
  launcher --> dockerd
  launcher --> agent
  dockerd --> shim
  shim --> mvm1
  agent --> mvm2

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3

  class vesperd,shim accent
  class cli,proxy,launcher,agent,dockerd neutral
  class mvm1,mvm2 boundary
```

## Two ways microVMs run

### Firecracker API path (`vesperd`)

By default (`--backend systemvm`), `vesperd` opens a `LAUNCHAPI` lease to `vesper-agent`, starts one jailed Firecracker process inside the System VM, and relays HTTP bytes unchanged to its API socket (`ADR 0007`). With `--backend model`, `vesperd` serves the pinned OpenAPI route set from an in-memory Rust state machine for fast host-side development and contract tests.

### Docker and containerd path (default runtime `vesper`)

When you run `docker run ...` (using the default `vesper` runtime since `D-140`, or explicit `--runtime vesper`), `dockerd` validates the request through `vesper-authz` (`ADR 0010`) and delegates task creation to `containerd-shim-vesper-v2` (`ADR 0004`, `ADR 0011`). The shim boots (or claims from the warm standby pool) a jailed Firecracker microVM, attaches its ext4 root drive and any named volume drives, mounts host directory binds over an isolated NFSv3 share network (`ADR 0009`), and streams exec, TTY, and signals over private guest vsock ports (`ADR 0006`).

## Where to read next

- For component boundaries, dependency rules, and invariants, read [ARCHITECTURE.md](../../ARCHITECTURE.md).
- For trust boundaries and threat analysis, read [Security model](../security/security-model.md) and [Threat model](../security/threat-model.md).
- For backend choices and Firecracker parity tracking, read [Backends and parity](../concepts/backends-and-parity.md).
