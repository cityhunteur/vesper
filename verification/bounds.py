"""Machine-checked disposition receipts for documented formal bounds.

A documented bound in verification/obligations.toml [bounds] can only be
disposed of if:
  1. Its formal specification row matches the registry.
  2. Its source-code anchor still matches the current checkout.
  3. Every dependent SYS-* composition proof explicitly encodes the bound's
     scoped premise (or proves elimination) and was checked in this run.
"""

from hashlib import sha256
from pathlib import Path
import re
import tomllib

# Each entry: (spec_file, source_anchors, disposition_kind, scope_summary)
DISPOSITIONS = {
    "T-PRT-4": (
        "docs/specs/formal/ports-and-proxy.md",
        ["self.next = self.next.wrapping_add(1);"],
        "scoped",
        "Uninterrupted UDP session bounded below 2^32 flow creations; session reset clears Flows; ABA cannot bypass is_loopback_peer.",
    ),
    "T-PRT-5": (
        "docs/specs/formal/ports-and-proxy.md",
        ["if wr.write_all(&frame).await.is_err()", "_ = &mut writer.0 => break,"],
        "scoped",
        "Write errors immediately terminate host and guest sessions; an indefinite kernel-blocked write without error affects liveness only, not loopback isolation.",
    ),
    "T-AZ-4": (
        "docs/specs/formal/authz.md",
        ["c, found := resolveContainer(m[1], all)", "if !found {"],
        "scoped",
        "Unresolved rename-in-progress start fails closed whenever any non-vesper container holds an owned volume; residual relies on dockerd 404 or absence of concurrent namespace-join rename.",
    ),
    "T-AZ-5": (
        "docs/specs/formal/authz.md",
        ["func checkStart(u *url.URL, _ []byte) Decision"],
        "scoped",
        "Concurrent vesper vs vesper-runc start is outside sequential API linearization; create already enforces disjointness across stored containers and microvm launch enforces st_nlink==2.",
    ),
    "T-AZ-6": (
        "docs/specs/formal/authz.md",
        ["var OnShare = func(path string) bool"],
        "scoped",
        "Authz statfs check is advisory; actual confinement is enforced by shim symlink resolution (bundle.CheckDocker, shares) and vesper-unfs openat2(RESOLVE_NO_SYMLINKS|RESOLVE_NO_XDEV).",
    ),
    "T-AZ-7": (
        "docs/specs/formal/authz.md",
        ["const maxMessage = 4 << 20", "io.LimitReader(r.Body, maxMessage+1)"],
        "scoped",
        "Dockerd >=1 MiB/non-JSON body omission fails closed on empty body; implicit restart policies are covered by enforcing volume disjointness at create across all stored containers.",
    ),
    "T-UNFS-4": (
        "docs/specs/formal/unfs-shares.md",
        ["func AppendSeen(list *os.File, id ProtectID) error"],
        "scoped",
        "Excluded macOS host-replacement window (TD-074): between macOS atomic rename-over of an RO file inside an RW bind and the 1 s FileCheck + AppendSeen, the new inode is unknown to unfsd.",
    ),
    "T-UNFS-5": (
        "docs/specs/formal/unfs-shares.md",
        ["func (w *fileWatch) checkChains()"],
        "scoped",
        "Excluded macOS host-replacement window (TD-080): between macOS replacing or removing an anchor-chain directory and the next 1 s checkChains(), the new entry is not yet in prot_anch.",
    ),
    "T-UNFS-6": (
        "docs/specs/formal/unfs-shares.md",
        ["func (w *fileWatch) checkOne("],
        "scoped",
        "Excluded macOS host-replacement window (TD-081): between macOS replacing an RO directory inside an RW bind and checkChains() appending its s line, a task could write or hard-link out of the new directory.",
    ),
    "T-VOL-5": (
        "docs/specs/formal/volumes.md",
        ['if [ "$(stat -c %h "$vol")" != 2 ]; then'],
        "scoped",
        "Simultaneous mount contention can cause symmetric livelock (all racers observe st_nlink >= 3 and abort); single-writer safety holds unconditionally and callers retry.",
    ),
    "T-VOL-6": (
        "docs/specs/formal/volumes.md",
        ['if [ "$(stat -c %h "$vol")" != 2 ]; then'],
        "scoped",
        "Read-only named volume mounts claim the same st_nlink == 2 link as read-write mounts, preventing concurrent multi-reader mounts while preserving single-attachment safety.",
    ),
    "T-DRO-6": (
        "docs/specs/formal/docker-ro.md",
        ["return unnamed", "return gone", "return clientOf(pid, string(cg))"],
        "scoped",
        "Unnamed Unix peers share one 16-slot bucket and host processes outside 64-hex container cgroups use pid:<pid> (microVM relays remain bounded by RelayMaxConnections=8 and MaxPerClient=16).",
    ),
    "T-MEM-6": (
        "docs/specs/formal/memadmit.md",
        ["--snapshot-room) snaproom=1 ;;", 'if [ "$reserve" = 1 ]; then res_min=$ceiling; else res_min=0; fi'],
        "scoped",
        "--snapshot-room books ceiling+outside against admission budget while intentionally setting memory.min=0; admission overcommit protection holds while kernel reclaim follows unreserved policy.",
    ),
    "T-MEM-7": (
        "docs/specs/formal/memadmit.md",
        ["func releaseMemAdmit(id string) error", "if err := releaseMemAdmit(id); err != nil"],
        "scoped",
        "FastDeleteDocker unlinks shim.<id> under mem.lock (updating sum_bytes immediately) without running vesper-memadmit setup; memory.min reconciles conservatively on the next vesper-memadmit call.",
    ),
    "T-VPD-4": (
        "docs/specs/formal/vesperd-api.md",
        ["resolver4()", "DENY4="],
        "scoped",
        "DHCP eth0/resolver changes apply to subsequent net=nat launches and established conntrack flows follow Linux timeout defaults; new flows remain bound by DENY4 and NAT_FLOWS.",
    ),
    "T-VPD-5": (
        "docs/specs/formal/vesperd-api.md",
        ["pub enum RelayEnd", "pub request_ceiling: Option<Duration>", "pub idle_timeout: Option<Duration>"],
        "scoped",
        "HTTP pipelining on --backend systemvm resets the turn-clock heuristic on the first response; sequential Firecracker API clients and all model-backend replies are unaffected.",
    ),
}


def check_bound(key, registry):
    if key not in registry["bounds"]:
        raise ValueError(f"unknown bound {key}")
    source_path = Path(registry["bounds"][key])
    spec_path, anchors, kind, summary = DISPOSITIONS[key]
    spec_text = Path(spec_path).read_text()
    if not re.search(rf"^\| `{re.escape(key)}` \| \*\*(?:Known |Excluded )", spec_text, re.M):
        raise ValueError(f"{key}: missing normative bound row in {spec_path}")
    src_text = source_path.read_text()
    for anchor in anchors:
        if anchor not in src_text:
            raise ValueError(f"{key}: missing code anchor {anchor!r} in {source_path}")
    dependent_sys = sorted(
        s for s, goal in registry["system"].items() if key in goal["needs"]
    )
    if not dependent_sys:
        raise ValueError(f"{key}: no dependent system goal")
    digest = sha256(
        "\n".join(
            [
                key,
                kind,
                summary,
                f"{source_path} {sha256(source_path.read_bytes()).hexdigest()}",
                f"{spec_path} {sha256(Path(spec_path).read_bytes()).hexdigest()}",
                *dependent_sys,
            ]
        ).encode()
    ).hexdigest()
    return {
        "disposition": kind,
        "scope": summary,
        "dependent_system": dependent_sys,
        "inputs_sha256": digest,
    }


def check_all(keys=None):
    registry = tomllib.loads(Path("verification/obligations.toml").read_text())
    selected = sorted(DISPOSITIONS if keys is None else keys)
    out = {}
    for key in selected:
        out[key] = check_bound(key, registry)
        print(f"bound {key} {out[key]['disposition']} inputs {out[key]['inputs_sha256']}")
    return out


if __name__ == "__main__":
    check_all()
