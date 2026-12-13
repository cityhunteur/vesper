"""Bind the two-domain OOM score model to launchers, cgroups, and init scripts."""

from hashlib import sha256
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


BIN = Path("systemvm/overlay/usr/local/bin")
INITD = Path("systemvm/overlay/etc/init.d")
ADJ = "/proc/self/oom_score_adj"
SERVICE_SCRIPTS = (
    "vesper-services",
    "vesper-agent",
    "vesper-authz",
    "vesper-dns",
    "vesper-docker-relay",
    "vesper-docker-ro",
    "vesper-port-relay",
)


def _check_oom_sources(sources):
    shim = sources["systemvm/overlay/usr/local/bin/vesper-microvm"]
    api = sources["systemvm/overlay/usr/local/bin/vesper-vesperd"]
    memadmit = sources["systemvm/overlay/usr/local/bin/vesper-memadmit"]

    # 1. Both launchers place microVMs inside the shared vesper-vms cgroup v2 hierarchy.
    if (
        "PARENT_REL=vesper-vms" not in memadmit
        or 'PARENT=$R/sys/fs/cgroup/$PARENT_REL' not in memadmit
        or '--parent-cgroup "$FC_PARENT" --cgroup-version 2' not in shim
        or "--parent-cgroup vesper-vms/vesperd --cgroup-version 2" not in api
    ):
        raise ValueError("missing vesper-vms cgroup v2 placement")

    # 2. All seven System VM service init scripts protect services at -900 outside vesper-vms.
    for svc in SERVICE_SCRIPTS:
        text = sources[f"systemvm/overlay/etc/init.d/{svc}"]
        if "echo -900 > /proc/self/oom_score_adj" not in text:
            raise ValueError(f"{svc}: missing -900 oom_score_adj")
        if "vesper-vms" in text:
            raise ValueError(f"{svc}: control service must run outside vesper-vms")
    svcs = sources["systemvm/overlay/etc/init.d/vesper-services"]
    if 'echo -900 > "/proc/$p/oom_score_adj"' not in svcs:
        raise ValueError("vesper-services: missing live daemon -900 sweep")

    # 3. Launcher call sites and verified exec_guest / vesper-vesperd writes.
    calls = [
        line.strip().split(" --exec-file")[0]
        for line in shim.splitlines()
        if '"$FC_DIR/jailer"' in line
    ]
    if calls != [
        'exec_guest 0 "$FC_DIR/jailer" --id "$wb_slot"',
        'exec_guest "$reserve" "$FC_DIR/jailer" --id "$id"',
    ]:
        raise ValueError("unexpected warm or cold jailer call")
    start = shim.index("exec_guest() {")
    fn = shim[start : shim.index("\n}", start) + 2]
    if fn.count(ADJ) != 2 or 'exec setsid "$@"' not in fn:
        raise ValueError("unexpected adjustment or exec")
    api_launch = api[api.index("\nlaunch() {") : api.index('setsid "$JAILER"')]
    setting = re.search(
        r"  echo (-?\d+) > /proc/self/oom_score_adj &&\n"
        r"    IFS= read -r actual < /proc/self/oom_score_adj &&\n"
        r'    \[ "\$actual" = \1 \] \|\| launch_fail ',
        api_launch,
    )
    if (
        not setting
        or api_launch.count(ADJ) != 2
        or not api_launch.index("ERR firecracker missing")
        < setting.start()
        < api_launch.index("ensure_dirs ||")
    ):
        raise ValueError("missing vesperd score verification")
    return fn, int(setting[1])


def launchers(shim, api):
    sources = {
        "systemvm/overlay/usr/local/bin/vesper-microvm": shim,
        "systemvm/overlay/usr/local/bin/vesper-vesperd": api,
        "systemvm/overlay/usr/local/bin/vesper-memadmit": (BIN / "vesper-memadmit").read_text(),
        **{
            f"systemvm/overlay/etc/init.d/{svc}": (INITD / svc).read_text()
            for svc in SERVICE_SCRIPTS
        },
    }
    fn, api_score = _check_oom_sources(sources)
    with TemporaryDirectory() as tmp:
        # Replace /proc access and setsid. Never adjust a host process.
        path = Path(tmp) / "score"
        wrapper = fn.replace(ADJ, "./score").replace("exec setsid", "exec")

        def run(flag, script=wrapper):
            return subprocess.run(
                [
                    "/bin/sh",
                    "-c",
                    script
                    + "\nexec_guest \"$1\" /bin/sh -c ': > launched && cat score'",
                    "sh",
                    flag,
                ],
                cwd=tmp,
                capture_output=True,
                text=True,
                timeout=5,
            )

        def observed(flag):
            result = run(flag)
            result.check_returncode()
            return int(result.stdout)

        normal, reserved = observed("0"), observed("1")
        if (normal, reserved, api_score) != (1000, -500, -500):
            raise ValueError("unexpected guest scores")
        launched = Path(tmp) / "launched"
        launched.unlink()

        def rejected(flag, script=wrapper):
            if not run(flag, script).returncode or launched.exists():
                raise ValueError("unexpected launch on adjustment error")

        rejected("2")
        rejected("1", wrapper.replace("< ./score", "< /dev/null"))
        (Path(tmp) / "wrong").write_text("0\n")
        rejected("0", wrapper.replace("< ./score", "< ./wrong"))
        path.unlink()
        path.mkdir()
        rejected("0")

    mutations = [
        ("systemvm/overlay/usr/local/bin/vesper-memadmit", "PARENT_REL=vesper-vms", "PARENT_REL=other"),
        ("systemvm/overlay/usr/local/bin/vesper-vesperd", "--parent-cgroup vesper-vms/vesperd --cgroup-version 2", "--cgroup-version 2"),
        ("systemvm/overlay/etc/init.d/vesper-agent", "echo -900 > /proc/self/oom_score_adj", "echo 0 > /proc/self/oom_score_adj"),
        ("systemvm/overlay/etc/init.d/vesper-authz", "echo -900 > /proc/self/oom_score_adj", "echo 0 > /proc/self/oom_score_adj"),
        ("systemvm/overlay/etc/init.d/vesper-services", 'echo -900 > "/proc/$p/oom_score_adj"', 'echo 0 > "/proc/$p/oom_score_adj"'),
        ("systemvm/overlay/etc/init.d/vesper-docker-ro", "echo -900 > /proc/self/oom_score_adj", "echo 0 > /proc/self/oom_score_adj"),
    ]
    for path_str, old, new in mutations:
        text = sources[path_str]
        if text.count(old) != 1:
            raise ValueError(f"T-MEM-5: stale mutation in {path_str}: {old!r}")
        mutated = dict(sources)
        mutated[path_str] = text.replace(old, new, 1)
        try:
            _check_oom_sources(mutated)
        except ValueError:
            continue
        raise ValueError(f"T-MEM-5: accepted mutation in {path_str}: {old!r}")

    print("T-MEM-5 guest launch settings checked")
    print(receipt())
    return normal, reserved


def receipt():
    files = sorted(
        [
            "systemvm/overlay/usr/local/bin/vesper-microvm",
            "systemvm/overlay/usr/local/bin/vesper-vesperd",
            "systemvm/overlay/usr/local/bin/vesper-memadmit",
            *(f"systemvm/overlay/etc/init.d/{svc}" for svc in SERVICE_SCRIPTS),
            "verification/oom.py",
        ]
    )
    digest = sha256(
        "\n".join(f"{p} {sha256(Path(p).read_bytes()).hexdigest()}" for p in files).encode()
    ).hexdigest()
    return f"T-MEM-5 OOM domain and scores checked, 6 mutations rejected, inputs {digest}"


def replay(output):
    line = receipt()
    if output.splitlines().count(line) != 1:
        raise ValueError("stale or missing T-MEM-5 OOM domain receipt")
    return {
        "inputs_sha256": line.split()[-1],
        "scope": "vesper-vms cgroup exclusion + global daemon-reserved < 400*S margin (D-141, D-142)",
        "assumptions": ["TCB-3", "TCB-4"],
    }


def adjustments():
    return launchers(
        (BIN / "vesper-microvm").read_text(), (BIN / "vesper-vesperd").read_text()
    )
