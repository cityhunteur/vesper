---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-21
page_type: reference
audience: operators
---

# CLI reference

Vesper builds seven `clap`-based Rust binaries from `src/bin/*.rs` (`cargo build --bins`). Every binary prints errors to stderr and exits `1` on runtime failure (`2` on argument validation errors where noted).

## `vesper`

User-facing lifecycle CLI on macOS (`src/bin/vesper.rs`, `TD-046`, `D-137`). Binds no sockets and requires no entitlements.

Global flags: `--root PATH` (repository or installation root, default `$VESPER_ROOT` or current directory), `--version`, `--help`.

| Subcommand | Flags | Behaviour |
|---|---|---|
| `init` | `--from-bundle PATH`, `--force` | Prepares and verifies the pinned System VM image and overlay (fetches upstream artifacts or imports a local directory or tarball), writing `build/systemvm/image-manifest.json` |
| `start` | `--cpus N`, `--memory-mib N`, `--share PATH[:ro][:nowatch]` (repeatable), `--builder`, `--no-context`, `--context-name NAME` (default `vesper`), `--default-runtime vesper\|vesper-runc` (`VESPER_DEFAULT_RUNTIME`) | Generates launch config, boots the System VM, starts `vesper-proxy`, configures and selects the Docker context, and optionally starts `vesper-buildkit` |
| `stop` | `--restore-context`, `--context-name NAME` | Stops `vesper-proxy` and powers off the System VM cleanly while preserving the data disk |
| `status` | `--json` | Reports System VM and proxy PIDs, Docker socket, active Docker context, published ports, guest `HEALTH`, warm-pool status, and builder status |
| `doctor` | `--json` | Checks macOS arm64 platform, `vesper-vmlauncher --host-capabilities`, image lock verification, entitlement plist file presence, Docker CLI/plugins, data disk, and live guest health |
| `context` | `--name NAME`, `--select`, `--remove` | Creates, selects, or removes the Docker CLI context pointing at Vesper's Docker socket |
| `install` | `--plist-dir PATH`, `--log-dir PATH`, `--label LABEL`, `--no-load` | Writes, lints (`plutil -lint`), and loads a macOS `launchd` `LaunchAgent` plist for `vesper start --no-context` |
| `uninstall` | `--plist-dir PATH`, `--label LABEL`, `--no-unload`, `--keep-context`, `--context-name NAME`, `--purge-data` | Unloads and removes the `LaunchAgent` plist, stops running daemons, removes the Docker context unless kept, and optionally deletes `run/` and `build/systemvm/` |

## `vesperd`

Single external Firecracker-compatible API endpoint (`src/bin/vesperd.rs`, `ADR 0007`, `ADR 0012`). Applies its macOS Seatbelt profile before listening unless `--no-sandbox` is passed.

### Server flags

| Flag | Default | Backend | Purpose |
|---|---|---|---|
| `--backend model\|systemvm` | `systemvm` (`D-063`) | both | `systemvm` relays HTTP bytes to a jailed Firecracker; `model` answers from the in-memory state machine |
| `--socket PATH` | `$XDG_RUNTIME_DIR/vesper/vesperd.sock` (fallback `$TMPDIR/vesper`, `$HOME/.vesper/run`) | both | Owner-only (`0600`) Unix API socket |
| `--id ID` | required on `systemvm` | `systemvm` | MicroVM ID (`1..=64` ASCII letters, digits, hyphens) |
| `--memory-max BYTES` | agent default (640 MiB) | `systemvm` | MicroVM cgroup `memory.max` ceiling |
| `--stage SRC:DEST` | none (repeatable, max 16) | `systemvm` | Stage `share:/PATH` or `store:NAME` into jail before Firecracker starts (`store:*.mem` and `store:*.vmstate` hard-linked read-only, `CE-0008`) |
| `--tap NAME[:ADDR/PREFIX]` | none (repeatable, max 8) | `systemvm` | Create jailed tap device owned by `vesperd-jail` (`CE-0010`, `ADR 0008`) |
| `--network none\|nat` | `none` | `systemvm` | `none` (taps without uplink) or `nat` (public IPv4 + DNS through tap gateway, `ADR 0008`) |
| `--launch-config PATH` | `build/systemvm/launch-config.json` | `systemvm`, `stage`, `store` | Launch config naming `vsock_bridge_path` and `agent_port` (global) |
| `--bridge PATH` | from launch config | `systemvm`, `stage`, `store` | Override bridge socket path (`<cid>.sock`, global) |
| `--agent-port N` | from launch config, else `1024` | `systemvm`, `stage`, `store` | Override guest agent vsock port (global) |
| `--baseline-lock PATH` | `docs/specs/design-v0.baselines.lock.yaml` | `model` | Pinned Firecracker revision lock |
| `--swagger PATH` | `third_party/firecracker/firecracker.yaml` | both | Vendored OpenAPI spec (`info.version` checked against `READY` on `systemvm`) |
| `--surface-stub-matrix PATH` | `docs/generated/firecracker-api-surface-stub-matrix.json` | `model` | Route semantics and stub matrix |
| `--entitlements-file PATH` | none | both | Optional plist validated before startup |
| `--host-root DIR` | cwd + macOS `confstr` user temp dir (repeatable) | `model` | Host directories allowed for model backing-file opens (`CE-0013`) |
| `--no-sandbox` | off | both | Disable Seatbelt profile for diagnosis (emits startup warning, global) |

### Subcommands (`stage` and `store`)

- `vesperd stage [--id ID] SRC DEST`: copies `share:/PATH`, `store:NAME`, or `jail:/PATH` to `/PATH` in a live jail or `store:NAME`. Never links, never overwrites. Exit `0` staged, `1` refused/failed in System VM, `2` bad argument (before connecting or guest exit `2`).
- `vesperd store list`: prints `STORE NAME bytes=N links=L` and `FREE avail=N reserve=N store=N quota=N`.
- `vesperd store rm NAME`: removes a store file (microVMs that already hard-linked it keep their link).

Relay bounds on `--backend systemvm` (`CE-0007`): dial/handshake 5 s, `READY` 30 s (+120 s with `--stage`), idle timeout 120 s, per-request ceiling 120 s, max 16 connections, max line 1 KiB, read buffer 8 KiB.

## `vesper-proxy`

Host Unix socket forwarder and Docker port publisher (`src/bin/vesper-proxy.rs`).

| Flag | Default | Purpose |
|---|---|---|
| `--listen PATH` | `/tmp/vesper/docker.sock` | Local Unix socket path |
| `--upstream URI` | `vsock://3:2375` | Upstream `unix://`, `tcp://`, or `vsock://<cid>:<port>` |
| `--vsock-socket-dir DIR` | `/tmp/vesper/vsock` | Directory holding `<cid>.sock` bridge sockets |
| `--dial-timeout-seconds N` | `5` | Upstream connect timeout (clamped `>= 1`) |
| `--handshake-timeout-seconds N` | `5` | Timeout for upstream/bridge handshake before relay starts |
| `--max-connections N` | `256` | Maximum concurrent proxied connections |
| `--listen-mode OCTAL` | `600` | Socket permission mode (non-octal exits `2`) |
| `--validate-upstream` | off | Fail before binding if unix/vsock upstream socket is absent |
| `--entitlements-file PATH` | none | Optional plist validated before startup (`ADR 0012`) |
| `--no-sandbox` | off | Disable Seatbelt profile for diagnosis (emits startup warning) |
| `--publish-ports` | off | Run macOS loopback TCP/UDP port publisher (accepts `vsock://` or `unix://` upstream, else exits `2`) |
| `--relay-port N` | `2400` | Guest port-relay vsock port |
| `--ports-status PATH` | `run/vesper/ports.json` | Published-port status JSON path |

## `systemvmctl`

System VM image, launch-config, capability, and guest-control tool (`src/bin/systemvmctl.rs`). Performs no network access.

| Subcommand | Purpose |
|---|---|
| `build` | Write `image-manifest.json` from explicit `--kernel`, `--rootfs`, `--initrd`, `--boot-media` |
| `launch-config` | Write `launch-config.json` from `--from-lock` (default lock) or explicit paths; accepts `--share`, `--data-disk`, `--cpus`, `--memory-mib`, `--nested` |
| `lock-env` | Emit `VESPER_IMAGE_*` shell variables from `docs/specs/systemvm-image.lock.yaml` |
| `package-list`, `archive-list`, `verify-packages` | List and verify pinned Alpine APKs and release archives from `docs/specs/systemvm-packages.lock.yaml` |
| `verify-image` | Verify unpacked kernel, initrd, boot media, `expected_image_id`, and optional `--require-overlay` |
| `backend-select` | Probe `vesper-vmlauncher --host-capabilities` and select Backend A or B under `auto\|require\|off` |
| `boot-smoke` | Run repeated boot checks enforcing `--max-boot-ms` and writing `boot-report.json` |
| `control` | Connect to `vesper-agent` (`handshake`, `ping`, `version`, `health`, `hostfree`, `echo`, `keepalive`, `shutdown`, `kill`, `logs`, `log-pipes`, `microvm`, `rootfs`, `workload`, `fcparity`, `ctr`, `share`, `data`, `arch`, `containers`, `vesperd`, `suite`, and all `*-suite` actions) |

## Governance tools (`baselinectl`, `compatexctl`, `contractgen`)

| Binary | Key flags and modes | Purpose |
|---|---|---|
| `baselinectl` | `--mode generate\|validate\|generate-api-matrix\|validate-api-matrix\|generate-api-behavior-matrix\|validate-api-behavior-matrix\|upstream-pins\|upstream-compare` | Validates parity metadata against `design-v0.baselines.lock.yaml`, generates/checks matrices under `docs/generated/`, and compares upstream Firecracker suite runs against `docs/specs/upstream-suite-classes.yaml` |
| `compatexctl` | `--registry PATH`, `--today YYYY-MM-DD`, `--require-zero-open` | Validates `docs/specs/compat-exceptions.yaml` schema, dates, and expiry policy |
| `contractgen` | `--mode generate\|check`, `--swagger PATH`, `--out PATH` | Generates or byte-compares `testdata/contracts/firecracker-routes.golden.json` against the pinned swagger |
