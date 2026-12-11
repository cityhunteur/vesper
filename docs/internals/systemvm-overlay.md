---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: contributors
---

# System VM overlay

The Alpine `apkovl` tree under `systemvm/overlay/` is packed by `scripts/systemvm/build-initramfs.py` together with pinned APKs (`/var/lib/vesper/apks/`), Firecracker v1.16.0 binaries (`/var/lib/vesper/firecracker/{firecracker,jailer}`), the ten static Go binaries from `shim/`, the digest-checked `unfsd-aarch64` binary, and `docs/specs/design-v0.baselines.lock.yaml` into a deterministic `localhost.apkovl.tar.gz` appended to the pinned initramfs (`ADR 0002`). Alpine unpacks it onto a tmpfs root before OpenRC starts; only state directories bind-mounted by `vesper-data` persist across reboots.

## Boot order and OpenRC services

1. `etc/.default_boot_services` keeps Alpine default early services enabled; `etc/rc.conf` sets `rc_cgroup_mode="unified"` (cgroup v2 required by Docker 28); `etc/modprobe.d/vesper.conf` blacklists `vsock_loopback`.
2. `etc/init.d/vesper-packages` installs offline APKs from `/var/lib/vesper/apks/*.apk` (verified against Alpine boot-media keys), removes the `.apk` files afterwards, and writes `/run/vesper/packages-ready`.
3. `etc/init.d/vesper-services` loads `tun`, starts `networking` (`/run/vesper/net-ready`), sets `vm.watermark_scale_factor=1000` (`D-128`), runs `vesper-data mount`, starts `vesper-dns`, runs `vesper-containers prepare`, starts `vesper-authz` (in mapped boots), starts `containerd` and `docker` detached under `supervise-daemon`, starts `vesper-docker-ro`, writes `/run/vesper/services-ready`, and enables the warm standby pool asynchronously unless `vesper.warm-pool=0` is on the kernel command line.
4. Supervised listeners and reapers:
   - `vesper-agent` (`vsock:1024`, max 64 children)
   - `vesper-docker-relay` (`vsock:2375`, max 256 children, `vesper-stream-relay` to `/var/run/docker.sock`)
   - `vesper-port-relay` (`vsock:2400`, max 256 children, `PORT <n>` TCP / `UDP <n>` relay to `127.0.0.1:<n>`)
   - `vesper-share-notify` (`vsock:2401`, max 4 children, `vesper-share notify`)
   - `vesper-vesperd-reaper` (every 10 s, creates `vesperd-jail` uid/gid `20000`)
   - `vesper-microvm-reaper` (every 10 s, creates `vesper-shim-jail` uid/gid `10000`)
   - `vesper-binfmt` (registers `/usr/bin/qemu-x86_64` with `OCF` flags for `linux/amd64` emulation)

All host-facing vsock handlers source `usr/local/lib/vesper/vsock-peer.sh` (`vsock_host_only`) to refuse any peer whose `SOCAT_PEERADDR` is not CID `2`.

## Guest tools and daemons

| Script | Responsibility |
|---|---|
| `vesper-agent` | Line protocol on vsock port `1024` (`VESPER-AGENT 1 <hostname>`): `PING`, `VERSION`, `ECHO`, `HEALTH`, `HOSTFREE`, `KILL`, `LOGS`, `LOGPIPES`, `DROP`, `SHUTDOWN`, `QUIT`, `LAUNCHAPI`, `FCAPI`, and buffered tool dispatch (`MICROVM`, `ROOTFS`, `WORKLOAD`, `FCPARITY`, `CTR`, `SHARE`, `DATA`, `ARCH`, `CONTAINERS`, `VESPERD`). Runs `set -f` around command word-splitting. |
| `vesper-containers` | Enforces mapped (`userns-remap` `100000:65536`, `vesper-authz`, `vesper` default runtime since `D-140` with `vesper-runc` override and diskless tmpfs fallback, `host-gateway-ips`) vs `vesper.containers=unmapped` boot modes against `/var/lib/vesper/state/containers-mode` (`ADR 0010`); sets traversal-only `0711` on `/var/lib/vesper/state` and `vesperd` parent dirs, `0700` on private state dirs, and `0600` on daemon logs. |
| `vesper-data` | Formats an empty `vesper_data=/dev/vdX` disk as ext4 labelled `vesper-data`, refuses foreign filesystems, bind-mounts `/var/lib/{docker,containerd,vesper/{rootfs,rootfs-cache,workloads,state}}`, runs `vesper-vesperd sweep` and `vesper-microvm disk-sweep` on fresh boot, supports `trim`, `status`, `stop`, and `legacy import-volume|delete`. |
| `vesper-memadmit` | Shared `flock` memory ledger under `/run/vesper/mem` governing both `vesper-microvm` and `vesper-vesperd` against `MemTotal - 640 MiB`, updating `/sys/fs/cgroup/vesper-vms/memory.max` (`TD-056`, `D-107`, `D-135`). |
| `vesper-microvm` | Manages shim and Docker Firecracker microVMs (uid `10000`, `/sys/fs/cgroup/vesper-vms/firecracker/<id>`): initramfs `prepare`, `launch` (`--ctrns`, `--share-net`, `--volume`, `--docker-api`, `--reserve-memory`, `--mem-mib`, `--vcpus`, `--cpu-quota`), warm standby pool (`warm-pool on|off|status|drain|refill`, up to 2 slots), `ctrns-up`/`ctrns-down`, `drives-sweep`, `volumes-sweep`, `stop`, `cleanup`, `reap`. |
| `vesper-vesperd` | Manages `vesperd --backend systemvm` microVMs (uid `20000`, `/var/lib/vesper/state/vesperd/jailer`, `/sys/fs/cgroup/vesper-vms/vesperd/<id>`): lease-coupled `launch` (`LAUNCHAPI`), `connect` (`FCAPI`), `stage` / `store-list` / `store-rm` with `vesperd-jail` privilege drop (`ADR 0007`), `sweep`, and `reap`. |
| `vesper-microvm-init` | Guest microVM PID 1 init inside the microVM initramfs: loads virtio/ext4/vsock/nfsv3 modules, configures up to 4 guest NICs (`eth0`..`eth3`) and optional DNS link (`169.254.78.2/30`), mounts `/dev/vda` rootfs (volumes and NFS shares are mounted by `vesper-console`), and execs `tini-static -- /usr/bin/vesper-console serve [--warm-standby]` on guest vsock port `1025` (plus optional `1026` share replay and host-side `VSOCK-CONNECT:2:1040` Docker RO API). |
| `vesper-share` | Mounts/unmounts virtio-fs host shares and replays macOS host edits (`touch`, `notify`) as remapped container root (`setpriv`, `CAP_FOWNER`) while validating paths strictly inside read-write shares (`TD-062`). |
| `vesper-rootfs`, `vesper-workload`, `vesper-fcparity`, `vesper-ctr`, `vesper-arch`, `vesper-boundlog` | Content-addressed ext4 rootfs builder, standalone microVM workload driver, Firecracker conformance/perf probes, containerd test driver, binfmt arch inspector, and 1 MiB rotating console logger (`TD-055`). |

## Invariants

- Every file under `systemvm/overlay/` lands at the same path under `/` in the System VM with owner `root`, preserved executable bits, and `mtime 0`.
- No secrets, host paths, or binary APKs are committed under `systemvm/overlay/`; packages come from `docs/specs/systemvm-packages.lock.yaml`.
- Overlay scripts run under BusyBox `/bin/sh` (`ash`, using `ash` extensions such as `read -n`, `read -t`, and `set -o pipefail` where needed); services depending on installed APKs declare `need vesper-packages`.
- Management scripts (`vesper-microvm`, `vesper-vesperd`, `vesper-workload`, `vesper-memadmit`, `vesper-fcparity`, `vesper-boundlog`) run with `umask 077` (`ADR 0010`).

## Verification

```sh
make systemvm-overlay
python3 -m unittest discover -s harness/tests
```

## Overlay and packages (ADR 0002)

`systemvm/overlay/` is an Alpine `apkovl` tree applied over the tmpfs root at boot. `make systemvm-overlay`
downloads the packages pinned in `docs/specs/systemvm-packages.lock.yaml` (13 requested packages: `socat`,
`containerd` with `ctr`, Docker, `e2fsprogs`, `e2fsprogs-extra`, `qemu-x86_64`, `runc`, `tini-static`, `setpriv`,
`unfs3`, `iproute2-tc`, plus their dependency closure, 35 `.apk` files, and 1 `archives` entry for Firecracker/jailer, all
verified by digest), packs the tree plus the packages, the ten Go binaries, and `unfsd-aarch64` into
`build/systemvm/localhost.apkovl.tar.gz` with owner root and mtime 0, appends it to the pinned initramfs as a
second cpio archive at `/vesper/localhost.apkovl.tar.gz` (`build/systemvm/initramfs-vesper`), and re-verifies the
image. The kernel command line names it with `apkovl=`; `etc/init.d/vesper-packages` installs the
packages, deletes the `.apk` archives, and creates `/run/vesper/packages-ready`. The pinned ISO and initramfs stay byte-identical; `verify-image`
checks that the derived file starts with the pinned one and records its digest in the manifest.

To add a package: run `python3 -I scripts/systemvm/resolve-apks.py` with the three APKINDEX files (boot ISO,
`main`, `community`) and the new package list, commit the regenerated packages lock, then `make systemvm-overlay`.


## Control channel (ADR 0003)

`make systemvm-up` (`scripts/systemvm/up.sh [TIMEOUT]`) starts the launcher detached with `--keep-running`,
writes `run/systemvm/vmlauncher.pid` and `run/systemvm/vmlauncher.log`, and returns once the probe succeeded and
the bridge socket exists (about 3 s). The launcher serves the lock's `control` bridge at
`run/systemvm/vsock/3.sock` (mode 0600): a client writes `CONNECT <port>\n` and is relayed to that guest vsock
port. In the guest, OpenRC supervises `socat -t 86400 VSOCK-LISTEN:1024,reuseaddr,fork,max-children=64 EXEC:/usr/local/bin/vesper-agent`
([docs/internals/systemvm-overlay.md](../internals/systemvm-overlay.md) documents protocol version 1).

`cargo run --bin systemvmctl -- control [--config build/systemvm/launch-config.json] <handshake|ping|version|
health|echo --bytes N|keepalive --interval S --seconds S|shutdown|suite>` talks to the agent; `make
systemvm-control-suite` runs the GH #13 checklist (handshake, keepalive under idle, reconnect after a server-side
drop, 2 MiB echo) and writes `run/systemvm/control-report.json`. `make systemvm-down` (`down.sh [WAIT]`) asks the
agent to power off, waits for the launcher to exit, and falls back to SIGTERM. On 2026-11-06 (M3): up in 3.1 s,
suite passed (11 keepalive pings over 20 s, reconnect in 1 attempt, 2 MiB echoed in 11 ms), down in 3.3 s.


## Runtime services (GH #14)

The overlay starts `networking` (`eth0` by DHCP), `containerd` and `dockerd` after the package install from a
detached `vesper-services` unit, under OpenRC's `supervise-daemon`, with cgroup v2 mounted (`cgroups` in sysinit,
`rc_cgroup_mode="unified"`); because the unit is detached, the login prompt (the boot-time measure) waits for
neither DHCP nor the daemons, while the probe and `HEALTH` wait for `/run/vesper/services-ready`. The agent's `HEALTH` reports `containerd_ok` (`ctr version`) and `docker_ok` with the
server version. `make systemvm-services-suite` (`systemvmctl control services-suite`) checks that `vesper-services` loaded `tun` at boot (`/dev/net/tun`, reported as `tun` in `HEALTH`; GH #173), then runs the GH #14 checklist
for each service: healthy at boot, `KILL` (SIGKILL), recovery judged by `HEALTH` within 60 s, and
`/var/log/<svc>.log` plus `supervise-daemon` lines in `/var/log/messages` as evidence; it writes
`run/systemvm/services-report.json`. On 2026-11-06 (M3): both recovered in under 600 ms; the login prompt stays
at about 2.2 s.


## Backend A: Firecracker microVMs inside the System VM (GH #18)

The packages lock's `archives` section pins the Firecracker v1.16.0 aarch64 release (its tag commit `d83d72b7…` is
the baseline revision of `docs/specs/design-v0.baselines.lock.yaml`, GH #162); `make systemvm-overlay` places
`firecracker` and `jailer` under `/var/lib/vesper/firecracker/` in the guest. Both launchers of Firecracker
microVMs, `vesper-microvm` (the shim's) and `vesper-vesperd` (`vesperd`'s), share two bounds (TD-055, TD-056,
decision D-029, D-135). `vesper-memadmit` keeps one memory budget: a launch is admitted only when the booked ceilings
of every live microVM of either owner, plus the new one, stay within `MemTotal` less a `640 MiB` reserve (`DEFAULT_RESERVE = 671088640`),
and is refused otherwise with `ERR memory: …`. `vesper-boundlog` writes each console log, which is at most 1 MiB, the
previous 1 MiB kept as `<log>.1`. `vesperd`'s reaper removes the logs of a microVM gone for 10 minutes; the shim's
delete removes its logs (`vesper-microvm cleanup ID --logs`), and failure paths keep them for diagnosis.
`vesper-microvm` (overlay,
`usr/local/bin`) manages jailed microVMs: `prepare` unpacks the ISO's zboot kernel into a raw Image and builds a
busybox initramfs whose init prints `VESPER-MICROVM-OK` (and powers off when the command line has `vesper_exit=1`);
`launch ID [--exit]` copies kernel and initramfs into the jail root (`/srv/jailer/firecracker/ID/root` for bare `ctr`
/ tmpfs, or `/var/lib/vesper/state/microvm/jailer/firecracker/ID/root` for `--ctrns` Docker containers on the data
disk), writes a single-file Firecracker config (default 1 vCPU, 256 MiB, `console=ttyS0 reboot=k panic=1 pci=off`) and
starts `jailer --id ID --exec-file … --uid 10000 --gid 10000 --chroot-base-dir <jail_base> --parent-cgroup vesper-vms/firecracker --cgroup-version 2 --cgroup pids.max=256 --cgroup memory.max=369098752 -- --config-file /vm.json --api-sock /run/firecracker.socket`
(default shim ceiling is `352 MiB`, calculated as `(mem + 96 + (mem-256)/128) MiB`), waiting
for the marker; `isolation ID` reports uid, jail contents, mount namespace, cgroup path and seccomp mode from
`/proc/<pid>`; the manager locates its Firecracker PID from the microVM's `cgroup.procs`
(`/sys/fs/cgroup/vesper-vms/firecracker/<id>/cgroup.procs`, never `pgrep`), so it never acts
on a `vesperd` microVM with the same id (uid 20000, ADR 0007); `stop`, `crash` (SIGKILL), `cleanup` (kill, remove jail and cgroup, report `CLEAN` or `DIRTY <kind>`),
`status`, `log`. From the host, `cargo run --bin systemvmctl -- control microvm <args>` runs any of these and
`make systemvm-microvm-suite` runs the GH #18 checklist (13 steps) and writes `run/systemvm/microvm-report.json`.
On 2026-11-06 (M3 Pro): launch to marker in about 1.5 s, all isolation checks true, cleanup clean after stop,
SIGKILL and guest power-off.


## OCI image to ext4 rootfs (GH #19)

`vesper-rootfs` (overlay, `usr/local/bin`) converts an image from the guest's Docker daemon into a reproducible ext4
rootfs: `build IMAGE [--no-cache]` runs `docker create` and `docker export`, strips Docker's per-container files,
embeds `/etc/vesper-provenance.json` (schema 2: the content key, layer diff ids, architecture, os and working dir; the
Firecracker and containerd revisions from `docs/specs/design-v0.baselines.lock.yaml`, which `make systemvm-overlay`
ships to `/var/lib/vesper/baselines.lock.yaml`; mke2fs and Docker versions), forces every mtime to epoch 0 and runs
`E2FSPROGS_FAKE_TIME=0 SOURCE_DATE_EPOCH=0 mke2fs -t ext4 -d` (the second clamps the ctimes it copies) with a UUID and hash seed derived from the content key (TD-031, D-113: the
sha256 of the layer diff ids, architecture, os and working dir), so one image content always yields the same bytes,
whatever its image id; two imports of one tarball share one file. Output: `/var/lib/vesper/rootfs/<key16>.ext4` with a sidecar `.provenance.json` carrying
`output_sha256` (read back with `debugfs`); a second `build` is a cache hit verified by digest. `provenance PATH`
prints the document, `inspect PATH` lists the files of a loop-mounted image, `import-trivial` makes a busybox image
from the guest itself. `vesper-microvm launch ID --rootfs PATH` attaches the image as `/dev/vda`; the microVM
initramfs (now carrying virtio-mmio, virtio-blk, crc32c and ext4 modules from the modloop) mounts it, prints
`VESPER-ROOTFS-OK <content key>` from the embedded provenance, `switch_root`s into `/sbin/init` when present or
executes a command from the rootfs. `make systemvm-rootfs-suite` runs the GH #19 checklist and the TD-031 re-import
check (12 steps) and writes `run/systemvm/rootfs-report.json`.


## MicroVM per container (GH #20)

`vesper-workload` (overlay, `usr/local/bin`) maps one workload to one jailed microVM. `run NAME IMAGE -- CMD…`
builds (or reuses) the image's rootfs with `vesper-rootfs`, copies it to `/var/lib/vesper/workloads/NAME.ext4`,
and launches `vesper-microvm launch wl-NAME --rootfs … --cmd <base64 CMD>`; the microVM init mounts the rootfs,
chroots into it, prints `VESPER-WORKLOAD-START`, the command's output and `VESPER-WORKLOAD-EXIT <code>`, then
powers off. `ps` lists `NAME STATE pid=N image=ID` (RUNNING from the microVM manager, EXITED from the console
log's exit marker, STOPPED otherwise), `logs NAME` returns the output between the markers, `wait NAME [TIMEOUT]`
blocks until the exit marker and tears the microVM down (`EXITED NAME code=N`), `stop NAME` sends SIGTERM and
cleans the jail and cgroup (`STOPPED NAME teardown=CLEAN`), `rm NAME` removes the jail, cgroup, rootfs copy,
record and log (`REMOVED NAME` or `ERR leftovers`), `isolation NAME` returns the microVM manager's isolation
JSON. `make systemvm-workload-suite` runs the GH #20 checklist (16 steps: three concurrent microVMs with distinct
pids and cgroups, a file written in one rootfs invisible to another, stop of one leaving the others running,
exit-code and output mapping, full removal) and writes `run/systemvm/workload-report.json`. Limits: TD-032.


## containerd shim v2 (GH #22, ADR 0004)

`containerd-shim-vesper-v2` (Go module `shim/`) is built static for Linux arm64 and installed by the overlay.
It registers `io.containerd.vesper.v2`. `Create` validates the OCI bundle and prepares a private ext4 drive.
`Start` boots a jailed microVM with `--guest-exec`, sends a generated OCI config over vsock and connects
independent stdin, stdout and stderr streams. runc executes argv inside the mounted rootfs.
The console remains available for boot and runtime diagnostics.

The shim supports init and exec lifecycle, terminal resize, stdin EOF, signals and exit status (ADR 0006).
`make systemvm-shim-suite` checks 22 lifecycle cases; `make systemvm-exec-suite` adds 20 exec cases (including `exec_ports_reused`).
See [shim/README.md](../../shim/README.md) for interfaces, protocol and limits.


## Block-first rootfs preparation (GH #24)

The shim validates every bundle before mounting (`shim/internal/bundle`: config, process, cwd, root, mounts;
errors carry a reason and a hint) and prepares the root drive block-first: the overlay mount's lower-layer
chain is the cache key, `/var/lib/vesper/rootfs-cache/<key>.ext4` is built once per chain with a `.sha256`
sidecar and verified on every reuse, and each task gets a private copy as `<bundle>/rootfs.ext4`. A bundle whose
rootfs is a plain directory (no snapshot mounts) is the documented fallback: built per task, never cached. The
record `<bundle>/vesper-rootfs.json` (`strategy`, `cached`, `key`, `lower`, `sha256`, `bytes`, `build_ms`,
`fallback`) is what `vesper-ctr meta NAME` prints; `vesper-ctr cache` lists the cache. `make systemvm-bundle-suite`
runs the GH #24 checklist (15 steps: a two-layer image built from the trivial one boots and reads its second
layer, two tasks from the chain share key and digest with `cached=true`, one drive per chain, the layered
chain reuses the base snapshot) into `run/systemvm/bundle-report.json`. Limits: TD-035.


## Shim restart resilience (GH #25)

containerd 2.1 reconnects to a live shim through the bootstrap record it keeps in the bundle, so a task survives
a containerd restart with its microVM untouched. For the shim's own death the shim writes
`<bundle>/vesper-task.json` on every transition (created, running, stopped, deleted, with the VMM pid and exit),
and containerd's `delete` of the dead shim reconciles from it: real exit status for a finished task, 137 for a
running one, and `vesper-microvm cleanup` in every case. `vesper-ctr shim-pid|kill-shim|wait-gone|state-file|
inflight-start|inflight-result` drive the scenarios and `make systemvm-restart-suite` runs the GH #25 checklist
(18 steps: SIGKILL containerd with a running task and find it RUNNING with the same pid after respawn, kill and
delete it; SIGKILL a shim and see the task gone, the microVM EXITED and the jail CLEAN; an in-flight
`ctr run --rm` across a restart fails with EOF and leaves nothing) into `run/systemvm/restart-report.json`.


## MicroVM vsock transport (GH #23)

`vesper-microvm launch ID --vsock` attaches a Firecracker vsock device (guest CID 3) whose host side is the
Unix socket `<jail_base>/firecracker/ID/root/v.sock` (`/srv/jailer` for `ctr` / tmpfs, or `/var/lib/vesper/state/microvm/jailer` for Docker `--ctrns` tasks on the data disk); a connection sends `CONNECT <port>\n` and gets `OK <port>`,
the same preface as the launcher bridge. The initramfs carries the guest transport modules and the init loads
them (`VESPER-VSOCK-OK`); `status ID` shows `vsock=present`. `vesper-microvm --guest-exec` now uses this transport for runc sessions (ADR 0006).
The shim sends OCI configs separately from the ext4 drive and connects three stream ports.
`make systemvm-exec-suite` checks stdin, separated output, terminal resize, exec and signals.
The [shim contract](../../shim/README.md) describes lifecycle and protocol details.


## `vesperd` microVMs (ADR 0007, slice 3)

`vesperd`'s backend in the System VM is `vesper-vesperd` (overlay, `usr/local/bin`), reached through three agent
verbs. `LAUNCHAPI <id> [ceiling] [stage=SRC:DEST|tap=NAME|tapaddr=NAME:ADDR/PREFIX|net=none|net=nat]...` refuses without the data disk (`ERR data disk not in use`),
runs `vesper-microvm prepare`, copies the kernel and initramfs into
`/var/lib/vesper/state/vesperd/jailer/firecracker/<id>/root` as `/Image` and `/initrd.gz`, stages each `stage=` token
into that fresh jail (next section), creates the network namespace `/run/vesper/vesperd/netns/<id>` with `lo` and
one tap per `tap=` token (busybox `tunctl -u vesperd-jail`, up, no uplink; CE-0010), and starts `jailer --id <id>
--uid 20000 --gid 20000 --chroot-base-dir /var/lib/vesper/state/vesperd/jailer --netns /run/vesper/vesperd/netns/<id> --parent-cgroup vesper-vms/vesperd --cgroup-version 2 --cgroup pids.max=256 --cgroup
memory.max=<ceiling> -- --api-sock /run/firecracker.socket`, with no configuration file, so the microVM is built from
API requests. It replies `READY <id> pid=<n> firecracker_version=<v>` once the API socket exists, or `ERR <reason>`
and closes. The connection is then the lease: when the client closes it, the agent stops Firecracker (SIGTERM, 3 s,
SIGKILL) and removes the jail, the cgroup `/sys/fs/cgroup/vesper-vms/vesperd/<id>`, the network namespace and the record
`/run/vesper/vesperd/leases/<id>`; when Firecracker exits, the agent does the same and closes the connection.
`FCAPI <id>` replies `OK` and relays bytes to the API socket. `VESPERD <args…>` runs the helper's inspection
commands (`status`, `isolation`, `files`, `memory`, `net`, `list`, `log`, `reap`), `stage`, `store-list`, `store-rm`, and test hooks with the buffered reply of the other guest
tools. The `vesper-vesperd-reaper` service runs a reaper pass every 10 s. Values and their reasons are in the
[ExecPlan](../exec-plans/completed/2026-11-12-GH156-vesperd-backend-a.md#values).

`make systemvm-launchapi-suite` (`systemvmctl control launchapi-suite`) boots a microVM through the API (`PUT
/machine-config`, `PUT /boot-source`, `PUT /actions` `InstanceStart`) and checks `GET /` before and after, the
three teardown paths, the reaper and the id checks, 20 steps, into `run/systemvm/launchapi-report.json`. On
2026-11-12 (M3 Pro): 20/20; `READY` 0.2 s after the jailer started (1.4 s on the first launch after boot), teardown
about 0.5 s after the lease closed, a SIGKILLed lease shell's microVM reaped within one interval.

Since slice 5 the jails are on the data disk (above).


## runc sessions inside microVMs (GH #23, ADR 0006)

The current shim replaces the kernel-command-line and console-log execution path with private runc sessions.
Legacy `vesper-workload --cmd` probes still use their original console path.
The new shim supports terminal tasks, stdin EOF, separated stdout/stderr, exec, signal delivery and resize.
`vesper-microvm launch ID --rootfs PATH --runc-smoke` provides the prerequisite proof.
`make systemvm-exec-suite` writes `run/systemvm/exec-report.json`.
Pause and resume use `runc pause` and `resume` in the guest (D-090); the shim refuses task checkpoint and restore (D-114).
