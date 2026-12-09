---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
---

# Vesper Documentation and README Layout Overhaul

*   **Author:** cityhunteur (drafted via EGM + llm-council workflow)
*   **Status:** Approved (All Architectural Decisions and Open Questions Resolved)
*   **Date:** 2026-12-09
*   **Target Baseline Commit:** `1fbb35b9`

--------------------------------------------------------------------------------

## Overview

Vesper's documentation and `README.md` files grew across two development phases: the Firecracker API parity harness (`vesperd`, matrices, baseline locks, ADRs, ExecPlans) and the System VM plus Docker microVM runtime (`vesper` CLI, `containerd-shim-vesper-v2`, shares, volumes, warm pool, BuildKit builder). The repository holds 10,410 lines across 44 core prose documents and directory `README.md` files, plus 33 ExecPlans (1 active, 32 completed) and 12 ADRs.

This specification defines a structural, stylistic, and automated-verification overhaul of Vesper's Markdown documentation and `README.md` hierarchy. It adopts role-driven Diátaxis layout, plain-engineering prose rules, structured threat fact boxes, and code-coupled documentation checks, while keeping Vesper's GitHub-native Markdown format, Meister / Continuum Signal Nord Mermaid diagrams, Python 3.11+ stdlib-only knowledge-base checker (`harness/check_docs.py`), and parity/ExecPlan governance.

## The Problem

Four structural defects currently slow down human readers and coding agents:

1.  **Flat, role-blind `docs/` layout:** Readers arriving at `docs/` see 8 uppercase files (`DEVELOPMENT.md`, `TESTING.md`, `OBSERVABILITY.md`, `RELIABILITY.md`, `SECURITY.md`, `QUALITY_SCORE.md`, `PLANS.md`, `README.md`), one 1,001-line security monolith, one 624-line bring-up manual (`docs/process/systemvm-bringup.md`), and lowercase governance folders (`specs/`, `design-docs/`, `exec-plans/`, `process/`, `progress/`). Tutorials, procedures, reference tables, test-suite specifications, and architectural explanations are mixed in the same files.
2.  **Oversized code-adjacent `README.md` files:** Vesper keeps 13 code-adjacent EGM contract `README.md` files beside source code. `src/README.md` has grown to 560 lines (43.9 KB) of symbol listings and test-step inventories that overlap with `ARCHITECTURE.md`, `docs/TESTING.md`, and source comments; `src/bin/README.md` (225 lines), `shim/README.md` (187 lines), and `src/api/README.md` (167 lines) duplicate architectural prose outside `docs/`. None of those 13 files is link-checked by `harness/check_docs.py`.
3.  **Stale top-level entry points:** `README.md` still states that Docker containers run on `runc` only and that containerd microVM tasks work with `ctr` but not `dockerd`, omitting the `vesper` CLI (`src/bin/vesper.rs`), `docker run --runtime vesper`, the warm standby pool, thin drives, and `vesper-buildkit` present at `1fbb35b9`. `AGENTS.md:18`, `ARCHITECTURE.md:104, 121, 192`, and `CLAUDE.md:23` still list six Rust binaries instead of seven.
4.  **Link-only doc verification:** `harness/check_docs.py` checks file existence, front matter, reachability, directory indexes, and relative links, but does not verify that documented `make` targets, `vesper`/`vesperd` CLI invocations, `TD-nnn`/`CE-nnnn`/`D-nnn`/`ADR nnnn` registry references, or threat fact-box targets still match the repository.

## Goals

*   Reorganize human-facing Markdown under `docs/` into seven Diátaxis-aligned sections: `start/`, `concepts/`, `operate/`, `security/`, `internals/`, `reference/`, and `contribute/`.
*   Preserve Vesper's machine-checked and governance directories in place (`docs/specs/`, `docs/design-docs/`, `docs/exec-plans/`, `docs/generated/`, `docs/progress/`, `docs/product-specs/`, `docs/references/`) so CI tools (`baselinectl`, `compatexctl`, `contractgen`), ADR links, and parity governance keep working with zero tool-path breakage.
*   Replace the 13 thick code-adjacent EGM `README.md` files with thin pointer `README.md` files (maximum 60 lines each) at the six subsystem roots (`src/`, `shim/`, `launcher/`, `scripts/`, `systemvm/`, `harness/`), migrating deep contracts, wire protocols, and CLI/script references into `docs/internals/` and `docs/reference/`.
*   Update top-level `README.md` to a scannable role-driven structure (light/dark monochrome SVG logo header, concise opener, source quickstart, use cases, properties with threat-model pointers, Mermaid architecture diagram, by-role links, specifications, truthful status at `1fbb35b9`, contributing, licence).
*   Enforce Diátaxis metadata (`page_type`, `audience`) on the seven maintained sections, plain-engineering prose rules (`docs/contribute/writing-docs.md`), structured threat fact boxes in `docs/security/threat-model.md`, and Meister / Continuum Signal Nord styling on Mermaid diagrams.
*   Extend `harness/check_docs.py` (Python 3.11+ stdlib only) with opt-in, config-gated code-coupled checks (`[readmes]`, `[make_targets]`, `[registry_ids]`, `[cli]`, `[threat_model]`, plus manual `--prose-lint`) and update every coupled path across code, scripts, prompts, and tests so `python3 harness/check_docs.py --strict`, `python3 -m unittest discover -s harness/tests`, and `python3 scripts/harness/compute_quality_score.py` (96/100, 9/9 core docs) pass on every PR slice.

## Non-Goals

*   **No Sphinx, reStructuredText (`.rst`), MyST, LaTeX, TikZ, or containerized docs build.** All documentation stays GitHub-native Markdown (`.md`) with Mermaid fenced blocks.
*   **No runtime behaviour, CLI flag, or protocol changes** beyond updating hardcoded doc path strings in diagnostic messages and comments (`shim/internal/backend/docker_linux.go`, `shim/internal/dockerro/dockerro.go`, `src/control.rs`, `scripts/systemvm/build-shim.sh`, `scripts/systemvm/nightly.sh`, `rust-toolchain.toml`, and two comment lines in `systemvm/overlay/`).
*   **No rewriting of archived ExecPlans, historical ADRs, `docs/specs/assets/*.{mmd,png}`, `third_party/`, or append-only history rows (for example `D-137` or `docs/progress/symphony-milestones.md`) for prose style.** Only broken relative links and moved path references inside `docs/exec-plans/`, `docs/design-docs/`, and `docs/specs/` are updated mechanically so `harness/check_docs.py --strict` stays green.
*   **No unrelated security-platform concepts (such as `upatches/`).** Only layout, prose, and verification patterns relevant to Vesper are adopted.
*   **No increase to `AGENTS.md` line budget** (stays at or below `target_lines = 100` via row replacement; `max_lines = 150` remains the hard error limit).
*   **No changes to `.github/workflows/docs.yml`** (CI continues running `unittest` and `check_docs.py --strict`; `--prose-lint` stays manual).

## Locked Owner Decisions

All architectural forks and open questions were resolved by the owner on 2026-12-09:

1.  **Format and diagrams:** GitHub-native Markdown under `docs/` with single-source Mermaid diagrams styled to Meister / Continuum — Signal 3.3.0-rc.1 (no Sphinx, reStructuredText, LaTeX, or TikZ).
2.  **Code-adjacent `README.md` files:** Thin pointer `README.md` files (maximum 60 lines) at the six subsystem roots only (`src/`, `shim/`, `launcher/`, `scripts/`, `systemvm/`, `harness/`); remove the eight leaf code-adjacent READMEs and migrate contracts to `docs/internals/` and `docs/reference/`.
3.  **`docs/` reorganization:** Adopt seven Diátaxis sections (`start/`, `concepts/`, `operate/`, `security/`, `internals/`, `reference/`, `contribute/`) while keeping machine/governance directories (`specs/`, `design-docs/`, `exec-plans/`, `generated/`, `progress/`, `product-specs/`, `references/`) in place.
4.  **Spelling variant:** British English (`behaviour`, `licence`, `virtualisation`, `authorisation`) as Vesper's house rule.
5.  **Moved files:** Move root `docs/*.md` and `docs/process/*` cleanly with atomic in-repo link updates and no stub redirect files.
6.  **Logo assets:** Derive pure-vector `docs/assets/vesper-horizontal-light.svg` and `docs/assets/vesper-horizontal-dark.svg` from `run/assets/vesper-logo-bw.png` and commit them in Slice 4.

## Critical User Journeys (CUJs)

### CUJ 1: First-time macOS developer evaluating Vesper

*   **Given:** A developer opens the Vesper GitHub repository on Apple Silicon (M3+).
*   **When:** They read `README.md` and follow "Quickstart" or "New to Vesper".
*   **Then:** They see an accurate statement of what works at `1fbb35b9` (`vesper` CLI, `docker run --runtime vesper`, `vesperd --backend systemvm`), a working source quickstart (`make systemvm-prepare`, `vesper start`, `docker run --rm --runtime vesper alpine:3.22 true`, `vesper stop`), a light/dark-safe Mermaid architecture diagram, and direct links to `docs/start/quickstart.md` and `docs/start/faq.md`.

### CUJ 2: Security reviewer auditing Vesper's trust boundaries

*   **Given:** A security reviewer wants to judge microVM isolation, `vesper-authz`, `vesper-docker-ro`, and known residuals (such as `CE-0004` or `TD-074`).
*   **When:** They follow "Security reviewers" from `README.md` to `docs/security/security-model.md` and `docs/security/threat-model.md`.
*   **Then:** Every threat under `## Threats` carries a fixed two-column fact table (`Adversary`, `Enforced at`, `Refusal`, `Tests`, `Residual`), with `harness/check_docs.py` confirming every referenced file path, test target, and registry ID exists.

### CUJ 3: Contributor or coding agent modifying Rust, Go, Swift, or System VM code

*   **Given:** An engineer or agent changes `shim/internal/volumes/` or `src/proxy/relay.rs`.
*   **When:** They open `shim/README.md` or `src/README.md` (or start from `AGENTS.md`).
*   **Then:** The subsystem-root `README.md` (under 60 lines) names the subsystem's role, layout, build/test command, and owning pages under `docs/internals/` and `docs/reference/`. Running `python3 harness/check_docs.py --strict` catches broken links, invalid `make` targets, invalid `vesper`/`vesperd` CLI flags, dangling `TD`/`CE`/`D`/`ADR` IDs, or stray leaf `README.md` files.

### CUJ 4: Operator troubleshooting a failed microVM or System VM bring-up

*   **Given:** A user hits `ERR memory`, `ERR volume busy`, an amd64 refusal, or a `vesper doctor` failure.
*   **When:** They open `docs/operate/troubleshooting.md` or `docs/reference/formats-and-locks.md`.
*   **Then:** They find symptom-to-remediation steps separate from architectural rationale, with exact verified commands and error-envelope schemas.

### CUJ 5: Firecracker API consumer and parity evaluator

*   **Given:** An engineer wants to run Firecracker tooling against `vesperd --backend systemvm` (or `--backend model`) and judge parity against Firecracker v1.16.0.
*   **When:** They follow "Specifications" or "By role" from `README.md` to `docs/concepts/backends-and-parity.md`, `docs/reference/cli.md`, `docs/specs/firecracker-feature-parity.md`, and `docs/specs/compat-exceptions.yaml`.
*   **Then:** They see the exact `vesperd` flags (`--backend`, `--stage`, `--tap`, `--network`, `stage`, `store`), the pinned baseline lock revision, every open `CE-nnnn` exception, and the replay/snapshot verification suites.

--------------------------------------------------------------------------------

## Technical Plan (Architecture)

### 1. Target Documentation Taxonomy (`docs/`)

Vesper adopts seven reader-facing Diátaxis sections while retaining Vesper's governance and machine-owned directories in place. Every directory under `docs/` containing scoped Markdown keeps an `index.md` (or `README.md` at `docs/` and `docs/generated/`) linking every child file and subdirectory.

```mermaid
flowchart TB
  accTitle: Vesper Documentation and README Hierarchy
  accDescr: Entry points linking to seven Diataxis sections, preserved governance directories, and six thin subsystem-root READMEs.

  subgraph Entry["Repository Entry Points"]
    readme["README.md
Human landing page"]
    agents["AGENTS.md
Agent map (<=100 lines)"]
    arch["ARCHITECTURE.md
Layers & invariants"]
    contrib["CONTRIBUTING.md
PR, DCO & licence"]
  end

  subgraph Diataxis["docs/ — Reader-Facing Sections"]
    direction TB
    subgraph D1["Onboarding & Operations"]
      start["start/
Quickstart, install, FAQ"]
      concepts["concepts/
Core ideas, glossary"]
      operate["operate/
Bring-up, reliability,
observability, troubleshoot"]
      security["security/
Security & threat model,
entitlements"]
    end
    subgraph D2["Engineering & Reference"]
      internals["internals/
Subsystem contracts,
protocols, guest init"]
      reference["reference/
CLI, formats, files,
scripts & make targets"]
      contribute["contribute/
Dev setup, testing,
writing-docs, plans, harness"]
    end
  end

  subgraph Gov["docs/ — Preserved Governance & Machine Paths"]
    specs["specs/
design-v0, parity, locks"]
    dd["design-docs/
ADRs, core-beliefs, log"]
    plans["exec-plans/
active, completed, debt"]
    gen["generated/
Matrices & nightly"]
    hist["progress/ · product-specs/
references/"]
  end

  subgraph Code["Subsystem-Root Pointer READMEs (<=60 lines)"]
    sub["src/ · shim/ · launcher/
scripts/ · systemvm/ · harness/"]
  end

  readme --> start
  readme --> security
  readme --> specs
  agents --> Diataxis
  agents --> Gov
  agents --> sub
  arch --> internals
  sub --> internals
  sub --> reference

  classDef accent fill:#DCE6F2,stroke:#5E81AC,color:#2E3440,stroke-width:2px
  classDef neutral fill:#F7F9FC,stroke:#616E88,color:#2E3440,stroke-width:1px
  classDef boundary fill:#E5E9F0,stroke:#616E88,color:#2E3440,stroke-width:1px,stroke-dasharray:4 3

  class agents accent
  class readme,arch,contrib,start,concepts,operate,security,internals,reference,contribute,specs,dd,plans,gen,hist neutral
  class sub boundary
```

### 2. Authoritative Ownership Table

Every subject has exactly one owning document (`docs/README.md` carries this table and links to it):

| Subject | Authoritative document |
|---|---|
| Component boundaries, L0–L5 dependency layering, system invariants | `ARCHITECTURE.md` |
| Product requirements, phases, verification plan | `docs/specs/design-v0.md` |
| Per-route and per-field parity status | `docs/specs/firecracker-feature-parity.md` |
| Pinned upstream revisions & compatibility exceptions | `docs/specs/design-v0.baselines.lock.yaml`, `docs/specs/compat-exceptions.yaml` |
| Rust crate, proxy, ports, and control-client contracts | `docs/internals/control-plane.md` |
| `src/api` route-family state machine & `ErrorEnvelope` behaviour | `docs/internals/api-state-machine.md` |
| Go shim, authz plugin, `docker-ro`, shares, volumes, warm pool | `docs/internals/shim-and-guest.md` |
| Swift launcher, Virtualization.framework policy, proxy bridge convention | `docs/internals/launcher-and-bridge.md` |
| Alpine System VM overlay, `vesper-agent`, `vesper-microvm`, `vesper-vesperd`, `vesper-memadmit`, `vesper-data` | `docs/internals/systemvm-overlay.md` |
| CLI syntax, flags, subcommands, and exit codes (all 7 Rust binaries) | `docs/reference/cli.md` |
| Lock file, registry, and `ErrorEnvelope` schemas | `docs/reference/formats-and-locks.md` |
| Host/guest file paths, sockets, vsock ports, and environment variables | `docs/reference/files-and-sockets.md` |
| `Makefile` targets and scripts under `scripts/` | `docs/reference/scripts-and-make-targets.md` |
| User installation (source + pre-release Homebrew/launchd templates) | `docs/start/install.md` |
| macOS signing, notarisation, and entitlements packaging | `docs/operate/macos-packaging.md` |
| Symptom-to-remediation tables (including shim and agent diagnosis loop) | `docs/operate/troubleshooting.md` |
| Security boundaries, review rules, threat model, entitlements/seatbelt | `docs/security/{security-model,threat-model,entitlements-and-sandbox}.md` |
| Writing rules, Diátaxis page types, Mermaid standard | `docs/contribute/writing-docs.md` |
| Evidence labels (`Verified`, `Intended`, `Proposed`, `Unknown`) | `docs/README.md#evidence-labels` |
| Decisions and architectural rationale | `docs/design-docs/adr/index.md`, `docs/design-docs/decision-log.md` |
| Known gaps and tech debt | `docs/exec-plans/tech-debt-tracker.md` |

### 3. Complete Mapping of `docs/` Files to Target Locations

| Current path | Target path | `page_type` | `audience` | Notes |
|---|---|---|---|---|
| `docs/README.md` | `docs/README.md` | index (3-key) | — | Portal to 7 sections + preserved governance dirs; keeps `## Evidence labels` |
| *(new)* | `docs/start/index.md` | index (3-key) | — | Section index |
| *(new)* | `docs/start/quickstart.md` | `tutorial` | `users` | Verified source quickstart (`make systemvm-prepare`, `vesper start`, `docker run --rm --runtime vesper alpine:3.22 true`, `vesper stop`) + `vesperd` smoke |
| *(new)* | `docs/start/install.md` | `how-to` | `users` | Source build + pre-release Homebrew (`packaging/homebrew/vesper.rb`) and launchd templates explicitly labelled as templates that do not yet boot from a clean install (gap logged in `tech-debt-tracker.md`) |
| *(new)* | `docs/start/how-it-works.md` | `explanation` | `users` | Walkthrough of `vesperd` and Docker microVM paths with Mermaid diagram |
| *(new)* | `docs/start/faq.md` | `explanation` | `users` | M1/M2 vs M3+, `vesper` vs `vesper-runc`, amd64, volumes, BuildKit, Gate G4 status |
| *(new)* | `docs/concepts/index.md` | index (3-key) | — | Section index |
| *(new)* | `docs/concepts/glossary.md` | `reference` | `users` | Single glossary (`ARCHITECTURE.md` keeps a one-line `## Terms` linking here because `:207` and `:259` link `#terms`) |
| *(new)* | `docs/concepts/backends-and-parity.md` | `explanation` | `users` | Backend A vs Backend B, baseline lock, measured parity vs route stubs |
| *(new)* | `docs/concepts/docker-microvms.md` | `explanation` | `users` | `vesper` vs `vesper-runc`, NFSv3 shares, named volume drives, warm pool, deviations |
| *(new)* | `docs/operate/index.md` | index (3-key) | — | Section index |
| `docs/process/systemvm-bringup.md` | Split per Section 4 below | `how-to` | `operators` | Operator steps in `docs/operate/systemvm-bringup.md`; internals and test suites split per Section 4 |
| `docs/process/shim-operations.md` | `docs/operate/shim-operations.md` | `how-to` | `operators` | Shim procedures; troubleshooting rows consolidated into `docs/operate/troubleshooting.md` |
| `docs/RELIABILITY.md` | `docs/operate/reliability.md` | `explanation` | `operators` | Reliability expectations, memory admission, overcommit, soak gates; strip dated bug-fix stories |
| `docs/OBSERVABILITY.md` | `docs/operate/observability.md` | `reference` | `operators` | Logs, reports, metrics, `vesper doctor`; move `Agent diagnosis loop` to `troubleshooting.md` |
| `docs/process/nightly-evidence.md` | `docs/operate/nightly-evidence.md` | `how-to` | `operators` | Nightly hardware evidence capture and publishing |
| `docs/process/macos-packaging.md` | `docs/operate/macos-packaging.md` | `how-to` | `operators` | Signing, notarisation, and entitlements packaging (user install lives in `start/install.md`) |
| *(new)* | `docs/operate/troubleshooting.md` | `how-to` | `operators` | Symptom-to-remediation tables (`ERR memory`, `volume busy`, amd64, builder RAM, NFS `ESTALE`, shim troubleshooting, agent diagnosis loop) |
| *(new)* | `docs/security/index.md` | index (3-key) | — | Section index |
| `docs/SECURITY.md` | Split into `docs/security/{security-model,threat-model,entitlements-and-sandbox}.md` per Section 4 | `explanation` / `reference` | `security-reviewers` | Every moved claim re-verified against code (fixing stale `SECURITY.md:994-995`) |
| *(new)* | `docs/internals/index.md` | index (3-key) | — | Section index |
| `src/README.md` | `docs/internals/control-plane.md` | `explanation` | `contributors` | Rust crate contracts, proxy relay, ports, control client (layering stays in `ARCHITECTURE.md`) |
| `src/api/README.md` | `docs/internals/api-state-machine.md` | `explanation` | `contributors` | `src/api` route-family handlers, pre-boot/post-boot guards, `AppState`, `ErrorEnvelope` behaviour |
| `shim/README.md` | `docs/internals/shim-and-guest.md` | `explanation` | `contributors` | `containerd-shim-vesper-v2`, `vesper-authz`, `vesper-docker-ro`, `vesper-console`, warm handoff, volumes, shares, `#guest-session-protocol` |
| `launcher/README.md` | `docs/internals/launcher-and-bridge.md` | `explanation` | `contributors` | `vesper-vmlauncher`, Virtualization.framework policy, vsock bridge, FSEvents watcher, `#proxy-bridge-convention` |
| `systemvm/overlay/README.md` + bring-up internals | `docs/internals/systemvm-overlay.md` | `explanation` | `contributors` | Alpine overlay, `vesper-agent`, `vesper-microvm`, `vesper-vesperd`, `vesper-memadmit`, `vesper-data`, control channel, runtime services |
| *(new)* | `docs/reference/index.md` | index (3-key) | — | Section index |
| *(new)* | `docs/reference/cheat-sheet.md` | `reference` | `operators` | One-page quick lookup of common `vesper`, `make`, `cargo`, and `docker` commands |
| `src/bin/README.md` | `docs/reference/cli.md` | `reference` | `operators` | Flags, subcommands, exit codes, and sockets for all 7 Rust binaries (`vesper`, `vesperd`, `vesper-proxy`, `systemvmctl`, `baselinectl`, `compatexctl`, `contractgen`) |
| `scripts/README.md` + `scripts/*/README.md` | `docs/reference/scripts-and-make-targets.md` | `reference` | `contributors` | Single lookup table for `Makefile` targets and scripts (drops stale `scripts/harness/check_docs.py` instructions) |
| *(new)* | `docs/reference/files-and-sockets.md` | `reference` | `operators` | Host paths, System VM paths, System VM bridge vsock ports (`1024`, `2375`, `2400`, `2401`), microVM guest vsock ports (`1025`, `1026`, `1028+`, `1040` conditional), environment variables |
| *(new)* | `docs/reference/formats-and-locks.md` | `reference` | `contributors` | Schemas for `design-v0.baselines.lock.yaml`, `compat-exceptions.yaml`, `systemvm-image.lock.yaml`, `systemvm-packages.lock.yaml`, `ErrorEnvelope` |
| *(new)* | `docs/contribute/index.md` | index (3-key) | — | Section index |
| `docs/DEVELOPMENT.md` | `docs/contribute/development.md` | `how-to` | `contributors` | Toolchain, build, local dev loop, code generation |
| `docs/TESTING.md` + bring-up suite sections | `docs/contribute/testing.md` | `reference` | `contributors` | Test tiers, suite inventory, commands, verification bundles (drops stale `scripts/harness/check_docs.py` instructions) |
| *(new)* | `docs/contribute/writing-docs.md` | `reference` | `contributors` | Self-contained style guide (no external repo or `.agents/` paths) |
| `docs/PLANS.md` | `docs/contribute/plans.md` | `reference` | `contributors` | ExecPlan structure and lifecycle |
| `docs/process/harness-engineering.md` | `docs/contribute/harness-engineering.md` | `explanation` | `contributors` | Harness design, sensors, verification bundles, doc-gardening (drops stale `scripts/harness/check_docs.py` instructions) |
| `docs/process/baseline-governance.md` | `docs/contribute/baseline-governance.md` | `how-to` | `contributors` | Updating the Firecracker baseline lock and parity metadata |
| `docs/process/compat-exceptions.md` | `docs/contribute/compat-exceptions.md` | `how-to` | `contributors` | Opening, auditing, and closing `CE-nnnn` entries |
| `docs/QUALITY_SCORE.md` | `docs/contribute/quality-score.md` | `reference` | `contributors` | Quality score rubric (9 core docs) and history |
| `docs/devlog.md` | `docs/references/devlog.md` | *(3-key only)* | — | Historical development log moved beside `docs/references/archive/`; linked from `docs/references/index.md` |
| `docs/process/index.md` | *(removed in Slice 3)* | — | — | Replaced by `docs/operate/` and `docs/contribute/` |
| `docs/specs/*`, `docs/design-docs/*`, `docs/exec-plans/*`, `docs/generated/*`, `docs/progress/*`, `docs/product-specs/*`, `docs/references/*` | **Kept in place** | *(existing front matter untouched)* | — | Machine-checked specs, ADRs, decision log, 33 ExecPlans, milestone log, generated matrices |

### 4. Exact Section Split Tables (`docs/SECURITY.md` and `docs/process/systemvm-bringup.md`)

To preserve every cross-file `#anchor` slug during Slice 3, moved sections keep their exact heading text in Slice 3. Any heading restyling happens in Slice 5 together with inbound anchor updates in the same commit. The Slice 3 migration script rebases outbound relative links on every moved file and applies an explicit `(old_path, old_fragment) -> (new_path, new_fragment)` table.

#### Split A: `docs/SECURITY.md` (1,001 lines -> 3 pages)

| Source heading in `docs/SECURITY.md` | Destination page | Notes |
|---|---|---|
| `## Trust boundaries`, `## Host exposure rules`, `## Security-sensitive changes`, `## Required checks`, `## Review rules`, `## Links` | `docs/security/security-model.md` | Owns boundaries, exposure rules, and human approval/review gates |
| `## Entitlements`, `## Seatbelt profiles (ADR 0012)` | `docs/security/entitlements-and-sandbox.md` | Reference for macOS entitlements and SBPL profiles |
| `## Published ports (GH #28, ADR 0005)`, `## Shared host directories (GH #29)`, `## System VM data disk (GH #164)`, ``## `vesperd` microVMs in the System VM (ADR 0007, slice 3)``, ``## Network interfaces for `vesperd` microVMs (CE-0010)``, ``## Egress for `vesperd` microVMs (ADR 0008)``, `## Share network for the shim's microVMs (ADR 0009, GH #160)`, ``### Shares for `vesper` containers (ADR 0011 slice 4, D-086)``, `### The share server (GH #160 M3)`, `## Container confinement (ADR 0010, GH #194)`, `### The read-only view of Docker's API for containers (TD-110, D-127)`, `### The DNS forwarder for containers (TD-039, D-117)`, `## Staging and the snapshot store (ADR 0007, slice 5)`, ``## `vesperd --backend systemvm` on macOS (ADR 0007, slice 4)``, `## Private microVM sessions (ADR 0006)`, `### MicroVM size (TD-048, D-051)` | `docs/security/threat-model.md` | Re-verify every claim against code; fix stale `SECURITY.md:994-995` ("dockerd refuses the runtime"); structure concrete threats under `## Threats` with mandatory 5-key fact tables while preserving legacy anchors where referenced by `design-v0.md` |

#### Split B: `docs/process/systemvm-bringup.md` (624 lines -> 4 pages)

| Source heading in `docs/process/systemvm-bringup.md` | Destination page | Notes |
|---|---|---|
| `## Pinned image`, `## Nested virtualization and backend selection (GH #17)`, `## Commands`, `## Make targets`, `## Reproducibility`, `## Bumping the pinned image`, `## Persistent data disk (GH #164)`, `## Docker ingress (GH #15)` + `### Published ports` / `### Bind mounts` / `### DNS and network defaults` / `### Cross-architecture containers`, ``## `vesperd --backend systemvm` (ADR 0007, slice 4)``, `## Staging, the store and snapshots (ADR 0007, slice 5)` | `docs/operate/systemvm-bringup.md` | Operator bring-up and workflow procedures (schema details link to `docs/reference/formats-and-locks.md`) |
| `## Overlay and packages (ADR 0002)`, `## Control channel (ADR 0003)`, `## Runtime services (GH #14)`, `## Backend A: Firecracker microVMs inside the System VM (GH #18)`, `## OCI image to ext4 rootfs (GH #19)`, `## MicroVM per container (GH #20)`, `## containerd shim v2 (GH #22, ADR 0004)`, `## Block-first rootfs preparation (GH #24)`, `## Shim restart resilience (GH #25)`, `## MicroVM vsock transport (GH #23, in progress)`, ``## `vesperd` microVMs (ADR 0007, slice 3)``, `## runc sessions inside microVMs (GH #23, ADR 0006)` | `docs/internals/systemvm-overlay.md` | Merged cleanly with migrated `systemvm/overlay/README.md` (Slice 2 creates the base page; Slice 3 folds these sections in) |
| `## Proxy bridge convention` | `docs/internals/launcher-and-bridge.md` | `src/control.rs:5` updated to point here |
| `### Developer workflow suite (GH #31)`, `### Docker API conformance (GH #27)`, `## Reliability suite (GH #16)`, `## Parity and performance baseline (GH #21)`, `## ctr conformance (GH #26)` | `docs/contribute/testing.md` | Consolidated with test suite inventory |

### 5. Subsystem-Root `README.md` Contract (Thin Pointers Only)

Only six code directories retain a `README.md`, each capped at **60 lines** (enforced by `[readmes]` in `harness/check_docs.py`):

*   **Six subsystem-root pointer READMEs (`<= 60` lines each):**
    1.  `src/README.md` — crate overview, module list, `make build && cargo test`, links to `docs/internals/control-plane.md`, `docs/internals/api-state-machine.md`, `docs/reference/cli.md`.
    2.  `shim/README.md` — Go module overview, binaries built, `make shim-test`, links to `docs/internals/shim-and-guest.md` and `docs/operate/shim-operations.md` (temporarily `docs/process/shim-operations.md` in Slice 2).
    3.  `launcher/README.md` — Swift package overview, entitlements note, build command, link to `docs/internals/launcher-and-bridge.md`.
    4.  `scripts/README.md` — subdirectory table (`ci/`, `harness/`, `licenses/`, `macos/`, `systemvm/`), link to `docs/reference/scripts-and-make-targets.md`.
    5.  `systemvm/README.md` *(replaces `systemvm/overlay/README.md`)* — Alpine System VM overlay overview, image/package lock pointers, link to `docs/internals/systemvm-overlay.md` and `docs/operate/systemvm-bringup.md` (temporarily `docs/process/systemvm-bringup.md` in Slice 2).
    6.  `harness/README.md` — knowledge-base linter & prompt directory overview, `check_docs.py` invocation, required-file pointer (keeping `harness/check_docs.py:210` accurate), link to `docs/contribute/harness-engineering.md` (temporarily `docs/process/harness-engineering.md` in Slice 2).
*   **Removed leaf READMEs (Slice 2 — PR description must list destination or "dropped" for every removed section):**
    *   `src/api/README.md`, `src/bin/README.md`, `scripts/ci/README.md`, `scripts/harness/README.md`, `scripts/licenses/README.md`, `scripts/macos/README.md`, `scripts/systemvm/README.md`, `systemvm/overlay/README.md`.
*   **Preserved non-subsystem READMEs (allowed by `[readmes].allowed`):**
    *   `README.md`, `docs/README.md`, `docs/generated/README.md`, plus `third_party/` (pruned by `ignore_dirs`).

Pointer template (Documentation links point to the subsystem's actual owning pages):

```markdown
# <directory>/

One-sentence description of what this subsystem owns.

## Layout

| Path | Role |
|---|---|
| `...` | ... |

## Build and test

```sh
<exact command>
```

## Documentation

- <Owning page 1>
- <Owning page 2>
```

### 6. Top-Level `README.md` Anatomy

1.  **Header block:** Centered `<picture>` using pure-vector `docs/assets/vesper-horizontal-dark.svg` and `docs/assets/vesper-horizontal-light.svg` plus a one-line link row (`docs · architecture · security · parity`).
2.  **Three-sentence opener:** What Vesper is, pre-release status, and hardware/OS requirement (macOS 15+, Apple Silicon M3+ for nested virtualisation).
3.  **Quickstart:** Source path (`make systemvm-prepare`, `vesper start`, `docker run --rm --runtime vesper alpine:3.22 true`, `vesper stop`) and link to `docs/start/quickstart.md` and `docs/start/install.md`.
4.  **Use cases:** Plain bulleted list (Firecracker API dev/testing on macOS, isolated Docker microVMs via `--runtime vesper`, upstream Firecracker integration suite execution).
5.  **Properties:** Each item names the enforcing mechanism and ends with a link to `docs/security/threat-model.md` stating where each stops.
6.  **How it works:** Single theme-safe Meister / Continuum Signal Nord Mermaid flowchart linking `docs/start/how-it-works.md` and `ARCHITECTURE.md`.
7.  **By role:** Entry links for New users, Operators, Firecracker API users, Security reviewers, and Contributors.
8.  **Specifications:** Links to `docs/specs/design-v0.md`, `docs/specs/firecracker-feature-parity.md`, `docs/specs/design-v0.baselines.lock.yaml`, `docs/specs/compat-exceptions.yaml`, and `docs/design-docs/adr/index.md`.
9.  **What works today (truthful at `1fbb35b9`):** Compact table reflecting `vesper` CLI, `docker run --runtime vesper` (citing dated `33/33` suite and `14/15` Compose corpus evidence and stating Gate G4 default-runtime flip remains owner-gated), warm standby pool, `vesper-buildkit`, `vesperd --backend systemvm`, and Backend B (`Not started`).
10. **Project status, Contributing, Licence:** Badges, pointer to `CONTRIBUTING.md` (DCO) and `AGENTS.md`, BSL 1.1 → Apache-2.0 licence notice and trademark disclaimers.

### 7. Metadata, Prose Rules, and Mermaid Standard (`docs/contribute/writing-docs.md`)

#### Front matter schema (comment-free copyable template)
Required only for non-index Markdown files under `[front_matter].page_metadata_dirs` (the 7 Diátaxis directories):

```yaml
---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: operators
---
```

*   Valid `page_type`: `tutorial`, `how-to`, `explanation`, `reference`.
*   Valid `audience`: `users`, `operators`, `security-reviewers`, `contributors`.
*   Do **not** place inline `#` comments on YAML values (`harness/check_docs.py:109-111` reads the entire text after `:` as the value).
*   Only `docs/README.md` and `*/index.md` files under `docs/` require 3-key front matter (`status`, `owner`, `last_reviewed`).
*   `ARCHITECTURE.md`, `docs/specs/*.md`, `docs/design-docs/*`, `docs/exec-plans/tech-debt-tracker.md`, `docs/progress/symphony-milestones.md`, and `docs/references/*` keep their existing 3-key front matter (exempt from `page_type`/`audience`).
*   `AGENTS.md`, `WORKFLOW.md`, `docs/generated/*`, `docs/exec-plans/active/*`, `docs/exec-plans/completed/*`, root `README.md`, and the 6 subsystem-root pointer `README.md` files require no front matter.

#### Prose rules (self-contained in `docs/contribute/writing-docs.md`)
*   **Scope:** Applies to `maintained` paths (the 7 Diátaxis directories, root `README.md`, and the 6 subsystem pointer READMEs). `AGENTS.md`, `docs/specs/`, `docs/design-docs/`, `docs/exec-plans/`, `docs/progress/`, and `docs/references/` are exempt from prose and heading rules.
*   **One page type per page:** Do not mix tutorial steps, reference tables, and explanations; link to the owning page.
*   **Headings:** Sentence case, no leading "The", no "Topic: detail" colons, no numbering.
*   **Voice and tense:** Present tense, active voice, named actor. Describe what exists; commit messages and `docs/design-docs/decision-log.md` hold history.
*   **Plain formatting:** No bold or italics for emphasis, no bold lead-in labels on list items (use tables for labeled values), no em-dashes (`—`) or `--` as prose connectors, no arrows (`→←↔⇒`), check/cross marks (`✓✔✗✘`), or emojis. **Explicit exception:** Vesper's Evidence labels (`**Verified**`, `**Intended**`, `**Proposed**`, `**Unknown**`) keep their bold form and remain defined in `docs/README.md#evidence-labels`.
*   **Plain words:** Remove filler ("simply", "just", "easily", "obviously", "please", "in order to") and promotional adjectives ("seamless", "robust", "comprehensive", "crucial", "leverage", "elevate", "streamline", "delve").
*   **Security claims:** Name the enforcing mechanism and link its limit or residual (`TD-nnn` / `CE-nnnn`).
*   **Threat model fact boxes (`docs/security/threat-model.md`):** Each `###` threat under `## Threats` ends with one two-column Markdown table carrying exactly five rows: `Adversary`, `Enforced at`, `Refusal`, `Tests`, `Residual`.
*   **House spelling:** British English (`behaviour`, `licence`, `virtualisation`, `authorisation`).

#### Mermaid diagram standard (Meister / Continuum — Signal 3.3.0-rc.1)
*   One single GitHub-rendered Mermaid source block per diagram (no separate external theme config files).
*   Every block declares `accTitle:` and `accDescr:`.
*   Maximum 5 nodes per horizontal rank (`TB` for dense graphs, `LR` for short pipelines); maximum 3 lines (~24 chars/line) per node; use Mermaid Markdown strings `"..."` for line breaks instead of `<br/>`.
*   Every `classDef` explicitly sets all three properties: `fill`, `stroke`, and `color` (so text stays legible in both GitHub Light and GitHub Dark themes). Use Signal Nord roles (`#DCE6F2`/`#5E81AC`/`#2E3440` Frost Blue focal, `#F7F9FC`/`#616E88`/`#2E3440` neutral, `#E5E9F0`/`#616E88`/`#2E3440` boundary, `#DFEBD8`/`#5B7F4A`/`#2E3440` verified/outgoing, `#F2DFE2`/`#BF616A`/`#2E3440` guard/fault).
*   Existing `docs/specs/assets/*.{mmd,png}` diagrams are out of scope.

### 8. Code-Coupled Checker Extensions (`harness/check_docs.py` & `harness/config.toml`)

All new checks stay Python 3.11+ stdlib-only and are **strictly opt-in via `harness/config.toml` tables**. If a table is omitted, that check runs nothing — keeping `harness/tests/test_check_docs.py`'s `TemporaryDirectory` fixtures and `harness/install.py` portable. If an enabled table names a source file that is missing on disk, the check emits one error naming the table.

One shared config key defines `maintained` paths: `["README.md", "src/README.md", "shim/README.md", "launcher/README.md", "scripts/README.md", "systemvm/README.md", "harness/README.md", "docs/start/*.md", "docs/concepts/*.md", "docs/operate/*.md", "docs/security/*.md", "docs/internals/*.md", "docs/reference/*.md", "docs/contribute/*.md"]` (using `fnmatch` where `*` matches `/`, keeping existing `scope = ["AGENTS.md", "ARCHITECTURE.md", "WORKFLOW.md", "docs/*.md"]`).

| Config table | Exact specification |
|---|---|
| `[front_matter]` (`page_metadata_dirs`, `page_types`, `audiences`) | Require `page_type` and `audience` only on non-index, non-template files inside `page_metadata_dirs`. Keep `docs/*.md` discovery unchanged. |
| `[readmes]` (`allowed`, `pointers`, `max_lines = 60`, `ignore_dirs = ["third_party", "run", "build", "target"]`) | Walk repo with `os.walk` pruning dot-directories and `ignore_dirs` (no `git` subprocess). Error on: any `README.md` not in `allowed`, any missing `pointers` file, or any `pointers` file exceeding `max_lines`. Link-check root `README.md` and the 6 `pointers` inside this pass (do **not** add them to `scope`, so no front-matter or reachability conflicts occur). |
| `[make_targets]` (`makefile = "Makefile"`, `paths = "maintained"`) | Parse targets matching `^([A-Za-z0-9_.-]+):(?!=)` (excluding `.PHONY`). Scan inline code spans and `sh`/`bash`/`console` fenced blocks in `maintained` paths. After a `make` token, validate every token up to `&&`, `;`, `\|`, or EOL matching `^[A-Za-z0-9_.-]+$`; skip tokens containing `=`, `*`, `<`, `[`, `/`, or starting with `-`. |
| `[cli]` (`binaries = ["vesper", "vesperd"]`, `paths = "maintained"`) | Verify `vesper` and `vesperd` only (the other 5 binaries are verified by review). Extract subcommands and flat flag set from `src/bin/vesper.rs` and `src/bin/vesperd.rs` using multi-line-aware `#[arg(...long...)]` parsing (`long = "x"` when set, else field name with `_` → `-`). Scan `sh`/`bash`/`console` fences in `maintained` paths where commands begin with `vesper`, `vesperd`, `cargo run --bin <name> --`, or `./target/{debug,release}/<name>`. Validate every `--flag` against that binary's flat flag set and any bare word immediately after the binary name against its subcommand set. No per-subcommand or runtime-constraint checks. |
| `[registry_ids]` (`compat`, `tech_debt`, `decisions`, `adr_dir`) | Extract canonical declarations: `^\s*-\s*id:\s*(CE-\d{4})\b` in `compat-exceptions.yaml`, `^\|\s*(TD-\d{3})\s*\|` in `tech-debt-tracker.md`, `^\|\s*(D-\d{3})\s*\|` in `decision-log.md`, and `^(\d{4})-.*\.md$` filenames in `docs/design-docs/adr/`. Scan raw lines (including inline code) across `docs/`, root `README.md`, and the 6 pointers with `(?<![\w/-])(CE-\d{4}|TD-\d{3}|D-\d{3}|ADR \d{4})(?![\w-])` (the `/` lookbehind naturally skips `run/TD-130/…` and `run/TD-129/…`). Alias forms such as `ADR-0011` are explicitly unchecked. |
| `[threat_model]` (`path = "docs/security/threat-model.md"`) | Require every `###` heading under `## Threats` to end with a two-column table holding exact keys `Adversary`, `Enforced at`, `Refusal`, `Tests`, `Residual`. Validate `Enforced at` backticked repo paths exist (stripping `:line`); validate `Tests` backticked `make <target>` targets, existing repo paths (e.g. `shim/internal/authz`, `src/api/tests/envelopes.rs`, `scripts/...`), or `none (<ID>)`; validate `Residual` registry IDs or `none`. Missing box or missing key is an error. Proves references exist, not coverage adequacy. |
| `--prose-lint` (CLI flag, manual warning-only) | Scans `maintained` paths only. Flags banned AI-slop/filler words, em-dashes (`—`), arrows (`→←↔⇒`), check/cross marks (`✓✔✗✘`), emojis, and bold list-item lead-ins (exempting Evidence labels and code blocks). Emits warnings only; never fails `--strict`; `.github/workflows/docs.yml` is unchanged. |

#### Per-slice activation schedule

| Slice | Enabled in `harness/config.toml` | Local & CI verification |
|---|---|---|
| Slice 1 | `[registry_ids]`, `[make_targets]`, `[cli]`; `page_metadata_dirs = ["docs/contribute"]`; delete `broken_doc_links()` from `scripts/harness/janitor_scan.py` | `check_docs.py --strict`, `unittest`, `compute_quality_score.py` (96/100, 9/9), `janitor_scan.py` |
| Slice 2 | Enable `[readmes]`; add `docs/internals`, `docs/reference` to `page_metadata_dirs` | Same as Slice 1 |
| Slice 3 | Add `docs/start`, `docs/concepts`, `docs/operate`, `docs/security` to `page_metadata_dirs`; enable `[threat_model]` | Same as Slice 1 + `make build && make lint`, `ulimit -n 4096 && cargo test`, `make shim-test`, `make contract-check && make contract-test` (touches `src/control.rs`, `shim/`, `systemvm/overlay/`) |
| Slice 4 | No new rules (editorial/visual polish + pure-vector logo SVGs) | Same as Slice 1 + light/dark GitHub preview check |
| Slice 5 | Run `check_docs.py --strict --prose-lint` manually + deleted-path grep gate | Same as Slice 1 + manual `--prose-lint` review |

### 9. Complete Hardcoded Path Coupling Map (Audited at `1fbb35b9`)

Updates cover Markdown links, inline-code path literals, comments, and runtime diagnostics (leaving `third_party/` and append-only historical decision rows untouched):

1.  `harness/config.toml` — `[required].files`, `[mentions]`, line 61 comment (`docs/PLANS.md` → `docs/contribute/plans.md`), new config tables per activation schedule.
2.  `harness/check_docs.py` — line 406 hint (`docs/PLANS.md` → `docs/contribute/plans.md`); keep line 210 hint valid with trimmed `harness/README.md`.
3.  `harness/tests/test_check_docs.py` — add unit tests for all new checks (including 60/61 lines, missing pointer, stray README, ignored dir, missing-source error).
4.  `harness/prompts/bootstrap.md`, `entropy-sweep.md`, `update-architecture-viz.md` — update moved doc paths and deleted leaf README paths (`doc-gardening.md` has no moved paths).
5.  `harness/README.md:45` — `docs/PLANS.md` → `docs/contribute/plans.md`.
6.  `scripts/harness/compute_quality_score.py:16-25` — update the 5 moved entries in `CORE_DOCS`, keeping 9 entries total (`docs/SECURITY.md` → `docs/security/security-model.md`).
7.  `scripts/harness/janitor_scan.py` — remove `broken_doc_links()` in Slice 1 (`harness/check_docs.py` is the single link checker since `TD-012`) and update `docs/README.md:110`.
8.  `scripts/systemvm/build-shim.sh:7` (`docs/DEVELOPMENT.md` → `docs/contribute/development.md`) and `scripts/systemvm/nightly.sh:10` (`docs/process/nightly-evidence.md` → `docs/operate/nightly-evidence.md`).
9.  `shim/internal/backend/docker_linux.go:146, 307` (`docs/process/systemvm-bringup.md` → `docs/operate/systemvm-bringup.md`), `shim/internal/dockerro/dockerro.go:10` (`docs/SECURITY.md` → `docs/security/security-model.md`), `src/control.rs:5` (`docs/process/systemvm-bringup.md` → `docs/internals/launcher-and-bridge.md`).
10. `rust-toolchain.toml:2` (`docs/DEVELOPMENT.md` → `docs/contribute/development.md`), `docs/specs/systemvm-image.lock.yaml:5` (`docs/process/systemvm-bringup.md` → `docs/operate/systemvm-bringup.md`).
11. `systemvm/overlay/etc/init.d/vesper-share-notify:6` and `systemvm/overlay/usr/local/bin/vesper-share:19` (`docs/SECURITY.md` → `docs/security/threat-model.md` — comment-only edits; note they change overlay archive bytes on next `make systemvm-prepare`).
12. `Makefile:300` (`docs/process/nightly-evidence.md` → `docs/operate/nightly-evidence.md`), `.github/SECURITY.md:22` (link both `docs/security/security-model.md` and `docs/security/threat-model.md`).
13. Top-level & index files: `AGENTS.md` (replace `src/bin/` row with `systemvm/` in Slice 2; update moved paths in Slice 3; fix "six" → "seven Rust binaries"; stay ≤ 100 lines), `ARCHITECTURE.md` (update 10 deleted-README links in Slice 2; fix "six" → "seven" at `:104, 121, 192` and add `vesper`; keep `## Terms`), `CLAUDE.md:23` (add `vesper` to `bin/` + update doc paths), `CONTRIBUTING.md`, `WORKFLOW.md:95-105`, `README.md`, `docs/README.md`, `docs/references/index.md`, `docs/contribute/index.md`, `docs/product-specs/index.md:29`.
14. Historical links & split anchors in `docs/exec-plans/`, `docs/design-docs/`, `docs/specs/` (including all 12 `#anchor` links in `docs/specs/design-v0.md`, plus `DEVELOPMENT.md:44`, `PLANS.md:46`, `SECURITY.md:196`, `systemvm-bringup.md:292,529,547`, `QUALITY_SCORE.md:54`): rewritten atomically with outbound link rebasing and `(old_path, old_fragment) -> (new_path, new_fragment)` mapping.

--------------------------------------------------------------------------------

## Alternatives Considered

### Alternative A: Migrate to Sphinx + reStructuredText (`.rst`) under `Documentation/`

*   **Pros:** Native `:doc:`/`:term:`/`:src:` cross-references, themed HTML website, `_text/` + `llms.txt` export, TikZ-to-SVG diagrams.
*   **Cons:** Replaces or fragments `harness/check_docs.py`, adds Sphinx/container/LaTeX CI dependencies, degrades raw GitHub browsing, and requires converting 70+ Markdown files.
*   **Reason for Rejection:** Owner selected GitHub-native Markdown under `docs/` with Mermaid diagrams.

### Alternative B: Keep all 13 code-adjacent EGM `README.md` files

*   **Pros:** Zero disruption to leaf directory READMEs.
*   **Cons:** Retains 560-line symbol dumps beside code (`src/README.md`) duplicating `ARCHITECTURE.md` and `docs/`, outside `harness/check_docs.py`.
*   **Reason for Rejection:** Owner selected thin pointer `README.md` files (≤ 60 lines) at the six subsystem roots only.

### Alternative C: Hybrid `docs/` layout (keep flat `docs/*.md` paths alongside new folders)

*   **Pros:** Zero link churn for `docs/SECURITY.md`, `docs/DEVELOPMENT.md`, and `docs/TESTING.md`.
*   **Cons:** Leaves mixed uppercase legacy files beside lowercase Diátaxis sections and leaves 1,001-line `SECURITY.md` and 624-line `systemvm-bringup.md` monoliths intact.
*   **Reason for Rejection:** Owner selected the 7-section Diátaxis layout while preserving `specs/`, `design-docs/`, `exec-plans/`, and `generated/`.

--------------------------------------------------------------------------------

## Risks and Limits

1.  **Checker false positives on real commands or IDs:** Overly broad regexes on `Makefile`, Clap attributes, or `TD-nnn` paths would block valid PRs. *Mitigation:* Bounded grammar (Section 8), `maintained`-only scope for Make/CLI/prose, `/` lookbehind on registry IDs, explicit config gating per slice, and unit tests for edge cases (`run/TD-130/`, multi-target `make`, multi-line `#[arg(...)]`).
2.  **Loss of security guarantees or anchors during the two large splits:** Splitting 1,001-line `docs/SECURITY.md` and 624-line `docs/process/systemvm-bringup.md` risks dropping review rules, residuals, or `#anchor` targets. *Mitigation:* Exact heading-to-destination split tables (Section 4), keeping exact heading text in Slice 3, re-verifying every security claim against code, and running `check_docs.py --strict` anchor checks.
3.  **External bookmark rot:** Older GitHub issues (`#53`, `#59`, `#103`) link directly to `docs/SECURITY.md` and `docs/process/systemvm-bringup.md` on `main`. *Mitigation:* Accepted by owner (Decision 5: clean moves without redirect stubs); all in-repo links and diagnostic strings update atomically in Slice 3.
4.  **Pre-release packaging gap:** `packaging/homebrew/vesper.rb` is HEAD-only and installs `vesper-vmlauncher` under `libexec` while `scripts/systemvm/up.sh` and `vesper.rs:581` expect `build/vmlauncher/vesper-vmlauncher` under repo root. *Mitigation:* `docs/start/quickstart.md` uses the verified source path; `docs/start/install.md` marks Homebrew/launchd as pre-release templates and logs the gap in `tech-debt-tracker.md`.

--------------------------------------------------------------------------------

## Non-Functional Requirements

*   **CI greenness per slice:** `python3 harness/check_docs.py --strict`, `python3 -m unittest discover -s harness/tests`, `python3 scripts/harness/compute_quality_score.py` (expected `96/100`, `9/9` core docs), and `python3 scripts/harness/janitor_scan.py --root .` pass on every slice. Rust/Go/contract builds and tests run in Slice 3 (the only slice modifying `src/`, `shim/`, or `systemvm/overlay/`). Existing baseline warnings (`scripts/harness/check_structure.py` 2 line-budget warnings; `janitor_scan.py` `PATCH /vm` warning) are recorded so regressions stand out clearly.
*   **Zero new checker dependencies & speed:** `harness/check_docs.py --strict` stays Python 3.11+ stdlib-only and completes in under 2 seconds.
*   **Context budget:** `AGENTS.md` stays ≤ 100 lines (`target_lines`), and every subsystem-root `README.md` stays ≤ 60 lines.
*   **Rollback safety:** Each PR slice is independently revertible via `git revert`; no machine-read YAML/JSON paths (`docs/specs/`, `docs/generated/`) move.

--------------------------------------------------------------------------------

## Detailed Implementation Plan

Execute in **5 independently verifiable PR slices** linked to a tracking GitHub issue:

### Slice 1 — Style Guide, Config-Gated Checker Extensions, and Janitor Cleanup

#### 1. `docs/contribute/index.md` and `docs/contribute/writing-docs.md` (Create); `docs/README.md` (Modify)
*   **Type / Scope:** Contributor docs (`page_type: reference`, `audience: contributors`) + index entry in `docs/README.md`.
*   **Proposed Changes:** Write self-contained `writing-docs.md` codifying Section 7 rules (Diátaxis types, comment-free YAML template, British English, plain prose, Evidence label bold exception, threat fact-box table, single-source Signal Nord Mermaid rules). Link `contribute/` from `docs/README.md`.

#### 2. `harness/check_docs.py`, `harness/config.toml`, `harness/tests/test_check_docs.py` (Modify)
*   **Type / Scope:** Stdlib Python checker, config, and unit tests.
*   **Proposed Changes:** Implement all Section 8 checks behind opt-in config tables (`page_metadata_dirs`, `[readmes]`, `[make_targets]`, `[cli]`, `[registry_ids]`, `[threat_model]`, `--prose-lint`). Enable `[registry_ids]`, `[make_targets]`, `[cli]`, and `page_metadata_dirs = ["docs/contribute"]` in Slice 1. Add unit tests covering every check, missing-source errors, and `TemporaryDirectory` portability.

#### 3. `scripts/harness/janitor_scan.py` and `docs/README.md:110` (Modify)
*   **Type / Scope:** Harness sensor cleanup (`TD-012`).
*   **Proposed Changes:** Delete `broken_doc_links()` from `janitor_scan.py` (eliminating unmasked raw-text link scanning now that `check_docs.py` is the single link checker) and update `docs/README.md:110`.

### Slice 2 — Subsystem-Root Thin `README.md` Migration (`docs/internals/` & `docs/reference/`)

#### 4. `docs/internals/{index,control-plane,api-state-machine,shim-and-guest,launcher-and-bridge,systemvm-overlay}.md` (Create)
*   **Type / Scope:** Explanation pages (`page_type: explanation`, `audience: contributors`) migrated from `src/README.md`, `src/api/README.md`, `shim/README.md`, `launcher/README.md`, `systemvm/overlay/README.md`.
*   **Proposed Changes:** Extract invariants, wire protocols (including `#guest-session-protocol` in `shim-and-guest.md`), and component contracts; drop raw symbol dumps belonging in code comments.

#### 5. `docs/reference/{index,cheat-sheet,cli,scripts-and-make-targets,files-and-sockets,formats-and-locks}.md` (Create)
*   **Type / Scope:** Reference pages (`page_type: reference`) migrated from `src/bin/README.md` and `scripts/**/README.md`, plus consolidated lookup tables (separating System VM bridge vsock ports `1024, 2375, 2400, 2401` from microVM guest ports `1025, 1026, 1028+, 1040`; dropping stale `scripts/harness/check_docs.py` references).

#### 6. Thin Subsystem READMEs, Leaf Deletions, and Atomic Inbound Link Updates (Modify / Create / Delete)
*   **Type / Scope:** Subsystem pointers (`<= 60` lines) + inbound link fixes.
*   **Proposed Changes:**
    *   Trim `src/README.md`, `shim/README.md`, `launcher/README.md`, `scripts/README.md`, `harness/README.md` (keeping `check_docs.py:210` accurate) and create `systemvm/README.md`. Temporarily point `shim/`, `systemvm/`, and `harness/` pointers at existing `docs/process/*` pages (repointed in Slice 3).
    *   Delete `src/api/README.md`, `src/bin/README.md`, `scripts/{ci,harness,licenses,macos,systemvm}/README.md`, `systemvm/overlay/README.md`. Record destination or "dropped" for every removed section in the PR description.
    *   Atomically update all inbound links in `ARCHITECTURE.md` (10 links), `docs/DEVELOPMENT.md:38,164`, `docs/design-docs/adr/0002-systemvm-overlay-via-initramfs.md:59`, `docs/specs/design-v0.md:177,378` (`#guest-session-protocol` → `../internals/shim-and-guest.md#guest-session-protocol`), `README.md:110`, `harness/prompts/update-architecture-viz.md`, `docs/README.md` (add `internals/` and `reference/` rows; update line 53 Ownership row to `docs/internals/`), and `AGENTS.md:18` (replace `src/bin/` row with `systemvm/` row, line-neutral).
    *   Enable `[readmes]` and add `docs/internals`, `docs/reference` to `page_metadata_dirs` in `harness/config.toml`.

### Slice 3 — Diátaxis Reorganization of `docs/` and Atomic Path Coupling Updates

#### 7. `docs/start/{index,quickstart,install,how-it-works,faq}.md` & `docs/concepts/{index,glossary,backends-and-parity,docker-microvms}.md` (Create)
*   **Type / Scope:** Onboarding tutorials, user install guide (labelling Homebrew/launchd as pre-release templates and adding a tech-debt tracker row), explanations, and single glossary.

#### 8. `docs/operate/{index,systemvm-bringup,shim-operations,reliability,observability,nightly-evidence,macos-packaging,troubleshooting}.md` (Move / Split / Create)
*   **Type / Scope:** Operator procedures and references moved from `docs/{RELIABILITY,OBSERVABILITY}.md` and `docs/process/*`, applying Split B (Section 4) while preserving heading text so `#anchor` slugs survive.

#### 9. `docs/security/{index,security-model,threat-model,entitlements-and-sandbox}.md` (Split from `docs/SECURITY.md`)
*   **Type / Scope:** Security explanations and references applying Split A (Section 4), fixing stale `SECURITY.md:994-995`, adding 5-key threat fact tables under `## Threats`, and deleting `docs/SECURITY.md`.

#### 10. `docs/contribute/{development,testing,plans,harness-engineering,baseline-governance,compat-exceptions,quality-score}.md` & `docs/references/devlog.md` (Move)
*   **Type / Scope:** Contributor docs moved from `docs/{DEVELOPMENT,TESTING,PLANS,QUALITY_SCORE,devlog}.md` and `docs/process/{harness-engineering,baseline-governance,compat-exceptions}.md`; fold bring-up suite sections into `testing.md`; remove empty `docs/process/`.

#### 11. Atomic Index, Portal, Code-Coupling, and Historical-Link Updates (Modify)
*   **Type / Scope:** All Section 9 coupling points updated in the same slice as the moves:
    *   `docs/README.md` (map & ownership rows, keeping `## Evidence labels`), `docs/references/index.md` (add `devlog.md`), `docs/contribute/index.md` (add 7 moved files), `docs/product-specs/index.md:29`, root `README.md:71,95,96,99,100,111,112`.
    *   `harness/config.toml` (`[required]`, `[mentions]`, line 61 comment, add remaining 4 Diátaxis sections to `page_metadata_dirs`, enable `[threat_model]`), `harness/check_docs.py:406`, `harness/README.md:45`, `harness/prompts/{bootstrap,entropy-sweep,update-architecture-viz}.md`.
    *   Repoint temporary Slice-2 links in `shim/README.md`, `systemvm/README.md`, `harness/README.md`.
    *   `scripts/harness/compute_quality_score.py:20-24` (keep 9 `CORE_DOCS`, mapping `SECURITY.md` → `docs/security/security-model.md`), `scripts/systemvm/build-shim.sh:7`, `scripts/systemvm/nightly.sh:10`, `Makefile:300`, `.github/SECURITY.md:22` (link both `security-model.md` and `threat-model.md`).
    *   `shim/internal/backend/docker_linux.go:146,307`, `shim/internal/dockerro/dockerro.go:10`, `src/control.rs:5` (→ `docs/internals/launcher-and-bridge.md`), `rust-toolchain.toml:2`, `docs/specs/systemvm-image.lock.yaml:5`, `systemvm/overlay/etc/init.d/vesper-share-notify:6`, `systemvm/overlay/usr/local/bin/vesper-share:19`.
    *   `AGENTS.md` (fix "six" → "seven Rust binaries", update paths, ≤ 100 lines), `ARCHITECTURE.md` (fix `:104,121,192` + add `vesper`), `CLAUDE.md:23`, `CONTRIBUTING.md`, `WORKFLOW.md:95-105`.
    *   Run deterministic migration script updating path literals, rebasing outbound relative links on moved files, and mapping all `(old_path, old_fragment)` pairs across `docs/exec-plans/`, `docs/design-docs/`, and `docs/specs/`.

### Slice 4 — Top-Level `README.md`, `docs/README.md`, `ARCHITECTURE.md`, and Logo Assets

#### 12. `README.md`, `docs/README.md`, `ARCHITECTURE.md`, `CONTRIBUTING.md` (Modify) & `docs/assets/vesper-horizontal-{light,dark}.svg` (Create)
*   **Type / Scope:** Editorial and visual polish (no file moves).
*   **Proposed Changes:**
    *   Derive pure-vector `docs/assets/vesper-horizontal-light.svg` and `docs/assets/vesper-horizontal-dark.svg` from `run/assets/vesper-logo-bw.png`.
    *   Rewrite `README.md` to Section 6 anatomy (truthful `1fbb35b9` status linking dated 33/33 & 14/15 evidence, Gate G4 note, single-source Signal Nord Mermaid flowchart, pure-vector light/dark SVGs).
    *   Polish `docs/README.md` portal layout while keeping `## Evidence labels`.
    *   Restyle `ARCHITECTURE.md` Mermaid diagrams to single-source Signal Nord rules (`fill` + `stroke` + `color`) and slim `## Terms` to a one-line link to `docs/concepts/glossary.md` (keeping `#terms` valid for `:207` and `:259`).

### Slice 5 — Prose-Lint Cleanup, Heading Restyling, and Final Audit

#### 13. Full `maintained` Prose, Heading, and Deleted-Path Audit
*   **Type / Scope:** Final verification and editorial pass across `maintained` paths.
*   **Proposed Changes:**
    *   Restyle any remaining legacy headings in `maintained` paths to sentence case, updating inbound `#anchors` in the same commit.
    *   Run `python3 harness/check_docs.py --strict --prose-lint` and adjudicate every warning by hand.
    *   Run the deleted-path grep gate confirming zero old `docs/*.md`, `docs/process/`, or deleted leaf `README.md` paths remain outside `docs/exec-plans/`, `docs/references/archive/`, `docs/progress/`, `third_party/`, and append-only history tables.
    *   Record the overhaul decision row in `docs/design-docs/decision-log.md` and update `docs/contribute/quality-score.md`.

### Verification Plan

Run per the activation schedule in Section 8:

*   **Every slice:**
    *   `python3 harness/check_docs.py --strict` (0 errors, 0 warnings)
    *   `python3 -m unittest discover -s harness/tests`
    *   `python3 scripts/harness/compute_quality_score.py` (assert `96/100`, `9/9` core docs)
    *   `python3 scripts/harness/janitor_scan.py --root .` (only baseline `PATCH /vm` warning)
    *   `python3 scripts/harness/check_structure.py --root .` (only the 2 baseline line-budget warnings)
*   **Slice 3 (touches `src/`, `shim/`, `systemvm/overlay/`):**
    *   `make build && make lint`
    *   `ulimit -n 4096 && cargo test`
    *   `make shim-test`
    *   `make contract-check && make contract-test`
*   **Slice 4:** Manual GitHub light and dark rendering review of `README.md`, SVGs, and Mermaid diagrams.
*   **Slice 5:** `python3 harness/check_docs.py --strict --prose-lint` (manual review) and deleted-path `rg` gate across the repository.

--------------------------------------------------------------------------------

*Drafted with EGM and adjudicated via EGM Goldfish + LLM Council + independent Judge*
