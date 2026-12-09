# scripts/

Operational, CI, macOS dev-loop, licence, harness-sensor, and System VM scripts wrapped by `Makefile` targets. None of these scripts is part of the public GA API surface.

## Layout

| Path | Role |
|---|---|
| `ci/` | Entitlements linter (`validate-entitlements.sh`) and nightly evidence helper |
| `harness/` | Structure, quality-score, and janitor sensors plus issue verification bundle helpers |
| `licenses/` | `THIRD_PARTY_NOTICES.md` generator and checker |
| `macos/` | Local model dev loop (`dev-up.sh`, `dev-down.sh`), signing, launcher build and self-tests |
| `systemvm/` | Image/package fetch, overlay build, VM/Docker/builder lifecycle, hardware suites, upstream Firecracker runner |
| `update-issue-checklists.sh` | One-shot GitHub issue checklist appender (`gh`) |

## Build and test

```sh
make validate-entitlements
make third-party-notices-check
python3 scripts/harness/check_structure.py --root .
```

## Documentation

- Full script and `Makefile` target inventory: [docs/reference/scripts-and-make-targets.md](../docs/reference/scripts-and-make-targets.md)
