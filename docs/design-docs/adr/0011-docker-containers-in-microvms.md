---
status: accepted
owner: cityhunteur
last_reviewed: 2026-12-11
---

# 0011. Docker containers in microVMs: the `vesper` runtime taking over dockerd's network namespace

Date: 2026-11-22. Supersedes: none. Superseded by: none. Amended: `D-120` (named volumes), `D-133` (warm standby pool),
`D-134` (thin drives & lower-layer cache), `D-136` (`VESPER_DNS_REPLY` & `tc` prio 1–3), `D-140` (`vesper` promoted to
`dockerd`'s default runtime, 2026-12-11). Amends [ADR 0009](0009-shares-into-microvms-over-nfs.md)
(where Firecracker runs and how it reaches the share server) and [ADR 0010](0010-no-container-is-systemvm-root.md)
(the runtime allow-list). Follows the B1 spike (`run/B1/findings.md`, a working paper) and the owner's decisions of
2026-11-22 (D-066). Revised the same day after EGM (design, codebase, readiness, scope), a council (security,
reliability) and a pre-review of the threat table by a reviewer of another model family
(`run/egm/ADR-0011-review.md`); a judge confirmed the revision, and it is accepted under the owner's decision of
2026-11-22 (D-066, D-068).

## Context and problem

design-v0 requires that each Docker container runs in its own Firecracker microVM (hard requirement) and
names it "Next work" step 2 (GH #53). When this ADR was written (2026-11-22), `docker run` from macOS gave a `runc`
container in the System VM (`vesper-runc` was `dockerd`'s default runtime in `vesper-containers`, and `vesper-authz`
refused other runtimes). Slices 1–5 shipped as an opt-in `--runtime vesper` first (`D-066`); on 2026-12-11 (`D-140`,
Gate G4) `vesper` became `dockerd`'s default runtime on persistent data-disk boots.

The shim was built for `ctr`. The B1 spike captured what dockerd sends (`run/B1/spec.txt`) and found six gaps:

1. **The network.** The spec's `network` namespace entry has no path and there are no hooks: runc makes the
   namespace, then dockerd moves the veth into the namespace of the pid that `Create` reported and binds it at
   `/var/run/docker/netns/<id>`. Originally the shim reported its own pid (`shim/internal/task/service.go`), in the
   System VM's root namespace: without a dedicated holder namespace, dockerd would put every container's veth in the
   System VM's root namespace.
2. **DNS.** On a user-defined network dockerd's resolver listens in the container's namespace on `127.0.0.11`
   (DNAT on `OUTPUT` to a random port), which a guest kernel cannot reach.
3. **The root filesystem.** dockerd mounts the rootfs itself and passes `root.path`
   (`/var/lib/docker/100000.100000/overlay2/<id>/merged`); originally the shim read only `<bundle>/rootfs` and `r.Rootfs`,
   so `bundle.Validate` failed and had no cache key.
4. **Mounts.** Originally the shim turned only share binds into NFS mounts and gave the guest no other mounts, while
   dockerd adds `resolv.conf`, `hosts` and `hostname` binds from `/var/lib/docker/100000.100000/containers/<id>/`,
   `/dev/shm` with a size, and volume binds.
5. **Ownership.** The rootfs is owned by 100000 and up; `mke2fs -d` copied owners as they were.
6. **Memory and disk.** Each task copied its image into the bundle under `/run` and again into its jail on tmpfs,
   booking the second copy; a 2 GiB System VM held very few containers of ordinary image size.

## Decision

We will register the shim as dockerd's runtime `vesper` and make it take over the network namespace dockerd
prepares, so that `docker run --runtime vesper` runs the container in a jailed Firecracker microVM that owns the
container's address. The trust model is unchanged: whoever holds the Docker socket has dockerd's authority over
every container (the socket is owner-only on the Mac); the boundaries this ADR defends are the guest kernel against
the System VM, and runc containers against `vesper` containers.

### 1. Selection and the plugin

- `daemon.json` (mapped boots only; an unmapped boot writes none, `vesper-containers:120-124`) registers
  `"runtimes": {"vesper-runc": {"path": "/usr/bin/vesper-runc"}, "vesper": {"runtimeType": "io.containerd.vesper.v2"}}`.
  Since `D-140` (Gate G4 owner sign-off, 2026-12-11), `default-runtime` is `vesper` on persistent data-disk boots,
  with `vesper-runc` available per container (`--runtime vesper-runc`), as an operator boot override
  (`vesper start --default-runtime vesper-runc` / `vesper.default-runtime=vesper-runc`), and as an automatic
  fallback on diskless tmpfs boots.
- The plugin allows `HostConfig.Runtime` equal to `vesper`, exactly, beside `vesper-runc` and `runc`.
- For a create with runtime `vesper` it refuses: `Privileged`; `Devices` and `DeviceRequests`; `NetworkMode` `host`
  or `container:*`; `PidMode`, `IpcMode` or `UTSMode` other than empty or `private`; `ReadonlyRootfs`; `Binds` or
  `Mounts` whose source is not inside a shared macOS directory (named volumes, anonymous volumes, and `--tmpfs` are
  allowed; `--mount type=tmpfs` is refused); `VolumesFrom`; more than four entries in
  `NetworkingConfig.EndpointsConfig` (`TD-111`, `D-121`); and an unreadable body. Each reason names the option and
  "(ADR 0011)".
- For any create whose `NetworkMode`, `PidMode` or `IpcMode` is `container:<x>`, the plugin resolves `<x>` as
  dockerd does (full id, then exact name, then unique id prefix) against dockerd's store
  (`/var/lib/docker/<remap>/containers/*/config.v2.json` and `hostconfig.json`) and refuses when `<x>` is a
  `vesper` container, is ambiguous, or cannot be read (rechecked at `start`/`restart`, `SEC-04`). A rename that races
  the lookup is a recorded residual.
- The same resolver refuses, for `vesper` containers (shipped in slice 5, `D-090`), the routes whose result would be
  silently wrong because dockerd's copy of the rootfs never sees the guest's writes: `…/archive` (`docker cp`, once a
  root drive exists or a named volume is attached), `…/export`, `…/changes` (`docker diff`), `POST /commit` (container
  in the query), and `POST /networks/<n>/connect` and `disconnect` (container in the body).

### 2. The network namespace and the holder

- At `Create`, for a cold container, the shim starts a holder (`/bin/sleep 2147483647` started in new network, pid,
  ipc, uts and cgroup namespaces — not a mount namespace, which would copy and pin every other task's namespace bind —
  with `PR_SET_PDEATHSIG` set to `SIGKILL`), binds the holder's network namespace at `/run/vesper/microvm/ctrns/<id>`,
  writes the holder record, and runs `vesper-microvm ctrns-up <id>`, which sets IPv6 off, `ip_forward` 0, strict
  reverse-path filtering, no redirects, `lo` up, and `iptables` `INPUT` and `FORWARD` policy `DROP` with `lo` accepted.
  Only then does `Create` report the holder's pid. For a warm standby pool claim (`D-133`), `vesper-warm` creates the
  namespace holder in advance (no `PR_SET_PDEATHSIG`, reaped by `vesper-microvm-reaper` if orphaned) and transfers it
  at `Create`.
- dockerd wires its veth into that namespace. A runc container cannot change it: it is not in it, and a process
  that joined it would hold no capability over it, since its owner is the System VM's initial user namespace. A
  `container:` join to a `vesper` container is refused (section 1); a join that races the plugin lands in the
  holder's own pid and ipc namespaces, not the System VM's.
- The holder's pid is the task's for its whole life, also after `Start` (reported by `Create`, `Connect`, `Start`
  and `State`): containerd hands dockerd the pid through `Connect`, and a join that races the plugin's check (a rename
  between create and start) lands in the holder's empty pid and ipc namespaces, not in Firecracker's, which are the
  System VM's. A network join that wins that race is in the container's namespace and can send from `eth0`, past
  the tap's allow-list (a recorded residual, TD-086). If the holder exits, the shim stops the task, so its pid is
  never reused for a join. `docker stats` reads Firecracker's cgroup, through the pid the shim keeps for it.
- The kernel sends `PR_SET_PDEATHSIG` when the forking thread exits, not the process, so the cold holder is forked from
  a goroutine locked to its thread for the shim's life (`runtime.LockOSThread`). dockerd uses the pid only to reach
  `/proc/<pid>/ns/net`, so the holder's own pid namespace is invisible to it; the jailer is given the bound file.
- When share binds are attached, `ctrns_share_link` moves the `vh1` veth peer into the container namespace via a
  transient `nsenter --net=<ctrns> sleep 30` child (`vesper-microvm`).

### 3. Links, set up at `Start`

`Start` reads the namespace. With no interface but `lo` (a `ctr` task, or `--network none`) there is no data or DNS
link, as today. With one to four other interfaces, `eth0` to `eth3` as dockerd names them, each with one IPv4
address and no global IPv6 address, the shim reads each one's address, prefix, MTU and the default route and sets up
the links below. Anything else (a fifth interface, another name, an IPv6 address) fails the start with a message
naming it. Until TD-111 (D-121) the limit was one interface; a Compose service on two networks needs two.

| Link | In the container's namespace | Guest | Carries |
| --- | --- | --- | --- |
| data, one for each network `K` (0 to 3) | tap `vdK`, mirred both ways with `ethK` (the row describes `K` = 0) (ingress redirect of every frame; since D-118 an IPv4 frame to the container's address and an ARP frame that asks for it first get the guest's MAC as destination, because dockerd announces the address with `eth0`'s MAC); an allow-list on `vd0` ingress | `eth0` with `eth0`'s address, prefix, MTU and routes, and a MAC of its own derived from the container id, and for `K` above 0 from the id and `K` (dockerd sets `eth0`'s final MAC only after the task starts). The default route is on the network that has it in the namespace; the other networks reach their own subnet | what a runc container's `ethK` carries |
| DNS (when `iptables -t nat -S DOCKER_OUTPUT` names resolver ports in the container namespace) | tap `vn0` with `169.254.78.1/30`; `INPUT` accepts DNS to that address on `vn0` (the conntrack rule below); DNS to it is passed to dockerd's resolver (below) | the device after the data links (`eth1` with one network; named in `vesper_dns_dev` and checked by its MAC) with `169.254.78.2/30`; `127.0.0.11/32` on the guest's `lo` and a forwarder in the guest from there to `169.254.78.1:53`, so the container's `resolv.conf` is dockerd's, unchanged | DNS only |
| share (only with share binds) | tap `vs0`, mirred both ways with the end `vh1` of a veth pair whose other end `vh0` is in the share namespace | the next `ethN` with `169.254.77.2/30` | NFS to the task's own server |

- **Allow-list on each `vdK`** (`tc` flower, `cls_flower` is built in): pass frames whose source MAC is that link's
  and that are IPv4 from the container's address on that network, or ARP whose sender MAC and sender address are
  those; drop everything else, including VLAN-tagged frames, other ethertypes and IPv6 with its link-local
  multicast (an IPv4 frame from the guest's own MAC and address passes whatever its destination, multicast too). A
  guest on two networks cannot send on one with the address it has on the other, so it is not a router between
  them unless it translates addresses, as a runc container with two interfaces is not.
- **DNS to dockerd's resolver**: first choice, a DNAT rule in the namespace's `PREROUTING` on `vn0` from
  `169.254.78.1:53` to dockerd's resolver ports (read from dockerd's own `DOCKER_OUTPUT` rules), with
  `route_localnet` on `vn0`; no process. `INPUT` filters after DNAT, so its accept rule matches the original
  destination: `-i vn0 -m conntrack --ctstate DNAT --ctorigdst 169.254.78.1 --ctorigdstport 53`, for UDP and TCP;
  the answers leave from `127.0.0.11`, which `route_localnet` lets out of `vn0`. Built in slice 3 (`D-073`) and
  hardened in `D-136`: the rules are in chains of their own (`VESPER_DNS` in `nat` `PREROUTING`, `VESPER_DNS_IN` in
  `filter` `INPUT` on `vn0`, and `VESPER_DNS_REPLY` in `filter` `INPUT` on `eth+`), flushed when the links go down; `net.ipv4.ip_local_port_range` is set to
  `61000 61999` and `tc` prio `1`–`3` filters keep DNS reply traffic isolated;
  each names the guest's address; new TCP connections above 16 are dropped (`--syn`, `connlimit`); a launch fails
  with a reason when dockerd's `DOCKER_OUTPUT` chain names no ports. In the guest, socat forwarders (UDP with a 5 s
  answer wait) serve `127.0.0.11`.
- **Drivers**: the data link is shown on dockerd's `bridge` driver only. On macvlan, ipvlan or overlay networks frames
  are delivered by dockerd's MAC, not the guest's, so traffic can fail without a message (a recorded residual,
  TD-086). A network named by its id rather than `host` passes the plugin's check, which is harmless: the task always
  has its own namespace.
- **Rate limits**: `vn0` gets a Firecracker rate limiter of 1 MiB/s and 200 operations a second each way (the share
  tap has one too); `vd0` gets none, as Docker sets none.
- **The share namespace** keeps ADR 0009's server, sandbox, `INPUT` rules and rate limiter. It now holds `lo`, `vh0`
  with `169.254.77.1/30` and the server; Firecracker no longer runs in it. (This holds for `vesper` containers; a
  `ctr` task has no container namespace and keeps ADR 0009's model, Firecracker in the share namespace, D-086.) The veth pair is made inside the share
  namespace, where BusyBox's default peer name cannot collide, then the peer is renamed and moved with `ip link set`
  (no new tool). No container packet reaches the server: `vh1` has no address and its traffic is redirected
  (spike: closed from the namespace's stack, open from the guest). What the guest itself does with its exports is
  the guest's (ADR 0009 holds for direct reach only).
- All links are made by `vesper-microvm ctrns-links <id> …` (shell, beside `vnetns_up`), so network plumbing keeps
  one owner.

### 4. The spec fields

| Field (from `run/B1/spec.txt`) | Handling |
| --- | --- |
| `process`: `args`, `env`, `cwd`, `user` (`uid`, `gid`, `additionalGids`), `terminal`, `rlimits` | honoured in the guest |
| `process.capabilities`, `linux.seccomp`, `noNewPrivileges`, `process.oomScoreAdj` | honoured/passed through in the guest on `run` and `exec` since `D-139`/`D-140` (`CE-0004` closed); AppArmor and SELinux labels stay stripped because Alpine's kernel enables neither LSM |
| `hostname` | honoured |
| `root.path` | the image source (section 5); `root.readonly` refused by both plugin and shim (`shim/internal/bundle/docker.go`) |
| mounts `proc`, `cgroup`, `devpts`, `mqueue`, `/dev` tmpfs; `sysfs` | `proc`, `cgroup`, `devpts`, `mqueue`, `/dev` tmpfs made by guest `runc`; every `sysfs` mount is rewritten to a read-only `/sys` `rbind` (`rbind,ro,nosuid,nodev,noexec`, `docker.go`) |
| mount `/dev/shm` (tmpfs with a size), user `--tmpfs` | made in the guest with the size and options (`--mount type=tmpfs` is refused by `vesper-authz`; `--tmpfs` is allowed) |
| binds of `resolv.conf`, `hosts`, `hostname` | the shim opens exactly `/var/lib/docker/<remap>/containers/<task id>/{resolv.conf,hosts,hostname}` with `openat2` and `RESOLVE_NO_SYMLINKS`, at most 64 KiB each, and writes them in the guest before the workload; later changes by dockerd do not reach the guest |
| binds from shared macOS directories | NFS from the task's server (ADR 0009) |
| binds under `/var/lib/docker/<remap>/volumes/` of an anonymous volume (an image's `VOLUME`, `-v /path`, or Compose's `- /app/node_modules`; dockerd names it with 64 hexadecimal digits) | the image's own directory in the container's drive (data not shared, deleted with the container, and not carried to the container that replaces it at `docker compose up`). When the destination lies in a share (`.:/app` with `/app/node_modules`), the guest opens the drive's directory before it mounts the shares and binds it over that place in the share afterwards (`io.vesper.covers`), so the share does not show through and the volume's writes stay off the Mac. A read-only anonymous volume is refused (by dockerd itself, and by the shim should one arrive): nothing is mounted for it that could be read-only |
| binds under `/var/lib/docker/<remap>/volumes/` of a named volume | a drive of its own, mounted by the guest's runc (D-120, "Named volumes" below) |
| `--init` (a bind of `docker-init`) | the guest's `tini` |
| a bind of `/var/run/docker.sock` | the guest's listener for the read-only view of Docker's API (ADR 0010, D-127); refused inside a share |
| any other bind, `linux.devices` entries | refused |
| `linux.namespaces` | `network` is the shim's; the others are made in the guest; any entry with a `path` is refused |
| `linux.uidMappings`, `gidMappings` | used to shift ownership (section 5); the guest runs no user namespace |
| `linux.maskedPaths`, `readonlyPaths` | honoured in the guest |
| `linux.sysctl` (dockerd always sets `net.ipv4.ip_unprivileged_port_start`) | honoured in the guest, whose kernel is its own |
| `linux.resources`: memory, CPU | honoured (TD-048). Without a memory limit the guest has a quarter of the System VM's memory, bounded to `[256 + (VCPUs-1)*8, 1024]` MiB rounded up to an even MiB (`size.go`), not reserved (D-125) |
| `linux.resources`: `blockIO`, `devices` rules, `pids` | ignored |
| `linux.cgroupsPath`, `annotations` | ignored, except the shim's own annotation |
| `hooks` | refused if any |

This table is verified by unit tests in `shim/internal/bundle/` and `shim/internal/authz/`.

### 5. Root drive, ownership, storage

- The shim's jails move from the tmpfs root to `/var/lib/vesper/state/microvm/jailer/` on the data disk, apart from
  `vesperd`'s jails, and `vesper-memadmit` (`jail_of`) and `cleanup_locked` look there. Without a data disk the
  `ctr` path keeps its jails in tmpfs, booked as now, and a `vesper` container is refused at `Create` ("the vesper
  runtime needs the System VM's data disk"), because a drive that persists between starts would be unbooked
  memory.
- Each `vesper` container has one drive, `/var/lib/vesper/state/microvm/drives/<container id>.ext4`, built at its
  first `Create` from `root.path` and reused by later starts of the same container, so `docker stop` and
  `docker start` keep its writes. A sweep (in `vesper-data mount` and the reaper) removes drives whose container is
  gone from dockerd's store. The drive is hard-linked into the jail (one bind mount, so no cross-mount link); the
  bundle copy goes. `launch`'s `chown -R` of the jail then also gives the
  drive to the jail user through the link; that is right for a drive that belongs to one container, and is why a
  shared base must be linked after the `chown` or bound read-only instead.
- Ownership: `mke2fs -d` runs in a user namespace with the spec's own mapping (`0 100000 65536`), so the image's
  owners appear as the container's own (0 for 100000). It runs as host uid 100000 and writes by path (mke2fs resolves
  its device path, so a descriptor does not serve): under a random name in `drives/.build`, which that uid owns only
  while it builds, below `microvm/` and `drives/`, which can be passed through but not listed. The shim checks that
  the published file is the one the build wrote, then gives it and `.build` back to root. A remapped runc container
  reaches the directory only through a bind the Docker client made, and cannot learn the name. dockerd refuses to
  extract owners outside the mapping, so such an owner fails the build. Shown in slice 2.
- Size and admission (`D-134`): `DriveAllowanceKiB = 4 GiB` is a compile-time constant. Container drives use thin
  admission against a shared `DriveGrowthPoolBytes = 4 GiB` pool (requiring data-disk free space above the reserve plus
  used bytes), paired with an 8-entry / 512 MiB lower-layer drive cache (`shim/internal/backend/drive_cache_linux.go`).
  `fstrim` is invoked directly on the data disk after removals. Drives are sparse, so drives admitted one by one can
  later together pass the reserve: a recorded residual, bounded by the allowance.

### 6. Lifecycle

- **Two cleanup scopes** in `vesper-microvm`: *launch* (Firecracker, jail, links, tc, the forwarder if any, the
  veth pair) and *task* (the holder, the namespace binding, the record). A failed `Start` undoes the launch scope
  only; `Delete`, a failed `Create` and `manager.Stop` after a shim crash undo both. The holder is found from its
  record, checked by its start time, not by parentage; `ctrns-up` checks its namespace inode.
- **Sweeps.** At boot `vesper-data mount` removes the data-disk jails and build files of the last boot; the reaper
  removes a data-disk jail with no Firecracker, shim or namespace, and the drive of a container dockerd's active store
  no longer has (never when no store can be read).
- The reaper and `launch` learn the `ctrns` directory: a namespace with a live record is never a leftover.
- `Pause` and `Resume` (shipped in slice 5, `D-090`) freeze and thaw the workload's cgroup in the guest (`runc pause` /
  `runc resume`, because Firecracker vCPU pause/resume left the microVM taking no new vsock connections). `Checkpoint`
  and `Update` stay refused (`D-114`).
- dockerd's restart stops its containers, as stock Docker does without `live-restore`. A containerd restart while
  a task runs, and a task exit while containerd is down, are tested in slice 4, not assumed.

## Alternatives considered

| Option | Why not |
| --- | --- |
| Firecracker in the share namespace with a tap in dockerd's namespace | A process joins one network namespace, and Firecracker opens taps by name in its own. The share server beside dockerd's veth makes ADR 0009's condition 3 rest on `INPUT` rules, which ADR 0009 rejected |
| A tap on the Docker bridge, the guest on the bridge directly | The guest would not be in the container's namespace: port publishing, DNS and `network connect` would not see it, and a guest kernel on a shared segment needs the same filters with less control (ADR 0008, alternative 3) |
| `macvtap` on the veth | Needs a char device in the jail; mirred is shown to work |
| DNS over vsock | Needs a relay per task in the shim; DNAT needs no process |
| Rewrite the guest's `resolv.conf` to `169.254.78.1` | `dns-suite` checks that the container sees `127.0.0.11` (`scripts/systemvm/dns-suite.sh`); the guest-side address keeps dockerd's file |
| Plugin lookups for every route from the start | The create-time `container:` check guards a boundary and comes first; the honesty refusals can follow |
| A shared base drive and overlayfs now | The hard link crosses bind mounts, `chown -R` on the jail would take the shared inode, and nothing has measured the need yet |
| An idmapped mount of the rootfs | An idmapped mount of overlayfs is unproven on 6.12; `mke2fs` in a user namespace needs no kernel feature beyond user namespaces |
| Netlink calls from the shim for the veth pair | A second owner of network plumbing; BusyBox `ip` can make, rename and move the pair |
| microVMs as dockerd's default immediately | The owner chose opt-in first (`D-066`) and promoted `vesper` to default at Gate G4 (`D-140`, 2026-12-11) |

## Rationale and consequences

- A `vesper` container keeps Docker's network model: its address, MAC, published ports, peers by address and by
  name, outbound access. It reaches what a runc container reaches (the System VM's listeners on the bridge gateway,
  the Mac through the vmnet gateway, the LAN, VPNs); ADR 0008's egress policy is for `vesperd` microVMs only.
- ADR 0010's guarantee for these containers moves from "a remapped uid on the System VM's kernel" to "a guest kernel
  in a jailed Firecracker in a namespace the container cannot change", provided sections 1 to 4 hold.
- New costs per container: a holder, two or three taps, possibly a veth pair, a drive on the data disk, a guest NIC
  per link; `iproute2-tc` in the System VM; a store reader in the plugin.
- Deviations, recorded in design-v0 and the tracker: `docker cp`, `diff`, `export`, `commit` and `network connect`
  refused for a `vesper` container since slice 5 (D-090); `--read-only` refused; a named volume is a drive for one running microVM and one kind of runtime (D-120); anonymous volumes are not shared; changes
  dockerd makes to `hosts` or `resolv.conf` after start do not reach the guest; IPv6 networks refused; `docker
  pause` and `unpause` freeze and thaw the workload's cgroup in the guest since slice 5, as runc does on the host (a
  paused task is thawed before a signal, and `exec` is refused while paused, as Docker does; D-090; a pause of
  Firecracker's vCPUs was tried and left the microVM taking no new vsock connection after the resume); `docker stats` reports the microVM's cgroup; `docker top` and `docker inspect` show the
  namespace holder's pid; `Update`, `Checkpoint` and a create from a checkpoint refused (D-114); `linux/amd64` images do not run in a `vesper` container (the guest has no qemu-user), and
  since slice 4b `--platform` other than `linux/arm64` is refused at create by name (D-087). Since D-103 an image built
  for another architecture is refused at create also without `--platform`: the shim reads the ELF header of the
  program the container runs, and both refusals name `--runtime vesper-runc`, which runs the image under emulation. Until 2026-11-23 a non-root
  container user saw its share binds owned by `0:0` and could not `chmod` them; since D-097 it sees them as runc's
  user does (TD-097). `make phase4-vesper` runs the Phase 4
  suites with the runtime forced and fails on any step not in its list of these deviations.
- [threat-model.md](../../security/threat-model.md) gains the rows the pre-review found missing: the Docker socket holder's daemon-wide
  authority, the `vesper` container as its own row apart from runc, and the guest's NIC.

## Named volumes (D-120, 2026-12-03)

A named volume of dockerd's `local` driver is a directory on the System VM, which a microVM cannot reach. For
`vesper` containers the volume is an ext4 image instead:

- **The image.** The first `vesper` container that starts with the volume gets
  `/var/lib/vesper/state/microvm/volumes/NAME@GENERATION.ext4`, made by `mke2fs -d` from dockerd's data directory in
  a user namespace with the container's mapping, as the root drive is made. The data directory then holds what
  dockerd copied from the image at create, or what containers of another runtime left. The image's root directory
  keeps the data directory's owner and mode; the `lost+found` that `mke2fs` makes is removed. The image is sparse:
  what the volume holds plus 20% plus `4096 KiB` plus `8 GiB`, fixed from then on, and admission counts only what it
  holds. `GENERATION` is the birth time and inode (`statx`) of dockerd's directory for the volume, so a volume removed
  and made again under one name starts empty. From its first use the image is the volume; dockerd's directory is a
  stale copy.
- **The drive.** `vesper-microvm launch --volume IMAGE[:ro]` links the image into the jail and gives it to
  Firecracker as a further drive (`/dev/vdb` onwards, in the order of dockerd's mounts; at most 8). A read-only
  volume is a read-only drive. The guest's `vesper-console volumes` checks that each device holds the 16-byte ext4
  label `"vv" + sha256(name)[:7]` hex-encoded and fails the start otherwise; the guest's runc then mounts the device
  at the destination with `nosuid,nodev` (`ro,noload` when read-only). A read-only drive cannot replay its journal:
  when the volume was not unmounted cleanly (its writer's microVM was killed), `vesper-console` refuses the
  read-only start and names the cure, a read-write start.
- **Durability and its cost (D-130, D-131).** A drive is ext4 with `data=ordered`, and the guest's flushes reach the
  System VM's disk, so a write that a container synced survives a hard stop of the microVM or of the System VM.
  The cost: one guest `fsync` is 2 guest flushes and 4.7 flushes of the System VM's disk, against 2.3 under runc,
  so work that syncs often takes about twice as long (`mysql:9.3` first starts in about 33 s against 16 s).
- **One microVM at a time.** Two guests must not mount one ext4. The image has one link when no jail has it; a
  launch links first and then reads `st_nlink`, refusing when another jail links it (`ERR volume busy`, naming
  the volume). Cleanup keeps a jail that links a volume while its Firecracker has not gone.
- **One kind of runtime.** A container of another runtime would read and write the stale directory. The
  authorisation plugin therefore refuses: a `vesper-runc` or `runc` create that names a volume that has an image or
  that a `vesper` container has (`-v`, `--mount`, and `--volumes-from` a container that has one or is a `vesper`
  container); and a `vesper` create with a volume that has no image while a container of another runtime has it.
  A container counts whether or not it has started, because dockerd starts a container with a restart policy
  itself, without asking the plugin. The same rules are applied again at `start` and `restart`. When the other
  runtime's container is removed, the next `vesper` start copies its data into the image. A store or volume that
  cannot be read refuses.
- **Generation mismatch & removal (`COR-01`).** `docker volume rm` removes dockerd's directory and `vesper-authz`
  (`AuthZRes`) sweeps the matching image and any `.preserved/` entry. If a volume's `GENERATION` changes while an
  earlier image still exists on disk without having been cleanly removed, the old image is moved to `.preserved/` and
  re-seeding that volume name is refused until the preserved image is explicitly removed.

Deviations, in the tracker (TD-108): two running `vesper` containers cannot share a volume; a volume cannot move
between runtimes while a container of the other runtime that has it still exists; an image's anonymous volume
under a named volume lands in the named volume; `docker cp` is refused for a `vesper` container with a named volume
even before its first start; a volume's size is fixed; `--mount` with `volume-subpath`, and a named volume whose name
is 64 hexadecimal digits, are refused; a full data disk is an I/O error in the guest.

## Implementation and migration impact

All five slices below plus thin drives / lower-layer cache (`D-134`), warm standby pool (`D-133`), and Gate G4 default
runtime promotion (`D-140`) are implemented:

1. **Package lock**: `iproute2-tc` and its closure, added without moving other pins; THIRD_PARTY_NOTICES.md.
2. **The default bridge**: `daemon.json`; the plugin's allow and every create refusal of section 1, including the
   `container:` resolver; the holder, `ctrns-up`, the record and the two cleanup scopes; the root drive with
   ownership shift, jails and drives on the data disk, the sweep; the data link with its allow-list; `resolv.conf`,
   `hosts`, `hostname`; the spec table of section 4. New suite `make systemvm-docker-microvm-suite`: `docker run
   --runtime vesper` on the default bridge reaches a peer by address and the internet, serves a published port, keeps
   its writes across stop and start, sees its own owners; the share server is closed from the namespace's stack;
   each spoofing probe fails; each refused option is refused with its message; nothing is left after `docker rm`.
3. **User-defined networks**: the DNS link; `dns-suite` and the compose steps with the runtime forced to `vesper`.
4. **Shares**: the share link and binds for `vesper` containers and for `ctr` tasks; `binds-suite`,
   `systemvm-microvm-shares-suite`, `systemvm-microvm-binds-suite`, `systemvm-sharenet-suite`,
   `systemvm-confine-suite`. Then the Phase 4 suites with the runtime forced to `vesper` (a per-suite variable,
   `VESPER_DOCKER_RUNTIME`), each failing step mapped to a deviation; p50 and p95 of `docker run` and `docker stop`;
   how many containers of ordinary image size fit the default System VM; containerd restart; an exit while
   containerd is down.
5. **Honesty and pause**: the resolver refusals for `cp`, `diff`, `export`, `commit`, `connect`; Pause and Resume.
6. **Thin drives & warm pool (`D-133`, `D-134`, `D-140`)**: 8-entry / 512 MiB lower-layer drive cache, `4 GiB` shared
   growth pool, warm standby microVM pool, and promotion of `vesper` to `default-runtime`.

`ctr` users of `io.containerd.vesper.v2` keep working: with no interface in the namespace there is no data link.

## References

- design-v0: hard requirement, Next work step 2, D-015, D-066, D-140; [threat-model.md](../../security/threat-model.md).
- ADR 0004 (the shim), ADR 0006 (exec through runc in the guest), ADR 0008 (egress for `vesperd`), ADR 0009
  (shares), ADR 0010 (remapping and the plugin).
- `run/B1/findings.md` and `run/B1/spec.txt` (spike), `run/egm/ADR-0011-review.md` (reviews).
- Code: `shim/internal/task/service.go`, `shim/internal/bundle/`, `shim/internal/backend/backend.go`,
  `shim/internal/authz/policy.go`, `shim/internal/manager/manager.go`,
  `systemvm/overlay/usr/local/bin/vesper-containers`, `vesper-microvm`, `vesper-data`, `vesper-memadmit`,
  `systemvm/overlay/usr/local/lib/vesper/netns.sh`.
- GH #53, TD-032, TD-035, TD-042, TD-051 (this ADR's review is the threat-table pre-review).
