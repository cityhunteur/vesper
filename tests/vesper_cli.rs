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
