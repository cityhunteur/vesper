---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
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
| `src/api/vm_config.rs` | `GET /`, `GET /version`, `GET /vm/config` (Firecracker key order; serialises `"cpu-config": null`, `"logger": null`, `"metrics": null`, and omits `serial`), `PATCH /vm` (`Paused`/`Resumed`) |
| `src/api/actions.rs` | `PUT /actions` (`InstanceStart`, `FlushMetrics`, `SendCtrlAltDel`) |
| `src/api/boot_source.rs` | `PUT /boot-source` (opens `kernel_image_path` and optional `initrd_path` read-only) |
| `src/api/machine_config.rs` | `GET|PUT|PATCH /machine-config` (vCPU, memory, SMT, and balloon compatibility checks) |
| `src/api/logger_metrics.rs` | `PUT /logger`, `PUT /metrics` (one-shot), `PUT /cpu-config` |
| `src/api/balloon.rs` | `GET|PUT|PATCH /balloon`, `/balloon/statistics`, `/balloon/hinting/{status,start,stop}` |
| `src/api/mmds.rs` | `GET|PUT|PATCH /mmds` (51,200-byte limit, RFC 7396 merge patch), `PUT /mmds/config` (link-local `169.254.0.0/16` rejecting `169.254.0.0/24` and `169.254.255.0/24`) |
| `src/api/pmem.rs` | `PUT|PATCH /pmem/{id}` and `InstanceStart` backing-file validation |

## State-machine invariants

- `AppState::new_with_matrix` rejects empty routes, blank revisions or versions, and any surface stub matrix that fails `validate_surface_stub_matrix`.
- Every error response (including `413` over `BODY_LIMIT` of `2 MiB`, `400` body-read errors, and `500` `spawn_blocking` `JoinError` panics such as a poisoned `RwLock`) returns `ErrorEnvelope` carrying the route template (for example `/drives/{drive_id}`) and `baseline_firecracker_revision`. Unmatched methods or paths return `404 NotFound` with the cleaned request path.
- `handle_all` dispatches five routes before `validate_state_guard`: `PUT /actions`, `PATCH /vm`, `PUT /drives/{drive_id}`, `PUT /network-interfaces/{iface_id}`, and `PUT /pmem/{id}` (the device `PUT` handlers parse JSON first and then apply `reject_runtime_hotplug`). Every other route checks `validate_state_guard` (from `api_matrix::documented_route_semantics`), and MMDS routes check `ensure_mmds_runtime_access`, **before** JSON parsing. `validate_state_guard` treats `Running` and `Paused` identically as post-boot.
- Every body-carrying handler rejects malformed JSON with `400 InvalidRequest` (`invalid JSON payload`) before mutating `AppState`.
- `PUT /actions` `InstanceStart` requires `PreBoot`, a non-empty `boot_source.kernel_image_path`, and valid pmem backing files (checked in id order); any failure leaves `vm_state` in `PreBoot`. On `aarch64`, `SendCtrlAltDel` always returns `400 InvalidRequest`.
- `PATCH /vm` allows `Paused` from `Running` and `Resumed` from `Paused`; `PreBoot` returns `ACTION_NOT_SUPPORTED_PREBOOT_MESSAGE`.
- `PUT /snapshot/create` requires `Paused` (writes no files on `--backend model`). `PUT /snapshot/load` is `PreBoot`, requires exactly one of `mem_file_path` or `mem_backend`, refuses blocking pre-configured devices, and transitions `vm_state` to `Paused` (or `Running` when `resume_vm` is true).
- `PUT /machine-config` and `PATCH /machine-config` enforce `1..=32` vCPUs, reject `smt == true` on `aarch64`, require non-zero `mem_size_mib` (`mem_size_mib % 2 == 0` when `huge_pages == Huge2M`), and require `balloon.amount_mib <= mem_size_mib`.
- Device rules: drive and pmem body IDs must equal path IDs; only one root device may exist across drives and pmem; post-boot device `PUT` returns `400 InvalidRequest` (`PCI is not enabled`); `PUT /vsock` accepts any `u32` `guest_cid` (matching Firecracker v1.16.0, which enforces no minimum); network interfaces require MTU `68..=65535` and unique `guest_mac` and `host_dev_name`; memory hotplug validates power-of-two block sizes (`>= 2 MiB`), slots (`>= 128 MiB`, multiple of block), and totals.

## Side effects

- `handle_all` executes handlers on `tokio::task::spawn_blocking` (`TD-024`, resolved), so blocking `std::fs` opens do not stall async workers.
- `validate_boot_source` and `validate_drive_backing_file` open backing files on the host (read-only for kernel/initrd, read-write unless `read_only` for drives and pmem) and close handles immediately; under `--backend model`, macOS Seatbelt confines opens to `--host-root` directories (`CE-0013`).
- `validate_writable_path` (`PUT /logger`, `PUT /metrics`) creates the target file if absent without writing bytes.
- `AppState` holds 17 independent `std::sync::RwLock` fields; a poisoned lock panics inside `spawn_blocking`, which `handle_all` catches as a `500` `ErrorEnvelope` (`TD-019`, resolved). Formal models assume sequential requests on `--backend model` because multi-field updates are not covered by a single lock.

## Verification

```sh
cargo test api::
make contract-check && make contract-test
make surface-matrix-check && make behavior-matrix-check
```
