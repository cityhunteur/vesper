---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: contributors
---

# API state machine

The `vesperd --backend model` HTTP surface runs an in-memory Firecracker state machine implemented across `src/api.rs` and its private submodules under `src/api/`. By default `vesperd` uses `--backend systemvm` (`ADR 0007`, `D-063`), which relays raw HTTP bytes directly to a jailed Firecracker; the model backend is a deterministic development and contract-testing surface that starts no microVM.

## Dispatch and route families

`src/api.rs` owns `AppState` (all fields private behind `std::sync::RwLock`), route matching, the `handle_all` dispatch table, `validate_state_guard`, and handlers not yet extracted (`drives`, `network-interfaces`, `hotplug/memory`, `snapshot`, `serial`, `entropy`, `vsock`). Every `("METHOD", "/path") =>` match arm stays in `src/api.rs` because route-coverage sensors inspect that file directly.

Extracted route-family submodules under `src/api/` expose `pub(super)` handlers called after route matching:

| File | Routes and responsibility |
|---|---|
| `src/api/errors.rs` | `ErrorEnvelope` (`fault_message`, `code`, `path`, `method`, `baseline_firecracker_revision`), `error_response`, and all model error message constants |
| `src/api/vm_config.rs` | `GET /`, `GET /version`, `GET /vm/config` (Firecracker key order; always omits `cpu-config`), `PATCH /vm` (`Paused`/`Resumed`) |
| `src/api/actions.rs` | `PUT /actions` (`InstanceStart`, `FlushMetrics`, `SendCtrlAltDel`) |
| `src/api/boot_source.rs` | `PUT /boot-source` (opens `kernel_image_path` and optional `initrd_path` read-only) |
| `src/api/machine_config.rs` | `GET|PUT|PATCH /machine-config` (vCPU, memory, SMT, and balloon compatibility checks) |
| `src/api/logger_metrics.rs` | `PUT /logger`, `PUT /metrics` (one-shot), `PUT /cpu-config` |
| `src/api/balloon.rs` | `GET|PUT|PATCH /balloon`, `/balloon/statistics`, `/balloon/hinting/{status,start,stop}` |
| `src/api/mmds.rs` | `GET|PUT|PATCH /mmds` (51,200-byte limit, RFC 7396 merge patch), `PUT /mmds/config` (`169.254.x.y` link-local rule) |
| `src/api/pmem.rs` | `PUT|PATCH /pmem/{id}` and `InstanceStart` backing-file validation |

## State-machine invariants

- `AppState::new_with_matrix` rejects empty routes, blank revisions or versions, and any surface stub matrix that fails `validate_surface_stub_matrix`.
- Every error after request extraction returns `ErrorEnvelope` carrying the route template (for example `/drives/{drive_id}`) and `baseline_firecracker_revision`. Unmatched methods or paths return `404 NotFound` with the cleaned request path.
- Every body-carrying handler rejects malformed JSON with `400 InvalidRequest` (`invalid JSON payload`) before mutating `AppState`.
- `handle_all` dispatches `PUT /actions`, `PATCH /vm`, and `PUT /pmem/{id}` before `validate_state_guard`; every other route checks `RouteSemantics` (`Any`, `PreBoot`, `PostBoot`, `PreBootRuntime`) from `api_matrix::documented_route_semantics` first. `validate_state_guard` treats `Running` and `Paused` identically as post-boot.
- `PUT /actions` `InstanceStart` requires `PreBoot`, a non-empty `boot_source.kernel_image_path`, and valid pmem backing files (checked in id order); any failure leaves `vm_state` in `PreBoot`. On `aarch64`, `SendCtrlAltDel` always returns `400 InvalidRequest`.
- `PATCH /vm` allows `Paused` from `Running` and `Resumed` from `Paused`; `PreBoot` returns `ACTION_NOT_SUPPORTED_PREBOOT_MESSAGE`.
- `PUT /snapshot/create` requires `Paused` (writes no files on `--backend model`). `PUT /snapshot/load` is `PreBoot`, requires exactly one of `mem_file_path` or `mem_backend`, refuses blocking pre-configured devices, and transitions `vm_state` to `Paused` (or `Running` when `resume_vm` is true).
- `PUT /machine-config` and `PATCH /machine-config` enforce `1..=32` vCPUs, reject `smt == true` on `aarch64`, require non-zero `mem_size_mib` (even when `huge_pages == Huge2M`), and require `balloon.amount_mib <= mem_size_mib`.
- Device rules: drive and pmem body IDs must equal path IDs; only one root device may exist across drives and pmem; post-boot device `PUT` returns `400 InvalidRequest` (`PCI is not enabled`); `vsock` rejects `guest_cid < 3`; network interfaces require MTU `68..=65535` and unique `guest_mac` and `host_dev_name`; memory hotplug validates power-of-two block sizes (`>= 2 MiB`), slots (`>= 128 MiB`, multiple of block), and totals.

## Side effects

- `validate_boot_source` and `validate_drive_backing_file` open backing files on the host (read-only for kernel/initrd, read-write unless `read_only` for drives and pmem) and close handles immediately; under `--backend model`, macOS Seatbelt confines opens to `--host-root` directories (`CE-0013`).
- `validate_writable_path` (`PUT /logger`, `PUT /metrics`) creates the target file if absent without writing bytes.
- All `RwLock` acquisitions panic on poison.

## Verification

```sh
cargo test api::
make contract-check && make contract-test
make surface-matrix-check && make behavior-matrix-check
```
