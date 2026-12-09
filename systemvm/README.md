# systemvm/

Alpine System VM overlay (`overlay/`) and release-archive metadata (`archives.yaml`) packed into the deterministic `localhost.apkovl.tar.gz` initramfs appended to the pinned Alpine boot image.

## Layout

| Path | Role |
|---|---|
| `overlay/etc/` | OpenRC services (`vesper-packages`, `vesper-services`, `vesper-agent`, relays, reapers), cgroup v2 config, module blacklist |
| `overlay/usr/local/bin/` | Guest tools (`vesper-agent`, `vesper-microvm`, `vesper-vesperd`, `vesper-memadmit`, `vesper-data`, `vesper-containers`, `vesper-share`, `vesper-rootfs`) |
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
