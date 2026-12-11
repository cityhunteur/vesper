//! CLI and packaging contract tests for `vesper` (TD-046).

use std::fs;
use std::path::Path;
use std::process::Command;

fn vesper_bin() -> &'static str {
    env!("CARGO_BIN_EXE_vesper")
}

#[test]
fn vesper_help_lists_core_subcommands() {
    let out = Command::new(vesper_bin())
        .arg("--help")
        .output()
        .expect("run vesper --help");
    assert!(out.status.success(), "vesper --help failed");
    let stdout = String::from_utf8_lossy(&out.stdout);
    for sub in ["start", "stop", "status", "doctor", "context"] {
        assert!(
            stdout.contains(sub),
            "expected subcommand {sub} in help:\n{stdout}"
        );
    }
}

#[test]
fn vesper_status_json_on_empty_root_reports_stopped() {
    let dir = tempfile::tempdir().expect("tempdir");
    let out = Command::new(vesper_bin())
        .args(["status", "--root", dir.path().to_str().unwrap(), "--json"])
        .output()
        .expect("run vesper status --json");
    assert!(!out.status.success(), "stopped status should exit non-zero");
    let v: serde_json::Value =
        serde_json::from_slice(&out.stdout).expect("status --json must emit valid JSON");
    assert_eq!(v["systemvm_running"], false);
    assert_eq!(v["docker_socket_present"], false);
    assert_eq!(v["published_ports"], 0);
}

#[test]
fn vesper_doctor_json_on_empty_root_reports_missing_artifacts() {
    let dir = tempfile::tempdir().expect("tempdir");
    let out = Command::new(vesper_bin())
        .args(["doctor", "--root", dir.path().to_str().unwrap(), "--json"])
        .output()
        .expect("run vesper doctor --json");
    assert!(!out.status.success(), "empty root doctor must fail");
    let v: serde_json::Value =
        serde_json::from_slice(&out.stdout).expect("doctor --json must emit valid JSON");
    assert_eq!(v["passed"], false);
    let checks = v["checks"].as_array().expect("checks array");
    assert!(
        checks
            .iter()
            .any(|c| c["name"] == "systemvm_image" && c["ok"] == false),
        "expected systemvm_image check failure in {v}"
    );
    assert!(
        checks
            .iter()
            .any(|c| c["name"] == "entitlements" && c["ok"] == false),
        "expected entitlements check failure in {v}"
    );
}

#[test]
fn packaging_templates_exist_and_stay_minimal() {
    let plist_path = Path::new("packaging/macos/com.vesper.systemvm.plist");
    let plist = fs::read_to_string(plist_path).expect("read launchd plist");
    assert!(plist.contains("<string>com.vesper.systemvm</string>"));
    assert!(plist.contains("<key>ProgramArguments</key>"));
    assert!(plist.contains("<key>RunAtLoad</key>"));

    let formula_path = Path::new("packaging/homebrew/vesper.rb");
    let formula = fs::read_to_string(formula_path).expect("read Homebrew formula");
    assert!(formula.contains("class Vesper < Formula"));
    assert!(formula.contains("depends_on arch: :arm64"));
    assert!(formula.contains("vesper-vmlauncher"));
    assert!(formula.contains("bin.install \"target/release/vesper\""));
}

#[cfg(unix)]
#[test]
fn vesper_doctor_honours_vesper_vmlauncher_override() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempfile::tempdir().expect("tempdir");
    let fake_launcher = dir.path().join("fake-vmlauncher");
    fs::write(
        &fake_launcher,
        "#!/bin/sh\necho '{\"nested_virtualization_supported\":true,\"chip\":\"Apple M4\",\"macos\":\"15.5\"}'\n",
    )
    .expect("write fake launcher");
    fs::set_permissions(&fake_launcher, fs::Permissions::from_mode(0o755))
        .expect("chmod fake launcher");

    let out = Command::new(vesper_bin())
        .args(["doctor", "--root", dir.path().to_str().unwrap(), "--json"])
        .env("VESPER_VMLAUNCHER", &fake_launcher)
        .output()
        .expect("run vesper doctor --json");
    let v: serde_json::Value =
        serde_json::from_slice(&out.stdout).expect("doctor --json must emit valid JSON");
    let checks = v["checks"].as_array().expect("checks array");
    let virt = checks
        .iter()
        .find(|c| c["name"] == "launcher_nested_virt")
        .expect("launcher_nested_virt check present");
    assert_eq!(virt["ok"], true, "override launcher should pass: {virt}");
    assert!(
        virt["detail"]
            .as_str()
            .unwrap_or("")
            .contains("fake-vmlauncher"),
        "expected override path in detail: {virt}"
    );
}

#[test]
fn vesper_start_validates_default_runtime_flag() {
    let help = Command::new(vesper_bin())
        .args(["start", "--help"])
        .output()
        .expect("run vesper start --help");
    assert!(help.status.success());
    let stdout = String::from_utf8_lossy(&help.stdout);
    assert!(
        stdout.contains("--default-runtime"),
        "expected --default-runtime in start --help:\n{stdout}"
    );

    let bad = Command::new(vesper_bin())
        .args(["start", "--default-runtime", "crun"])
        .output()
        .expect("run vesper start --default-runtime crun");
    assert!(
        !bad.status.success(),
        "invalid --default-runtime must be refused"
    );
}

#[test]
fn vesper_status_counts_listening_mappings_from_ports_json() {
    let dir = tempfile::tempdir().expect("tempdir");
    let run_dir = dir.path().join("run/vesper");
    fs::create_dir_all(&run_dir).expect("create run/vesper");
    fs::write(
        run_dir.join("ports.json"),
        r#"{
            "path": "vesper-proxy -> vsock",
            "gateway": "127.0.0.1",
            "updated_at": "2026-12-11T00:00:00Z",
            "mappings": [
                {"container": "c1", "name": "web", "host": "127.0.0.1:8080", "target": "127.0.0.1:8080", "state": "listening"},
                {"container": "c2", "name": "db", "host": "127.0.0.1:5432", "target": "127.0.0.1:5432", "state": "listening"},
                {"container": "c3", "name": "bad", "host": "127.0.0.1:8080", "target": "127.0.0.1:8080", "state": "conflict"}
            ]
        }"#,
    )
    .expect("write ports.json");
    let out = Command::new(vesper_bin())
        .args(["status", "--root", dir.path().to_str().unwrap(), "--json"])
        .output()
        .expect("run vesper status --json");
    let v: serde_json::Value =
        serde_json::from_slice(&out.stdout).expect("status --json must emit valid JSON");
    assert_eq!(
        v["published_ports"], 2,
        "expected 2 listening mappings: {v}"
    );
}

#[cfg(unix)]
#[test]
fn vesper_start_passes_space_separated_shares_and_rejects_whitespace() {
    use std::os::unix::fs::PermissionsExt;

    let dir = tempfile::tempdir().expect("tempdir");
    let scripts_dir = dir.path().join("scripts/systemvm");
    fs::create_dir_all(&scripts_dir).expect("create scripts/systemvm");
    let capture = dir.path().join("captured-shares.txt");
    let gen_script = scripts_dir.join("generate-launch-config.sh");
    fs::write(
        &gen_script,
        format!(
            "#!/bin/sh\nprintf '%s' \"$VESPER_SHARES\" > '{}'\nexit 1\n",
            capture.display()
        ),
    )
    .expect("write fake generate-launch-config.sh");
    fs::set_permissions(&gen_script, fs::Permissions::from_mode(0o755)).expect("chmod gen");

    // Repeatable --share flags must be space-separated (generate-launch-config.sh splits on whitespace).
    let _ = Command::new(vesper_bin())
        .args([
            "start",
            "--root",
            dir.path().to_str().unwrap(),
            "--share",
            "/tmp/a",
            "--share",
            "/tmp/b:ro",
        ])
        .output()
        .expect("run vesper start with multiple --share");
    let got = fs::read_to_string(&capture).expect("read captured VESPER_SHARES");
    assert_eq!(got, "/tmp/a /tmp/b:ro");

    // Whitespace inside a single --share spec must fail before calling scripts.
    let bad = Command::new(vesper_bin())
        .args([
            "start",
            "--root",
            dir.path().to_str().unwrap(),
            "--share",
            "/tmp/has space",
        ])
        .output()
        .expect("run vesper start with whitespace share");
    assert_eq!(bad.status.code(), Some(2));
}
