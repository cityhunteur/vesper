---
status: draft
owner: cityhunteur
last_reviewed: 2026-12-02
---

# Roadmap reassessment: 10x cheaper builds, fixed review capacity, and the clean-sheet startup lens

Snapshot grounded in `main` at `c4ed7454` (2026-12-02): [design-v0.md](../specs/design-v0.md),
[2026-11-22-remaining-work-programme.md](../exec-plans/completed/2026-11-22-remaining-work-programme.md),
[2026-11-12-CE0003-linux-reference-run.md](../exec-plans/completed/2026-11-12-CE0003-linux-reference-run.md),
[tech-debt-tracker.md](../exec-plans/tech-debt-tracker.md), [decision-log.md](decision-log.md),
[compat-exceptions.yaml](../specs/compat-exceptions.yaml), and the 10 open GitHub issues (`#53`, `#56`, `#59`, `#82`,
`#83`, `#84`, `#86`, `#87`, `#91`, `#103`).

## Core diagnosis

**Building code is already no longer Vesper's bottleneck — decision throughput, review capacity, and zero external user
signal are.** The repository holds 114 logged decisions, 104 tech-debt rows, 9 open compat exceptions, 7 custom C
patches to `unfs3`, and working Backend A microVMs on both `vesperd` and `docker run --runtime vesper`. Yet
[design-v0.md](../specs/design-v0.md#summary) records that zero external consumers of the Firecracker API exist, nobody
can install Vesper (`TD-046`), `docker build` with BuildKit is refused ([ADR 0010](adr/0010-no-container-is-systemvm-root.md)),
and CI cannot boot the System VM (`TD-005`).

When building gets 10x cheaper while review capacity, user attention, and decision-making stay fixed, writing more code
along the current roadmap actively makes the project slower by flooding the fixed review queue with low-value parity
polish and speculative architecture.

---

## Part 1: 10x cheaper to build, fixed review / attention / decisions

### 1. The rewritten roadmap

The current roadmap ([design-v0.md](../specs/design-v0.md#next-work)) runs:
close Parity Reference (`CE-0001`/`CE-0003`) -> flip Docker default (`GH #53`) -> Parity GA (0 open CEs, 24 h soak,
security review, installer) -> Phase 5 Backend B (`GH #56`, `#82`–`#91`: native `Hypervisor.framework` Firecracker
port).

Under 10x cheaper builds and fixed review/attention, invert the roadmap — ship an installable M3+ alpha first, automate
runtime CI second, and earn every subsequent investment from observed workload demand:

| Stage | Old roadmap | Rewritten roadmap | Why the flip matters under fixed review |
| --- | --- | --- | --- |
| **Now (Weeks 1–2)** | Wait for "code complete" (`D-024`), review `G4`, polish `TD-042`/`TD-100` micro-cuts | 1. Ship an installable M3+ alpha (`vesper up` + Homebrew + `docker buildx` microVM builder + `host.docker.internal`)<br>2. Plug in a self-hosted M4 Mac mini CI runner (`TD-005`)<br>3. Run the ~$30 GCP Linux aarch64 baseline immediately (`CE-0003`) | Stops burning review capacity on imagined requirements and immediately unlocks automated CI verification and real user bug reports. |
| **Next (Weeks 3–4)** | Parity GA checklist (close all 9 CEs, `TD-047` suites, `TD-051` security review) | Flip `vesper` to default Docker runtime (`GH #53`) using warm snapshot-pooled microVMs (< 300 ms starts) and run 15 real OSS Compose stacks nightly in CI | Fixes real user pain (latency under load, BuildKit, deep-path UX) instead of tuning `loglevel=4`/LZO for 20 ms gains (`D-112`). |
| **Then (Weeks 5–8)** | Begin Phase 5: Backend B (`GH #56`, `#82`–`#91`) | Dogfood Goal 1 with a first-party Firecracker API consumer (`vesper sandbox` for local AI coding agents) and replace shell/socat orchestrators (`TD-026`) with typed Go | Tests whether Goal 1 has real pull and shrinks the review surface by deleting brittle POSIX shell + `socat` glue. |
| **Cut / Frozen** | Phase 5 Backend B (9–18 months of custom VMM + virtio + Firecracker snapshot serializer) | Freeze Backend B indefinitely. Reopen only if install telemetry proves M1/M2 Firecracker parity demand (Test 2 below). | Protects 100% of fixed human review capacity from being consumed by a shrinking 4–6-year-old hardware class. |

### 2. What we could try that is not on the roadmap

1. **A local AI coding-agent sandbox CLI (`vesper sandbox`) backed by `vesperd` + ADR 0007 snapshots + ADR 0008 egress
   filtering.** Goal 1 (`vesperd`) currently has zero real users. Local macOS sandboxing for coding agents (sub-second
   snapshot fork/rollback, strict default-deny or allowlisted egress, isolated filesystem) is the most immediate pull
   market for a local Firecracker API.
2. **Warm microVM snapshot pool for `docker run --runtime vesper`.** Rather than chasing 20 ms kernel-boot cuts
   (`D-110`–`D-112`, hovering right at the 1,500 ms cliff on a quiet Mac and failing on a loaded Mac), pre-boot 2–3
   generic Alpine microVMs, snapshot them once after System VM boot, and restore on demand via Firecracker snapshot load
   (already proven in [ADR 0007](adr/0007-vesperd-to-backend-a.md)). Target: `docker run` in < 250 ms.
3. **Dedicated BuildKit microVM (`docker buildx` default builder).** [ADR 0010](adr/0010-no-container-is-systemvm-root.md)
   refuses BuildKit because `dockerd`'s embedded BuildKit conflicts with `userns-remap`. Running `buildkitd` inside its
   own confined Firecracker microVM restores modern `docker build` (cache mounts, secrets, heredocs) with stronger
   isolation than Docker Desktop and no weakening of ADR 0010.
4. **Shadow-corpus testing against real open-source repositories.** Automatically clone and run 15–20 real Compose
   stacks (Postgres, Redis, Next.js/Vite with chokidar, Rails, Django, Go, Rust) and 2 external Firecracker clients
   nightly against `vesper` vs `runc`.
5. **Pre-baked read-only `erofs`/`squashfs` System VM rootfs built in CI (`TD-025`).** Stops reinstalling 56 MB of
   `.apk` packages into tmpfs on every boot, cutting System VM boot time by ~1 s and freeing tmpfs RAM for microVMs.
6. **Transparent macOS host-path staging in `vesperd` (`CE-0009`) and an `apple/containerization` spike for M1/M2.**
   Accept normal macOS paths on `PUT /boot-source` and `PUT /drives/*` (auto-staged into the jail), and measure in 2
   days whether `apple/containerization` covers M1/M2 Docker demand without building Backend B.

### 3. Dividing every estimate by 30: what would have to be true

| Roadmap item | Traditional estimate | Divide by 30 target |
| --- | --- | --- |
| Close `CE-0001`/`CE-0003` (Linux aarch64 reference run + diff) | 2–3 weeks | **0.5–1 day** |
| Flip `vesper` to default Docker runtime (`GH #53`, `G1`–`G4`) | 3–4 weeks | **1 day** |
| Installable macOS UX + packaging (`TD-046`, `GH #59`) | 4–6 weeks | **1.5–2 days** |
| BuildKit microVM + `host.docker.internal` + Rosetta (`TD-039`/`TD-040`) | 4–6 weeks | **1.5–2 days** |
| Parity GA (close 9 CEs, `TD-047` suites, `TD-051` review) | 2–3 months | **2–3 days** |
| Phase 5: Backend B (`GH #56`, `#82`–`#91`) | 12–18 months | **2–3 weeks** |

#### Real constraints (physics, OS/vendor clocks, fixed human capacity)

- **Apple hardware and vendor gates**: Nested virtualization requires M3+ and macOS 15+; Virtualization.framework save
  state is hardware-encrypted and non-portable ([design-v0.md](../specs/design-v0.md#risks-and-limits)); Developer ID
  notarization and `com.apple.vm.networking` entitlement review run on Apple's clock; `sandbox_init` is deprecated
  (`TD-090`).
- **Irreducible wall-clock execution**: The 24-hour soak (`TD-047`) takes 24 real hours; the GCP `c4a-highmem-96-metal`
  upstream pytest run takes 3–4 hours of execution plus `CPUS_ALL_REGIONS` quota approval (32 -> 96,
  [2026-11-12-CE0003-linux-reference-run.md](../exec-plans/completed/2026-11-12-CE0003-linux-reference-run.md)).
- **Fixed human review and decision bandwidth**: One owner reviewing every ADR, council report, and security finding
  cannot scale 30x. Hitting divide-by-30 timelines requires cutting the *number of PRs needing human review* by ~10x via
  narrower scope and mechanical invariants.
- **Irreducible systems debugging in Backend B**: An ARM64 `Hypervisor.framework` vCPU loop, GICv3, virtio device
  models, and Firecracker-binary-compatible snapshot format hit hardware/kernel traps that code generation alone cannot
  parallelize away. Two to three weeks for full Backend B parity is not realistic without dropping binary snapshot
  compatibility or reusing an existing VMM.

#### Inherited constraints (self-imposed policy and architectural baggage)

- **"Zero open compat exceptions at Parity GA" and 38/38 Firecracker route parity before Goal 1 counts as done**
  ([design-v0.md](../specs/design-v0.md#terms)): Forces resolving esoteric deviations (`CE-0007` idle timeout, `CE-0008`
  hardlinked snapshot overwrite, `CE-0011` UFFD, `CE-0013` model sandbox) that no consumer exercises.
- **Per-package owner approval gate** ([AGENTS.md](../../AGENTS.md), `D-066`, `D-098`, `D-112`): Blocking `lz4`, `zstd`,
  `conntrack-tools`, an internal DNS forwarder (`TD-039`), or a microVM kernel (`TD-033`) on individual sign-off turns
  2-hour fixes into multi-day waits.
- **Goal 1 leads Goal 2 (`D-011`) plus the Backend B mandate** ([design-v0.md](../specs/design-v0.md#alternatives-considered)):
  Forces `vesperd` onto macOS even when Backend A lives in the System VM, keeps a ~6,800-line in-memory `--backend model`
  (`src/api.rs` plus `src/api/tests/`) alive as a parallel emulator, and holds back an M3+-only launch.
- **POSIX shell + `socat` guest orchestration (`TD-026`, `vesper-microvm`) and initramfs apk reinstall (`TD-025`)**:
  Inherited from Phase 1 minimalism ([ADR 0002](adr/0002-systemvm-overlay-via-initramfs.md),
  [ADR 0003](adr/0003-systemvm-control-channel.md)); directly caused quoting, locking, half-close, and dual-daemon bugs
  (`TD-093`, `TD-094`, `TD-100`, `TD-103`, `D-112`) that consume review cycles.
- **Adversarial nested-RO-inside-RW `unfs3` hardening (`TD-072`–`TD-083`)**: Seven custom C patches and days of council
  review defending race windows that Docker on Linux does not defend (`TD-073`).
- **Per-slice governance ceremony**: Full EGM, 4-reviewer council, judge, Linear/GitHub dual-tracker sync, and ~450 KB
  of hand-maintained prose ledgers ([firecracker-feature-parity.md](../specs/firecracker-feature-parity.md),
  [decision-log.md](decision-log.md), [tech-debt-tracker.md](../exec-plans/tech-debt-tracker.md)).

#### Verification gaps (missing automated feedback loops)

- **`TD-005` — No System VM runtime CI**: The single largest bottleneck. Zero runtime suites run on PRs; regressions
  are caught only on one M3 Pro via manual `make nightly`.
- **No real-world workload oracle**: Existing suites test scenarios Vesper's authors imagined, not real Docker Compose
  stacks or external Firecracker SDK clients.
- **No Linux aarch64 differential baseline (`CE-0003`, `GH #87`)**: 56–72 upstream pytest failures stay unclassified
  solely because the ~$30 run is gated on "code complete" (`D-024`).
- **Missing automated adversarial/chaos sensors**: Manual councils repeatedly catch bugs that belong in automated
  fuzzers and stress suites (`D-108`'s 9 `vesper-memadmit` defects, static race `TD-104`, unexplained flakes `TD-095`,
  `TD-101`, `TD-102`).
- **Missing cross-bridge observability (`TD-007`)**: The System VM backend lacks per-request tracing across the bridge,
  leaving intermittent failures in `open: watch` until they recur.

### 4. Decisions we are debating that we should test instead

| Debated decision | Cheapest test | Success criteria | Kill / pivot date |
| --- | --- | --- | --- |
| **1. Does Goal 1 (Firecracker API on macOS) or Goal 2 (Docker / sandboxes) have real pull?** (`D-011`) | Ship a minimal M3+ Homebrew alpha exposing `vesper docker`, `vesper fc-api`, and a 1-command `vesper sandbox` demo. Post to HN / Firecracker / AI-agent channels and track usage and issues. | >= 15 external users run a real workload; >= 3 actively call `vesperd`'s Firecracker API directly. | **2026-12-23 (21 days).** If < 3 use `vesperd`'s API directly, invert `D-011`: make microVM containers / agent sandboxes the lead product and freeze unused Firecracker routes. |
| **2. Should we ever build Phase 5 / Backend B for M1/M2?** (`GH #56`, `D-067`) | Add an explicit poll/issue link in `systemvmctl backend-select`'s M1/M2 refusal diagnostic + run a 2-day spike wrapping `apple/containerization` for M1/M2 Docker (no Firecracker snapshots). | >= 30% of downloaders hit the M1/M2 gate **and** explicitly ask for Firecracker API parity (not just Docker). | **2027-01-15 (6 weeks).** Otherwise close `GH #56` and `#82`–`#91` as won't-do; serve M1/M2 only via `runc` or `apple/containerization` if needed. |
| **3. Flip `vesper` to dockerd's default runtime?** (`D-099` `G4`, `GH #53`) | Run 15 real OSS Docker Compose repos (web + DB + file watchers + `docker build`) with `vesper` as default on a *loaded* Mac (browser + IDE active) for 3 days. | >= 13/15 stacks work unchanged; `docker run --rm alpine true` p95 < 2.0 s under real load; 0 leaked VMs or silent data loss. | **2026-12-12 (10 days).** If BuildKit refusal ([ADR 0010](adr/0010-no-container-is-systemvm-root.md)), `TD-067` path limits, or loaded-Mac `G1` drift break > 2 stacks, fix those before flipping. |
| **4. Dedicated microVM kernel vs. warm snapshot pool?** (`TD-033`, `TD-054`, `D-098`, `D-105`, `TD-100`) | Run two 1-day throwaway branches side-by-side: (A) stripped aarch64 kernel (`CONFIG_USERFAULTFD=y`, virtio/ext4 built-in, no initramfs); (B) warm snapshot pool of 2 pre-booted Alpine microVMs. Benchmark `make vesper-default-gate` on a loaded Mac. | Winner achieves `G1` p50 **< 600 ms** on a loaded Mac (2.5x safety margin) and maintains `G2` >= 10 idle containers. | **2026-12-09 (7 days).** Adopt the winner; delete the loser and close `TD-033`/`TD-054` (if B wins, accept `CE-0011` permanently). |
| **5. Wait for "code complete" to run the Linux aarch64 reference?** (`D-024`, `CE-0003`) | Run the ~$30 `c4a-highmem-96-metal` script **now** — [ADR 0007](adr/0007-vesperd-to-backend-a.md) and `GH #172` are already merged. | Committed Linux `{nodeid: outcome}` baseline + all 56–72 failures classified + actual nested-vs-Linux performance ratio measured. | **2026-12-07 (5 days).** If nested KVM physically cannot stay within 20% of Linux bare metal, immediately replace the arbitrary "within 20%" target in [design-v0.md](../specs/design-v0.md#performance-thresholds) with an absolute user-facing latency SLO. |
| **6. BuildKit via dedicated microVM + built-in `host.docker.internal`?** (`ADR 0010`, `TD-039`) | 2-day spike: tiny Go DNS forwarder in `shim/` answering `host.docker.internal` (stripping AAAA without IPv6) + `buildkitd` inside a confined `vesper` microVM exposed as a `docker buildx` builder. | Standard `docker build` (BuildKit on) and unmodified Compose `host.docker.internal` pass `make workflow-suite` + `make systemvm-confine-suite` with zero System VM root escalation. | **2026-12-16 (14 days).** If `buildkitd`-in-microVM passes cleanly, ship it as default; otherwise document `DOCKER_BUILDKIT=0` as permanent and stop revisiting. |

### 5. What we need to ship safely at this pace

Safety under 10x build speed and fixed human review cannot come from humans reading more diffs; it must shift to
automated runtime sensors and narrow blast radii:

1. **Self-hosted Apple Silicon (M3/M4) CI runner (`TD-005`)**: Non-negotiable first investment (~$600 Mac mini M4).
   Every PR touching `shim/`, `launcher/`, `systemvm/`, or `src/proxy` boots a real System VM and runs fast smoke and
   security suites in < 5 minutes; nightly runs full `make nightly` plus 15 OSS Compose stacks.
2. **Three-tier review routing**:
   - **Tier 0 (Auto-merge on green hardware CI)**: tests, docs, benchmarks, non-boundary refactors. Zero council, zero
     human line review.
   - **Tier 1 (Automated invariant + chaos suite)**: internal runtime/performance changes inside existing trust
     boundaries.
   - **Tier 2 (Full human + multi-model council)**: strictly reserved for host sockets, seatbelt profiles
     ([ADR 0012](adr/0012-sandbox-and-signing.md)), `vesper-authz`, share confinement, entitlements, and release cuts.
3. **Executable security and chaos oracles**: Turn the recurring council bug classes (`D-108` memory admission, `TD-093`
   half-close, `TD-103` early reply, `TD-104` lost pause reply) into automated fault-injection and concurrency fuzzers
   run nightly.
4. **Replace POSIX shell guest orchestrators (`vesper-microvm`, `vesper-memadmit`, `vesper-agent`) with typed Go**
   (already built in `shim/`): Eliminates shell quoting/locking/race defects (`TD-026`, `TD-060`, `TD-094`, `D-112`) and
   enables `go test -race`.
5. **Release channels (`alpha` / `stable`) + `vesper doctor` + `vesper rollback`**: Bounded structured logs (`TD-007`)
   and one-command crash bundles so intermittent bugs (`TD-095`, `TD-101`, `TD-102`) carry root cause on first failure.

### 6. What we should stop doing

1. **Stop designing for, tracking, or carrying debt for Phase 5 / Backend B (`GH #56`, `#82`–`#91`).** Stop letting a
   hypothetical `Hypervisor.framework` port distort Backend A choices.
2. **Stop maintaining `--backend model` (`src/api.rs` + 173 handwritten model behavior cases + `CE-0013`) as a parallel
   Firecracker emulator.** `vesperd` already relays to stock Firecracker (`D-063`). Keeping a ~6,800-line fake
   Firecracker creates pure double maintenance (`D-026` had to rewrite 35 captures when replayed against real
   Firecracker). Freeze or remove the model emulator; keep only minimal router/socket/envelope unit tests.
3. **Stop writing custom C patches to `unfs3` (`TD-072`–`TD-083`) for exotic adversarial nested-RO-inside-RW
   macOS-rename races.** Seven C patches and days of council review defended race windows that Docker on Linux does not
   defend (`TD-073`) while zero users can install Vesper.
4. **Stop running multi-model councils on micro-optimizations and low-risk decisions.** `D-112` ran 3 reviewers and 1
   judge to confirm LZO did not beat gzip beyond noise. Reserve councils for trust-boundary and irreversible decisions.
5. **Stop maintaining dual trackers (Linear `WOR-*` + closed `#1`–`#41` + mirrors `#53`–`#104`) and 450 KB of prose
   ledgers.** Pick one tracker (GitHub) and replace multi-paragraph narrative rows with concise, machine-checkable
   tables.
6. **Stop requiring owner approval for non-security internal packages/tools** (`lz4`, `conntrack-tools`, internal Go DNS
   forwarder). Keep human gates exclusively for trust boundaries, spend, public contracts, and releases.
7. **Stop gating the ~$30 Linux reference run (`D-024`) and first external alpha on "code complete / zero open CEs".**

---

## Part 2: Two-person startup starting today with the latest AI tools

Going after Vesper's two customer segments: (A) Mac developers wanting a fast, lightweight, strongly isolated Docker
Desktop replacement, and (B) infra/AI-agent engineers wanting Firecracker microVMs locally on macOS.

### 1. Where we would start

- **Ship `brew install` in Week 1, M3+ Apple Silicon only**, leading with the sharpest wedge: **"Instant local
  Firecracker sandboxes + drop-in Docker on Apple Silicon."**
  - `startup sandbox run` (plus Firecracker API socket) for local AI coding agents and untrusted repos in < 250 ms via a
    warm snapshot pool, with strict default-deny egress.
  - `startup docker up` auto-configuring a Docker CLI context with BuildKit enabled via a dedicated builder microVM and
    clean `$HOME` sharing.
- **Clean two-language stack, zero shell-script orchestration**: Thin Swift `Virtualization.framework` launcher + one
  Go/Rust control daemon inside a **pre-baked read-only `erofs`/`squashfs` System VM** over a single framed vsock RPC
  (gRPC/ttrpc/yamux) — no `socat`, no initramfs apk reinstall on boot.
- **Day-3 hardware CI**: One $600 M4 Mac mini on a desk wired to GitHub Actions, running 10 real OSS Compose stacks and
  an external Firecracker SDK client on every commit.

### 2. What we would deliberately NOT build

- **No Backend B (`Hypervisor.framework` Firecracker port).** Building a custom ARM64 VMM, virtio stack, and
  Firecracker-compatible snapshot serializer for 4–6-year-old M1/M2 Macs is a company-killing trap. (If M1/M2 users want
  Docker later, wrap `apple/containerization` — never write a custom hypervisor.)
- **No in-memory Firecracker emulator (`--backend model`), surface-stub matrix, or 173-case handwritten capture
  registry.** Stock Firecracker *is* the spec; test directly against it.
- **No custom-patched `unfs3` C server defending adversarial nested-RO-inside-RW rename races.** Use Docker's standard
  bind-mount security model for trusted dev repos, and explicit copy-in / ephemeral block snapshots for untrusted agent
  sandboxes.
- **No 38/38 OpenAPI parity gate before launch.** Ship the 10–12 Firecracker endpoints real clients actually call and
  add the rest when a real user hits a 400/404.
- **No `ctr` conformance bureaucracy or 14-workflow governance harness.** Ship behind real workload integration tests
  and targeted trust-boundary tests.
- **No `dockerd` `userns-remap` setup that breaks BuildKit.** Confine builds in a builder microVM instead of forcing
  `DOCKER_BUILDKIT=0`.

### 3. What Vesper's users put up with today that we would get rid of

1. **Zero install/lifecycle UX (`TD-046`)**: Today a user must clone the repo, install Rust + Go + Swift + Python, run
   `make systemvm-prepare`, `make systemvm-up-shares`, `make docker-up`, set `DOCKER_HOST` and `VESPER_SHARES` manually,
   and manage terminals. Replace with `brew install` + `vesper start` (launchd + automatic Docker context).
2. **Broken `docker build` ([ADR 0010](adr/0010-no-container-is-systemvm-root.md) refuses BuildKit)**: Modern
   Dockerfiles fail unless users pass `DOCKER_BUILDKIT=0` and lose `--mount=type=cache`, secrets, and heredocs.
3. **Opt-in `--runtime vesper` and sluggish cold starts**: Default `docker run` silently runs shared-kernel `runc`;
   opting into `--runtime vesper` pays ~1.5–2.2 s cold starts (`D-110`, worse on a loaded Mac) and rejects the 11th idle
   container (`D-108`).
4. **Everyday Docker and share paper cuts**:
   - Unmodified Compose files break on `host.docker.internal` without `extra_hosts` (`TD-039`).
   - Deep trees (> 40 directories or > 1,024-byte paths, `TD-067`) fail with `ENAMETOOLONG` on `node_modules`/Bazel.
   - Atomic editor saves cause 1–3 s `ESTALE` failures (`TD-074`) and `IN_CREATE`/`IN_DELETE` events never fire
     (`TD-038`).
   - `docker run --platform linux/amd64` refuses on `vesper` (`D-103`), and `docker cp`/`diff`/`commit` are refused
     (`D-090`).
   - `vesper-proxy` silently forwards unsupported features with guest-local semantics (`TD-036`).
   - `vesperd` requires manual jail staging (`CE-0009`) instead of accepting normal macOS host paths transparently.
5. **Reinstalling 56 MB of Alpine `.apk` packages on every System VM boot (`TD-025`)** and silent fallback to tmpfs if
   the data disk is refused.
6. **Hard-to-diagnose failures**: Shell + `socat` plumbing (`TD-026`), missing cross-bridge request logs (`TD-007`), and
   `open: watch` flakes (`TD-095`, `TD-101`, `TD-102`) with no `vesper doctor` diagnostic bundle.

### 4. What Vesper could build in two weeks — and what would stop us

Because Vesper already has the hardest primitives working (signed sandboxed Swift launcher, vsock bridge, jailed
Firecracker v1.16.0, Go containerd shim, `vesperd` relay + snapshots + egress NAT, port forwarding, share watching),
six high-leverage items fit in a single 14-day sprint:

| 2-week deliverable | Effort | Leverage |
| --- | --- | --- |
| **1. `vesper start / stop / status / doctor` CLI + Homebrew formula + auto Docker context + launchd plist** (`TD-046` alpha) | 3–4 days | Turns Vesper from a developer Makefile repo into an installable product anyone on M3+ can try in 60 seconds. |
| **2. Dedicated BuildKit microVM (`docker buildx` default builder)** | 3 days | Unblocks modern `docker build` without weakening [ADR 0010](adr/0010-no-container-is-systemvm-root.md). |
| **3. Built-in `host.docker.internal` DNS + AAAA stripping (`TD-039`)** (tiny Go DNS forwarder in `shim/`) | 1–2 days | Fixes unmodified Compose files with zero new Alpine packages. |
| **4. Warm microVM snapshot pool OR stripped microVM kernel (`TD-100`, `TD-033`)** | 2–3 days | Cuts `docker run --runtime vesper` below 500 ms even on a loaded Mac, clearing the real `G1` blocker to flipping default runtime (`GH #53`). |
| **5. `vesper sandbox` CLI + transparent macOS path staging in `vesperd`** | 2 days | Gives Goal 1 its first real dogfood consumer (local AI-agent sandboxes) and removes `CE-0009` staging friction. |
| **6. Self-hosted M4 Mac mini CI runner (`TD-005`) + run the ~$30 GCP Linux baseline (`CE-0003`)** | 1–2 days | Unblocks automated runtime CI on every PR and classifies all 56–72 upstream pytest failures. |

#### What would actually stop us

1. **Internal review and governance process — not engineering time.** Putting all six items through full EGM, 4-reviewer
   councils, judge reviews, per-dependency owner gates, and multi-hundred-line updates to [decision-log.md](decision-log.md),
   [tech-debt-tracker.md](../exec-plans/tech-debt-tracker.md), and
   [firecracker-feature-parity.md](../specs/firecracker-feature-parity.md) stretches a 2-week sprint into 8–10 weeks.
2. **Apple Developer ID signing and notarization (`TD-046`).** An ad-hoc-signed Homebrew alpha can ship in week 1, but
   Gatekeeper-free distribution waits on an Apple Developer ID identity.
3. **Perfectionist detours into adversarial corner cases.** Getting pulled into `TD-067` (40-dir `unfs3` depth),
   `TD-074` (`ESTALE` windows), `TD-104` (lost pause reply), or embedded `dockerd` BuildKit instead of shipping a
   pragmatic `docker buildx` microVM builder with documented limits.
4. **Single-machine hardware contention (`TD-005`).** Sharing one M3 Pro between active development and 20-minute System
   VM suites serializes work and injects timing noise into latency benchmarks (`D-112`).
5. **The `unfs3` architectural ceiling (`TD-067`, `TD-074`, `TD-038`).** Properly replacing `unfs3` so deep
   `node_modules` trees and `IN_CREATE`/`IN_DELETE` work inside microVMs does not fit inside this 2-week sprint
   alongside the six deliverables; ship the alpha with clear error messages on deep paths and replace `unfs3` only when
   real users hit it.
