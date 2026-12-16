---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-16
---

# Architecture

This is the top-level map of Vesper: what exists, where it lives and which way dependencies may point. It is
authoritative for component boundaries and dependency rules. Every claim is labelled **Verified**, **Intended**,
**Proposed** or **Unknown** as defined in [docs/README.md](docs/README.md#evidence-labels); a section labelled once
applies that label to every row or bullet in it.

## Terms

Terms and identifier prefixes (`TD-nnn`, `CE-nnnn`, `D-nnn`, `ADR nnnn`, `WOR-nnn`, System VM, microVM, share server, harness, Symphony) are defined in [docs/concepts/glossary.md](docs/concepts/glossary.md).

## Purpose

**Verified.** Vesper exposes a Firecracker-compatible control plane on macOS. The `vesperd` binary serves the pinned
Firecracker OpenAPI route set over a Unix socket. By default it relays the socket to one jailed Firecracker in the
System VM (see below). With `--backend model` it answers from an in-memory VM state machine, a development and test
surface that starts no microVM, and every response is either a success or a
deterministic `ErrorEnvelope` carrying the pinned Firecracker baseline revision (including `413`, `400` body-read, and `500` handler-panic paths; [src/api.rs](src/api.rs), [src/bin/vesperd.rs](src/bin/vesperd.rs)). The repository also contains governance
tooling, a socket proxy, the System VM (its image lock, its guest overlay and its Swift launcher), and the Go
containerd shim with its helper binaries ([shim/](shim/README.md)). Firecracker microVMs run in the System VM in two
ways: the shim runs a containerd task of the runtime `io.containerd.vesper.v2` as one jailed microVM (dockerd's default runtime `vesper` since `D-140`, with `vesper-runc` available as an explicit fallback), and
`vesperd` (with no `--backend` flag, or `--backend systemvm`) relays its socket byte for byte to one jailed Firecracker
([ADR 0007](docs/design-docs/adr/0007-vesperd-to-backend-a.md) slice 4;
[src/bin/vesperd/systemvm.rs](src/bin/vesperd/systemvm.rs)). That backend is the default (D-063, ADR 0007 item 9); it stages
files and creates and loads snapshots (ADR 0007 slice 5).

**Intended** (per [design-v0](docs/specs/design-v0.md#backends)): parity is reached through
staged backends. Backend A runs stock Firecracker inside a System VM, a Linux guest booted by
Virtualization.framework that hosts containerd and Firecracker, because Firecracker needs KVM and macOS has none;
the guest supplies KVM through nested virtualization on M3 and later hosts, per design-v0.
Backend B is an eventual native macOS implementation behind the same API and lifecycle contract.

Out of scope for this repository: any Docker Desktop UX.

## System context

**Verified** against the directory contracts in [Components](#components). Dashed frames mark execution
boundaries. In the sequence diagrams below, solid arrows show calls and dashed arrows show replies or events.

### Firecracker API

The default backend uses the launcher bridge on vsock port 1024. `make systemvm-vesperd-suite` exercises this path.
The model backend handles requests in memory.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart TB
  accTitle: Firecracker API backends
  accDescr: vesperd listens on the host Unix socket. The System VM backend reaches jailed Firecracker via the agent. The model backend reads the pinned contract on the host.

  client(["API client"]) -->|"Unix socket"| api["vesperd"]
  api -->|"model"| model["In-memory model"]
  model --> inputs[("Swagger, lock and
surface matrix")]
  subgraph vm["Alpine System VM"]
    agent["vesper-agent"] -->|"LAUNCHAPI / FCAPI"| fc["Jailed Firecracker"]
  end
  api -->|"vsock 1024"| agent

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3,rx:10px,ry:10px

  class api accent
  class client,model,inputs,agent,fc neutral
  class vm boundary
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

The [governance table](#governance-tooling) lists the model's inputs. The System VM backend reads the Swagger
`info.version` and launch config. Both backends can validate `packaging/macos/vesperd.entitlements` at startup.

### Docker task ownership

`vesper-proxy` accepts a Unix socket connection and forwards to a Unix, TCP or vsock upstream.
`make dev-up` selects `vesperd` as the upstream. The Docker path below uses the launcher bridge to
reach `/var/run/docker.sock` in the System VM.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart TB
  accTitle: Docker authorisation and task ownership
  accDescr: dockerd authorises each request before containerd dispatches tasks. The default Vesper shim owns the task microVM. The explicit vesper-runc runtime uses runc in the System VM.

  subgraph host["macOS host"]
    docker(["Docker client"]) -->|"Unix socket"| proxy["vesper-proxy"]
  end
  subgraph vm["Alpine System VM"]
    daemon["dockerd"] -->|"Each request"| auth["vesper-authz"]
    daemon --> tasks["containerd"]
    tasks -->|"vesper"| shim["Vesper shim"]
    tasks -->|"vesper-runc"| runc["runc container"]
    shim -->|"Jailer"| task["Task microVM"]
  end
  proxy -->|"vsock 2375"| daemon

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3,rx:10px,ry:10px

  class shim accent
  class docker,proxy,daemon,auth,tasks,runc,task neutral
  class host,vm boundary
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

### Published ports and shared files

`vesper-vmlauncher` boots the System VM, attaches its data disk and exports the configured virtio-fs shares.
The shim starts a sandboxed `vesper-unfs` server with `unfsd` for each microVM with binds.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart TB
  accTitle: Port forwarding and host edits
  accDescr: The proxy forwards published ports to the port relay. The launcher delivers edits through the share notifier. Guest file access uses a separate NFSv3 network.

  subgraph host["macOS host"]
    proxy["vesper-proxy"]
    launcher["VM launcher"] -->|"Attaches"| disk[("Data disk")]
  end
  subgraph vm["Alpine System VM"]
    relay["Port relay"]
    notify["vesper-share notify"] -->|"vsock 1026"| task["Task microVM"]
    unfs["vesper-unfs"] -->|"NFSv3"| task
  end
  proxy -->|"vsock 2400"| relay
  launcher -->|"vsock 2401"| notify

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3,rx:10px,ry:10px

  class notify accent
  class proxy,launcher,disk,relay,task,unfs neutral
  class host,vm boundary
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

The System VM keeps Docker's and containerd's stores, and Vesper's state, on the data disk
([Deployment topology](#deployment-topology)). The share server reads the shares, which the System VM mounts at their
macOS paths. A runc container gets a bind mount straight from that mount; a microVM gets it from its share server.

## Components

**Verified.** The "Source" column names the library module that implements the component. The first seven rows are
the Rust binaries, then the Swift launcher, then what runs inside the System VM.

| Component | Responsibility | Entry point | Owns data | Source |
|---|---|---|---|---|
| `vesper` | Operator lifecycle CLI: `start`, `stop`, `status`, `doctor`, `context` for the System VM, Docker ingress proxy, Docker CLI context, and optional BuildKit builder ([CLI reference](docs/reference/cli.md)) | [src/bin/vesper.rs](src/bin/vesper.rs) | `run/vesper/`, `run/systemvm/`, Docker context `vesper` | [src/systemvm.rs](src/systemvm.rs), [src/control.rs](src/control.rs), [src/platform.rs](src/platform.rs) |
| `vesperd` | Firecracker-compatible HTTP API: a byte relay to one jailed Firecracker in the System VM (`--backend systemvm`, the default, ADR 0007 and D-063), or the in-memory VM state machine (`--backend model`, for development and tests), to which it also stages files (`--stage`, `vesperd stage`), whose snapshot store it manages (`vesperd store list\|rm`), and to which it can give taps and NAT egress (`--tap`, `--network nat`, ADR 0008) (internals: [docs/internals/control-plane.md](docs/internals/control-plane.md), [docs/internals/api-state-machine.md](docs/internals/api-state-machine.md); CLI: [docs/reference/cli.md](docs/reference/cli.md)) | [src/bin/vesperd.rs](src/bin/vesperd.rs), [src/bin/vesperd/systemvm.rs](src/bin/vesperd/systemvm.rs), [src/bin/vesperd/stage.rs](src/bin/vesperd/stage.rs) | Model: in-memory `AppState`; may create log and metrics files and open drive, pmem, kernel and initrd paths during validation. System VM: none on macOS beyond its socket and `<socket>.lock`; the microVM lives as long as the process | [src/api.rs](src/api.rs); [src/proxy.rs](src/proxy.rs) and [src/control.rs](src/control.rs) for the relay |
| `vesper-proxy` | Forward a Unix socket to a unix, tcp or vsock upstream; with `--publish-ports`, publish containers' `-p` ports on macOS loopback through guest vsock 2400 (ADR 0005) | [src/bin/vesper-proxy.rs](src/bin/vesper-proxy.rs) | The ports status file (`--ports-status`, `run/vesper/ports.json` under `make docker-up`) | [src/proxy.rs](src/proxy.rs), [src/ports.rs](src/ports.rs) |
| `baselinectl` | Parity metadata, surface stub matrix, behavior matrix; the upstream-suite pins and the comparison of an upstream-suite run (`upstream-pins`, `upstream-compare`) | [src/bin/baselinectl.rs](src/bin/baselinectl.rs) | The two matrix files under `docs/generated/`, `artifacts/parity-metadata.json`, the `upstream-compare` report | [src/baseline.rs](src/baseline.rs) (+ `baseline/upstream`), [src/spec.rs](src/spec.rs), [src/api_matrix.rs](src/api_matrix.rs), [src/api_behavior_matrix.rs](src/api_behavior_matrix.rs) |
| `compatexctl` | Compat exception registry validation | [src/bin/compatexctl.rs](src/bin/compatexctl.rs) | None | [src/compat.rs](src/compat.rs) |
| `contractgen` | Golden route contract generate/check | [src/bin/contractgen.rs](src/bin/contractgen.rs) | `testdata/contracts/firecracker-routes.golden.json` | [src/spec.rs](src/spec.rs) |
| `systemvmctl` | System VM image and package lock verification, manifest, launch config, boot smoke (repeated launcher runs with timing), backend selection (`backend-select`), and `control`: the client of the guest agent and the runner of every suite that needs the System VM | [src/bin/systemvmctl.rs](src/bin/systemvmctl.rs), [src/bin/systemvmctl/replay.rs](src/bin/systemvmctl/replay.rs) | `build/systemvm/*.json`, `run/systemvm/*`, `docs/generated/backend-a-behavior-replay.json` (`control replay-suite --publish`) | [src/systemvm.rs](src/systemvm.rs), [src/control.rs](src/control.rs), [src/platform.rs](src/platform.rs), [src/api_replay.rs](src/api_replay.rs) |
| `vesper-vmlauncher` | Boot one launch config on Virtualization.framework (NAT, virtio console, virtio socket, an entropy device, virtio block devices including the persistent data disk, the virtio-fs shares), run the config's console probe, serve the vsock bridge socket, watch the shares with FSEvents and send their events to guest vsock 2401, report ready, probe, running and stop status (contract: [launcher/README.md](launcher/README.md); decision: [ADR 0001](docs/design-docs/adr/0001-systemvm-launcher-swift-helper.md)) | [launcher/Sources/vesper-vmlauncher/](launcher/Sources/vesper-vmlauncher/main.swift) (`main.swift`, `ShareWatcher.swift`) | `run/systemvm/console.log`, the bridge socket `run/systemvm/vsock/3.sock`; the guest writes the data disk image (default `run/systemvm/data.img`) | Swift, not part of the crate |
| Guest agent and tools | `vesper-agent` answers the control channel on vsock 1024; `vesper-microvm` (shim microVMs, the share network, the share server's launch) and `vesper-vesperd` (`vesperd`'s microVMs) run the jailer; `vesper-data`, `vesper-share`, `vesper-containers`, `vesper-rootfs`, `vesper-workload`, `vesper-ctr`, `vesper-fcparity`, `vesper-memadmit` and the relays do the rest (internals: [docs/internals/systemvm-overlay.md](docs/internals/systemvm-overlay.md); ADR 0002, ADR 0003) | `systemvm/overlay/usr/local/bin/` ([docs/internals/systemvm-overlay.md](docs/internals/systemvm-overlay.md)), services in `systemvm/overlay/etc/init.d/` | State on the data disk under `/var/lib/vesper`; run state under `/run/vesper` | POSIX shell, in the guest overlay |
| `containerd-shim-vesper-v2` | The containerd runtime v2 shim: one jailed microVM for each task of the runtime `io.containerd.vesper.v2`; exec, terminals and stdin through `vesper-console` in the guest (ADR 0004, ADR 0006; contract: [shim/README.md](shim/README.md)) | `shim/cmd/containerd-shim-vesper-v2`, `shim/cmd/vesper-console` | `vesper-task.json` and `vesper-rootfs.json` in each bundle; the rootfs cache | Go: `shim/internal/{manager,task,bundle,backend,shares}` |
| `vesper-unfs` | The share server of one microVM: opens the task's bind sources beneath the shares, runs the patched `unfsd` in a sandbox, keeps read-only binds read-only, attaches a file that macOS replaced, and sends host edits to the guests (`fanout`) (ADR 0009) | `shim/cmd/vesper-unfs`; `unfsd` is built from [third_party/unfs3/](third_party/unfs3/README.md) | The record of read-only objects and the server's list, under `/run/vesper/microvm/unfs` | Go: `shim/internal/{unfs,nfsprobe,shares}` |
| `vesper-authz`, `vesper-runc` | `vesper-authz` is dockerd's authorisation plugin: an allow-list of Docker API routes and rules for container and volume create; with dockerd's user-namespace remap it keeps every container from being root on the System VM (ADR 0010). `vesper` (`containerd-shim-vesper-v2`) is dockerd's default runtime (`D-140`); `vesper-runc` is the explicit fallback runtime (`--runtime vesper-runc`) that runs `runc` and refreshes each share bind source's owner as the container's user sees it (TD-062) | `shim/cmd/vesper-authz`, `shim/cmd/vesper-runc` | `vesper-runc`: one line in `/run/vesper/runc-refresh` | Go: `shim/internal/{authz,runcwrap}` |

The seven Rust binaries are discovered by Cargo from `src/bin/*.rs`; see [docs/reference/cli.md](docs/reference/cli.md). The
launcher is a separate Swift package built by `make vmlauncher-build`. The ten Go binaries (`containerd-shim-vesper-v2`,
`vesper-authz`, `vesper-console`, `vesper-dns`, `vesper-docker-ro`, `vesper-runc`, `vesper-stream-relay`, `vesper-udp-relay`,
`vesper-unfs`, `vesper-warm`) are one module in `shim/`,
built static for Linux arm64 by `make shim-build`; `make systemvm-overlay` puts them, `unfsd` and the guest tools in
the System VM's initramfs.

## Domain boundaries and dependency rules

**Verified** for single-path `crate::x` and `vesper::x` references in the 67 files enumerated in the `RULES`
allowlist of [scripts/harness/check_structure.py](scripts/harness/check_structure.py), which CI checks: the 15
top-level `src/*.rs` files (14 modules including `sandbox.rs`, plus `lib.rs`), the nine modules under `src/api/` (eight route families and the error surface), `src/baseline/upstream.rs`,
`src/control/launchapi.rs`, `src/control/stage.rs`, `src/control/suites.rs` and its fourteen children,
`src/proxy/relay.rs`, `src/ports/listen.rs`, `src/ports/udp.rs`, the five `src/systemvm/` children, `src/api_behavior_matrix/validate.rs`, `src/baseline/upstream/tests.rs`,
`src/api_replay/tests.rs` and the fourteen files of the API handler tests under `src/api/tests/` (TD-015, TD-023). That is every library file, and a
library file with no `RULES` row is an error. References are read from single paths, grouped `use crate::{..}`
imports, and `super::` paths that climb to the crate root (counting inline `mod … {}` blocks). The binaries and
`tests/` are not checked: a binary may use any library layer; `src/lib.rs` has a row for its line budget only
(TD-018). The Go module in `shim/` and the Swift launcher are outside this check.

| Layer | Purpose | Modules | May reference | Enforced |
|---|---|---|---|---|
| 0. Leaf modules | Pinned upstream contract, parity metadata, build metadata | `spec`, `baseline` (+ `baseline/upstream`, the upstream-suite pins and comparator), `compat`, `buildinfo` | nothing local | mechanical |
| 1. Platform policy | Host capability and entitlement rules; nested-virtualization probe and backend selection (GH #17); macOS Seatbelt profiles (ADR 0012) | `platform`, `sandbox` | nothing local | mechanical |
| 2. Control plane: `api` | State machine, dispatch, deterministic errors | `api` | `api_matrix`, `baseline`, `buildinfo`, `compat`, `platform`, `spec` | mechanical |
| 2. Control plane: matrices | Generated route matrices; the behaviour-matrix replay (scripts, judge) | `api_matrix`, `api_behavior_matrix`, `api_replay` | `baseline`, `spec`; `api_behavior_matrix` also `api_matrix`; `api_replay` only `api_behavior_matrix` (none of them `api` since TD-020) | mechanical |
| 2. Control plane: families | Extracted route-family handlers | `api/*` | `super` only (no `crate::` references) | mechanical |
| 3. Runtime adapters | Socket proxying, published ports, System VM artifacts, guest control channel | `proxy` (+ `proxy/relay`, `super` only), `ports` (+ `ports/listen`, `ports/udp`, `super` only), `systemvm` (+ `systemvm/boot_check`, `systemvm/image_lock`, `systemvm/packages`, `super` only; `systemvm/bridge` and `systemvm/data_disk`, which also name `crate::systemvm` in their tests), `control` (+ `control/launchapi`, `control/stage`, `control/suites`, `control/suites/{bundle,restart,exec,launchapi,vesperd,workload,shim,rootfs,snapshot,replay,egress,bounds,sharenet}`, `super` only; `control/suites/snapshot_bounds` also names `crate::control`) | `proxy` and `systemvm`: `buildinfo`, `platform`; `ports` and `control`: nothing local | mechanical |
| 4. Entry points | `clap` binaries | `src/bin/*` | any library layer | review |
| 5. Tests and harness | Contract tests, sensors (CI scripts that detect drift), docs, Symphony templates | `tests/`, `src/api/tests/`, `scripts/harness/`, `harness/`, `.github/workflows/`, `docs/`, `.symphony/templates/` | may import the library; nothing imports them | review |

The pinned route type is `spec::Route`; `api::RouteSpec` is an alias kept for one release (TD-020, 2026-11-22). The
matrices import it from `spec`, so `api` and `api_matrix` no longer reference each other, and no caller converts
one route type into another.

The table is authoritative. Arrows run from a referenced module to its caller, including test references.
The first view follows the API and replay paths. The second groups direct imports by the binaries.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart TB
  accTitle: Control plane dependencies
  accDescr: The route matrix feeds the API and the behaviour matrix. Replay depends on the behaviour matrix. Route families use their parent API module.

  leaf["spec and baseline"] --> matrix["api_matrix"]
  leaf --> api["api"]
  leaf --> behaviour["api_behavior_matrix"]
  policy["platform, buildinfo
and compat"] --> api
  matrix --> api
  matrix --> behaviour
  api --> families["api/*"]
  behaviour --> replay["api_replay"]

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px

  class api accent
  class leaf,matrix,behaviour,policy,families,replay neutral
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

Only `buildinfo` and `platform` feed the runtime adapters from the two lower layers. The binaries
can also reference those layers directly.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart TB
  accTitle: Binary entry points
  accDescr: The binaries import the library layers directly. Runtime adapters use buildinfo and platform and stay separate from the control plane.

  leaf["Leaf modules"] -->|"buildinfo"| runtime["proxy, ports,
systemvm and control"]
  platform["Platform policy"] -->|"platform"| runtime
  leaf --> bins["src/bin/*"]
  platform --> bins
  runtime --> bins
  api["api"] --> bins
  matrices["api_matrix,
api_behavior_matrix
and api_replay"] --> bins

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px

  class bins accent
  class leaf,platform,runtime,api,matrices neutral
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

Disallowed directions (**Verified** by the same allowlist, with the same scope limit): control-plane code must not
import `proxy`, `ports`, `systemvm` or `control`; those four must not import `api`; leaf modules must not import
runtime or control-plane modules.

## Code map

**Verified.**

- `src/`: the `vesper` library crate. Public modules and their contracts are listed in [docs/internals/control-plane.md](docs/internals/control-plane.md).
  `src/api.rs` holds `AppState`, the dispatch table and the handlers of the families not moved yet (drives, network
  interfaces, memory hotplug, snapshots, the serial, entropy and vsock devices); `src/api/` holds the extracted
  route families and the error surface ([docs/internals/api-state-machine.md](docs/internals/api-state-machine.md)).
- `src/bin/`: the seven Rust binaries ([docs/reference/cli.md](docs/reference/cli.md)).
- `tests/`: eighteen integration suites: `api_contract.rs`, `contract_golden.rs`, `api_replay.rs` (the behaviour replay on
  the model backend), `route_parity.rs`, `listeners.rs`, `toolchain_pin.rs`, `upstream_compare.rs` (starts `baselinectl`),
  `launch_config_contract.rs`, `vesper_cli.rs`, `proxy_cli.rs`, `vesperd_socket.rs`, `vesperd_systemvm.rs`,
  `vesperd_sandbox.rs`, `proxy_sandbox.rs`, and `agent_protocol.rs`, `bounds_helpers.rs`, `sharenet_helpers.rs`, and
  `vsock_peer.rs`, which test guest shell helpers ([docs/contribute/testing.md](docs/contribute/testing.md)).
- `shim/`: the Go module of the ten binaries that run in the System VM ([shim/README.md](shim/README.md),
  [Components](#components)); `go vet` and `go test` run in `shim-tests.yml`.
- `scripts/`: CI lint (`ci/`), the macOS dev loop (`macos/`), the System VM scripts (`systemvm/`: image and overlay
  build, the shim and `unfsd` builds, the suites that need the System VM, the upstream-suite run), harness sensors
  (`harness/`), the third-party notices (`licenses/`), and `update-issue-checklists.sh`,
  which performs live `gh issue edit` writes to GitHub issues #1 to #40 (no dry run, but idempotent via a body
  marker; [scripts/README.md](scripts/README.md)).
- `harness/`: the knowledge-base checker (`check_docs.py`, `config.toml`), its installer (`install.py`), its unit
  tests (`tests/`, which also test the guest script `vesper-guest-session`), the recurring agent prompts, and the
  interactive page of this map (`architecture-viz.html`, refreshed with `prompts/update-architecture-viz.md`)
  ([harness/README.md](harness/README.md)); see [Terms](#terms).
- `.github/workflows/`: thirteen workflows, each listed as "steps (triggers)"; every one but
  `harness-garbage-collection.yml` runs on pull requests and on pushes to `main` within its trigger paths.
  - `rust-tests.yml`: `make build`, `cargo test`, both matrix checks, entitlement lint (`src/**`, `tests/**`,
    `Cargo.*`, `Makefile`, `third_party/**`, `docs/generated/**`, `docs/specs/*.yaml`, `packaging/**`, `scripts/ci/**`).
  - `contract-tests.yml`: golden check, `make contract-test` (swagger, `src/spec.rs`, `src/api.rs`, `contractgen`, golden file).
  - `shim-tests.yml`: `go vet`, `go test` and the static linux/arm64 cross-build of `shim/`, binaries uploaded as
    an artifact (`shim/**`, `scripts/systemvm/build-shim.sh`, the guest script `vesper-microvm`).
  - `systemvm-image.yml`: three jobs: `unfsd` rebuilt and compared with the shipped binary; the pinned image
    fetched and verified, the overlay built twice and compared, the manifest's `image_id` checked; the launcher
    built, signed and run without a VM (`systemvm/**`, `scripts/systemvm/**`, `launcher/**`, the two System VM
    locks, `third_party/unfs3/**`, `src/systemvm.rs`, `systemvmctl`, `Makefile`). It cannot boot the System VM (TD-005).
  - `ctr-conformance.yml`: assembler self-test, validation of the committed ctr conformance capture against the
    lock, artifact upload (the capture, the lock, the assembler script).
  - `parity-baseline.yml`: assembler self-test, validation of the committed Backend A parity capture against the
    lock, archives and compat registry, artifact upload (the capture, the lock, the registry, `systemvm/archives.yaml`,
    the assembler script).
  - `baseline-governance.yml`: `cargo test`, parity metadata generate and validate, the upstream-suite collector
    self-test and `baselinectl --mode upstream-pins` (lock file, `src/baseline.rs`, `src/baseline/**`, `baselinectl`,
    the upstream-suite classes, artifact digests and scripts).
  - `compat-exceptions.yml`: `cargo test`, `compatexctl` (registry, `src/compat.rs`, `compatexctl`).
  - `harness-structure.yml`: `check_structure.py` (`src/**`, the script, `ARCHITECTURE.md`).
  - `harness-quality-score.yml`: `compute_quality_score.py` (docs, `scripts/harness/**`, `src/**`, `tests/**`,
    `third_party/**`, `.symphony/templates/**`).
  - `harness-garbage-collection.yml`: `janitor_scan.py`, weekly and the only CI run of it; non-blocking by default
    (`--fail-on never`, a manual dispatch can select `errors` or `warnings`).
  - `docs.yml`: `harness/check_docs.py --strict` and the unit tests under `harness/tests/` (every PR and every push
    to `main`).
  - `nightly-evidence.yml`: `scripts/ci/nightly_evidence.py --check docs/generated/nightly` validating the committed
    owner-hardware nightly evidence bundle (`docs/generated/nightly/manifest.json`, `docs/generated/nightly/reports/*.json`,
    `scripts/ci/nightly_evidence.py`).
- `docs/`: system of record ([docs/README.md](docs/README.md)). `docs/specs/` is normative; `docs/generated/` is
  machine-written.
- `third_party/firecracker/`: vendored Firecracker OpenAPI, read by `spec::load_routes` (route table) and
  `spec::load_info_version` (pinned version string).
- `packaging/macos/`: entitlement plists for `vesperd`, `vesper-proxy` and `vesper-vmlauncher`, plus the `launchd`
  service template `com.vesper.systemvm.plist` (`packaging/homebrew/vesper.rb` holds the pre-release Homebrew formula).
  `vesperd` and `vesper-proxy` read their plist at startup when `--entitlements-file` is given and are signed with it by
  `scripts/macos/sign.sh`; the launcher plist is applied by
  `scripts/macos/build-vmlauncher.sh` at signing time; all three are linted for exact required keys on every host by
  `scripts/ci/validate-entitlements.sh` (TD-010, resolved).
- `launcher/`: Swift package for `vesper-vmlauncher` ([launcher/README.md](launcher/README.md)).
- `third_party/unfs3/`: the patches, the build script and the shipped `unfsd` binary of the share server, with the
  digests of its sources ([third_party/unfs3/README.md](third_party/unfs3/README.md)).
- `systemvm/archives.yaml`: digest-pinned binary archives (Firecracker and jailer) appended to the packages lock.
- `systemvm/overlay/`: Alpine overlay applied to the guest at boot ([docs/internals/systemvm-overlay.md](docs/internals/systemvm-overlay.md),
  [ADR 0002](docs/design-docs/adr/0002-systemvm-overlay-via-initramfs.md)); `docs/specs/systemvm-packages.lock.yaml`
  pins the packages it installs; it carries the supervised guest agent (`vesper-agent`, [ADR 0003](docs/design-docs/adr/0003-systemvm-control-channel.md)),
  the guest tools and services of the [Components](#components) table, and, put there by the build, the ten Go
  binaries and `unfsd`.
- `testdata/contracts/`: golden route list written by `contractgen`.
- `docs/specs/systemvm-image.lock.yaml`: the pinned System VM boot image (Alpine virt ISO: URL and SHA-256, the
  kernel and initramfs members with unpack method and digests, the ISO as boot media, kernel command line, console
  ready pattern, expected `image_id`, and the overlay, control-channel, boot-time, nested-virtualization and probe
  settings). `make systemvm-fetch` downloads it into `build/systemvm/` (gitignored) and
  `systemvmctl verify-image` checks the digests; `make systemvm-boot-smoke` boots it through the launcher.
- `.symphony/templates/`: templates for Symphony (see [Terms](#terms)):
  `verification-manifest-template.yaml` (used by WORKFLOW.md), `symphony-milestones-template.md` and
  `milestone-report-template.md` (used by [docs/progress/index.md](docs/progress/index.md)), and `council-rubric.md`
  (cited by [core beliefs](docs/design-docs/core-beliefs.md)).

## Main flows

### API request

**Verified.**

The Unix listener passes the request through the axum fallback to `handle_all` in `src/api.rs`.
The dispatcher cleans the path and matches it against the pinned route templates.

```mermaid
---
config:
  sequence: {mirrorActors: false, actorMargin: 36, messageMargin: 32}
  themeVariables:
    actorBkg: "#F7F9FC"
    actorBorder: "#616E88"
    actorTextColor: "#2E3440"
    actorLineColor: "#707F98"
    signalColor: "#707F98"
    labelBoxBkgColor: "#E5E9F0"
    labelBoxBorderColor: "#616E88"
    labelTextColor: "#2E3440"
    activationBkgColor: "#DCE6F2"
    activationBorderColor: "#5E81AC"
---
sequenceDiagram
  accTitle: Model dispatch and state guards
  accDescr: Unknown routes return 404. Some handlers enforce state themselves. Other routes pass through the shared guard, which rejects an invalid state before dispatch.

  participant C as Client
  participant V as vesperd
  participant H as handle_all
  participant F as Route handler
  C->>V: HTTP over Unix socket
  V->>+H: Method and path
  alt Unknown route
    H-->>C: 404 NotFound
  else Handler owns the guard
    H->>F: Check state in handler
    F-->>C: Model response
  else Shared guard rejects
    H-->>C: 400 InvalidState
  else Shared guard allows
    H->>F: Dispatch request
    F-->>C: Model response
  end
  deactivate H
```

A successful handler returns 204 or a JSON body. Model errors carry the pinned baseline revision in
an `ErrorEnvelope`. The matrix fallback is unreachable with the current route set.

The state machine has three states: `PreBoot`, `Running`, `Paused`. `PUT /actions` (`InstanceStart`) and `PATCH /vm`
(`Paused`, `Resumed`) move between them and apply their own rules, which is why they bypass the guard; a successful
`PUT /snapshot/load` also sets the state. `PUT /drives/{drive_id}`, `PUT /network-interfaces/{iface_id}` and
`PUT /pmem/{id}` bypass it too: they parse the body first and then apply `reject_runtime_hotplug`, as Firecracker
does. Every other route is gated first by its matrix semantics: `PreBoot` rejects
after boot, `PostBoot` rejects before boot, and `Any` and `PreBootRuntime` (allowed in both phases, the latter with
runtime effects) never reject. The guard does not distinguish `Running` from `Paused`. `PATCH /vm` has only its early bypass; the shadowed duplicate
arm at the end of the dispatch table was removed (TD-022).

State is held in `AppState` behind `std::sync::RwLock` fields on a multi-thread tokio runtime. There is no state
persistence and no background work. `handle_all` reads request bodies up to `BODY_LIMIT` (`2 MiB`) and dispatches
handlers inside `tokio::task::spawn_blocking`, catching `413`, `400` body-read errors, and `JoinError` panics (such as
a poisoned `RwLock`) as deterministic `ErrorEnvelope` responses (`TD-019`, `TD-024`, resolved; `SHUTDOWN_GRACE = 5 s`
in `src/bin/vesperd.rs`). Startup order in `vesperd` is: parse CLI args, validate the entitlements file (only when
`--entitlements-file` is given), refuse flags that belong to the other backend and apply the Seatbelt profile + canary
check (ADR 0012; `--no-sandbox` skips it; `--sandbox-probe` exits here; `vesperd stage` and `vesperd store` also run
entitlement check, Seatbelt, and logging), initialise `tracing`, then start the tokio runtime. On `--backend model` it loads the baseline lock and fails if the Firecracker
revision is blank, loads routes and version from the swagger, loads the surface stub matrix, builds
`AppState::new_with_matrix` (which validates the matrix against `documented_route_semantics`), runs `proxy::claim_socket`
on the socket path chosen before the profile (without `--socket`: `vesperd.sock` in an owner-only runtime directory;
refuses a directory writable by group or others, takes `<socket>.lock`, refuses a live socket and a path that is not a
socket, removes a stale one), binds, chmods the socket to `0o600`, and only then listens, so that no connect reaches
the server through a socket that is not yet owner-only. With `--backend systemvm` the start branches after the sandbox
setup and loads no lock, route list or matrix (next section).

### API request on `--backend systemvm`

**Verified** by `tests/vesperd_systemvm.rs` (fake agent) and `make systemvm-vesperd-suite` (System VM, 19 steps).

**Startup.** `vesperd` claims the socket lock and refuses a live socket. It connects through the launcher
bridge (`3.sock`) to vsock port 1024. It requires a mounted or freshly formatted data disk before launch.
The agent stages files into a fresh jail on that disk and starts Firecracker without a config file.
`LAUNCHAPI` carries the ID and optional ceiling, staged files, taps and NAT setting.

```mermaid
---
config:
  sequence: {mirrorActors: false, actorMargin: 36, messageMargin: 32}
  themeVariables:
    actorBkg: "#F7F9FC"
    actorBorder: "#616E88"
    actorTextColor: "#2E3440"
    actorLineColor: "#707F98"
    signalColor: "#707F98"
    labelBoxBkgColor: "#E5E9F0"
    labelBoxBorderColor: "#616E88"
    labelTextColor: "#2E3440"
    activationBkgColor: "#DCE6F2"
    activationBorderColor: "#5E81AC"
---
sequenceDiagram
  accTitle: Opening a System VM lease
  accDescr: The launcher bridge carries the data check and launch request to the agent. A failed data check stops startup. READY supplies the Firecracker version for the next check.

  participant V as vesperd
  participant B as Launcher bridge
  participant A as vesper-agent
  participant F as Firecracker
  activate V
  V->>B: CONNECT 1024
  B->>A: DATA status
  alt Disk unavailable
    A-->>V: No usable disk
  else Mounted or formatted
    A-->>V: DATA status
    V->>B: New connection
    B->>A: LAUNCHAPI id
    A->>F: Start in jail
    A-->>V: READY id, PID, version
  end
  deactivate V
```

**Version check.** The launch connection is the lease. `vesperd` checks the version before binding its
owner-only socket (0600). On a version mismatch or bind failure it attempts to close the lease and exits.

```mermaid
---
config:
  flowchart: {curve: linear, subGraphTitleMargin: {top: 8, bottom: 8}}
---
flowchart LR
  accTitle: Checking the Firecracker version before serving
  accDescr: vesperd compares the version in READY with the pinned Swagger version. A match permits a socket bind attempt. A mismatch triggers lease closure and stops startup.
  reply["READY"] --> pin{"Version matches
the pin?"}
  pin -->|Yes| bind["Try to bind socket"]
  pin -->|No| stop["Close lease
Refuse startup"]
  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px,rx:6px,ry:6px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  classDef fault fill:#F2DFE2,stroke:#BF616A,color:#2E3440,stroke-width:1px,rx:6px,ry:6px
  class reply,bind neutral
  class pin accent
  class stop fault
  linkStyle default stroke:#707F98,stroke-width:1.5px
```

**Each client connection.** The lease stays open. A separate `CONNECT 1024` carries `FCAPI` and then
the HTTP stream. The agent uses `vesper-stream-relay unix-chroot` to reach the jailed API socket.

```mermaid
---
config:
  sequence: {mirrorActors: false, actorMargin: 36, messageMargin: 32}
  themeVariables:
    actorBkg: "#F7F9FC"
    actorBorder: "#616E88"
    actorTextColor: "#2E3440"
    actorLineColor: "#707F98"
    signalColor: "#707F98"
    labelBoxBkgColor: "#E5E9F0"
    labelBoxBorderColor: "#616E88"
    labelTextColor: "#2E3440"
    activationBkgColor: "#DCE6F2"
    activationBorderColor: "#5E81AC"
---
sequenceDiagram
  accTitle: Relaying one Firecracker API connection
  accDescr: vesperd opens an agent connection for each client. A failed handshake closes the connection. On success, Firecracker receives the original bytes and supplies the response.

  participant C as Client
  participant V as vesperd
  participant A as vesper-agent
  participant F as Firecracker
  C->>+V: Connect
  V->>A: Connect via bridge
  A-->>V: Greeting
  V->>A: FCAPI id
  alt Relay refused
    A-->>V: ERR
    V-->>C: Close without bytes
  else Relay ready
    A-->>V: OK
    C->>F: HTTP via relay
    F-->>C: Original response
  end
  deactivate V
```

`vesperd` parses only the greeting, the answer to `DATA status`, `OK`, `READY` and `ERR`; on a failure of its own it closes the client connection
with no bytes. The relay (`proxy::serve` with a `Preface` and `Bounds`) reads at most 8 KiB at a time, closes a
connection idle for 120 s or a request unanswered for 120 s, and relays at most 16 connections (CE-0007). The lease
ends the microVM when it closes: SIGTERM or SIGINT closes it and waits up to `STOP_WAIT` (20 s) for teardown (exit 0
if teardown completes in time, exit 1 on timeout); the agent's close (Firecracker exited, the System VM went away)
makes `vesperd` remove its socket and exit 1.

Files reach a jail only through `vesperd` (ADR 0007 slice 5): `--stage` at start, and `vesperd stage` and `vesperd
store list|rm` while microVMs run, each one `VESPERD` line to the agent. The jails and the snapshot store share one
bind mount on the System VM's data disk, so `--stage` can hard-link a store snapshot into a fresh jail; jail-side
reads and writes run as uid 20000, and only the store survives a reboot. A copy into the store is refused past a
quota of 25% of the data disk, or when it would leave less than the free-space reserve (TD-053). **Verified** by
`tests/vesperd_systemvm.rs` (fake agent), `make systemvm-snapshot-suite` (System VM, 27 steps) and
`make data-disk-suite` (the reboot).

A `vesperd` microVM has no network unless asked: `--tap` (at most 8) gives it taps in a network namespace of its
own, and `--network nat` gives them egress to public IPv4 and DNS and to nothing else
([ADR 0008](docs/design-docs/adr/0008-vesperd-microvm-egress.md); `make systemvm-egress-suite`; residuals in TD-058).

### A containerd task as a microVM

**Verified** against [docs/internals/shim-and-guest.md](docs/internals/shim-and-guest.md) and [docs/internals/systemvm-overlay.md](docs/internals/systemvm-overlay.md),
and by the suites named in each step's line.

On a cold launch, `containerd-shim-vesper-v2` prepares the cached root drive, sizes the guest and plans the
binds. `vesper-microvm launch --guest-exec` starts Firecracker in a pivot-root jail with uid 10000, a cgroup
and seccomp. For binds, `--share-net` sets up an isolated network and the launcher waits for the sandboxed
share server to listen before booting the guest.

```mermaid
---
config:
  sequence: {mirrorActors: false, actorMargin: 36, messageMargin: 32}
  themeVariables:
    actorBkg: "#F7F9FC"
    actorBorder: "#616E88"
    actorTextColor: "#2E3440"
    actorLineColor: "#707F98"
    signalColor: "#707F98"
    labelBoxBkgColor: "#E5E9F0"
    labelBoxBorderColor: "#616E88"
    labelTextColor: "#2E3440"
    activationBkgColor: "#DCE6F2"
    activationBorderColor: "#5E81AC"
---
sequenceDiagram
  accTitle: Cold launch of a Docker task
  accDescr: The Vesper shim requests a jailed microVM. Only tasks with binds need a share server and NFS mounts. Guest sessions use private vsock ports and return an exit code.

  participant C as containerd
  participant S as Vesper shim
  participant M as vesper-microvm
  participant U as vesper-unfs
  participant G as Guest
  C->>+S: Create task
  S->>M: Launch guest
  opt Task has binds
    M->>U: Start share server
    U-->>M: Listening
  end
  M->>G: Boot microVM
  opt Task has binds
    G->>U: Mount via NFSv3
  end
  S->>G: Run and exec over vsock
  G-->>S: Exit code
  S-->>-C: Task events
```

One microVM runs one task. The shim sizes it from the task's memory and CPU limits (TD-048). A bind mount whose
source lies in a macOS share becomes an export of that microVM's share server; nothing else reaches the server, and
the microVM's share network has no route out ([ADR 0009](docs/design-docs/adr/0009-shares-into-microvms-over-nfs.md)). What is
bound read-only stays read-only by any name, and a bound file that macOS replaces is bound again within seconds
([docs/security/threat-model.md](docs/security/threat-model.md), [docs/operate/reliability.md](docs/operate/reliability.md)). Host edits reach the guests
through `vesper-unfs fanout`. Suites: `make systemvm-shim-suite`, `systemvm-bundle-suite`, `systemvm-restart-suite`,
`systemvm-exec-suite`, `systemvm-microvm-size-suite`, `systemvm-sharenet-suite`, `systemvm-unfs-suite`,
`systemvm-microvm-shares-suite` and `systemvm-microvm-binds-suite`.

### Proxy connection

**Verified.** `vesper-proxy` parses the upstream once at startup with `proxy::parse_target`, removes what is at its
listen path (with no check that a live server owns it), binds a Unix listener and sets its mode (`--listen-mode`,
default 0600),
and then spawns one tokio task per client that dials the upstream within `dial_timeout` and relays bytes both ways.
`--validate-upstream` refuses to start without the upstream socket, and `--publish-ports` starts the published-ports
loop ([src/ports.rs](src/ports.rs)). A
`vsock://<cid>:<port>` upstream is bridged through `<vsock_socket_dir>/<cid>.sock` (`--vsock-socket-dir`, default
`/tmp/vesper/vsock`) with a `CONNECT <port>\n` preface. The launcher serves that bridge socket for the System VM
(`run/systemvm/vsock/3.sock`), and `make docker-up` uses it; the transport on the macOS side is a Unix socket, not a
vsock (TD-004; [src/proxy.rs](src/proxy.rs), [launcher/README.md](launcher/README.md),
[docs/operate/systemvm-bringup.md](docs/operate/systemvm-bringup.md)).

## Governance tooling

**Verified.** `contractgen` runs in `contract-tests.yml` and via `make contract-check`; the `baselinectl` matrix modes
run in `rust-tests.yml` via `make surface-matrix-check` and `make behavior-matrix-check`, while its metadata modes are
invoked directly in `baseline-governance.yml` and have no Make target, as is `--mode upstream-pins`; `--mode
upstream-compare` judges an upstream-suite run (`make systemvm-upstream-suite`, GH #172); `compatexctl` runs only in
`compat-exceptions.yml` and by hand. Together they keep these
artefacts in step with the pinned baseline ([docs/contribute/baseline-governance.md](docs/contribute/baseline-governance.md)):

| Artefact | Path | Purpose | Read by |
|---|---|---|---|
| Baseline lock | `docs/specs/design-v0.baselines.lock.yaml` | Pinned upstream revisions and required parity metadata keys | `vesperd` (model backend), `baselinectl`, `tests/api_replay.rs`, the two report assemblers under `scripts/systemvm/`, `build-overlay.sh` (copies it into the guest), `tests/api_contract.rs`, the `validates_repo_generated_*` unit tests (in the test modules of `src/api_matrix.rs` and `src/api_behavior_matrix.rs`) |
| Golden route list | `testdata/contracts/firecracker-routes.golden.json` | `contractgen`'s serialisation of the pinned swagger routes | `contractgen --mode check`, `tests/contract_golden.rs`, `check_structure.py` and `janitor_scan.py` (route coverage) |
| Surface stub matrix | `docs/generated/firecracker-api-surface-stub-matrix.json` | Per-route semantics (`Any`, `PreBoot`, `PostBoot`, `PreBootRuntime`, stored on disk as `Any`, `PB`, `PO`, `PB/RT`) plus a stub status: the `501 NotImplemented` response a route would get if it had no handler. Every route has one today, so no stub is served | `vesperd` at startup (drives `validate_state_guard`), `baselinectl`, `tests/api_contract.rs`, `validates_repo_generated_matrix` |
| Behavior matrix | `docs/generated/firecracker-api-behavior-matrix.json` | Per-route expected status and error cases with upstream evidence | `baselinectl`, `validates_repo_generated_behavior_matrix` |
| Behavior capture registry | `docs/specs/firecracker-api-behavior-captures.yaml` | Upstream evidence that feeds the behavior matrix | `baselinectl` |
| Baseline capture registry | `docs/specs/firecracker-api-baseline-captures.yaml` | Empty placeholder (`captures: []`) kept for a code path that `route_uses_matrix_backed_placeholder` currently disables (it always returns `false`); generation requires it to stay empty ([src/README.md](src/README.md)) | `baselinectl` |
| Behavior replay | `docs/specs/firecracker-api-behavior-replay.yaml`, `docs/generated/backend-a-behavior-replay.json` | The request script of each behaviour-matrix case, and the published result of replaying them on Backend A | `tests/api_replay.rs` (`make behavior-replay-check`), `systemvmctl control replay-suite` |
| Compat registry | `docs/specs/compat-exceptions.yaml` | Allowed behaviour deviations before GA | `compatexctl`, `tests/upstream_compare.rs`, the parity-baseline scripts |
| Upstream-suite classes and artifact digests | `docs/specs/upstream-suite-classes.yaml`, `docs/specs/upstream-suite-artifacts.sha256` | How each upstream test's result is judged, and the pinned artifacts of the run | `baselinectl --mode upstream-compare`, `scripts/systemvm/upstream-suite/` |
| Backend A captures | `docs/specs/backend-a-parity-baseline.json`, `docs/specs/ctr-conformance-baseline.json` | Committed results of `make systemvm-parity-baseline` and `make ctr-conformance` | `parity-baseline.yml`, `ctr-conformance.yml` (`make parity-baseline-check`, `make ctr-conformance-check`) |
| System VM packages lock | `docs/specs/systemvm-packages.lock.yaml` | Pinned guest packages and, from `systemvm/archives.yaml`, binary archives | `systemvmctl package-list`, `archive-list` and `verify-packages`, `scripts/systemvm/fetch-packages.sh`, `systemvm-image.yml` |
| System VM image lock | `docs/specs/systemvm-image.lock.yaml` | Pinned upstream boot image: archive URL, SHA-256 of archive, kernel and initramfs, expected `image_id` | `systemvmctl lock-env` and `verify-image` (`src/systemvm.rs`), `scripts/systemvm/fetch-image.sh`, `validates_repo_image_lock` unit test, `systemvm-image.yml` |
| Parity metadata | `artifacts/parity-metadata.json` (not committed) | Backend, host and baseline revision stamp for a parity claim | `baselinectl --mode validate` |

### One verdict per replay case

[The replay judge](src/api_replay.rs) checks the responses from either backend. Missing responses or a case
without an HTTP step give `BackendError`. For a complete case, the judge checks setup requests before
comparing the final status and body with the behaviour matrix. A match applies only to that case.

```mermaid
---
config:
  sequence: {mirrorActors: false, actorMargin: 36, messageMargin: 32}
  themeVariables:
    actorBkg: "#F7F9FC"
    actorBorder: "#616E88"
    actorTextColor: "#2E3440"
    actorLineColor: "#707F98"
    signalColor: "#707F98"
    labelBoxBkgColor: "#E5E9F0"
    labelBoxBorderColor: "#616E88"
    labelTextColor: "#2E3440"
    activationBkgColor: "#DCE6F2"
    activationBorderColor: "#5E81AC"
---
sequenceDiagram
  accTitle: A verdict for one complete replay case
  accDescr: The runner collects all responses from one backend. The judge checks setup replies before comparing the last response to the expected behaviour. A setup error prevents comparison.
  participant B as Backend
  participant R as Replay runner
  participant Judge as Case judge
  R->>B: Run case steps
  B-->>R: Step responses
  R->>+Judge: Case, steps, responses
  alt Setup failed
    Judge-->>R: SetupFailed
  else Check final reply
    Judge-->>R: Match or Mismatch
  end
  deactivate Judge
```

## Deployment topology

**Verified.** Two deployments run, both on a developer's Mac and neither packaged: the model dev loop
(`make dev-up`) and the System VM path (`make systemvm-up`, `make docker-up`, `vesperd --backend systemvm`).
`make dev-up` builds
`vesperd` and `vesper-proxy`, starts `vesperd` on `run/vesperd.sock` and `vesper-proxy` on `run/docker.sock` with
its upstream set to `vesperd`'s socket, so `run/docker.sock` is a second path to the API. The dev loop always passes
`--entitlements-file packaging/macos/vesperd.entitlements`, so the plist must exist, and signs both binaries.
`vesper-proxy` makes its listener owner-only by default (`--listen-mode`), enforces `--max-connections` (default 256),
`--handshake-timeout-seconds` (default 5), `--entitlements-file` when given, and its Seatbelt profile (ADR 0012), logs
errors via `tracing`, and stops on Ctrl-C or SIGTERM ([docs/reference/scripts-and-make-targets.md](docs/reference/scripts-and-make-targets.md)).
Entitlement plists and a `launchd` service template (`com.vesper.systemvm.plist`) live in `packaging/macos/`, and a
pre-release Homebrew formula lives in `packaging/homebrew/vesper.rb` (`TD-046`, `TD-121`). The System VM path is
`make systemvm-fetch` (pinned Alpine ISO, verified), `make systemvm-launch-config`, `make vmlauncher-build`
(ad-hoc signed Swift helper; `make systemvm-prepare` runs all of these plus `make systemvm-overlay`, which packs
into the initramfs the guest overlay, the pinned packages (among them `socat`, `containerd`, Docker, `runc`,
`qemu-x86_64`), the Firecracker and jailer archives, the ten Go binaries of `shim/` (so it needs a Go toolchain),
the digest-checked `unfsd` and a copy of the baseline lock) and
`make systemvm-boot-smoke`, which boots the VM N times, logs in on the console,
obtains a DHCP lease from the NAT and pings the gateway, powers the guest off, and checks each boot against the 5 s
threshold. `make systemvm-up` keeps the VM running with the owner-only bridge socket `run/systemvm/vsock/3.sock`
served by the launcher; `systemvmctl control` reaches the supervised guest agent through it (handshake, keepalive,
reconnect and 2 MiB echo proven by `make systemvm-control-suite`); `make systemvm-down` powers the guest off.
`containerd` and `dockerd` run under `supervise-daemon` inside the guest (cgroup v2, `eth0` by DHCP) and
`make systemvm-services-suite` proves they recover from SIGKILL. In a normal boot dockerd runs with a user-namespace
remap, the `vesper-authz` authorisation plugin and `vesper` (`containerd-shim-vesper-v2`) as its default runtime (`D-140`, with `vesper-runc` available via `--runtime vesper-runc` or `vesper start --default-runtime vesper-runc`), so no container is root on
the System VM (ADR 0010, `make systemvm-confine-suite`); `make docker-up` refuses to serve when the System VM's
container mode is not the launch config's. `make docker-up` starts `vesper-proxy` on the
owner-only `run/vesper/docker.sock` with `vsock://3:2375` as upstream, reached through the bridge and the guest's
Docker relay, so the macOS Docker CLI talks to Docker 28 in the VM; `make docker-smoke` runs a trivial container
built offline from the pinned ISO. That is design-v0's Phase 1 exit criterion, met on developer hardware.
`systemvmctl backend-select` decides between Backend A (nested virtualization on macOS 15+ with an M3 or later;
the guest then has `/dev/kvm`) and the unimplemented Backend B fallback, with diagnostics; the lock's
`boot.nested_virtualization: auto` drives the launcher. Backend A itself runs: `make systemvm-microvm-suite`
launches a stock Firecracker v1.16.0 microVM under the jailer (uid 10000, pivot-root jail, cgroup, seccomp) inside
the System VM in about 1.5 s and proves stop, SIGKILL cleanup and guest power-off; `make systemvm-rootfs-suite`
converts an image from the guest's Docker into a reproducible ext4 rootfs with embedded provenance and boots a
microVM from it; `make systemvm-workload-suite` runs concurrent container-style workloads one per jailed microVM
with private rootfs copies; `make systemvm-parity-baseline` runs 19 Firecracker API conformance checks and two
comparable performance runs against the stock release binary and publishes the capture that CI validates.
`make systemvm-upstream-suite` runs the upstream pytest suite on the System VM, unmodified, in about 80 minutes
(GH #172); it has no Linux pass set to be compared with yet, so CE-0001 stays open. `shim/` (Go, ADR 0004) is the containerd runtime v2 shim:
`ctr run --runtime io.containerd.vesper.v2` boots a jailed microVM from the container rootfs and maps exit code,
output, kill and delete (`make systemvm-shim-suite`); root drives are built block-first once per image layer
chain and copied per task (`make systemvm-bundle-suite`); tasks survive a containerd restart and a dead shim
leaves no microVM (`make systemvm-restart-suite`); exec, terminals with resize, stdin and signals go through
sessions over private vsock ports (ADR 0006, `make systemvm-exec-suite`), `Pause` and `Resume` freeze and thaw the workload with
`runc pause` in the guest (D-090), and `Checkpoint` and `Update` are refused (D-114); a microVM is sized from its task's limits (`make systemvm-microvm-size-suite`). From macOS,
`make docker-conformance` proves the Docker CLI (run, exec, ps, stop, rm, images, pull) through `vesper-proxy`
with dockerd's errors intact and no bypass of the ingress, and `make ports-suite` proves `-p` ports on
localhost through the bridge and the guest port relay (ADR 0005). `make binds-suite` proves host directories
named in `VESPER_SHARES` reach runc containers over virtio-fs at their host paths, read-only when asked, with
ownership mapped to the sharing user, and inotify events for host edits on watched read-write shares (the
launcher's FSEvents watcher feeds the guest's `vesper-share notify` sink, GH #150; residuals in TD-038). A shim
microVM gets the same binds from its own share server over NFSv3 ([A containerd task as a
microVM](#a-containerd-task-as-a-microvm); `make systemvm-unfs-suite`, `systemvm-microvm-shares-suite`,
`systemvm-microvm-binds-suite`). `make data-disk-suite` proves that images, stopped containers and volumes survive a System VM
reboot on the persistent data disk, that only an empty disk is formatted, and that a disk with another label is
refused while Docker keeps working on tmpfs (GH #164; packages are still reinstalled on every boot, TD-025). Containers resolve names through the System VM's DNS forwarder
(`vesper-dns`, D-117), which gives them `host.docker.internal`. `make dns-suite` proves that, and dockerd's
embedded DNS, aliases and external forwarding for a compose stack driven from macOS; `make workflow-suite` covers
compose, build, `logs -f`, interactive `exec -it` and signals, and `--platform linux/amd64` now runs through `binfmt_misc` and the pinned `qemu-x86_64` in the
System VM (`make crossarch-suite`, `vesper-arch mode` for native/emulated/unsupported). A bare `ctr` shim microVM or `vesper-workload` microVM
has no workload uplink (TD-032), apart from the share network a shim microVM can be given: one tap in a namespace of its
own, with no route out (ADR 0009, GH #160, `make systemvm-sharenet-suite`). Docker containers on the default `vesper`
runtime receive a virtio-net tap wired into dockerd's bridge and user-defined networks with `tc` anti-spoof filtering
and `vesper-dns` (ADR 0011, `make systemvm-docker-microvm-suite`). A `vesperd` microVM can have taps and,
with `--network nat`, egress to public IPv4 (ADR 0008, `make systemvm-egress-suite`). Other suites that need the
System VM are listed in [docs/contribute/testing.md](docs/contribute/testing.md).

**Intended:** design-v0 describes a packaged macOS host process plus a Linux System VM running containerd and
Firecracker.

## Invariants

Rules that must always hold. "Verify with" is the command or test that checks the rule; "See" is where the rule lives.
Rows marked Verified without a mechanical check are tracked in the
[tech-debt tracker](docs/exec-plans/tech-debt-tracker.md); Intended and Proposed rows are tracked by the linked design
or parity documents.

| # | Invariant | Status | Enforced by | Verify with | See |
|---|---|---|---|---|---|
| 1a | `vesperd` is the only binary that serves the control-plane API. The other listeners on macOS are `vesper-proxy`'s socket, which only relays bytes (plus the vsock `CONNECT` preface); the launcher's owner-only bridge socket; and, with `--publish-ports`, loopback TCP and UDP listeners for containers' published ports (ports `< 1024` bind `0.0.0.0` because macOS requires privilege for loopback `< 1024`, and close or drop any non-loopback peer, `D-126`), for which the proxy also reads the Docker API | Verified | `tests/listeners.rs` (TD-008): only `src/bin/vesperd.rs` serves the API router, and every listener outside test code is on its list with a reason; a new one fails the test | `cargo test --test listeners` | [src/bin/vesperd.rs](src/bin/vesperd.rs), [src/proxy.rs](src/proxy.rs) |
| 1b | Raw Firecracker and containerd sockets stay private to the System VM | Partly verified | The guest listens on vsock 1024 (agent), 2375 (Docker relay), 2400 (port relay) and 2401 (share notification sink), none of which is a raw Firecracker or containerd socket; the agent on 1024 does reach jailed Firecracker API sockets through `FCPARITY api` and `FCAPI`, and starts `vesperd` microVMs with `LAUNCHAPI` (ADR 0007 slice 3), so 1024 is a control surface that the bridge allow-list (1024, 2375, 2400, 2401; TD-027) keeps reachable; each guest listener turns away a peer that is not the Mac, and no process in the System VM can connect to its own vsock listeners; `make docker-smoke` enumerates host sockets and expects a refused `CONNECT`, and `make docker-conformance` proves the allow-list | `make systemvm-up && make docker-up && make docker-smoke` (steps `no_raw_host_sockets`, `raw_guest_port_denied`); `make docker-conformance` (steps `bridge_allow_list_enforced`, `no_containerd_relay`) | [design-v0](docs/specs/design-v0.md#security-model), [docs/security/security-model.md](docs/security/security-model.md) |
| 2 | Intra-crate single-path references in the 67 `RULES` files follow the layer table | Verified | `RULES` in `check_structure.py`, run by `harness-structure.yml` on `src/**` changes; a new module needs a `RULES` row (TD-018) | `python3 scripts/harness/check_structure.py --root .` | [scripts/harness/check_structure.py](scripts/harness/check_structure.py) |
| 3 | On the model backend, every error response is an `ErrorEnvelope` with the pinned baseline revision (including `413` body-limit, `400` body-read, and `500` `spawn_blocking` `JoinError` paths, `TD-019`/`TD-024`); on the System VM backend (ADR 0007 slice 4; `tests/vesperd_systemvm.rs`, `make systemvm-vesperd-suite` step `firecracker_error_byte_for_byte`) HTTP errors are Firecracker's own, `vesperd`'s own failures are refused or closed connections, and its startup and command-line errors are deterministic | Verified | `AppState::new_with_matrix` rejects a blank revision; `tests/api_contract.rs` and `src/api/tests/envelopes.rs` assert envelopes; `rust-tests.yml` runs `cargo test` for every `src/**` change | `make contract-test` | [tests/api_contract.rs](tests/api_contract.rs) |
| 4 | The golden route list equals `contractgen`'s serialisation of the pinned swagger | Verified | `contractgen --mode check` and `tests/contract_golden.rs` in `contract-tests.yml`; `tests/**` changes are covered by `rust-tests.yml` | `make contract-check` | [tests/contract_golden.rs](tests/contract_golden.rs) |
| 5 | Generated surface stub and behavior matrices are complete and fresh | Verified | `baselinectl --mode validate-api-matrix` and `validate-api-behavior-matrix` in `rust-tests.yml`; the `validates_repo_generated_*` unit tests also fail under `cargo test` | `make surface-matrix-check`, `make behavior-matrix-check` | [docs/contribute/baseline-governance.md](docs/contribute/baseline-governance.md) |
| 6 | Compat exceptions carry required fields, and none is open past expiry | Verified | On change only: `compatexctl` in `compat-exceptions.yml` when the registry or its code changes; no scheduled run (TD-016) | `cargo run --bin compatexctl -- --registry docs/specs/compat-exceptions.yaml` | [docs/contribute/compat-exceptions.md](docs/contribute/compat-exceptions.md) |
| 7 | Inputs are parsed into typed structs once where they enter the crate (request bodies, registries, lock file, proxy targets, launch config); internal code never re-probes raw JSON or YAML. Exceptions: the MMDS data store is schemaless JSON by contract and is handled as `serde_json::Value`; `spec` probes the swagger as untyped `serde_yaml::Value` at load ([src/README.md](src/README.md)) | Verified | Per module: unit tests in each module; no cross-cutting lint (TD-008) | `cargo test --lib` | [src/README.md](src/README.md), [core beliefs](docs/design-docs/core-beliefs.md) |
| 8 | Library modules stay under their error budgets; warn budgets are advisory (two files currently exceed 800 lines: `src/control/suites/snapshot.rs` at 854 and `src/ports.rs` at 835) | Verified | Budgets in `check_structure.py` for the files with a `RULES` row (`src/api.rs` warn 2500 / error 3200; others warn 800 / error 1200) and `janitor_scan.py` (top-level `src/*.rs` only, no 800 tier: `api.rs` over 2500 warns, any other file over 1200 errors) | `python3 scripts/harness/check_structure.py --root .` | [Hotspots](#hotspots-and-decomposition-queue) |
| 9 | On macOS `vesperd`, `vesper-proxy` and `vesper-vmlauncher` apply their seatbelt profile before any thread starts (the launcher: before the VM is built) and refuse to start if it cannot be applied or its self-check fails; only `--no-sandbox` skips it, with a warning (ADR 0012) | Verified | `src/sandbox.rs`; `tests/vesperd_sandbox.rs`, `tests/proxy_sandbox.rs` and `scripts/macos/launcher-sandbox-probe.sh` on macOS CI (`systemvm-image.yml`), which also checks each hardened-runtime signature; `make validate-entitlements` checks each plist's exact key set | `cargo test --test vesperd_sandbox --test proxy_sandbox` | [ADR 0012](docs/design-docs/adr/0012-sandbox-and-signing.md), [src/sandbox.rs](src/sandbox.rs) |
| 10 | Having a dispatch arm in `src/api.rs`, or answering `501`, does not count as parity with upstream Firecracker at the pinned revision | Verified | `tests/route_parity.rs` (TD-003): every pinned route has behaviour cases captured in the repository, which `tests/api_replay.rs` replays on the model and `make systemvm-replay-suite` on Backend A, and no API source answers `501`; the structure sensor counts dispatch arms and early bypasses | `cargo test --test route_parity` | [docs/specs/firecracker-feature-parity.md](docs/specs/firecracker-feature-parity.md), TD-003 |
| 11 | No container is root on the System VM: dockerd remaps users, and the authorisation plugin refuses the Docker API requests that would undo it | Verified | `vesper-authz` (allow-list), `userns-remap`, `vesper-containers prepare`; `go test ./internal/authz` in `shim-tests.yml` | `make systemvm-confine-suite` | [ADR 0010](docs/design-docs/adr/0010-no-container-is-systemvm-root.md), [docs/security/threat-model.md](docs/security/threat-model.md) |
| 12 | A microVM's share server serves only that task's bind sources, to that microVM only, and what was bound read-only stays read-only by any name | Verified, with the limits stated in [docs/security/threat-model.md](docs/security/threat-model.md) | The sandbox of `vesper-unfs run`, the share network's rules, the server's list of read-only objects and anchors (unfs3 patch 0006) | `make systemvm-unfs-suite`, `make systemvm-microvm-binds-suite` | [ADR 0009](docs/design-docs/adr/0009-shares-into-microvms-over-nfs.md) |
| 13 | A `vesperd` microVM reaches nothing unless it was given taps, and with `--network nat` it reaches public IPv4 and DNS only | Verified | The network namespace and rules that `vesper-vesperd` makes for each microVM | `make systemvm-egress-suite` | [ADR 0008](docs/design-docs/adr/0008-vesperd-microvm-egress.md) |

## Known limits

**Verified.** Limits recorded in the per-directory contracts that a reader of this map should know:

- On the model backend, `AppState` holds 17 independent `std::sync::RwLock` fields, so concurrent HTTP requests are not serialised across fields; callers and formal models treat model-backend requests as sequential.
- `vesper-proxy` caps concurrent connections (`--max-connections`, default 256) and handshake duration (`--handshake-timeout-seconds`, default 5), validates `--entitlements-file` when given, and logs errors via `tracing::warn!`; it does not impose a per-stream byte or idle-connection cap on long-lived Docker streams (`logs -f`, `events`, `attach`). Published ports (TCP and UDP) serve loopback peers only; a port below 1024 listens on all addresses, because macOS
  refuses it on a loopback address without privilege, and closes or drops every other peer (D-126). Details in
  [docs/internals/control-plane.md](docs/internals/control-plane.md) and [docs/reference/cli.md](docs/reference/cli.md).
- `make dev-up` has no idempotency guard and does not wait for `vesperd`'s socket before starting the proxy
  ([docs/reference/scripts-and-make-targets.md](docs/reference/scripts-and-make-targets.md)).
- `vesper-vmlauncher` is ad-hoc signed (runs only on the building machine); the guest probe is console-scripted
  (password-less root login on the live ISO). The control channel is a shell line protocol over `socat`, not a
  typed RPC (TD-026), and its bridge socket is host-visible and owner-only, and connects only to the guest vsock ports in `bridge_allowed_ports` (TD-027, resolved).
  GitHub's macOS runners cannot boot the System VM, so every suite that needs it runs on developer hardware only
  (TD-005).
- The shim refuses `Checkpoint` and `Update` (D-114); exec ports are reclaimed on `Delete` (`RELEASE`, `TD-041` resolved), allowing up to 16,125 concurrent open execs per task. A `vesperd` microVM cannot be reattached: it stops when its `vesperd` process
  or the System VM restarts (TD-057).
- A shim microVM reaches at most 40 directories below a bind's root and no path longer than 1,024 bytes (TD-067). A
  directory bind stays with the directory that was bound when macOS replaces it, as on Docker on Linux, and gives
  "Stale file handle" after its share server started again (D-062, [reliability.md](docs/operate/reliability.md)).
- On the model backend error bodies carry four fields that Firecracker does not send (CE-0006, closed:
  the model is no longer the default, D-063); on the System VM
  backend every path in an API request names a file in the microVM's jail (CE-0009).

## Guardrails for future work

**Proposed** policy, drawn from [core beliefs](docs/design-docs/core-beliefs.md); the TD-002 reference is Verified.

- Add new parity behavior only with matching tests or runtime evidence.
- Prefer small, testable repo-local abstractions over opaque helper libraries.
- When a rule is repeated in review, promote it into a doc, a template, a script, or a workflow.
- Tracker automation (GitHub Actions that move issues) must never become a source of truth. The retired promotion
  workflows are TD-002; the protocol is in [harness-engineering.md](docs/contribute/harness-engineering.md).

## Hotspots and decomposition queue

**Verified.** As counted by `check_structure.py` on 2026-12-11, `src/api.rs` is 2043 lines, under its 2500-line
warning budget (it was 3073 before TD-001). Eight route families and the error surface are in `src/api/`: `actions`,
`machine_config`, `boot_source` and `logger_metrics` (the WOR-105 slice), `pmem`, and, since TD-001, `vm_config`,
`balloon`, `mmds` and `errors`. Still in `src/api.rs`: drives, network interfaces, memory hotplug, snapshots and
the serial, entropy and vsock devices, with the types they share; move one of them when the file nears the budget
again. Two library files currently exceed the advisory 800-line warning budget (both remain well under the 1200-line
error budget): `src/control/suites/snapshot.rs` (854 lines) and `src/ports.rs` (835 lines). Each extraction must preserve behavior, and
must leave the `("METHOD", "/path") =>` dispatch arms in `src/api.rs`, because both route-coverage sensors scan
only that file (TD-003). The handler tests are under `src/api/tests/`, one file for each route family, with the
shared helpers in `mod.rs` (TD-015).

## See also

- [Core beliefs](docs/design-docs/core-beliefs.md): the principles behind these rules.
- [Reliability](docs/operate/reliability.md) and [Security](docs/security/security-model.md): cross-cutting requirements.
- [Quality score](docs/contribute/quality-score.md): how well the code currently follows this architecture.
- [Harness engineering](docs/contribute/harness-engineering.md): how the boundaries are kept honest in practice.
- [design-v0](docs/specs/design-v0.md), [parity matrix](docs/specs/firecracker-feature-parity.md),
  [ADRs](docs/design-docs/adr/index.md): the normative design and decision records.
