---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: security-reviewers
---

# Security model

Vesper's security model is part of its parity contract. Treat this page as the entry point for security-sensitive work, alongside [Threat model](threat-model.md) and [Entitlements and sandbox](entitlements-and-sandbox.md).

## Trust boundaries

1. Host macOS control plane
   - `vesperd`
   - host-visible Unix sockets
   - entitlement-bearing binaries
2. Linux System VM
   - containerd and internal runtime surfaces
   - optional stock Firecracker and jailer for Backend A
3. Guest microVM workloads
   - isolated workloads behind the control plane

## Host exposure rules

- `vesperd` is the public control-plane endpoint.
- `vesper-proxy` may expose a host-visible socket only for the intended Docker or container runtime UX.
- Raw Firecracker and raw containerd sockets stay private to the System VM.
- Shipped defaults (`src/bin/vesperd.rs`, `src/bin/vesper-proxy.rs`): `vesperd` binds `vesperd.sock` in an owner-only runtime directory (the first of `$XDG_RUNTIME_DIR/vesper`, `$TMPDIR/vesper` and `$HOME/.vesper/run`, created with mode 0700) with mode `0o600`, which is set before the socket listens (so no connect comes in with the umask's mode), refuses a socket directory writable by group or others, and never removes a
  socket another process is serving (TD-050, resolved 2026-11-12); `vesper-proxy` listens on `/tmp/vesper/docker.sock` with mode `0o600` (`--listen-mode`) and dials
  `vsock://3:2375`, which is bridged through a host Unix socket `/tmp/vesper/vsock/<cid>.sock` with a `CONNECT
  <port>` preface. The `vesper-proxy` defaults are world-writable temp directories; `make dev-up`, `make systemvm-up` and `make docker-up`
  use `run/` instead, and packaged builds must pass explicit paths.
- Host-visible sockets with the System VM running (`make systemvm-up && make docker-up`), all under `run/` and
  owner-only: `run/vesper/docker.sock` (the Docker ingress, served by `vesper-proxy`) and `run/systemvm/vsock/3.sock`
  (the launcher's vsock bridge, which connects only to the vsock ports listed in the launch config (`bridge_allowed_ports`: 1024, 2375, 2400, 2401) and refuses every other port (TD-027, resolved 2026-11-12)). Inside the guest four vsock ports
  listen: 1024 (`vesper-agent`), 2375 (relay to `/var/run/docker.sock`), 2400 (published-port relay, guest
  loopback only) and 2401 (share notification sink, below). `containerd.sock` and `docker.sock`
  themselves never leave the guest, and a `CONNECT` to a guest port without a listener is refused.
  `make docker-smoke` checks the socket list and the refusal (`no_raw_host_sockets`, `raw_guest_port_denied`).


## TCB axioms and adversary classes

Formal proofs of Vesper's security and safety invariants (see `docs/specs/formal/`) rely on explicit trusted computing base (TCB) axioms and adversary classes. Every property proved in a formal model is conditional on the TCB axioms below and holds against the stated adversary classes.

### Trusted computing base (TCB) axioms

| ID | Axiom | Boundary / scope |
|---|---|---|
| **TCB-1** | **macOS host kernel, XNU Seatbelt, and Virtualization.framework**: the macOS kernel enforces POSIX file/socket permissions (`0700`/`0600`), Seatbelt (`sandbox_init`) deny-by-default rules, `Virtualization.framework` VM isolation, and Apple virtio-fs host-directory boundaries (dropping set-id bits). | Host macOS |
| **TCB-2** | **macOS user account and operator CLI**: the human user's macOS login session (and `vesper`, `systemvmctl`, and `vesper-vmlauncher` before sandbox application) is trusted; another process of the same macOS UID shares the operator's authority over owner-only host sockets (`D-018`). | Host macOS |
| **TCB-3** | **System VM Linux kernel (`6.12.115-0-virt`) and KVM**: the System VM kernel enforces Linux user namespaces (`userns-remap`), mount/net/pid/ipc/uts namespaces, `openat2` flags (`RESOLVE_NO_SYMLINKS`, `RESOLVE_XDEV`, `RESOLVE_IN_ROOT`), `MOUNT_ATTR_NOEXEC`/`MS_RDONLY`, cgroup v2 (`memory.max`, `memory.min`, `cpu.max`, `pids.max`), seccomp-bpf, `iptables`/`tc` rules, `flock`, `SO_PEERCRED`, and nested KVM hardware isolation. | System VM kernel |
| **TCB-4** | **System VM root control plane**: `vesper-agent`, `vesper-microvm`, `vesper-vesperd`, `vesper-memadmit`, `vesper-data`, `vesper-containers`, `vesper-share`, `containerd`, `dockerd` (in mapped mode), `containerd-shim-vesper-v2`, `vesper-warm`, `vesper-authz`, and `vesper-unfs` supervisor are trusted to run faithfully as System VM root, subject to their stated failure and TOCTOU bounds. | System VM root |
| **TCB-5** | **Stock Firecracker v1.16.0 and `jailer`**: stock Firecracker (`d83d72b7…`) and its jailer enforce `pivot_root`, UID drop (`10000` / `20000`), seccomp mode 2, virtio device isolation, vsock CID routing, and `v.sock_<port>` Unix forwarding. | MicroVM VMM |
| **TCB-6** | **Pinned boot artefacts**: the Alpine ISO, pinned APKs, Firecracker release archives, Go shim binaries, and patched `unfsd-aarch64` match their SHA-256 digests verified before boot (`systemvm-image.lock.yaml`, `systemvm-packages.lock.yaml`). | Supply chain |
| **TCB-7** | **MicroVM guest kernel and `vesper-console`**: for `vesper` containers, the guest kernel and `vesper-console serve` enforce guest `runc` namespaces, `Capabilities`, `NoNewPrivileges`, and `Seccomp` (`CE-0004` closed); however, System VM safety invariants do **not** trust the guest kernel or guest root (`ADV-1` assumes full guest-kernel compromise). | MicroVM guest (defence in depth only) |
| **TCB-8** | **Unmapped-boot exception**: `vesper.containers=unmapped` (used solely by the upstream Firecracker pytest suite on its dedicated data disk) explicitly suspends `ADR 0010` confinement; no security theorem covering System VM container isolation applies during an unmapped boot. | Upstream test mode |

### Adversary classes

| ID | Adversary | Capabilities | Primary boundary |
|---|---|---|
| **ADV-1** | **Hostile microVM workload / guest kernel** | Arbitrary code execution as guest root (and guest kernel) inside one `vesper` or `vesperd` Firecracker microVM; can send arbitrary virtio-net, virtio-blk, NFSv3, DNS, vsock (`1025`, `1026`, `1040`), and HTTP bytes on interfaces wired to its microVM. | Firecracker/jailer, `vesper-unfs` sandbox, `tc`/netns/iptables, `vesper-docker-ro`, `vesper-dns`, `vesper-memadmit` |
| **ADV-2** | **Hostile `vesper-runc` / `runc` container** | Arbitrary code execution as remapped container root (`uid 100000`) inside the System VM with any flag allowed by `vesper-authz` and `dockerd` under `userns-remap`. | Linux `userns-remap`, `vesper-authz`, `vesper-docker-ro`, `vesper-dns`, `0700`/`0711`/`0600` state modes, `vsock_host_only` |
| **ADV-3** | **Untrusted container with `/var/run/docker.sock` bind** | Arbitrary HTTP traffic on the bound Docker socket (both `vesper` via vsock `1040` and `vesper-runc` via swapped `/run/vesper/docker-ro.sock`). | `vesper-docker-ro` allow-list and 64/48/16 caps, `dockersock/relay` 8-conn cap |
| **ADV-4** | **Compromised System VM (against macOS host)** | Arbitrary bytes returned over vsock ports `1024`, `2375`, `2400`, `2401`, and arbitrary writes to shared virtio-fs directories (`D-016`). | `vesper-proxy`, `vesperd`, `vesper-vmlauncher` Seatbelt profiles (`ADR 0012`), loopback-only port publisher (`ADR 0005`), bounded relay/preface parsers |
| **ADV-5** | **Network / LAN peer on macOS** | Arbitrary TCP/UDP packets sent to any macOS host interface (including ports `< 1024` bound on `0.0.0.0` per `D-126`). | `src/ports/listen.rs` `is_loopback_peer` drop before vsock dial, macOS host firewall |

## Security-sensitive changes

Treat these as security-sensitive:
- entitlement changes,
- socket exposure changes,
- filesystem boundary changes,
- sandbox or process-lifecycle changes,
- proxy target parsing,
- any change that widens reachability between the host and the System VM.

## Required checks

At minimum, use:
```bash
make validate-entitlements
cargo test
python3 scripts/harness/check_structure.py --root .
python3 scripts/harness/janitor_scan.py --root .
```

`rust-tests.yml` runs `cargo test` and `make validate-entitlements` in CI for any `src/**` or `packaging/**` change.
Plus runtime evidence when the change affects real transport or VM lifecycle.

## Review rules

- Do not broaden entitlements without a concrete requirement and proof.
- Do not expose a new host-visible socket unless the design doc or execution plan says why.
- Do not accept undocumented compat drift as a silent temporary state.
- Keep boundary parsing explicit and deterministic.

## Links

- [`docs/specs/design-v0.md`](../specs/design-v0.md)
- [`docs/contribute/baseline-governance.md`](../contribute/baseline-governance.md)
- [`docs/contribute/compat-exceptions.md`](../contribute/compat-exceptions.md)
- [`docs/operate/reliability.md`](../operate/reliability.md)

- [`docs/security/threat-model.md`](threat-model.md)
- [`docs/security/entitlements-and-sandbox.md`](entitlements-and-sandbox.md)
