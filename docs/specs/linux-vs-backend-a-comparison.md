---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-26
page_type: reference
audience: contributors
---

# Linux aarch64 KVM reference baseline vs Backend A (CE-0001, CE-0003)

On 2026-12-26, stock Firecracker `v1.16.0` (`d83d72b710361a10294480131377b1b00b163af8`) ran unmodified on a disposable bare-metal Linux aarch64 KVM host (`c4a-highmem-96-metal`) to establish the normative reference pass set (`D-023`) and performance baseline (`CE-0003`). Machine-readable results live in [linux-aarch64-reference-baseline.json](linux-aarch64-reference-baseline.json).

## Reference host and pinned inputs

- **Baseline revision**: `d83d72b710361a10294480131377b1b00b163af8` (`firecracker-v1.16.0-aarch64.tgz`, SHA-256 `531c713cdbc37d4b8bc2533d851aabc0267096afa1768086a37672abb668efd7`)
- **Test container**: `public.ecr.aws/firecracker/fcuvm@sha256:657863a847acff0b52888a237173f0f6740d7ace175a2d7423cf5f0307db9698` (`v90`)
- **Host**: GCP `c4a-highmem-96-metal` (`europe-west4-b`, 96 ARM Neoverse V2 vCPUs, 768 GiB RAM)
- **OS and kernel**: `debian-13-trixie-arm64-v20261027` (`6.12.113+deb13-cloud-arm64`, `KVM_GET_API_VERSION = 12`, `CONFIG_USERFAULTFD = y`)
- **Kernel note (CVE-2026-99281)**: Trials on Ubuntu 24.04 (`7.0.0-1022-gcp`) and Debian 13 `v20261215` (`6.12.121`) failed `660/980` tests with `TUNSETIFF` `EPERM` because Linux `>= 6.12.117` hardened `tun_not_capable()` against unprivileged UIDs attaching to ownerless persistent TAPs created by Firecracker `v1.16.0`'s unmodified `Tap.__init__`. Pinning `debian-13-trixie-arm64-v20261027` (`6.12.113`, matching the System VM's `6.12.115` era) ran the upstream test suite with zero modifications.
- **Cleanup**: Instance and boot disk deleted on exit (`0` remaining instances or disks).

## Upstream suite comparison (980 collected tests)

Comparison between Linux aarch64 KVM (`run/GH-166/linux-ref-20261226T123628Z/results.json`, `464 s` wall time, `8` workers) and the frozen Backend A run (`run/GH-172/20261117T110730Z/results.json`, Apple M3 Pro, Alpine `6.12.115`):

| Outcome / comparison category | Count | Notes |
|---|---:|---|
| Collected tests (functional + security) | **980** | Identical 980 node IDs on both hosts |
| Linux aarch64 KVM `passed` (official `D-023` pass set) | **816** | `96` skipped, `38` failed, `30` error |
| Backend A `passed` | **761** | `96` skipped, `89` failed, `34` error |
| Both `passed` | **747** | `91.5%` of the 816-test Linux pass set |
| Both `skipped` | **96** | Identical architecture/kernel skips |
| Both `failed` or `error` (reproduced on Linux) | **54** | Confirms the GH #166 `MemoryUsageExceededError` (`5.00–5.74 MiB`) and non-Graviton `test_cpu_features_aarch64` (`8` tests) failures are upstream test assumptions, not Backend A defects |
| Passed on Backend A, failed/errored on Linux | **14** | Transient Linux worker/memory-threshold failures |
| Passed on Linux, failed/errored on Backend A | **69** | Fully classified below (`0` unexplained) |

### Classification of the 69 Linux-pass / Backend-A-non-pass tests

| Test file | Count | Root cause |
|---|---:|---|
| `integration_tests/functional/test_topology.py` | 24 | Apple virtual CPU does not expose `/sys/devices/system/cpu/cpu0/cache` (`12`) or depth-2 cache topology (`12`) |
| `integration_tests/functional/test_uffd.py` (+1 in `test_snapshot_basic.py`) | 9 | Stock Alpine `virt` kernel omits `CONFIG_USERFAULTFD` (accepted permanent GA semantics per `D-144`, `CE-0011` closed) |
| `integration_tests/security/test_vulnerabilities.py` | 5 | Apple virtual CPU SSB mitigation reporting / sysfs differences |
| `integration_tests/functional/test_cpu_template_helper.py` | 1 | Apple virtual CPU fingerprint / helper binary path |
| `test_snapshot_basic.py` (`8`), `test_vsock.py` (`7`), `test_balloon.py` (`5`), `test_cpu_all.py` (`2`), `test_max_devices.py` (`2`), `test_serial_io.py` (`2`), `test_hotplug.py` (`1`), `test_metrics.py` (`1`), `test_mmds.py` (`1`), `test_pvtime.py` (`1`) | 30 | Nested KVM timing, balloon free-page accounting, 8 GiB System VM ceiling (`test_max_devices`), and VMM memory-overhead thresholds |

## Performance baseline comparison (`CE-0003`)

| Metric (20 cycles × 2 runs, `0` failures) | Bare-metal Linux aarch64 KVM (`c4a-highmem-96-metal`, `vmlinux-6.1.172`) | Backend A (`Apple M3 Pro`, nested KVM, `backend-a-parity-baseline.json`) |
|---|---:|---:|
| Boot `p50` | `3.16–3.18 ms` (API `InstanceStart`) | `260 ms` (jailed Firecracker + initramfs boot marker) |
| Boot `p95` | `3.27–3.39 ms` | `260–270 ms` |
| Cycle `p50` | `9.76–9.86 ms` | `310 ms` |
| Create rate | `6,054.9–6,107.7 / min` | `183.2–183.5 / min` |

**Interpretation**: Nested virtualisation inside the System VM cannot meet `design-v0.md`'s provisional "within 20% of bare-metal Linux on the same host class" target (and Apple Silicon Macs cannot run bare-metal Linux KVM on the same host class). Backend A meets Vesper's interactive container UX bar (`< 600 ms` p50 via the warm standby pool, `D-133`/`D-140`), while closing the bare-metal boot/create gap remains the scope of Phase 5 Backend B (`#56`). Both `CE-0001` and `CE-0003` remain open in [compat-exceptions.yaml](compat-exceptions.yaml) pending owner sign-off on waiving the 69 Apple-vCPU/nested-KVM diffs and retiring the provisional 20% bare-metal threshold for Backend A.
