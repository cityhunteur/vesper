# TD-100: Live Standby MicroVM Warm Pool and Fast Start Path (Roadmap Test 4)

## Purpose / Big Picture

Meet Roadmap Test 4 (`docs/design-docs/2026-12-02-roadmap-reassessment.md`, kill date 2026-12-09): bring `docker run --rm --runtime vesper alpine:3.22 true` p50 under `600 ms` on a loaded Mac (from `1441 ms` baseline on `main`), without pinning a dedicated guest kernel, while keeping G2 (`>= 10` idle containers on the default 2 GiB System VM), `guest_memory_speed` (`< 4×` runc), and every ADR 0010 / ADR 0011 isolation boundary intact.

## Progress

- [x] Spike Firecracker v1.16.0 `PUT /snapshot/load` on nested KVM (`ext4` and `tmpfs -o huge=always`) and record root cause of CoW regression (`run/TD-100/spike.txt`).
- [x] Design and run 3-model-family design council on live standby microVM warm pool (`run/TD-100/council-design/`).
- [x] Implement live standby warm pool (`vesper-microvm warm-pool`, `vesper-warm`, `ctrns.Claim`, `tryWarmLaunch`, Create-time `MOUNT_ROOT` pre-staging, `adoptStandbyCgroup` via `$STATE/cgroup.<id>`).
- [x] Implement lower-layer ext4 sparse-copy drive cache (`drive_cache_linux.go`) with `-init/diff` content + xattr hashing and bounded LRU pruning.
- [x] Implement persistent in-process Go guest control daemon (`vesper-console serve`) and in-process `FastDeleteDocker` teardown.
- [x] Run 3-model-family code council (`run/TD-100/council-code/`): Sol 6.2 (`REL-01..06`, `COR-01..05`, `ARC-01..03`), Gemini 4 Neon (`SEC-01..08`), Claude judge (`claude-judge.md`, `claude-judge-v2.md`) and fix every confirmed finding.
- [x] Verify live A/B latency (`585 ms` spaced, `594 ms` back-to-back, `< 600 ms` bar met) and `make systemvm-docker-microvm-suite` (`33/33` pass) on final hardened build.

## Surprises & Discoveries

1. **File-backed Firecracker snapshot restore is 3–4× slower than cold boot on nested KVM (Apple Silicon M3+):**
   - `ext4` file-backed snapshot: p50 `5550 ms` (`boot_ms=1360`, `session_ms=3576`).
   - `tmpfs -o huge=always` sparse snapshot: p50 `3969 ms` (`boot_ms=860`, `session_ms=2357`).
   - Root cause: Linux 6.12 without `CONFIG_USERFAULTFD` splits 2 MiB transparent huge pages into 4 KiB pages on `MAP_PRIVATE` CoW writes (`do_wp_page`), triggering the 8–15× nested-KVM 4 KiB Stage-2 penalty (`TD-119`, `D-128`).
2. **Linux cgroup v2 refuses `rename(2)` on cgroup directories (`EPERM`):**
   - Keeping Firecracker in its original standby cgroup and recording the task-to-cgroup mapping in `/run/vesper/microvm/cgroup.<id>` preserves 100% of already-charged boot memory under `memory.max` without losing accounting on migration.
3. **Linux 6.6+ overlayfs writes a random per-mount `trusted.overlay.uuid` xattr on `<id>-init/diff`:**
   - Skipping `trusted.overlay.uuid` / `user.overlay.uuid` alongside `trusted.overlay.origin` / `user.overlay.origin` (while still hashing all visibility/security xattrs such as `trusted.overlay.opaque`, `trusted.overlay.redirect`, `trusted.overlay.metacopy`, `security.capability`) restored `drive_ms` from `61 ms` back to `2–3 ms`.

## Decision Log

- **2026-12-05 — Pivot from file-backed snapshots to live standby microVM warm pool (D-133):** Rejected `PUT /snapshot/load` on nested KVM due to CoW THP splitting (`3969–5550 ms`). Adopted live pre-booted `MAP_ANONYMOUS` standby microVMs (`WARM_TARGET=2`), Create-time rootfs pre-staging, lower-layer ext4 sparse-copy drive cache, `vesper-console serve`, and in-process `FastDeleteDocker`.
- **2026-12-05 — In-place standby cgroup adoption:** Replaced cgroup rename with `/run/vesper/microvm/cgroup.<id>` read by `vesper-microvm`, `vesper-memadmit`, `FastDeleteDocker`, and `Stats` (`/proc/<pid>/cgroup`).
- **2026-12-05 — Runtime kill switch and automatic pressure drain:** Added `vesper-microvm warm-pool on|off|status|drain|refill` and kernel argument `vesper.warm-pool=0`, plus automatic drain from both `vesper-microvm launch` and `vesper-vesperd` before memory-admission refusal.

## Context and Orientation

- `shim/internal/warmpool/`: standby jail chrooting (`openat2` + `Fchdir` + `Chroot(".")`), holder startup, `PATCH /drives/rootfs` and `MOUNT_ROOT`/`UNMOUNT_ROOT`/`CONFIGURE` over `SO_PEERCRED`-verified jail sockets.
- `shim/cmd/vesper-warm/`: static Linux helper binary invoking `internal/warmpool` from shell scripts.
- `shim/internal/ctrns/`: pure-Go `Claim` (under `warm.lock` with `PidfdOpen` + start-time re-check and `MS_BIND`) and cold netns holder startup.
- `shim/internal/backend/warm_handoff_linux.go`: `StartPrestageWarmRootfs`, `tryWarmLaunch`, `adoptStandbyCgroup`, `transferJailAndMemAdmit`, `FastDeleteDocker`, and clean cold fallback.
- `shim/internal/backend/drive_cache_linux.go`: lower-layer ext4 sparse-copy cache (`SEEK_DATA`/`SEEK_HOLE` + `copy_file_range`, root-owned `0700` `drives/.cache`, max 8 entries / 512 MiB allocated).
- `shim/cmd/vesper-console/{serve_linux.go,configure_linux.go,prepare_linux.go}`: persistent `AF_VSOCK` port 1025 daemon enforcing `peer.CID == 2`, in-process netlink/ioctl link setup, `waitDNSReady`, `Syncfs`, and runc execution.
- `systemvm/overlay/usr/local/bin/{vesper-microvm,vesper-microvm-init,vesper-memadmit,vesper-ctr,vesper-vesperd}` and `systemvm/overlay/etc/init.d/vesper-services`: standby pool lifecycle, cgroup mapping, pressure drain, and `leftovers` accounting.

## Plan of Work

1. Spike snapshot restore vs live standby pool on real hardware and pivot based on measured numbers.
2. Build the standby warm pool, Create-time rootfs pre-staging, drive cache, `vesper-console serve`, and `FastDeleteDocker`.
3. Run 3-model-family council review (security, reliability, correctness, architecture) and fix every confirmed finding.
4. Re-verify live latency, integration suites, and repo checks before merging.

## Concrete Steps

1. `make shim-test && make shim-build`
2. `./scripts/systemvm/build-overlay.sh && make docker-down && make systemvm-down && make systemvm-up-snapshot && make docker-up`
3. Run spaced (0.5 s) and back-to-back (0.0 s) A/B benchmarks against `runc` and `vesper` cold (`warm-pool off`), plus `make systemvm-docker-microvm-suite`.
4. Run `make build && make lint`, `make contract-check`, `make surface-matrix-check`, `make behavior-matrix-check`, `make validate-entitlements`, `python3 harness/check_docs.py --strict`, and `python3 scripts/harness/check_structure.py --root .`.

## Validation and Acceptance

Measured on the final hardened build (`run/TD-100/final-bench.txt`):

- `make shim-test`: all Go packages pass `go vet ./...` and `go test -count=1 ./...`.
- Live A/B (`docker run --rm --runtime <rt> alpine:3.22 true`):
  - `runc` (gap 0.5 s, 7/7): p50 `493 ms`, p95 `509 ms`, min `425 ms`.
  - `vesper` warm pool ON (gap 0.5 s, 15/15): **p50 `585 ms`**, p95 `617 ms`, min `564 ms` (`+92 ms` over `runc`, `< 600 ms` bar met).
  - `vesper` warm pool ON (back-to-back 0.0 s, 10/10): **p50 `594 ms`**, p95 `625 ms`, min `543 ms`.
  - `vesper` warm pool OFF (gap 0.5 s, 7/7): p50 `1204 ms`, p95 `1319 ms`, min `1083 ms` (down from `1441 ms` baseline).
- `make systemvm-docker-microvm-suite`: `33/33` steps pass (`passed=true`, `41` warm hits, `0` failures).
- `make vesper-overcommit-check`: `daemons_protected` (`firecracker 0`), `pressure_kills_only_guests`, `bookings_released` (`committed=0`), and 10/10 idle containers (`G2`) verified; the 11th container hit pre-existing `TD-115` disk-space reservation on ~47 GiB free space (addressed in the next unit).

## Idempotence and Recovery

- `vesper-microvm warm-pool off` disables the pool immediately and drains all standby slots; `vesper.warm-pool=0` on the kernel command line disables it at boot.
- Any warm claim or handoff error unmounts `/newroot`, terminates the standby VMM, removes `.warm`, strips `vd0`/`vn0`, and falls back to cold boot automatically.
- `vesper-microvm reap` and `disk-sweep` reclaim stale standby jails, namespaces, and cache temp files.

## Outcomes & Retrospective

- Roadmap Test 4 (`< 600 ms` p50) met on both spaced (`585 ms`) and back-to-back (`594 ms`) runs without a custom guest kernel and with zero regressions across all 33 `docker-microvm-suite` isolation, network, share, volume, pause, and OOM tests.
- Multi-family council review caught two security blockers (`SEC-01` jail hardlink race, `SEC-02` jail socket symlink/ownership validation), `SEC-04` drive-cache xattr/TOCTOU gaps, `SEC-06` `CONFIGURE` race, `COR-01..05`, `REL-01..06`, and two judge follow-up defects (`cgroup.<id>` removal order and `vesper-memadmit committed()` mapped cgroup check) — all fixed before merge.
- Low residual recorded in `TD-108` item (12): `vesper-console serve` flushes `/newroot` via `Syncfs` before `EXIT` rather than a guest-wide `sync()` for separate named-volume mounts.
