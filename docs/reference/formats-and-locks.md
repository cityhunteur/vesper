---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: reference
audience: contributors
---

# Formats and locks

Authoritative schemas for Vesper's pinned YAML lock files, compatibility exception registry, and deterministic API error envelope.

## Firecracker baseline lock (`docs/specs/design-v0.baselines.lock.yaml`)

Parsed and validated by `src/baseline.rs` (`baselinectl --mode validate`).

| Field | Type / constraint | Purpose |
|---|---|---|
| `version` | integer `> 0` | Lock schema version |
| `updated_at` | non-empty string (`YYYY-MM-DD` by convention) | Last lock update date |
| `baselines.<name>.repo` | non-empty string | Upstream repository identifier (for example `firecracker`) |
| `baselines.<name>.revision` | non-empty string | Pinned upstream tag or commit SHA cited by parity claims and `ErrorEnvelope` |
| `baselines.firecracker.upstream_suite` | optional object | Pinned `container`, `helper_image`, `artifacts_bucket`, `artifacts_prefix`, `release_asset`, `paths`, `workers`, `test_timeout_s` (`src/baseline/upstream.rs`) |
| `reporting.required_metadata` | non-empty string list | Keys required in `artifacts/parity-metadata.json` (`baseline.*.revision`, `candidate.backend`, `candidate.host_os`, `candidate.host_cpu`, ...) |

## Compatibility exception registry (`docs/specs/compat-exceptions.yaml`)

Parsed and validated by `src/compat.rs` (`compatexctl --registry docs/specs/compat-exceptions.yaml`).

| Field | Constraint | Purpose |
|---|---|---|
| `version` | integer `> 0` | Registry schema version |
| `exceptions[].id` | non-blank string (`CE-nnnn` by convention) | Stable exception identifier |
| `exceptions[].owner` | non-blank string | Person or role responsible for tracking or closing the exception |
| `exceptions[].issue` | integer `> 0` | Tracking GitHub issue number |
| `exceptions[].expiry_date` | `YYYY-MM-DD` | Open exceptions past expiry fail `compatexctl` |
| `exceptions[].target_release` | non-blank string | Milestone or release by which the exception must be resolved or approved |
| `exceptions[].status` | `open` or `closed` | `--require-zero-open` fails on any `open` exception |
| `exceptions[].description` | optional/non-blank text | Observable difference from upstream Firecracker and its mitigation |

## System VM image lock (`docs/specs/systemvm-image.lock.yaml`)

Parsed with `deny_unknown_fields` by `src/systemvm/image_lock.rs` (`schema_version = 6`).

| Section | Required fields and invariants |
|---|---|
| `source` | `https://` `url`, non-zero `size_bytes`, 64-char lowercase hex `sha256` |
| `artifacts.{kernel,initrd}` | `member`, `member_sha256`, `unpack` (`none` or `zboot-gzip`), bare `file`, `sha256`, `format`; `member_sha256 == sha256` when `unpack == none` |
| `boot_media` | Optional bare `file` and `sha256` matching `source.sha256` |
| `overlay` | Optional `dir`, `packages_lock`, absolute `*.apkovl.tar.gz` `apkovl_path` referenced in `kernel_cmdline`, bare output `file` |
| `control` | Optional relative `bridge_dir`, `cid >= 3`, non-zero `agent_port` |
| `boot` | `kernel_cmdline`, `ready_pattern`, `max_boot_ms > 0`, `nested_virtualization` (`auto\|require\|off`), optional `probe` (`login_user`, `shell_prompt`, `commands`, `success_pattern`, `shutdown_command`) |
| `expected_image_id` | 64-char lowercase hex `sha256("<kernel>:<rootfs>:<initrd>:<boot_media>")` |

## System VM packages lock (`docs/specs/systemvm-packages.lock.yaml`)

Parsed by `src/systemvm/packages.rs` (`schema_version = 2`).

- `branch`, `arch`, `requested`: Alpine release branch, target architecture, and requested package roots.
- `packages[]`: sorted by `name` without duplicates; `file == <name>-<version>.apk`; `https://` `url` ending in `file`; 64-char lowercase hex `sha256`; non-zero `size_bytes`.
- `archives[]`: unique `name`, `version`, `https://` `url`, `sha256`, `size_bytes`, and non-empty `members[]` (`member`, absolute `guest_path`, `sha256`, octal `mode`).

## `ErrorEnvelope` (`vesperd --backend model`)

On `--backend model`, every API error returns JSON matching `src/api/errors.rs:ErrorEnvelope`:

```json
{
  "fault_message": "The requested operation is not supported after starting the microVM.",
  "code": "InvalidState",
  "path": "/boot-source",
  "method": "PUT",
  "baseline_firecracker_revision": "d83d72b710361a10294480131377b1b00b163af8"
}
```

On the default `--backend systemvm`, `vesperd` relays Firecracker's own HTTP status line, headers, and error JSON byte for byte (`ADR 0007`, `CE-0006` closed).
