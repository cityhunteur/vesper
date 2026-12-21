//! User-facing lifecycle CLI for Vesper on macOS (TD-046): `init`, `start`, `stop`, `status`, `doctor`,
//! `context`, `install`, and `uninstall`. Orchestrates the System VM, `vesper-proxy`, Docker context,
//! LaunchAgent plist, and optional BuildKit builder microVM without adding any listening socket or entitlement.

use clap::{Parser, Subcommand};
use serde::Serialize;
use std::env;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use vesper::control::{ControlEndpoint, connect};
use vesper::systemvm::{load_image_lock, verify_image, write_manifest};

const DEFAULT_CONTEXT: &str = "vesper";
const DEFAULT_LAUNCHD_LABEL: &str = "com.vesper.systemvm";

#[derive(Parser, Debug)]
#[command(
    name = "vesper",
    version,
    about = "Lifecycle CLI for Vesper microVMs and Docker on Apple silicon"
)]
struct Cli {
    /// Repository or installation root (defaults to $VESPER_ROOT or the current directory).
    #[arg(long, global = true)]
    root: Option<PathBuf>,

    #[command(subcommand)]
    command: Commands,
}

#[derive(Subcommand, Debug)]
enum Commands {
    /// Prepare and verify the pinned System VM image and overlay (from upstream or a local bundle).
    Init {
        /// Local bundle directory or tarball containing pinned System VM artifacts.
        #[arg(long)]
        from_bundle: Option<PathBuf>,
        /// Re-fetch or re-import even when build/systemvm already verifies.
        #[arg(long)]
        force: bool,
    },
    /// Start the System VM, Docker ingress proxy, and (by default) select the Docker context.
    Start {
        /// Number of vCPUs for the System VM (default: 2).
        #[arg(long)]
        cpus: Option<u32>,
        /// Memory in MiB for the System VM (default: 2048).
        #[arg(long)]
        memory_mib: Option<u64>,
        /// Host directory share (`PATH[:ro][:nowatch]`); repeatable.
        #[arg(long = "share")]
        shares: Vec<String>,
        /// Also start the rootless BuildKit builder microVM (`builder-up.sh`).
        #[arg(long)]
        builder: bool,
        /// Do not create or switch the Docker CLI context.
        #[arg(long)]
        no_context: bool,
        /// Docker CLI context name to configure and use.
        #[arg(long, default_value = DEFAULT_CONTEXT)]
        context_name: String,
        /// Override dockerd's default-runtime (`vesper` or `vesper-runc`); persists across starts (COR-10).
        #[arg(long, value_parser = ["vesper", "vesper-runc"])]
        default_runtime: Option<String>,
    },
    /// Stop the Docker ingress proxy and shut down the System VM (data disk is preserved).
    Stop {
        /// Switch the Docker CLI context back to `default` if currently set to `vesper`.
        #[arg(long)]
        restore_context: bool,
        /// Docker CLI context name to check when restoring.
        #[arg(long, default_value = DEFAULT_CONTEXT)]
        context_name: String,
    },
    /// Show System VM, Docker ingress, warm-pool, port, and builder status.
    Status {
        /// Emit machine-readable JSON.
        #[arg(long)]
        json: bool,
    },
    /// Check host capabilities, image verification, entitlements, CLI tools, and guest health.
    Doctor {
        /// Emit machine-readable JSON.
        #[arg(long)]
        json: bool,
    },
    /// Create, select, or remove the Docker CLI context pointing at Vesper's Docker socket.
    Context {
        /// Docker CLI context name.
        #[arg(long, default_value = DEFAULT_CONTEXT)]
        name: String,
        /// Select this context as the active Docker context.
        #[arg(long, conflicts_with = "remove")]
        select: bool,
        /// Remove the Docker context (switching to `default` first if active).
        #[arg(long)]
        remove: bool,
    },
    /// Install a macOS launchd LaunchAgent plist for Vesper.
    Install {
        /// Directory to write the LaunchAgent plist into (default: ~/Library/LaunchAgents).
        #[arg(long)]
        plist_dir: Option<PathBuf>,
        /// Directory for launchd stdout/stderr logs (default: <root>/run/launchd).
        #[arg(long)]
        log_dir: Option<PathBuf>,
        /// LaunchAgent label.
        #[arg(long, default_value = DEFAULT_LAUNCHD_LABEL)]
        label: String,
        /// Write and lint the plist without loading it into launchd.
        #[arg(long)]
        no_load: bool,
    },
    /// Uninstall the Vesper launchd LaunchAgent, stop running daemons, and optionally purge data.
    Uninstall {
        /// Directory containing the LaunchAgent plist (default: ~/Library/LaunchAgents).
        #[arg(long)]
        plist_dir: Option<PathBuf>,
        /// LaunchAgent label.
        #[arg(long, default_value = DEFAULT_LAUNCHD_LABEL)]
        label: String,
        /// Remove the plist without calling launchctl bootout.
        #[arg(long)]
        no_unload: bool,
        /// Keep the Docker CLI context intact.
        #[arg(long)]
        keep_context: bool,
        /// Docker CLI context name to remove (unless --keep-context).
        #[arg(long, default_value = DEFAULT_CONTEXT)]
        context_name: String,
        /// Also delete <root>/run and <root>/build/systemvm (destroys persistent data disk).
        #[arg(long)]
        purge_data: bool,
    },
}

#[derive(Debug, Serialize)]
struct StatusReport {
    root: String,
    systemvm_running: bool,
    systemvm_pid: Option<u32>,
    proxy_running: bool,
    proxy_pid: Option<u32>,
    docker_socket: String,
    docker_socket_present: bool,
    docker_context: Option<String>,
    default_runtime: Option<String>,
    published_ports: usize,
    guest_health: Option<serde_json::Value>,
    warm_pool: Option<String>,
    builder: Option<String>,
}

#[derive(Debug, Serialize)]
struct DoctorCheck {
    name: &'static str,
    ok: bool,
    required: bool,
    detail: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    hint: Option<String>,
}

#[derive(Debug, Serialize)]
struct DoctorReport {
    root: String,
    passed: bool,
    checks: Vec<DoctorCheck>,
}

fn main() {
    let cli = Cli::parse();
    let root = resolve_root(cli.root);
    let code = match cli.command {
        Commands::Init { from_bundle, force } => cmd_init(&root, from_bundle.as_deref(), force),
        Commands::Start {
            cpus,
            memory_mib,
            shares,
            builder,
            no_context,
            context_name,
            default_runtime,
        } => cmd_start(
            &root,
            cpus,
            memory_mib,
            &shares,
            builder,
            no_context,
            &context_name,
            default_runtime.as_deref(),
        ),
        Commands::Stop {
            restore_context,
            context_name,
        } => cmd_stop(&root, restore_context, &context_name),
        Commands::Status { json } => cmd_status(&root, json),
        Commands::Doctor { json } => cmd_doctor(&root, json),
        Commands::Context {
            name,
            select,
            remove,
        } => cmd_context(&root, &name, select, remove),
        Commands::Install {
            plist_dir,
            log_dir,
            label,
            no_load,
        } => cmd_install(
            &root,
            plist_dir.as_deref(),
            log_dir.as_deref(),
            &label,
            no_load,
        ),
        Commands::Uninstall {
            plist_dir,
            label,
            no_unload,
            keep_context,
            context_name,
            purge_data,
        } => cmd_uninstall(
            &root,
            plist_dir.as_deref(),
            &label,
            no_unload,
            keep_context,
            &context_name,
            purge_data,
        ),
    };
    std::process::exit(code);
}

fn resolve_root(explicit: Option<PathBuf>) -> PathBuf {
    if let Some(p) = explicit {
        return p;
    }
    if let Ok(v) = env::var("VESPER_ROOT")
        && !v.trim().is_empty()
    {
        return PathBuf::from(v);
    }
    let cwd = env::current_dir().unwrap_or_else(|_| PathBuf::from("."));
    if cwd.join("docs/specs/systemvm-image.lock.yaml").is_file() {
        return cwd;
    }
    if let Ok(exe) = env::current_exe()
        && let Some(prefix) = exe.parent().and_then(|p| p.parent())
    {
        let pkgshare = prefix.join("share/vesper");
        if pkgshare
            .join("docs/specs/systemvm-image.lock.yaml")
            .is_file()
        {
            return pkgshare;
        }
    }
    cwd
}

fn find_sibling_bin(name: &str) -> Option<PathBuf> {
    let exe = env::current_exe().ok()?;
    let cand = exe.parent()?.join(name);
    cand.is_file().then_some(cand)
}

fn base_script_envs(root: &Path) -> Vec<(&'static str, String)> {
    let mut envs: Vec<(&'static str, String)> = Vec::new();
    let resolved_launcher = find_vmlauncher(root);
    if resolved_launcher.is_file() {
        envs.push((
            "VESPER_VMLAUNCHER",
            resolved_launcher.to_string_lossy().into_owned(),
        ));
    }
    if let Ok(v) = env::var("VESPER_SYSTEMVMCTL")
        && !v.trim().is_empty()
    {
        envs.push(("VESPER_SYSTEMVMCTL", v));
    } else if !root.join("Cargo.toml").is_file()
        && let Some(p) = find_sibling_bin("systemvmctl")
    {
        envs.push(("VESPER_SYSTEMVMCTL", p.to_string_lossy().into_owned()));
    }
    if let Ok(v) = env::var("VESPER_PROXY")
        && !v.trim().is_empty()
    {
        envs.push(("VESPER_PROXY", v));
    } else if !root.join("Cargo.toml").is_file()
        && let Some(p) = find_sibling_bin("vesper-proxy")
    {
        envs.push(("VESPER_PROXY", p.to_string_lossy().into_owned()));
    }
    envs
}

struct TempDirGuard(PathBuf);

impl Drop for TempDirGuard {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn validate_bare_name(name: &str, kind: &str) -> Result<String, String> {
    let trimmed = name.trim();
    if trimmed.is_empty() || trimmed.contains('/') || trimmed.contains('\\') || trimmed == ".." {
        return Err(format!("{kind} file {name:?} must be a bare file name"));
    }
    Ok(trimmed.to_string())
}

fn copy_bundle_artifacts(
    src_dir: &Path,
    img_dir: &Path,
    required: &[String],
) -> Result<(), String> {
    let same_dir = matches!(
        (fs::canonicalize(src_dir), fs::canonicalize(img_dir)),
        (Ok(a), Ok(b)) if a == b
    );
    if same_dir {
        return Ok(());
    }
    for file in required {
        let src = src_dir.join(file);
        if !src.is_file() {
            return Err(format!(
                "bundle missing required artifact {}",
                src.display()
            ));
        }
        let dst = img_dir.join(file);
        fs::copy(&src, &dst)
            .map_err(|e| format!("failed to copy {} to {}: {e}", src.display(), dst.display()))?;
    }
    let apkovl = "localhost.apkovl.tar.gz";
    let apkovl_src = src_dir.join(apkovl);
    if apkovl_src.is_file() {
        let apkovl_dst = img_dir.join(apkovl);
        fs::copy(&apkovl_src, &apkovl_dst).map_err(|e| {
            format!(
                "failed to copy {} to {}: {e}",
                apkovl_src.display(),
                apkovl_dst.display()
            )
        })?;
    }
    Ok(())
}

fn locate_extracted_bundle(stage: &Path, kernel_file: &str) -> Result<PathBuf, String> {
    if stage.join(kernel_file).is_file() {
        return Ok(stage.to_path_buf());
    }
    let mut subdirs = Vec::new();
    let entries =
        fs::read_dir(stage).map_err(|e| format!("failed to read {}: {e}", stage.display()))?;
    for entry in entries.flatten() {
        let path = entry.path();
        if path.is_dir() {
            subdirs.push(path);
        }
    }
    if subdirs.len() == 1 && subdirs[0].join(kernel_file).is_file() {
        return Ok(subdirs.remove(0));
    }
    Err(format!(
        "extracted bundle did not contain {kernel_file} at archive root or in a single top-level directory"
    ))
}

fn cmd_init(root: &Path, from_bundle: Option<&Path>, force: bool) -> i32 {
    let lock_path = root.join("docs/specs/systemvm-image.lock.yaml");
    let lock = match load_image_lock(&lock_path) {
        Ok(l) => l,
        Err(e) => {
            eprintln!("vesper init: {e}");
            return 1;
        }
    };
    let img_dir = root.join("build/systemvm");
    if !force && let Ok(manifest) = verify_image(&lock, &img_dir, true) {
        println!(
            "vesper init: already verified (image_id={})",
            manifest.image_id
        );
        return 0;
    }

    if let Some(src) = from_bundle {
        let kernel_file = match lock.artifacts.kernel.file_name() {
            Ok(f) => f.to_string(),
            Err(e) => {
                eprintln!("vesper init: {e}");
                return 1;
            }
        };
        let initrd_file = match lock.artifacts.initrd.file_name() {
            Ok(f) => f.to_string(),
            Err(e) => {
                eprintln!("vesper init: {e}");
                return 1;
            }
        };
        let mut required = vec![kernel_file.clone(), initrd_file];
        if let Some(ref bm) = lock.boot_media {
            match validate_bare_name(&bm.file, "boot_media") {
                Ok(f) => required.push(f),
                Err(e) => {
                    eprintln!("vesper init: {e}");
                    return 1;
                }
            }
        }
        if let Some(ref ov) = lock.overlay {
            match validate_bare_name(&ov.file, "overlay") {
                Ok(f) => required.push(f),
                Err(e) => {
                    eprintln!("vesper init: {e}");
                    return 1;
                }
            }
        }
        if let Err(e) = fs::create_dir_all(&img_dir) {
            eprintln!("vesper init: failed to create {}: {e}", img_dir.display());
            return 1;
        }
        let copy_res = if src.is_dir() {
            copy_bundle_artifacts(src, &img_dir, &required)
        } else if src.is_file() {
            let stage = img_dir.join(format!(".bundle-stage-{}", std::process::id()));
            let _ = fs::remove_dir_all(&stage);
            if let Err(e) = fs::create_dir_all(&stage) {
                eprintln!("vesper init: failed to create {}: {e}", stage.display());
                return 1;
            }
            let _guard = TempDirGuard(stage.clone());
            let status = Command::new("tar")
                .arg("-xf")
                .arg(src)
                .arg("-C")
                .arg(&stage)
                .stdin(Stdio::null())
                .status();
            match status {
                Ok(st) if st.success() => locate_extracted_bundle(&stage, &kernel_file)
                    .and_then(|dir| copy_bundle_artifacts(&dir, &img_dir, &required)),
                Ok(st) => Err(format!("tar exited with {st} extracting {}", src.display())),
                Err(e) => Err(format!("failed to run tar on {}: {e}", src.display())),
            }
        } else {
            Err(format!("bundle path not found: {}", src.display()))
        };
        if let Err(e) = copy_res {
            let _ = fs::remove_file(img_dir.join("image-manifest.json"));
            eprintln!("vesper init: {e}");
            return 1;
        }
        match verify_image(&lock, &img_dir, true) {
            Ok(manifest) => {
                if let Err(e) = write_manifest(img_dir.join("image-manifest.json"), &manifest) {
                    eprintln!("vesper init: {e}");
                    return 1;
                }
                println!("vesper init: ready (image_id={})", manifest.image_id);
                return 0;
            }
            Err(e) => {
                let _ = fs::remove_file(img_dir.join("image-manifest.json"));
                eprintln!("vesper init: verification failed: {e}");
                return 1;
            }
        }
    }

    let envs = base_script_envs(root);
    for script in [
        "scripts/systemvm/fetch-image.sh",
        "scripts/systemvm/fetch-packages.sh",
        "scripts/systemvm/build-overlay.sh",
    ] {
        if let Err(e) = run_script(root, script, &envs) {
            eprintln!("vesper init: {e}");
            return 1;
        }
    }
    match verify_image(&lock, &img_dir, true) {
        Ok(manifest) => {
            println!("vesper init: ready (image_id={})", manifest.image_id);
            0
        }
        Err(e) => {
            eprintln!("vesper init: verification failed: {e}");
            1
        }
    }
}

fn validate_launchd_label(label: &str) -> Result<(), String> {
    if label.is_empty()
        || label.len() > 128
        || label.starts_with('.')
        || label.contains("..")
        || !label
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b'_'))
    {
        return Err(format!(
            "invalid launchd label {label:?}: must be 1..=128 ASCII letters, digits, '.', '-', or '_', without leading '.' or '..'"
        ));
    }
    Ok(())
}

fn xml_escape(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    for ch in input.chars() {
        match ch {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&quot;"),
            '\'' => out.push_str("&apos;"),
            _ => out.push(ch),
        }
    }
    out
}

fn absolute_path(p: &Path) -> PathBuf {
    if let Ok(c) = fs::canonicalize(p) {
        return c;
    }
    if p.is_absolute() {
        p.to_path_buf()
    } else {
        env::current_dir()
            .unwrap_or_else(|_| PathBuf::from("."))
            .join(p)
    }
}

fn default_launch_agents_dir() -> Result<PathBuf, String> {
    let home = env::var("HOME").map_err(|_| "HOME is not set; pass --plist-dir".to_string())?;
    if home.trim().is_empty() {
        return Err("HOME is empty; pass --plist-dir".to_string());
    }
    Ok(PathBuf::from(home).join("Library/LaunchAgents"))
}

fn current_uid() -> Result<String, String> {
    let out = Command::new("id")
        .arg("-u")
        .stdin(Stdio::null())
        .output()
        .map_err(|e| format!("failed to run id -u: {e}"))?;
    if !out.status.success() {
        return Err(format!("id -u exited with {}", out.status));
    }
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

fn render_launchd_plist(label: &str, vesper_exe: &Path, abs_root: &Path, log_dir: &Path) -> String {
    let out_log = log_dir.join(format!("{label}.out.log"));
    let err_log = log_dir.join(format!("{label}.err.log"));
    format!(
        r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>{label}</string>
  <key>ProgramArguments</key>
  <array>
    <string>{exe}</string>
    <string>start</string>
    <string>--no-context</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>VESPER_ROOT</key>
    <string>{root}</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ProcessType</key>
  <string>Interactive</string>
  <key>StandardOutPath</key>
  <string>{out_log}</string>
  <key>StandardErrorPath</key>
  <string>{err_log}</string>
</dict>
</plist>
"#,
        label = xml_escape(label),
        exe = xml_escape(&vesper_exe.to_string_lossy()),
        root = xml_escape(&abs_root.to_string_lossy()),
        out_log = xml_escape(&out_log.to_string_lossy()),
        err_log = xml_escape(&err_log.to_string_lossy()),
    )
}

fn cmd_install(
    root: &Path,
    plist_dir: Option<&Path>,
    log_dir: Option<&Path>,
    label: &str,
    no_load: bool,
) -> i32 {
    if let Err(e) = validate_launchd_label(label) {
        eprintln!("vesper install: {e}");
        return 2;
    }
    let abs_root = absolute_path(root);
    let agents_dir = match plist_dir {
        Some(p) => absolute_path(p),
        None => match default_launch_agents_dir() {
            Ok(p) => p,
            Err(e) => {
                eprintln!("vesper install: {e}");
                return 1;
            }
        },
    };
    let logs = match log_dir {
        Some(p) => absolute_path(p),
        None => abs_root.join("run/launchd"),
    };
    if let Err(e) = fs::create_dir_all(&agents_dir) {
        eprintln!(
            "vesper install: failed to create {}: {e}",
            agents_dir.display()
        );
        return 1;
    }
    if let Err(e) = fs::create_dir_all(&logs) {
        eprintln!("vesper install: failed to create {}: {e}", logs.display());
        return 1;
    }
    let vesper_exe = match env::current_exe() {
        Ok(p) => fs::canonicalize(&p).unwrap_or(p),
        Err(e) => {
            eprintln!("vesper install: failed to locate vesper executable: {e}");
            return 1;
        }
    };
    let plist_path = agents_dir.join(format!("{label}.plist"));
    let body = render_launchd_plist(label, &vesper_exe, &abs_root, &logs);
    if let Err(e) = fs::write(&plist_path, body) {
        eprintln!(
            "vesper install: failed to write {}: {e}",
            plist_path.display()
        );
        return 1;
    }
    let plutil = Path::new("/usr/bin/plutil");
    if plutil.is_file() {
        let out = Command::new(plutil)
            .args(["-lint", &plist_path.to_string_lossy()])
            .stdin(Stdio::null())
            .output();
        match out {
            Ok(o) if o.status.success() => {}
            Ok(o) => {
                eprintln!(
                    "vesper install: plutil -lint failed: {}{}",
                    String::from_utf8_lossy(&o.stdout),
                    String::from_utf8_lossy(&o.stderr)
                );
                return 1;
            }
            Err(e) => {
                eprintln!("vesper install: failed to run plutil -lint: {e}");
                return 1;
            }
        }
    }
    if !no_load {
        let uid = match current_uid() {
            Ok(u) => u,
            Err(e) => {
                eprintln!("vesper install: {e}");
                return 1;
            }
        };
        let domain = format!("gui/{uid}");
        let service = format!("{domain}/{label}");
        let _ = Command::new("launchctl")
            .args(["bootout", &service])
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status();
        match Command::new("launchctl")
            .args(["bootstrap", &domain, &plist_path.to_string_lossy()])
            .stdin(Stdio::null())
            .output()
        {
            Ok(o) if o.status.success() => {
                println!("vesper install: wrote {} (loaded)", plist_path.display());
            }
            Ok(o) => {
                eprintln!(
                    "vesper install: launchctl bootstrap failed: {}",
                    String::from_utf8_lossy(&o.stderr).trim()
                );
                return 1;
            }
            Err(e) => {
                eprintln!("vesper install: failed to run launchctl: {e}");
                return 1;
            }
        }
    } else {
        println!(
            "vesper install: wrote {} (not loaded)",
            plist_path.display()
        );
    }
    0
}

fn remove_docker_context_if_exists(name: &str) -> Result<bool, String> {
    let exists = Command::new("docker")
        .args(["context", "inspect", name])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status()
        .map(|s| s.success())
        .unwrap_or(false);
    if !exists {
        return Ok(false);
    }
    if current_docker_context().as_deref() == Some(name) {
        let _ = Command::new("docker")
            .args(["context", "use", "default"])
            .stdin(Stdio::null())
            .status();
    }
    let out = Command::new("docker")
        .args(["context", "rm", "-f", name])
        .stdin(Stdio::null())
        .output()
        .map_err(|e| format!("docker context rm failed: {e}"))?;
    if !out.status.success() {
        return Err(format!(
            "docker context rm {name} failed: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        ));
    }
    Ok(true)
}

fn cmd_uninstall(
    root: &Path,
    plist_dir: Option<&Path>,
    label: &str,
    no_unload: bool,
    keep_context: bool,
    context_name: &str,
    purge_data: bool,
) -> i32 {
    if let Err(e) = validate_launchd_label(label) {
        eprintln!("vesper uninstall: {e}");
        return 2;
    }
    let mut rc = 0;
    let mut actions = Vec::new();
    if !no_unload && let Ok(uid) = current_uid() {
        let service = format!("gui/{uid}/{label}");
        let _ = Command::new("launchctl")
            .args(["bootout", &service])
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status();
        actions.push("unloaded");
    }
    let agents_dir = match plist_dir {
        Some(p) => Some(absolute_path(p)),
        None => default_launch_agents_dir().ok(),
    };
    if let Some(dir) = agents_dir {
        let plist_path = dir.join(format!("{label}.plist"));
        if plist_path.is_file() {
            if let Err(e) = fs::remove_file(&plist_path) {
                eprintln!(
                    "vesper uninstall: failed to remove {}: {e}",
                    plist_path.display()
                );
                rc = 1;
            } else {
                actions.push("plist removed");
            }
        }
    }
    let has_pid = root.join("run/vesper/vesper-proxy.pid").exists()
        || root.join("run/systemvm/vmlauncher.pid").exists();
    if has_pid
        && root.join("scripts/systemvm/docker-down.sh").is_file()
        && root.join("scripts/systemvm/down.sh").is_file()
    {
        if cmd_stop(root, !keep_context, context_name) != 0 {
            rc = 1;
        } else {
            actions.push("stopped");
        }
    }
    if !keep_context {
        match remove_docker_context_if_exists(context_name) {
            Ok(true) => actions.push("context removed"),
            Ok(false) => {}
            Err(e) => {
                eprintln!("vesper uninstall: {e}");
                rc = 1;
            }
        }
    }
    if purge_data {
        for rel in ["run", "build/systemvm"] {
            let p = root.join(rel);
            if p.exists() {
                if let Err(e) = fs::remove_dir_all(&p) {
                    eprintln!("vesper uninstall: failed to remove {}: {e}", p.display());
                    rc = 1;
                } else {
                    actions.push(if rel == "run" {
                        "run purged"
                    } else {
                        "image purged"
                    });
                }
            }
        }
    }
    if actions.is_empty() {
        println!("vesper uninstall: nothing to remove");
    } else {
        println!("vesper uninstall: {}", actions.join(", "));
    }
    rc
}

fn docker_socket_path(root: &Path) -> PathBuf {
    if let Ok(v) = env::var("DOCKER_SOCKET")
        && !v.trim().is_empty()
    {
        return PathBuf::from(v);
    }
    root.join("run/vesper/docker.sock")
}

fn read_pid(path: &Path) -> Option<u32> {
    let text = fs::read_to_string(path).ok()?;
    text.trim().parse::<u32>().ok()
}

fn pid_alive(pid: u32) -> bool {
    Command::new("kill")
        .args(["-0", &pid.to_string()])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status()
        .map(|s| s.success())
        .unwrap_or(false)
}

fn run_script(root: &Path, rel: &str, envs: &[(&str, String)]) -> Result<(), String> {
    let script = root.join(rel);
    if !script.is_file() {
        return Err(format!("script not found: {}", script.display()));
    }
    let mut cmd = Command::new("bash");
    cmd.arg(&script).current_dir(root).stdin(Stdio::null());
    for (k, v) in envs {
        cmd.env(k, v);
    }
    let st = cmd
        .status()
        .map_err(|e| format!("failed to run {}: {e}", script.display()))?;
    if !st.success() {
        return Err(format!("{} exited with {st}", script.display()));
    }
    Ok(())
}

fn configure_docker_context(name: &str, socket: &Path, select: bool) -> Result<String, String> {
    let host = format!("host=unix://{}", socket.display());
    let exists = Command::new("docker")
        .args(["context", "inspect", name])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status()
        .map(|s| s.success())
        .unwrap_or(false);
    let action = if exists { "update" } else { "create" };
    let mut args = vec!["context", action, name, "--docker", &host];
    if action == "create" {
        args.push("--description");
        args.push("Vesper microVM Docker runtime");
    }
    let out = Command::new("docker")
        .args(&args)
        .stdin(Stdio::null())
        .output()
        .map_err(|e| format!("docker context {action} failed: {e}"))?;
    if !out.status.success() {
        return Err(format!(
            "docker context {action} {name} failed: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        ));
    }
    if select {
        let use_out = Command::new("docker")
            .args(["context", "use", name])
            .stdin(Stdio::null())
            .output()
            .map_err(|e| format!("docker context use failed: {e}"))?;
        if !use_out.status.success() {
            return Err(format!(
                "docker context use {name} failed: {}",
                String::from_utf8_lossy(&use_out.stderr).trim()
            ));
        }
    }
    Ok(format!(
        "docker context {name} -> unix://{}{}",
        socket.display(),
        if select { " (active)" } else { "" }
    ))
}

fn current_docker_context() -> Option<String> {
    let out = Command::new("docker")
        .args(["context", "show"])
        .stdin(Stdio::null())
        .output()
        .ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
    (!s.is_empty()).then_some(s)
}

#[allow(clippy::too_many_arguments)]
fn cmd_start(
    root: &Path,
    cpus: Option<u32>,
    memory_mib: Option<u64>,
    shares: &[String],
    builder: bool,
    no_context: bool,
    context_name: &str,
    default_runtime: Option<&str>,
) -> i32 {
    let mut envs = base_script_envs(root);
    if let Some(c) = cpus {
        envs.push(("VESPER_SYSTEMVM_CPUS", c.to_string()));
    }
    if let Some(m) = memory_mib {
        envs.push(("VESPER_SYSTEMVM_MEMORY_MIB", m.to_string()));
    }
    if !shares.is_empty() {
        for s in shares {
            if s.split_whitespace().count() != 1 {
                eprintln!(
                    "vesper start: --share spec {:?} cannot be empty or contain whitespace (VESPER_SHARES is space-separated)",
                    s
                );
                return 2;
            }
        }
        envs.push(("VESPER_SHARES", shares.join(" ")));
    }
    if let Some(rt) = default_runtime {
        envs.push(("VESPER_DEFAULT_RUNTIME", rt.to_string()));
    } else if let Ok(rt) = env::var("VESPER_DEFAULT_RUNTIME")
        && !rt.is_empty()
    {
        envs.push(("VESPER_DEFAULT_RUNTIME", rt));
    }

    if let Err(e) = run_script(root, "scripts/systemvm/generate-launch-config.sh", &envs) {
        eprintln!("vesper start: {e}");
        return 1;
    }
    if let Err(e) = run_script(root, "scripts/systemvm/up.sh", &envs) {
        eprintln!("vesper start: {e}");
        return 1;
    }
    if let Err(e) = run_script(root, "scripts/systemvm/docker-up.sh", &envs) {
        eprintln!("vesper start: {e}");
        return 1;
    }

    let socket = docker_socket_path(root);
    if !no_context {
        match configure_docker_context(context_name, &socket, true) {
            Ok(msg) => println!("vesper start: {msg}"),
            Err(e) => eprintln!("vesper start: warning: {e}"),
        }
    }
    if builder && let Err(e) = run_script(root, "scripts/systemvm/builder-up.sh", &envs) {
        eprintln!("vesper start: builder failed: {e}");
        return 1;
    }
    println!("vesper start: ready (socket {})", socket.display());
    0
}

fn cmd_stop(root: &Path, restore_context: bool, context_name: &str) -> i32 {
    let mut rc = 0;
    let envs = base_script_envs(root);
    if let Err(e) = run_script(root, "scripts/systemvm/docker-down.sh", &envs) {
        eprintln!("vesper stop: {e}");
        rc = 1;
    }
    if let Err(e) = run_script(root, "scripts/systemvm/down.sh", &envs) {
        eprintln!("vesper stop: {e}");
        rc = 1;
    }
    if restore_context && current_docker_context().as_deref() == Some(context_name) {
        let _ = Command::new("docker")
            .args(["context", "use", "default"])
            .stdin(Stdio::null())
            .status();
    }
    if rc == 0 {
        println!("vesper stop: stopped");
    }
    rc
}

fn cmd_context(root: &Path, name: &str, select: bool, remove: bool) -> i32 {
    if remove {
        if current_docker_context().as_deref() == Some(name) {
            let _ = Command::new("docker")
                .args(["context", "use", "default"])
                .stdin(Stdio::null())
                .status();
        }
        match Command::new("docker")
            .args(["context", "rm", "-f", name])
            .stdin(Stdio::null())
            .output()
        {
            Ok(out) if out.status.success() => {
                println!("vesper context: removed {name}");
                return 0;
            }
            Ok(out) => {
                eprintln!(
                    "vesper context: remove {name} failed: {}",
                    String::from_utf8_lossy(&out.stderr).trim()
                );
                return 1;
            }
            Err(e) => {
                eprintln!("vesper context: {e}");
                return 1;
            }
        }
    }
    let socket = docker_socket_path(root);
    match configure_docker_context(name, &socket, select) {
        Ok(msg) => {
            println!("vesper context: {msg}");
            0
        }
        Err(e) => {
            eprintln!("vesper context: {e}");
            1
        }
    }
}

fn load_control_endpoint(root: &Path) -> Option<ControlEndpoint> {
    let cfg_path = root.join("build/systemvm/launch-config.json");
    let raw = fs::read_to_string(&cfg_path).ok()?;
    let val: serde_json::Value = serde_json::from_str(&raw).ok()?;
    let bridge = val.get("vsock_bridge_path")?.as_str()?;
    let bridge_path = if Path::new(bridge).is_absolute() {
        PathBuf::from(bridge)
    } else {
        root.join(bridge)
    };
    let port = val
        .get("agent_port")
        .and_then(|v| v.as_u64())
        .unwrap_or(1024) as u32;
    Some(ControlEndpoint::new(bridge_path, port))
}

fn query_guest(root: &Path) -> (Option<serde_json::Value>, Option<String>) {
    let Some(ep) = load_control_endpoint(root) else {
        return (None, None);
    };
    if !ep.bridge_path.exists() {
        return (None, None);
    }
    let Ok(mut session) = connect(&ep) else {
        return (None, None);
    };
    let health = session.health().ok();
    let warm = session
        .microvm(&["warm-pool", "status"])
        .ok()
        .and_then(|(_, lines)| lines.into_iter().next());
    (health, warm)
}

fn count_published_ports(root: &Path) -> usize {
    let path = root.join("run/vesper/ports.json");
    let Ok(raw) = fs::read_to_string(path) else {
        return 0;
    };
    let Ok(v) = serde_json::from_str::<serde_json::Value>(&raw) else {
        return 0;
    };
    v.get("mappings")
        .and_then(|p| p.as_array())
        .map(|a| {
            a.iter()
                .filter(|m| {
                    m.get("state")
                        .and_then(|s| s.as_str())
                        .is_none_or(|s| s == "listening")
                })
                .count()
        })
        .unwrap_or(0)
}

fn query_builder_status(root: &Path, socket: &Path) -> Option<String> {
    if !socket.exists() {
        return None;
    }
    let script = root.join("scripts/systemvm/builder-up.sh");
    if !script.is_file() {
        return None;
    }
    let out = Command::new("bash")
        .arg(&script)
        .arg("--status")
        .env("DOCKER_SOCKET", socket)
        .stdin(Stdio::null())
        .output()
        .ok()?;
    let line = String::from_utf8_lossy(&out.stdout).trim().to_string();
    (!line.is_empty()).then_some(line)
}

fn query_docker_default_runtime(socket: &Path) -> Option<String> {
    if !socket.exists() {
        return None;
    }
    let out = Command::new("docker")
        .args(["info", "--format", "{{.DefaultRuntime}}"])
        .env("DOCKER_HOST", format!("unix://{}", socket.display()))
        .stdin(Stdio::null())
        .output()
        .ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
    (!s.is_empty()).then_some(s)
}

fn gather_status(root: &Path) -> StatusReport {
    let vm_pid = read_pid(&root.join("run/systemvm/vmlauncher.pid")).filter(|&p| pid_alive(p));
    let proxy_pid = read_pid(&root.join("run/vesper/vesper-proxy.pid")).filter(|&p| pid_alive(p));
    let socket = docker_socket_path(root);
    let socket_present = socket.exists();
    let (guest_health, warm_pool) = query_guest(root);
    let default_runtime = query_docker_default_runtime(&socket);
    let builder = query_builder_status(root, &socket);
    StatusReport {
        root: root.display().to_string(),
        systemvm_running: vm_pid.is_some(),
        systemvm_pid: vm_pid,
        proxy_running: proxy_pid.is_some(),
        proxy_pid,
        docker_socket: socket.display().to_string(),
        docker_socket_present: socket_present,
        docker_context: current_docker_context(),
        default_runtime,
        published_ports: count_published_ports(root),
        guest_health,
        warm_pool,
        builder,
    }
}

fn cmd_status(root: &Path, json: bool) -> i32 {
    let st = gather_status(root);
    if json {
        println!(
            "{}",
            serde_json::to_string_pretty(&st).unwrap_or_else(|_| "{}".to_string())
        );
    } else {
        println!(
            "systemvm:  {} (pid {})",
            if st.systemvm_running {
                "running"
            } else {
                "stopped"
            },
            st.systemvm_pid
                .map(|p| p.to_string())
                .unwrap_or_else(|| "-".to_string())
        );
        println!(
            "proxy:     {} (pid {}, socket {}, present={})",
            if st.proxy_running {
                "running"
            } else {
                "stopped"
            },
            st.proxy_pid
                .map(|p| p.to_string())
                .unwrap_or_else(|| "-".to_string()),
            st.docker_socket,
            st.docker_socket_present
        );
        println!(
            "context:   {}",
            st.docker_context.as_deref().unwrap_or("unknown")
        );
        if let Some(ref rt) = st.default_runtime {
            println!("runtime:   {rt} (default)");
        }
        println!("ports:     {} published", st.published_ports);
        if let Some(ref wp) = st.warm_pool {
            println!("warm-pool: {wp}");
        }
        if let Some(ref b) = st.builder {
            println!("builder:   {b}");
        }
        if let Some(ref h) = st.guest_health {
            let docker_ok = h
                .get("docker_ok")
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            let containerd_ok = h
                .get("containerd_ok")
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            let kvm = h.get("kvm").and_then(|v| v.as_bool()).unwrap_or(false);
            let dns = h.get("dns").and_then(|v| v.as_str()).unwrap_or("unknown");
            println!(
                "guest:     docker_ok={docker_ok} containerd_ok={containerd_ok} kvm={kvm} dns={dns}"
            );
        }
    }
    if st.systemvm_running && st.docker_socket_present {
        0
    } else {
        1
    }
}

fn check_command(bin: &str, args: &[&str]) -> Result<String, String> {
    let out = Command::new(bin)
        .args(args)
        .stdin(Stdio::null())
        .output()
        .map_err(|e| format!("{bin}: {e}"))?;
    if !out.status.success() {
        return Err(format!(
            "{bin} exited with {}: {}",
            out.status,
            String::from_utf8_lossy(&out.stderr).trim()
        ));
    }
    Ok(String::from_utf8_lossy(&out.stdout)
        .lines()
        .next()
        .unwrap_or("ok")
        .trim()
        .to_string())
}

fn find_vmlauncher(root: &Path) -> PathBuf {
    if let Ok(explicit) = env::var("VESPER_VMLAUNCHER")
        && !explicit.trim().is_empty()
    {
        return PathBuf::from(explicit);
    }
    let repo_launcher = root.join("build/vmlauncher/vesper-vmlauncher");
    if repo_launcher.is_file() {
        return repo_launcher;
    }
    if let Ok(exe) = env::current_exe()
        && let Some(prefix) = exe.parent().and_then(|p| p.parent())
    {
        let libexec = prefix.join("libexec/vesper-vmlauncher");
        if libexec.is_file() {
            return libexec;
        }
    }
    repo_launcher
}

fn cmd_doctor(root: &Path, json: bool) -> i32 {
    let mut checks: Vec<DoctorCheck> = Vec::new();

    // 1. Host OS / arch
    let is_mac_arm64 = env::consts::OS == "macos" && env::consts::ARCH == "aarch64";
    checks.push(DoctorCheck {
        name: "host_platform",
        ok: is_mac_arm64,
        required: true,
        detail: format!("{}/{}", env::consts::OS, env::consts::ARCH),
        hint: (!is_mac_arm64).then(|| {
            "Vesper Backend A requires macOS on Apple silicon (M3+ with nested virtualization)"
                .to_string()
        }),
    });

    // 2. Launcher binary and nested virtualization capability
    let launcher = find_vmlauncher(root);
    if launcher.is_file() {
        match Command::new(&launcher)
            .arg("--host-capabilities")
            .stdin(Stdio::null())
            .output()
        {
            Ok(out) if out.status.success() => {
                let raw = String::from_utf8_lossy(&out.stdout);
                let parsed = serde_json::from_str::<serde_json::Value>(&raw).ok();
                let nested = parsed
                    .as_ref()
                    .and_then(|v| v.get("nested_virtualization_supported")?.as_bool())
                    .unwrap_or(false);
                let chip = parsed
                    .as_ref()
                    .and_then(|v| v.get("chip")?.as_str())
                    .unwrap_or("unknown");
                let macos = parsed
                    .as_ref()
                    .and_then(|v| v.get("macos")?.as_str())
                    .unwrap_or("unknown");
                checks.push(DoctorCheck {
                    name: "launcher_nested_virt",
                    ok: nested,
                    required: true,
                    detail: format!(
                        "{}: nested_virtualization_supported={nested} (chip={chip}, macOS={macos})",
                        launcher.display()
                    ),
                    hint: (!nested).then(|| {
                        "Nested virtualization requires Apple M3+ and macOS 15+".to_string()
                    }),
                });
            }
            Ok(out) => checks.push(DoctorCheck {
                name: "launcher_nested_virt",
                ok: false,
                required: true,
                detail: format!(
                    "vesper-vmlauncher --host-capabilities failed: {}",
                    String::from_utf8_lossy(&out.stderr).trim()
                ),
                hint: Some("Run `make vmlauncher-build`".to_string()),
            }),
            Err(e) => checks.push(DoctorCheck {
                name: "launcher_nested_virt",
                ok: false,
                required: true,
                detail: format!("failed to run {}: {e}", launcher.display()),
                hint: Some("Run `make vmlauncher-build`".to_string()),
            }),
        }
    } else {
        checks.push(DoctorCheck {
            name: "launcher_nested_virt",
            ok: false,
            required: true,
            detail: format!("missing {}", launcher.display()),
            hint: Some("Run `make vmlauncher-build`".to_string()),
        });
    }

    // 3. System VM image lock verification
    let lock_path = root.join("docs/specs/systemvm-image.lock.yaml");
    let img_dir = root.join("build/systemvm");
    match load_image_lock(&lock_path).and_then(|lock| {
        verify_image(&lock, &img_dir, true).map(|m| (lock.distribution, lock.release, m.image_id))
    }) {
        Ok((distro, version, image_id)) => checks.push(DoctorCheck {
            name: "systemvm_image",
            ok: true,
            required: true,
            detail: format!("verified {distro} {version} (image_id={image_id})"),
            hint: None,
        }),
        Err(e) => checks.push(DoctorCheck {
            name: "systemvm_image",
            ok: false,
            required: true,
            detail: e,
            hint: Some(
                "Run `vesper init` (or `make systemvm-prepare` in a source checkout)".to_string(),
            ),
        }),
    }

    // 4. Entitlements files present
    let ent_files = [
        "packaging/macos/vesperd.entitlements",
        "packaging/macos/vesper-proxy.entitlements",
        "packaging/macos/vesper-vmlauncher.entitlements",
    ];
    let missing_ent: Vec<&str> = ent_files
        .iter()
        .copied()
        .filter(|rel| !root.join(rel).is_file())
        .collect();
    checks.push(DoctorCheck {
        name: "entitlements",
        ok: missing_ent.is_empty(),
        required: true,
        detail: if missing_ent.is_empty() {
            "all 3 macOS entitlement plists present".to_string()
        } else {
            format!("missing: {}", missing_ent.join(", "))
        },
        hint: (!missing_ent.is_empty()).then(|| {
            "Verify packaging/macos/*.entitlements and run `make validate-entitlements`".to_string()
        }),
    });

    // 5. Docker CLI + plugins
    for (name, bin, args, hint) in [
        (
            "docker_cli",
            "docker",
            &["--version"][..],
            "Install the Docker CLI (`brew install docker`)",
        ),
        (
            "docker_compose",
            "docker",
            &["compose", "version"][..],
            "Install Docker Compose (`brew install docker-compose`)",
        ),
        (
            "docker_buildx",
            "docker",
            &["buildx", "version"][..],
            "Install Docker Buildx (`brew install docker-buildx`)",
        ),
    ] {
        match check_command(bin, args) {
            Ok(ver) => checks.push(DoctorCheck {
                name,
                ok: true,
                required: false,
                detail: ver,
                hint: None,
            }),
            Err(err) => checks.push(DoctorCheck {
                name,
                ok: false,
                required: false,
                detail: err,
                hint: Some(hint.to_string()),
            }),
        }
    }

    // 6. Live runtime status (informational when stopped, verified when running)
    let st = gather_status(root);
    let data_img = root.join("run/systemvm/data.img");
    checks.push(DoctorCheck {
        name: "data_disk",
        ok: data_img.is_file(),
        required: false,
        detail: if let Ok(meta) = fs::metadata(&data_img) {
            format!(
                "{} (logical {} MiB)",
                data_img.display(),
                meta.len() / (1024 * 1024)
            )
        } else {
            format!("not yet created at {}", data_img.display())
        },
        hint: (!data_img.is_file())
            .then(|| "Created automatically on first `vesper start`".to_string()),
    });

    let guest_ok = st
        .guest_health
        .as_ref()
        .map(|h| {
            h.get("docker_ok")
                .and_then(|v| v.as_bool())
                .unwrap_or(false)
                && h.get("containerd_ok")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false)
                && h.get("kvm").and_then(|v| v.as_bool()).unwrap_or(false)
        })
        .unwrap_or(false);
    checks.push(DoctorCheck {
        name: "runtime_health",
        ok: st.systemvm_running && st.docker_socket_present && guest_ok,
        required: false,
        detail: if st.systemvm_running {
            format!(
                "systemvm pid={}, docker_socket={}, guest_ok={guest_ok}, default_runtime={}, warm_pool={}",
                st.systemvm_pid
                    .map(|p| p.to_string())
                    .unwrap_or_else(|| "-".to_string()),
                st.docker_socket_present,
                st.default_runtime.as_deref().unwrap_or("unknown"),
                st.warm_pool.as_deref().unwrap_or("unknown")
            )
        } else {
            "System VM is stopped".to_string()
        },
        hint: (!st.systemvm_running || !guest_ok).then(|| "Run `vesper start`".to_string()),
    });

    let passed = checks.iter().all(|c| !c.required || c.ok);
    let report = DoctorReport {
        root: root.display().to_string(),
        passed,
        checks,
    };
    if json {
        println!(
            "{}",
            serde_json::to_string_pretty(&report).unwrap_or_else(|_| "{}".to_string())
        );
    } else {
        for c in &report.checks {
            let tag = if c.ok {
                "ok  "
            } else if c.required {
                "FAIL"
            } else {
                "WARN"
            };
            println!("{tag} {:22} {}", c.name, c.detail);
            if let Some(ref h) = c.hint
                && !c.ok
            {
                println!("     hint: {h}");
            }
        }
        println!(
            "vesper doctor: {}",
            if report.passed { "passed" } else { "failed" }
        );
    }
    if passed { 0 } else { 1 }
}
