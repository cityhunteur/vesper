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
    clean_idx = (
        mvm.find('cleanup "$id" > /dev/null; LAUNCHING=""; return 1', busy_idx, fi_idx)
        if fi_idx > busy_idx
        else -1
    )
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


def _valid_mem1(sources):
    ma = sources["systemvm/overlay/usr/local/bin/vesper-memadmit"]
    # Lock ownership/non-symlink check and flock 7.
    lock_ok = (
        'mkdir -p "$DIR" && [ ! -L "$DIR" ] && [ "$(stat -c %u "$DIR")" = "$(id -u)" ] && chmod 0700 "$DIR" && exec 7>"$LOCK" && flock 7'
        in ma
    )
    # setup(): positive aligned cap, observed usage headroom check, readback, memory.min clamping.
    s_start = ma.find("setup() {")
    s_end = ma.find("\n}", s_start)
    setup_fn = ma[s_start:s_end] if s_start >= 0 and s_end > s_start else ""
    setup_ok = all(
        tok in setup_fn
        for tok in (
            'su_b=$(( ( $(budget) - ${1:-0} ) / 65536 * 65536 ))',
            '[ "$su_b" -gt 0 ] || return 1',
            '[ "$su_used" -le "$su_b" ] || return 2',
            '[ "$(cat "$PARENT/memory.max" 2>/dev/null)" = "$su_b" ] || return 1',
            '[ "$su_rt" -gt "$su_b" ] && su_rt=$su_b',
            'echo "$su_rt" > "$PARENT/memory.min"',
            'echo "$su_rs" > "$PARENT/firecracker/memory.min"',
            'echo "$su_rv" > "$PARENT/vesperd/memory.min"',
        )
    )
    # acquire: argument bounds, with_lock, PENDING_S, budget check BEFORE setup BEFORE atomic ledger write + rollback.
    a_start = ma.find("  acquire)")
    a_end = ma.find("  release)", a_start)
    acq = ma[a_start:a_end] if a_start >= 0 and a_end > a_start else ""
    arg_idx = acq.find('[ "$outside" -le "$bytes" ] && [ "$reserved" -le "$((bytes - outside))" ]')
    lock_idx = acq.find("with_lock", arg_idx) if arg_idx >= 0 else -1
    pend_idx = acq.find('if [ "$age" -lt "$PENDING_S" ]; then', lock_idx) if lock_idx >= 0 else -1
    bud_idx = acq.find('if [ $((c + bytes)) -gt "$budget" ]; then', pend_idx) if pend_idx >= 0 else -1
    set_idx = acq.find('setup $((o + outside)) "$nrshim" "$nrvesp" || {', bud_idx) if bud_idx >= 0 else -1
    wr_idx = acq.find('mv -f "$tmp" "$e" 2>/dev/null', set_idx) if set_idx >= 0 else -1
    rb_idx = acq.find('echo "ERR ledger:', wr_idx) if wr_idx >= 0 else -1
    admit_idx = acq.find('echo "ADMIT ', rb_idx) if rb_idx >= 0 else -1
    acq_ok = 0 < arg_idx < lock_idx < pend_idx < bud_idx < set_idx < wr_idx < rb_idx < admit_idx
    # status reconciles cap/min after pruning expired entries.
    st_start = ma.find("  status)")
    st_end = ma.find("  test-reserve)", st_start)
    st_blk = ma[st_start:st_end] if st_start >= 0 and st_end > st_start else ""
    status_ok = 'reconcile_if_needed "$3" "$4" "$5" "$6"' in st_blk
    # transfer: lock + exists + !exists + mv + touch -c.
    t_start = ma.find("  transfer)")
    t_end = ma.find("  setup)", t_start)
    xfer = ma[t_start:t_end] if t_start >= 0 and t_end > t_start else ""
    xfer_ok = all(
        tok in xfer
        for tok in (
            "with_lock",
            '[ -f "$DIR/$owner.$old_id" ] ||',
            '[ ! -f "$DIR/$owner.$new_id" ] ||',
            'mv "$DIR/$owner.$old_id" "$DIR/$owner.$new_id" && touch -c "$DIR/$owner.$new_id"',
        )
    )
    return lock_ok and setup_ok and acq_ok and status_ok and xfer_ok


def _valid_mem2(sources):
    mvm = sources["systemvm/overlay/usr/local/bin/vesper-microvm"]
    vpd = sources["systemvm/overlay/usr/local/bin/vesper-vesperd"]
    ma = sources["systemvm/overlay/usr/local/bin/vesper-memadmit"]
    # Exact lock FDs and hierarchy: {9 (L_mvm/L_vpd), 4 (L_wb)} < 5 (L_warm) < 7 (L_mem), 6 (L_stat leaf).
    fds_ok = (
        'lock() { mkdir -p "$STATE" && exec 9>"$LOCK" && flock 9 && LOCKED=1; }' in mvm
        and 'exec 5>"$WARM_LOCK" && flock 5' in mvm
        and 'exec 4>"$WARM_BUILD_LOCK" && flock 4' in mvm
        and 'exec 6>"$STATE/.warm-stats.lock" && flock 6' in mvm
        and 'lock() { exec 9>"$LOCK" && flock 9; }' in vpd
        and 'exec 7>"$LOCK" && flock 7' in ma
    )
    # vesper-memadmit is strictly a leaf: never calls vesper-microvm or vesper-vesperd.
    leaf_ok = "vesper-microvm" not in ma and "vesper-vesperd" not in ma
    # warm_drain holds L_warm (fd 5), SIGKILLs build_pid instead of waiting on L_wb (fd 4), never takes L_mvm (fd 9).
    wd_start = mvm.find("warm_drain() {")
    wd_end = mvm.find("\n}", wd_start)
    wd = mvm[wd_start:wd_end] if wd_start >= 0 and wd_end > wd_start else ""
    wd_ok = (
        'exec 5>"$WARM_LOCK" && flock 5' in wd
        and 'kill -KILL "$wbp"' in wd
        and "WARM_BUILD_LOCK" not in wd
        and "lock ||" not in wd
    )
    # reap() releases L_mvm (unlock) before calling warm_reap (L_warm).
    reap_start = mvm.find("reap() {")
    reap_end = mvm.find("\n}", reap_start)
    reap = mvm[reap_start:reap_end] if reap_start >= 0 and reap_end > reap_start else ""
    u_idx = reap.find("unlock")
    wr_idx = reap.find("warm_reap", u_idx) if u_idx >= 0 else -1
    reap_ok = 0 < u_idx < wr_idx
    # launch holds L_mvm across acquire -> warm_drain -> retry acquire.
    l_lock = mvm.find('lock || { echo "ERR lifecycle lock"; return 1; }')
    l_acq = mvm.find("vesper-memadmit acquire shim", l_lock) if l_lock >= 0 else -1
    l_drain = mvm.find("warm_drain", l_acq) if l_acq >= 0 else -1
    launch_ok = 0 < l_lock < l_acq < l_drain
    # vesper-vesperd launch holds L_vpd across acquire -> warm-pool drain -> retry.
    v_ok = '"$MV" warm-pool drain' in vpd and 'store_lock() { exec 8>"$STORE_LOCK" && flock 8; }' in vpd
    return fds_ok and leaf_ok and wd_ok and reap_ok and launch_ok and v_ok


def _valid_shm5(sources):
    mvm = sources["systemvm/overlay/usr/local/bin/vesper-microvm"]
    start = mvm.find("ctrns_dns_link() {")
    end = mvm.find("\n}", start)
    fn = mvm[start:end] if start >= 0 and end > start else ""
    return all(
        tok in fn
        for tok in (
            'echo "61000 61999" > /proc/sys/net/ipv4/ip_local_port_range',
            'src_port 53 dst_port 61000-61999 action skbmod set dmac "$emac" pipe action ok',
            'prio 3 protocol arp flower arp_tip "$ip4" arp_op reply dst_mac "$emac" action ok',
            'iptables -w -t nat -A VESPER_DNS -s 169.254.78.2 -d 169.254.78.1 -p udp --dport 53 -j DNAT --to-destination "127.0.0.11:$1"',
            'iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p tcp --syn -m conntrack --ctstate DNAT -m connlimit --connlimit-above 16 -j DROP',
            'iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT',
            'iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT',
        )
    )


def _valid_vpd2(sources):
    agent = sources["systemvm/overlay/usr/local/bin/vesper-agent"]
    initd = sources["systemvm/overlay/etc/init.d/vesper-agent"]
    return all(
        tok in agent
        for tok in (
            "AGENT_IDLE_S=900",
            "HANDLERS_MAX=64",
            "CONTROL_RESERVE=8",
            'lr=$(handlers) || { echo "ERR full: the open handlers cannot be counted"; return 1; }',
            '[ "$lr" -le $((HANDLERS_MAX - CONTROL_RESERVE)) ] && return 0',
            'while IFS= read -r -t "$AGENT_IDLE_S" line; do',
            'timeout "$AGENT_IDLE_S" head -c "$n"',
            'LAUNCHAPI) lease_room || exit 0; shift; exec /usr/local/bin/vesper-vesperd launch "$@" ;;',
            'FCAPI) lease_room || exit 0; shift; exec /usr/local/bin/vesper-vesperd connect "$@" ;;',
            'if [ "$tool" = VESPERD ]; then case "${1:-}" in launch|connect) echo "$tool 2 1"; echo "ERR use LAUNCHAPI or FCAPI"; continue ;; esac; fi',
        )
    ) and "max-children=64" in initd


def _valid_vpd3(sources):
    vpd = sources["systemvm/overlay/usr/local/bin/vesper-vesperd"]
    deny4 = 'DENY4="0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4"'
    return all(
        tok in vpd
        for tok in (
            "MAX_TAPS=8",
            "POOL_SIZE=16384",
            "NAT_FLOWS=1024",
            deny4,
            "case \"${1:-}\" in ''|lo|-*|veth*|vpd*|*[!A-Za-z0-9_-]*) return 1 ;; esac",
            'veth_ip() { echo "198.18.$(($1 / 64)).$(( ($1 % 64) * 4 + $2 ))"; }',
            "iptables -t raw -C PREROUTING -i vpd+ ! -s 198.18.0.0/16 -j DROP",
            'echo "-A VESPERD-EGRESS -m connlimit --connlimit-above $NAT_FLOWS --connlimit-mask 32 --connlimit-saddr -j DROP"',
            'for d in $DENY4 $sub; do echo "-A VESPERD-EGRESS -d $d -j DROP"; done',
            'echo "-A VESPERD-GUEST -m connlimit --connlimit-above $NAT_FLOWS --connlimit-mask 0 -j DROP"',
            'for d in $DENY4 $sub; do echo "-A VESPERD-GUEST -d $d -j DROP"; done',
        )
    )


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
    "T-MEM-1": (
        ["systemvm/overlay/usr/local/bin/vesper-memadmit"],
        _valid_mem1,
        [
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", '[ ! -L "$DIR" ] && [ "$(stat -c %u "$DIR")" = "$(id -u)" ]', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", '[ "$su_b" -gt 0 ] || return 1', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", '[ "$su_used" -le "$su_b" ] || return 2', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", '[ "$(cat "$PARENT/memory.max" 2>/dev/null)" = "$su_b" ] || return 1', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", 'if [ "$age" -lt "$PENDING_S" ]; then', "if false; then"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", 'if [ $((c + bytes)) -gt "$budget" ]; then', "if false; then"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", '[ "$su_rt" -gt "$su_b" ] && su_rt=$su_b', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", 'echo "ERR ledger:', 'echo "OK ledger:'),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", 'reconcile_if_needed "$3" "$4" "$5" "$6"', "true"),
        ],
    ),
    "T-MEM-2": (
        [
            "systemvm/overlay/usr/local/bin/vesper-microvm",
            "systemvm/overlay/usr/local/bin/vesper-vesperd",
            "systemvm/overlay/usr/local/bin/vesper-memadmit",
        ],
        _valid_mem2,
        [
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'exec 9>"$LOCK" && flock 9', 'exec 7>"$LOCK" && flock 7'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'kill -KILL "$wbp" 2>/dev/null', 'true'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", "  unlock\n  warm_reap", "  warm_reap\n  unlock"),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", 'lock() { exec 9>"$LOCK" && flock 9; }', 'lock() { true; }'),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", '"$MV" warm-pool drain', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-memadmit", 'exec 7>"$LOCK" && flock 7', "true"),
        ],
    ),
    "T-SHM-5": (
        ["systemvm/overlay/usr/local/bin/vesper-microvm"],
        _valid_shm5,
        [
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'echo "61000 61999" > /proc/sys/net/ipv4/ip_local_port_range', 'echo "32768 60999" > /proc/sys/net/ipv4/ip_local_port_range'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'src_port 53 dst_port 61000-61999 action skbmod set dmac "$emac" pipe action ok', 'src_port 53 action ok'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'prio 3 protocol arp flower arp_tip "$ip4" arp_op reply dst_mac "$emac" action ok', 'true'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p tcp --syn -m conntrack --ctstate DNAT -m connlimit --connlimit-above 16 -j DROP', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT', 'iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 -j ACCEPT'),
            ("systemvm/overlay/usr/local/bin/vesper-microvm", 'iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT', 'iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 -j ACCEPT'),
        ],
    ),
    "T-VPD-2": (
        [
            "systemvm/overlay/usr/local/bin/vesper-agent",
            "systemvm/overlay/etc/init.d/vesper-agent",
        ],
        _valid_vpd2,
        [
            ("systemvm/overlay/usr/local/bin/vesper-agent", "CONTROL_RESERVE=8", "CONTROL_RESERVE=0"),
            ("systemvm/overlay/usr/local/bin/vesper-agent", '[ "$lr" -le $((HANDLERS_MAX - CONTROL_RESERVE)) ] && return 0', "return 0"),
            ("systemvm/overlay/usr/local/bin/vesper-agent", 'LAUNCHAPI) lease_room || exit 0;', "LAUNCHAPI) true;"),
            ("systemvm/overlay/usr/local/bin/vesper-agent", 'FCAPI) lease_room || exit 0;', "FCAPI) true;"),
            ("systemvm/overlay/usr/local/bin/vesper-agent", 'if [ "$tool" = VESPERD ]; then case "${1:-}" in launch|connect)', "if false; then case \"${1:-}\" in launch|connect)"),
            ("systemvm/overlay/etc/init.d/vesper-agent", "max-children=64", "max-children=32"),
        ],
    ),
    "T-VPD-3": (
        ["systemvm/overlay/usr/local/bin/vesper-vesperd"],
        _valid_vpd3,
        [
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", "MAX_TAPS=8", "MAX_TAPS=16"),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", "POOL_SIZE=16384", "POOL_SIZE=32768"),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", "NAT_FLOWS=1024", "NAT_FLOWS=0"),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", "169.254.0.0/16 ", ""),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", "iptables -t raw -C PREROUTING -i vpd+ ! -s 198.18.0.0/16 -j DROP", "true"),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", 'for d in $DENY4 $sub; do echo "-A VESPERD-EGRESS -d $d -j DROP"; done', "true"),
            ("systemvm/overlay/usr/local/bin/vesper-vesperd", 'for d in $DENY4 $sub; do echo "-A VESPERD-GUEST -d $d -j DROP"; done', "true"),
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
        "T-MEM-1": ["TCB-3", "TCB-4"],
        "T-MEM-2": ["TCB-3", "TCB-4"],
        "T-SHM-5": ["TCB-3", "TCB-4", "TCB-5"],
        "T-VPD-2": ["TCB-4"],
        "T-VPD-3": ["TCB-3", "TCB-4"],
    }[key]
    return {"inputs_sha256": line.split()[-1], "assumptions": assumptions}


if __name__ == "__main__":
    print(receipt(sys.argv[1]))
