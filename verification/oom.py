"""Bind the shared-cap score model to the launchers' memory classes."""

from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


BIN = Path("systemvm/overlay/usr/local/bin")
ADJ = "/proc/self/oom_score_adj"


def launchers(shim, api):
    # These checks cover the two call sites and the settings observed by
    # exec, not arbitrary shell control flow or kernel eligibility.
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
    api = api[api.index("\nlaunch() {") : api.index('setsid "$JAILER"')]
    setting = re.search(
        r"  echo (-?\d+) > /proc/self/oom_score_adj &&\n"
        r"    IFS= read -r actual < /proc/self/oom_score_adj &&\n"
        r'    \[ "\$actual" = \1 \] \|\| launch_fail ',
        api,
    )
    if (
        not setting
        or api.count(ADJ) != 2
        or not api.index("ERR firecracker missing")
        < setting.start()
        < api.index("ensure_dirs ||")
    ):
        raise ValueError("missing vesperd score verification")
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
        if (normal, reserved, int(setting[1])) != (1000, -500, -500):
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
    print("T-MEM-5 guest launch settings checked")
    return normal, reserved


def adjustments():
    return launchers(
        (BIN / "vesper-microvm").read_text(), (BIN / "vesper-vesperd").read_text()
    )
