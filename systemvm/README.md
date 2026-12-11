# systemvm/

Alpine System VM overlay (`overlay/`) and release-archive metadata (`archives.yaml`) packed into the deterministic `localhost.apkovl.tar.gz` initramfs appended to the pinned Alpine boot image.

## Layout

| Path | Role |
|---|---|
| `overlay/etc/` | OpenRC services (`vesper-packages`, `vesper-services`, `vesper-agent`, relays, reapers), cgroup v2 config, module blacklist |
| `overlay/usr/local/bin/` | 18 guest scripts (`vesper-agent`, `vesper-arch`, `vesper-boundlog`, `vesper-containers`, `vesper-ctr`, `vesper-data`, `vesper-docker-relay-conn`, `vesper-fcparity`, `vesper-guest-session`, `vesper-memadmit`, `vesper-microvm`, `vesper-microvm-init`, `vesper-port-relay-conn`, `vesper-ptyrun`, `vesper-rootfs`, `vesper-share`, `vesper-vesperd`, `vesper-workload`) |
| `overlay/usr/local/lib/vesper/` | Shared POSIX shell libraries (`vsock-peer.sh`, `netns.sh`) |
| `archives.yaml` | Pinned upstream Firecracker release archive entries merged into the packages lock |

## Build and test

```sh
make systemvm-overlay
python3 -m unittest discover -s harness/tests
```

## Documentation

- Overlay services, guest tools, and invariants: [docs/internals/systemvm-overlay.md](../docs/internals/systemvm-overlay.md)
- Bring-up procedure: [docs/operate/systemvm-bringup.md](../docs/operate/systemvm-bringup.md)
- Image and package locks: [docs/reference/formats-and-locks.md](../docs/reference/formats-and-locks.md)
