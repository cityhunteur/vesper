"""Rebuild the control-flow proof from this checkout, including during audit."""

from hashlib import sha256
import os
from pathlib import Path
import subprocess

INPUTS = {
    "T-AZ-1": (
        12,
        "shim/internal/authz/policy.go",
        "shim/internal/authz/decision.go",
        "shim/internal/authz/server.go",
        "shim/internal/authz/defaultruntime.go",
        "shim/internal/authz/honesty.go",
        "shim/internal/authz/store.go",
        "docs/specs/formal/authz.md",
        "verification/policy.py",
    ),
    "T-DRO-1": (
        8,
        "shim/internal/dockerro/dockerro.go",
        "shim/internal/dockerro/admission.go",
        "docs/specs/formal/docker-ro.md",
        "verification/upgrade.go",
        "verification/policy.py",
    ),
    "T-DRO-3": (
        11,
        "shim/internal/dockerro/dockerro.go",
        "shim/internal/dockerro/peer_linux.go",
        "shim/internal/dockerro/admission.go",
        "docs/specs/formal/docker-ro.md",
        "verification/models.py",
    ),
    "T-DRO-5": (
        6,
        "shim/cmd/vesper-docker-ro/main.go",
        "shim/cmd/vesper-docker-ro/dump_linux.go",
        "shim/cmd/vesper-docker-ro/identity.go",
    ),
    "T-MEM-4": (
        7,
        "shim/internal/bundle/size.go",
        "shim/internal/bundle/memory.go",
        "verification/memory.gobra",
    ),
    "SYS-02": (
        10,
        "shim/internal/dockersock/dockersock.go",
        "shim/internal/runcwrap/dockersock.go",
        "shim/cmd/vesper-runc/main.go",
        "shim/internal/bundle/docker.go",
        "shim/internal/backend/docker_linux.go",
        "shim/internal/dockersock/relay/relay.go",
        "shim/internal/dockersock/relay/give_linux.go",
        "shim/internal/task/service.go",
        "shim/internal/authz/policy.go",
        "systemvm/overlay/usr/local/bin/vesper-microvm",
        "systemvm/overlay/usr/local/bin/vesper-microvm-init",
        "verification/policy.py",
    ),
    "T-PRT-2": (
        7,
        "shim/internal/udpframe/udpframe.go",
        "shim/cmd/vesper-udp-relay/main.go",
    ),
    "T-PRT-3": (
        4,
        "shim/cmd/vesper-udp-relay/main.go",
    ),
    "T-AZ-2": (
        13,
        "shim/internal/authz/policy.go",
        "shim/internal/authz/decision.go",
        "shim/cmd/vesper-authz/source_linux.go",
    ),
    "T-AZ-3": (
        11,
        "shim/internal/authz/policy.go",
        "shim/internal/authz/decision.go",
        "shim/internal/authz/defaultruntime.go",
        "shim/internal/authz/store.go",
    ),
    "T-UNFS-1": (
        6,
        "shim/internal/unfs/seccomp_linux.go",
    ),
    "T-UNFS-3": (
        8,
        "shim/internal/unfs/protect.go",
        "shim/internal/unfs/reattach_linux.go",
        "shim/internal/unfs/anchor_linux.go",
    ),
    "T-VOL-2": (
        8,
        "shim/internal/volumes/volumes.go",
        "shim/internal/volumes/volumes_linux.go",
        "shim/internal/backend/docker_linux.go",
        "shim/internal/authz/server.go",
    ),
    "T-VOL-3": (
        6,
        "shim/cmd/vesper-console/volumes_linux.go",
        "shim/cmd/vesper-console/ext4_check.go",
        "shim/internal/volumes/volumes.go",
    ),
    "T-VOL-4": (
        6,
        "shim/cmd/vesper-console/volumes_linux.go",
        "shim/cmd/vesper-console/serve_linux.go",
    ),
    "T-SHM-4": (
        6,
        "shim/internal/backend/session.go",
        "shim/internal/task/service.go",
        "shim/internal/task/ports_policy.go",
    ),
    "T-MEM-2": (
        4,
        "shim/internal/backend/warm_handoff_linux.go",
        "shim/internal/ctrns/ctrns.go",
    ),
    "T-MEM-3": (
        6,
        "shim/internal/backend/warm_handoff_linux.go",
    ),
    "T-SHM-2": (
        7,
        "shim/internal/warmpool/fc_linux.go",
        "shim/internal/ctrns/ctrns.go",
        "shim/internal/backend/warm_handoff_linux.go",
    ),
    "T-SHM-3": (
        7,
        "shim/internal/task/service.go",
        "shim/internal/task/ports_policy.go",
        "shim/cmd/vesper-console/serve_linux.go",
    ),
    "T-SHM-5": (
        6,
        "shim/internal/backend/warm_handoff_linux.go",
        "shim/cmd/vesper-dns/main.go",
    ),
    "T-DRO-4": (
        6,
        "shim/internal/dockerro/dockerro.go",
        "shim/internal/dockersock/relay/relay.go",
    ),
}


def receipt(key):
    mutations, *paths = INPUTS[key]
    if key in ("T-DRO-3", "T-DRO-5", "T-AZ-1"):
        package = Path(paths[0]).parent.relative_to("shim")
        files = subprocess.check_output(
            ["go", "list", "-f", '{{join .GoFiles " "}}', f"./{package}"],
            cwd="shim",
            env=dict(os.environ, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0"),
            text=True,
        ).split()
        if sorted(files) != sorted(Path(p).name for p in paths if p.endswith(".go")):
            raise ValueError(f"unexpected Linux {package} inputs")
    checker = sorted(Path("verification/control").glob("*.go"))
    line = subprocess.check_output(
        ["go", "run", *[f"../{p}" for p in checker], key], cwd="shim", text=True
    ).strip()
    if line != f"{key} call paths checked, {mutations} mutations rejected":
        raise ValueError(f"unexpected {key} proof result")
    sources = [*checker, Path("verification/callers.py"), *map(Path, paths)]
    hashes = [f"{p} {sha256(p.read_bytes()).hexdigest()}" for p in sources]
    digest = sha256("\n".join(hashes).encode()).hexdigest()
    return f"{line}, inputs {digest}"


def replay(key, output):
    line = receipt(key)
    if output.splitlines().count(line) != 1:
        raise ValueError(f"stale or missing {key} caller evidence")
    assumptions = {
        "T-AZ-1": ["TCB-4", "TCB-6"],
        "T-DRO-1": ["TCB-4", "TCB-6"],
        "T-DRO-3": ["TCB-4", "TCB-6"],
        "T-DRO-5": ["TCB-3", "TCB-4", "TCB-6"],
        "T-MEM-4": ["TCB-4"],
        "SYS-02": ["TCB-3", "TCB-4", "TCB-5", "TCB-6"],
        "T-PRT-2": ["TCB-1", "TCB-3", "TCB-4"],
        "T-PRT-3": ["TCB-1", "TCB-3", "TCB-4"],
        "T-AZ-2": ["TCB-3", "TCB-4", "TCB-6"],
        "T-AZ-3": ["TCB-3", "TCB-4", "TCB-6"],
        "T-UNFS-1": ["TCB-1", "TCB-3", "TCB-4", "TCB-5", "TCB-6"],
        "T-UNFS-3": ["TCB-3", "TCB-4"],
        "T-VOL-2": ["TCB-3", "TCB-4"],
        "T-VOL-3": ["TCB-5", "TCB-7"],
        "T-VOL-4": ["TCB-7"],
        "T-SHM-4": ["TCB-4", "TCB-7"],
        "T-MEM-2": ["TCB-3", "TCB-4"],
        "T-MEM-3": ["TCB-3", "TCB-4"],
        "T-SHM-2": ["TCB-3", "TCB-4", "TCB-5"],
        "T-SHM-3": ["TCB-4", "TCB-7"],
        "T-SHM-5": ["TCB-3", "TCB-4", "TCB-5"],
        "T-DRO-4": ["TCB-3", "TCB-4"],
    }[key]
    return {"inputs_sha256": line.split()[-1], "assumptions": assumptions}


if __name__ == "__main__":
    import sys

    print(receipt(sys.argv[1]))
