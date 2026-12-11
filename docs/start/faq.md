---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: users
---

# Frequently asked questions

## Why does Backend A require an Apple M3 or later Mac?

Firecracker requires Linux KVM. On macOS, Vesper boots an Alpine Linux System VM using Apple Virtualization.framework and enables nested virtualisation so the guest exposes `/dev/kvm`. Apple hardware nested virtualisation is available only on Apple M3 and later chips running macOS 15 (Sequoia) or later.

On M1 or M2 Macs (and on Linux CI), you can build Vesper, run `vesperd --backend model`, and run the Rust and Go unit and contract test suites. Backend B (a future native macOS backend without nested KVM) is planned in [design-v0.md](../specs/design-v0.md) and has not started.

## What is the difference between `vesper` and `vesper-runc`?

`vesper` (`containerd-shim-vesper-v2`) is `dockerd`'s default runtime on persistent data-disk boots (`D-140`). It runs each container inside its own jailed Firecracker microVM with its own Linux kernel, root ext4 drive, and isolated share server. See [Docker microVMs](../concepts/docker-microvms.md) for the exact trade-offs and deviations.

`vesper-runc` (`docker run --runtime vesper-runc`) is the fallback runtime. It runs containers with `runc` directly inside the System VM under user-namespace remapping and the `vesper-authz` policy plugin (`ADR 0010`), so containers are isolated from macOS by the System VM and cannot act as root on the System VM, while sharing the System VM kernel. Use `--runtime vesper-runc` for `linux/amd64` emulation or pass `--default-runtime vesper-runc` to `vesper start` to switch the daemon default back.

## How much memory should I allocate to the System VM?

The default System VM boots with 2 GiB RAM and 2 vCPUs. That fits up to 10 idle `vesper` containers, with each unreserved container receiving a 494 MiB guest (`D-125`). For databases (such as MySQL 9), multi-service Compose stacks, or running `vesper-buildkit` alongside application containers, allocate 4 GiB or more (`vesper start --memory-mib 4096 --cpus 4`) or set explicit `--memory` limits on individual containers (`TD-117`, `TD-120`).

## How do `linux/amd64` containers work?

Under `--runtime vesper-runc`, `binfmt_misc` and the pinned `qemu-x86_64` user-mode emulator inside the System VM execute `linux/amd64` images transparently. Under `--runtime vesper`, `linux/amd64` is refused at create time with a message recommending `--runtime vesper-runc` (`D-103`).

## How do host bind mounts and named volumes work in `vesper` containers?

Host directories are never shared automatically. Directories listed in `VESPER_SHARES` (or passed to `systemvmctl launch-config --share`) enter the System VM via virtio-fs and are exported to each microVM over a private NFSv3 share network by a per-microVM sandboxed `vesper-unfs` server (`ADR 0009`).

Named Docker volumes are backed by ext4 disk images attached as virtio block devices to a single running `vesper` microVM at a time (`TD-108`). Two running `vesper` containers cannot mount the same named volume simultaneously (`ERR volume busy`).

## How do `docker build` and `docker compose build` work?

`vesper-authz` blocks host-privileged BuildKit execution on the System VM (`ADR 0010`). Instead, `make docker-builder-up` (or `vesper start --builder`) runs rootless `buildkitd` inside a dedicated `vesper` microVM and registers it as the `vesper` `docker buildx` builder (`D-122`, `TD-112`).

## Why does `brew install --HEAD` not work out of the box yet?

`packaging/homebrew/vesper.rb` is a pre-release template (`TD-121`). Use the source build steps in [Install](install.md) and [Quickstart](quickstart.md) until standalone packaging lands.
