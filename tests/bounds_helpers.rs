//! The W4 bound helpers run hermetically under `sh` (TD-053, TD-055, TD-056): the console-log bounder, the shared
//! memory admission ledger and the snapshot store's default quota. The System VM suites (`make systemvm-bounds-suite`)
//! run them for real; these catch regressions in CI.

use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

fn helper(name: &str) -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("systemvm/overlay/usr/local/bin")
        .join(name)
}

/// The bounder needs `read -n`, which the System VM's /bin/sh (BusyBox ash) has and dash does not: run it under
/// BusyBox when the host has it, else bash.
fn bounder() -> Command {
    let busybox = Command::new("busybox")
        .arg("true")
        .status()
        .is_ok_and(|s| s.success());
    let mut c = if busybox {
        Command::new("busybox")
    } else {
        Command::new("bash")
    };
    if busybox {
        c.arg("sh");
    }
    c.arg(helper("vesper-boundlog"));
    c
}

fn scratch(name: &str) -> PathBuf {
    let d = std::env::temp_dir().join(format!("vesper-bounds-{name}-{}", std::process::id()));
    let _ = fs::remove_dir_all(&d);
    fs::create_dir_all(&d).unwrap();
    d
}

/// A line reaches the log while the writer is still open: no stage may buffer it (a `fold` stage once held the last
/// few KB, so launch never saw VESPER-MICROVM-OK).
#[test]
fn the_bounder_writes_each_line_at_once() {
    let d = scratch("flush");
    let log = d.join("c.log");
    let mut child = bounder()
        .arg(&log)
        .arg("1048576")
        .stdin(Stdio::piped())
        .spawn()
        .unwrap();
    let mut stdin = child.stdin.take().unwrap();
    stdin.write_all(b"boot\nVESPER-MICROVM-OK\n").unwrap();
    stdin.flush().unwrap();
    let deadline = Instant::now() + Duration::from_secs(5);
    let seen = loop {
        if fs::read_to_string(&log)
            .unwrap_or_default()
            .contains("VESPER-MICROVM-OK")
        {
            break true;
        }
        if Instant::now() > deadline {
            break false;
        }
        std::thread::sleep(Duration::from_millis(50));
    };
    drop(stdin);
    child.wait().unwrap();
    assert!(
        seen,
        "the marker did not reach the log while the writer was open"
    );
}

/// More than both files hold: the log rotates, each file stays within its bound (plus one line), and a stream with
/// no newline is split at 4096 bytes.
#[test]
fn the_bounder_rotates_and_splits() {
    let d = scratch("rotate");
    let log = d.join("c.log");
    let line = "x".repeat(99) + "\n";
    let mut input = line.repeat(1200).into_bytes(); // 120,000 bytes against a 50,000-byte bound
    input.extend(std::iter::repeat_n(b'y', 10_000));
    let mut child = bounder()
        .arg(&log)
        .arg("50000")
        .stdin(Stdio::piped())
        .spawn()
        .unwrap();
    child.stdin.take().unwrap().write_all(&input).unwrap();
    assert!(child.wait().unwrap().success());
    let cur = fs::read(&log).unwrap();
    let prev = fs::read(log.with_extension("log.1")).unwrap();
    assert!(
        cur.len() <= 50_000 + 4097 && prev.len() <= 50_000 + 4097 && !prev.is_empty(),
        "{} {}",
        cur.len(),
        prev.len()
    );
    let tail: Vec<usize> = String::from_utf8_lossy(&cur)
        .lines()
        .rev()
        .take(3)
        .map(str::len)
        .collect();
    assert_eq!(
        tail,
        vec![10_000 - 2 * 4096, 4096, 4096],
        "a newline-free stream splits at 4096"
    );
}

#[cfg(target_os = "linux")] // only the Linux ledger test uses it
struct Ledger {
    root: PathBuf,
}

#[cfg(target_os = "linux")] // only the Linux ledger test uses it
impl Ledger {
    fn new(name: &str, mem_total_kib: u64) -> Ledger {
        let ledger = Self::without_parent(name, mem_total_kib);
        let parent = ledger.root.join("sys/fs/cgroup/vesper-vms");
        fs::create_dir_all(&parent).unwrap();
        fs::write(parent.join("memory.max"), "max\n").unwrap();
        fs::write(parent.join("memory.current"), "0\n").unwrap();
        ledger
    }
    fn without_parent(name: &str, mem_total_kib: u64) -> Ledger {
        let root = scratch(name);
        fs::create_dir_all(root.join("proc")).unwrap();
        fs::create_dir_all(root.join("sys/fs/cgroup")).unwrap();
        fs::write(
            root.join("proc/meminfo"),
            format!("MemTotal:       {mem_total_kib} kB\n"),
        )
        .unwrap();
        Ledger { root }
    }
    fn run(&self, args: &[&str]) -> (i32, String) {
        let out = Command::new("sh")
            .arg(helper("vesper-memadmit"))
            .args(args)
            .env("VESPER_MEMADMIT_ROOT", &self.root)
            .output()
            .unwrap();
        (
            out.status.code().unwrap_or(-1),
            String::from_utf8_lossy(&out.stdout).trim().to_string(),
        )
    }
    fn committed(&self) -> (u64, u64) {
        let (_, s) = self.run(&["status"]);
        let f = |k: &str| {
            s.split_whitespace()
                .find_map(|w| w.strip_prefix(k))
                .unwrap()
                .parse()
                .unwrap()
        };
        (f("committed="), f("entries="))
    }
    fn jail(&self, id: &str) -> PathBuf {
        self.root.join("srv/jailer/firecracker").join(id)
    }
    fn age(&self, owner: &str, id: &str) {
        let e = self
            .root
            .join("run/vesper/mem")
            .join(format!("{owner}.{id}"));
        assert!(
            Command::new("touch")
                .args(["-d", "2000-01-01 00:00:00"])
                .arg(&e)
                .status()
                .unwrap()
                .success()
        );
    }
}

#[cfg(target_os = "linux")] // only the Linux ledger test uses it
const MIB: u64 = 1 << 20;

/// The helper ignores VESPER_MEMADMIT_ROOT as root and would act on the real ledger and cgroups, so the ledger tests
/// do not run as root (council D-108 review).
#[cfg(target_os = "linux")]
fn as_root() -> bool {
    let out = Command::new("id").arg("-u").output().unwrap();
    let root = String::from_utf8_lossy(&out.stdout).trim() == "0";
    if root {
        eprintln!("skipped: the ledger tests do not run as root");
    }
    root
}

/// Acquire, refuse, release and stale expiry, a refused acquire that leaves the live entry alone, and a launch in
/// progress for the same id. `flock` is Linux's; CI runs this on Linux.
#[cfg(target_os = "linux")]
#[test]
fn the_ledger_admits_refuses_releases_and_never_loses_a_live_entry() {
    if as_root() {
        return;
    }
    // 2 GiB, less the 640 MiB reserve: room for 1408 MiB; four 352 MiB bookings fill it, and 128 MiB more does not fit.
    let l = Ledger::new("ledger", 2 * 1024 * 1024);
    let b = (352 * MIB).to_string();
    assert!(
        l.run(&["acquire", "shim", "a", &b])
            .1
            .starts_with("ADMIT shim a")
    );
    fs::create_dir_all(l.jail("a")).unwrap();
    for id in ["b", "c", "d"] {
        assert_eq!(l.run(&["acquire", "shim", id, &b]).0, 0, "{id}");
        fs::create_dir_all(l.jail(id)).unwrap();
    }
    assert_eq!(l.committed(), (4 * 352 * MIB, 4));
    let (rc, out) = l.run(&["acquire", "shim", "e", &(128 * MIB).to_string()]);
    assert!(rc == 1 && out.starts_with("ERR memory:"), "{out}");

    // A duplicate id while the first launch may be in progress is refused, and the live entry stays counted.
    let (rc, out) = l.run(&["acquire", "shim", "a", &(999 * MIB * 1024).to_string()]);
    assert!(rc == 1 && out.starts_with("ERR busy"), "{out}");
    assert_eq!(l.committed(), (4 * 352 * MIB, 4));
    // After the pending window, a relaunch of the same (dead) id replaces its entry rather than adding to it.
    l.age("shim", "a");
    assert_eq!(l.run(&["acquire", "shim", "a", &b]).0, 0);
    assert_eq!(l.committed(), (4 * 352 * MIB, 4));

    // Release frees it; an entry whose jail and cgroup are gone and whose pending window passed is dropped.
    l.run(&["release", "shim", "b"]);
    assert_eq!(l.committed(), (3 * 352 * MIB, 3));
    fs::remove_dir_all(l.jail("c")).unwrap();
    l.age("shim", "c");
    assert_eq!(l.committed(), (2 * 352 * MIB, 2));
    // The owners are separate: a vesperd entry with the same id is its own.
    assert_eq!(
        l.run(&["acquire", "vesperd", "a", &(640 * MIB).to_string()])
            .0,
        0
    );
    assert_eq!(l.committed(), (2 * 352 * MIB + 640 * MIB, 3));
}

/// The parent of every microVM cgroup (D-107): an acquire makes it and both owners' cgroups under it, with the
/// budget as its memory.max, and refuses when it cannot, so no guest runs outside the cap.
#[cfg(target_os = "linux")]
#[test]
fn the_ledger_caps_the_parent_cgroup_and_refuses_without_it() {
    if as_root() {
        return;
    }
    let l = Ledger::new("parent", 2 * 1024 * 1024);
    assert_eq!(
        l.run(&["acquire", "shim", "a", &(128 * MIB).to_string()]).0,
        0
    );
    let parent = l.root.join("sys/fs/cgroup/vesper-vms");
    let max = fs::read_to_string(parent.join("memory.max")).unwrap();
    assert_eq!(max.trim(), (1408 * MIB).to_string());
    for o in ["firecracker", "vesperd"] {
        assert!(parent.join(o).is_dir(), "{o}");
    }
    let (rc, out) = l.run(&["status"]);
    assert!(
        rc == 0 && out.contains(&format!("budget={}", 1408 * MIB)),
        "{out}"
    );
    // What a launch uses outside the parent (tmpfs copies) lowers the cap while it lives, and comes back at release.
    let (rc, out) = l.run(&[
        "acquire",
        "shim",
        "b",
        &(400 * MIB).to_string(),
        &(100 * MIB).to_string(),
    ]);
    assert!(
        rc == 0 && out.contains(&format!("cap={}", 1308 * MIB)),
        "{out}"
    );
    let max = fs::read_to_string(parent.join("memory.max")).unwrap();
    assert_eq!(max.trim(), (1308 * MIB).to_string());
    l.run(&["release", "shim", "b"]);
    let max = fs::read_to_string(parent.join("memory.max")).unwrap();
    assert_eq!(max.trim(), (1408 * MIB).to_string());
    // Outside bytes are file sizes; the cap is rounded down to 64 KiB, which the kernel keeps as written.
    let odd = 45 * MIB + 12_345;
    assert_eq!(
        l.run(&[
            "acquire",
            "shim",
            "b",
            &(400 * MIB).to_string(),
            &odd.to_string()
        ])
        .0,
        0
    );
    let max = fs::read_to_string(parent.join("memory.max")).unwrap();
    assert_eq!(
        max.trim(),
        ((1408 * MIB - odd) / 65_536 * 65_536).to_string()
    );
    l.run(&["release", "shim", "b"]);
    // OUTSIDE larger than BYTES is a usage error.
    assert_eq!(l.run(&["acquire", "shim", "c", "1", "2"]).0, 2);
    // A lower reserve moves the cap with it.
    l.run(&["test-reserve", &(512 * MIB).to_string()]);
    let max = fs::read_to_string(parent.join("memory.max")).unwrap();
    assert_eq!(max.trim(), (1536 * MIB).to_string());
    // A reserve the cap cannot follow (more than MemTotal) is refused, and the one before stays.
    let (rc, out) = l.run(&["test-reserve", &(4096 * MIB).to_string()]);
    assert!(rc == 1 && out.starts_with("ERR reserve:"), "{out}");
    let max = fs::read_to_string(parent.join("memory.max")).unwrap();
    assert_eq!(max.trim(), (1536 * MIB).to_string());

    let l = Ledger::without_parent("parent-blocked", 2 * 1024 * 1024);
    fs::write(l.root.join("sys/fs/cgroup/vesper-vms"), "not a directory").unwrap();
    let (rc, out) = l.run(&["acquire", "shim", "a", &(128 * MIB).to_string()]);
    assert!(rc == 1 && out.starts_with("ERR parent:"), "{out}");
    assert_eq!(l.committed(), (0, 0));
}

/// An outside booking must not force existing guests above a newly reduced cap.
#[cfg(target_os = "linux")]
#[test]
fn the_ledger_refuses_to_shrink_below_current_usage() {
    if as_root() {
        return;
    }
    let l = Ledger::new("live-pressure", 2 * 1024 * 1024);
    let parent = l.root.join("sys/fs/cgroup/vesper-vms");
    let current = parent.join("memory.current");
    let max = parent.join("memory.max");
    let book = (128 * MIB).to_string();
    let outside = (32 * MIB).to_string();
    let args = ["acquire", "shim", "new", &book, &outside];
    assert_eq!(l.run(&["acquire", "shim", "live", &book, "0", &book]).0, 0);
    fs::create_dir_all(l.jail("live")).unwrap();
    let original = fs::read_to_string(&max).unwrap();
    let cap = 1376 * MIB;
    for (used, error) in [
        (format!("{}\n", cap + 1), "ERR memory: current guest usage"),
        ("bad\n".into(), "ERR parent:"),
        (String::new(), "ERR parent:"),
    ] {
        fs::write(&current, used).unwrap();
        let (rc, out) = l.run(&args);
        assert_eq!(rc, 1, "{out}");
        assert!(out.starts_with(error), "{out}");
        assert_eq!(fs::read_to_string(&max).unwrap(), original);
        assert_eq!(
            fs::read_to_string(parent.join("memory.min"))
                .unwrap()
                .trim(),
            book
        );
        assert_eq!(l.committed(), (128 * MIB, 1));
    }
    fs::write(&current, format!("{cap}\n")).unwrap();
    assert_eq!(l.run(&args).0, 0);
    assert_eq!(fs::read_to_string(&max).unwrap().trim(), cap.to_string());
    // Increasing a cap must still work even if the usage reading failed.
    fs::remove_file(current).unwrap();
    assert_eq!(l.run(&["release", "shim", "new"]).0, 0);
    assert_eq!(fs::read_to_string(max).unwrap(), original);
    println!("ledger cap guard exercised without root");
}

/// Reserved bookings propagate hierarchical memory.min to vesper-vms and its owner cgroups, and release lowers it
/// back to zero (TD-117).
#[cfg(target_os = "linux")]
#[test]
fn the_ledger_propagates_memory_min_for_reserved_bookings() {
    if as_root() {
        return;
    }
    let l = Ledger::new("memmin", 2 * 1024 * 1024);
    let r1 = (352 * MIB).to_string();
    let r2 = (256 * MIB).to_string();
    let idle = (128 * MIB).to_string();
    let (rc, out) = l.run(&["acquire", "shim", "res1", &r1, "0", &r1]);
    assert_eq!(rc, 0, "{out}");
    fs::create_dir_all(l.jail("res1")).unwrap();
    let (rc, out) = l.run(&["acquire", "shim", "unres1", &idle, "0", "0"]);
    assert_eq!(rc, 0, "{out}");
    fs::create_dir_all(l.jail("unres1")).unwrap();
    let (rc, out) = l.run(&["acquire", "vesperd", "v1", &r2, "0", &r2]);
    assert_eq!(rc, 0, "{out}");
    fs::create_dir_all(
        l.root
            .join("var/lib/vesper/state/vesperd/jailer/firecracker/v1"),
    )
    .unwrap();

    let read_min = |rel: &str| {
        fs::read_to_string(l.root.join("sys/fs/cgroup/vesper-vms").join(rel))
            .unwrap()
            .trim()
            .to_string()
    };
    assert_eq!(read_min("memory.min"), ((352 + 256) * MIB).to_string());
    assert_eq!(read_min("firecracker/memory.min"), (352 * MIB).to_string());
    assert_eq!(read_min("vesperd/memory.min"), (256 * MIB).to_string());

    l.run(&["release", "shim", "res1"]);
    assert_eq!(read_min("memory.min"), (256 * MIB).to_string());
    assert_eq!(read_min("firecracker/memory.min"), "0");
    assert_eq!(read_min("vesperd/memory.min"), (256 * MIB).to_string());

    l.run(&["release", "vesperd", "v1"]);
    assert_eq!(read_min("memory.min"), "0");
    assert_eq!(read_min("vesperd/memory.min"), "0");
}

/// The store's default quota is 25% of the data disk in 64-bit arithmetic: BusyBox awk's printf "%d" once clamped it
/// to 2 GiB. A fake `df` reports a 64 GiB disk.
#[test]
fn the_default_store_quota_is_a_quarter_of_a_large_disk() {
    let d = scratch("quota");
    let bin = d.join("bin");
    fs::create_dir_all(&bin).unwrap();
    let src = d.join("df.sh");
    fs::write(&src, "#!/bin/sh\necho 'Filesystem 1K-blocks Used Available Use% Mounted on'\necho '/dev/vdb 67108864 0 67108864 0% /data'\n").unwrap();
    install_executable(&src, &bin.join("df"));
    let path = format!("{}:{}", bin.display(), std::env::var("PATH").unwrap());
    let out = Command::new("sh")
        .arg(helper("vesper-vesperd"))
        .args(["test-store-quota", "clear"])
        .env("PATH", path)
        .output()
        .unwrap();
    let (stdout, stderr) = (
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr),
    );
    let want = 67_108_864u64 * 1024 / 100 * 25;
    assert!(
        stdout.contains(&format!("QUOTA bytes={want} ")),
        "stdout: {stdout}\nstderr: {stderr}"
    );
}

/// Copies `src` to `dst` as an executable in a child process, so this process never holds `dst` open for writing.
/// Tests run on threads that fork; a child forked while `fs::write` held a fresh file open keeps that descriptor until
/// it execs, and running the file then fails with ETXTBSY (TD-063).
fn install_executable(src: &Path, dst: &Path) {
    let st = Command::new("install")
        .arg("-m")
        .arg("755")
        .arg(src)
        .arg(dst)
        .status()
        .unwrap();
    assert!(
        st.success(),
        "install {} {}: {st}",
        src.display(),
        dst.display()
    );
}
