---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: named volumes, thin admission and flush barrier (`vesper-volumes`)

This specification defines the complete lifecycle, mutual-exclusion protocol, ext4 identity verification, pre-exit flush barrier, generation preservation (`COR-01`), and thin-provisioned storage admission for Docker named volumes and container root drives in Vesper. It is intended for TLA+ (volume state machine, hard-link mutual exclusion, cleanup safety, crash-recovery preservation) and Lean 4 or Verus (disk-admission arithmetic and ext4 superblock parsing).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Volume naming, generation, sweep | `shim/internal/volumes/volumes.go`, `volumes_linux.go` | Validates names, computes `statx` generation, sweeps absent/mismatched images, manages `.preserved/` |
| Thin disk admission and seeding | `shim/internal/backend/docker_linux.go` | Enforces `.admit` lock, computes `freeBytes` and `growthPool`, stages ext4 images via `mke2fs`/`debugfs` |
| Hard-link exclusivity and cleanup guard | `systemvm/overlay/usr/local/bin/vesper-microvm` | Links `<vol>.ext4` into `<jail>/root/vol<n>.ext4`, checks `st_nlink == 2`, guards `rm -rf` while jailer alive |
| Guest superblock verify and `volsync` | `shim/cmd/vesper-console/volumes_linux.go`, `serve_linux.go` | Verifies 16-byte ext4 label and dirty bit, runs pre-`EXIT` `syncfs` barrier |
| `AuthZRes` volume discard | `shim/internal/authz/server.go` | Triggers `SweepRemoved()` and `RemovePreserved(name)` on 2xx volume delete/prune |

## 2. Constants and path layout

| Symbol | Value | Source |
|---|---|---|
| `VolumesDir` | `"/var/lib/vesper/state/microvm/volumes"` (`0700`) | `volumes.go:19` |
| `PreservedDir` | `"/var/lib/vesper/state/microvm/volumes/.preserved"` (`0700`) | `volumes.go:120` |
| `BuildDir` | `"/var/lib/vesper/state/microvm/drives/.build"` (`0700`) | `docker_linux.go:226` |
| `AdmitLock` | `"/var/lib/vesper/state/microvm/drives/.admit"` (`0600`) | `docker_linux.go:159, 321` |
| `HostFreePath` | `"/run/vesper/hostfree"` (body `<bytes> <unix_s>`, valid age `[-5, 120]` s) | `docker_linux.go:474-498` |
| `volumes.Max` | `8` (`/dev/vdb` .. `/dev/vdi`, `drive_id="vol1".."vol8"`) | `volumes.go:22`, `vesper-microvm:1580` |
| `VolumeAllowanceKiB` | `8388608` KiB (`8 GiB`) | `docker_linux.go:42` |
| `DriveAllowanceKiB` | `4194304` KiB (`4 GiB`) | `docker_linux.go:36` |
| `DriveGrowthPoolBytes` | `4294967296` B (`4 GiB`) | `docker_linux.go:38` |
| `GuestLabelRetry` | `50 ms` interval, up to `3 s` total | `shim/cmd/vesper-console/volumes_linux.go:42` |
| `CleanupKillWait` | `50 * 20 ms = 1 s` | `vesper-microvm:216, 1754` |
| `ReapInterval` | `10 s` (`vesper-microvm volumes-sweep` + `fstrim`) | `vesper-microvm-reaper` |

## 3. Volume identity, naming and ext4 image construction

```text
Named(n)     <=> n matches ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$
              /\ n does not match ^[0-9a-f]{64}$                (volumes.go:25-35)

BindSourceRe ::= ^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?volumes/([^/]+)/_data$

Generation(dir):
  st = statx(AT_FDCWD, dir, AT_SYMLINK_NOFOLLOW, STATX_BTIME | STATX_INO)
  require (st.Mask & STATX_BTIME) != 0                          (volumes_linux.go:10-19)
  return format("%x-%x-%x", st.Btime.Sec, st.Btime.Nsec, st.Ino)

Label(name)  = "vv" + hex(sha256(name)[0..7))                   // 7 bytes -> 14 hex chars -> 16 bytes exact
ImagePath(n, gen) = VolumesDir + "/" + n + "@" + gen + ".ext4"
```

Seeding and sizing (`docker_linux.go:215-296, 303-409`, `backend.go:302-312`):

1. Acquire `flock(LOCK_EX)` on `AdmitLock`.
2. Run `volumes.Sweep()`:
   - For every `<n>@<gen>.ext4` in `VolumesDir` with `st_nlink == 1`:
     - If dockerd volume directory `<n>` does not exist: unlink image.
     - If directory exists with `Generation(dir) != gen`: move image to `PreservedDir/<n>@<gen>.ext4`.
   - Images with `st_nlink >= 2` (mounted in a jail) are never touched.
3. Preserved-image refusal (`COR-01`): if `PreservedFor(n)` finds any matching image in `PreservedDir`, refuse to reseed (prevents silent data loss after dockerd volume recreation; operator clears via `DELETE /volumes/{name}` or manual recovery).
4. Compute image size in KiB (`diskUsageKiB`, `backend.go:302-312`):
   ```text
   usedKiB = sum(((info.Size() + 4095) / 4096) * 4 for every filepath.Walk entry in source _data)
   seedKiB = usedKiB + (usedKiB / 5) + 4096
   sizeKiB = seedKiB + 8388608                      // minimum 8,392,704 KiB
   ```
5. Check thin admission (Section 6) with `needKiB = seedKiB`, `extraRoomBytes = 0`.
6. Create staging file `BuildDir/<32-hex>` with `O_CREAT | O_EXCL`, temporarily chown to container root `(hu, hg)` while `mke2fs -L Label(n) ... <tmp> <sizeKiB>K` creates and sizes the sparse ext4 filesystem (no `ftruncate` call), run `debugfs -w -R "rmdir lost+found"` iff source `_data` lacked `lost+found`, chown back to `0:0`, verify `fstat(fd).(Dev, Ino) == lstat(stage).(Dev, Ino)`, `f.Sync()`, `os.Rename(stage, ImagePath(n, gen))`, `dir.Sync()`.

Attaching any named volume disables the warm standby pool and disables `FastDeleteDocker` for that container.

## 4. State machine and hard-link mutual exclusion

Volume image states:

```text
State_Vol in { unseeded, seeded, mounted, preserved, removed }
```

| Transition | Trigger | Guard | Effect |
|---|---|---|---|
| `unseeded -> seeded` | `PrepareVolume` | `AdmitLock` held; `PreservedFor(n) == {}`; thin admission succeeds | Creates `<n>@<gen>.ext4` (`st_nlink == 1`) |
| `seeded -> mounted` | `vesper-microvm launch` | `ln <vol> <jail>/root/vol<k>.ext4` followed by `stat -c %h <vol> == 2` | Attaches Firecracker drive `vol<k>` (`cache_type="Writeback"`) |
| `mounted -> seeded` | `vesper-microvm cleanup` | Jailer process dead (`SIGKILL` + wait up to `50 * 20 ms = 1 s`) | Removes `<jail>/root/vol<k>.ext4`, restoring `st_nlink == 1` |
| `seeded -> preserved` | `volumes.Sweep()` | `st_nlink == 1` and dockerd dir exists with `gen' != gen` | Renames image into `PreservedDir` |
| `seeded -> removed` | `Sweep()`, `SweepRemoved()`, or `volumes-sweep` | `st_nlink == 1` and dockerd dir absent | Unlinks image (and `fstrim /var/lib/vesper/state` on periodic sweep) |
| `preserved -> removed` | `vesper-authz` `AuthZRes` on 2xx `DELETE /volumes/{name}` | `st_nlink == 1` | Calls `RemovePreserved(name)` |

### 4.1 Hard-link mutual exclusion (`vesper-microvm:1580-1597`)

```text
ln "$vol" "$root/vol$vn.ext4"
links = stat -c %h "$vol"
if links != 2 then
  cleanup "$id"
  return "ERR volume busy"
```

### 4.2 Cleanup guard (`vesper-microvm:1746-1758`)

When cleaning up a microVM whose jail contains any `vol*.ext4`:

```text
send SIGKILL to jailer PID
wait up to 50 * 20 ms = 1 s for process exit
if process still alive then
  return "ERR cleanup: <id> is still going"    // DO NOT rm -rf jail!
```

Refusing `rm -rf` while Firecracker is still alive preserves `st_nlink == 2` so no second microVM can mount the image concurrently until `reap` observes process death and finishes cleanup.

## 5. Guest ext4 verification and pre-`EXIT` `volsync` barrier

### 5.1 Superblock check (`shim/cmd/vesper-console/volumes_linux.go:22-82`)

Before mounting `/dev/vd{b..i}` inside the guest:

1. Retry every `50 ms` up to `3 s` reading `1024` bytes at byte offset `1024` from `/dev/vd<x>`.
2. Verify ext4 magic: `sb[0x38] == 0x53 && sb[0x39] == 0xEF`.
3. Extract 16-byte volume label `sb[0x78..0x88)` (NUL-trimmed) and dirty bit `dirty = (sb[0x60] & 0x04) != 0` (`EXT4_FEATURE_INCOMPAT_RECOVER`).
4. Fail mount if `label != v.Label` or `(v.ReadOnly && dirty)`.
5. Mount with `nosuid,nodev` (RW) or `nosuid,nodev,ro,noload` (RO).

### 5.2 Pre-`EXIT` `volsync` barrier (`shim/cmd/vesper-console/volumes_linux.go:88-196`, `serve_linux.go`)

1. Before launching `runc`, for every distinct RW volume device, the guest init mounts it at `<dir>/volsync/<base(dev)>` (`0700`, `MS_NOSUID | MS_NODEV`) and retains an open directory fd (`O_RDONLY | O_DIRECTORY | O_CLOEXEC`).
2. After the container process exits (`cmd.Wait()`):
   - Call `unix.Syncfs` on `/newroot`.
   - For each retained RW volume fd `vf`: call `unix.Syncfs(vf.fd)`, `Close(vf.fd)`, `Unmount(vf.dir)`, `Remove(vf.dir)`.
   - If `shares.mounted`, call `unix.Sync()` and `shares.UnmountAll()`.
3. Fail-closed exit protocol: if any flush step returns an error, the guest emits `ERROR {"stage":"flush",...}` and omits `EXIT <rc>` so the shim does not report a clean exit with un-flushed volume writes.

## 6. Thin-provisioned storage admission (`docker_linux.go:36-42, 474-565`)

Executed under `flock(LOCK_EX)` on `AdmitLock`:

```text
statfsFree = Statfs("/var/lib/vesper/state").Bavail * Bsize
hostFree   = if HostFreePath parses two ints "<bytes> <ts>" with bytes >= 0 /\ ts > 0
                /\ (now.Unix() - ts in -5..=120)
             then bytes else +inf
freeBytes  = min(statfsFree, hostFree)

// Scans DriveDir (/var/lib/vesper/state/microvm/drives/*.ext4) ONLY; does NOT scan VolumesDir.
existingRoom = min(4 GiB, sum(max(0, st.Size - st.Blocks * 512) for *.ext4 in DriveDir))
growthPool   = min(4 GiB, existingRoom + extraRoomBytes)
  where extraRoomBytes = 4 GiB for a container root drive, 0 for a named volume

reserveBytes = MemTotal_bytes                  // from /proc/meminfo
admit(needKiB) <=> freeBytes - growthPool - (needKiB * 1024) >= reserveBytes
```

If `admit(needKiB)` fails on the first check, the shim invokes `vesper-microvm drives-sweep` and recomputes once before rejecting.

## 7. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-VOL-1` | **Single-writer mutual exclusion**: at no point do two live Firecracker processes hold open descriptors to the same `<n>@<gen>.ext4` image. | TLA+ | `TCB-3` (POSIX atomic `link` and `st_nlink` accounting), `TCB-4`, `TCB-5`, cleanup guard Section 4.2. |
| `T-VOL-2` | **No silent overwrite across recreation (`COR-01`)**: if a dockerd volume directory is replaced (new `(btime, ino)`), any existing unmounted image is moved to `PreservedDir`, blocking reseed until explicit `DELETE /volumes/{name}` or operator intervention. | TLA+ | `TCB-3` (`statx` `STATX_BTIME` supported by ext4 data disk), `TCB-4`. |
| `T-VOL-3` | **Identity and clean-RO mount integrity**: the guest never mounts a volume whose ext4 superblock label differs from `"vv" + hex(sha256(name)[0..7))` and never mounts a dirty image with `ro,noload`. | Lean 4 / Verus | `TCB-5`, `TCB-7` (guest kernel ext4 driver and `vesper-console`). |
| `T-VOL-4` | **Flush before exit**: on a clean `EXIT <rc>` report from the guest, `syncfs` has succeeded on `/newroot` and every RW volume mount. | TLA+ | `TCB-7` (guest init reaches Section 5.2 and is not killed externally by `SIGKILL` of the jailer). |
| `T-VOL-5` | **Known bound (symmetric livelock under simultaneous mount)**: because `vesper-microvm` links before checking `st_nlink == 2`, two concurrent launches of the same volume can both observe `st_nlink == 3` and both fail with `ERR volume busy` (safety holds; liveness requires caller retry). | Model note | `vesper-microvm:1580-1597`. |
| `T-VOL-6` | **Known bound (read-only volumes still claim exclusive hard link)**: `vesper-microvm` enforces `st_nlink == 2` uniformly for both RW and RO volume mounts, so two containers cannot mount the same named volume read-only at the same time. | Model note | `vesper-microvm:1580-1597`. |
