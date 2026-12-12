---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: containerd shim, guest protocol, warm pool and DNS (`shim-and-warmpool`)

This specification defines the complete normative state machine of `containerd-shim-vesper-v2` (5 states by 17 Task v3 RPCs), the port-1025 `vesper-console serve` BNF wire protocol, the warm standby pool lifecycle and handoff hardening, `FastDeleteDocker` preconditions, `vesper-task.json` crash recovery, the lower-layer drive cache, OCI field transformations, and `D-136` DNS isolation.

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Task v3 RPC service & state | `shim/internal/task/service.go`, `state.go`, `state_file.go`, `stats.go`, `shim/internal/manager/manager.go` | Implements 17 containerd Task v3 RPCs, exit republishing, port allocation, crash recovery |
| Guest port-1025 server | `shim/cmd/vesper-console/serve_linux.go`, `configure_linux.go`, `volumes_linux.go` | Runs inside microVM guest on vsock port `1025` (host CID `2` only) |
| Host session client | `shim/internal/backend/session.go` | Talks port-1025 protocol over Firecracker `v.sock`, manages `ErrBeforeExec`, `OOM`, `KillGrace` |
| Warm pool & fast delete | `systemvm/overlay/usr/local/bin/vesper-microvm`, `shim/internal/ctrns/ctrns.go`, `shim/internal/backend/warm_handoff_linux.go`, `shim/internal/warmpool/fc_linux.go`, `shim/cmd/vesper-warm/main_linux.go` | Manages standby slots, `SO_PEERCRED` hardening, `cgroup.<id>` adoption, atomic handoff, fast delete |
| Lower-layer drive cache & OCI | `shim/internal/backend/drive_cache_linux.go`, `docker_linux.go`, `shim/internal/bundle/guest.go`, `docker.go` | Content-addressed sparse ext4 cache and OCI spec transformation |
| DNS forwarder & netns isolation | `shim/cmd/vesper-dns/main.go`, `shim/internal/dnsfwd/dnsfwd.go`, `serve.go`, `vesper-microvm`, `warm_handoff_linux.go` | `vesper-dns` server and `D-136` `tc`/iptables DNS isolation |

## 2. Containerd Task v3 state machine (5 states x 17 RPCs)

State variables (`shim/internal/task/state.go:18-85`, `service.go`):
- `phase in {PhaseCreated, PhaseRunning, PhaseStopped, PhaseDeleted}`.
- Effective 5th state: `paused = (phase == PhaseRunning && paused.Load())`.
- Orthogonal flags: `pauseUnknown : atomic.Bool` (set when `SetPaused` errors or times out; cleared on any successful `SetPaused`) and `exiting : bool` (set by `watch` before awaiting execs and `MarkExited`).
- `getTask(id)` returns `ErrNotFound` when `s.task == nil || s.task.ID != id || phase == PhaseDeleted`.

| RPC | `created` | `running` (unpaused) | `paused` | `stopped` | `deleted` / absent |
|---|---|---|---|---|---|
| `Create` | `ErrAlreadyExists` | `ErrAlreadyExists` | `ErrAlreadyExists` | `ErrAlreadyExists` | OK -> `created` (`Checkpoint!=""` -> `ErrNotImplemented`; invalid spec -> `ErrInvalidArgument`; prep err -> `ErrFailedPrecondition`) |
| `Start` (init) | OK -> `running` (persists, `TaskStart`, starts `watch`; Launch/OpenSession err -> `ErrFailedPrecondition`) | `ErrFailedPrecondition` | `ErrFailedPrecondition` | `ErrFailedPrecondition` | `ErrNotFound` |
| `Start` (exec) | exec `created` & parent `running && !exiting && !paused` -> OK exec `running` (`TaskExecStarted`) | parent `!running \|\| exiting` or exec `!created` -> `ErrFailedPrecondition` | `ErrFailedPrecondition` | `ErrFailedPrecondition` | `ErrNotFound` |
| `Kill` | `sig>64`: `ErrInvalidArgument`; `sig==0`: `ErrFailedPrecondition`; `1..64`: OK -> `stopped` (`exit=137`) | `sig>64`: `ErrInvalidArgument`; sends `SIGNAL`; init `SIGKILL` spawns `killFallback(10 s)` | `sig==0`: OK; exec `sig!=0`: `ErrFailedPrecondition`; init `sig!=0`: thaws via `SetPaused(false)` first (sets `pauseUnknown` on err; `SIGKILL` still spawns `killFallback` & returns OK) | `ErrNotFound` | `ErrNotFound` |
| `Delete` | OK -> `deleted` (`exit=0`, Cleanup/FastDelete, `TaskDelete`) | `ErrFailedPrecondition` | `ErrFailedPrecondition` | Awaits `<-watchDone` if `Session!=nil`, then OK -> `deleted` (exec releases port; init Cleanup/FastDelete) | `ErrNotFound` |
| `State` | OK `CREATED` | OK `RUNNING` | OK `PAUSED` | OK `STOPPED` + `ExitStatus`, `ExitedAt` | `ErrNotFound` |
| `Wait` | Blocks on `<-Exited()` | Blocks on `<-Exited()` | Blocks on `<-Exited()` | OK immediate | `ErrNotFound` |
| `Exec` | `ErrFailedPrecondition` | OK allocates port, adds `created` exec (`exiting` -> `ErrFailedPrecondition`, dup -> `ErrAlreadyExists`, full -> `ErrResourceExhausted`) | `ErrFailedPrecondition` | `ErrFailedPrecondition` | `ErrNotFound` |
| `ResizePty` | `ErrFailedPrecondition` | `!Terminal` -> `ErrFailedPrecondition`; else `RESIZE` (`1..65535`) -> OK | `ErrFailedPrecondition` | `ErrFailedPrecondition` | `ErrNotFound` |
| `Stats` | `ErrNotFound` | OK cgroup v2 `Metrics` (`CgroupPid()`) | OK cgroup v2 `Metrics` | `ErrNotFound` | `ErrNotFound` |
| `Pids` | OK `[]` | OK `[t.Pid()]` | OK `[t.Pid()]` | OK `[]` | `ErrNotFound` |
| `Pause` | `ErrFailedPrecondition` | OK (`PAUSE 1028`, `paused=true`, `pauseUnknown=false`, `TaskPaused`) | `!pauseUnknown`: `ErrFailedPrecondition`; `pauseUnknown`: resends idempotent `PAUSE 1028`, clears `pauseUnknown` | `ErrFailedPrecondition` | `ErrNotFound` |
| `Resume` | `ErrFailedPrecondition` | `!pauseUnknown`: `ErrFailedPrecondition`; `pauseUnknown`: resends idempotent `RESUME 1028`, clears `pauseUnknown` | OK (`RESUME 1028`, `paused=false`, `pauseUnknown=false`, `TaskResumed`) | `ErrFailedPrecondition` | `ErrNotFound` |
| `Checkpoint` | `ErrNotImplemented` | `ErrNotImplemented` | `ErrNotImplemented` | `ErrNotImplemented` | `ErrNotImplemented` |
| `Update` | `ErrNotImplemented` | `ErrNotImplemented` | `ErrNotImplemented` | `ErrNotImplemented` | `ErrNotImplemented` |
| `CloseIO` | OK (`stdinClosed=true` if `r.Stdin`) | OK (`stdinClosed=true` + `Session.CloseInput()`) | OK (same as `running`) | OK (same as `running`) | `ErrNotFound` |
| `Connect` | OK `{ShimPid, TaskPid}` | OK `{ShimPid, TaskPid}` | OK `{ShimPid, TaskPid}` | OK `{ShimPid, TaskPid}` | OK `{ShimPid, TaskPid: 0}` |
| `Shutdown` | `!Now`: no-op OK; `Now`: shutdown | `!Now`: no-op OK; `Now`: shutdown | `!Now`: no-op OK; `Now`: shutdown | `!Now`: no-op OK; `Now`: shutdown | OK calls `Shutdown()` |

Additional rules:
- When `!paused && pauseUnknown && init && sig != 0`, `Kill` performs a best-effort `SetPaused(false)` before sending `SIGNAL` (`service.go:620-625`).
- Init exit is republished every `ExitRepublishInterval = 10 s` up to `ExitRepublishTimes = 6` times until `PhaseDeleted`; if `oom`, `TaskOOM` precedes every `TaskExit` (`service.go:558-577`).
- Port allocator (`service.go:52-59, 749-765, 941-950`): init uses fixed port `1028` (`1028..1030`, `1031` unused); exec allocates from LIFO `freePorts`, else `nextPort` starting at `1032` stepping by `+4` up to `65528` (`16125` concurrent execs). On exec `Delete`, if `t.guestKnows`, port returns to `freePorts` ONLY after `RELEASE <port> 0 0` (`8 s` timeout) returns `OK`.

## 3. Port-1025 `vesper-console serve` wire protocol

Transport: `AF_VSOCK` stream port `1025`, enforcing `sa.CID == 2` (`VMADDR_CID_HOST`) on port `1025` and all stdio ports (`serve_linux.go:25, 81-84, 784`). Over Firecracker `v.sock`, host sends `"CONNECT <port>\n"` and reads `"OK <host_port>\n"` byte-by-byte.

```abnf
request      = header LF [ payload ]
header       = op SP port SP arg3 SP arg4          ; exact 4 whitespace-delimited fields
port         = 1*DIGIT                             ; decimal uint32 in 1028..=65528 with port mod 4 == 0
op           = "MOUNT_ROOT" / "UNMOUNT_ROOT" / "CONFIGURE" / "RUN" / "EXEC"
             / "SIGNAL" / "RESIZE" / "ABORT" / "RELEASE" / "PAUSE" / "RESUME"
error-reply  = "ERROR {\"stage\":\"" stage "\",\"message\":\"" sanitized "\"}" LF
             / "ERROR " runc-json-log-line LF
```

| Verb | Request line | Payload | Key guards & wire replies |
|---|---|---|---|
| `MOUNT_ROOT` | `MOUNT_ROOT <port> <sectors> 0` | None | `warmStandbyMarker` present; `sectors > 0`; `cfgMu`; `pending && !configured`; `O_CREAT\|O_EXCL` `/run/vesper-mountroot.lock`; polls `/sys/block/vda/size == sectors` (`2 s`), `BLKFLSBUF`, mounts ext4 `/newroot`; writes `/run/vesper-root-mounted` -> `OK\n` \| `ERROR ...`. |
| `UNMOUNT_ROOT` | `UNMOUNT_ROOT <port> 0 0` | None | `cfgMu`; `warmStandbyMarker`; `pending && !configured`; unmounts `/newroot/...` -> `OK\n` \| `ERROR ...`. |
| `CONFIGURE` | `CONFIGURE <port> <size> 0` | `1..16384` B `ConfigureReq` JSON | `cfgMu`; `warmStandbyMarker`; consumes the attempt reserved at startup (exclusive lock retained on failure); injects 64 B entropy (`RNDADDENTROPY` + `RNDRESEEDCRNG`), sets `CLOCK_REALTIME`, configures DOWN `eth0` (MAC, MTU, UP, IP, route, `resolv.conf`), optional `eth1` DNS (`169.254.78.2/30` + `127.0.0.11/32` + socat + `waitDNSReady` `3 s`), checks or mounts root drive, links the claimed file to `/run/vesper-configured` without replacement -> `OK\n` \| `ERROR ...`. |
| `RUN` | `RUN <port> <size> <tty>` | `1..1048576` B OCI JSON; `tty in {0,1}` | Requires `/run/vesper-configured` when started with `--warm-standby` or the warm marker is present; atomic `Mkdir(/run/sessions/p<port>)`; runs `prepareRun` (shares, volumes, docker files, `net.*` sysctls); listens on `port..port+2` -> `READY <port>\n` -> `STARTED <pid>\n` -> pre-exit `syncGuestFS` + shares unmount -> optional `OOM <count>\n` (`port == 1028`) -> `EXIT <rc>\n` \| `ERROR ...`. |
| `EXEC` | `EXEC <port> <size> <tty>` | `1..1048576` B OCI `Process` JSON | Same session sequence as `RUN` without `prepareRun`, volume sync, shares unmount, or `OOM`. |
| `SIGNAL` | `SIGNAL <port> <sig> <all>` | None | `sig in 0..64`, `all in {0,1}`; requires `dir/pid && !dir/status` -> `OK\n` \| `ERROR ...`. |
| `RESIZE` | `RESIZE <port> <rows> <cols>` | None | `rows, cols in 1..65535`; sends `TIOCSWINSZ` -> `OK\n` \| `ERROR ...`. |
| `ABORT` | `ABORT <port> 0 0` | None | Writes `abort`, kills session, polls up to `300 * 100 ms = 30 s` until `dir/status` -> `OK\n`. |
| `RELEASE` | `RELEASE <port> 0 0` | None | Refuses `port == 1028`; requires `dir/status`; awaits session exit up to `3 s`; removes `dir` -> `OK\n` \| `ERROR ...`. |
| `PAUSE` / `RESUME` | `PAUSE\|RESUME 1028 0 0` | None | Requires `port == 1028`, `dir/pid && !dir/status`; idempotent via `runc state` -> `OK\n` \| `ERROR ...`. |

`ErrBeforeExec` (`session.go:97-146`) is returned ONLY when (1) `len(config) == 0 || > 1 MiB`, (2) `dialPort(1025)` fails, (3) sending the header fails, or (4) guest replies `ERROR`/`FAIL` before `READY`. A failed `Launch` or optional `RelayDockerAPI` setup can discard an unused fresh root drive before `OpenSession` starts. Once the session attempt begins, only `ErrBeforeExec` allows discard. An ambiguous failure clears `builtDrive` while preserving the file.

On `OOM <count>`, host `Session.Wait()` sets `s.oom = true` and a `30 s` deadline (`ExitAfterOOM`) to receive `EXIT <uint8>`, then waits for stdout/stderr drain (`session.go:243-262`).

### One-shot configuration evidence

The [warm console](../../../shim/cmd/vesper-console/serve_linux.go) checks
the standby marker, verifies readiness is absent and exclusively creates
and closes `/run/vesper-configure.lock` **before** listening on port 1025.
A failed open or close aborts startup. A restart cannot reuse an existing
claim. The separate CLI configuration command also requires exclusive
creation, so it cannot bypass the running server.

The first header whose first token is CONFIGURE consumes `pending` under
`cfgMu` before port, size, terminal, payload and setup checks. Even an
unterminated header or a short payload consumes the attempt. MOUNT_ROOT
and UNMOUNT_ROOT require the pending state under the same mutex. A single
hard link publishes readiness only after success. A rejected duplicate
cannot revoke a previous success. A lost success reply is distinct from
a failed setup.

The [Gobra proof](../../../verification/configuration.gobra) checks the
[production decision](../../../shim/cmd/vesper-console/once.go) and a
second arbitrary attempt. [Z3](../../../verification/standby.py) proves
the invariant between steps, including observations by RUN and EXEC.
The [Go checker](../../../verification/standby/main.go) checks the startup,
mutex, dispatch, marker calls and guard against that model. It rejects
four altered programs. Native verification also requires Linux socket
and filesystem regressions.

T-SHM-1 assumes the pinned warm boot path, ordinary Go and mutex semantics,
a private guest tmpfs with atomic exclusive creation and link, and no
independent marker modification or alternate dispatch by the trusted console
or personalization code before the workload starts (TCB-7). It covers
one guest boot. It gives no liveness guarantee for a stalled request.

## 4. Warm standby pool, handoff hardening and `FastDeleteDocker`

### 4.1 Slot states (`WARM_TARGET = 2`)

```text
SlotState ::= empty | spawning | ready | claimed | draining
```

- `empty -> spawning`: under `WARM_BUILD_LOCK`, verifies toggle `"on"`, `ready < 2`, data disk mounted, acquires `idle_of(wb_mem)` via `vesper-memadmit`, spawns detached `vesper-warm hold` (`/bin/sleep 2147483647` in `NEWNET|NEWPID|NEWIPC|NEWUTS|NEWCGROUP`, no `NEWNS`, `Setsid: true`), bind-mounts `<slot>.ns`, installs default-deny iptables, creates `vd0`/`vn0` (`uid=10000`), boots jailed Firecracker (`1 vCPU`, `wb_mem`, `pids.max=256`, `memory.max=ceiling_of(wb_mem)`, `oom_score_adj=1000`, `vesper_warm_standby=1`), awaits `VESPER-WARM-STANDBY-READY` (`15 s`).
- `spawning -> ready`: under `WARM_LOCK`, atomically renames `<slot>.ready` and removes `<slot>.building`.
- `ready -> claimed`: under `WARM_LOCK`, `ctrns.Claim` verifies `slot`, `boot_id`, `mem == wantMemMiB`, Firecracker alive, `PidfdOpen(holderPid)` + post-open `ProcStartTime(holderPid) == holderStart`, bind-mounts `<slot>.ns -> $CTRNS/<id>`, removes `<slot>.ready`, and starts async `StartPrestageWarmRootfs` (`linkDriveIntoJail` -> `PATCH /drives/rootfs` -> `MOUNT_ROOT`).
- `claimed -> running` (or cold fallback): `tryWarmLaunch` checks start-time compatibility allowlist and netns predicate (`eth0` only, 1 IPv4, no global IPv6), wires `eth0 <-> vd0` (+ optional `vn0`), adopts cgroup into `/run/vesper/microvm/cgroup.<id>` under `lifecycleLock`, atomically renames jail + `memadmit` under `mem.lock`, sends `ConfigureOnly` (or `PatchAndConfigure`), and triggers refill after `300 ms`. Any failure falls back (`UnmountRoot` + `dropWarmSlot` + `ctrnsLinksDown` + cold launch).
- `ready | spawning -> draining`: `warm_drain` under `WARM_LOCK` kills active `build_pid`s and drops all slots, releasing `memadmit` entries.

### 4.2 Compatibility predicates, `SO_PEERCRED` and `FastDeleteDocker`

- Create-time eligibility (`service.go:310, 1016-1040`): `t.Docker && len(Shares) == 0 && len(vols) == 0 && !WantsDockerAPI && VCPUs == 1 && !Reserved && NetworkMode != "none" && len(Networks) <= 1 && warmToggle == "on" && slot.mem == MemMiB`.
- Start-time allowlist (`warm_handoff_linux.go:248-310`): `extra` flags strictly subset of `{--ctrns, --mem-mib N, --vcpus 1, --cpu-quota Q:P}`, `hasCtrns`, `vcpus == 1`, `rootfs != ""`, `memMiB == warmDefaultMemMiB()`, no test-fault markers, `ps.err == nil`, Firecracker alive.
- `SO_PEERCRED` & `ChrootJail` (`fc_linux.go:36-55, 100-148`): jail sockets opened via `openat2(O_PATH | O_NOFOLLOW | O_CLOEXEC, RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_MAGICLINKS)`, checked `S_IFSOCK && st.Uid == 10000`; `dialVerified` asserts `SO_PEERCRED` `cred.Uid == 10000 && cred.Pid == fcPid`. `vesper-warm patch-configure` chroots into the jail via `openat2 -> Fchdir -> Chroot(".") -> Chdir("/")`.
- `FastDeleteDocker` preconditions (`service.go:719`, `warm_handoff_linux.go:467-593`): `t.Docker && !hasShareNet && !hasVolume`, valid ID, absent `netns/<id>` / `unfs/<id>.pid` / `test-listen.<id>`, under `lifecycleLock` no `vol*.ext4`, `!hasOOMKill(cgDir)` before AND after killing cgroup PIDs via verified `PidfdOpen` + `procCgroup` check + `SIGKILL` (`2 s` poll), verifies `cgDir` and both jail paths removed before deleting `cgroup.<id>` and releasing `shim.<id>` under `mem.lock`. Any failure falls back to full `Cleanup` + `ctrns.Release`.

### 4.3 `vesper-task.json` crash recovery (`state_file.go:13-50`, `manager.go:123-161`)

Written atomically (`0600`) on `Create`, init `Start`, init `Kill` (from `created`), init `watch` exit, and init `Delete`. On shim crash (`manager.Stop`): defaults to `ExitStatus = 137`; if `vesper-task.json` has `Phase in {"stopped", "deleted"}`, preserves its recorded `ExitStatus` and `ExitedAt`; runs `Cleanup`, `ctrns.Release`, `UnmountRecursive(rootfs)`, and removes `rootfs.ext4`.

## 5. Lower-layer drive cache, OCI transformation and `D-136` DNS

### 5.1 Lower-layer drive cache (`drive_cache_linux.go:24-511`)

- Directory `/var/lib/vesper/state/microvm/drives/.cache` (`0700`, root-owned); bounds: `maxEntries = 8`, `maxBytes = 512 MiB` (allocated `st.Blocks * 512`), `maxInitLayerEntries = 64`, `maxInitLayerFileBytes = 64 KiB`, xattr max `16 KiB`.
- Eligible iff topmost `/proc/self/mountinfo` entry for `root` is `overlay`, `upper` starts with `/var/lib/docker/`, and `upper` is empty.
- Cache key: SHA-256 of `"v2\x00allow=4194304\x00"` + resolved `lowerdir` paths (recursive content/metadata/xattr hash for `*-init/diff`, excluding ephemeral `{trusted,user}.overlay.{origin,uuid}`) + `uids` + `gids`.
- Cloned via `SEEK_DATA`/`SEEK_HOLE` + `copy_file_range` (`4 MiB` chunks) under `.admit` lock; stored only if `dockerLowerKey` still matches after `buildExt4` and `freeBytes - needBytes >= MemTotal + 512 MiB`. Evicts `.tmp-*` older than `300 s` and oldest `st.Mtim.Sec` (LRU) until within both bounds.

### 5.2 OCI field transformation (`shim/internal/bundle/{guest.go, docker.go}`)

- Preserved verbatim: `Process.Capabilities` (if non-nil; nil legacy `ctr` specs receive all 41 Linux 6.12 caps), `NoNewPrivileges`, `OOMScoreAdj`, `Linux.Seccomp`, `MaskedPaths`, `ReadonlyPaths`.
- Stripped: `ApparmorProfile`, `SelinuxLabel`, `UserNamespace`.
- Rewritten: `NetworkNamespace` -> `"/proc/1/ns/net"`; `net.*` sysctls -> `io.vesper.net-sysctls`; `sysfs` -> ro rbind `/sys`; own `resolv.conf`/`hosts`/`hostname` (`<= 64 KiB`, `O_NOFOLLOW`) -> `io.vesper.docker-files`; named volumes -> `/dev/vd{b+i}` + `io.vesper.volumes`; shares -> `io.vesper.shares`; `/sbin/docker-init` -> ro rbind `/sbin/tini-static`; docker socket -> `dockersock.GuestSocket`.
- Refused: non-empty input `ns.Path`, `Root.Readonly`, `Hooks`, `Linux.Devices`, unapproved host binds, NUL in args/env, env lacking `=`.

### 5.3 `vesper-dns` and `D-136` netns DNS isolation

- `vesper-dns` (`cmd/vesper-dns/main.go`, `internal/dnsfwd/`): binds `:53` UDP/TCP, irreversibly drops to `uid=65534` (asserts `Setuid(0) != nil`), answers `{host,gateway}.docker.internal` with default gateway IPv4 (`TTL 30 s`), returns NODATA for `AAAA` when no non-`lo` IPv6 default route exists, forwards to up to `3` upstream resolvers (`2` passes, `1500 ms` per upstream, `3500 ms` total budget). Caps: `maxInFlightUDP = 256` (`32` per non-local source), `maxTCPConns = 64` (`8` per non-local source), `MaxUDP = 4096`, `MaxTCP = 65535`, `tcpIdle = 10 s`, `tcpLife = 30 s`.
- Container netns isolation (identical in cold `vesper-microvm:885-942` and warm `warm_handoff_linux.go:618-682`): sets netns `ip_local_port_range = "61000 61999"`; `ethK` ingress `tc` priorities `1` (UDP sport `53` dport `61000-61999` -> `ok`), `2` (TCP sport `53` dport `61000-61999` -> `ok`), `3` (ARP reply to `$ETH_MAC` -> `ok`), `4` (IP -> `vdK`), `5` (ARP -> `vdK`), `9` (`matchall` -> `vdK`). `vdK` ingress anti-spoof allows only guest `$MAC`/`$IP` (prio `1` IP, prio `2` ARP) and drops all else (prio `9`). Tap `vn0` (`169.254.78.1/30` <-> `.2/30`, `1 MiB/s`, `200 ops/s`) DNATs `:53` to `127.0.0.11:<UDP|TCP>` (`connlimit > 16` TCP SYN drop); `INPUT -i eth+` accepts ONLY `ESTABLISHED` sport `53` dport `61000:61999` (`VESPER_DNS_REPLY`) under default `DROP`.

## 6. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-SHM-1` | **One-shot configuration finality**: a warm standby guest executes `CONFIGURE` at most once; any failed `CONFIGURE` leaves `/run/vesper-configure.lock` in place, preventing reuse or `RUN`. | Gobra / Z3 / TLA+ | `TCB-7` (`O_CREAT \| O_EXCL` on guest `/run` tmpfs and `vesper-console` before untrusted workload starts). |
| `T-SHM-2` | **No PID-reuse kill or socket spoofing**: every warm-holder check/kill verifies `(pidfd, ProcStartTime)` after `PidfdOpen`, every cgroup kill verifies `procCgroup(pid)`, and every jail API/vsock connection verifies `SO_PEERCRED` `(uid == 10000, pid == fcPid)`. | Verus / audit | `TCB-3`, `TCB-4`, `TCB-5`. |
| `T-SHM-3` | **Port-allocator non-aliasing**: no exec port in `1032..=65528` is reallocated to a new exec while the guest still holds `/run/sessions/p<port>`. | TLA+ | `TCB-4`; port pushed to `freePorts` only if `!t.guestKnows` or `RELEASE` returns `OK`. |
| `T-SHM-4` | **Drive preservation on uncertain start**: a newly built container drive is discarded on `Start` error ONLY when pre-session setup (`Launch` or `RelayDockerAPI`) fails or `OpenSession` returns `ErrBeforeExec` (strictly before `runc` starts). | TLA+ | `TCB-4`, `TCB-7`; Section 3 `ErrBeforeExec` cases 1..4. |
| `T-SHM-5` | **DNS isolation (`D-136`)**: unsolicited traffic on `ethK` cannot reach the netns stack unless it matches `ESTABLISHED` sport `53` dport `61000..=61999` (disjoint from guest ephemeral range `32768..=60999`), and `vdK` cannot spoof another MAC or IP. | Lean 4 / Verus | `TCB-3` (`tc` flower + iptables conntrack), `TCB-4`, `TCB-5`. |
