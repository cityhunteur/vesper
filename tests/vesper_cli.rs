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
    for sub in [
        "init",
        "start",
        "stop",
        "status",
        "doctor",
        "context",
        "install",
        "uninstall",
    ] {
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

fn sha256_hex(bytes: &[u8]) -> String {
    use sha2::{Digest, Sha256};
    hex::encode(Sha256::digest(bytes))
}

fn write_synthetic_lock(root: &Path, kernel: &[u8], initrd: &[u8], iso: &[u8]) {
    let specs_dir = root.join("docs/specs");
    fs::create_dir_all(&specs_dir).expect("create docs/specs");
    let k_sha = sha256_hex(kernel);
    let i_sha = sha256_hex(initrd);
    let m_sha = sha256_hex(iso);
    let expected_id = vesper::systemvm::image_id(&k_sha, None, Some(&i_sha), Some(&m_sha));
    let lock = format!(
        r#"schema_version: 6
distribution: alpine
branch: v3.22
release: 3.22.8
arch: aarch64
flavor: virt
kernel_version: 6.12.115-0-virt
source:
  url: https://example.invalid/alpine.iso
  sha256: {m_sha}
  size_bytes: {}
  published: "2026-11-05"
artifacts:
  kernel:
    member: boot/vmlinuz-virt
    member_sha256: {k_sha}
    unpack: none
    file: Image-virt
    sha256: {k_sha}
    format: test
  initrd:
    member: boot/initramfs-virt
    member_sha256: {i_sha}
    unpack: none
    file: initramfs-virt
    sha256: {i_sha}
    format: test
boot_media:
  file: alpine.iso
  sha256: {m_sha}
overlay:
  dir: systemvm/overlay
  packages_lock: docs/specs/systemvm-packages.lock.yaml
  apkovl_path: /vesper/localhost.apkovl.tar.gz
  file: initramfs-vesper
boot:
  kernel_cmdline: "console=hvc0 apkovl=/vesper/localhost.apkovl.tar.gz"
  ready_pattern: "login:"
  max_boot_ms: 5000
  nested_virtualization: auto
expected_image_id: {expected_id}
"#,
        iso.len()
    );
    fs::write(specs_dir.join("systemvm-image.lock.yaml"), lock).expect("write lock");
}

#[test]
fn vesper_init_from_bundle_verifies_and_rejects_tampered_artifacts() {
    let kernel = b"kernel-bytes";
    let initrd = b"initrd-bytes";
    let iso = b"iso-bytes";
    let overlay = [initrd.as_slice(), b"-overlay"].concat();

    let bundle = tempfile::tempdir().expect("bundle dir");
    fs::write(bundle.path().join("Image-virt"), kernel).expect("write kernel");
    fs::write(bundle.path().join("initramfs-virt"), initrd).expect("write initrd");
    fs::write(bundle.path().join("alpine.iso"), iso).expect("write iso");
    fs::write(bundle.path().join("initramfs-vesper"), &overlay).expect("write overlay");

    // 1. Directory bundle succeeds and second init is a no-op ("already verified").
    let root = tempfile::tempdir().expect("root dir");
    write_synthetic_lock(root.path(), kernel, initrd, iso);
    let out = Command::new(vesper_bin())
        .args([
            "init",
            "--root",
            root.path().to_str().unwrap(),
            "--from-bundle",
            bundle.path().to_str().unwrap(),
        ])
        .output()
        .expect("run vesper init from dir");
    assert!(
        out.status.success(),
        "vesper init from dir failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(
        root.path()
            .join("build/systemvm/image-manifest.json")
            .is_file(),
        "expected image-manifest.json after init"
    );

    let again = Command::new(vesper_bin())
        .args(["init", "--root", root.path().to_str().unwrap()])
        .output()
        .expect("run second vesper init");
    assert!(again.status.success());
    assert!(
        String::from_utf8_lossy(&again.stdout).contains("already verified"),
        "expected already verified message, got: {}",
        String::from_utf8_lossy(&again.stdout)
    );

    // 2. Tarball bundle succeeds in a fresh root.
    let tar_dir = tempfile::tempdir().expect("tar dir");
    let tar_path = tar_dir.path().join("bundle.tar.gz");
    let tar_st = Command::new("tar")
        .args([
            "-czf",
            tar_path.to_str().unwrap(),
            "-C",
            bundle.path().to_str().unwrap(),
            "Image-virt",
            "initramfs-virt",
            "alpine.iso",
            "initramfs-vesper",
        ])
        .status()
        .expect("create tarball");
    assert!(tar_st.success(), "tar -czf failed");

    let tar_root = tempfile::tempdir().expect("tar root dir");
    write_synthetic_lock(tar_root.path(), kernel, initrd, iso);
    let tar_out = Command::new(vesper_bin())
        .args([
            "init",
            "--root",
            tar_root.path().to_str().unwrap(),
            "--from-bundle",
            tar_path.to_str().unwrap(),
        ])
        .output()
        .expect("run vesper init from tarball");
    assert!(
        tar_out.status.success(),
        "vesper init from tarball failed: {}",
        String::from_utf8_lossy(&tar_out.stderr)
    );
    assert!(
        tar_root
            .path()
            .join("build/systemvm/image-manifest.json")
            .is_file()
    );

    // 3. Tampered bundle fails verification and leaves no image-manifest.json.
    let bad_bundle = tempfile::tempdir().expect("bad bundle dir");
    fs::write(bad_bundle.path().join("Image-virt"), b"kernel-byteX").expect("write bad kernel");
    fs::write(bad_bundle.path().join("initramfs-virt"), initrd).expect("write initrd");
    fs::write(bad_bundle.path().join("alpine.iso"), iso).expect("write iso");
    fs::write(bad_bundle.path().join("initramfs-vesper"), &overlay).expect("write overlay");

    let bad_root = tempfile::tempdir().expect("bad root dir");
    write_synthetic_lock(bad_root.path(), kernel, initrd, iso);
    let bad_out = Command::new(vesper_bin())
        .args([
            "init",
            "--root",
            bad_root.path().to_str().unwrap(),
            "--from-bundle",
            bad_bundle.path().to_str().unwrap(),
        ])
        .output()
        .expect("run vesper init on bad bundle");
    assert!(
        !bad_out.status.success(),
        "tampered bundle must fail vesper init"
    );
    assert!(
        !bad_root
            .path()
            .join("build/systemvm/image-manifest.json")
            .exists(),
        "tampered bundle must not write image-manifest.json"
    );
}

#[test]
fn vesper_install_and_uninstall_lifecycle_and_purge() {
    let root = tempfile::tempdir().expect("root dir");
    let agents = tempfile::tempdir().expect("agents dir");
    let logs = tempfile::tempdir().expect("logs dir");

    let install = Command::new(vesper_bin())
        .args([
            "install",
            "--root",
            root.path().to_str().unwrap(),
            "--plist-dir",
            agents.path().to_str().unwrap(),
            "--log-dir",
            logs.path().to_str().unwrap(),
            "--no-load",
        ])
        .output()
        .expect("run vesper install");
    assert!(
        install.status.success(),
        "vesper install failed: {}",
        String::from_utf8_lossy(&install.stderr)
    );
    let plist_path = agents.path().join("com.vesper.systemvm.plist");
    let plist = fs::read_to_string(&plist_path).expect("read generated plist");
    assert!(plist.contains("com.vesper.systemvm"));
    assert!(plist.contains("VESPER_ROOT"));
    assert!(plist.contains("--no-context"));
    if Path::new("/usr/bin/plutil").is_file() {
        let lint = Command::new("/usr/bin/plutil")
            .args(["-lint", plist_path.to_str().unwrap()])
            .status()
            .expect("run plutil -lint");
        assert!(lint.success(), "generated plist failed plutil -lint");
    }

    // Create dummy persistent data and image markers.
    let data_img = root.path().join("run/systemvm/data.img");
    let img_marker = root.path().join("build/systemvm/marker");
    fs::create_dir_all(data_img.parent().unwrap()).expect("create run/systemvm");
    fs::create_dir_all(img_marker.parent().unwrap()).expect("create build/systemvm");
    fs::write(&data_img, b"data").expect("write data.img");
    fs::write(&img_marker, b"img").expect("write marker");

    // Uninstall without --purge-data removes plist and preserves data.
    let u1 = Command::new(vesper_bin())
        .args([
            "uninstall",
            "--root",
            root.path().to_str().unwrap(),
            "--plist-dir",
            agents.path().to_str().unwrap(),
            "--no-unload",
            "--keep-context",
        ])
        .output()
        .expect("run vesper uninstall");
    assert!(u1.status.success());
    assert!(!plist_path.exists(), "plist should be removed");
    assert!(data_img.is_file(), "data.img should be preserved");

    // Uninstall with --purge-data removes run/ and build/systemvm/.
    let u2 = Command::new(vesper_bin())
        .args([
            "uninstall",
            "--root",
            root.path().to_str().unwrap(),
            "--plist-dir",
            agents.path().to_str().unwrap(),
            "--no-unload",
            "--keep-context",
            "--purge-data",
        ])
        .output()
        .expect("run vesper uninstall --purge-data");
    assert!(u2.status.success());
    assert!(!root.path().join("run").exists());
    assert!(!root.path().join("build/systemvm").exists());

    // Third uninstall is idempotent.
    let u3 = Command::new(vesper_bin())
        .args([
            "uninstall",
            "--root",
            root.path().to_str().unwrap(),
            "--plist-dir",
            agents.path().to_str().unwrap(),
            "--no-unload",
            "--keep-context",
        ])
        .output()
        .expect("run idempotent vesper uninstall");
    assert!(u3.status.success());
}

#[test]
fn vesper_install_and_uninstall_reject_invalid_label() {
    let dir = tempfile::tempdir().expect("tempdir");
    for sub in ["install", "uninstall"] {
        let mut args = vec![
            sub,
            "--root",
            dir.path().to_str().unwrap(),
            "--plist-dir",
            dir.path().to_str().unwrap(),
            "--label",
            "../evil",
        ];
        if sub == "install" {
            args.push("--no-load");
        } else {
            args.push("--no-unload");
            args.push("--keep-context");
        }
        let out = Command::new(vesper_bin())
            .args(&args)
            .output()
            .expect("run with invalid label");
        assert_eq!(out.status.code(), Some(2), "{sub} must reject ../evil");
    }
}

#[cfg(unix)]
#[test]
fn vesper_sandbox_dry_run_emits_hardened_defaults() {
    let out = Command::new("bash")
        .args([
            "scripts/examples/vesper-sandbox.sh",
            "--workspace",
            "/tmp/repo",
            "--dry-run",
            "--",
            "true",
        ])
        .output()
        .expect("run vesper-sandbox.sh --dry-run");
    assert!(
        out.status.success(),
        "dry-run failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    let line = String::from_utf8_lossy(&out.stdout);
    for expected in [
        "--rm",
        "--init",
        "--memory 512m",
        "--cpus 1",
        "--cap-drop ALL",
        "--security-opt no-new-privileges",
        "--tmpfs /tmp:rw\\,nosuid\\,nodev\\,size=128m",
        "--user 65534:65534",
        "--network none",
        "/tmp/repo:/workspace:ro",
        "-w /workspace",
    ] {
        assert!(line.contains(expected), "missing {expected:?} in: {line}");
    }
    assert!(
        !line.contains("--read-only"),
        "--read-only is refused by vesper-authz under ADR 0011: {line}"
    );

    let net_out = Command::new("bash")
        .args([
            "scripts/examples/vesper-sandbox.sh",
            "--allow-net",
            "--dry-run",
            "--",
            "true",
        ])
        .output()
        .expect("run vesper-sandbox.sh --allow-net --dry-run");
    assert!(net_out.status.success());
    let net_line = String::from_utf8_lossy(&net_out.stdout);
    assert!(
        !net_line.contains("--network none"),
        "--allow-net must omit --network none: {net_line}"
    );
}
