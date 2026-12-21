#!/usr/bin/env python3
"""Standalone Firecracker v1.16.0 API client exercising a standard microVM lifecycle.

Uses only the Python 3 standard library and talks strictly to the upstream Firecracker
HTTP-over-Unix-socket API with no Vesper imports or Vesper-specific extensions.
"""

from __future__ import annotations

import argparse
import http.client
import json
import socket
import sys
import time
from typing import Any


class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, socket_path: str, timeout: float = 30.0) -> None:
        super().__init__("localhost", timeout=timeout)
        self._socket_path = socket_path

    def connect(self) -> None:
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        sock.settimeout(self.timeout)
        sock.connect(self._socket_path)
        self.sock = sock


def request_json(
    socket_path: str,
    method: str,
    path: str,
    body: dict[str, Any] | None = None,
    expected_status: int = 200,
) -> tuple[int, Any]:
    conn = UnixHTTPConnection(socket_path)
    try:
        headers: dict[str, str] = {"Accept": "application/json"}
        payload: bytes | None = None
        if body is not None:
            payload = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
            headers["Content-Length"] = str(len(payload))
        conn.request(method, path, body=payload, headers=headers)
        resp = conn.getresponse()
        raw = resp.read()
        status = resp.status
    finally:
        conn.close()

    parsed: Any = None
    if raw:
        parsed = json.loads(raw.decode("utf-8"))
    if status != expected_status:
        raise RuntimeError(
            f"{method} {path} returned HTTP {status}, expected {expected_status}: {parsed!r}"
        )
    return status, parsed


def wait_for_socket(socket_path: str, timeout_s: float = 15.0) -> None:
    deadline = time.monotonic() + timeout_s
    last_err: Exception | None = None
    while time.monotonic() < deadline:
        try:
            conn = UnixHTTPConnection(socket_path, timeout=2.0)
            conn.connect()
            conn.close()
            return
        except OSError as exc:
            last_err = exc
            time.sleep(0.1)
    raise RuntimeError(f"socket {socket_path} not ready after {timeout_s}s: {last_err}")


def run_lifecycle(args: argparse.Namespace) -> dict[str, Any]:
    wait_for_socket(args.socket)
    steps: list[dict[str, Any]] = []

    def record(name: str, detail: str) -> None:
        steps.append({"name": name, "ok": True, "detail": detail})

    _, version_doc = request_json(args.socket, "GET", "/version", expected_status=200)
    fc_version = version_doc.get("firecracker_version") if isinstance(version_doc, dict) else None
    if not isinstance(fc_version, str) or not fc_version.strip():
        raise RuntimeError(f"GET /version missing firecracker_version: {version_doc!r}")
    record("get_version", fc_version)

    _, info = request_json(args.socket, "GET", "/", expected_status=200)
    if info.get("state") != "Not started":
        raise RuntimeError(f"expected initial state 'Not started', got {info!r}")
    record("get_initial_state", info["state"])

    request_json(
        args.socket,
        "PUT",
        "/machine-config",
        {"vcpu_count": args.vcpus, "mem_size_mib": args.mem_mib},
        expected_status=204,
    )
    record("put_machine_config", f"vcpus={args.vcpus} mem_size_mib={args.mem_mib}")

    request_json(
        args.socket,
        "PUT",
        "/boot-source",
        {
            "kernel_image_path": args.kernel,
            "initrd_path": args.initrd,
            "boot_args": args.boot_args,
        },
        expected_status=204,
    )
    record("put_boot_source", f"kernel={args.kernel} initrd={args.initrd}")

    request_json(args.socket, "PUT", "/entropy", {}, expected_status=204)
    record("put_entropy", "enabled")

    request_json(
        args.socket,
        "PUT",
        "/actions",
        {"action_type": "InstanceStart"},
        expected_status=204,
    )
    record("instance_start", "started")

    _, info = request_json(args.socket, "GET", "/", expected_status=200)
    if info.get("state") != "Running":
        raise RuntimeError(f"expected state 'Running' after start, got {info!r}")
    record("get_running_state", info["state"])

    _, cfg = request_json(args.socket, "GET", "/vm/config", expected_status=200)
    mc = cfg.get("machine-config") if isinstance(cfg, dict) else None
    if not isinstance(mc, dict) or mc.get("vcpu_count") != args.vcpus or mc.get("mem_size_mib") != args.mem_mib:
        raise RuntimeError(f"GET /vm/config mismatch: {cfg!r}")
    record("get_vm_config", f"vcpus={mc['vcpu_count']} mem_size_mib={mc['mem_size_mib']}")

    request_json(args.socket, "PATCH", "/vm", {"state": "Paused"}, expected_status=204)
    _, info = request_json(args.socket, "GET", "/", expected_status=200)
    if info.get("state") != "Paused":
        raise RuntimeError(f"expected state 'Paused' after pause, got {info!r}")
    record("pause_vm", info["state"])

    request_json(
        args.socket,
        "PUT",
        "/snapshot/create",
        {
            "snapshot_type": "Full",
            "snapshot_path": args.vmstate,
            "mem_file_path": args.mem_file,
        },
        expected_status=204,
    )
    record("snapshot_create", f"vmstate={args.vmstate} mem={args.mem_file}")

    request_json(args.socket, "PATCH", "/vm", {"state": "Resumed"}, expected_status=204)
    _, info = request_json(args.socket, "GET", "/", expected_status=200)
    if info.get("state") != "Running":
        raise RuntimeError(f"expected state 'Running' after resume, got {info!r}")
    record("resume_vm", info["state"])

    return {
        "passed": True,
        "firecracker_version": fc_version,
        "steps": steps,
    }


def parse_args() -> argparse.Namespace:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--socket", required=True, help="Path to Firecracker Unix API socket")
    ap.add_argument("--kernel", default="/Image", help="Kernel image path seen by Firecracker")
    ap.add_argument("--initrd", default="/initrd.gz", help="Initrd path seen by Firecracker")
    ap.add_argument(
        "--boot-args",
        default="console=ttyS0 reboot=k panic=1 pci=off rdinit=/init",
        help="Kernel boot arguments",
    )
    ap.add_argument("--vcpus", type=int, default=1, help="Number of vCPUs")
    ap.add_argument("--mem-mib", type=int, default=128, help="Guest memory in MiB")
    ap.add_argument("--vmstate", default="/ext-demo.vmstate", help="Full snapshot vmstate path")
    ap.add_argument("--mem-file", default="/ext-demo.mem", help="Full snapshot memory file path")
    return ap.parse_args()


def main() -> int:
    args = parse_args()
    try:
        report = run_lifecycle(args)
    except Exception as exc:
        print(json.dumps({"passed": False, "error": str(exc)}, indent=2))
        return 1
    print(json.dumps(report, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
