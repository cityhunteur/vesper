<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/vesper-horizontal-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/vesper-horizontal-light.svg">
    <img alt="Vesper" src="docs/assets/vesper-horizontal-light.svg" width="240">
  </picture>
</p>

<p align="center">
  <a href="docs/README.md">docs</a> ·
  <a href="ARCHITECTURE.md">architecture</a> ·
  <a href="docs/security/security-model.md">security</a> ·
  <a href="docs/specs/firecracker-feature-parity.md">parity</a>
</p>

Vesper is a Firecracker-compatible microVM control plane and isolated Docker runtime for macOS. It is pre-release software built from source, with every parity claim measured against a pinned upstream Firecracker revision (`docs/specs/design-v0.baselines.lock.yaml`). Running Firecracker microVMs (Backend A) requires macOS 15 or later on an Apple Silicon M3 or later Mac for hardware nested virtualisation; M1, M2, and Linux hosts can build the crate and run the in-memory model backend and contract tests.

## Quickstart

Build the binaries and reproducible System VM overlay from source, boot Vesper, and run a Docker container inside a Firecracker microVM:

```sh
git clone https://github.com/cityhunteur/vesper.git && cd vesper
make build
make systemvm-prepare
cargo run --bin vesper -- start
docker run --rm alpine:3.22 true
cargo run --bin vesper -- stop
```

For prerequisites, Firecracker API checks (`vesperd`), and the status of pre-release packaging templates, see [Quickstart](docs/start/quickstart.md) and [Install](docs/start/install.md).

## Use cases

- Developing and testing Firecracker API tooling locally on macOS against real jailed Firecracker microVMs (`vesperd --backend systemvm`) or the deterministic in-memory model (`vesperd --backend model`).
- Running untrusted or multi-tenant Docker containers on Apple Silicon inside dedicated Firecracker microVMs (`docker run`, default runtime `vesper`) with warm-pool startup.
- Running the upstream Firecracker integration suite and reproducible parity captures on Apple Silicon hardware.

## Properties

- Each default `vesper` container and each `vesperd` lease runs in its own jailed Firecracker microVM (unprivileged UID, pivot-root jail, cgroup v2 ceiling, and seccomp); see [Threat model](docs/security/threat-model.md#hostile-microvm-escaping-its-jail-or-reaching-private-networks) for remaining limits (`TD-058`, `CE-0009`).
- Every macOS host daemon (`vesperd`, `vesper-proxy`, `vesper-vmlauncher`) applies a deny-by-default Seatbelt profile before serving (`ADR 0012`); see [Threat model](docs/security/threat-model.md#compromised-macos-host-daemon-escaping-to-user-files) for residuals (`TD-089`, `CE-0013`).
- Raw Firecracker and containerd sockets stay inside the System VM, and the launcher vsock bridge permits only guest ports `1024`, `2375`, `2400`, and `2401`; see [Threat model](docs/security/threat-model.md#unauthorised-host-socket-or-vsock-bridge-exposure).
- Host directories enter the System VM only when listed in `VESPER_SHARES`, and microVMs mount binds through a per-microVM sandboxed NFSv3 server (`vesper-unfs`) over an isolated share network (`ADR 0009`); see [Threat model](docs/security/threat-model.md#container-or-microvm-escaping-a-host-share-or-writing-a-read-only-bind) (`TD-038`, `TD-067`).
- Docker API traffic passes through `vesper-authz` and user-namespace remapping (`ADR 0010`), while mounted `/var/run/docker.sock` receives a filtered read-only view (`D-127`); see [Threat model](docs/security/threat-model.md#container-escalating-to-root-on-the-system-vm-via-docker-api) (`TD-110`, `TD-118`).

## How it works

The Docker CLI and Firecracker API clients share the bridge in `vesper-vmlauncher`. Docker's default runtime gives each task its own microVM.
With the System VM backend, `vesperd` leases a separate Firecracker microVM. Dashed frames separate macOS from Linux.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart TB
  accTitle: Two paths through the Vesper launcher bridge
  accDescr: Docker clients reach dockerd through vesper-proxy. Firecracker API clients reach vesper-agent through vesperd. Each path leads to a separate kind of microVM in the Alpine System VM.

  subgraph host["macOS host"]
    docker["Docker CLI"] --> proxy["vesper-proxy"]
    client["API client"] --> api["vesperd"]
    proxy --> bridge["Launcher bridge"]
    api --> bridge
  end
  subgraph vm["Alpine System VM"]
    daemon["dockerd"] -->|"containerd"| shim["Vesper shim"]
    shim --> task["Task microVM"]
    agent["vesper-agent"] --> fc["Leased microVM"]
  end
  bridge -->|"vsock 2375"| daemon
  bridge -->|"vsock 1024"| agent

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3,rx:10px,ry:10px

  class bridge accent
  class docker,proxy,client,api,daemon,shim,task,agent,fc neutral
  class host,vm boundary
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

Read [How Vesper works](docs/start/how-it-works.md) for the walkthrough and [ARCHITECTURE.md](ARCHITECTURE.md) for layers, flows, and invariants.

## By role

| Role | Start here |
|---|---|
| New users | [Quickstart](docs/start/quickstart.md), [Install](docs/start/install.md), [FAQ](docs/start/faq.md), [Docker microVMs](docs/concepts/docker-microvms.md) |
| Operators | [System VM bring-up](docs/operate/systemvm-bringup.md), [Shim operations](docs/operate/shim-operations.md), [Troubleshooting](docs/operate/troubleshooting.md), [Cheat sheet](docs/reference/cheat-sheet.md) |
| Firecracker API users | [Backends and parity](docs/concepts/backends-and-parity.md), [CLI reference](docs/reference/cli.md), [Parity matrix](docs/specs/firecracker-feature-parity.md), [Compat exceptions](docs/specs/compat-exceptions.yaml) |
| Security reviewers | [Security model](docs/security/security-model.md), [Threat model](docs/security/threat-model.md), [Entitlements and sandbox](docs/security/entitlements-and-sandbox.md), [Security policy](.github/SECURITY.md) |
| Contributors and agents | [AGENTS.md](AGENTS.md), [Development](docs/contribute/development.md), [Testing](docs/contribute/testing.md), [Internals](docs/internals/index.md), [Writing docs](docs/contribute/writing-docs.md) |

## Specifications

- [design-v0.md](docs/specs/design-v0.md) defines hard requirements, backend stages, and verification gates.
- [firecracker-feature-parity.md](docs/specs/firecracker-feature-parity.md) tracks per-route and per-field parity against upstream Firecracker.
- [design-v0.baselines.lock.yaml](docs/specs/design-v0.baselines.lock.yaml) pins upstream revisions and parity metadata keys.
- [compat-exceptions.yaml](docs/specs/compat-exceptions.yaml) tracks every open pre-GA behavioural difference (`CE-nnnn`).
- [docs/design-docs/adr/](docs/design-docs/adr/index.md) and [decision-log.md](docs/design-docs/decision-log.md) record architectural decisions.

## What works today

Status verified on Apple Silicon M3+ (macOS 15+, `D-140`, 2026-12-11):

| Surface | Status | Evidence and limits |
|---|---|---|
| `vesper` lifecycle CLI | **Verified** | `start` (with `--default-runtime vesper\|vesper-runc`), `stop`, `status`, `doctor`, `context` (`src/bin/vesper.rs`); standalone Homebrew asset bootstrap remains open (`TD-121`) |
| `docker run` (`vesper` default runtime) | **Verified** | `vesper` is `dockerd`'s default runtime (`D-140`, `CE-0004` closed); `--runtime vesper-runc` stays available for `linux/amd64` emulation and fallback. Default 2 GiB System VM gives unreserved containers 494 MiB; use `--memory-mib 4096` (or higher) for databases, Compose stacks, and BuildKit (`TD-117`, `TD-120`) |
| Warm standby pool and thin drives | **Verified** | `make vesper-default-gate` G1 (`< 1.5 s` p50), G2 (`10` idle containers in 2 GiB System VM), and G3 (`linux/amd64` refusal naming `--runtime vesper-runc`) enforced (`D-133`, `D-134`, `D-140`, `TD-100`) |
| `vesper-buildkit` microVM builder | **Verified** | Rootless `buildkitd` microVM via `vesper start --builder` / `make docker-builder-up`; 8/8 `make systemvm-builder-suite` (`D-122`, `TD-112`) |
| `containerd-shim-vesper-v2` | **Verified** | `make ctr-conformance` 75/75 pass (`D-139`) |
| `vesperd --backend systemvm` (default) | **Verified** | Relays HTTP bytes unchanged to jailed Firecracker (`ADR 0007`), with `--stage`, `store`, `--tap`, and `--network nat` (`ADR 0008`) |
| `vesperd --backend model` | **Verified** | In-memory OpenAPI state machine with deterministic `ErrorEnvelope` responses and CI contract matrices |
| Backend B (native macOS) | **Intended** | Not started ([design-v0.md](docs/specs/design-v0.md)) |

## Project status

Hardware runtime suites run on Apple Silicon developer machines because GitHub macOS runners lack nested virtualisation (`TD-005`). CI validates Rust builds, lint, contract matrices, Go shim tests, reproducible System VM overlay builds, documentation checks (`python3 harness/check_docs.py --strict`), and owner-hardware nightly evidence bundles ([Nightly evidence](docs/operate/nightly-evidence.md)).

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) before opening a pull request. Every change is one small, verifiable unit with matching tests and docs, signed off under the Developer Certificate of Origin (`git commit -s`). Follow the [code of conduct](CODE_OF_CONDUCT.md) and report security vulnerabilities privately via [the security policy](.github/SECURITY.md).

## Licence

Vesper is source-available under the [Business Source License 1.1](LICENSE). You may use, modify and redistribute it, and use it in production for your own and your organisation's internal purposes. You may not offer it, or a product that includes it, to third parties without a commercial licence. Each version converts to the Apache License 2.0 four years after it is published.

Third-party components keep their own licences; see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and [NOTICE](NOTICE). Firecracker is a trademark of Amazon.com, Inc. or its affiliates. Vesper is an independent project and is not affiliated with or endorsed by Amazon, Apple or Docker.
