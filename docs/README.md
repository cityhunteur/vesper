---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
---

# Documentation

This directory is the repository's system of record: anything an agent or a new engineer needs that the code alone
does not say. [AGENTS.md](../AGENTS.md) is the entry point. This page is the full index.

Vesper is a Rust crate and System VM runtime that exposes a Firecracker-compatible control plane (`vesperd`) and
microVM-isolated Docker containers (`--runtime vesper`) on macOS (Apple Silicon M3+, macOS 15+).

## Map

| Area | Document | Use it for |
|---|---|---|
| Getting started | [start/](start/index.md) | Quickstart, source install, how Vesper works, FAQ |
| Concepts | [concepts/](concepts/index.md) | Glossary, backends and parity governance, Docker microVMs |
| Operate | [operate/](operate/index.md) | System VM bring-up, shim operations, reliability, observability, nightly evidence, macOS packaging, troubleshooting |
| Security | [security/](security/index.md) | Security model, threat model fact tables, entitlements and Seatbelt sandboxes |
| Internals | [internals/](internals/index.md) | Subsystem contracts, API state machine, shim, launcher, System VM overlay |
| Reference | [reference/](reference/index.md) | Cheat sheet, CLI reference, Make targets and scripts, files/sockets/ports, formats and locks |
| Contribute | [contribute/](contribute/index.md) | Development setup, testing, writing docs, ExecPlans, harness engineering, baseline governance, compat exceptions, quality score |
| Architecture | [ARCHITECTURE.md](../ARCHITECTURE.md) | Layers, dependency rules, flows, invariants |
| Specs | [specs/](specs/index.md) | Normative design, parity matrix, baseline lock, compat registry, captures, and [formal specifications](specs/formal/index.md) |
| Design | [design-docs/](design-docs/index.md) | Catalogue of designs, with their status and verification |
| Design | [core-beliefs.md](design-docs/core-beliefs.md) | Engineering principles the repository follows |
| Decisions | [design-docs/adr/](design-docs/adr/index.md) | Architecture decision records and candidates |
| Product | [product-specs/](product-specs/index.md) | Where requirements live and which source is authoritative |
| Planning | [exec-plans/](exec-plans/index.md) | Active and completed plans, tech-debt tracker |
| Progress | [progress/](progress/index.md) | Symphony milestone log of accepted issues |
| References | [references/](references/index.md) | Historical bundle notes, development log, and third-party pointers |
| Generated | [generated/](generated/README.md) | Machine-generated matrices and nightly evidence; never edit by hand |

## Ownership

Every subject has exactly one authoritative document. Other documents link to it instead of repeating it.
When code changes the behaviour a document describes, update that document in the same change.

| Subject | Authoritative document |
|---|---|
| Component boundaries, layering, dependency direction | [ARCHITECTURE.md](../ARCHITECTURE.md) |
| Product requirements, phases, verification plan | [specs/design-v0.md](specs/design-v0.md) |
| Per-route and per-field parity status | [specs/firecracker-feature-parity.md](specs/firecracker-feature-parity.md) |
| Pinned upstream revisions & compatibility exceptions | [specs/design-v0.baselines.lock.yaml](specs/design-v0.baselines.lock.yaml), [specs/compat-exceptions.yaml](specs/compat-exceptions.yaml) |
| The pinned Firecracker API surface | `third_party/firecracker/firecracker.yaml` |
| Subsystem contracts (interface, invariants, protocols) | [internals/](internals/index.md) and [reference/](reference/index.md) (thin pointers in subsystem `README.md` files) |
| Security boundaries, threat model, entitlements/sandbox | [security/security-model.md](security/security-model.md), [security/threat-model.md](security/threat-model.md), [security/entitlements-and-sandbox.md](security/entitlements-and-sandbox.md) |
| Reliability, observability, troubleshooting | [operate/reliability.md](operate/reliability.md), [operate/observability.md](operate/observability.md), [operate/troubleshooting.md](operate/troubleshooting.md) |
| Why a decision was made | [design-docs/adr/](design-docs/adr/index.md), [design-docs/decision-log.md](design-docs/decision-log.md) |
| Commands, environment, testing, and quality score | [contribute/development.md](contribute/development.md), [contribute/testing.md](contribute/testing.md), [contribute/quality-score.md](contribute/quality-score.md) |
| Execution plans and harness protocol | [contribute/plans.md](contribute/plans.md), [contribute/harness-engineering.md](contribute/harness-engineering.md), [WORKFLOW.md](../WORKFLOW.md) |
| Documentation writing rules | [contribute/writing-docs.md](contribute/writing-docs.md) |
| Known gaps and debt | [exec-plans/tech-debt-tracker.md](exec-plans/tech-debt-tracker.md) |

## Reading heuristics

- API parity work: `specs/design-v0.md`, `specs/firecracker-feature-parity.md`, `ARCHITECTURE.md`, `operate/reliability.md`.
- System VM or proxy work: `operate/systemvm-bringup.md`, `operate/reliability.md`, `security/security-model.md`.
- Governance changes: `contribute/baseline-governance.md`, `contribute/compat-exceptions.md`, `security/security-model.md`, `contribute/quality-score.md`.
- Harness changes: `contribute/harness-engineering.md`, `ARCHITECTURE.md`, `contribute/plans.md`.

## Conventions

### Front matter

Each document under `docs/`, and `ARCHITECTURE.md`, starts with YAML front matter (`status`, `owner`, `last_reviewed`; non-index pages under the seven Diátaxis sections also carry `page_type` and `audience`). See [Writing docs](contribute/writing-docs.md) for the exact schema.

`verified` means someone checked every claim against the code on `last_reviewed`. The checker warns when a review is
older than 90 days. Exempt from front matter: ExecPlans, which stay pure plan documents, and `generated/`.

### Evidence labels

Documents separate what is true from what is hoped for:

- **Verified**: backed by code, configuration or tests. Cite the path.
- **Intended**: the agreed design, but not yet fully reflected in code.
- **Proposed**: a recommendation. It is not policy.
- **Unknown**: a gap. Say what is missing and how to resolve it.

### Template markers

`TODO(harness)` marks content still to be written for this repository. `python3 harness/check_docs.py --strict`
fails while any marker remains outside a `TEMPLATE.md` file.

### Indexes and links

- Every directory has an `index.md` (or `README.md`) that links every document and subdirectory in it.
- Every document is reachable from `AGENTS.md`. Relative links and `#anchors` must resolve.
- Link to code by repository-relative path, so the checker catches references to code that has moved or been deleted.
- Prefer a short document per subject over one long document.

## Keeping docs current

- In every change, update the owning document. `harness/check_docs.py` (`.github/workflows/docs.yml`) is the single docs checker (`TD-012`).
- Run [doc-gardening](../harness/prompts/doc-gardening.md) to find documents that no longer match the code, and [entropy sweep](../harness/prompts/entropy-sweep.md) to find code that no longer matches the documented principles. `scripts/harness/janitor_scan.py` covers missing route handlers and oversized files.
- When an agent struggles, treat it as a missing doc, tool or guardrail. Add it, and prefer a check over prose.
