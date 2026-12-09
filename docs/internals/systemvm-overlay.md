---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: contributors
---

# System VM overlay

The Alpine `apkovl` tree under `systemvm/overlay/` is packed by `scripts/systemvm/build-initramfs.py` together with pinned APKs (`/var/lib/vesper/apks/`), Firecracker v1.16.0 binaries (`/var/lib/vesper/firecracker/{firecracker,jailer}`), Go binaries from `shim/`, and `docs/specs/design-v0.baselines.lock.yaml` into a deterministic `localhost.apkovl.tar.gz` appended to the pinned initramfs (`ADR 0002`). Alpine unpacks it onto a tmpfs root before OpenRC starts; only state directories bind-mounted by `vesper-data` persist across reboots.

## Boot order and OpenRC services

1. `etc/.default_boot_services` keeps Alpine default early services enabled; `etc/rc.conf` sets `rc_cgroup_mode="unified"` (cgroup v2 required by Docker 28); `etc/modprobe.d/vesper.conf` blacklists `vsock_loopback`.
2. `etc/init.d/vesper-packages` installs offline APKs from `/var/lib/vesper/apks/*.apk` (verified against Alpine boot-media keys) and writes `/run/vesper/packages-ready`.
3. `etc/init.d/vesper-services` loads `tun`, starts `networking` (`/run/vesper/net-ready`), sets `vm.watermark_scale_factor=1000` (`D-128`), runs `vesper-data mount`, starts `vesper-dns` and `vesper-authz` (in mapped boots), runs `vesper-containers prepare`, starts `containerd` and `docker` detached under `supervise-daemon`, starts `vesper-docker-ro`, writes `/run/vesper/services-ready`, and enables the warm standby pool asynchronously unless `vesper.warm-pool=0` is on the kernel command line.
4. Supervised listeners and reapers:
   - `vesper-agent` (`vsock:1024`, max 64 children)
   - `vesper-docker-relay` (`vsock:2375`, max 256 children, `vesper-stream-relay` to `/var/run/docker.sock`)
   - `vesper-port-relay` (`vsock:2400`, max 256 children, `PORT <n>` TCP / `UDP <n>` relay to `127.0.0.1:<n>`)
   - `vesper-share-notify` (`vsock:2401`, max 4 children, `vesper-share notify`)
   - `vesper-vesperd-reaper` (every 10 s, creates `vesperd-jail` uid/gid `20000`)
   - `vesper-microvm-reaper` (every 10 s, creates `vesper-shim-jail` uid/gid `10000`)
   - `vesper-binfmt` (registers `/usr/bin/qemu-x86_64` with `OCF` flags for `linux/amd64` emulation)

All host-facing vsock handlers source `usr/local/lib/vesper/vsock-peer.sh` (`vsock_host_only`) to refuse any peer whose `SOCAT_PEERADDR` is not CID `2`.

## Guest tools and daemons

| Script | Responsibility |
|---|---|
| `vesper-agent` | Line protocol on vsock port `1024` (`VESPER-AGENT 1 <hostname>`): `PING`, `VERSION`, `ECHO`, `HEALTH`, `KILL`, `LOGS`, `DROP`, `SHUTDOWN`, `QUIT`, `LAUNCHAPI`, `FCAPI`, and buffered tool dispatch (`MICROVM`, `ROOTFS`, `WORKLOAD`, `FCPARITY`, `CTR`, `SHARE`, `DATA`, `ARCH`, `VESPERD`). |
| `vesper-containers` | Enforces mapped (`userns-remap` `100000:65536`, `vesper-authz`, `vesper-runc` default runtime, `host-gateway-ips`) vs `vesper.containers=unmapped` boot modes against `/var/lib/vesper/state/containers-mode` (`ADR 0010`); tightens state directories to `0700` and daemon logs to `0600`. |
| `vesper-data` | Formats an empty `vesper_data=/dev/vdX` disk as ext4 labelled `vesper-data`, refuses foreign filesystems, bind-mounts `/var/lib/{docker,containerd,vesper/{rootfs,rootfs-cache,workloads,state}}`, runs `vesper-vesperd sweep` and `vesper-microvm disk-sweep` on fresh boot, supports `trim`, `status`, `stop`, and `legacy import-volume|delete`. |
| `vesper-memadmit` | Shared `flock` memory ledger under `/run/vesper/mem` governing both `vesper-microvm` and `vesper-vesperd` against `MemTotal - 640 MiB`, updating `/sys/fs/cgroup/vesper-vms/memory.max` (`TD-056`, `D-107`, `D-135`). |
| `vesper-microvm` | Manages shim and Docker Firecracker microVMs (uid `10000`, `/sys/fs/cgroup/vesper-vms/firecracker/<id>`): initramfs `prepare`, `launch` (`--ctrns`, `--share-net`, `--volume`, `--docker-api`, `--reserve-memory`, `--mem-mib`, `--vcpus`, `--cpu-quota`), warm standby pool (`warm-pool on|off|status|drain|refill`, up to 2 slots), `ctrns-up`/`ctrns-down`, `drives-sweep`, `volumes-sweep`, `stop`, `cleanup`, `reap`. |
| `vesper-vesperd` | Manages `vesperd --backend systemvm` microVMs (uid `20000`, `/var/lib/vesper/state/vesperd/jailer`, `/sys/fs/cgroup/vesper-vms/vesperd/<id>`): lease-coupled `launch` (`LAUNCHAPI`), `connect` (`FCAPI`), `stage` / `store-list` / `store-rm` with `vesperd-jail` privilege drop (`ADR 0007`), `sweep`, and `reap`. |
| `vesper-microvm-init` | Guest microVM PID 1 init inside the microVM initramfs: loads virtio/ext4/vsock/nfsv3 modules, configures up to 4 data links (`vd0`..`vd3`) and optional DNS link (`vn0`, `169.254.78.2/30`), mounts rootfs/volumes/NFS shares, and runs `vesper-console serve` on guest vsock port `1025` (plus optional `1026` share replay and `1040` Docker RO API). |
| `vesper-share` | Mounts/unmounts virtio-fs host shares and replays macOS host edits (`touch`, `notify`) as remapped container root (`setpriv`, `CAP_FOWNER`) while validating paths strictly inside read-write shares (`TD-062`). |
| `vesper-rootfs`, `vesper-workload`, `vesper-fcparity`, `vesper-ctr`, `vesper-arch`, `vesper-boundlog` | Content-addressed ext4 rootfs builder, standalone microVM workload driver, Firecracker conformance/perf probes, containerd test driver, binfmt arch inspector, and 1 MiB rotating console logger (`TD-055`). |

## Invariants

- Every file under `systemvm/overlay/` lands at the same path under `/` in the System VM with owner `root`, preserved executable bits, and `mtime 0`.
- No secrets, host paths, or binary APKs are committed under `systemvm/overlay/`; packages come from `docs/specs/systemvm-packages.lock.yaml`.
- All overlay scripts are POSIX `sh` (BusyBox); services depending on installed APKs declare `need vesper-packages`.
- Management scripts (`vesper-microvm`, `vesper-vesperd`, `vesper-workload`, `vesper-memadmit`, `vesper-fcparity`, `vesper-boundlog`) run with `umask 077` (`ADR 0010`).

## Verification

```sh
make systemvm-overlay
python3 -m unittest discover -s harness/tests
```
