---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: how-to
audience: operators
---

# Operating the Vesper containerd runtime

How to deploy, verify and troubleshoot `containerd-shim-vesper-v2` (runtime `io.containerd.vesper.v2`) inside the
System VM. Companion to [systemvm-bringup.md](systemvm-bringup.md), which describes the pieces; this page is the
runbook (GH #26).

## Deploy

1. `make systemvm-prepare` builds the launcher, fetches the pinned packages and builds the overlay, which carries
   the shim at `/usr/bin/containerd-shim-vesper-v2` (`make shim-build` alone rebuilds the binary).
2. `make systemvm-up` boots the System VM; containerd and dockerd come up supervised, `vesper-binfmt` registers
   qemu, `vesper-port-relay` and `vesper-docker-relay` listen on vsock.
3. `make docker-up` exposes the Docker API on `run/vesper/docker.sock` and publishes `-p` ports on localhost.

A task runs on the Vesper runtime when a client asks for it: `ctr -n <ns> run --runtime io.containerd.vesper.v2
IMAGE ID CMD` (from the host: `systemvmctl control ctr run NAME WORDS…`). Docker's own containers keep using runc.

## Verify

| Check | Command | Expect |
|---|---|---|
| Whole runtime contract | `make ctr-conformance` | `ctr conformance passed (74 steps, …)` and `run/systemvm/ctr-conformance-report.json` |
| Task lifecycle only | `make systemvm-shim-suite` | 22 steps incl. `task_metrics` |
| Exec, streams and terminals | `make systemvm-exec-suite` | 19 steps, including signals and resize |
| Root drive cache | `make systemvm-bundle-suite` | 15 steps |
| Restart behaviour | `make systemvm-restart-suite` | 18 steps |
| Committed capture still valid | `make ctr-conformance-check` | `ctr conformance report valid` (also run by the `ctr Conformance` workflow) |

## Troubleshoot

See [Troubleshooting](troubleshooting.md#containerd-shim-and-system-vm-symptoms) for symptom-to-remediation tables.

## Recovery

- Restart only the proxy: `make docker-down && make docker-up` (published ports are republished; the launcher
  survives since the SIGPIPE fix).
- Restart the runtime services: `systemvmctl control kill-service containerd` (supervise-daemon respawns it).
- Reset everything: `make docker-down && make systemvm-down && make systemvm-up`.

## Known limits

Rootfs cache growth (TD-035), at most 16,125 exec sessions per task (TD-041); task checkpoint and restore are refused (D-114). After a
pause or resume whose reply is lost, repeat the same `docker pause` or `docker unpause`: the guest answers OK when the workload is
already in that state (D-116). Hardware suites run on developer machines; CI validates their capture (TD-005).
