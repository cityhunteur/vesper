---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: how-to
audience: users
---

# Install Vesper

Vesper is pre-release software. The verified installation path is building from a local Git checkout.

## Host requirements

| Requirement | Minimum | Notes |
|---|---|---|
| Hardware | Apple Silicon M3 or later | Required for Backend A nested virtualisation (`/dev/kvm` inside the System VM) |
| Operating system | macOS 15 (Sequoia) or later | Required by Virtualization.framework nested virtualisation |
| Rust toolchain | Pinned in `rust-toolchain.toml` | Installed automatically by `rustup` |
| Go toolchain | Go 1.27.2 or later (`shim/go.mod`) | Used to cross-build the ten Linux arm64 Go binaries under `shim/` |
| Swift and codesign | Xcode Command Line Tools | Builds and ad-hoc signs `vesper-vmlauncher` |
| Python | Python 3.11 or later | Runs overlay packing and harness verification scripts |
| Archive extractor | `bsdtar` (`libarchive`) | Extracts kernel and initramfs from the pinned Alpine ISO |
| Docker CLI | `docker` (and optionally `docker compose`, `docker buildx`) | Talks to `run/vesper/docker.sock` via the `vesper` context |

M1 and M2 Macs cannot boot Firecracker microVMs because they lack hardware nested virtualisation. You can still build the Rust crate, run the in-memory `vesperd --backend model` server, and run `cargo test` on M1, M2, or Linux hosts.

## Build from source

Clone the repository and build all seven Rust binaries plus the System VM artefacts:

```sh
git clone https://github.com/cityhunteur/vesper.git
cd vesper
make build
make systemvm-prepare
```

Optionally add `target/debug` (or `target/release` after `cargo build --release --bins`) to your `PATH` so you can invoke `vesper` and `vesperd` without `cargo run --bin`.

Verify your installation:

```sh
cargo run --bin vesper -- doctor
make validate-entitlements
```

## Pre-release packaging templates (not yet runnable standalone)

The repository contains two pre-release packaging templates that are not yet wired for a standalone clean install (`TD-121`):

- `packaging/homebrew/vesper.rb` is a HEAD-only Homebrew formula template. `src/bin/vesper.rs` and `scripts/systemvm/up.sh` now honour `VESPER_VMLAUNCHER` and fallback paths (`D-139`), but full standalone Homebrew asset/overlay bootstrap remains open (`TD-121`).
- `packaging/macos/com.vesper.systemvm.plist`, the `service` block in `packaging/homebrew/vesper.rb`, and the sample plist in [Nightly evidence](../operate/nightly-evidence.md) are `launchd` templates, not a signed packaged installer (`TD-046`).

Do not rely on `brew install --HEAD` to boot a clean System VM until `TD-121` is resolved. For signing and entitlements details, see [macOS packaging](../operate/macos-packaging.md).
