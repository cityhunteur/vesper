---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: contributors
---

# Launcher and bridge

`vesper-vmlauncher` is a thin Swift `Virtualization.framework` helper (`launcher/`, Swift Package tools 5.9, macOS 13+) that boots one System VM launch configuration (`ADR 0001`). Policy lives in Rust (`src/systemvm.rs`) and the launch config JSON; the launcher maps that JSON onto `VZVirtualMachineConfiguration`, monitors serial console output, runs optional console probes, serves the owner-only vsock bridge socket, and streams host share change notifications.

## Source layout and CLI

`launcher/Sources/vesper-vmlauncher/` contains `main.swift` (VM lifecycle, console/probe driver, vsock bridge, `HOSTFREE` telemetry), `ShareWatcher.swift` (FSEvents watcher for virtio-fs shares, GH #150), and `Sandbox.swift` (macOS Seatbelt profile, `ADR 0012` slice 3).

| Mode / flag | Behaviour |
|---|---|
| `--config PATH` | Boots `LaunchConfig` (default `build/systemvm/launch-config.json`). Supports `--ready-pattern`, `--timeout-seconds` (default 60), `--keep-running`, `--skip-probe`, `--no-sandbox`. |
| `--host-capabilities` | Prints one JSON line `{api_available, nested_virtualization_supported, virtualization_supported, macos, chip, model}` and exits 0 without a VM or sandbox. |
| `--print-config` | Decodes `--config` and prints normalized JSON for contract testing (`make launcher-config-contract`, `TD-044`). |
| `--watch-dry-run DIR` | Watches `DIR` via FSEvents without starting a VM (`--watch-sink-socket PATH` sends replay lines to a test Unix socket for `make share-watch-selftest`). |
| `--sandbox-probe` | Hidden diagnostic hook (`--probe-tcp`, `--probe-unix`, `--probe-file`) exercised by `scripts/macos/launcher-sandbox-probe.sh`. |

Exit codes: `0` ready/probe succeeded and VM stopped cleanly; `1` VM start/runtime error or sandbox failure; `2` boot or probe timeout; `3` invalid arguments, config, files, or unsupported Virtualization API; `4` probe finished without `success_pattern` (or FSEvents stream failed to start in `--watch-dry-run`; in VM mode an FSEvents failure logs `share-watch-failed` and continues).

## Virtualization, devices, and sandbox

- `nested_virtualization` (`auto`, `require`, `off`) is validated strictly (any other value exits `3`); on macOS 15+ it sets `VZGenericPlatformConfiguration.isNestedVirtualizationEnabled`, and `require` exits `3` if unsupported.
- Block devices attach in deterministic order of whichever optional paths are present: `boot_media_path` (read-only), `rootfs_path` (writable, optional), `data_disk_path` (writable, cached with `.full` synchronisation so guest ext4 journals and `fsync` reach macOS storage). When `rootfs_path` is omitted, `boot_media_path` is `/dev/vda` and `data_disk_path` is `/dev/vdb` (with `rootfs_path` present, `/dev/vda`, `/dev/vdb`, `/dev/vdc`).
- `shared_directories` attach as `VZVirtioFileSystemDeviceConfiguration` (`VZSingleDirectoryShare`); missing or non-directory paths exit `3` before VM creation.
- Every VM includes one `VZVirtioSocketDeviceConfiguration` and one `VZVirtioConsoleDeviceSerialPortConfiguration` (`hvc0`, logged to `console_log_path`).
- With `--keep-running` and a data disk, the launcher sends `HOSTFREE <bytes>` to `vesper-agent` every 30 s (`TD-053`, `D-095`).
- Unless `--no-sandbox` is passed, `Sandbox.swift` creates parent directories (`0700`, refusing symlinks), applies a deny-by-default `sandbox_init` profile allowing only the configured VM files, shares, bridge socket, console log, FSEvents lookup, and Virtualization.framework file extensions, and self-checks that listing the user's home directory from `getpwuid` (or per-user temporary directory from `confstr`, explicitly ignoring `$HOME`/`$TMPDIR`) fails with `EPERM`.

## Proxy bridge convention

When `vsock_bridge_path` is set in the launch config, the launcher creates a `0600` Unix stream socket (`listen` backlog `128`, unlinking any stale file on start and removing it on stop) and enforces a concurrent connection cap of `bridgeMax = 512`. A launch config with `vsock_bridge_path` but an empty `bridge_allowed_ports` exits `3` (`TD-027`).

For each accepted client, the launcher reads one preface line of at most 64 bytes with a 10 s timeout:

```text
CONNECT <port>\n
```

- If `<port>` is not in `bridge_allowed_ports` (default `1024`, `2375`, `2400`, `2401`), the launcher logs `bridge: port <n> is not allowed` and closes the client before contacting the guest.
- Otherwise it opens `<port>` through `VZVirtioSocketDevice` and relays bytes bidirectionally on dedicated 256 KiB-stack relay threads with 64 KiB buffers, forwarding half-closes via `shutdown(SHUT_WR)` and ignoring `SIGPIPE` (`SO_NOSIGPIPE`). No reply line is sent by the bridge itself.

On the client side, `vesper-proxy` resolves `vsock://<cid>:<port>` upstreams through `<vsock_socket_dir>/<cid>.sock` (`--vsock-socket-dir`, default `/tmp/vesper/vsock`, `--upstream`, default `vsock://3:2375`, and `--dial-timeout-seconds`, default `5`) and writes the `CONNECT <port>\n` preface after connecting. `make dev-up` points the proxy at a Unix upstream and does not use the bridge.

## Host share watcher

When any `shared_directories` entry has `watch: true`, `ShareWatcher.swift` starts one FSEvents stream (50 ms latency, no-defer) over watched shares, connects to guest vsock port `2401` (`vesper-share notify`), and writes one absolute guest path per line.

- `ShareReplayFilter` ignores paths outside watched shares, skips share roots, maps deleted paths to their parent directory, resolves `realpath` back to configured `host_path`, and suppresses echoes using `(mtime_ns, size)` tracking.
- On `MustScanSubDirs` or dropped kernel events, it walks up to 50,000 entries and emits files modified within 60 s.
- Writes are non-blocking in 1,000-line batches with a 100,000-line pending queue (overridable via `VESPER_SHARE_WATCH_PENDING_LIMIT`, dropping oldest entries on overflow) so guest shutdown and `SIGTERM` never stall; `share-watch-summary` reports counters before `stopped`.

## Verification

```sh
make vmlauncher-build
make share-watch-selftest
make launcher-config-contract
```
