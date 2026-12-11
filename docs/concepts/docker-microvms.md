---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: users
---

# Docker microVMs

Vesper exposes two Docker runtimes inside the Alpine System VM: `vesper` (`containerd-shim-vesper-v2`, `dockerd`'s default on persistent data-disk boots since `D-140`) and `vesper-runc` (the fallback runtime, selectable per container with `--runtime vesper-runc` or daemon-wide with `vesper start --default-runtime vesper-runc`).

## Comparing `vesper` and `vesper-runc`

| Dimension | `vesper` (default) | `--runtime vesper-runc` (fallback) |
|---|---|---|
| Isolation boundary | Dedicated Firecracker microVM (separate Linux kernel, `jailer` UID 10000, pivot-root, cgroup v2, seccomp) | Linux namespaces plus user-namespace remapping and `vesper-authz` inside the System VM (`ADR 0010`) |
| Cold-start p50 (M3+ warm pool ON) | ~585 ms (`TD-100`, `D-133`) | ~493 ms |
| Idle density in 2 GiB System VM | 10 idle containers under shared cgroup v2 cap (`D-107`, `TD-100`) | Bounded by System VM memory reserve |
| `linux/amd64` images | Refused at create time with hint to use `--runtime vesper-runc` (`D-103`) | Supported via `binfmt_misc` and pinned `qemu-x86_64` |
| Host bind mounts | Per-microVM sandboxed NFSv3 share server (`vesper-unfs`) over isolated share network (`ADR 0009`) | Bind mount from System VM virtio-fs share |
| Named Docker volumes | Dedicated ext4 block image attached to one running microVM at a time (`TD-108`) | Directory on persistent System VM data disk |
| `/var/run/docker.sock` bind | Filtered read-only Docker API view via guest vsock 1040 (`D-127`, `TD-110`) | Filtered read-only Docker API view via `vesper-docker-ro` |

## Warm standby pool and thin drives

To meet startup-latency targets without weakening isolation, `containerd-shim-vesper-v2` maintains a warm standby pool of idle jailed Firecracker microVMs (`TD-100`, `D-133`):

1. At container `Create`, the shim prepares the container's ext4 root drive using the 8-entry / 512 MiB sparse-copy lower-layer drive cache and thin disk admission (allocated blocks plus a single shared 4 GiB growth pool, `D-134`, `TD-115`). For eligible single-network, unreserved containers without named volumes, host shares, or `--docker-api`, it also claims a warm standby microVM slot under `warm.lock` and pre-stages the root drive via `MOUNT_ROOT`.
2. When the task starts (`Start`), the shim hands off network configuration (`CONFIGURE`) to the claimed warm microVM (or cold-launches a jailed Firecracker microVM if ineligible or pool empty) and starts the container OCI spec (`RUN`) under `runc` inside the guest via `vesper-console serve`.
3. On exit and `Delete`, in-process `FastDeleteDocker` tears down the microVM and releases its memory booking promptly.

## Host shares, named volumes, and BuildKit

- Host directories reach containers only when explicitly listed in `VESPER_SHARES` (nothing is shared by default). Each microVM with bind mounts gets its own sandboxed `vesper-unfs` server over a share network with no external route (`ADR 0009`). Host edits on watched read-write shares propagate into guests as inotify events via `vesper-unfs fanout` (`TD-038`).
- Named Docker volumes are seeded into ext4 images on first `vesper` use and attached exclusively to one running microVM (`D-120`, `TD-108`).
- Container image builds run in a dedicated rootless `buildkitd` microVM (`vesper-buildkit`), started by `make docker-builder-up` or `vesper start --builder` (`D-122`, `TD-112`).

## Known deviations (accepted at Gate G4, `D-140`)

At Gate G4 (`D-140`, 2026-12-11), the owner reviewed and accepted the remaining Docker-parity deviations tracked in [tech-debt-tracker.md](../exec-plans/tech-debt-tracker.md):

- Named volumes cannot be shared simultaneously by two running `vesper` containers (`ERR volume busy`), are capped at 8 GiB beyond initial seed content, and do not support `volume-subpath`, `--volumes-from`, or `docker cp` (`TD-108`).
- Sync-heavy databases such as `mysql:9.3` experience higher `fsync` amplification through virtual disk flushes (`4.7` System VM disk flushes per guest `fsync` vs `2.3` on `runc`), causing `todo-app` to miss its default 25 s health check window (`TD-120`, `D-131`).
- Unreserved containers on the default 2 GiB System VM receive a 494 MiB guest; workloads needing more RAM (such as MySQL 9, multi-service Compose stacks, or running `vesper-buildkit` alongside workloads) require `--memory` or a larger System VM (`vesper start --memory-mib 4096`, `TD-117`).
- `linux/amd64` emulation stays on `--runtime vesper-runc` (`D-103`).
- Docker's legacy builder (`DOCKER_BUILDKIT=0`) is refused when `default-runtime` is `vesper`; image builds run in `vesper-buildkit` (`vesper start --builder`, `BUILDX_BUILDER=vesper`).
- The `/var/run/docker.sock` bind exposes a read-only view only; tools requiring write actions, `logs`, `stats`, or `exec` over the Docker socket do not work (`TD-110`, `TD-118`).
- Host atomic file saves on shared directories can briefly return `ESTALE` for 1 to 3 seconds and leave open file descriptors pointing at the replaced inode (`TD-074`).
