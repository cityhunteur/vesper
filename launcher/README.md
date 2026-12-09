# launcher/

Thin Swift `Virtualization.framework` helper (`vesper-vmlauncher`) that boots a System VM launch config, applies nested-virtualisation policy, enforces its macOS Seatbelt profile, serves the owner-only vsock bridge, and watches shared host directories via FSEvents.

## Layout

| Path | Role |
|---|---|
| `Package.swift` | Swift Package manifest (tools 5.9, macOS 13+) |
| `Sources/vesper-vmlauncher/main.swift` | VM lifecycle, console probe, vsock bridge, `HOSTFREE` telemetry |
| `Sources/vesper-vmlauncher/ShareWatcher.swift` | Host FSEvents share watcher streaming paths to vsock port 2401 |
| `Sources/vesper-vmlauncher/Sandbox.swift` | Deny-by-default `sandbox_init` profile and self-check |

## Build and test

```sh
make vmlauncher-build
make share-watch-selftest
make launcher-config-contract
```

## Documentation

- Launcher invariants and proxy bridge convention: [docs/internals/launcher-and-bridge.md](../docs/internals/launcher-and-bridge.md)
- Decision record: [ADR 0001](../docs/design-docs/adr/0001-systemvm-launcher-swift-helper.md)
