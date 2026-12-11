---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: reference
audience: operators
---

# Files, sockets, and ports

Authoritative map of host paths, System VM paths, vsock ports separated by boundary, and runtime environment variables.

## Host paths (macOS)

| Path | Owner / mode | Purpose |
|---|---|---|
| `build/systemvm/` | build user | Unpacked kernel, initramfs (`initramfs-vesper`), boot media ISO, `image-manifest.json`, `launch-config.json`, `cache/{apks,archives}` |
| `build/vmlauncher/vesper-vmlauncher` | build user | Ad-hoc signed Swift `Virtualization.framework` launcher |
| `build/shim/` | build user | Ten cross-compiled static Linux arm64 binaries (`containerd-shim-vesper-v2`, `vesper-authz`, `vesper-console`, `vesper-dns`, `vesper-docker-ro`, `vesper-runc`, `vesper-stream-relay`, `vesper-udp-relay`, `vesper-unfs`, `vesper-warm`) |
| `run/systemvm/data.img` | `0600` | Sparse persistent ext4 data disk image (default apparent size 64 GiB) |
| `run/systemvm/vsock/3.sock` | `0600` | Launcher vsock bridge socket (accepts `CONNECT <port>\n` for allowlisted ports only) |
| `run/systemvm/vmlauncher.{pid,log}`, `console.log` | user | Launcher PID, JSON status lines, and System VM serial console log |
| `run/vesper/docker.sock` | `0600` | Host Docker ingress Unix socket served by `vesper-proxy` |
| `run/vesper/ports.json` | user | Active loopback published-port mapping JSON |
| `run/vesperd.sock` (or `$XDG_RUNTIME_DIR/vesper/vesperd.sock`) | `0600` in `0700` dir | Public Firecracker-compatible API Unix socket (`vesperd`) |

## System VM paths (Linux guest)

| Path | Mode / owner | Persistence | Purpose |
|---|---|---|---|
| `/var/lib/vesper-data` | ext4 mount (`noatime`) | Persistent (`data.img`) | Mount point of the persistent data disk |
| `/var/lib/docker`, `/var/lib/containerd` | bind-mounted from data disk | Persistent | Docker (remapped `100000.100000` in mapped boots) and containerd stores |
| `/var/lib/vesper/{rootfs,rootfs-cache,workloads}` | `0700` root | Persistent | Ext4 rootfs cache and standalone microVM workloads |
| `/var/lib/vesper/state` | `0711` root | Persistent | `containers-mode`, `microvm/` drives/volumes/jails, `vesperd/{jailer,store}` |
| `/run/vesper/{microvm,mem,ctr,vesperd}` | `0700` root | Ephemeral (`tmpfs`) | Runtime records, `vesper-memadmit` ledger, netns binds, `vesperd` leases, warm-pool cgroup maps |
| `/run/vesper/docker-ro.sock` | `0666` (`uid 10040`) | Ephemeral | Filtered read-only Docker API socket for containers binding `/var/run/docker.sock` |
| `/run/docker/plugins/vesper-authz.sock` | `0700` dir | Ephemeral | `dockerd` authorisation plugin socket |
| `/srv/jailer/firecracker/<id>/root` | `0700` root / `10000` | Ephemeral (`tmpfs`) | Shim microVM Firecracker jails (Docker microVM jails live on the data disk) |
| `/sys/fs/cgroup/vesper-vms` | cgroup v2 | Ephemeral | Shared parent cgroup capping `firecracker/` (shim) and `vesperd/` microVMs |
| `/var/log/{containerd,docker,vesper-authz}.log`, `/var/log/vesperd/` | `0600` root | Ephemeral | Daemon and microVM console logs (bounded at 1 MiB + `.1` rotation) |

## Vsock ports by boundary

Vsock ports exist on two separate virtualisation boundaries and must not be conflated:

### System VM bridge ports (macOS host to System VM, allowlisted in `bridge_allowed_ports`)

| Port | Listener in System VM | Host peer check | Purpose |
|---|---|---|---|
| `1024` | `vesper-agent` | CID `2` only (`vsock_host_only`) | Control protocol, `LAUNCHAPI` leases, `FCAPI` relays, guest tool dispatch |
| `2375` | `vesper-docker-relay` | CID `2` only | Host `vesper-proxy` relay to `/var/run/docker.sock` |
| `2400` | `vesper-port-relay` | CID `2` only | Host published-port TCP (`PORT <n>`) and UDP (`UDP <n>`) relay to `127.0.0.1:<n>` |
| `2401` | `vesper-share-notify` | CID `2` only | Launcher FSEvents host-edit notifications to `vesper-share notify` |

### MicroVM guest ports (System VM shim to nested Firecracker microVM via jail `v.sock`)

| Port | Listener inside microVM | Enabling condition | Purpose |
|---|---|---|---|
| `1025` | `vesper-console serve` (or legacy `vesper-guest-session`) | Every shim/Docker microVM | Guest lifecycle control (`MOUNT_ROOT`, `CONFIGURE`, `RUN`, `EXEC`, `SIGNAL`, `RESIZE`, `PAUSE`, `RESUME`, `RELEASE`) |
| `1026` | `vesper-console shares replay` | MicroVMs with host shares (`--share-net`) | Host file-edit replay fanout and single-file rebind notifications from `vesper-unfs fanout` |
| `1028`, `1029`, `1030` | Guest init stdio relays | Every shim/Docker microVM | Init stdin, stdout, and stderr streams; exec sessions allocate 4-port blocks from `1032` onwards |
| `1040` | System VM `dockersock/relay` (dialled by guest `vesper-microvm-init`) | MicroVMs with `--docker-api` (`vesper_dockerapi=1`) | Conditional relay from guest `/run/vesper/docker-api.sock` to System VM `/run/vesper/docker-ro.sock` |

## Key environment variables

| Variable | Consumed by | Purpose |
|---|---|---|
| `VESPER_ROOT` | `vesper` CLI | Default repository or installation root |
| `VESPER_LOG` | `vesperd`, `vesper-proxy` | `tracing` log filter (default `info`) |
| `VESPER_DEFAULT_RUNTIME` | `vesper start`, `generate-launch-config.sh` | Default Docker runtime (`vesper` or `vesper-runc`) |
| `VESPER_VMLAUNCHER` | `vesper`, `scripts/systemvm/` | Override path to `vesper-vmlauncher` binary |
| `DOCKER_HOST` | `docker` CLI, suites | Point Docker CLI at `unix://<repo>/run/vesper/docker.sock` when not using the `vesper` context |
| `DOCKER_SOCKET` | `scripts/systemvm/docker-up.sh` | Override host Docker ingress socket path (default `run/vesper/docker.sock`) |
| `VESPER_SHARES` | `scripts/systemvm/generate-launch-config.sh` | Space-separated `PATH[:ro][:nowatch]` host shares |
| `VESPER_SYSTEMVM_CPUS`, `VESPER_SYSTEMVM_MEMORY_MIB` | `generate-launch-config.sh` | Override System VM vCPUs (default `2`) and RAM in MiB (default `2048`) |
| `VESPER_DATA_DISK`, `VESPER_DATA_DISK_GIB` | `generate-launch-config.sh` | Override data disk path (default `run/systemvm/data.img`, or `none`) and sparse size (default `64`) |
| `VESPER_BUILDER_PRUNE` | `scripts/systemvm/builder-down.sh` | Set `1` to delete the `vesper-buildkit-state` volume on teardown |
| `BUILDX_BUILDER` | `docker buildx` | Select the `vesper` builder microVM when using `DOCKER_HOST` directly |
| `VALIDATE_ENTITLEMENTS_FORCE_PYTHON` | `scripts/ci/validate-entitlements.sh` | Set `1` to skip `plutil` and run the Python `plistlib` validator directly (required keys are enforced on every host regardless) |
