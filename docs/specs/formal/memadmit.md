---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-15
---

# Formal specification: memory admission, sizing and lock order (`vesper-memadmit`)

This specification defines the complete memory budget, microVM sizing formulas, cgroup v2 hierarchy, OOM protection classes, stale-entry reclamation rules, warm-pool pressure drain, and global lock-ordering DAG across `vesper-memadmit`, `vesper-microvm`, `vesper-vesperd`, and the Go shim. It is intended for TLA+ (deadlock freedom, budget conservation, atomic transfer) and Lean 4 or Verus (arithmetic bounds, overflow freedom, ceiling monotonicity).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Memory admission ledger | `systemvm/overlay/usr/local/bin/vesper-memadmit` | Serialises admission under `/run/vesper/mem.lock`, maintains ledger `/run/vesper/mem/<owner>.<id>`, configures `/sys/fs/cgroup/vesper-vms` |
| MicroVM sizing (Go shim) | `shim/internal/bundle/size.go` and `memory.go` | Computes `(VCPUs, CPUQuota, CPUPeriod, MemMiB, Reserved)` from OCI `config.json` |
| MicroVM launcher | `systemvm/overlay/usr/local/bin/vesper-microvm` | Computes `ceiling_of`, `idle_of`, `cpu_max_of`, `outside`, calls `vesper-memadmit`, triggers `warm_drain` on pressure |
| Warm handoff (Go shim) | `shim/internal/backend/warm_handoff_linux.go` | Atomically transfers jail directory and ledger file `shim.<slot> -> shim.<id>` under `mem.lock` |
| `vesperd` backend launcher | `systemvm/overlay/usr/local/bin/vesper-vesperd` | Admits reserved Firecracker instances under `vesper-vms/vesperd` |
| Service OOM scores | `systemvm/overlay/etc/init.d/vesper-*` | Sets `oom_score_adj = -900` on System VM control-plane services |

## 2. Constants

| Symbol | Value | Source |
|---|---|---|
| `DEFAULT_RESERVE` | `671088640` B (`640 MiB`) | `vesper-memadmit:34` |
| `PENDING_S` | `30` s | `vesper-memadmit:38` |
| `PAGE_ALIGN` | `65536` B (`64 KiB`) | `vesper-memadmit:48, 59, 79-80`; `vesper-vesperd:895` |
| `PARENT` | `"/sys/fs/cgroup/vesper-vms"` | `vesper-memadmit:37` |
| `DIR`, `LOCK`, `OVERRIDE` | `"/run/vesper/mem"`, `"/run/vesper/mem.lock"`, `"/run/vesper/mem.reserve"` | `vesper-memadmit:29-31` |
| `DefaultMemMiB` (`MEM_MIB`) | `256` MiB | `vesper-microvm:110`; `memory.go` |
| `DefaultVCPUs` (`VCPUS`) | `1` | `vesper-microvm:111`; `memory.go` |
| `MaxVCPUs` (`VCPUS_MAX`) | `32` | `vesper-microvm:112`; `memory.go` |
| `OpenMaxMiB`, `openShare` | `1024` MiB, `4` | `memory.go`; `vesper-microvm:1060-1061` |
| `guestBaseMiB` | `160` MiB | `memory.go` |
| `guestPerMiB` | `32` | `memory.go` |
| `guestPerVCPUMiB` | `8` MiB | `memory.go` |
| `guestHighMiB`, `guestHighAtMiB` | `112` MiB, `2048` MiB | `memory.go` |
| `maxLimitMiB` | `1048576` MiB (`1 TiB`) | `memory.go` |
| `minCPUPeriod`, `maxCPUPeriod`, `minCPUQuota`, `defaultCPUPeriod` | `1000`, `1000000`, `1000`, `100000` us | `size.go`; `vesper-microvm:1414` |
| `IDLE_MIB` | `128` MiB | `vesper-microvm:120` |
| `UNFS_MEM`, `UNFS_PIDS`, `UNFS_CPU` | `33554432` B (`32 MiB`), `32`, `"100000 100000"` | `vesper-microvm:170-174` |
| `WARM_TARGET` | `2` slots | `vesper-microvm:150` |
| `VPD_DEFAULT_CEILING`, `VPD_MIN_CEILING` | `671088640` B (`640 MiB`), `134217728` B (`128 MiB`) | `vesper-vesperd:104-105` |
| `PIDS_MAX_MICROVM` | `256` | `vesper-microvm:1628`; `vesper-vesperd:933` |

## 3. Closed-form sizing and ceiling functions

All `/` below denote integer floor division (`floor(a / b)`). Define `align64k(x) = (x / 65536) * 65536` and `even(x) = x + (x mod 2)`.

### 3.1 OCI bundle sizing (`shim/internal/bundle/size.go`)

Inputs: OCI `spec`, `systemCPUs : Nat`, `systemMemMiB : Nat`.

1. vCPU count `v` and CPU quota `(q, p)` (`readCPUs`):
   - Start with `v = 1`, `q = 0`, `p = 0`.
   - If `CPU.Quota != nil && *CPU.Quota > 0`:
     - `p = *CPU.Period` if `CPU.Period != nil && *CPU.Period > 0` else `100000`.
     - Reject if `p < 1000 || p > 1000000 || *CPU.Quota < 1000`.
     - `most = min(32, systemCPUs)` if `systemCPUs > 0` else `32`.
     - `q = *CPU.Quota`; `v = min((q / p) + (if q mod p != 0 then 1 else 0), most)` (overflow-safe ceiling division, `readCPUs`).
   - If `CPU.Cpus != ""`: parse comma-separated integers or `a-b` ranges into a set `S`; reject if syntax invalid or `|S| > 32`; override `v = |S|`.
   - Clamp quota (`SizeOf`): if `q > 0`, `q = min(q, v * p)`.

2. Per-vCPU overhead: `perVCPU = (v - 1) * 8` MiB.

3. **Unreserved guest memory (`Memory.Limit == nil || *Memory.Limit <= 0`) (`guestMemMiB`)**:

```text
Reserved = false
MemMiB   = even(max(256 + perVCPU, min(1024, (systemMemMiB / 4) + perVCPU)))
```

Warm pool default (`vesper-microvm:1057-1064`, `warm_handoff_linux.go:714-727`) evaluates the same formula at `v = 1` (falling back to `systemMemMiB = 2048` if `/proc/meminfo` is unreadable).

4. **Reserved guest memory (`l = *Memory.Limit > 0`) (`guestMemMiB`)**:

```text
require l <= 1048576 * 1048576                 // 1 TiB
Reserved = true
lm       = (l + 1048575) / 1048576             // ceil(l / 1 MiB)
m0       = lm + 160 + ((lm + 31) / 32) + perVCPU
m1       = if m0 > 2048 then m0 + 112 else m0
MemMiB   = even(max(256 + perVCPU, m1))
```

Gobra checks [guestMemMiB](../../../shim/internal/bundle/memory.go) against
[integer formulas](../../../verification/memory.gobra) with overflow checking.
For 1–32 vCPUs and nonnegative System VM memory it covers all signed 64-bit
limits, including rejection above 1 TiB. The two-call proof compares both
vCPU counts and limits for reserved guests, and vCPU counts and System VM
memory for unreserved guests. It makes no monotonicity claim across the
reservation boundary.

The [caller checker](../../../verification/control/sizing.go) matches the complete
control flow of `SizeOf` and its OCI adapters to the call rules in `memory.gobra`.
For a positive limit the three resource pointers must be present. The CPU quota
branch either rejects the period or invokes `quotaSize` within its bounds. A
nonempty CPU list overrides the CPU count. The parser starts with an empty map.
Every successful part supplies ordered nonnegative endpoints to `insertRange`.
Its loop decreases the remaining distance and stops before incrementing MaxInt.
The map has 1–32 keys after each successful part, including the last. Therefore
`finishSizing` receives a valid CPU count and bounded period. Its positive-limit
result is the same mathematical function used by the monotonicity proof.

T-MEM-4 concerns the resulting vCPU count for accepted CPU configurations.
It relies on TCB-4, a stable decoded OCI spec, a 64-bit Go runtime with sufficient
resources, the normal contracts of `strings`, `strconv.Atoi` and Go maps, and
the checked syntax rules. Shell arithmetic and cgroup operations are separate
obligations.

### 3.2 Cgroup limits and admission bookings

For any valid even `M >= 256` (MiB):

```text
ceiling_of(M)   = (M + 96 + ((M - 256) / 128)) * 1048576             (vesper-microvm:113)
ceiling'(M)     = ceiling_of(M) + (if snaproom then M * 1048576 else 0)  (vesper-microvm:1460)
idle_of(M)      = (128 + ((M - 256) / 64)) * 1048576                 (vesper-microvm:121)
cpu_max_of(q,p) = (q + (p / 4), p)                                   (vesper-microvm:131)
```

Note: `--snapshot-room` and `--rootfs` are mutually exclusive (`vesper-microvm:1426`).

Outside-parent memory `outside` (`vesper-microvm:1463-1467, 1492-1493`):

```text
copies  = if jail_base(id) == "/srv/jailer" then
            size(Image) + size(initrd.gz) + (if rootfs != "" then size(rootfs) else 0)
          else 0                              // --ctrns uses ext4 data disk
unfs    = if unfs_srcs != "" then 33554432 else 0
outside = copies + unfs
```

Booking tuple `(book, outside, res_min)` passed to `vesper-memadmit acquire`:

| Caller | `book` | `outside` | `res_min` | Source |
|---|---|---|---|---|
| Shim (`reserve=1`) | `ceiling'(M) + outside` | `copies + unfs` | `ceiling'(M)` | `vesper-microvm:1486-1494` |
| Shim (`reserve=0, snaproom=1`) | `ceiling'(M) + outside` | `copies + unfs` | `0` | `vesper-microvm:1486-1494` |
| Shim (`reserve=0, snaproom=0`) | `idle_of(M) + outside` | `copies + unfs` | `0` | `vesper-microvm:1486-1494` |
| Warm standby slot | `idle_of(M_warm)` | `0` | `0` | `vesper-microvm:1218-1234` |
| `vesper-vesperd` instance | `ceiling` (`128 MiB .. MemTotal`) | `0` | `align64k(ceiling)` | `vesper-vesperd:881-896` |

## 4. Ledger state space and transitions

### 4.1 State variables

```text
Owner ::= "shim" | "vesperd"
ID    ::= ^[A-Za-z0-9-]{1,64}$                 (vesper-memadmit:41)

Entry = {
  bytes    : Nat,
  outside  : Nat,
  reserved : Nat,
  mtime    : Timestamp
}

State_Mem:
  total   : Nat                                // MemTotal_KiB * 1024
  reserve : Nat                                // override or 671088640
  ledger  : (Owner * ID) -> Option(Entry)      // /run/vesper/mem/<owner>.<id>
  cap     : Nat                                // /sys/fs/cgroup/vesper-vms/memory.max
  min_top : Nat                                // /sys/fs/cgroup/vesper-vms/memory.min
  min_fc  : Nat                                // .../firecracker/memory.min
  min_vpd : Nat                                // .../vesperd/memory.min
```

Derived budget: `budget = align64k(total - reserve)`.

### 4.2 Stale-entry reclamation (`committed()`, `vesper-memadmit:93-116`)

Under `flock(/run/vesper/mem.lock)`, an entry `(owner, id) -> e` is **live** iff `e.bytes` is decimal digits and at least one of the following holds:

1. Cgroup directory exists: `PARENT/firecracker/<id>` (if `owner == "shim"`) or `PARENT/vesperd/<id>` (if `owner == "vesperd"`).
2. Mapped warm-standby cgroup exists (only if `owner == "shim"`): `/run/vesper/microvm/cgroup.<id>` contains a valid `ID` `cm` and `PARENT/firecracker/<cm>` exists (`vesper-memadmit:103-106`).
3. Tmpfs or vesperd jail exists: `/srv/jailer/firecracker/<id>` (`shim`) or `/var/lib/vesper/state/vesperd/jailer/firecracker/<id>` (`vesperd`).
4. Data-disk jail exists (only if `owner == "shim"`): `/var/lib/vesper/state/microvm/jailer/firecracker/<id>`.
5. Pending launch grace: `now - e.mtime < 30` (`PENDING_S`).

Every non-live entry is unlinked (`rm -f`) and excluded from the ledger sums:

```text
sum_bytes = sum(e.bytes for live e)
sum_out   = sum(e.outside for live e)
sum_rshim = sum(e.reserved for live e where owner == "shim")
sum_rvesp = sum(e.reserved for live e where owner == "vesperd")
```

### 4.3 Hierarchical `setup(out, rshim, rvesp)` (`vesper-memadmit:52-88`)

```text
cap'     = align64k(budget - out)
require cap' > 0                               // else fail setup
if old_max == max or cap' < old_max:
    require a valid memory.current reading <= cap'
write PARENT/memory.max if changed and verify readback == cap'
// memory.oom.group remains 0. Separate kills can happen in quick succession.

su_rs    = align64k(rshim)
su_rv    = align64k(rvesp)
su_rt    = min(su_rs + su_rv, cap')
su_rs'   = min(su_rs, su_rt)
su_rv'   = min(su_rv, su_rt)

write PARENT/memory.min             = su_rt
write PARENT/firecracker/memory.min = su_rs'
write PARENT/vesperd/memory.min     = su_rv'
```

### 4.4 Operations (all serialised under `/run/vesper/mem.lock`)

Directory safety guard on every lock acquisition (`vesper-memadmit:120-123`): `DIR` must not be a symlink, must be owned by `id -u` (root), and is set `chmod 0700`.

1. `acquire(owner, id, bytes, outside, reserved)` (`vesper-memadmit:127-155`):
   - Reject (exit 2) unless valid `owner`, `id`, decimal integers, `outside <= bytes`, and `reserved <= bytes - outside`.
   - Run `committed()`.
   - If `ledger[(owner, id)] = Some(old)`:
     - If `now - old.mtime < 30`: reject `ERR busy` (exit 1).
     - Otherwise subtract `old` from `(sum_bytes, sum_out, sum_rshim/sum_rvesp)` (stale-id replacement).
   - If `sum_bytes + bytes > budget`: reject `ERR memory` (exit 1).
   - Run `setup(sum_out + outside, nrshim, nrvesp)`. If observed usage exceeds a proposed lower cap, reject with `ERR memory` before changing the cap, minima or booking. Other setup failures return `ERR parent`. Neither adds a booking. The lock serializes ledger writers. Concurrent allocations can change usage between the check and the write.
   - Atomically write and verify `"bytes outside reserved"` via a temp file renamed onto `$DIR/<owner>.<id>`. If write, verification, or rename fails, remove the temp file, roll back `setup(init_out, init_rshim, init_rvesp)`, and reject with `ERR ledger` (exit 1) without printing `ADMIT`.
   - On every early refusal in `acquire` (and on `status`), if `committed()` pruned one or more expired entries (or `PARENT/memory.max` drifted), call `reconcile_if_needed` to restore exact `cap == align64k(budget - sum_out)` and `memory.min` immediately.
2. `release(owner, id)` (`vesper-memadmit:156-161`):
   - Unlink `$DIR/<owner>.<id>`, run `committed()`, and call `setup(sum_out, sum_rshim, sum_rvesp)` (ignoring setup error so `cap` remains safely conservative).
   - Go shim's `releaseMemAdmit` (`warm_handoff_linux.go:865-876`) unlinks `shim.<id>` under `mem.lock` without calling `setup`. For warm-handoff containers (`outside = 0, reserved = 0`), cgroup `cap` and `memory.min` are unaffected. Note: `FastDeleteDocker` (`warm_handoff_linux.go:467-586`) can also run on cold-launched `--reserve-memory` containers that lack shares/volumes/OOM, in which case `PARENT/memory.min` and `PARENT/firecracker/memory.min` remain stale-high until the next `vesper-memadmit` call runs `setup` (documented in `T-MEM-7`).
3. `transfer(owner, old_id, new_id)` (`vesper-memadmit:162-170`, `warm_handoff_linux.go:838-863`):
   - Requires `ledger[(owner, old_id)] != None` and `ledger[(owner, new_id)] == None`.
   - Atomically renames ledger file and refreshes `mtime = now` (resetting the `30 s` `PENDING_S` guard).
   - In the Go shim (`transferJailAndMemAdmit`), jail directory rename (`oldJail -> newJail`) and ledger rename (`shim.<slot> -> shim.<id>`) execute under a single `mem.lock` hold; if ledger rename fails, `newJail` is rolled back to `oldJail`.
4. `test-reserve(bytes | "clear")` (`vesper-memadmit:179-195`):
   - Updates `/run/vesper/mem.reserve` under `mem.lock`, calls `setup`, and restores the previous override if `setup` fails.

### 4.5 Warm-pool pressure drain

- `vesper-microvm launch` (`vesper-microvm:1494-1502`): if `acquire` returns `ERR memory` and any `*.ready` or `*.building` file exists in `$WARM_DIR`, invokes `warm_drain` (acquires `warm.lock`, `SIGKILL`s active builders and waits `proc_gone`, drops every slot and releases its ledger entry), then retries `acquire` once.
- `vesper-vesperd launch` (`vesper-vesperd:896-899`): if `acquire` fails, unconditionally invokes `vesper-microvm warm-pool drain`, then retries `acquire` once.

## 5. OOM protection hierarchy

| Process class | `oom_score_adj` | Cgroup `memory.min` | Source |
|---|---|---|---|
| `containerd`, `dockerd` and their `supervise-daemon`s | `-900` | Outside `vesper-vms` | `init.d/vesper-services:79-80, 99-100` |
| `vesper-agent`, `vesper-authz`, `vesper-dns`, `vesper-docker-ro`, `vesper-docker-relay`, `vesper-port-relay` | `-900` | Outside `vesper-vms` | `init.d/vesper-*:22-26` |
| `vesper-vesperd` microVMs | `-500` | `align64k(ceiling)` | `vesper-vesperd:844, 895, 934` |
| Shim reserved microVMs (`--reserve-memory`) | `-500` | `ceiling'(M)` | `vesper-microvm` cold launch via `exec_guest` |
| Shim unreserved microVMs and warm standbys | `+1000` | `0` | `vesper-microvm` cold launch and refill via `exec_guest` |
| Reapers and share notifier (`vesper-microvm-reaper`, `vesper-vesperd-reaper`, `vesper-share-notify`) | `0` | Outside `vesper-vms` | `init.d/vesper-*-reaper`, `vesper-share-notify` |

### 5.1 Two-domain OOM ordering and tightness witness

An unconditional global class ordering across unreserved guests, reserved guests,
and control services does not hold under the upstream
[Linux 6.12 score calculation](https://github.com/torvalds/linux/blob/v6.12/mm/oom_kill.c#L179-L226),
because control services intentionally use `-900` rather than OOM-immune `-1000`
(`D-107`, `D-142`) so a runaway leaking daemon stays killable instead of causing
a kernel panic. For ordinary eligible candidates in the same domain, let `B` be
the sum of resident, swap and page table pages and `S = floor(totalpages / 1000)`.
The score is `B + oom_score_adj * S`. Previously, at 1,000,000 pages an
unreserved guest with 50,000 base pages scored 50,000 while a reserved guest with
650,000 base pages scored 150,000. D-141 changes the unreserved adjustment
from 0 to +1000, raising the first score to 1,050,000.

Under `D-141` and `D-142`, `T-MEM-5` specifies two enforced domains:

1. **Shared-cap cgroup v2 domain (`vesper-vms`)**: every microVM runs inside
   `/sys/fs/cgroup/vesper-vms/{firecracker,vesperd}` while all seven System VM
   control services run outside `vesper-vms` and are therefore excluded from a
   [local cgroup kill](https://docs.kernel.org/6.12/admin-guide/cgroup-v2.html#memory)
   (`TCB-3`). Within `vesper-vms`, [the model](../../../verification/models.py)
   proves strict score ordering `n > r` for every eligible guest pair when
   `totalpages >= 2000`, `reserved <= totalpages`, and `normal >= 0`, because
   `1500*S > 1000*S + 999 >= totalpages`.
2. **Global System VM domain**: all seven `init.d/vesper-*` scripts configure
   `oom_score_adj = -900`. [The model](../../../verification/models.py) proves
   `n > r > d` whenever `reserved - normal < 1500*S` and
   `daemon - reserved < 400*S` (40% of System VM pages). As a sharpness check,
   the model retains the global runaway-daemon tightness witness (`daemon = 650,000`,
   `reserved = 50,000` at `1,000,000` pages: `-250,000 > -450,000`).

[Launcher and init-script checks](../../../verification/oom.py) verify the
`+1000`/`-500` guest writes, `--parent-cgroup vesper-vms/... --cgroup-version 2`
placement, and all seven `-900` service scripts against six negative-control
mutations. Launch fails on a failed write or verification. Inheritance through
the jailer, kernel eligibility, and other kernel selection paths remain runtime
assumptions (`TCB-3`).

### 5.2 Lowering an active cap

In an isolated test with two jailed Firecracker processes on Alpine
6.12.115-0-virt, lowering the cap 32 MiB below observed usage killed the
unreserved guest first. The kernel then selected the reserved guest before
the first exit released enough pages. This is consistent with the
[Linux 6.12 cap write loop](https://github.com/torvalds/linux/blob/v6.12/mm/memcontrol.c#L3858-L3918).
The admission check in section 4.3 refused that reduction on replay. A score
ordering cannot prove that a reserved guest survives a series of selections.

## 6. Global lock-ordering DAG

Locks across the System VM admission and lifecycle plane:

| Symbol | Path | File descriptor |
|---|---|---|
| `L_mvm` | `/run/vesper/microvm/lock` | `9` |
| `L_vpd` | `/run/vesper/vesperd/lock` | `9` |
| `L_wb` | `/run/vesper/microvm/warm-build.lock` | `4` |
| `L_warm` | `/run/vesper/microvm/warm.lock` | `5` |
| `L_mem` | `/run/vesper/mem.lock` | `7` |
| `L_stat` | `/run/vesper/microvm/.warm-stats.lock` | `6` (leaf, never nests) |

Strict partial order (no cycle exists):

```text
{ L_mvm, L_vpd, L_wb }  <  L_warm  <  L_mem
```

Verified lock-nesting paths:

- `vesper-microvm launch`: `L_mvm -> L_mem`; on pressure drain: `L_mvm -> L_warm -> L_mem`, then `L_mvm -> L_mem` (`vesper-microvm:1479-1502`).
- `vesper-vesperd launch`: `L_vpd -> L_mem`; on pressure drain: `L_vpd -> L_warm -> L_mem`, then `L_vpd -> L_mem` (`vesper-vesperd:890-899`).
- `vesper-microvm cleanup`, `FastDeleteDocker`, `tryWarmLaunch`: `L_mvm -> L_mem` (`vesper-microvm:1741, 1812`; `warm_handoff_linux.go:335, 476, 842, 869`).
- `vesper-microvm reap`: `L_mvm -> L_mem`, releases `L_mvm`, then `warm_reap` acquires non-blocking `L_warm -> L_mem` (`vesper-microvm:297-366, 1164`).
- `vesper-microvm warm_refill`: `L_wb -> L_mem` (released), then `L_wb -> L_warm` (publish). `warm_drain` (under `L_warm`) never waits for `L_wb`; it sends `SIGKILL` to `build_pid` (`vesper-microvm:1153`), which aborts any blocked `flock(L_warm)` in the builder.
- `ctrns.Claim`: `L_warm` only (`shim/internal/ctrns/ctrns.go:153`).

## 7. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-MEM-1` | **Budget conservation (without `test-reserve` tightening)**: at every reconciled quiescent state after any `vesper-memadmit` command (`acquire`, `release`, `setup`, `status`) not preceded by a `test-reserve` call that lowered `budget` below existing commitments, `sum_bytes <= budget`, `sum_out <= sum_bytes`, `cap == align64k(budget - sum_out) > 0` (between passive `PENDING_S` expiry and the next `vesper-memadmit` reconciliation, `cap <= align64k(budget - sum_out)` remains conservatively bounded), and `su_rs + su_rv <= cap` implies `min_fc + min_vpd <= min_top <= cap` (with `min_fc`/`min_vpd` subject to `T-MEM-7` after `FastDeleteDocker` on reserved cold containers). A failed ledger write rolls back cgroup limits and rejects (`ERR ledger`). | Z3 / hermetic sh | `TCB-3` (`flock`, atomic rename, cgroup v2 enforcement), `TCB-4`; excludes `test-reserve` test hook (`vesper-memadmit`). |
| `T-MEM-2` | **Deadlock freedom**: no execution of `launch`, `cleanup`, `reap`, `warm_refill`, `warm_drain`, `tryWarmLaunch`, `FastDeleteDocker`, or `vesper-vesperd launch` can form a circular wait over `{L_mvm, L_vpd, L_wb, L_warm, L_mem, L_stat}`. | TLA+ | Strictly acyclic lock order plus `SIGKILL` preemption of `warm_refill` by `warm_drain`; `TCB-3`, `TCB-4`. |
| `T-MEM-3` | **No ledger loss across warm handoff (including failed rollback)**: `transferJailAndMemAdmit` preserves budget accounting across the rename from `slot` to `id`; if ledger rename fails it attempts jail rollback, and if rollback also fails it refreshes `shim.<slot>` `mtime` under `mem.lock` and returns an explicit error so `tryWarmLaunch` never starts the guest and tears down both `newJail` and the standby slot. | TLA+ / Go AST | `warm_handoff_linux.go` holds `L_mem` across renames and error handling; `Lifecycle.tla` models failed rollback explicitly; `TCB-3`, `TCB-4`. |
| `T-MEM-4` | **Sizing monotonicity and evenness**: for all `v in 1..=32` and `l in 1..=1 TiB`, `SizeOf` terminates without signed 64-bit overflow, returns an even `MemMiB >= 256 + 8*(v - 1)`, and is monotonically non-decreasing in `l` and `v`. | Gobra / Z3 | Exact integer bounds in Section 3.1. |
| `T-MEM-5` | **Two-domain OOM kill ordering (`D-141`, `D-142`)**: inside `/sys/fs/cgroup/vesper-vms`, control services are excluded by the cgroup boundary and unreserved guests (`+1000`) unconditionally outscore reserved guests (`-500`) for `totalpages >= 2000` and `reserved <= totalpages`; under global pressure, services at `-900` outrank reserved guests whenever `daemon - reserved < 400*S` (Section 5.1). | Z3 / shell audit | `TCB-3` (Linux cgroup v2 isolation and OOM badness score), `TCB-4`; reapers and `vesper-share-notify` run at `oom_score_adj = 0` (`init.d/vesper-*-reaper`). |
| `T-MEM-6` | **Known bound (`--snapshot-room` without `--reserve-memory`)**: books `ceiling'(M) + outside` against `budget` but sets `res_min = 0` (`vesper-microvm:1487-1489`), so the snapshot-room guest is protected from admission overcommit but not from kernel reclaim (`memory.min = 0`). | Model note | By design for unreserved snapshot workloads. |
| `T-MEM-7` | **Known bound (stale `memory.min` after `FastDeleteDocker` on reserved cold containers)**: `FastDeleteDocker` (`warm_handoff_linux.go:584`) unlinks `shim.<id>` via `releaseMemAdmit` without running `vesper-memadmit setup`, so if the deleted container was cold-launched with `--reserve-memory`, `PARENT/memory.min` and `PARENT/firecracker/memory.min` stay at the prior sum until the next `vesper-memadmit` `acquire`/`release`/`setup` reconciles them. | Model note | `warm_handoff_linux.go:467-586, 865-876`; ledger admission sum `sum_bytes` is immediately updated. |
