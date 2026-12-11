---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: how-to
audience: operators
---

# Troubleshooting

Symptom-to-remediation tables for common Vesper runtime, Docker microVM, and System VM failures, followed by the local agent diagnosis loop.

## Docker microVM and resource symptoms

| Symptom | Where to look | Likely cause and recovery |
|---|---|---|
| `ERR memory: ...` on container or `vesperd` launch | `systemvmctl control health`, `vesper-memadmit` ledger | Shared System VM memory budget exhausted (`D-107`). Stop or remove unused containers (`docker rm`), lower `--memory`, or increase `VESPER_SYSTEMVM_MEMORY_MIB` and restart the System VM. |
| `ERR volume busy` on `docker run --runtime vesper` | `docker ps -a`, `shim/internal/volumes` | A named volume ext4 image can be attached to only one running `vesper` microVM at a time (`TD-108`). Stop the conflicting container or split shared state onto a host bind mount. |
| `--platform linux/amd64` refused under `--runtime vesper` | Error output from `vesper-authz` | MicroVM `vesper` tasks run native arm64 only (`D-103`). Re-run with `--runtime vesper-runc` to use `qemu-x86_64` via `binfmt_misc`. |
| Container exits `137` (`OOMKilled=true`) on default 2 GiB System VM | `docker inspect`, `systemvmctl control microvm log <id>` | Unreserved guests on a 2 GiB System VM get 494 MiB (`TD-117`); databases (`mysql:9.3`), multi-service Compose stacks, and concurrent `vesper-buildkit` builds should pass `--memory 512m` (or larger) or boot Vesper with `--memory-mib 4096` (or higher). |
| `docker build` fails or refuses legacy `/build` | `docker buildx ls`, `vesper status` | `vesper-authz` blocks dockerd's BuildKit (`ADR 0010`) and, when `default-runtime` is `vesper`, also refuses dockerd's legacy `POST /build` (`D-140`). Start the BuildKit microVM (`vesper start --builder` or `make docker-builder-up`) and export `BUILDX_BUILDER=vesper` if `DOCKER_HOST` is set (`TD-112`). |
| `Stale file handle` (`ESTALE`) inside a bind-mounted directory | `vesper-microvm unfs-log <id>` | macOS atomically replaced a bound file (1 to 3 s reattach window; open descriptors stay stale, `TD-074`), removed and recreated the bound directory, or the task's `vesper-unfs` server restarted (`TD-083`, `D-062`). Reopen the file or restart the container to rebind a recreated directory. |
| `preserved image(s) exist for volume ...` on `docker run` | `/var/lib/vesper/state/microvm/volumes/.preserved/` | A previous sweep preserved a generation-mismatched volume image instead of silently reseeding from dockerd's stale directory (`D-140`, `TD-108`). Inspect or recover the `.preserved/` image inside the System VM, or run `docker volume rm <name>` to discard the preserved backup and recreate the volume cleanly. |
| `vesper doctor` fails nested virtualisation check | `systemvmctl backend-select` | Backend A requires an Apple M3 or later Mac on macOS 15 or later. On M1/M2 Macs, use `vesperd --backend model` and `cargo test`. |

## Containerd shim and System VM symptoms

| Symptom | Where to look | Likely cause and recovery |
|---|---|---|
| `ctr run` fails with `guest session pN: … ERROR {…}` | `systemvmctl control microvm log <id> 100` | runc rejected the config or could not execute argv. The structured error names the failure; the console contains its diagnostics. `/bin/sh` is needed only when the requested command uses it. |
| `ctr run` fails with `InvalidArgument: bundle …` | the error text | Bundle validation: the reason and hint name the field (`process.args`, `cwd`, mounts). Fix the container spec. |
| `ctr run` fails with `FailedPrecondition: rootfs: …` | the error text, `systemvmctl control ctr cache` | Root drive build or copy failed: free space in `/var/lib/vesper/rootfs-cache` or the bundle, or `mke2fs` missing. `rm -rf /var/lib/vesper/rootfs-cache` in the guest resets the cache. |
| Task shows `RUNNING` but the microVM is gone | `systemvmctl control microvm status <id>`, `ctr state-file <id>` | Kill the shim (`systemvmctl control ctr kill-shim <id>`): containerd runs the shim's `delete`, which reconciles from `vesper-task.json` and cleans the jail. |
| Leftover jails, cgroups or processes | `systemvmctl control ctr leftovers` | `DIRTY firecracker=N shims=N jails=N tasks=N containers=N`; `ctr task delete -f`, `ctr container delete`, then `systemvmctl control microvm cleanup <id>`. |
| `ctr task metrics` returns nothing | `systemvmctl control ctr metrics <id>` | The VMM must be running in its cgroup (`/sys/fs/cgroup/vesper-vms/firecracker/<id>`); `status` must say RUNNING. |
| containerd restarted | `systemvmctl control health` | Tasks survive; containerd reconnects to live shims through the bundle's bootstrap record. In-flight `ctr` clients get `EOF` and must retry. |
| `--platform linux/amd64` says `exec format error` | `systemvmctl control arch status` | `vesper-binfmt` did not register qemu; `rc-service vesper-binfmt restart` in the guest. Other architectures are unsupported (TD-040). |
| Published port not reachable on localhost | `run/vesper/ports.json`, `run/vesper/vesper-proxy.log` | `conflict`: the macOS port is taken; `unsupported`: a protocol other than TCP/UDP or a non-loopback host IP. The container stays reachable inside the guest. |
| Bind mount is empty | `systemvmctl control share list` | The host path is not in `VESPER_SHARES`; only configured shares map host paths. |
| Whole System VM gone | `run/systemvm/vmlauncher.log`, `console.log` | `make systemvm-down && make systemvm-up`; the guest rootfs is tmpfs and rebuilt from the pinned image, while `/var/lib/docker`, `/var/lib/containerd`, and `/var/lib/vesper/{rootfs,rootfs-cache,workloads,state}` persist on the ext4 data disk (`run/systemvm/data.img`). |

## Exporting data from a `vesper` named volume

Because a `vesper` named volume is stored in a dedicated ext4 image attached to one microVM at a time (`TD-108`), `docker cp` and `--runtime vesper-runc` cannot read it directly. To copy its contents out to macOS (or migrate into a fresh `vesper-runc` volume), stop any container using the volume and stream a `tar` archive from a short-lived read-only `vesper` container:

```sh
mkdir -p ./volume-backup
docker run --rm --runtime vesper -v my-volume:/src:ro alpine:3.22 tar -cf - -C /src . | tar -xf - -C ./volume-backup
```

To copy directly into a new volume `my-volume-runc` for `--runtime vesper-runc`:

```sh
docker volume create my-volume-runc
docker run --rm --runtime vesper -v my-volume:/src:ro alpine:3.22 tar -cf - -C /src . | docker run --rm -i --runtime vesper-runc -v my-volume-runc:/dst alpine:3.22 tar -xf - -C /dst
```

## Upgrading from `vesper-runc` or rolling back the default runtime

Since `D-140`, `vesper` is `dockerd`'s default runtime on persistent data-disk boots. When upgrading an existing data disk:

- Existing `vesper-runc` containers keep their recorded runtime (`vesper-runc`), and any named volume still attached to a `vesper-runc` container stays locked to `vesper-runc` until that container is removed (`ADR 0011`).
- Once no `vesper-runc` container references a named volume, the first `vesper` container that mounts it seeds a dedicated ext4 image from dockerd's directory. After that seeding, `vesper-runc` cannot mount the same volume directly (export via `tar` above if you need a `vesper-runc` copy).
- To keep a Compose service or single container on `vesper-runc` (for `linux/amd64` emulation, shared multi-writer named volumes, or `docker cp`), set `runtime: vesper-runc` or pass `--runtime vesper-runc`.
- To roll back the entire System VM daemon default to `vesper-runc`, restart Vesper with:

```sh
cargo run --bin vesper -- stop
cargo run --bin vesper -- start --default-runtime vesper-runc
```

Alternatively, export `VESPER_DEFAULT_RUNTIME=vesper-runc` before running `vesper start` or `make systemvm-launch-config`. On diskless tmpfs boots (for example `VESPER_DATA_DISK=none` or a refused foreign disk), `vesper-containers` falls back to `vesper-runc` automatically unless an explicit override is set.

## Agent diagnosis loop

1. Start an isolated instance. `make dev-up` in the worktree; sockets, pids and logs land under that worktree's
   `run/`, so parallel worktrees do not collide.
2. Reproduce the issue. Talk to the API over the socket, for example
   `curl --unix-socket run/vesperd.sock -X PUT http://localhost/machine-config -d '{"vcpu_count":2,"mem_size_mib":512}'`,
   and compare the body with the expected `ErrorEnvelope` or status in
   [docs/generated/firecracker-api-behavior-matrix.json](../generated/firecracker-api-behavior-matrix.json).
3. Inspect logs. `tail run/vesperd.log run/vesper-proxy.log`. Default `tracing` level is `INFO` (startup lines, per-request model logs, connection lifecycle lines, and errors; override with `VESPER_LOG`).
4. Query metrics and traces. **Not supported.**
5. Validate the fix. Re-run the targeted test (`cargo test --test api_contract <name>`) and the reproduction.
6. Capture evidence. `scripts/harness/init_issue_run.sh <ISSUE-ID>` then
   `scripts/harness/collect_verification_bundle.sh <ISSUE-ID>` copies boot reports, proxy logs and request/response
   logs into `.symphony/runs/<ISSUE-ID>/current/`; paste the transcript into the issue.
