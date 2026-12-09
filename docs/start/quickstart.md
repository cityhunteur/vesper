---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: tutorial
audience: users
---

# Quickstart

This tutorial takes you from a fresh source checkout on Apple Silicon (M3 or later, macOS 15 or later) to running a Docker container inside a Firecracker microVM and checking the Firecracker control plane.

## Prerequisites

Confirm you have the source build prerequisites listed in [Install](install.md): Rust (pinned by `rust-toolchain.toml`), Go 1.24 or later, Python 3.11 or later, Xcode Command Line Tools (Swift and `codesign`), `bsdtar`, and the Docker CLI (`docker`).

Verify host capability before building:

```sh
cargo run --bin vesper -- doctor
```

`vesper doctor` checks the macOS version, Apple Silicon nested virtualisation support, toolchains, and entitlements.

## Step 1: Prepare the System VM and binaries

Build the Rust binaries, the Swift launcher, the Go shim binaries, and the pinned Alpine System VM overlay:

```sh
make build
make systemvm-prepare
```

`make systemvm-prepare` fetches the pinned Alpine ISO and packages, verifies every SHA-256 digest against the lock files, cross-builds the Go binaries in `shim/`, packs the overlay initramfs, writes `build/systemvm/launch-config.json`, and builds and signs `vesper-vmlauncher`.

## Step 2: Start Vesper

Start the System VM, the Docker ingress proxy, and the `vesper` Docker CLI context:

```sh
cargo run --bin vesper -- start
```

Check the running status:

```sh
cargo run --bin vesper -- status
```

To include the rootless BuildKit microVM builder (`vesper-buildkit`) for `docker build` and `docker compose build`, pass `--builder`:

```sh
cargo run --bin vesper -- start --builder
```

## Step 3: Run a Docker container in a microVM

Run a container with `--runtime vesper`:

```sh
docker run --rm --runtime vesper alpine:3.22 true
```

Docker starts the container inside its own jailed Firecracker microVM inside the System VM. The warm standby pool serves cold starts at about 585 ms p50 on M3+ hardware (`TD-100`).

To run a standard containerd `runc` container (user-namespace remapped and filtered by `vesper-authz`, without a separate microVM), omit `--runtime vesper` or pass `--runtime vesper-runc`.

## Step 4: Check the Firecracker API control plane

You can also drive Firecracker directly through `vesperd`:

```sh
cargo run --bin vesperd -- --backend systemvm --socket run/vesperd-quickstart.sock
```

In another terminal, query the Firecracker instance version over the Unix socket:

```sh
curl --unix-socket run/vesperd-quickstart.sock http://localhost/version
```

Press `Ctrl-C` in the `vesperd` terminal to close the lease and tear down the microVM.

## Step 5: Stop Vesper

Stop the Docker proxy, builder (if started), and System VM:

```sh
cargo run --bin vesper -- stop
```

## Next steps

- Read [How Vesper works](how-it-works.md) to trace the host, System VM, and microVM boundaries.
- Read [Docker microVMs](../concepts/docker-microvms.md) to learn how shares, named volumes, networking, and deviations behave under `--runtime vesper`.
- See [Cheat sheet](../reference/cheat-sheet.md) for daily commands.
