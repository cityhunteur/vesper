---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-21
---

# Operate

Procedures, runbooks, reliability bounds, observability signals, and troubleshooting for running Vesper on Apple Silicon.

| Page | Purpose |
|---|---|
| [System VM bring-up](systemvm-bringup.md) | Fetch pinned Alpine image, build overlay, boot System VM, Docker ingress, ports, shares, and `vesperd` staging |
| [Shim operations](shim-operations.md) | Deploy, verify, and recover `containerd-shim-vesper-v2` inside the System VM |
| [Reliability](reliability.md) | Artifact classes, stage-gated expectations, shared memory/cgroup bounds, directory-bind behaviour, and share watcher limits |
| [Observability](observability.md) | Host and guest signals, log destinations, report files, and current observability gaps |
| [Nightly evidence](nightly-evidence.md) | Run, validate, and publish owner-hardware nightly evidence bundles (`TD-005`) |
| [macOS packaging](macos-packaging.md) | Local macOS signing, entitlement plist validation, and hardened runtime workflow |
| [MicroVM sandboxes](microvm-sandbox.md) | Hardened disposable microVM sandbox workflow and standalone external Firecracker API client |
| [Troubleshooting](troubleshooting.md) | Symptom-to-remediation tables and the local agent diagnosis loop |
