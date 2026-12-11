---
status: accepted
owner: cityhunteur
last_reviewed: 2026-12-11
---

# 0009. Host shares into shim microVMs: one `unfs3` server per microVM, inside that microVM's network namespace

Date: 2026-11-13. Supersedes: none. Superseded by: none. Revised twice the same day after two llm-council design
reviews (`docs/exec-plans/completed/2026-11-13-GH160-shares-into-microvms.md`, Decision Log) and accepted by the owner
with the second review's fixes (D-032). On 2026-11-14 the owner added the host-root container to the threat table
(D-034); [ADR 0010](0010-no-container-is-systemvm-root.md) is the mechanism. On 2026-11-17 the owner chose to run a
patched build of unfs3 0.10.0 (D-044, [third_party/unfs3](../../../third_party/unfs3/README.md), patches `0001`–`0008`) after a council
review found data loss on appends (TD-068), a crash on malformed handles (TD-065), whole-second times (TD-066),
read-only protection across names/anchors (patch `0006`), and mount/handle edge cases (`0004`, `0005`, `0007`, `0008`).

## Context and problem

Docker bind mounts from macOS work today because containers run on runc in the System VM, where each macOS
directory is a virtio-fs mount. A task that the shim (`containerd-shim-vesper-v2`) runs as a Firecracker microVM has
no virtio-fs device, so `docker run --runtime io.containerd.vesper.v2 -v /Users/me/src:/src …` has no way to give
the task `/src` (GH #160, TD-049).

The GH #159 prototype found one path that works: NFSv3 from the userspace server `unfs3` in the System VM, over a
TAP device, mounted in the microVM with `actimeo=1,lookupcache=positive` (D-020). The kernel `nfsd` is ruled out: it
returns stale file handles for every new directory over virtio-fs. The prototype also found the exposure. `unfs3`
listened on every System VM address, and a container on the Docker bridge could connect to it. With NFSv3
`AUTH_SYS` and `no_root_squash`, that gives every container read-write access to every share. The prototype ran
`unfsd` as root with no sandbox.

The owner approved `unfs3` as a runtime dependency on three conditions (D-021):

1. the server binds only to microVM-facing addresses;
2. there is one export per microVM address;
3. a test proves that a Docker container cannot reach it.

This ADR decides how those conditions hold. Binding one address is not enough on its own. A container's packets to
any System VM address are delivered locally whatever address the server binds (`unfs3 -l` restricts the socket, not
the route). A design with one server in the root namespace would therefore depend on `INPUT` filter rules, which
every dockerd restart and every future rule change could break. This is the failure class ADR 0008 had to defend in
two layers.

Who can attack the server. This table is derived from the threat model in `design-v0.md` for this design; M7
updates `design-v0.md` and `docs/security/threat-model.md`, which still say shim microVMs have no network device.

| Actor | Must not |
|---|---|
| Hostile container (runc, Docker bridge) | connect to any share server |
| Hostile container started with any flags Docker accepts, including those that today give it the System VM's root (`--privileged`, `--pid=host`, `-v /:/host`) | connect to any share server, enter a share namespace, or read or signal a share server (D-034) |
| Hostile microVM workload | reach another microVM's server, or any path outside its own bind-mount sources, or write to a source mounted read-only |
| Same-user process on macOS | gains nothing new: it already reads the shared directories directly |

The last container row is **not met** by this ADR alone. Root on the System VM can enter any namespace and trace any
process, so no placement of the server defends against it. [ADR 0010](0010-no-container-is-systemvm-root.md)
(accepted, D-035; GH #194) removes that root from every container; GH #160 closes only after GH #194, with a step that
starts a container with the broadest flags Docker then accepts.

## Decision

We will run one `unfsd` per shim microVM that has shares, inside a network namespace that belongs to that microVM
alone, and inside a sandbox that does not rely on `unfs3`'s own checks.

### Network

- The namespace holds `lo` and one TAP device, and nothing else: no veth, no route out. The jailer joins it with
  `--netns`, the pattern CE-0010 set for `vesperd` microVMs.
- **Addresses:** every namespace uses the same fixed link-local pair, `169.254.77.1/30` for the server and
  `169.254.77.2` for the guest. No allocator is needed, because no two namespaces can see each other.
- **Defence in depth:** an `INPUT` rule inside the namespace accepts TCP 2049 and 2050 only from the TAP device and
  drops the rest. It does not carry condition 3; it keeps the server private if a later uplink (TD-032, GH #53) joins
  the namespace. `vesper-microvm` installs the rule from outside (`ip netns exec`) before the server starts, so the
  server's sandbox needs no `iptables` binary.
- **Helpers:** shared namespace helpers live in `/usr/local/lib/vesper/netns.sh` (`vnetns_up`, `vnetns_down`,
  `vnetns_mounted`, `vnetns_tap`), taking the TAP owner's uid and a state directory. The shim's namespaces live
  under `/run/vesper/microvm/netns/`, which the `vesperd` reaper never scans, with TAPs owned by the shim's jail uid
  (10000), not `vesperd-jail` (20000). The two backends may reuse ids, so they share no directory.

### Server

- `unfsd -d -p -t -l 169.254.77.1 -n 2049 -m 2050 -e <exports>`: in the foreground, without portmap, over TCP only
  and on the server address alone. The server writes no pid file: it runs after `pivot_root` in its own pid
  namespace, where a pid means nothing outside. The supervisor's pid file and the server's `cgroup.procs` identify
  it. Its output goes through `vesper-boundlog` (TD-055) to a log outside the server's root.
- **Exports:** the exports file names generated paths, `/s/0`, `/s/1` and so on, never a user path, so a source with
  spaces or shell characters never enters the file. Each line is `/s/N 169.254.77.2(rw|ro,no_root_squash)`.
- **Supervision:** `supervise-daemon` runs each server as `vesper-unfs-<id>` with `--respawn-delay 1` and a bounded
  `--respawn-max` in its period. It runs in its own cgroup (`memory.max = 32 MiB`, `pids.max = 32`, 1 CPU) beside the
  microVM's, and `vesper-memadmit` (TD-056) admits the microVM's ceiling plus that cap as one entry, so a launch that
  the two together would take over the budget is refused; the Firecracker share-net tap is rate-limited to `400 MB/s`
  and `20,000 ops/s` (`TD-069`, `D-045`). `vesper-microvm status` reports the server's state, its respawn count and its
  cgroup's OOM kills.

### Sandbox

A chroot alone does not contain a root process: a root `unfsd` that a client exploits can leave a plain chroot. The
server therefore runs:

- in new mount, pid, ipc and uts namespaces, with `pivot_root` into an empty tmpfs and the old root unmounted;
- with its sources bind-mounted at `/s/N` with `nosuid,nodev,noexec` (`MOUNT_ATTR_NOEXEC` in `shim/internal/unfs/sandbox_linux.go`), and remounted `ro` at the kernel when the OCI mount is
  read-only, so read-only does not rest on the exports file;
- with every read-only source bound again, read-only, at its place inside each read-write source that contains
  it. Without this, `-v $PWD:/app -v $PWD/conf:/app/conf:ro` would leave `conf` writable through `/s/0/conf`: the
  workload is root in its guest and can mount `/s/0` itself. With it, no path the server can reach writes a source
  the task mounted read-only. M3 tests this case and confirms `unfs3`'s handles still resolve across the inner mount.
  Found wrong on 2026-11-18 (TD-073): a hostile task reaches the source by another name (another letter case on a
  macOS volume that ignores case, or after moving its directory into a second read-write bind), where no mount
  covers it. Since D-053 the server also refuses by the object's device and inode number (unfs3 patch 0006), and
  the nest is the second layer;
- with `no_new_privs`, a capability bounding set of only what NFS service needs to act as each caller
  (`CAP_SETUID`, `CAP_SETGID`, `CAP_CHOWN`, `CAP_DAC_OVERRIDE`, `CAP_FOWNER`, `CAP_FSETID`), and an arm64 seccomp
  denylist (`shim/internal/unfs/seccomp_linux.go`, blocking `unshare` and `clone` when `CLONE_NEWUSER` is set,
  `clone3` (`ENOSYS`), `setns`, and 26 unconditionally denied syscalls: `keyctl`, `add_key`, `request_key`,
  `io_uring_setup`, `io_uring_enter`, `io_uring_register`, `userfaultfd`, `perf_event_open`, `bpf`, `ptrace`,
  `process_vm_readv`, `process_vm_writev`, `init_module`, `finit_module`, `delete_module`, `kexec_load`, `mount`,
  `umount2`, `pivot_root`, `open_tree`, `move_mount`, `fsopen`, `fsconfig`, `fsmount`, `fspick`, `mount_setattr`);
  without `CAP_SYS_CHROOT` and `CAP_SYS_ADMIN`, the nested-chroot escape and new mounts fail.

**Privilege model.** The preferred server is not root: `all_squash` with a fixed unprivileged uid and no
capabilities, because writes reach macOS as the sharing user whatever the guest uid, and a server with no
capabilities has little to escape with. It is adopted only if M3 shows it works: every virtio-fs file appears as
`0:0` in the System VM (`scripts/systemvm/binds-suite.sh`), so an unprivileged server may get `EACCES` on `0600`
files and `0700` directories, and guest `chown` would fail. If M3 shows either breaks the binds suite, the server
stays root with the capability set above. BusyBox `setpriv` cannot change uid; M1 names the tool that does, with
the dependency closure.

**Source binding.** A source is checked once and bound later, and in between another task or a macOS process could
swap a directory for a symlink to somewhere outside the share. So the sandbox setup opens each source relative to a
descriptor of the trusted share mount, refusing symlinks on the way, checks that the opened object is a directory on
that mount, and binds from the descriptor it holds (`/proc/self/fd/N`). It never opens the path a second time.
One exception since D-052: the path of a file source is opened again, by the same rules, when macOS has replaced the
file (see the update of 2026-11-18 below). A second since D-058: the directories on the way to a read-only source
inside a read-write one, and the directory at a read-only directory source's path, are opened again each second, by
the same rules, only to learn their numbers.

M3 proves the sandbox with an escape test. Until M3 passes, the blast-radius statement below is a goal, not a fact.

### What is bound read-only, as built

This section states the design after D-053, D-055, D-056, D-057, D-058 and D-059. `docs/security/threat-model.md` gives the limits and the tests.

**The rule.** The server refuses (`ROFS`) a request that changes an object when the object, or a directory above
it with symbolic links resolved, is in the server's set of protected objects. The set is known by device and inode
number.

**The path.** A task cannot change what the path of a read-only source names. The directories from the root of a
read-write source down to a read-only source inside it are anchors: the server refuses a rename of an anchor, a
rename onto it and a removal of it, by any name. For a read-only directory source the directory now at the source's
path is an anchor too: a directory source is attached once, so a directory that macOS puts there later is otherwise
an ordinary one. The supervisor finds the anchors by identity, tells the server (`a` lines), holds them, and tells
the server of all of them again when macOS replaced one (D-058). So the object at the path is the one the user, on
macOS, put there, but in the windows that macOS opens and `docs/security/threat-model.md` names. A directory that macOS puts at a
read-only directory source's path while the server runs is not attached: the source keeps the old directory until
the server starts again, and the guest's mount of it is stale from then until the next launch (a stated limit: D-062). The supervisor tells the server of the new directory as a read-only object (an `s` line, told
again after every other object), so the task cannot write in it through the read-write source that holds its path;
the nest is placed again at the next start of the server (D-059).

**The layers, in order.**

1. Nests: each read-only source is mounted again, read-only, at its place inside each read-write source that
   holds it. A nest covers one name in one export.
2. The server's set, fed by its list. This is what the protection rests on.
3. The server's own looks at the protected places (before every changing request, at every request, on every turn
   of its loop). They catch an object that came to a place some other way.

**The stores.**

| Store | Owner | Holds | Limit | Lifetime | Removed by |
|---|---|---|---|---|---|
| Record `unfs/ID.prot` | supervisor | numbers of what each read-only source was at a start, and of files that replaced one | first 150 of starts, newest 50 replaced | one launch of the task | launcher, at stop and at a new launch |
| Holds `unfs/ID.prot.d/ns` | supervisor | a read-only mount of each recorded object, in a mount namespace of the holds' own | as the record | one launch | launcher, through `vesper-unfs release`; the supervisor drops a hold that the record no longer names |
| List `unfs/ID.prot.list` | supervisor | `p` places, `i` recorded numbers, `s` numbers of objects at or about to be at a place and of the directories now at read-only directory sources' paths, `a` anchors | grows by one line an attach and one more for each such directory, and by a line for each current anchor and each such directory when macOS replaced one; the server is started again after 1 MiB | one run of the server | launcher; written anew at each start |
| Set in the server | server | the `i` numbers and the objects told (`s`) or found at a place, newest by when each was last told or found | 256 and 768 | one run of the server | ends with the server |
| Anchors | supervisor, then server | the directories on the way to each read-only source inside a read-write one, and the directory at a read-only directory source's path | 1,024 current ones (a start with more fails); the server remembers 2,048, newest by when last told, and is told of all the current ones whenever one changed | one run of the server; found again at each start | end with the supervisor and the server |
| Pins | supervisor | descriptors of replaced read-only files | newest 256 | one run of the server | end with the supervisor |

**The invariants.**

- Told before attached: the supervisor adds an object's `s` line to the list before it puts the object at a
  protected place, and the server reads what was added before it judges a request.
- Only the told file is attached. A file the server cannot be told of is not attached, and the server is ended so
  that it starts again with a list written anew.
- A number is an object's only while something holds the object (the System VM gives a forgotten file another
  number). A running server's sources are held by its mounts, a replaced file by a pin, a recorded object by a hold.
- A list that cannot be read, or that has a line of no known kind, refuses every change.
- An anchor keeps its name: only the directory itself, not what lies in it. The current anchors are the newest
  that the server remembers.

**What a replaced read-only file gets, by age.** The file now attached and the newest 768 told or found: refused
while the server runs. The newest 50 replaced files and the first 150 start objects: also across a restart of the
server. Nothing carries over to a new launch of the task.

**The list's format** consists of newline-terminated records written by `shim/internal/unfs/protect.go` and parsed by
unfs3 patch `0006` (`PROT_FIXED` in `Config/exports.y`): `p <path>` (protected place), `i <dev> <ino>` (fixed recorded
inode), `s <dev> <ino>` (dynamic/staged protected inode), and `a <dev> <ino>` (protected anchor directory); any unknown
record kind or unreadable file fails closed (`ROFS` on all mutating RPCs).

### Lifecycle

- **Record and lock:** `vesper-microvm launch` writes a per-id record (with its own pid and start time) under one
  lock before it creates the namespace, then starts the server, then the jailer. The lock covers the record and the
  namespace only, not the boot poll, and its descriptor is closed in every child. `launch` has an error trap that
  undoes what it made.
- **Stop:** the server stops when the task reaches `PhaseStopped`, and `vesper-microvm cleanup` stops it again
  idempotently.
- **Kill:** `Kill` forwards the signal to the guest, as today. The process exits, its files close and NFS flushes
  them; the guest unmounts its shares before it reports `EXIT`. A `SIGKILL` to the init process also starts a
  bounded wait (`KillGrace = 10 s`, `shim/internal/task/service.go`) for that `EXIT`, outside the task's operation lock. Only if it runs out,
  which is the case of a process stuck in a `hard` NFS call to a dead server, does the shim stop the Firecracker
  VMM (`vesper-microvm stop`). `Wait` then returns and `Delete` can run `Cleanup`. So `docker kill` and `docker rm -f`
  keep the writes the guest had buffered whenever the server is alive, and a task stop never waits on a dead
  server for more than the bound. The shim adds no timer to `SIGTERM`: dockerd sends its own `SIGKILL` when a
  stop's grace period ends.
- **Reaper:** a new `vesper-microvm reap` pass, run every 10 s by a new OpenRC service that M2 adds
  (`vesper-microvm-reaper`), takes the same lock and runs `cleanup` for any id whose record is past its grace period
  and whose `launch` and Firecracker are both gone, so the jail and cgroup go with the server and namespace.
- **Sensors:** `cleanup`'s `DIRTY` check, `status`, `isolation` and `vesper-ctr leftovers` also check the server and
  supervisor pids, the namespace mount and the exports file.

### Guest

- The initramfs gains the NFS client modules and their dependencies, taken from `modules.dep` (the prototype needed
  `netfs`; `nfs_acl` and others are Unknown until M4), and `virtio_net` with its dependencies.
- A `vesper_share_net=169.254.77.2/30` kernel parameter brings up `eth0` with no gateway and no default route. It is
  separate from `vesper_net=`, which configures the egress tests' uplink.
- The share list (guest path, export, read-only flag) travels as JSON inside the session's `RUN` request, not on the
  kernel command line. The init has handed over to the session by then and has no JSON parser, so a `vesper-console`
  subcommand does the mounting: it decodes the list in Go and calls `mount(2)` itself, so no guest path reaches a
  shell. It mounts under the task's root before the workload starts, shallowest destination first, with
  `addr=169.254.77.1,vers=3,proto=tcp,port=2049,mountport=2050,mountproto=tcp,nolock,hard,actimeo=1,lookupcache=positive`,
  plus `ro` for a read-only mount.
- Before the first `hard` mount the guest probes the server's port with `ProbeTimeout = 3 s` (each individual mount
  child is bounded by `MountTimeout = 5 s`; host-side `vesper-unfs` `OpenSources` uses `StaleWait = 15 s` when retrying
  macOS directory replacement) and fails the `RUN` with an error naming the share if there is no answer, so a stalled
  server cannot hang session start until its 30 s deadline.

### Shim

An OCI bind mount whose resolved source (symlinks followed, checked against the mount table) is under a virtio-fs
share mount becomes one of these NFS mounts (both directories and, since 2026-11-17/18 below, files). Any other bind
mount keeps its existing policy.

Update 2026-11-17 (GH #207, D-047): binds from several shares are served by the task's one server. Each source is
opened beneath its own share mount and keyed by it, read-only nests stay within one share, and a source that holds
another share mount is refused, because a source is cloned without its submounts. The server record is versioned
(`unfs.Args`) and parsed only in Go.

Update 2026-11-17 (GH #208, D-050): a file source is supported. The server attaches it on a fixed name `f` in a
read-only directory `/s/N`, and the guest mounts `/s/N` at a hidden place and binds `f` onto the destination. A
file replaced on macOS by rename goes stale in the guest (`ESTALE`). The same work found TD-072 (D-049).

Update 2026-11-18 (D-052): a file source that macOS replaces is attached again. An editor's save, `git checkout`
and `sed -i` rename a new file over the old one. The old file is then gone: every read through the export fails,
the server refuses the old handle, and a look-up through a directory export of the same file works, because a name
is looked up again. So:

- The server's supervisor (`vesper-unfs run`, outside the sandbox) looks at each file source's path once a second.
  When the file there is another one and reads, it attaches it in the sandbox: on one thread it enters the
  sandbox's mount namespace, attaches the clone beneath the old file's mount and removes the old one. The export of
  a file is a small read-only tmpfs of its own for this: the kernel refuses to attach beneath a mount that sits
  directly on a namespace's root.
- Where the new file is taken from: when a read-write directory source holds the path, a task can rename
  directories until the path names another file, so the file is opened beneath that source's export in the sandbox,
  where a read-only nest covers what another bind made read-only, and its clone keeps that. Otherwise it is opened
  from the share mount by the rules of the first open. The first version took it from the share mount always, and
  a task could then write a file bound read-only; the council review missed it and a test written for it showed it.
- Every second the supervisor also reads the sandbox's mounts and places a read-only nest of a file source that is
  gone, by the checks of the first placing. The kernel drops a nest when the name under it goes.
- It tells the guest through the microVM's vsock socket, port 1026, with an event whose rest is empty
  (`--guest-sock`), from a loop of its own. The guest answers `BIND N same`, `again`, `failed` or `none`. The
  notices stop after two `same` in a row or 30 tries: for a second or two the server can still answer for the old
  file (`unfsd` holds it open), and a guest that looks then finds nothing changed.
- The guest's replay (`vesper-console shares replay`) asks the server about the export's file and about the bind.
  When the bind is stale or another file, it removes the bind by name and attaches the export's file. A stale bind
  cannot be opened, so nothing can be attached beneath it; between the two calls a look-up finds the image's own
  file at the destination. A share event for the file does the same check first. A file bound both read-write and
  read-only has a hidden mount for each mode, and a destination that is a symbolic link is followed as at the
  first bind. One event may wait 20 s on the server, then the replay process ends.

Left open (TD-074): a descriptor the workload opened before stays stale; reads fail for one to three seconds; a
write the guest made to the old file after macOS replaced it is lost; and the window of a read-only file inside a
read-write source, which [threat-model.md](../../security/threat-model.md) describes. Docker on Linux leaves that file writable for good.

Nothing in the root namespace listens for NFS, so no rule there has to hold for condition 3.

## Alternatives considered

- **One `unfsd` in the root namespace, bound to a dedicated address, with `INPUT` rules by interface.** One process
  and one exports file. But isolation then rests on filter rules that a dockerd restart or a later rule change can
  remove. The exports would have to list every microVM, and every microVM's address would reach the same process,
  so a bug in `unfs3`'s export checks would expose other microVMs' shares. Rejected.
- **One `unfsd` per microVM in the root namespace, each bound to that microVM's own address.** Separate processes,
  but containers can still route to every address. Rejected for the same reason as the option above.
- **A vsock file service (a FUSE client in the microVM, a server in the System VM).** Needs no network device and no
  listener that containers can reach, and could invalidate caches exactly. It would cost two to three weeks of new
  code (D-020). It stays the fallback if M3's sandbox cannot be made to hold or the NFS deviations prove too large.
- **9p over a vsock file descriptor (`CONFIG_NET_9P_FD`).** `design-v0.md` excludes 9p as a GA share transport.
- **A block image of each share.** A snapshot: writes never reach macOS and macOS edits never reach the task.
  Rejected by the prototype.

## Rationale and consequences

- **Condition 1** holds by construction: each server binds the only non-loopback address in a namespace that
  contains one microVM's TAP device.
- **Condition 2** holds literally: one server per microVM, whose exports name that microVM's address alone.
- **Condition 3** is shown by a test (M3), but it does not depend on a rule. No container's packets can reach the
  namespace.
- **Blast radius, once M3 passes:** a hostile workload that defeats `unfs3` reaches its own bind-mount sources, as
  root on those paths, and not a read-only source for writing. Those are the paths runc would have given it. Whether
  a forged file handle can cross from one of its exports to another on the same server is an M3 test; both belong to
  the same task, so it would not widen the blast radius beyond `ro`, which the kernel enforces.

Costs and constraints:

- **One process per microVM with shares.** Its memory is **Unknown**: the prototype did not measure it. M3 measures
  it and sets the cgroup cap from it.
- **The sandbox is unproven.** `unfsd` may need files such as `/etc/passwd` or `/dev/null` in its root, or more
  capabilities. M3 finds out, and the sandbox gains only what `unfsd` is shown to need. If it needs
  `CAP_SYS_ADMIN` or `CAP_SYS_CHROOT`, the design goes back to the owner.
- **No locks across the boundary.** `nolock` means `flock` and `fcntl` locks are local to the microVM; a lock taken
  on macOS or in another microVM is not seen. This is a deviation, recorded in the binds-suite variant.
- **`hard` mounts.** Guest I/O waits while the server restarts instead of failing with an I/O error the workload
  may ignore. A server that stays down hangs the task's I/O until the task is killed; the kill then stops the VMM
  after its bounded wait (see Lifecycle), and writes the guest had buffered for that server are lost.
- **An unexplained lost write.** In the GH #159 prototype a line written with `>` and then appended to with `>>` once
  went missing, and nobody explained it. Reproducing or ruling out that case is an exit gate for M3.
- **Path-based file handles.** `unfs3` derives handles from paths, so very deep trees and a rename across
  directories under an open file may fail. M7 tests both and records each failure as a deviation.
- **Restarts may cost `ESTALE`.** If `unfs3`'s file handles do not survive a restart, open files on the guest see
  `ESTALE`. M3 measures it and records it as a deviation if so.
- **The deviations D-020 measured stand:** `stat` can lag up to 1 s, and I/O is 3 to 11 times slower than virtio-fs.
- **Host-edit events (GH #150)** need one more hop. The System VM replays a macOS edit as an inotify event, and that
  event must then reach the guest as a local `touch` on the NFS mount. That hop runs over the microVM's vsock device,
  not the share network, and is designed in M6, with a bounded, coalescing queue per microVM and a check that the
  guest's `touch` does not echo back to macOS as a new edit.
- **Future networking:** a later uplink for shim microVMs (TD-032, GH #53) joins the same namespace. The in-namespace
  `INPUT` rule keeps the server reachable from the TAP device alone, and the M2 test that only the TAP device and
  `lo` exist becomes a test of that rule.

## Implementation and migration impact

The milestones are in `docs/exec-plans/completed/2026-11-13-GH160-shares-into-microvms.md`:

1. `unfs3` pinned in the package lock and in `THIRD_PARTY_NOTICES.md` (BSD-3-Clause), with its whole dependency
   closure (for example `libtirpc`), each licence, and the tool that drops the server's uid. Anything in that
   closure beyond `unfs3` is a new runtime dependency and goes to the owner in M1's PR.
2. The shared namespace helpers and a per-microVM namespace in `vesper-microvm`, with record, lock and reaper.
3. Exports, the sandbox and supervision, with the isolation and escape tests. Built 2026-11-16 (`vesper-unfs`,
   `make systemvm-unfs-suite`). The server is root with the capability set above (the squashing server showed every
   file as owned by 65534), and the sandbox also has a seccomp filter against user namespaces (D-037).
4. The guest client.
5. The shim mapping and the kill path.
6. The event hop.
7. The binds-suite variant, and updates to `design-v0.md`, `docs/security/threat-model.md`, TD-032, TD-049 and the decision log.

Existing tasks are unaffected: a task without share-backed bind mounts gets no namespace, no server and no network
device. Rollback is the removal of the shim mapping, after which shares again reach runc containers only.

## References

- D-020 and D-021 in `docs/design-docs/decision-log.md`; GH #159 (prototype), GH #160 (this work), GH #150 (event
  replay), GH #53 and TD-032 (microVM networking), TD-049.
- `docs/exec-plans/completed/2026-11-11-GH159-share-into-microvm-prototype.md` (evidence under `run/GH-159/`).
- ADR 0010 (no container is root on the System VM), D-034 and GH #194.
- ADR 0008 (egress for `vesperd` microVMs) and CE-0010 (a network namespace per `vesperd` microVM).
- `systemvm/overlay/usr/local/bin/vesper-microvm`, `vesper-vesperd`, `systemvm/overlay/usr/local/lib/vesper/netns.sh` (`vnetns_up`, `vnetns_down`, `vnetns_mounted`, `vnetns_tap`), `shim/`.
