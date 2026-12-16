---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-16
page_type: explanation
audience: users
---

# How Vesper works

Vesper brings Firecracker microVMs and microVM-isolated Docker containers to macOS by pairing a small set of sandboxed macOS host processes with a reproducible Alpine Linux System VM running on Apple Virtualization.framework.

## Three layers

1. The macOS host control plane runs `vesper` (lifecycle), `vesperd` (Firecracker-compatible HTTP API over a Unix socket), `vesper-proxy` (Docker socket forwarding and loopback published ports), and `vesper-vmlauncher` (System VM boot, vsock bridge, and shared directory watcher). Every host daemon applies a deny-by-default macOS Seatbelt profile before serving (`ADR 0012`).
2. The Alpine Linux System VM boots from a digest-pinned Alpine virt ISO plus a reproducible overlay initramfs (`ADR 0002`) and exposes `/dev/kvm` via Apple Silicon nested virtualisation (M3+, macOS 15+). It runs `vesper-agent` on vsock port 1024, supervised `containerd` and `dockerd`, the `vesper-authz` authorisation plugin, `vesper` (`containerd-shim-vesper-v2`) as default runtime with `vesper-runc` as fallback (`D-140`), `vesper-docker-ro` for read-only Docker socket mounts, and a persistent ext4 data disk.
3. Jailed Firecracker microVMs execute workloads inside stock Firecracker processes started under Firecracker's `jailer` (unprivileged UID, pivot-root jail, cgroup v2 ceiling, and seccomp) inside the System VM.

## Two ways microVMs run

Dashed frames separate the macOS host from the Alpine System VM. Each diagram follows one request path.

### Firecracker API path (`vesperd`)

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart LR
  accTitle: The Firecracker API path through the System VM
  accDescr: On macOS, vesperd receives API traffic and uses the launcher bridge. Across vsock port 1024, vesper-agent connects the stream to Firecracker in its jail.
  subgraph host["macOS host"]
    api["vesperd"] --> bridge["Launcher bridge"]
  end
  subgraph vm["Alpine System VM"]
    agent["vesper-agent"] --> fc["Jailed Firecracker"]
  end
  bridge -->|"vsock 1024"| agent
  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3,rx:10px,ry:10px
  class api accent
  class bridge,agent,fc neutral
  class host,vm boundary
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

By default (`--backend systemvm`), `vesperd` opens a `LAUNCHAPI` lease to `vesper-agent`, starts one jailed Firecracker process inside the System VM, and relays HTTP bytes unchanged to its API socket (`ADR 0007`). With `--backend model`, `vesperd` serves the pinned OpenAPI route set from an in-memory Rust state machine for fast host-side development and contract tests.

### Docker and containerd path (default runtime `vesper`)

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart LR
  accTitle: Docker tasks on the default Vesper runtime
  accDescr: The proxy uses the launcher bridge to reach dockerd. After authorisation, containerd calls the Vesper shim, which runs each task in its own microVM.

  subgraph host["macOS host"]
    proxy["vesper-proxy"]
  end
  subgraph vm["Alpine System VM"]
    daemon["dockerd"] -->|"containerd"| shim["Vesper shim"]
    shim --> task["Task microVM"]
  end
  proxy -->|"vsock 2375"| daemon

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3,rx:10px,ry:10px

  class shim accent
  class proxy,daemon,task neutral
  class host,vm boundary
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

`vesper-proxy` forwards the Docker socket through the launcher bridge. For `docker run`, `dockerd` checks the request with `vesper-authz` (`ADR 0010`). With `vesper` as the default runtime since `D-140`, containerd delegates task creation to `containerd-shim-vesper-v2` (`ADR 0004`, `ADR 0011`). The shim boots (or claims from the warm standby pool) a jailed Firecracker microVM, attaches its ext4 root drive and any named volume drives, mounts host directory binds over an isolated NFSv3 share network (`ADR 0009`), and streams exec, TTY, and signals over private guest vsock ports (`ADR 0006`).

## Where to read next

- For component boundaries, dependency rules, and invariants, read [ARCHITECTURE.md](../../ARCHITECTURE.md).
- For trust boundaries and threat analysis, read [Security model](../security/security-model.md) and [Threat model](../security/threat-model.md).
- For backend choices and Firecracker parity tracking, read [Backends and parity](../concepts/backends-and-parity.md).
