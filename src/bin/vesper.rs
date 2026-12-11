//! User-facing lifecycle CLI for Vesper on macOS (TD-046): `start`, `stop`, `status`, `doctor`, and `context`.
//! Orchestrates the System VM, `vesper-proxy`, Docker context, and optional BuildKit builder microVM without
//! adding any listening socket or entitlement.

use clap::{Parser, Subcommand};
use serde::Serialize;
use std::env;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use vesper::control::{ControlEndpoint, connect};
use vesper::systemvm::{load_image_lock, verify_image};

const DEFAULT_CONTEXT: &str = "vesper";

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
    env::current_dir().unwrap_or_else(|_| PathBuf::from("."))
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
    let mut envs: Vec<(&str, String)> = Vec::new();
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
    let resolved_launcher = find_vmlauncher(root);
    if resolved_launcher.is_file() {
        envs.push((
            "VESPER_VMLAUNCHER",
            resolved_launcher.to_string_lossy().into_owned(),
        ));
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
    if let Err(e) = run_script(root, "scripts/systemvm/docker-down.sh", &[]) {
        eprintln!("vesper stop: {e}");
        rc = 1;
    }
    if let Err(e) = run_script(root, "scripts/systemvm/down.sh", &[]) {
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
            hint: Some("Run `make systemvm-prepare`".to_string()),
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
