"""Shell script control-flow and negative-control mutation verifier.

Binds formal models (Lifecycle.tla, Z3 ledger/lock/network/DNS proofs) to the
actual System VM shell control scripts under systemvm/overlay/usr/local/bin/
with exact structural checks and targeted mutations that must be rejected.
"""

from hashlib import sha256
from pathlib import Path
import sys


def _check_with_mutations(name, files, validator, mutations):
    sources = {p: Path(p).read_text() for p in files}
    if not validator(sources):
        raise ValueError(f"{name}: shell script failed structural invariant check")
    for path, old, new in mutations:
        text = sources[path]
        if text.count(old) != 1:
            raise ValueError(f"{name}: stale mutation in {path}: {old!r}")
        mutated = dict(sources)
        mutated[path] = text.replace(old, new, 1)
        if validator(mutated):
            raise ValueError(f"{name}: accepted mutation in {path}: {old!r}")
    hash_lines = [
        f"{p} {sha256(Path(p).read_bytes()).hexdigest()}"
        for p in sorted([*files, "verification/shell_checks.py"])
    ]
    digest = sha256("\n".join(hash_lines).encode()).hexdigest()
    return f"{name} shell paths checked, {len(mutations)} mutations rejected, inputs {digest}"


def _valid_vol1(sources):
    mvm = sources["systemvm/overlay/usr/local/bin/vesper-microvm"]
    ln_idx = mvm.find('ln "$vol" "$root/vol$vn.ext4"')
    stat_idx = mvm.find('if [ "$(stat -c %h "$vol")" != 2 ]; then')
    busy_idx = mvm.find('echo "ERR volume busy:', stat_idx) if stat_idx >= 0 else -1
    fi_idx = mvm.find("      fi", busy_idx) if busy_idx >= 0 else -1
    clean_idx = mvm.find('cleanup "$id" > /dev/null; LAUNCHING=""; return 1', busy_idx, fi_idx) if fi_idx > busy_idx else -1
    if not (0 < ln_idx < stat_idx < busy_idx < clean_idx < fi_idx):
        return False
    # Cleanup guard must SIGKILL, wait proc_gone, and refuse rm -rf when vol*.ext4 is linked.
    c_start = mvm.find("cleanup_locked() {")
    c_kill = mvm.find('kill -KILL "$pid"', c_start)
    c_guard = mvm.find(
        'if ! proc_gone "$pid" && ls "$DISK_JAIL/firecracker/$id/root"/vol*.ext4 > /dev/null 2>&1; then',
        c_kill,
    )
    c_ret = mvm.find('echo "ERR cleanup: $id is still going"; return 1', c_guard)
    c_rm = mvm.find('rm -rf "$JAIL/firecracker/$id" "$DISK_JAIL/firecracker/$id"', c_ret)
    return 0 < c_start < c_kill < c_guard < c_ret < c_rm


CHECKS = {
    "T-VOL-1": (
        ["systemvm/overlay/usr/local/bin/vesper-microvm"],
        _valid_vol1,
        [
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'ln "$vol" "$root/vol$vn.ext4"', 'cp "$vol" "$root/vol$vn.ext4"'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", '[ "$(stat -c %h "$vol")" != 2 ]', "false"),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'cleanup "$id" > /dev/null; LAUNCHING=""; return 1\n      fi', 'true\n      fi'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'kill -KILL "$pid" 2>/dev/null\n    # A Firecracker', 'true\n    # A Firecracker'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", '! proc_gone "$pid" && ls "$DISK_JAIL/firecracker/$id/root"/vol*.ext4', "false"),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'echo "ERR cleanup: $id is still going"; return 1', "true"),
        ],
    ),
}


def receipt(key):
    files, validator, mutations = CHECKS[key]
    return _check_with_mutations(key, files, validator, mutations)


def replay(key, output):
    line = receipt(key)
    if output.splitlines().count(line) != 1:
        raise ValueError(f"stale or missing {key} shell proof receipt")
    assumptions = {
        "T-VOL-1": ["TCB-3", "TCB-4", "TCB-5"],
    }[key]
    return {"inputs_sha256": line.split()[-1], "assumptions": assumptions}


if __name__ == "__main__":
    print(receipt(sys.argv[1]))
