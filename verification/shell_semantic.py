"""Executable hermetic semantic verifiers for System VM shell scripts.

Instead of relying on static substring matching alone, this module executes the
actual production shell scripts (`vesper-memadmit`, `vesper-agent`,
`vesper-vesperd`, `vesper-microvm`) in isolated temporary directories under
`/bin/sh` against adversarial boundary inputs and verifies their real exit
codes, stdout/stderr, ledger files, cgroup writes, and filesystem invariants.
"""

from hashlib import sha256
from pathlib import Path
import os
import stat
import subprocess
import sys
import tempfile

BIN = Path("systemvm/overlay/usr/local/bin")
INITD = Path("systemvm/overlay/etc/init.d")


def _run_sh(cmd, env=None, input_text=None, cwd=None):
    return subprocess.run(
        cmd,
        input=input_text,
        capture_output=True,
        text=True,
        env=env,
        cwd=cwd,
        timeout=10,
    )


def verify_memadmit_hermetic():
    """T-MEM-1: execute actual vesper-memadmit hermetically via VESPER_MEMADMIT_ROOT."""
    script = (BIN / "vesper-memadmit").resolve()
    with tempfile.TemporaryDirectory() as td:
        root = Path(td)
        # 2 GiB MemTotal => 2147483648 B; DEFAULT_RESERVE = 671088640 B => budget = 1476395008 B.
        (root / "proc").mkdir(parents=True)
        (root / "proc" / "meminfo").write_text("MemTotal:       2097152 kB\n")
        cg = root / "sys" / "fs" / "cgroup"
        (cg / "vesper-vms" / "firecracker").mkdir(parents=True)
        (cg / "vesper-vms" / "vesperd").mkdir(parents=True)
        (cg / "cgroup.controllers").write_text("cpu memory pids\n")
        (cg / "cgroup.subtree_control").write_text("cpu memory pids\n")
        (cg / "vesper-vms" / "cgroup.subtree_control").write_text("cpu memory pids\n")
        (cg / "vesper-vms" / "memory.max").write_text("max\n")
        (cg / "vesper-vms" / "memory.current").write_text("0\n")
        (root / "run" / "vesper").mkdir(parents=True)

        env = dict(os.environ, VESPER_MEMADMIT_ROOT=str(root))
        # On macOS (BSD stat / no util-linux flock), provide a tiny PATH shim for the
        # hermetic test harness; on Linux CI the real system stat and flock run directly.
        if _run_sh(["stat", "-c", "%u", str(root)]).returncode != 0:
            shim_bin = root / "shim-bin"
            shim_bin.mkdir()
            stat_sh = shim_bin / "stat"
            stat_sh.write_text(
                '#!/bin/sh\n'
                'if [ "$1" = "-c" ]; then\n'
                '  case "$2" in\n'
                '    %u) exec /usr/bin/stat -f %u "$3" ;;\n'
                '    %Y) exec /usr/bin/stat -f %m "$3" ;;\n'
                '    %h) exec /usr/bin/stat -f %l "$3" ;;\n'
                '  esac\n'
                'fi\n'
                'exec /usr/bin/stat "$@"\n'
            )
            stat_sh.chmod(0o755)
            if not _run_sh(["which", "flock"]).returncode == 0:
                flock_sh = shim_bin / "flock"
                flock_sh.write_text("#!/bin/sh\nexit 0\n")
                flock_sh.chmod(0o755)
            env["PATH"] = f"{shim_bin}:{env.get('PATH', '')}"

        def call(*args):
            return _run_sh(["/bin/sh", str(script), *args], env=env)

        # 1. Valid reserved acquire: admits and writes aligned memory.min to parent + firecracker.
        r = call("acquire", "shim", "vm1", "268435456", "0", "268435456")
        if r.returncode != 0 or not r.stdout.startswith("ADMIT shim vm1 "):
            raise ValueError(f"T-MEM-1 acquire failed: rc={r.returncode} out={r.stdout!r} err={r.stderr!r}")
        if (cg / "vesper-vms" / "memory.min").read_text().strip() != "268435456":
            raise ValueError("T-MEM-1 parent memory.min mismatch")
        if (cg / "vesper-vms" / "firecracker" / "memory.min").read_text().strip() != "268435456":
            raise ValueError("T-MEM-1 firecracker memory.min mismatch")
        if (cg / "vesper-vms" / "vesperd" / "memory.min").read_text().strip() != "0":
            raise ValueError("T-MEM-1 vesperd memory.min should stay 0")

        # 2. Argument validation: outside > bytes or reserved > bytes - outside rejected (exit 2).
        if call("acquire", "shim", "bad1", "100", "200", "0").returncode != 2:
            raise ValueError("T-MEM-1 accepted outside > bytes")
        if call("acquire", "shim", "bad2", "200", "100", "150").returncode != 2:
            raise ValueError("T-MEM-1 accepted reserved > bytes - outside")

        # 3. Over-budget booking rejected with ERR memory and no ledger file written.
        r = call("acquire", "shim", "huge", "1476395008", "0", "0")
        if r.returncode != 1 or "ERR memory:" not in r.stdout:
            raise ValueError(f"T-MEM-1 over-budget not rejected: {r.returncode} {r.stdout!r}")
        if (root / "run" / "vesper" / "mem" / "shim.huge").exists():
            raise ValueError("T-MEM-1 wrote ledger entry after over-budget refusal")

        # 4. Duplicate id within PENDING_S rejected with ERR busy.
        r = call("acquire", "shim", "vm1", "134217728", "0", "0")
        if r.returncode != 1 or "ERR busy:" not in r.stdout:
            raise ValueError(f"T-MEM-1 PENDING_S collision not rejected: {r.returncode} {r.stdout!r}")

        # 5. Cap reduction below observed memory.current rejected with ERR memory; cap & ledger unchanged.
        prev_cap = (cg / "vesper-vms" / "memory.max").read_text().strip()
        (cg / "vesper-vms" / "memory.current").write_text(str(int(prev_cap) - 1048576) + "\n")
        r = call("acquire", "shim", "out1", "67108864", "67108864", "0")
        if r.returncode != 1 or "ERR memory:" not in r.stdout:
            raise ValueError(f"T-MEM-1 observed-headroom check failed: {r.returncode} {r.stdout!r}")
        if (cg / "vesper-vms" / "memory.max").read_text().strip() != prev_cap:
            raise ValueError("T-MEM-1 mutated memory.max on headroom refusal")
        if (root / "run" / "vesper" / "mem" / "shim.out1").exists():
            raise ValueError("T-MEM-1 wrote ledger entry on headroom refusal")
        (cg / "vesper-vms" / "memory.current").write_text("0\n")

        # 6. Atomic transfer renames ledger entry and rejects duplicate target.
        r = call("transfer", "shim", "vm1", "vm2")
        if r.returncode != 0 or r.stdout.strip() != "TRANSFER shim vm1 vm2":
            raise ValueError(f"T-MEM-1 transfer failed: {r.returncode} {r.stdout!r}")
        if (root / "run" / "vesper" / "mem" / "shim.vm1").exists() or not (root / "run" / "vesper" / "mem" / "shim.vm2").exists():
            raise ValueError("T-MEM-1 transfer left wrong ledger files")
        if call("transfer", "shim", "vm1", "vm2").returncode != 1:
            raise ValueError("T-MEM-1 transfer accepted missing source")

        # 7. Release removes entry and resets memory.min to 0.
        r = call("release", "shim", "vm2")
        if r.returncode != 0:
            raise ValueError(f"T-MEM-1 release failed: rc={r.returncode} err={r.stderr!r}")
        if (cg / "vesper-vms" / "memory.min").read_text().strip() != "0":
            raise ValueError("T-MEM-1 release did not clear memory.min")

        # 8. Failed ledger write must fail closed with ERR ledger and roll back cap/memory.min.
        mem_dir = root / "run" / "vesper" / "mem"
        cap_before = (cg / "vesper-vms" / "memory.max").read_text().strip()
        blocker = mem_dir / "shim.failwrite"
        blocker.mkdir()
        r = call("acquire", "shim", "failwrite", "134217728", "67108864", "67108864")
        blocker.rmdir()
        if r.returncode != 1 or "ERR ledger:" not in r.stdout or "ADMIT " in r.stdout:
            raise ValueError(f"T-MEM-1 failed ledger write not rejected: rc={r.returncode} out={r.stdout!r}")
        if (cg / "vesper-vms" / "memory.max").read_text().strip() != cap_before:
            raise ValueError("T-MEM-1 failed ledger write did not roll back memory.max")
        if (cg / "vesper-vms" / "memory.min").read_text().strip() != "0":
            raise ValueError("T-MEM-1 failed ledger write did not roll back memory.min")
        if list(mem_dir.glob(".*.tmp.*")):
            raise ValueError("T-MEM-1 failed ledger write leaked temp file")

        # 9. Expired reservation (past PENDING_S, no cgroup/jail) reconciles memory.max == budget and memory.min == 0
        #    on status AND on a refused acquire after pruning.
        full_budget = (cg / "vesper-vms" / "memory.max").read_text().strip()
        r = call("acquire", "shim", "exp1", "134217728", "67108864", "67108864")
        if r.returncode != 0:
            raise ValueError(f"T-MEM-1 exp1 acquire failed: {r.stdout!r}")
        exp_file = mem_dir / "shim.exp1"
        stale_ts = 1000000000
        os.utime(exp_file, (stale_ts, stale_ts))
        r = call("status")
        if r.returncode != 0 or f"cap={full_budget}" not in r.stdout or "outside=0" not in r.stdout or "reserved=0" not in r.stdout:
            raise ValueError(f"T-MEM-1 expired reservation cap reconciliation failed on status: {r.stdout!r}")
        if (cg / "vesper-vms" / "memory.max").read_text().strip() != full_budget:
            raise ValueError("T-MEM-1 expired reservation left stale memory.max after status")
        if (cg / "vesper-vms" / "memory.min").read_text().strip() != "0":
            raise ValueError("T-MEM-1 expired reservation left stale memory.min after status")

        # Also verify reconciliation when an expired entry is pruned during a refused over-budget acquire.
        r = call("acquire", "shim", "exp2", "134217728", "67108864", "67108864")
        if r.returncode != 0:
            raise ValueError(f"T-MEM-1 exp2 acquire failed: {r.stdout!r}")
        os.utime(mem_dir / "shim.exp2", (stale_ts, stale_ts))
        r = call("acquire", "shim", "toobig", "9999999999", "0", "0")
        if r.returncode != 1 or "ERR memory:" not in r.stdout:
            raise ValueError(f"T-MEM-1 over-budget refusal after expiry failed: {r.stdout!r}")
        if (cg / "vesper-vms" / "memory.max").read_text().strip() != full_budget:
            raise ValueError("T-MEM-1 expired reservation left stale memory.max after refused acquire")
        if (cg / "vesper-vms" / "memory.min").read_text().strip() != "0":
            raise ValueError("T-MEM-1 expired reservation left stale memory.min after refused acquire")

        # 10. Symlinked ledger directory fails closed with ERR lock.
        other_dir = root / "run" / "vesper" / "other"
        other_dir.mkdir()
        mem_dir.rmdir()
        mem_dir.symlink_to(other_dir)
        r = call("acquire", "shim", "sym", "134217728", "0", "0")
        if r.returncode != 1 or "ERR lock:" not in r.stdout:
            raise ValueError(f"T-MEM-1 symlinked $DIR not rejected: {r.returncode} {r.stdout!r}")

    print("T-MEM-1 hermetic vesper-memadmit execution verified (10 scenarios)")


def verify_agent_hermetic():
    """T-VPD-2: execute actual vesper-agent lease_room and VESPERD dispatch hermetically."""
    agent_text = (BIN / "vesper-agent").read_text()
    initd_text = (INITD / "vesper-agent").read_text()
    if "max-children=64" not in initd_text:
        raise ValueError("T-VPD-2 init.d/vesper-agent max-children mismatch")

    # Strip vsock_host_only (requires AF_VSOCK peer) and replace handlers() with controlled count.
    header_end = agent_text.index("printf 'VESPER-AGENT 1 %s\\n'")
    preamble = agent_text[:header_end]
    preamble = preamble.replace('. "$(dirname "$0")/../lib/vesper/vsock-peer.sh"\nvsock_host_only\n', "")
    loop = agent_text[header_end:]

    with tempfile.TemporaryDirectory() as td:
        mock_vpd = Path(td) / "mock-vesperd"
        mock_vpd.write_text('#!/bin/sh\necho "MOCK_VPD $*"\n')
        mock_vpd.chmod(0o755)
        test_loop = loop.replace("/usr/local/bin/vesper-vesperd", str(mock_vpd))

        def run_session(handler_expr, cmds):
            script = (
                preamble
                + f"\nhandlers() {{ {handler_expr}; }}\n"
                + test_loop
            )
            # Alpine /bin/sh is BusyBox ash (supports `read -t`), whereas Debian/Ubuntu
            # /bin/sh is dash (no `read -t`); run under bash for portable `read -t`.
            r = _run_sh(["bash", "-c", script], input_text=cmds)
            if r.returncode != 0:
                raise ValueError(f"T-VPD-2 session rc={r.returncode} err={r.stderr!r}")
            return r.stdout.splitlines()

        # At 56 handlers (== HANDLERS_MAX - CONTROL_RESERVE): LAUNCHAPI and FCAPI allowed.
        out56 = run_session("echo 56", "LAUNCHAPI vm1\n")
        if not any("MOCK_VPD launch vm1" in l for l in out56):
            raise ValueError(f"T-VPD-2 rejected LAUNCHAPI at 56: {out56}")
        out56_fc = run_session("echo 56", "FCAPI vm1\n")
        if not any("MOCK_VPD connect vm1" in l for l in out56_fc):
            raise ValueError(f"T-VPD-2 rejected FCAPI at 56: {out56_fc}")

        # At 57 handlers (> 56): LAUNCHAPI and FCAPI MUST fail closed with ERR full.
        for verb in ("LAUNCHAPI vm1", "FCAPI vm1"):
            out57 = run_session("echo 57", verb + "\n")
            if any("MOCK_VPD" in l for l in out57) or not any("ERR full:" in l for l in out57):
                raise ValueError(f"T-VPD-2 did not refuse {verb} at 57: {out57}")

        # Uncountable handlers() failure MUST fail closed with ERR full.
        out_err = run_session("return 1", "LAUNCHAPI vm1\n")
        if any("MOCK_VPD" in l for l in out_err) or not any("ERR full:" in l for l in out_err):
            raise ValueError(f"T-VPD-2 did not fail closed on handlers() error: {out_err}")

        # At 64 handlers (max): control verbs PING/VERSION/QUIT still work, VESPERD launch/connect refused.
        out64 = run_session(
            "echo 64",
            "PING\nVERSION\nVESPERD launch vm1\nVESPERD connect vm1\nQUIT\n",
        )
        if (
            "PONG" not in out64
            or "VERSION 1" not in out64
            or out64.count("ERR use LAUNCHAPI or FCAPI") != 2
            or any("MOCK_VPD" in l for l in out64)
            or "BYE" not in out64
        ):
            raise ValueError(f"T-VPD-2 control-channel behaviour mismatch at 64: {out64}")

    print("T-VPD-2 hermetic vesper-agent execution verified (6 scenarios)")


def verify_vesperd_hermetic():
    """T-VPD-3: execute actual vesper-vesperd tap, CIDR, tapaddr_check, pick_idx, veth_ip, and DENY4."""
    vpd_text = (BIN / "vesper-vesperd").read_text()
    lines = []
    for line in vpd_text.splitlines():
        if line.startswith(
            (
                "MAX_TAPS=",
                "DENY4=",
                "POOL_SIZE=",
                "NAT_FLOWS=",
                "digits()",
                "int2ip()",
                "mask_of()",
                "veth_ip()",
                "net_idx()",
                "vpd_links()",
            )
        ):
            lines.append(line)
    for fn in (
        "valid_id() {",
        "valid_tap() {",
        "ip2int() {",
        "cidr_net() {",
        "cidr_overlap() {",
        "cidr_in() {",
        "tapaddr_check() {",
        "pick_idx() {",
    ):
        s = vpd_text.index(fn)
        e = vpd_text.index("\n}", s) + 2
        lines.append(vpd_text[s:e])
    with tempfile.TemporaryDirectory(prefix="vesper-vpd3-") as td:
        netdir = Path(td) / "net"
        netdir.mkdir()
        cursor = Path(td) / "net.cursor"
        harness = (
            "\n".join(lines)
            + f"""
NETDIR="{netdir}"
NAT_CURSOR="{cursor}"
eth0_subnet() {{ echo "10.200.0.0/24"; }}
resolver4() {{ echo "10.50.0.53"; }}
echo "CONST $MAX_TAPS $POOL_SIZE $NAT_FLOWS"
echo "DENY4_COUNT $(set -- $DENY4; echo $#)"
echo "DENY4_VAL $DENY4"
for bad in "" "lo" "-bad" "veth0" "vpd0" "aaaaaaaaaaaaaaaa" "tap/1" "tap 1"; do
  if valid_tap "$bad"; then echo "BAD_TAP_ACCEPTED $bad"; exit 1; fi
done
for good in "eth0" "tap_1" "tap-2" "abcdefghijklmno"; do
  if ! valid_tap "$good"; then echo "GOOD_TAP_REJECTED $good"; exit 1; fi
done
echo "IP_0 $(veth_ip 0 1) $(veth_ip 0 2)"
echo "IP_1 $(veth_ip 1 1) $(veth_ip 1 2)"
echo "IP_63 $(veth_ip 63 1) $(veth_ip 63 2)"
echo "IP_64 $(veth_ip 64 1) $(veth_ip 64 2)"
echo "IP_LAST $(veth_ip 16383 1) $(veth_ip 16383 2)"

# Verify tapaddr_check rejects non-RFC1918, bad prefixes, network/broadcast addrs, and reserved overlaps.
for bad_gw in "8.8.8.1/24" "10.0.0.1/8" "10.0.0.1/31" "10.1.0.0/24" "10.1.0.255/24" "172.17.0.1/24" "198.18.0.1/24" "10.200.0.1/24" "10.50.0.1/24"; do
  if tapaddr_check "$bad_gw" >/dev/null 2>&1; then echo "BAD_GW_ACCEPTED $bad_gw"; exit 1; fi
done
for good_gw in "10.99.0.1/24" "192.168.77.1/30"; do
  if ! tapaddr_check "$good_gw" >/dev/null 2>&1; then echo "GOOD_GW_REJECTED $good_gw"; exit 1; fi
done

# Verify pick_idx skips NETDIR records + live vpd links, rotates, wraps, and fails closed when full.
POOL_SIZE=4
vpd_links() {{ echo "2"; }}
echo "idx=1 policy=nat" > "$NETDIR/lease1"
i1=$(pick_idx) || exit 1
echo "idx=$i1 policy=nat" > "$NETDIR/lease_a"
i2=$(pick_idx) || exit 1
echo "idx=$i2 policy=nat" > "$NETDIR/lease_b"
echo "PICKED $i1 $i2"
if pick_idx >/dev/null 2>&1; then echo "FULL_POOL_ACCEPTED"; exit 1; fi
rm -f "$NETDIR/lease_a"
i3=$(pick_idx) || exit 1
echo "REUSED $i3"
"""
        )
        r = _run_sh(["/bin/sh", "-u", "-c", harness])
    if r.returncode != 0:
        raise ValueError(f"T-VPD-3 hermetic execution failed: rc={r.returncode} out={r.stdout!r} err={r.stderr!r}")
    out = r.stdout.splitlines()
    expected = [
        "CONST 8 16384 1024",
        "DENY4_COUNT 15",
        "IP_0 198.18.0.1 198.18.0.2",
        "IP_1 198.18.0.5 198.18.0.6",
        "IP_63 198.18.0.253 198.18.0.254",
        "IP_64 198.18.1.1 198.18.1.2",
        "IP_LAST 198.18.255.253 198.18.255.254",
        "PICKED 0 3",
        "REUSED 0",
    ]
    for item in expected:
        if item not in out:
            raise ValueError(f"T-VPD-3 missing {item!r} in {out}")
    deny_line = next(l for l in out if l.startswith("DENY4_VAL "))
    prefixes = set(deny_line.removeprefix("DENY4_VAL ").split())
    required_rfc6890 = {
        "0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
        "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
        "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24",
        "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
    }
    if prefixes != required_rfc6890:
        raise ValueError(f"T-VPD-3 DENY4 mismatch: {prefixes ^ required_rfc6890}")
    print("T-VPD-3 hermetic vesper-vesperd execution verified (tap, CIDR, pick_idx, /30 pool, 15 DENY4)")


def verify_vol1_hermetic():
    """T-VOL-1: execute actual hard-link nlink==2 volume exclusivity logic on real files."""
    mvm = (BIN / "vesper-microvm").read_text()
    # Extract the exact volume link+stat block from vesper-microvm.
    start = mvm.index('      ln "$vol" "$root/vol$vn.ext4"')
    end = mvm.index("      # A read-only volume", start)
    block = mvm[start:end]
    # Portable stat -c %h vs macOS stat -f %l adapter in test shim only when GNU stat absent.
    with tempfile.TemporaryDirectory() as td:
        root1 = Path(td) / "jail1"
        root2 = Path(td) / "jail2"
        root1.mkdir()
        root2.mkdir()
        vol = Path(td) / "data@gen1.ext4"
        vol.write_bytes(b"\x00" * 4096)
        stat_shim = ""
        if _run_sh(["stat", "-c", "%h", str(vol)]).returncode != 0:
            stat_shim = 'stat() { if [ "$1" = "-c" ] && [ "$2" = "%h" ]; then command stat -f %l "$3"; else command stat "$@"; fi; }\n'
        script = (
            stat_shim
            + 'cleanup() { rm -f "$root/vol$vn.ext4"; }\n'
            + 'attempt() { root="$1"; id="$2"; vol="$3"; vn=1; vname=data; LAUNCHING="$id";\n'
            + block
            + '\nreturn 0; }\n'
            + f'attempt "{root1}" vm1 "{vol}" || exit 10\n'
            + f'if attempt "{root2}" vm2 "{vol}"; then exit 20; fi\n'
            + f'rm -f "{root1}/vol1.ext4"\n'
            + f'attempt "{root2}" vm2 "{vol}" || exit 30\n'
            + 'echo "VOL1_EXCLUSIVE_OK"\n'
        )
        r = _run_sh(["/bin/sh", "-c", script])
        if r.returncode != 0 or "VOL1_EXCLUSIVE_OK" not in r.stdout or "ERR volume busy:" not in r.stdout:
            raise ValueError(f"T-VOL-1 hermetic hard-link check failed: rc={r.returncode} out={r.stdout!r} err={r.stderr!r}")
    print("T-VOL-1 hermetic hard-link exclusivity verified (acquire, busy reject, release, re-acquire)")


def receipt():
    files = sorted(
        [
            "systemvm/overlay/usr/local/bin/vesper-memadmit",
            "systemvm/overlay/usr/local/bin/vesper-agent",
            "systemvm/overlay/etc/init.d/vesper-agent",
            "systemvm/overlay/usr/local/bin/vesper-vesperd",
            "systemvm/overlay/usr/local/bin/vesper-microvm",
            "verification/shell_semantic.py",
        ]
    )
    digest = sha256(
        "\n".join(f"{p} {sha256(Path(p).read_bytes()).hexdigest()}" for p in files).encode()
    ).hexdigest()
    return f"SHELL-SEMANTIC hermetic executions verified (4 subsystems), inputs {digest}"


def replay(output):
    expected = receipt()
    if output.splitlines().count(expected) != 1:
        raise ValueError("stale or missing SHELL-SEMANTIC hermetic proof receipt")
    return {"inputs_sha256": expected.split()[-1], "verifier": "hermetic-sh"}


def run():
    verify_memadmit_hermetic()
    verify_agent_hermetic()
    verify_vesperd_hermetic()
    verify_vol1_hermetic()
    print(receipt())


if __name__ == "__main__":
    run()
