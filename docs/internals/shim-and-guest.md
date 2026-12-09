---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: contributors
---

# Shim and guest execution

`containerd-shim-vesper-v2` (Go, pinning containerd 2.1.5) runs each containerd or Docker `vesper` runtime task in a jailed Firecracker microVM inside the System VM (`ADR 0004`, `ADR 0006`, `ADR 0011`). The same Go module builds the System VM confinement, DNS, share, warm-pool, and guest-console binaries cross-compiled for static Linux arm64 via `make shim-build`.

## Binaries and internal packages

| Package / binary | Responsibility |
|---|---|
| `cmd/containerd-shim-vesper-v2`, `internal/manager`, `internal/task` | Task plugin (`io.containerd.vesper.v2`), lifecycle state machine (`created` to `running` to `stopped` to `deleted`), `vesper-task.json` persistence, `Stats` (VMM cgroup v2), `Pids` (namespace holder PID), `Pause`/`Resume` via guest `runc`, explicit `ErrNotImplemented` for `Checkpoint` and `Update` (`D-114`) |
| `internal/bundle` | OCI bundle validation, layer-chain drive cache keys, `GuestConfig` / `GuestProcess` (clearing host LSM labels and granting guest capabilities per `CE-0004`), guest resource sizing (`size.go`, `TD-048`, `D-051`, `D-125`), and `CheckArch` (`arch.go`) |
| `internal/backend` | Ext4 rootfs preparation (`PrepareDocker` with thin 4 GiB growth admission per `TD-115`/`D-134`), lower-layer sparse-copy drive cache (`drive_cache_linux.go`, 8 entries / 512 MiB), warm standby pre-staging and handoff (`warm_handoff_linux.go`, `TD-100`/`D-133`), `FastDeleteDocker`, and named volume preparation (`internal/volumes`) |
| `cmd/vesper-console` | Guest-side `runc` runner and persistent `AF_VSOCK` port 1025 control daemon (`vesper-console serve [--warm-standby]`, verifying `peer.CID == 2`) handling `MOUNT_ROOT`, `UNMOUNT_ROOT`, `CONFIGURE`, `RUN`, `EXEC`, `SIGNAL`, `RESIZE`, `ABORT`, `RELEASE`, `PAUSE`, `RESUME`, plus guest `shares`, `volumes`, `files`, and `proof-pty` |
| `cmd/vesper-warm`, `internal/warmpool`, `internal/ctrns` | Standby network-namespace holder creation, `openat2` chroot jailing, verified `SO_PEERCRED` (`Uid == 10000`) jail socket handoff, and atomic standby slot claiming under `warm.lock` |
| `cmd/vesper-authz`, `internal/authz` | Standard-library `dockerd` authorisation plugin (`ADR 0010`) enforcing route allowlists, container/volume create rules, honesty refusals (`honesty.go` for post-start `cp`/`diff`/`export`/`commit` and `network connect`/`disconnect`), and runtime-family volume fencing |
| `cmd/vesper-docker-ro`, `internal/dockerro`, `internal/dockersock` | Unprivileged (`uid 10040`) read-only Docker API filter (`64` max connections, `48` max streams, `16` per client) at `/run/vesper/docker-ro.sock`, plus microVM vsock port `1040` relay (`D-127`, `TD-118`) |
| `cmd/vesper-dns`, `internal/dnsfwd` | Container DNS forwarder (`169.254.79.1:53`, `TD-039`, `D-117`) answering `host.docker.internal` and `gateway.docker.internal`, suppressing AAAA without IPv6 default route, and forwarding other queries upstream |
| `cmd/vesper-unfs`, `internal/unfs`, `internal/shares`, `internal/nfsprobe` | Per-microVM sandboxed NFSv3 share server (`ADR 0009`, `openat2` detached mounts, seccomp filter, read-only inode protection list, anchor chains up to 1,024, persistent mount holds, single-file re-attach, and bounded host-edit fanout to guest vsock port `1026`) |
| `cmd/vesper-runc`, `internal/runcwrap` | Wrapper for `dockerd`'s `vesper-runc` runtime that swaps `/var/run/docker.sock` binds to the read-only view and forces `statx(AT_STATX_FORCE_SYNC)` ownership refresh on macOS share binds after `runc create` (`TD-062`) |

## Guest session protocol

`vesper-microvm-init` mounts proc, sysfs, cgroup2, and devpts, populates `/dev`, and starts the guest control listener on microVM vsock port 1025 (`vesper-console serve`, or `tini-static` + `socat` + `vesper-guest-session` on the legacy path). These listeners stay inside the microVM; no host socket or entitlement is added.

The shim sends `RUN|EXEC <base-port> <byte-count> <tty>` followed by exact OCI `config.json` bytes (at most 1 MiB). The guest writes `config.json` verbatim and replies `READY <base-port>`. The shim connects stdin, stdout, and stderr on `base-port`, `base-port+1`, and `base-port+2` (a terminal merges stdout and stderr on `base-port+1`). The guest emits `STARTED <guest-pid>` and later `OOM <count>` (if `/proc/vmstat` `oom_kill` increased) and `EXIT <status>`, or `ERROR <JSON>` on runtime failure.

`SIGNAL <base-port> <signal> <all>`, `RESIZE <base-port> <rows> <cols>`, `ABORT <base-port> 0 0`, and `RELEASE <base-port> 0 0` run on separate port 1025 control connections. Signal numbers are `0..64` and terminal dimensions are `1..65535`. Init uses base port `1028`; exec sessions allocate consecutive 4-port groups (`1032`, `1036`, ...) and return a group to the free list only after `RELEASE` removes the ended session directory (`TD-041`; port `1028` is never released).

## Docker tasks

When `dockerd` invokes runtime `vesper` (`docker run --runtime vesper`, `ADR 0011`), `Create` validates the OCI spec (`bundle.CheckDocker`), builds or reuses the container's ext4 drive on the data disk with `mke2fs` inside a user namespace matching the spec's mapping (`backend.PrepareDocker`), and starts or claims a namespace holder (`internal/ctrns`) whose PID serves as Docker's container PID. `Start` reads `resolv.conf`, `hosts`, and `hostname` (`openat2`, no symlinks, 64 KiB cap), builds the guest OCI spec (`bundle.GuestDockerConfig`), and launches or hands off a warm microVM with `--ctrns`. `Delete` preserves the drive for restart and tears down the namespace holder.

| OCI field | Handling on `vesper` runtime |
|---|---|
| `process` (argv, env, cwd, user, terminal, rlimits), `hostname` | Honoured in the guest |
| Capabilities, seccomp, AppArmor, SELinux, `noNewPrivileges`, `oomScoreAdj` | Overridden in guest (`CE-0004`) |
| `proc`, `cgroup`, `devpts`, `mqueue`, `tmpfs` (`/dev`, `/dev/shm`, `--tmpfs`) | Mounted by guest `runc` |
| `sysfs` | Guest `/sys` bound read-only (second sysfs refused) |
| `resolv.conf`, `hosts`, `hostname` | Copied at start by guest `vesper-console files` |
| Anonymous volumes | Directory inside the container's ext4 drive |
| Named volumes | One ext4 drive per volume (`/dev/vdb` onwards), checked by `vesper-console volumes` (`D-120`) |
| `--init` (`docker-init`) | Guest `/sbin/tini-static` |
| Host shares | Exported over per-microVM NFSv3 (`vesper-unfs`) and mounted under `/newroot` |
| Other binds, host devices, joined namespace paths, hooks, read-only root | Refused |
| Memory and CPU limits | Honoured via guest sizing and cgroup quotas (`TD-048`, `D-135`) |

## Invariants

- A running process cannot start twice or be deleted; concurrent lifecycle RPCs serialize on a per-process lock.
- Cached ext4 drives hold rootfs content only; process config never enters the cache key.
- `runc` executes argv directly without requiring `/bin/sh` in the image.
- Signal exits map to `128 + signal`; transport loss returns `137` and logs the failure.
- Terminals default to 24x80 when OCI console size is absent.
- Init exit tears down remaining guest processes; a dead shim destroys its microVM rather than leaving an orphan VMM.

## Verification

```sh
make shim-test
make shim-build
```
