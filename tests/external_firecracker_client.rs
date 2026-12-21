//! Verifies the standalone external Firecracker API client against `vesperd --backend model`.

use std::fs;
use std::os::unix::net::UnixStream;
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::thread;
use std::time::{Duration, Instant};

struct ChildGuard(Child);

impl Drop for ChildGuard {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

fn wait_for_unix_socket(path: &Path, timeout: Duration) {
    let deadline = Instant::now() + timeout;
    while Instant::now() < deadline {
        if UnixStream::connect(path).is_ok() {
            return;
        }
        thread::sleep(Duration::from_millis(50));
    }
    panic!(
        "vesperd socket {} did not accept connections",
        path.display()
    );
}

#[test]
fn external_firecracker_client_completes_lifecycle_against_vesperd_model() {
    let dir = tempfile::tempdir().expect("tempdir");
    let socket = dir.path().join("fc.sock");
    let kernel = dir.path().join("Image");
    let initrd = dir.path().join("initrd.gz");
    let vmstate = dir.path().join("demo.vmstate");
    let mem_file = dir.path().join("demo.mem");
    fs::write(&kernel, b"kernel").expect("write dummy kernel");
    fs::write(&initrd, b"initrd").expect("write dummy initrd");

    let child = Command::new(env!("CARGO_BIN_EXE_vesperd"))
        .args([
            "--backend",
            "model",
            "--no-sandbox",
            "--socket",
            socket.to_str().unwrap(),
            "--host-root",
            dir.path().to_str().unwrap(),
        ])
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .expect("spawn vesperd");
    let _guard = ChildGuard(child);

    wait_for_unix_socket(&socket, Duration::from_secs(5));

    let out = Command::new("python3")
        .args([
            "-I",
            "examples/firecracker-client/run_microvm.py",
            "--socket",
            socket.to_str().unwrap(),
            "--kernel",
            kernel.to_str().unwrap(),
            "--initrd",
            initrd.to_str().unwrap(),
            "--vmstate",
            vmstate.to_str().unwrap(),
            "--mem-file",
            mem_file.to_str().unwrap(),
        ])
        .output()
        .expect("run external firecracker client");
    assert!(
        out.status.success(),
        "external client failed: stdout={} stderr={}",
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );
    let report: serde_json::Value =
        serde_json::from_slice(&out.stdout).expect("client output must be valid JSON");
    assert_eq!(report["passed"], true, "report: {report}");
    let steps = report["steps"].as_array().expect("steps array");
    assert_eq!(steps.len(), 11, "expected 11 lifecycle steps: {report}");
    assert!(
        steps.iter().all(|s| s["ok"] == true),
        "all steps must pass: {report}"
    );
}
