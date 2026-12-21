---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-21
page_type: how-to
audience: operators
---

# Disposable microVM sandboxes and external API clients

This guide covers two consumer workflows on Backend A: running untrusted commands inside a hardened disposable `vesper` microVM container, and driving `vesperd` directly from an external Firecracker v1.16.0 client.

## Disposable microVM sandbox

Use `scripts/examples/vesper-sandbox.sh` to run an untrusted build step or AI coding-agent command inside a short-lived jailed Firecracker microVM. The wrapper sets these defaults on every run:

- `--rm --init` so each invocation starts from a fresh container and removes it on exit.
- `--cap-drop ALL` and `--security-opt no-new-privileges` (honoured inside the microVM guest since `D-140`, `CE-0004` closed).
- `--tmpfs /tmp:rw,nosuid,nodev,size=128m` (note: `--read-only` is refused by `vesper-authz` under `ADR 0011`, so each run relies on the disposable per-container ext4 root drive removed by `--rm` and the unprivileged user).
- `--user 65534:65534` and `--network none`.
- `--memory 512m` and `--cpus 1`.

Verify the sandbox defaults against a running Vesper daemon (`vesper start` with a shared directory if testing `--workspace`):

```sh
bash scripts/examples/vesper-sandbox.sh --workspace /path/to/shared/dir --self-test
```

Run a command with a read-only workspace and a separate writable scratch directory:

```sh
bash scripts/examples/vesper-sandbox.sh \
  --workspace /path/to/shared/repo \
  --scratch /path/to/shared/out \
  -- /bin/sh -c "ls -la /workspace && echo done > /scratch/result.txt"
```

Pass `--allow-net` only when the task needs outbound network access. Pass `--dry-run` to inspect the exact `docker run` arguments without executing them.

## External Firecracker API client

`examples/firecracker-client/run_microvm.py` uses only the Python 3 standard library and speaks the pinned Firecracker v1.16.0 HTTP-over-Unix-socket API with no Vesper imports. It executes an 11-step lifecycle (`GET /version`, `GET /`, `PUT /machine-config`, `PUT /boot-source`, `PUT /entropy`, `PUT /actions` `InstanceStart`, `GET /`, `GET /vm/config`, `PATCH /vm` `Paused`, `PUT /snapshot/create`, `PATCH /vm` `Resumed`) and prints a JSON report.

Run it against a live jailed microVM via `vesperd` (after `make systemvm-up-snapshot`):

```sh
./target/debug/vesperd --id ext-demo --socket run/vesper/ext-demo.sock &
python3 -I examples/firecracker-client/run_microvm.py --socket run/vesper/ext-demo.sock
```

For CI verification without nested virtualisation, `tests/external_firecracker_client.rs` runs the same script against `vesperd --backend model --no-sandbox`.

## Limits

- `--read-only` is refused by `vesper-authz` for the `vesper` runtime (`ADR 0011`), so rootfs immutability is not enforced via a read-only mount; non-root UID `65534:65534` and `--rm` disposal contain writes.
- Bind-mounted `--workspace` and `--scratch` directories must live inside a host directory shared with the System VM (`vesper start --share PATH`).
- Host-side atomic saves inside a read-write share remain subject to the `TD-074` reattach window.
- On `vesperd --backend systemvm`, `kernel_image_path`, `initrd_path`, and snapshot paths name files inside the microVM jail (`CE-0009`), and a microVM ends when its `vesperd` process exits (`CE-0012`).
