"""Independent semantic mutation testing suite across all 8 Vesper subsystems.

Unlike self-referential mutations inside static checkers, this harness copies the
targeted production files into an isolated temporary workspace (never touching
the repository working tree), injects 29 semantic faults (off-by-one shifts,
dropped security guards, discarded payloads, wrong baseline revisions, flipped
predicates, timer regressions, removed rollbacks/headers), and runs the ACTUAL
semantic verifiers (Kani, CBMC, Gobra, hermetic `/bin/sh` execution, and
compiled Go/Rust tests).

Every mutant kill MUST match expected verifier-specific semantic diagnostics
and must NOT contain compilation, syntax, or infrastructure failure markers;
any build/tooling failure is classified as `infra_error` and fails the suite
rather than inflating the kill rate.
"""

from hashlib import sha256
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

OUT = Path("target/verification")

FORBID_DIAG = {
    "rust": (
        "error[E",
        "could not compile",
        "No such file or directory",
        "command not found",
    ),
    "kani": (
        "error[E",
        "could not compile",
        "No such file or directory",
        "command not found",
    ),
    "go": (
        "[build failed]",
        "[setup failed]",
        "cannot find package",
        "syntax error",
        "command not found",
    ),
    "gobra": (
        "Syntax error",
        "FileNotFoundError",
        "ModuleNotFoundError",
        "NoSuchFileException",
        "command not found",
    ),
    "cbmc": (
        "PARSING ERROR",
        "CONVERSION ERROR",
        "FileNotFoundError",
        "ModuleNotFoundError",
        "command not found",
    ),
    "shell": (
        "FileNotFoundError",
        "ModuleNotFoundError",
        "SyntaxError",
        "command not found",
    ),
}

# Each mutant:
# (id, subsystem, rel_path, old, new, fault_class, verifier_kind, expected_diag_tokens)
MUTANTS = [
    # 1. Ports & UDP framing (T-PRT-1..3)
    (
        "M-PRT-01",
        "ports-and-proxy",
        "src/ports/address.rs",
        "ip.is_loopback().then(|| SocketAddr::new(ip, port))",
        "Some(SocketAddr::new(ip, port))",
        "dropped-loopback-guard",
        "rust-lib",
        ("test result: FAILED.", "ports::tests::plan_accepts_loopback_only_tcp ... FAILED"),
    ),
    (
        "M-PRT-02",
        "ports-and-proxy",
        "src/ports/udp/header.rs",
        "len <= MAX_PAYLOAD as u16",
        "len <= (MAX_PAYLOAD + 1) as u16",
        "off-by-one-payload",
        "rust-lib",
        ("test result: FAILED.", "header_matches_wire_grammar_for_every_kind_and_length ... FAILED"),
    ),
    (
        "M-PRT-03",
        "ports-and-proxy",
        "shim/internal/udpframe/codec.go",
        "n <= MaxPayload",
        "n <= MaxPayload + 1",
        "off-by-one-payload",
        "go-udpframe",
        ("--- FAIL: TestBadFramesAreErrors",),
    ),
    (
        "M-PRT-04",
        "ports-and-proxy",
        "src/ports/udp.rs",
        "Ok((kind, flow, payload))",
        "Ok((kind, flow, Vec::new()))",
        "discarded-udp-payload",
        "rust-lib",
        ("test result: FAILED.", "frames_round_trip_and_bad_frames_end_the_stream ... FAILED"),
    ),
    (
        "M-PRT-05",
        "ports-and-proxy",
        "shim/internal/udpframe/udpframe.go",
        "return kind, flow, payload, nil",
        "return kind, flow, nil, nil",
        "discarded-udp-payload",
        "go-udpframe",
        ("--- FAIL: TestRoundTrip",),
    ),
    # 2. Docker read-only view (T-DRO-1..5)
    (
        "M-DRO-01",
        "docker-ro",
        "shim/internal/dockerro/admission.go",
        "if length != 0 || transfers > 0 {",
        "if false {",
        "dropped-body-guard",
        "go-dockerro",
        ("--- FAIL: TestReadsPassAndTheRestStopsHere",),
    ),
    (
        "M-DRO-02",
        "docker-ro",
        "shim/internal/dockerro/dockerro.go",
        "if resp.StatusCode == http.StatusSwitchingProtocols {",
        "if false {",
        "dropped-101-guard",
        "go-dockerro",
        ("--- FAIL: TestRefuseUpstreamProtocolSwitch",),
    ),
    (
        "M-DRO-03",
        "docker-ro",
        "shim/internal/dockersock/relay/relay.go",
        "var upstreamCloseGrace = time.Second",
        "var upstreamCloseGrace = time.Hour",
        "grace-starvation",
        "go-relay",
        ("--- FAIL: TestRelayReclaimsSlotsWhenUpstreamCloses",),
    ),
    (
        "M-DRO-04",
        "docker-ro",
        "shim/cmd/vesper-docker-ro/identity.go",
        "count == 1 && supplementary == docker && docker > 0\n}",
        "count == 1 && supplementary == docker\n}",
        "dropped-gid0-guard",
        "gobra-worker",
        ("Gobra found 1 error.", "Assertion ok =="),
    ),
    # 3. Docker authz plugin (T-AZ-1..3)
    (
        "M-AZ-01",
        "authz",
        "shim/internal/authz/policy.go",
        "case h.Privileged:",
        "case false:",
        "dropped-privileged-guard",
        "go-authz",
        ("--- FAIL: TestCreateWithoutRuntimeGetsTheDefault",),
    ),
    (
        "M-AZ-02",
        "authz",
        "shim/internal/authz/policy.go",
        'if why := vesperVolumeProblem(m.Source); why != "" {',
        'if why := ""; why != "" {',
        "dropped-volume-owner-guard",
        "go-authz",
        ("--- FAIL: TestVesperNamedVolumes",),
    ),
    (
        "M-AZ-03",
        "authz",
        "shim/internal/authz/decision.go",
        "return !owned && !vesperStored",
        "return !owned",
        "dropped-stored-disjoint-guard",
        "gobra-authz",
        ("Gobra found 1 error.", "Assertion ok =="),
    ),
    # 4. UNFS read-only shares (T-UNFS-1..3)
    (
        "M-UNFS-01",
        "unfs-shares",
        "third_party/unfs3/patches/0006-protect-by-identity.patch",
        "+\t\t\tif (prot_among(cur, ncur, prot_seen[j].dev, prot_seen[j].ino))",
        "+\t\t\tif (0)",
        "dropped-active-eviction-guard",
        "cbmc-unfs",
        ("VERIFICATION FAILED", "prot_match(a_dev, a_ino)"),
    ),
    (
        "M-UNFS-02",
        "unfs-shares",
        "third_party/unfs3/patches/0006-protect-by-identity.patch",
        "+\tif (errno || *end != ' ' || end[1] < '0' || end[1] > '9')",
        "+\tif (errno || *end != ' ')",
        "dropped-parser-digit-guard",
        "cbmc-unfs",
        ("VERIFICATION FAILED", "buf[i + 1] >= '0'"),
    ),
    # 5. Volumes (T-VOL-1..4)
    (
        "M-VOL-01",
        "volumes",
        "systemvm/overlay/usr/local/bin/vesper-microvm",
        'if [ "$(stat -c %h "$vol")" != 2 ]; then',
        "if false; then",
        "dropped-nlink-exclusivity",
        "shell-vol1",
        ("ValueError: T-VOL-1 hermetic hard-link check failed",),
    ),
    (
        "M-VOL-02",
        "volumes",
        "shim/internal/volumes/volumes.go",
        "if os.Rename(path, dst) == nil {",
        "if os.Remove(path) == nil {",
        "destructive-sweep",
        "go-volumes",
        ("--- FAIL: TestSweep",),
    ),
    (
        "M-VOL-03",
        "volumes",
        "shim/cmd/vesper-console/ext4_check.go",
        "if readOnly && dirty {",
        "if false {",
        "dropped-dirty-ro-guard",
        "gobra-ext4",
        ("Gobra found 1 error.", "Assertion ok =="),
    ),
    # 6. Memory admission & OOM (T-MEM-1..5)
    (
        "M-MEM-01",
        "memadmit",
        "systemvm/overlay/usr/local/bin/vesper-memadmit",
        '[ "$su_used" -le "$su_b" ] || return 2',
        "true",
        "dropped-headroom-guard",
        "shell-mem1",
        ("ValueError: T-MEM-1 observed-headroom check failed",),
    ),
    (
        "M-MEM-02",
        "memadmit",
        "systemvm/overlay/usr/local/bin/vesper-memadmit",
        'if [ $((c + bytes)) -gt "$budget" ]; then',
        "if false; then",
        "dropped-budget-guard",
        "shell-mem1",
        ("ValueError: T-MEM-1 over-budget not rejected",),
    ),
    (
        "M-MEM-03",
        "memadmit",
        "shim/internal/bundle/memory.go",
        "return m + m%2",
        "return m",
        "dropped-even-rounding",
        "go-bundle",
        ("--- FAIL: TestReservedSizingIntervals",),
    ),
    (
        "M-MEM-04",
        "memadmit",
        "systemvm/overlay/usr/local/bin/vesper-microvm",
        "guest_adj=1000",
        "guest_adj=0",
        "oom-score-regression",
        "shell-oom",
        ("ValueError: unexpected guest scores",),
    ),
    (
        "M-MEM-05",
        "memadmit",
        "systemvm/overlay/usr/local/bin/vesper-memadmit",
        '      echo "ERR ledger: could not write memory ledger entry $e"\n      exit 1',
        '      true',
        "ignored-ledger-write-failure",
        "shell-mem1",
        ("ValueError: T-MEM-1 failed ledger write not rejected",),
    ),
    (
        "M-MEM-06",
        "memadmit",
        "systemvm/overlay/usr/local/bin/vesper-memadmit",
        '    reconcile_if_needed "$3" "$4" "$5" "$6"',
        "    true",
        "skipped-expired-cap-reconciliation",
        "shell-mem1",
        ("ValueError: T-MEM-1 expired reservation cap reconciliation failed on status",),
    ),
    # 7. Shim & warm pool (T-SHM-1..5)
    (
        "M-SHM-01",
        "shim-and-warmpool",
        "shim/cmd/vesper-console/once.go",
        "return c.publish()",
        "return nil",
        "dropped-ready-publish",
        "gobra-standby",
        ("Gobra found 1 error.", "c.ready == (err == nil)"),
    ),
    (
        "M-SHM-02",
        "shim-and-warmpool",
        "shim/internal/task/ports_policy.go",
        "if guestKnows && !releaseOK {",
        "if false {",
        "dropped-release-guard",
        "gobra-ports-policy",
        ("Gobra found 1 error.", "Assertion ok =="),
    ),
    (
        "M-SHM-03",
        "shim-and-warmpool",
        "shim/internal/task/ports_policy.go",
        "return isDocker && builtDrive && hasImage && errBeforeExec",
        "return isDocker && builtDrive && hasImage",
        "dropped-errbeforeexec-guard",
        "go-task",
        ("--- FAIL: TestStartDriveDiscardBoundary",),
    ),
    # 8. Vesperd control plane & egress (T-VPD-1..3)
    (
        "M-VPD-01",
        "vesperd-api",
        "src/api/guards.rs",
        "!declared.is_some_and(|n| n > BODY_LIMIT as u64)",
        "true",
        "dropped-body-limit",
        "kani-api-guards",
        ("VERIFICATION:- FAILED", "Failed Checks: assertion failed: ok == n <= (BODY_LIMIT as u64)"),
    ),
    (
        "M-VPD-02",
        "vesperd-api",
        "systemvm/overlay/usr/local/bin/vesper-agent",
        "CONTROL_RESERVE=8",
        "CONTROL_RESERVE=0",
        "dropped-control-reserve",
        "shell-vpd2",
        ("ValueError: T-VPD-2 did not refuse",),
    ),
    (
        "M-VPD-03",
        "vesperd-api",
        "systemvm/overlay/usr/local/bin/vesper-vesperd",
        "169.254.0.0/16 ",
        "",
        "dropped-deny4-prefix",
        "shell-vpd3",
        ("ValueError: T-VPD-3 missing 'DENY4_COUNT 15'",),
    ),
    (
        "M-VPD-04",
        "vesperd-api",
        "src/api.rs",
        "return error_response(\n            &state.firecracker_revision,\n            StatusCode::NOT_FOUND,",
        'return error_response(\n            "wrong-revision",\n            StatusCode::NOT_FOUND,',
        "wrong-404-baseline-revision",
        "rust-api-404",
        ("test result: FAILED.", "unknown_route_404_stamps_baseline_revision ... FAILED"),
    ),
    (
        "M-VPD-05",
        "vesperd-api",
        "src/api/errors.rs",
        "baseline_firecracker_revision: firecracker_revision.to_string(),",
        'baseline_firecracker_revision: "tampered".to_string(),',
        "tampered-error-envelope-revision",
        "rust-api-404",
        ("test result: FAILED.", "error_paths_all_stamp_baseline_revision ... FAILED"),
    ),
]


def _verifier_family(kind):
    return kind.split("-", 1)[0]


def classify_result(kind, returncode, stdout, stderr, expected_diag):
    """Classify a verifier run strictly as semantic_kill, survived, or infra_error.

    Compilation, build, syntax, and missing-tool errors NEVER count as kills.
    """
    if returncode == 0:
        return "survived", "verifier exited 0 (mutant not detected)"
    combined = f"{stdout}\n{stderr}"
    family = _verifier_family(kind)
    for bad in FORBID_DIAG.get(family, ()):
        if bad in combined:
            return "infra_error", f"forbidden compile/infra diagnostic matched: {bad!r}"
    missing = [tok for tok in expected_diag if tok not in combined]
    if missing:
        return (
            "infra_error",
            f"nonzero exit ({returncode}) without expected semantic diagnostics {missing!r}",
        )
    # Capture first matching diagnostic line for auditability.
    first_tok = expected_diag[0]
    matched_line = next(
        (line.strip() for line in combined.splitlines() if first_tok in line),
        first_tok,
    )
    return "semantic_kill", matched_line[:240]


def _make_shadow(root, target_rel):
    """Build a lightweight shadow workspace copying only the subtree containing target_rel."""
    top = target_rel.split("/")[0]
    for entry in (
        "Cargo.toml",
        "Cargo.lock",
        "build.rs",
        "third_party",
        "docs",
        "verification",
        "src",
        "shim",
        "systemvm",
        "testdata",
        "tests",
    ):
        src = Path.cwd() / entry
        dst = root / entry
        if not src.exists():
            continue
        if entry == top or entry == "verification" or (top == "third_party" and entry == "third_party"):
            if src.is_dir():
                shutil.copytree(src, dst, symlinks=True)
            else:
                shutil.copy2(src, dst)
        else:
            dst.symlink_to(src)
    (root / "target").mkdir(exist_ok=True)
    tools = Path.cwd() / "target" / "formal-tools"
    if tools.exists():
        (root / "target" / "formal-tools").symlink_to(tools)


def _run_verifier(kind, workdir, cargo_target):
    env = dict(os.environ, CARGO_TARGET_DIR=str(cargo_target))
    cmds = {
        "rust-lib": ["cargo", "test", "--lib", "ports::"],
        "rust-api-404": [
            "cargo",
            "test",
            "--test",
            "api_contract",
            "--",
            "unknown_route_404_stamps_baseline_revision",
            "error_paths_all_stamp_baseline_revision",
        ],
        "kani-api-guards": [
            "kani",
            "--target-dir",
            str(cargo_target / "kani"),
            "--harness",
            "body_limit_exact_boundary",
            "--output-format",
            "terse",
            "verification/api_guards.rs",
        ],
        "go-udpframe": ["go", "test", "-count=1", "./internal/udpframe"],
        "go-dockerro": ["go", "test", "-count=1", "./internal/dockerro"],
        "go-relay": ["go", "test", "-count=1", "./internal/dockersock/relay"],
        "go-authz": ["go", "test", "-count=1", "./internal/authz"],
        "go-volumes": ["go", "test", "-count=1", "./internal/volumes"],
        "go-bundle": ["go", "test", "-count=1", "-tags", "formal", "./internal/bundle"],
        "go-console-once": ["go", "test", "-count=1", "./cmd/vesper-console", "-run", "^TestConfigureFinality$"],
        "go-task": [
            "go",
            "test",
            "-count=1",
            "./internal/task",
            "-run",
            "^Test(DeletedExecPortsAreReused|StartDriveDiscardBoundary)$",
        ],
        "gobra-worker": [
            "python3",
            "-B",
            "-c",
            "import sys, pathlib; sys.path.insert(0,'verification'); import gobra; "
            "gobra.check(gobra.gobra(), [pathlib.Path('shim/cmd/vesper-docker-ro/identity.go')])",
        ],
        "gobra-authz": [
            "python3",
            "-B",
            "-c",
            "import sys, pathlib; sys.path.insert(0,'verification'); import gobra; "
            "gobra.check(gobra.gobra(), [pathlib.Path('shim/internal/authz/decision.go')])",
        ],
        "gobra-ext4": [
            "python3",
            "-B",
            "-c",
            "import sys, pathlib; sys.path.insert(0,'verification'); import gobra; "
            "gobra.check(gobra.gobra(), [pathlib.Path('shim/cmd/vesper-console/ext4_check.go')])",
        ],
        "gobra-ports-policy": [
            "python3",
            "-B",
            "-c",
            "import sys, pathlib; sys.path.insert(0,'verification'); import gobra; "
            "gobra.check(gobra.gobra(), [pathlib.Path('shim/internal/task/ports_policy.go')])",
        ],
        "gobra-standby": [
            "python3",
            "-B",
            "-c",
            "import sys, pathlib, shutil, tempfile; sys.path.insert(0,'verification'); import gobra; "
            "td = tempfile.mkdtemp(); "
            "p1 = pathlib.Path(td)/'once.go'; p2 = pathlib.Path(td)/'configuration.gobra'; "
            "shutil.copyfile('shim/cmd/vesper-console/once.go', p1); shutil.copyfile('verification/configuration.gobra', p2); "
            "gobra.check(gobra.gobra(), [p1, p2], tmp_dir=td)",
        ],
        "cbmc-unfs": [
            "python3",
            "-B",
            "-c",
            "import sys; sys.path.insert(0,'verification'); import unfs_cbmc; "
            "unfs_cbmc._run_cbmc(unfs_cbmc.find_cbmc(), unfs_cbmc._extract_c_source(unfs_cbmc.PATCH.read_text()), expect_fail=False)",
        ],
        "shell-vol1": [
            "python3",
            "-B",
            "-c",
            "import sys; sys.path.insert(0,'verification'); import shell_semantic; shell_semantic.verify_vol1_hermetic()",
        ],
        "shell-mem1": [
            "python3",
            "-B",
            "-c",
            "import sys; sys.path.insert(0,'verification'); import shell_semantic; shell_semantic.verify_memadmit_hermetic()",
        ],
        "shell-oom": [
            "python3",
            "-B",
            "-c",
            "import sys; sys.path.insert(0,'verification'); import oom; oom.adjustments()",
        ],
        "shell-vpd2": [
            "python3",
            "-B",
            "-c",
            "import sys; sys.path.insert(0,'verification'); import shell_semantic; shell_semantic.verify_agent_hermetic()",
        ],
        "shell-vpd3": [
            "python3",
            "-B",
            "-c",
            "import sys; sys.path.insert(0,'verification'); import shell_semantic; shell_semantic.verify_vesperd_hermetic()",
        ],
    }
    cmd = cmds[kind]
    cwd = workdir / "shim" if kind.startswith("go-") else workdir
    return subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, timeout=180)


def receipt_digest():
    files = sorted({m[2] for m in MUTANTS} | {"verification/mutate.py"})
    return sha256(
        "\n".join(f"{p} {sha256(Path(p).read_bytes()).hexdigest()}" for p in files).encode()
    ).hexdigest()


def run():
    OUT.mkdir(parents=True, exist_ok=True)
    results = []
    killed = 0
    with tempfile.TemporaryDirectory(prefix="vesper-mutate-cargo-") as cargo_td:
        cargo_target = Path(cargo_td)
        for mid, subsystem, rel_path, old, new, fault_class, verifier, expected_diag in MUTANTS:
            t0 = time.monotonic()
            src_text = Path(rel_path).read_text()
            if src_text.count(old) != 1:
                raise ValueError(f"{mid}: stale mutation anchor in {rel_path}: {old!r}")
            with tempfile.TemporaryDirectory(prefix=f"vesper-{mid}-") as td:
                work = Path(td)
                _make_shadow(work, rel_path)
                target = work / rel_path
                target.write_text(src_text.replace(old, new, 1))
                res = _run_verifier(verifier, work, cargo_target)
            elapsed = round(time.monotonic() - t0, 2)
            classification, detail = classify_result(
                verifier, res.returncode, res.stdout, res.stderr, expected_diag
            )
            is_killed = classification == "semantic_kill"
            if is_killed:
                killed += 1
            results.append(
                {
                    "id": mid,
                    "subsystem": subsystem,
                    "file": rel_path,
                    "fault_class": fault_class,
                    "verifier": verifier,
                    "classification": classification,
                    "matched_diagnostic": detail,
                    "returncode": res.returncode,
                    "killed": is_killed,
                    "elapsed_s": elapsed,
                }
            )
            tag = "KILLED" if is_killed else classification.upper()
            print(
                f"[{tag}] {mid} ({subsystem}/{fault_class}) via {verifier} in {elapsed}s — {detail}",
                flush=True,
            )
            if not is_killed:
                raise SystemExit(
                    f"Mutant {mid} {classification.upper()} under {verifier}: {detail}\n"
                    f"STDOUT:\n{res.stdout[-600:]}\nSTDERR:\n{res.stderr[-600:]}"
                )

    total = len(MUTANTS)
    pct = 100.0 * killed / total
    digest = receipt_digest()
    report = {
        "total": total,
        "killed": killed,
        "survived": total - killed,
        "kill_rate_pct": pct,
        "diagnostic_matching": True,
        "inputs_sha256": digest,
        "mutants": results,
    }
    (OUT / "mutation-report.json").write_text(json.dumps(report, indent=2, sort_keys=True) + "\n")
    print(f"MUTATION-SUITE {killed}/{total} diagnostic-matched semantic mutants killed ({pct:.1f}%), inputs {digest}")


def replay(output):
    total = len(MUTANTS)
    digest = receipt_digest()
    expected = (
        f"MUTATION-SUITE {total}/{total} diagnostic-matched semantic mutants killed "
        f"(100.0%), inputs {digest}"
    )
    if output.splitlines().count(expected) != 1:
        raise ValueError("stale or missing MUTATION-SUITE independent kill-rate receipt")
    return {
        "total": total,
        "killed": total,
        "kill_rate_pct": 100.0,
        "diagnostic_matching": True,
        "inputs_sha256": digest,
    }


if __name__ == "__main__":
    run()
