# Linux aarch64 KVM reference run of the upstream Firecracker suite (D-023, D-024)

This ExecPlan is a living document. The sections Progress, Surprises & Discoveries, Decision Log, and
Outcomes & Retrospective must be kept up to date as work proceeds. It is maintained in accordance with
docs/PLANS.md.

Trackers: GitHub #172 (comparator), history in GitHub #166. Decisions D-014, D-023, D-024. Exceptions CE-0001,
CE-0003.

**Gate: the owner's approval of a current quote and of a CPU quota increase.** D-115 (2026-12-03) removed D-024's
timing rule that the run waits for code complete; both of its conditions are merged in any case (ADR 0007 slices 1
to 6, GH #156; the scripted Backend A run and comparator, GH #172), so one paid run produces the pass set and the
comparison together. The spend is not approved by D-115.

## Purpose / Big Picture

D-023 says the upstream-suite pass set comes from stock Firecracker on Linux aarch64 KVM at the locked revision, not
from Backend A. The GH #166 trial ran the suite in the System VM (755 of 980 passed) and left 56 unexplained
failures that only a Linux run can sort into "fails upstream too" or "Backend A differs". After this plan, the
repository holds a per-test `{nodeid: outcome}` list from Linux and a comparison with Backend A, each citing
`d83d72b710361a10294480131377b1b00b163af8`. Passing on Linux alone is not Vesper parity.

## Progress

- [x] (2026-11-12) Host options checked against Google's documentation; Free Tier blocker recorded; region and
      timing chosen by the owner (D-024).
- [x] (2026-12-26) Code-complete gate met (ADR 0007 slices 1 to 6, GH #172).
- [x] (2026-12-26) Owner approved spend and quota increases (`CPUS_ALL_REGIONS` and `C4A` in `europe-west4`
      auto-approved to `96` via Cloud Quotas API); read-only checks in step A done.
- [x] (2026-12-26) Host `vesper-ref-20261226t123628z` (`c4a-highmem-96-metal`, `europe-west4-b`,
      `debian-13-trixie-arm64-v20261027`, Linux `6.12.113+deb13-cloud-arm64`) created, KVM/UFFD verified,
      perf baseline + 980-test upstream suite run (`464 s`, `8` workers), evidence retrieved to
      `run/GH-166/linux-ref-20261226T123628Z/`, host and disk deleted (`0` leftovers).
- [x] (2026-12-26) Comparison and reference baseline committed in
      [linux-aarch64-reference-baseline.json](../../specs/linux-aarch64-reference-baseline.json) and
      [linux-vs-backend-a-comparison.md](../../specs/linux-vs-backend-a-comparison.md); `CE-0001` and
      `CE-0003` updated with the measured findings.

## Surprises & Discoveries

- Observation: no Google Cloud Free Tier machine can do this. Always Free covers one `e2-micro` (x86) a month in
  three US regions; nested virtualisation excludes "E2 VMs" and "VMs powered by ARM processors", so no Arm VM gets
  `/dev/kvm`. The only Arm machine with KVM is C4A bare metal, 96 vCPUs, paid.
  Evidence: docs.cloud.google.com `free/docs/free-cloud-features`, `compute/docs/instances/nested-virtualization/overview`,
  `compute/docs/instances/bare-metal-instances`, read 2026-11-12.
- Observation: C4A bare metal is not offered in europe-west2 (London) by Google's zone table; europe-west4 a/b/c and
  europe-west3 a/b/c are the European zones. Third-party listings disagree; `machine-types list` in the project settles it.
- Observation: the project's `CPUS_ALL_REGIONS` quota was 32; the host needs 96.
- Observation: Google's runtime-limit page does not say whether `--max-run-duration` applies to bare metal.
  Confirmed on 2026-12-26: `instances describe` reported `maxRunDuration: 14400s` and `instanceTerminationAction: DELETE` on `c4a-highmem-96-metal`.
- Observation: Docker's default 1500 MTU bridge caused `git fetch` TLS resets against GCP VPC's 1460 MTU until Docker was configured with `{"mtu": 1460}`.
- Observation: Linux `>= 6.12.117` (including Debian 13 `6.12.121` and Ubuntu 24.04 `7.0.0`) backported `CVE-2026-99281` hardening in `tun_not_capable()`, causing `TUNSETIFF` `EPERM` on 660/980 tests where unmodified Firecracker `v1.16.0` `Tap.__init__` creates ownerless TAPs for jailer `uid 1234`. Pinning `debian-13-trixie-arm64-v20261027` (`6.12.113`) matched the System VM's `6.12.115` kernel era and ran all 980 tests unmodified.
- Observation: 54 failures (including the November GH #166 5 MiB VMM memory overshoot and 8 non-Graviton `test_cpu_features_aarch64` tests) reproduced identically on bare-metal Linux aarch64 KVM.

## Decision Log

- Decision: europe-west4, `c4a-highmem-96-metal`, on-demand (not Spot, which the docs do not confirm for bare
  metal), one run at code complete. Date/Author: 2026-11-12, owner (D-024).

## Outcomes & Retrospective

Completed on 2026-12-26 via `scripts/linux-ref/run-gcp-ref.sh --execute` on `c4a-highmem-96-metal` (`europe-west4-b`, Linux `6.12.113+deb13-cloud-arm64`, Firecracker `v1.16.0` `d83d72b710361a10294480131377b1b00b163af8`). Captured 20-cycle × 2 perf runs (`3.16–3.18 ms` boot p50, `6,055–6,108 / min` create rate, `0` failures) and the official 816/980 Linux pass set (`897/980` agreement with Backend A, `747/816` pass-set agreement, `0` unexplained failures). All GCP instances and disks were deleted cleanly on exit. See [linux-vs-backend-a-comparison.md](../../specs/linux-vs-backend-a-comparison.md) and [linux-aarch64-reference-baseline.json](../../specs/linux-aarch64-reference-baseline.json).

## Context and Orientation

- Pinned revision: [design-v0.baselines.lock.yaml](../../specs/design-v0.baselines.lock.yaml) (Firecracker v1.16.0,
  `d83d72b`). Re-read it at run time; if it changed, re-pin everything below first.
- Prior run: [GH #166 plan](2026-11-12-GH166-upstream-suite-trial.md), failure classes and the harness
  deviations. Its local helpers in `run/GH-166/` hold macOS paths and System VM workarounds and must not run on Linux.
- Upstream: `tools/devtool`, `tests/README.md`, `tests/pytest.ini`, `.buildkite/pipeline_release_qa.py` at `d83d72b`.
- Cloud: the owner's lab project. Compute calls use short-lived impersonation of a dedicated service account
  (role `roles/compute.instanceAdmin.v1`) from Cloud Shell under the owner's personal account; no keys, no API keys.
  A project budget (GBP 60, credits excluded, alerts at 50/80/100 %) stays in place and does not stop a machine.
  Project and account identifiers are kept outside the repository; `PROJECT` and `SA` below stand for them.

## Plan of Work

A. Read-only checks. B. Quote and approval. C. Create one bounded host. D. Prove KVM. E. Pin the upstream
environment. F. Run smoke, collection, functional, security. G. Compare, retrieve, delete, record.

Cost estimate (2026-11-12, third-party price, to be replaced by a quote in step B): compute $5.9412/h in
europe-west4 × 4 h = $23.76; Hyperdisk Balanced about 250 GB for 4 h about $0.15; external IPv4 about $0.02;
egress about 5 GB about $0.60; about $24.50 before tax, about $29.50 with 20 % VAT. Each extra hour adds about $5.94.

## Concrete Steps

A. In Cloud Shell (personal account), all with `--project=$PROJECT --impersonate-service-account=$SA`:

    gcloud auth list --filter=status:ACTIVE --format='value(account)'
    gcloud compute machine-types list --filter='name~c4a.*metal' --zones=europe-west4-a,europe-west4-b,europe-west4-c
    gcloud alpha services quota list --service=compute.googleapis.com --consumer=projects/$PROJECT \
        --filter='metric~C4A OR metric~CPUS_ALL_REGIONS'

  and verify the budget. Image: an arm64 image with the IDPF driver that bare metal requires (check the OS details
  page; Ubuntu 24.04 LTS arm64 is the candidate).

B. Quote from the Pricing Calculator or the Cloud Billing catalogue: compute, Hyperdisk capacity and provisioned
  performance, IPv4, egress, tax; currency, region, source and arithmetic recorded here. No reservation or
  committed-use purchase.

C. Create only when D to G are scripted:

    gcloud compute instances create vesper-ref-<utc> --zone=europe-west4-a \
        --machine-type=c4a-highmem-96-metal --maintenance-policy=TERMINATE --provisioning-model=STANDARD \
        --max-run-duration=4h --instance-termination-action=DELETE --no-restart-on-failure \
        --no-service-account --no-scopes \
        --create-disk=boot=yes,auto-delete=yes,type=hyperdisk-balanced,size=250GB,image-family=<idpf-arm64>,image-project=<project>

  Then `instances describe --format='yaml(scheduling,disks)'`; if the deadline or auto-delete is missing, delete at
  once. SSH only (IAP or port 22 from the operator's address); Firecracker sockets stay on the host.

D. Record instance, zone, machine type, image, `uname -m` (must be `aarch64`), `lscpu`, kernel, memory, disk,
  deadline. KVM probe: open `/dev/kvm`, `KVM_GET_API_VERSION` returns 12, `KVM_CREATE_VM` returns a descriptor.
  Check `/dev/net/tun`, cgroup v2, `CONFIG_USERFAULTFD`. On failure collect diagnostics and delete the host.

E. Shallow checkout at the locked SHA with a clean `git status`; `public.ecr.aws/firecracker/fcuvm:v90` with its
  digest; artefacts pinned to `s3://spec.ccfc.min/firecracker-ci/20260603-e656faf58d6c-0/aarch64`; v1.16.0 release
  binaries (sha256 as in `systemvm/archives.yaml`) plus the examples, `.debug` files and instrumented helpers
  (`clippy-tracing`, `log-instrument`) that `pipeline_release_qa.py` builds. Prefer unmodified `tools/devtool test`.

F. Smoke `integration_tests/functional/test_api.py`; `--collect-only -q integration_tests/functional
  integration_tests/security`; then functional and security with `-n 3 --dist worksteal --timeout=300
  --timeout-method=thread`, CPU affinity recorded, under an outer `timeout 3h`. Keep JUnit XML, pytest-json-report,
  `test_results/`, logs, command lines, exit codes and wall times; reruns in their own directory. No change to test
  bodies, thresholds or markers; no performance suite.

G. Copy evidence to `run/GH-166/linux-ref-<utc>/` and check it reads; delete the instance; verify no disk, address
  or firewall rule from the run remains. Keep the service account and budgets.

## Validation and Acceptance

Accepted when: the host check in D passed; the outcome list covers every collected node id; the comparison with
`run/GH-166/results/combined-classified.tsv` reports matched, added, missing, skipped and deselected tests
separately and sorts failures into reproduced on Linux, System VM only, missing dependency, CPU or kernel feature,
timing, and unresolved; every claim cites `d83d72b`; cleanup is verified; `python3 harness/check_docs.py` passes.

## Idempotence and Recovery

The host is disposable and deletes itself after 4 h. A failed run is repeated from step C with a new name; evidence
directories are timestamped and never overwritten.

## Artifacts and Notes

Evidence lands in `run/GH-166/linux-ref-<utc>/` (local, untracked); the outcome list and the comparison summary are
committed with GH #172.

## Interfaces and Dependencies

No product interface changes. The run uses Google Compute Engine, the upstream `fcuvm` image and the public
`spec.ccfc.min` bucket; none becomes a Vesper dependency.
