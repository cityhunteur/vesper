---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: how-to
audience: operators
---

# System VM bring-up

How to fetch the pinned Alpine System VM image, build the overlay and launcher, boot the System VM, expose the Docker ingress and published ports, and run `vesperd --backend systemvm`. For guest overlay internals see [System VM overlay](../internals/systemvm-overlay.md); for lock file schemas see [Formats and locks](../reference/formats-and-locks.md); for hardware suite inventories see [Testing](../contribute/testing.md).

## Pinned image

`docs/specs/systemvm-image.lock.yaml` names the upstream release (Alpine Linux 3.22.8 `virt` ISO for `aarch64`,
kernel `6.12.115-0-virt`), its URL and SHA-256, the two ISO members that are used and how each is unpacked, the
boot media, the kernel command line, the console ready pattern, and `expected_image_id`. The lock is parsed only in
Rust (`systemvm::load_image_lock`, `deny_unknown_fields`); the shell never interprets the YAML.

- Kernel: `boot/vmlinuz-virt` is a Linux EFI zboot PE (`MZ..zimg`) wrapping a gzip payload, which
  Virtualization.framework cannot start. `scripts/systemvm/unpack-zboot.py` extracts the raw ARM64 `Image`
  (`build/systemvm/Image-virt`); both the member and the unpacked file are digest-pinned.
- Initramfs: `boot/initramfs-virt` is used as is (`build/systemvm/initramfs-virt`).
- Boot media: the ISO itself is copied to `build/systemvm/` and attached read-only as the first virtio block
  device, so the initramfs finds its modloop and apks offline and boots to a login prompt. Persistent state lives on
  the attached data disk ([Persistent data disk](#persistent-data-disk-gh-164)).
- Boot: `kernel_cmdline` is the ISO's grub line with the console moved to the virtio console (`console=hvc0
  modules=loop,squashfs,sd-mod,usb-storage`); `ready_pattern` is `login:`; `max_boot_ms` is the agreed boot-time
  threshold (5000, 2026-11-06), checked by boot smoke against the launcher's `ready` time.
- Probe (`boot.probe`): after the login prompt the launcher logs in as `root` (the live ISO has no password),
  waits for `/run/vesper/net-ready` (`eth0` configured by DHCP from the Virtualization.framework NAT by the
  detached `vesper-services` unit), pings the default gateway
  (`VESPER-NAT-OK`), waits for `/run/vesper/packages-ready` and checks that `socat`, `containerd` and `dockerd`
  are installed (`VESPER-EXTRAS-OK`), prints `VESPER-PROBE-OK` and runs `poweroff`, so every boot proves NAT and
  the overlay from inside the guest and ends with a clean shutdown. Markers are split in the typed commands
  because the console echoes input.


## Nested virtualization and backend selection (GH #17)

Backend A runs stock Firecracker under KVM inside the System VM, which needs nested virtualization: macOS 15 or
later on an Apple M3 or later. `build/vmlauncher/vesper-vmlauncher --host-capabilities` prints the host facts
(`api_available`, `nested_virtualization_supported`, `virtualization_supported`, `macos`, `chip`, `model`) and
`cargo run --bin systemvmctl -- backend-select [--policy auto|require|off]` turns them into a selection:
`backend-a` with `nested_virtualization: true` when supported; otherwise `backend-b` (`implemented: false`) with
diagnostics naming the missing requirement, or an error under `require`. The lock's `boot.nested_virtualization`
(`auto`) flows into the launch config; the launcher enables `VZGenericPlatformConfiguration.isNestedVirtualizationEnabled`
accordingly, prints a `platform` status line (`"nested_virtualization":"enabled|unsupported|off"`), and under
`require` exits 3 with the same diagnostic. In the guest the probe prints `VESPER-KVM-OK` or `VESPER-KVM-ABSENT`
and `HEALTH` carries `kvm`. CI runs the probe and the selection on GitHub's M-series runner, which lacks nested
virtualization, so the fallback path is exercised on every change.


## Commands

0. Everything below in one go: `make systemvm-prepare` (fetch, overlay, launch config, launcher).

1. Fetch and verify the pinned image (first run downloads about 80 MB; later runs reuse `build/systemvm/cache/`):
   `make systemvm-fetch` (wraps `scripts/systemvm/fetch-image.sh [LOCK]`), which runs `systemvmctl lock-env`,
   downloads the ISO with `curl --retry 3`, checks its digest, extracts the two members with `bsdtar` and checks
   their digests, unpacks the kernel, copies the ISO as boot media, and runs `systemvmctl verify-image`, which
   checks the three final digests and the `image_id` and writes `build/systemvm/image-manifest.json`.

2. Build the overlay and derived initramfs: `make systemvm-overlay` (`scripts/systemvm/fetch-packages.sh` then
   `scripts/systemvm/build-overlay.sh`).

3. Generate the NAT-default launch configuration from the lock:
   `make systemvm-launch-config` (runs `systemvmctl launch-config --from-lock --dir build/systemvm`), which writes
   `build/systemvm/launch-config.json` with the kernel, the derived initramfs, boot media, command line and ready
   pattern, and attaches the persistent data disk, creating it on first use
   ([Persistent data disk](#persistent-data-disk-gh-164)).
   Explicit inputs: `cargo run --bin systemvmctl -- launch-config --kernel <path> [--initrd <path>] [--rootfs <path>]
   [--boot-media <path>] [--cmdline <text>] [--ready-pattern <text>] [--data-disk <absolute path>] --console-log run/systemvm/console.log --out
   build/systemvm/launch-config.json`. With no `--cmdline` the line is `console=hvc0`, plus ` root=/dev/vda rw`
   (or `/dev/vdb` behind boot media) when a rootfs is given.

4. Build and sign the launcher (macOS, Xcode command line tools):
   `make vmlauncher-build` (`scripts/macos/build-vmlauncher.sh`), output `build/vmlauncher/vesper-vmlauncher`.

5. Boot repeatedly and record diagnostics:
   `make systemvm-boot-smoke` (`scripts/systemvm/boot-smoke.sh [ITERATIONS] [TIMEOUT] [COMMAND] [ARGS]`, defaults
   5 boots, 60 s each, through the launcher with `--config build/systemvm/launch-config.json`; `MAX_BOOT_MS` in the
   environment overrides the lock's threshold). Each iteration boots the VM to the ready pattern, runs the probe
   and waits for the guest to power off. Outputs: `run/systemvm/console.log` (last boot), `run/systemvm/boot.log`
   (one `result=… duration_ms=… boot_ms=…` line per iteration plus the launcher's `stdout=` JSON lines) and
   `run/systemvm/boot-report.json` (`iterations`, `successful`, `failed`, `failures`, `durations_ms`,
   `max_duration_ms`, `mean_duration_ms`, `boot_ms`, `max_boot_ms`, `max_boot_allowed_ms`). An iteration fails when
   the launcher exits non-zero or `boot_ms` exceeds the threshold. On 2026-11-06 a MacBook Pro (M3, macOS 27.0.1)
   reached the login prompt in about 1.05 s and finished the probe and power-off in about 3.5 s per iteration;
   with the overlay installing 19 packages the login prompt appeared at about 2.2 s (32 packages on 2026-11-14: about 2.9 s) and the full probe (NAT,
   packages, agent, services) plus power-off takes about 7 s.

6. Re-verify the fetched files or digest explicit ones into a manifest:
   `make systemvm-build` (no arguments re-runs `verify-image`; `scripts/systemvm/build-image.sh KERNEL [INITRD]
   [ROOTFS]` digests explicit files with `systemvmctl build`).


## Make targets

- `make systemvm-prepare` (= `systemvm-fetch`, `systemvm-overlay`, `systemvm-launch-config`, `vmlauncher-build`),
  `make systemvm-boot-smoke`, `make systemvm-build`.

Each wraps a script under `scripts/systemvm/` or `scripts/macos/`. `make` does not forward arguments, so invoke the
script directly to override. The scripts must be run from inside the crate tree; see
[docs/reference/scripts-and-make-targets.md](../reference/scripts-and-make-targets.md).


## Reproducibility

`image-manifest.json` contains SHA-256 digests for the kernel, the initramfs or rootfs, and the boot media, plus a
stable `image_id` (`sha256("<kernel>:<rootfs or empty>:<initrd or empty>:<boot media or empty>")` over the hex
digests), `schema_version` `"2"` and the raw input paths. Two manifests built from identical bytes at different
paths share `image_id` but are not byte-identical. The `System VM Image` workflow
(`.github/workflows/systemvm-image.yml`) runs `make systemvm-fetch`, `make systemvm-build` and
`make systemvm-launch-config` on Linux (after installing `libarchive-tools` for `bsdtar`), asserts the manifest
`image_id` equals the lock's `expected_image_id`, and uploads both JSON artifacts; its `launcher-build` job builds
and signs the launcher on macOS. GitHub's macOS runners are VMs without nested virtualisation, so boot evidence is
produced on developer hardware and attached to the issue (`run/WOR-27/systemvm/`).


## Bumping the pinned image

1. Read the new release's `latest-releases.yaml` under
   `https://dl-cdn.alpinelinux.org/alpine/<branch>/releases/<arch>/` (flavor `alpine-virt`) and update
   `source.url`, `source.sha256`, `source.size_bytes`, `source.published`, `release`, `branch`, `kernel_version`,
   `boot_media.file` and `boot_media.sha256` (equal to `source.sha256`) in the lock.
2. Extract `boot/vmlinuz-virt` and `boot/initramfs-virt` once (`bsdtar -xf <iso>`), compute their SHA-256 into
   `member_sha256`; run `python3 -I scripts/systemvm/unpack-zboot.py boot/vmlinuz-virt Image-virt` and put the
   result's SHA-256 into `artifacts.kernel.sha256` (`artifacts.initrd.sha256` equals its `member_sha256`).
3. Check `boot/grub/grub.cfg` on the ISO for a changed `modules=` list and update `boot.kernel_cmdline`.
4. Run `make systemvm-fetch`; it fails on `expected_image_id`. Copy the printed `image_id` into the lock and rerun.
5. Check that the probe still matches the guest (root login without password, `udhcpc`, `ip`, `ping`,
   `poweroff` in the live image) and that `max_boot_ms` still holds.
6. Run `cargo test systemvm`, `make systemvm-launch-config`, `make systemvm-boot-smoke`, then record the bump in
   the milestone log.


## Persistent data disk (GH #164)

The System VM's root is a tmpfs, but its state lives on a data disk: a raw image on macOS that the guest formats
as ext4. What persists across `make systemvm-down` and `make systemvm-up`: `/var/lib/docker` (images, containers,
volumes), `/var/lib/containerd`, and the Vesper state directories `/var/lib/vesper/rootfs`,
`/var/lib/vesper/rootfs-cache` (the microVM root-drive cache), `/var/lib/vesper/workloads` and
`/var/lib/vesper/state`. What does not: the packages, which are still reinstalled into the tmpfs root on every
boot, and anything else outside those directories, such as task bundles under `/run/containerd` and bare `ctr` jails
under `/srv/jailer` (TD-025). Docker `vesper` (`--ctrns`) jails and container root drives live on the data disk under
`/var/lib/vesper/state/microvm/{jailer,drives,volumes}`, and `vesperd` jails live under
`/var/lib/vesper/state/vesperd/jailer`; the first mount of each boot sweeps stale jails (`vesper-vesperd sweep`,
`vesper-microvm disk-sweep`), while container drives, named volumes, and `vesperd`'s snapshot store
`/var/lib/vesper/state/vesperd/store` survive a reboot (ADR 0007 slice 5, ADR 0011; `make data-disk-suite`, step
`vesperd_store_survives_jails_swept`).

- Creation: `make systemvm-launch-config` (`scripts/systemvm/generate-launch-config.sh`, from-lock mode) uses
  `VESPER_DATA_DISK`, default `run/systemvm/data.img`; a relative path is taken from the repository root. A
  missing image is created sparse with `VESPER_DATA_DISK_GIB` GiB (default 64) and mode 0600; an existing image is
  never changed. The script passes `--data-disk <absolute path>` to `systemvmctl launch-config`, which sets
  `data_disk_path` in the launch config and appends `vesper_data=/dev/vdX` to the kernel command line: the next
  virtio block device after the boot media and the rootfs, `/dev/vdb` with the pinned image. The launcher attaches
  the image writable, with cached access and full synchronisation, and exits 3 when the file is missing.
- First boot and later boots: `vesper-services` runs `vesper-data mount` before it starts containerd and dockerd.
  An empty disk is formatted ext4 with label `vesper-data` (lazy init, about a second); a disk labelled
  `vesper-data` is mounted without formatting. The disk is mounted at `/var/lib/vesper-data` and each persistent
  directory is bind-mounted onto it. The console shows `vesper: DATA formatted /dev/vdb` or
  `vesper: DATA mounted /dev/vdb`. When the services stop, `vesper-data stop` syncs and unmounts the disk.
- Refusal: a disk with any other filesystem or label is never formatted. The console shows
  `vesper: DATA refused <dev> <reason>` (for example `foreign:ext4:other-label`) and the System VM keeps its state in
  tmpfs, as before GH #164; Docker still works but nothing survives the next reboot.
- Status: `cargo run --bin systemvmctl -- control data status` prints the outcome of the last mount
  (`DATA formatted|mounted <dev>`, `DATA absent` or `DATA refused <dev> <reason>`, kept in `/run/vesper/data-state`)
  and, while the disk is mounted, `used=` and `avail=` in KiB.
- Reset: stop the System VM (`make systemvm-down`), delete the image
  (`rm run/systemvm/data.img`), then `make systemvm-launch-config` and `make systemvm-up`. This deletes every image,
  container, volume and cached root drive; the next boot formats a new disk.
- Turn it off: `VESPER_DATA_DISK=none make systemvm-launch-config` writes a config without a data disk; the guest
  prints `vesper: DATA absent` and keeps everything in tmpfs (the behaviour before GH #164). The tmpfs has about
  600 MiB free, too little for large images such as the upstream Firecracker test container.
- Space: the image is sparse, so it uses only what the guest has written (about 18 MB on macOS after formatting a
  64 GiB image). `vesper-data trim` and the shim's direct `fstrim` after drive removals reclaim freed blocks (`D-134`);
  the bare-`ctr` rootfs cache is not automatically pruned (`TD-035`), while the Docker lower-layer drive cache is
  bounded at 8 entries / 512 MiB. A larger apparent size applies only to a new image.

`make data-disk-suite` (`scripts/systemvm/data-disk-suite.sh`, 10 steps; needs `make docker-up`) restarts the System
VM itself four times and leaves it running on the default disk. It checks that the disk is in use and holds the
state directories, that the second boot mounts without formatting, that an image, a stopped container and a named
volume survive a reboot, that the launcher is ready within 5000 ms with the disk mounted, that a disk relabelled
by the suite is refused and keeps its label, and that Docker works with the disk refused. It writes
`run/systemvm/data-disk-report.json`. On 2026-11-11 (M3 Pro): 9/9, ready in 2.7 s with the disk mounted.

With the disk the upstream Firecracker test container (`public.ecr.aws/firecracker/fcuvm`, 1.31 GiB compressed for
arm64) has room to be pulled, which the CE-0001 feasibility run needs (decision D-017).


## Docker ingress (GH #15)

`make docker-up` (`scripts/systemvm/docker-up.sh`) starts `vesper-proxy --listen run/vesper/docker.sock --upstream
vsock://3:2375 --vsock-socket-dir run/systemvm/vsock --validate-upstream` detached (pid and log under
`run/vesper/`), after checking that the bridge socket exists. In the guest, `vesper-docker-relay` (supervised `socat` invoking `vesper-docker-relay-conn`, which checks `vsock_host_only` and execs `vesper-stream-relay unix /var/run/docker.sock`, `TD-093`) forwards that port to the Docker daemon, so
`DOCKER_HOST=unix://$PWD/run/vesper/docker.sock docker version` reaches Docker 28 inside the VM. The listen socket
is created with mode 0600 (`--listen-mode`). `make systemvm-trivial-image` builds `build/systemvm/trivial-rootfs.tar`
(busybox and musl from the pinned ISO, deterministic) and `make docker-smoke` runs the GH #15 checklist: socket
exists and is owner-only, `docker version`, `docker info`, `docker import` of that tarball, `docker run … echo`,
no other host sockets under `run/`, and a refused `CONNECT` to a guest port without a listener; it writes
`run/systemvm/docker-smoke-report.json`. `make docker-down` sends SIGTERM to the proxy and removes the socket.
On 2026-11-06 (M3): 7/7, the container printed `vesper-container-ok`.

The packaged canonical path from the issue, `/var/run/vesper/docker.sock`, is Intended: it needs root; pre-release
`launchd` and Homebrew templates live under `packaging/` (`TD-046`, `TD-121`).


### Published ports (GH #28, ADR 0005)

`make docker-up` starts `vesper-proxy` with `--publish-ports`: the publisher follows container events on the
Docker API, reconciles running containers at start, listens on loopback (`127.0.0.1:<host port>`, or `0.0.0.0:<host port>`
with loopback-peer filtering for ports `< 1024`, `D-126`) for every TCP and UDP (`D-077`) `-p`
binding and forwards each connection or UDP stream through the bridge (`CONNECT 2400`, then `PORT <n>` or `UDP <n>`)
to the guest's `vesper-port-relay`, a supervised `socat` invoking `vesper-port-relay-conn` (`vesper-stream-relay tcp`
for TCP, `vesper-udp-relay` for UDP) that connects to the guest loopback port dockerd published. `run/vesper/ports.json`
lists the path, the gateway and every mapping (`listening`, `conflict` when the macOS port is taken, `unsupported` for
a non-loopback host ip) and the proxy log names binds and releases. `make ports-suite` runs the GH #28 checklist
(21 steps) into `run/systemvm/ports-report.json`. The launcher ignores SIGPIPE since this slice: a proxy dying with a
live bridge stream used to take the VM down.


### Bind mounts over virtio-fs (GH #29)

`VESPER_SHARES="/abs/path /other:ro /third:nowatch" make systemvm-launch-config` (or `systemvmctl launch-config --share`) adds
`shared_directories` to the launch config; the launcher attaches one virtio-fs device per entry (tags
`share0`, `share1`, …) and `up.sh` asks the guest (`vesper-share mount TAG PATH ro|rw` through the agent) to mount
each tag at the same absolute path, so `docker run -v /abs/path:/x` from macOS binds the host directory. No
share is configured by default. Semantics, recorded by `make binds-suite` (25 steps, `run/systemvm/binds-report.json`; developer hardware only, never in CI):
host files appear owned by uid 0 in the guest, guest writes appear on the host owned by the sharing user, `chmod`
round-trips, `chown` is ignored, read-only is enforced by the share flag and by `:ro`, host edits are visible on
the next access, inotify fires for guest writes and, on watched read-write shares, for host edits (below), and a
`-v` path outside the configured shares is a path in the System VM: one that exists there is bound as it is, and one that does not is refused (ADR 0010; Docker would otherwise create it for the container). `make systemvm-up-shares` boots with the three suite shares (read-write watched, read-only, read-write `:nowatch`).

Host edits and inotify (GH #150). virtio-fs tells the guest kernel nothing about host-side edits, so the launcher
watches every read-write share with FSEvents (`"watch": true` in the launch config; `PATH:nowatch` opts a share
out) and writes each changed path to the guest's sink, `vesper-share notify` on guest vsock port 2401. The sink
replays each path in three steps: an atime-only set (`touch -c -a -r P P`), whose reply refreshes the guest's
cached attributes; an mtime-only set (`touch -c -m -r P P`), which makes the guest kernel emit `IN_MODIFY` for
containers watching the bind mount; and, only if the file's size changed between the two, `touch -c -m P`
(reason `raced`). The replay never changes contents. It leaves the host mtime equal to the last host write,
except that a host write landing between the two sets gets the time of the replay (never older than the write),
and a same-size overwrite inside that window (about a millisecond) is not detected and can keep the previous
write's mtime. The replay sets the host atime to the guest's cached atime, which can move it backwards, and
changes the ctime ([threat-model.md](../security/threat-model.md)).

The watcher never waits for the guest. Writes to the sink are non-blocking, in batches of 1,000 lines; when the
sink is not reading, the watcher tries again every 50 ms. It keeps up to 100,000 unsent lines; beyond that it
drops the oldest lines not yet on the wire and forgets them, so a later edit of the same path is sent again. A
failed connect or write is retried every 2 s. When FSEvents reports dropped events, the watcher walks the
reported directory (at most 50,000 entries) and sends what was modified in the last 60 s. Files stay current on
access throughout, and SIGTERM and guest shutdown do not wait for the sink.

Launcher output for the watcher:

- Status line `"status":"share-watch"` (`"watched":N,"port":2401`) once the FSEvents stream runs, or
  `"status":"share-watch-failed"` when the stream cannot start; the VM runs either way.
- stderr `share-watch: connected to guest port 2401 (connection N)` each time the sink answers,
  `share-watch: write to guest port 2401 failed (…); reconnecting` when it goes away, and
  `share-watch: FSEvents dropped events under <path>; rescan found <n> recently changed path(s)` for each rescan.
- Status line `"status":"share-watch-summary"` before `terminating` or `stopped`, with the counters
  `forwarded= sent= echoes= ignored= dropped= connects= stalls= rescans= queued=`
  ([reliability.md](../operate/reliability.md#share-watcher-gh-150) explains each).

What a container sees differs from a native Linux file system. TD-038 holds the complete list; the main points:
a host create is `IN_MODIFY`, not `IN_CREATE`; a host delete or rename is `IN_MODIFY` on the parent
directory; there is no `IN_CLOSE_WRITE` and no `IN_ATTRIB` for a host `chmod`; deletes, renames away and
directory deletes directly in a share's root directory, and all edits on read-only shares, produce nothing; a
container's own write to a watched share gives one extra `IN_MODIFY`; a watch on a single file does not follow
a host atomic save; and a watcher that adds watches only on `IN_CREATE` (`inotifywait -r`) does
not follow a directory created on the host after it started. Watchers that rescan a directory when it changes
(chokidar) see `change`, `add` and `unlink`; Go `fsnotify` reports `WRITE` for the file on create, append and
save and `WRITE` for the directory on rename and delete, never `CREATE`, `REMOVE` or `RENAME`. For `vesper`
microVMs, bind mounts travel through each microVM's sandboxed `vesper-unfs` NFSv3 server (`ADR 0009`) and host-edit
events reach the guest via `vesper-unfs fanout` over microVM vsock port `1026`.

Checks without a VM: `make share-notify-selftest` (the sink's path policy, 20 checks, Linux CI) and
`make share-watch-selftest` (the watcher's decisions, delivery, reconnect, the queue limit and exit under a
stalled sink, 20 checks, macOS CI). `vesper-vmlauncher --watch-dry-run DIR` prints the paths the watcher would
send; with `--watch-sink-socket PATH` it sends them to a Unix stream socket as it would to the guest (self-test
only), and `VESPER_SHARE_WATCH_PENDING_LIMIT` lowers the queue limit (minimum 2,000). In both modes SIGTERM
prints `SUMMARY <counters>`. `systemvmctl control share touch PATH` replays one path by hand.


### DNS and network defaults (GH #30)

Containers on the default bridge inherit the System VM's resolver, which DHCP sets to the NAT gateway
(`nameserver 192.168.64.1`); user-defined and compose networks use dockerd's embedded DNS (`127.0.0.11`), which
answers service names and aliases and forwards everything else to that resolver. The System VM's network mode is
`nat` from the image lock and dockerd runs with its default bridge and address pools, so the defaults are the
same on every boot. In a mapped boot that resolver is the System VM's DNS forwarder (`vesper-dns` on `169.254.79.1`, TD-039, D-117):
`/etc/resolv.conf` names it, and the DHCP client writes the resolvers it is given to `/etc/resolv.conf.upstream`
(`etc/udhcpc/udhcpc.conf`). The forwarder answers `host.docker.internal` and `gateway.docker.internal` with the NAT
gateway, answers an AAAA question with no data while the System VM has no IPv6 default route, and passes the rest
on. When it does not answer at boot, `/etc/resolv.conf` is a link to the upstream file and HEALTH reports
`"dns":"off"`; a forwarder that stops later is respawned, and HEALTH reports `"dns":"down"` meanwhile. Caveat: with an
IPv6 default route the resolver returns IPv6 addresses although containers have no IPv6 route (clients fall back to
IPv4, as on Linux). `make dns-suite`
(`scripts/systemvm/dns-suite.sh`) runs the GH #30 checklist (19 steps) from macOS
into `run/systemvm/dns-report.json`.


### Cross-architecture containers (GH #39)

The packages lock pins `qemu-x86_64`; `vesper-binfmt` (OpenRC, default runlevel) mounts `binfmt_misc` and
registers it for x86-64 ELF with flags `OCF` (fix-binary: the interpreter is opened at registration, so
containers need no qemu in their rootfs). `docker run --platform linux/amd64 …` from macOS then runs emulated;
`vesper-arch status` lists the native arch and the registered interpreters, `vesper-arch mode linux/<arch>`
answers `native`, `emulated:qemu-x86_64` or `unsupported (…; supported: aarch64 native, x86_64 emulated)`
(`systemvmctl control arch …` from the host). Caveat: `docker run --platform` on an existing tag re-tags that
reference with the foreign variant; use a separate reference for foreign platforms. `make crossarch-suite`
runs the GH #39 checklist (9 steps, incl. a native-vs-emulated timing of a shell loop) into
`run/systemvm/crossarch-report.json`; the workflow suite's amd64 step is required since this landed.


## `vesperd --backend systemvm` (ADR 0007, slice 4)

`vesperd --backend systemvm --id <id> [--socket PATH] [--memory-max BYTES]` uses the verbs above from macOS. It reads
the bridge path and agent port from `build/systemvm/launch-config.json` (or `--bridge` and `--agent-port`), takes
`<socket>.lock` and refuses a live socket, sends `LAUNCHAPI <id> [ceiling] [tokens]...`, and refuses to serve unless `READY`
names the vendored swagger's `info.version` (1.16.0). `ERR busy <id>` is retried for 15 s, one reaper interval
plus a teardown, then refused. It then binds the socket (0600) and relays each client connection over its own bridge
connection (`CONNECT 1024`, the greeting, `FCAPI <id>`, `OK`) with `proxy::serve`. The bounds and their reasons are
in the [ExecPlan](../exec-plans/completed/2026-11-12-GH156-vesperd-backend-a.md#values); CE-0007 records what a client
can observe.

    make systemvm-up
    cargo run --bin vesperd -- --backend systemvm --id vm1 --socket run/vm1.sock &
    curl --unix-socket run/vm1.sock http://localhost/      # {"id":"vm1","state":"Not started",…}
    curl --unix-socket run/vm1.sock -X PUT http://localhost/boot-source \
      -d '{"kernel_image_path":"/Image","initrd_path":"/initrd.gz","boot_args":"console=ttyS0 reboot=k panic=1 pci=off rdinit=/init"}'
    curl --unix-socket run/vm1.sock -X PUT http://localhost/actions -d '{"action_type":"InstanceStart"}'
    kill %1                                                # SIGTERM: the microVM stops, the socket is removed

Paths in requests are paths inside the jail. Before `LAUNCHAPI`, `vesperd` refuses to start unless `DATA status`
reports the data disk `formatted` or `mounted`. `vesperd` lives as long as its microVM: SIGTERM or SIGINT stops the microVM and exits 0; a SIGKILL of
`vesperd` closes the lease through the kernel, so the agent stops the microVM, but leaves the socket file (the next
`vesperd` on the path replaces it); when Firecracker exits or the System VM goes away, `vesperd` removes its socket
and exits 1. `make systemvm-vesperd-suite` (20 steps, `run/systemvm/vesperd-report.json`) checks each of these
through the socket. On 2026-11-12 (M3 Pro): listening 0.4 s after start (1.9 s on the first launch after
boot), a SIGTERM stop in 56 ms, `vesperd` exiting 1 s after Firecracker was killed (the lease poll).


## Staging, the store and snapshots (ADR 0007, slice 5)

A request names jail paths, so files reach the jail through `vesperd`:

- `vesperd --backend systemvm --id ID --stage SRC:DEST …` (repeatable, at most 16) stages each file into the fresh
  jail before Firecracker starts. `SRC` is `share:/PATH` (an absolute macOS path inside a share of the launch
  configuration) or `store:NAME`; `DEST` is a jail path. Store files named `*.mem` or `*.vmstate` are hard-linked,
  root-owned and read-only; everything else is copied and owned by uid 20000.
- `vesperd stage [--id ID] SRC DEST` copies while the microVM runs: `SRC` is also allowed to be `jail:/PATH`, and
  `DEST` to be `store:NAME`. It never links and never overwrites. Exit 0 prints `STAGED SRC DEST copy bytes=N`;
  exit 1 is a refusal in the System VM (the reason on stderr); exit 2 is a bad form, refused before connecting.
- `vesperd store list` prints `STORE NAME bytes=N links=L` lines and `FREE avail=N reserve=N store=N quota=N`;
  `vesperd store rm NAME` removes one file (a jail that has it linked keeps its link). The store holds at most 25% of
  the data disk (TD-053): a copy into it that would pass the quota is refused with `store quota: …`, and nothing is
  ever removed from the store automatically.

The rules (uid 20000 for jail-side reads and writes, no symlinks, a free-space reserve) are in
[threat-model.md](../security/threat-model.md). A snapshot cycle from macOS, with a share at `$PWD/run/vesperd-share`
(`make systemvm-up-snapshot`):

    cargo run --bin vesperd -- --backend systemvm --id vm1 --socket run/vm1.sock &
    # … boot, then PATCH /vm Paused and PUT /snapshot/create {"snapshot_path":"/s.vmstate","mem_file_path":"/s.mem"}
    cargo run --bin vesperd -- stage --id vm1 jail:/s.mem store:s.mem
    cargo run --bin vesperd -- stage --id vm1 jail:/s.vmstate store:s.vmstate
    kill %1
    cargo run --bin vesperd -- --backend systemvm --id vm2 --socket run/vm2.sock \
      --stage store:s.mem:/s.mem --stage store:s.vmstate:/s.vmstate &
    # PUT /snapshot/load {"snapshot_path":"/s.vmstate","mem_backend":{"backend_type":"File","backend_path":"/s.mem"}}
    # then PATCH /vm Resumed

A `PUT /snapshot/create` onto a linked file fails with Firecracker's own 400 (`Permission denied`), where upstream
overwrites (CE-0008); write a new snapshot to new paths. `make systemvm-snapshot-suite` (27 steps,
`run/systemvm/snapshot-report.json`; needs the share) runs that cycle with a guest that keeps a random token in
memory (`vesper_mark=1` on the kernel command line), each staging refusal, and a timed create of a 640 MiB guest
with 512 MiB dirtied (`vesper_fill_mib=512`) under the default 640 MiB ceiling. On 2026-11-12 (M3 Pro): 23/23; the
256 MiB create in 156 ms, its memory file copied into the store in 732 ms, the load in 5 ms, the 640 MiB create in
1.2 to 1.7 s.

