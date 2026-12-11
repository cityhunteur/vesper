---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: shared host mounts and read-only protection (`vesper-unfs`)

This specification defines the complete normative behaviour of Vesper's host-directory sharing plane: the `vesper-unfs` supervisor, its inline `ID.prot.list` protocol, the `unfs3` identity-protection and anchor-protection patches, the 6 bounded stores and eviction policies, the sandbox/seccomp/cgroup confinement model, and the conditional read-only safety theorem separating accepted host-race windows (`TD-074`, `TD-080`, `TD-081`).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8` and `ADV-1` through `ADV-5`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Supervisor & sandbox | `shim/internal/unfs/sandbox_linux.go`, `config.go`, `seccomp_linux.go`, `shim/cmd/vesper-unfs/main.go` | Builds isolated mount/PID/IPC/UTS namespace, clones virtiofs mounts via `open_tree`/`openat2`, installs seccomp filter, drops capabilities |
| Durable protection & holds | `shim/internal/unfs/protect.go`, `hold_linux.go` | Persists `ID.prot`, manages persistent hold namespace `ID.prot.d/ns`, writes/appends `ID.prot.list` |
| File reattach & anchor watcher | `shim/internal/unfs/reattach_linux.go`, `anchor_linux.go` | Watches replaced RO files and ancestor anchor chains on `1 s` ticks, enforces rate limit and `1 MiB` list rotation |
| Patched `unfs3` server | `third_party/unfs3/patches/0001..0008*.patch`, `third_party/unfs3/unfsd-aarch64.sha256` | Serves NFSv3 over `169.254.77.1:2049` with identity and anchor protection |
| Guest NFS mount client | `shim/internal/shares/guest_linux.go`, `shares.go` | Probes `169.254.77.1:2049` and mounts exports with bounded per-mount timeout |
| Launcher & cgroup wiring | `systemvm/overlay/usr/local/bin/vesper-microvm` | Places `vesper-unfs` in `/sys/fs/cgroup/vesper-unfs/<id>`, supervises respawn, rate-limits share tap |

Relied-on axioms: `TCB-1` (Apple virtio-fs host-directory boundary), `TCB-3` (System VM Linux VFS, FUSE `FUSE_SUPER_MAGIC = 0x65735546`, `openat2`, `open_tree`, `mount_setattr`, `seccomp`, `nsfs`), `TCB-4` (`vesper-unfs` supervisor), `TCB-5` (Firecracker tap rate limiter), `TCB-6` (pinned `unfsd-aarch64` binary).

## 2. Inline `ID.prot.list` grammar and fail-closed parser (`0006-protect-by-identity.patch`)

Location inside sandbox: `/etc/exports.protect` (`sandbox_linux.go:722-728`), read-only bind (`MOUNT_ATTR_RDONLY | NOSUID | NODEV | NOEXEC`, `sandbox_linux.go:433`) of supervisor's `$UNFS/<id>.prot.list` (`0644`, `protect.go:231-246`).

### 2.1 Constants

| Symbol | Value | Source |
|---|---|---|
| `PROT_FIXED` | `256` (max `i` records) | `0006-protect-by-identity.patch:136` |
| `PROT_SEEN` | `768` (ring capacity for `s` + `p`-discovered objects) | `0006-protect-by-identity.patch:137` |
| `PROT_PATHS` | `64` (max `p` records; matches `unfs.MaxSources = 64`) | `0006-protect-by-identity.patch:138`, `config.go:24` |
| `PROT_LINKS` | `40` (max consecutive symlink hops in `prot_check`) | `0006-protect-by-identity.patch:139` |
| `PROT_ANCHORS` | `2048` (ring capacity for `a` records) | `0006-protect-by-identity.patch:140` |
| `MAX_LINE_BYTES` | `NFS_MAXPATHLEN + 7` (buffer `NFS_MAXPATHLEN + 8`) | `0006-protect-by-identity.patch:109-110, 284` |
| `maxListGrowth` | `1048576` B (`1 MiB`, triggers sandbox restart + fresh inode) | `reattach_linux.go:65` |

### 2.2 ABNF grammar (`0006:97-118, 260-327`, `protect.go:95-123`)

```abnf
prot-list  = *( record LF ) [ partial-line ]
record     = p-rec / i-rec / s-rec / a-rec
p-rec      = "p /" *( %x01-09 / %x0B-FF )          ; absolute path, no NUL, no LF
i-rec      = "i " dec-u64 " " dec-u64              ; fixed read-only object (dev, ino)
s-rec      = "s " dec-u64 " " dec-u64              ; dynamic seen object (dev, ino)
a-rec      = "a " dec-u64 " " dec-u64              ; anchor directory (dev, ino)
dec-u64    = 1*DIGIT                               ; unsigned base-10, no sign/space/ERANGE
LF         = %x0A
```

### 2.3 Partial-line handling, fail-closed triggers and replay suppression

- A trailing partial line lacking `LF` at `feof(f)` is left unread (`prot_off` unchanged) and retried on the next `prot_refresh` (`0006:290-297`).
- `prot_broken := TRUE` on ANY of (`0006:288-408`):
  1. `snprintf("%s.protect", opt_exports) >= NFS_MAXPATHLEN`.
  2. `fopen` fails with `errno != ENOENT` on full load, or `fopen`/`fseeko` fails on incremental append read. (`ENOENT` on full load yields `prot_have = FALSE`.)
  3. `fstat` fails on the open list fd.
  4. Line missing `LF` when `!feof(f)` (line exceeds `NFS_MAXPATHLEN + 7` bytes or contains embedded NUL).
  5. `ferror(f)` is set.
  6. Unknown record tag, malformed `dec-u64` pair, or `p` path not starting with `'/'`.
  7. Count of `i` records exceeds `256` (`PROT_FIXED`), or count of `p` records exceeds `64` (`PROT_PATHS`), or `strdup` OOM.
- Exceeding `768` `s` lines or `2048` `a` lines does NOT set `prot_broken`; oldest LRU entries are evicted instead.
- Fail-closed effect: whenever `prot_broken == TRUE`, `exports_prot`, `exports_prot_follow`, and `exports_anchor` unconditionally return `NFS3ERR_ROFS`. Recovery from offset `0` is retried at most once per wall-clock second (`time(NULL) != prot_at`).
- Replay suppression: `(prot_told_ino, prot_told)` records the highest offset already ingested for `s`/`a` lines on the current inode; full re-reads of the same inode (e.g. `SIGHUP` export reload) skip `s`/`a` lines with `prot_off <= prot_told` so LRU ages are preserved. Inode change or `st_size < prot_told` resets `prot_told = 0`.
- 1 MiB rotation: when `w.grown > 1048576`, supervisor kills sandbox (`SIGKILL`, `reattach_linux.go:437-441`, `anchor_linux.go:387-390`); `supervise-daemon` respawns `vesper-unfs run`, which publishes a fresh `ID.prot.list` via atomic temp+rename (new inode).

## 3. Atomic visibility invariant and NFSv3 mutating-RPC predicates

### 3.1 Told-before-attached ordering

1. Supervisor opens `ID.prot.list` with `O_WRONLY | O_APPEND | O_NOFOLLOW` (`protect.go:273-275`).
2. Before `swapFile(i, tree)` attaches any replacing RO file (`reattach_linux.go:472-486`):
   - Writes `"s <dev> <ino>\n"` (`<= 44` B, atomic `O_APPEND`), then appends `"s <dev> <ino>\n"` for every active RO directory leaf (`tellLeaves()`) so leaves remain newest in `prot_seen`.
   - On write error (other than `os.ErrClosed`), does NOT attach the file and kills the server (`w.end()`).
3. On anchor-chain change (`anchor_linux.go:369-384`): appends all RO directory leaf `s` lines BEFORE appending all `a` anchor lines; kills server on write error.
4. `unfsd` calls `prot_refresh()` at every main-loop iteration (`exports_prot_tick`), at every NFSv3/MOUNTv3 dispatch, and immediately inside `exports_prot`, `exports_prot_follow`, and `exports_anchor` before judging any mutating RPC (`TD-078`, `TD-079`). Inside `prot_refresh()`: (a) ingest appended bytes or reload on inode/shrink change, then (b) `backend_lstat` every `p` path and call `prot_remember(cur[i], cur, ncur)` so active `p` objects cannot be evicted by an `s` burst.

### 3.2 Path resolution predicates (`0006:423-611`)

```text
prot_match(dev, ino) <=> (dev, ino) in prot_ids[0..prot_fixed) U prot_seen[0..prot_nseen)
```

`prot_check(path, follow, links)`:
1. Return `NFS3ERR_ROFS` if `path == ""`, `len >= PATH_MAX`, or `path[0] != '/'`.
2. Split `path` into parent `dir` and final component `leaf`.
3. `realpath(dir, real)`: if it fails, return `NFS3_OK` iff `links > 0 && errno in {ENOENT, ENOTDIR}`, else `NFS3ERR_ROFS`.
4. Walk `real` upward to `"/"`: for every ancestor directory, `backend_lstat` (error -> `ROFS`); if `prot_match(st_dev, st_ino)` -> `NFS3ERR_ROFS`.
5. If `leaf == ""` -> `NFS3_OK`.
6. `backend_lstat(real + "/" + leaf, &st)`: if `ENOENT || ENOTDIR` -> `NFS3_OK`; other error -> `NFS3ERR_ROFS`.
7. If `prot_match(st_dev, st_ino)` -> `NFS3ERR_ROFS`.
8. If `follow && S_ISLNK(st_mode)`: if `links >= 40` -> `NFS3ERR_ROFS`; `readlink` (`<= 0` -> `ROFS`); resolve relative target against `real + "/"`; recurse `prot_check(target, TRUE, links + 1)`.

Wrapper functions:
- `exports_prot(path)` = `prot_refresh(); broken ? ROFS : empty ? OK : prot_check(path, FALSE, 0)`.
- `exports_prot_follow(path)` = `prot_refresh(); broken ? ROFS : empty ? OK : prot_check(path, TRUE, 0)`.
- `exports_rw()` = `(exports_opts != -1 && (exports_opts & OPT_RW)) ? exports_prot_follow(exports_last_path) : NFS3ERR_ROFS`.
- `exports_anchor(path)`: calls `prot_refresh()`, fails closed on `broken` or invalid path, resolves `realpath(dir)`, `backend_lstat(real + "/" + leaf)`, returns `NFS3_OK` unless `S_ISDIR(st_mode)` AND `(st_dev, st_ino) in prot_anch[0..prot_nanch)` (in which case `NFS3ERR_ROFS`). Checks ONLY the named directory itself, never its ancestors.

### 3.3 Complete NFSv3 mutating-RPC table (`0006:71-77, 650-723`)

| NFSv3 RPC | Paths checked | Protected check | Anchor check | Symlink leaf rule |
|---|---|---|---|---|
| `SETATTR`, `WRITE`, `COMMIT`, `MKDIR`, `SYMLINK`, `MKNOD` | `PREP` target (`exports_last_path`) | `exports_prot_follow(path)` (via `exports_rw()`) | None | Ancestors `realpath`; leaf followed (`<= 40` hops) |
| `CREATE` | `where.dir`; `obj = dir/name` | `exports_prot_follow(where.dir)` + `exports_prot_follow(obj)` | None | Both follow leaf symlink (`UNCHECKED` create opens target) |
| `REMOVE` | `object.dir`; `obj = dir/name` | `exports_prot_follow(dir)` + `exports_prot(obj)` | `exports_anchor(obj)` | `obj` leaf NOT followed |
| `RMDIR` | `object.dir`; `obj = dir/name` | `exports_prot_follow(dir)` + `exports_prot(obj)` | `exports_anchor(obj)` | `obj` leaf NOT followed |
| `RENAME` | `from`, `from_obj`, `to`, `to_obj` | `exports_prot_follow(from)` + `exports_prot(from_obj)` + `exports_prot(to_obj)` | `exports_anchor(from_obj)` + `exports_anchor(to_obj)` | `from_obj`, `to_obj` leaves NOT followed |
| `LINK` | `link.dir`; source `old = fh_decomp(file)` | `exports_prot_follow(link.dir)` + `exports_prot_follow(old)` | None | Both follow leaf symlink |

## 4. Bounded stores and eviction policies

| # | Store | Capacity | Eviction / overflow policy | Source |
|---|---|---|---|---|
| 1 | Durable record `$UNFS/<id>.prot` (`0600`) | `MaxProtectStarts = 150` + `MaxProtectSwaps = 50` (total `<= 200 <= 256`) | Starts: first `150` kept (extras dropped). Swaps (`" r"`): LRU by last-recorded (`swaps[len-50:]`). Start seeing an existing swap promotes it to starts if `< 150`, else refreshes swap tail. | `protect.go:55-58, 145-227` |
| 2 | Persistent hold namespace `$UNFS/<id>.prot.d/ns` | Mirrors `ID.prot` (`<= 200` RO clone mounts on `1 MiB` `0700` `tmpfs` bound as `nsfs` `0x6e736673`) | Pruned after every `RecordProtectIDs` via `MNT_DETACH \| UMOUNT_NOFOLLOW` (up to 8 unmounts/path); full teardown at `unfs_start`, `unfs_stop`, `cleanup`, `reap`. | `hold_linux.go:31, 47-303` |
| 3 | Inline list `$UNFS/<id>.prot.list` | `maxListGrowth = 1048576` B (`1 MiB`) | Exceeding `1 MiB` kills sandbox (`SIGKILL`); respawn writes fresh inode via `WriteList`. | `reattach_linux.go:65, 437-441` |
| 4 | Server protected set (`prot_ids`, `prot_seen`) | `256` fixed (`i`) + `768` seen (`s` + `p`) + `64` paths (`p`) | `i > 256` or `p > 64` -> `prot_broken = TRUE`. `prot_seen` full -> LRU by `prot_clock`, excluding active `p` objects `cur[0..ncur)`. | `0006:136-150, 205-234, 409-420` |
| 5 | Anchor sets (supervisor + server) | Supervisor `maxAnchors = 1024`; server `PROT_ANCHORS = 2048` | Start with `> 1024` anchors fails start; watcher finding `> 1024` keeps previous set. Server evicts LRU by `prot_clock`; watcher re-appends all `<= 1024` active anchors on change. | `anchor_linux.go:44, 235-238, 311-386`; `0006:140, 237-258` |
| 6 | Supervisor replaced-file fd pins (`fileWatch.pins`) | `maxPins = 256` open `O_PATH` fds | FIFO: closes and drops `pins[0]` when `len(pins) > 256`. Start-time files stay pinned for process lifetime. | `reattach_linux.go:60, 538-548` |
| 7 | Per-source reattach rate limit (`fileWatch.budget[i]`) | Burst `swapBudget = 20`, `+1` per `swapRefill = 15 s` (`FileCheck = 1 s`) | Decremented by 1 per replacement/nest attempt (except `errNotTheFileOpened`); skips reattach when `budget[i] == 0`. | `reattach_linux.go:40, 50-53, 296-383` |

Open-file rlimit raised before opening sources (`sandbox_linux.go:501-525`): `filesNeeded(trees, sources) = trees + 3*maxAnchors + 1 + maxPins + sources + 64`.

## 5. Vesper `unfs3` patch set (`third_party/unfs3/patches/`)

| Patch | Files | Normative effect | Tracker |
|---|---|---|---|
| `0001-create-unchecked-keeps-data.patch` | `nfs.c` | Removes unconditional `O_TRUNC` from `CREATE`; adds `O_TRUNC` only when `mode != EXCLUSIVE && new_attr.size.set_it == TRUE`. | `TD-068` |
| `0002-fh-decode-refuses-malformed-handles.patch` | `fh.c` | Replaces `assert()` with bounds checks in `fh_decode` and `nfh_valid`, returning `NFS3ERR_STALE` on malformed handles. | `TD-065` |
| `0003-nanosecond-times.patch` | `attr.c`, `nfs.c` | Reports `st_*tim.tv_nsec`, uses `utimensat`, sets `FSINFO.time_delta = {0s, 1ns}`. | `TD-066` |
| `0004-fh-cache-keyed-by-handle-path.patch` | `fh_cache.c`, `fh_cache.h`, `nfs.c` | Keys handle cache by `(dev, ino, len, inos[0..len))` so distinct mounts/paths sharing an inode do not alias. | `TD-072` |
| `0005-svc-run-private-pollfd.patch` | `daemon.c` | Copies `svc_pollfd` into private buffer before `poll(..., 2000)` and dispatches via `svc_getreq_common` (prevents libtirpc UAF). | `TD-075` |
| `0006-protect-by-identity.patch` | `Config/exports.h`, `Config/exports.y`, `daemon.c`, `nfs.c` | Implements `<exports>.protect` parser, `exports_prot`, `exports_prot_follow`, `exports_anchor`, and `exports_prot_tick`. | `TD-073`, `TD-076`, `TD-078`..`TD-081` |
| `0007-stat-as-the-caller.patch` | `attr.c`, `backend_unix.h`, `nfs.c` | Defines `vesper_lstat`: on `st_uid != geteuid()` forces `statx(AT_STATX_FORCE_SYNC)` and re-`lstat`s; refreshes `st_cache` after `switch_user`. | `TD-097` |
| `0008-access-execute-on-noexec-mount.patch` | `nfs.c` | Grants `ACCESS3_EXECUTE` on regular files with any mode execute bit when `access(X_OK)` returns `EACCES` due to `noexec` sandbox mount and `access(R_OK)` succeeds. | `TD-114` |

## 6. Sandbox, seccomp, cgroups, timeouts and binary pin

- Namespaces (`sandbox_linux.go:447-450`): `CLONE_NEWNS | CLONE_NEWPID | CLONE_NEWIPC | CLONE_NEWUTS`, `Pdeathsig: SIGKILL`; inherits task's share network namespace.
- Rootfs and mounts (`sandbox_linux.go:114-258, 615-754`): `1 MiB` `tmpfs` (`nosuid,nodev,noexec`), `pivot_root`, old root detached/removed, final root remounted `MOUNT_ATTR_RDONLY`. `/usr`, `/lib` bound `ro,nosuid,nodev`; `/dev/null` bound `ro,nosuid,noexec`. Every share source and nest opened via `openat2(RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_MAGICLINKS | RESOLVE_NO_XDEV)` on `FUSE_SUPER_MAGIC` parent, cloned via `open_tree(OPEN_TREE_CLONE)` with `MOUNT_ATTR_NOSUID | NODEV | NOEXEC` (`+ RDONLY` for RO sources/nests). File sources live on `/s/N/f` in a `4 KiB` (`nr_inodes=4`) `RDONLY` tmpfs.
- Capabilities and UID (`sandbox_linux.go:79-80, 839-886`):
  - Root mode (`!Squash`): `Effective = Permitted = Bounding = 0x00000000000000db` (`CAP_CHOWN | CAP_DAC_OVERRIDE | CAP_FOWNER | CAP_FSETID | CAP_SETGID | CAP_SETUID`), `Inheritable = Ambient = 0`, `PR_SET_NO_NEW_PRIVS = 1`.
  - Squash mode (`Squash`): all capability sets `0`, `Setgroups(nil)`, `Setresgid/uid(65534, 65534, 65534)`, `PR_SET_NO_NEW_PRIVS = 1`.
- Seccomp denylist (`seccomp_linux.go:17-94`, default `SECCOMP_RET_ALLOW`):
  - Wrong `AUDIT_ARCH` (`!= 0xc00000b7` arm64 / `0xc000003e` x86_64) or x86_64 x32 (`nr & 0x40000000`): `EPERM`.
  - `26` unconditionally denied syscalls (`EPERM`): `keyctl`, `add_key`, `request_key`, `io_uring_setup`, `io_uring_enter`, `io_uring_register`, `userfaultfd`, `perf_event_open`, `bpf`, `ptrace`, `process_vm_readv`, `process_vm_writev`, `init_module`, `finit_module`, `delete_module`, `kexec_load`, `mount`, `umount2`, `pivot_root`, `open_tree`, `move_mount`, `fsopen`, `fsconfig`, `fsmount`, `fspick`, `mount_setattr`.
  - `clone3` -> `ENOSYS`; `setns` -> `EPERM`; `unshare` or `clone` with `arg0 & CLONE_NEWUSER != 0` -> `EPERM`.
- Cgroup, supervision, tap rate limits and timeouts:
  - `/sys/fs/cgroup/vesper-unfs/<id>`: `memory.max = 33554432` (`32 MiB`), `pids.max = 32`, `cpu.max = "100000 100000"`.
  - `supervise-daemon`: `--respawn-delay 1 --respawn-max 30 --respawn-period 60`; log bounded to `262144` B (`vesper-boundlog`).
  - Firecracker share tap (`share0`/`vs0`): `400000000` B/s, `20000` ops/s (`vesper-microvm:179-180`).
  - `StaleWait = 15 s` (`250 ms` retry), `ProbeTimeout = 3 s` (`100 ms` retry), `MountTimeout = 5 s` (child `SIGKILL`), `stopGrace = 5 s`.
  - Binary pin: `--unfsd /usr/libexec/vesper/unfsd` (digest-pinned in `third_party/unfs3/unfsd-aarch64.sha256`; requires `HasPrefix(cfg.Unfsd, "/usr/")`).

## 7. Conditional read-only safety theorem and excluded host-race windows

**Theorem `T-UNFS-1` (Conditional read-only non-mutation)**: for a single task's `vesper-unfs` instance with anchors enabled (`!TestNoAnchors`), no read-only source `s` (where `s.ReadOnly && !alsoReadWrite(srcs, s)`) and no descendant beneath an RO directory source can be mutated via any NFSv3 RPC through any export, symlink chain (`<= 40` hops), hard link, case-folded alias, rename, or server restart, PROVIDED:

1. Store capacities hold: starts `<= 150`, swaps `<= 50`, distinct anchors `<= 1024` (server `<= 2048`), live protected objects `<= 768` (`pins <= 256`), `len(srcs) <= 64`.
2. No external writer (macOS host process or another container sharing a parent RW bind) replaces or mutates the RO object or its anchor chain concurrently.
3. No pre-existing macOS hard link outside an RO directory source points to an inode inside that RO directory (`prot_check` stores the RO directory root inode, not every descendant file inode).

| ID | Excluded host-race window / proof obligation | Status / target |
|---|---|---|
| `T-UNFS-2` | **Parser fail-closed soundness**: every malformed `ID.prot.list` condition in Section 2.3 sets `prot_broken = TRUE`, causing all mutating RPCs to return `NFS3ERR_ROFS`. | Kani / Verus (`TCB-3`, `TCB-6`) |
| `T-UNFS-3` | **Told-before-attached atomicity**: supervisor never attaches a replacement file or anchor change before writing its `s`/`a` line and verifying no write error. | TLA+ (`TCB-3`, `TCB-4`) |
| `T-UNFS-4` | **Excluded window `TD-074` (RO file replaced on macOS inside RW bind, open / accepted `D-140`)**: between macOS atomic rename-over of an RO file and the next `FileCheck` (`1 s`, or `15 s` if `swapBudget` exhausted) + `AppendSeen`, the new file's `(dev, ino)` is unknown to `unfsd`; a task can mutate or rename it away in that window. | Accepted bound (`TD-074`) |
| `T-UNFS-5` | **Excluded window `TD-080` (anchor-chain directory replaced/removed/symlinked on macOS)**: between host mutation of a chain directory and the next `checkChains()` (`1 s`), the new/absent chain entry is not in `prot_anch`. | Residual host-race bound (`TD-080`) |
| `T-UNFS-6` | **Excluded window `TD-081` (RO directory replaced on macOS inside RW bind)**: between host replacement of an RO directory and `checkChains()` appending its `s` line (`~1 s`), a task can write into the new directory or hard-link a file out of it (which persists permanently). | Residual host-race bound (`TD-081`) |
