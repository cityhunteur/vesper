---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: reference
audience: security-reviewers
---

# Entitlements and sandbox

Reference for macOS entitlement plists and deny-by-default Seatbelt profiles applied by Vesper's host processes (`ADR 0012`).

## Entitlements

- Plists: `packaging/macos/vesperd.entitlements` and `packaging/macos/vesper-proxy.entitlements` (no key: the App
  Sandbox stops an unbundled binary at start, and `vesperd` does not call Virtualization.framework, ADR 0012) and `packaging/macos/vesper-vmlauncher.entitlements`
  (`com.apple.security.virtualization`). `make validate-entitlements` lints them with `plutil` where present, then
  checks that each holds exactly its approved keys, on every host (TD-010). CI runs it in `rust-tests.yml` and on
  macOS in `systemvm-image.yml`.
- `vesperd --entitlements-file <plist>` and `vesper-proxy --entitlements-file <plist>` only read the file before
  they start (`src/platform.rs`, TD-017); neither binary needs a key.

## Seatbelt profiles (ADR 0012)

- `vesper-proxy` applies a deny-by-default seatbelt profile to itself with `sandbox_init` before any thread starts
  (`src/sandbox.rs`): it may use its socket's directory, its socket, the bridge socket, the ports status file and,
  with `--publish-ports`, loopback ports inbound and UDP replies to loopback. It refuses to start if the profile
  cannot be applied (for example under a parent that is already sandboxed) or if its self-check (listing the user's
  home directory from `getpwuid_r`, or per-user temporary directory from `confstr`, not `$HOME`/`$TMPDIR`)
  succeeds. `--no-sandbox` runs without it for diagnosis and warns on every start. `cargo test --test proxy_sandbox`
  (macOS) shows six refusals: reading `~/.ssh`, writing in `$HOME`, starting `/bin/sh`, binding `0.0.0.0`, connecting
  to a loopback TCP port and to a Unix socket it does not name, each of which works with `--no-sandbox`.
- The limit is not narrow: through the Docker socket and the bridge, an attacker in the proxy still reaches every
  share and the System VM (TD-089). The profile's base, `system.sb`, also allows Mach lookups of XPC services,
  writes to `/dev/null` and `/dev/fd`, and logging; that base is accepted as it is.
- A file rule resolves the file's directory, not the file, so a symlink at the socket path cannot choose what is
  granted; a socket directory that is a symlink is refused, and a directory that would cover `$HOME` is refused with
  that reason. A `tcp://` upstream must be loopback. Missing directories are made, mode 0700, before the profile.
- `vesperd` does the same on both backends (slice 2): it may read the files it names, take `<socket>.lock`, listen
  on its socket, connect to the bridge socket and, on the model backend, read and write under its `--host-root`
  directories (default: the working directory and the per-user temporary directory macOS assigns (`confstr`, not `$TMPDIR`), so no environment value widens the profile;
  CE-0013). A root that covers a home directory, the user database's or `HOME`'s, is refused. A request for a host path outside them gets
  Firecracker's error envelope for a path it cannot open. It may start no process and use no network.
  `cargo test --test vesperd_sandbox` (macOS) shows seven refusals on each backend, including a file outside the
  host roots, and tests show a false `HOME` or `TMPDIR` does not widen the profile. The self-check's canary is the home
  directory from the user database (`getpwuid_r`). As for the proxy, a socket directory that is a symlink is refused.
- `vesper-vmlauncher` does the same (slice 3, `launcher/Sources/vesper-vmlauncher/Sandbox.swift`), from its decoded
  launch config, before the VM is built: it decodes `launch-config.json` first and then applies a profile that does not
  grant read access to `launch-config.json` itself; the profile allows reading kernel, initrd and boot media, reading
  and writing the rootfs, data disk and console log, listening on the bridge socket, and using the shares (read-only
  ones read only).
  Three rules beyond files and sockets each have a failed boot as evidence (`scripts/macos/sandbox-spike/launcher.sh`):
  issuing App Sandbox file extensions for those paths (read-write only where the launcher may write) and the
  "Fuse" extension (`generic-issue-extension`, not narrowed by class: its class name is not known) to
  Virtualization.framework's VM process, and looking up `com.apple.FSEvents` when a share is watched. The
  VM runs in that XPC process, which launchd starts outside the profile. `--host-capabilities`, `--print-config`
  and `--watch-dry-run` need no VM and exit before the profile, so they run without one.
  `scripts/macos/launcher-sandbox-probe.sh` (macOS CI) shows seven refusals, that a new console log, the bridge and
  the VM's files work under the profile, and that share paths with SBPL metacharacters, plain or joined to
  combining marks, do not widen it (the launcher escapes by Unicode scalar, as `src/sandbox.rs` does). A share of the home directory moves the self-check to the per-user
  temporary directory; a share of `/` is refused.
- `make sign`, `make dev-up`, `make docker-up` and the `vesperd` suite targets sign `vesperd` and the proxy ad hoc
  with the hardened runtime; `make vmlauncher-build` signs the launcher the same way, with its plist.

