---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: reference
audience: operators
---

# Observability

This page describes what the system emits, where to see it and how an agent can diagnose a problem without human help.
Only capabilities that exist are documented; missing ones are listed under [Gaps](#gaps).

## Signals

| Signal | Implemented? | Library / format | Local destination | Production destination |
|---|---|---|---|---|
| Structured logs | Partial (`vesperd`, `vesper-proxy`) | `tracing` + `tracing-subscriber` (`VESPER_LOG`, default `info`) in `vesperd` and `vesper-proxy`; plain `println!`/`eprintln!` in other binaries | `run/vesperd.log`, `run/vesper-proxy.log`, `run/vesper/vesper-proxy.log` | n/a |
| Metrics | No | `PUT /metrics` validates the path by creating the file empty (`create` + `append` open), stores it in `AppState`, and never writes to it ([src/api/logger_metrics.rs](../../src/api/logger_metrics.rs)) | n/a | n/a |
| Traces | No | none | n/a | n/a |
| Health / readiness | Partial | `GET /` returns instance info and `GET /version` the pinned Firecracker version ([src/api.rs](../../src/api.rs)); `vesperd` prints `vesperd listening on <socket>` once bound | the API socket | n/a |
| Dashboards | No | none | n/a | n/a |
| Alerts | No | none | n/a | n/a |

What the binaries emit (**Verified** against `src/`): `vesperd` and `vesper-proxy` emit structured `tracing` lines to
stderr (`VESPER_LOG`, default `info`), including per-request lines on `--backend model` (`id=`, `method=`, `path=`,
`status=`, `ms=`) and per-connection accept/close/error lines on `--backend systemvm` and in `vesper-proxy` (`conn=`,
`ms=`, plus `tracing::warn!` on relay errors). Governance and CLI tools print one status line to stdout and error
strings to stderr with non-zero exit codes.

## Correlation

`vesperd --backend model` assigns a process-local `id=` to each request log line, and `vesperd --backend systemvm` and
`vesper-proxy` assign a process-local `conn=` to each relayed connection; there is no cross-bridge trace propagation.
Every `--backend model` error also returns a deterministic `ErrorEnvelope` (`path`, `method`, `code`,
`baseline_firecracker_revision`).

## Key metrics and events

The durable signals this project relies on are artifacts rather than live telemetry:

- `run/systemvm/boot.log` (one `result=… duration_ms=… boot_ms=…` line per iteration plus the launcher's
  `stdout=` JSON lines) and `run/systemvm/boot-report.json` (`iterations`, `successful`, `failed`, free-text
  `failures`, `durations_ms`, `max_duration_ms`, `mean_duration_ms`, `boot_ms`, `max_boot_ms`,
  `max_boot_allowed_ms`) from `systemvmctl boot-smoke`; `run/systemvm/console.log` (guest serial console of the
  last boot, including the probe's login, DHCP lease and `VESPER-NAT-OK`) and JSON status lines (`ready`,
  `probe-ok`, `stopped`, …) from `vesper-vmlauncher`; `run/systemvm/vmlauncher.log` (those lines for the VM kept
  up by `make systemvm-up`, plus bridge errors on stderr) and `run/systemvm/control-report.json` and `run/systemvm/services-report.json`
  (`steps[]` with `name`, `ok`, `detail`, `elapsed_ms`, and `passed`) from `systemvmctl control suite` and
  `services-suite`; the agent's `HEALTH` line (16 JSON fields: `packages_ready`, `services_ready`, `services`
  (`containerd`, `docker`, `vesper-agent`), `containerd_ok`, `docker_ok`, `docker_version`, `kvm`, `tun`, `ip`,
  `containers`, `authz`, `legacy_store`, `dns`, `share_servers_down`, `handlers`, `handlers_max`); guest logs through
  `systemvmctl control logs <messages|containerd|docker>` (`/var/log/messages` holds the `supervise-daemon` respawn lines);
  `run/vesper/vesper-proxy.log` and `run/systemvm/docker-smoke-report.json` from `make docker-up` and
  `make docker-smoke`; `run/systemvm/reliability-report.json` (sections per suite, boot statistics and drift, leak
  snapshots, `failures[] {step, reason, evidence}`, `passed`) and `run/systemvm/reliability.log` from
  `make systemvm-reliability`; `run/systemvm/microvm-report.json` from `make systemvm-microvm-suite` and the
  microVM serial logs `/var/log/vesper-microvm-<id>.log` in the guest (`systemvmctl control microvm log <id>`);
  `run/systemvm/rootfs-report.json` from `make systemvm-rootfs-suite` and the provenance sidecars
  `/var/lib/vesper/rootfs/<key16>.ext4.provenance.json` in the guest (`systemvmctl control rootfs provenance <path>`);
  `run/systemvm/workload-report.json` from `make systemvm-workload-suite`, `systemvmctl control workload ps` and
  `systemvmctl control workload logs <name>` (the output between the workload markers);
  `run/systemvm/parity-baseline-report.json` from `make systemvm-parity-baseline` (conformance checks with each
  response, both performance runs, compat exception summary) and `systemvmctl control fcparity api <id> GET /`
  for a live microVM's state; `run/systemvm/shim-report.json` from `make systemvm-shim-suite`, `systemvmctl
  control ctr state <name>` and `ctr -n vesper task ls` in the guest; the shim logs through containerd's shim log
  FIFO (`ctr` prints them with `--debug`), and each task's console is `/var/log/vesper-microvm-<task>.log` (its kernel prints errors and worse there, `loglevel=4`, D-110); `run/systemvm/bundle-report.json` from
  `make systemvm-bundle-suite`, `systemvmctl control ctr meta <task>` (the task's `vesper-rootfs.json`: strategy,
  cached, key, layers, digest, build time) and `systemvmctl control ctr cache` (cached root drives); `run/systemvm/restart-report.json` from
  `make systemvm-restart-suite` and `systemvmctl control ctr state-file <task>` (the task's `vesper-task.json`:
  phase, VMM pid, exit, shim pid, last update); `run/systemvm/docker-conformance-report.json` from
  `make docker-conformance` (each step's dockerd response or error text); `run/vesper/ports.json` (the live
  published-port mappings with state and error) and `ports:` lines in `run/vesper/vesper-proxy.log`;
  `run/systemvm/ports-report.json` from `make ports-suite`; `systemvmctl control share list|probe` for the
  guest's virtio-fs mounts and `run/systemvm/binds-report.json` from `make binds-suite`; `run/systemvm/dns-report.json` from `make dns-suite`
  (resolver, addresses and subnet seen by the compose stack); `run/systemvm/workflow-report.json` from
  `make workflow-suite` (each workflow step's output and the baseline revisions it ran against);
  `systemvmctl control arch status|mode <arch>` for the registered interpreters and the execution mode of an
  architecture, and `run/systemvm/crossarch-report.json` from `make crossarch-suite`; `run/systemvm/ctr-conformance-report.json`
  from `make ctr-conformance` and `systemvmctl control ctr metrics <task>` for a running task's cgroup figures;
  the runbook `docs/operate/shim-operations.md` maps symptoms to these sources.
- `build/systemvm/image-manifest.json` (SHA-256 digests, stable `image_id`) and `build/systemvm/launch-config.json`.
- `artifacts/parity-metadata.json` from `baselinectl --mode generate`.
- JSON and Markdown reports from the Python sensors (`--json-out`, `--markdown-out`), uploaded by the `harness-*`
  workflows.
- `.symphony/runs/<ISSUE-ID>/current/` verification bundles ([Reliability](reliability.md)).

## Agent diagnosis loop

See [Troubleshooting](troubleshooting.md#agent-diagnosis-loop) for the step-by-step local reproduction and bundle capture loop.

## Gaps

- `vesperd` and `vesper-proxy` write structured lines to stderr (`tracing`, level from `VESPER_LOG`, default `info`;
  TD-007). With `--backend model`, `vesperd` writes one line for each API request (`id=`, `method=`, `path=`,
  `status=`, `ms=`). On the System VM backend (the default) and in `vesper-proxy`, the relay writes one line when a
  connection is accepted and one when it ends (`conn=`, `ms=`), not one per request. Other binaries print plain
  lines.
- `PUT /metrics` and `PUT /logger` create the target file and store its path; nothing is ever emitted to it (TD-007).
- No trace propagation across the bridge: a request id is local to the process that logs it.
- `collect_verification_bundle.sh` copies the logs that exist: `run/vesperd.log` and `run/vesper-proxy.log` (dev loop),
  `run/vesper/vesper-proxy.log` (Docker path) and `run/<ISSUE-ID>/proxy/proxy.log`. With `--backend model`, `run/vesperd.log` holds the request lines; on the System VM backend it holds connection lines.
