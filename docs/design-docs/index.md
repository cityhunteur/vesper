---
status: verified
owner: cityhunteur
last_reviewed: 2026-11-11
---

# Design documents

This is the catalogue of engineering designs: what each design covers, whether it is still true, and where it is
implemented. Designs explain *how* something works or will work. [ADRs](adr/index.md) record *why* a single decision
was made. [ExecPlans](../exec-plans/index.md) record *how the work was carried out*. Documents are linked where
they live; the normative ones stay under `docs/specs/`.

## Catalogue

| Design | Scope | Status | Domain | Implementation | ADRs | Verification | Plans |
|---|---|---|---|---|---|---|---|
| [design-v0.md](../specs/design-v0.md) | Normative product and architecture design: requirements, backends, phases, verification plan | draft (normative, maintained by hand) | all | Per phase in its own Implementation status section (2026-11-11): phases 0 and 1 meet their exit criteria on developer hardware; 2, 3 and 4 are partly built; 5 has no code | [0001](adr/0001-systemvm-launcher-swift-helper.md) to [0006](adr/0006-guest-exec-via-runc-delegation.md); decisions D-009 to D-018 | drift report and EGM review, 2026-11-11 (GH #155); requirement audit against the previous text | [milestone log](../progress/symphony-milestones.md) |
| [firecracker-feature-parity.md](../specs/firecracker-feature-parity.md) | Route-level and field-level parity matrix plus the issue audit | draft (normative, maintained by hand) | control plane | `src/api.rs`, `src/api/`, `docs/generated/*.json` | none | updated per accepted issue; checked against the behavior matrix by review | [milestone log](../progress/symphony-milestones.md) |
| [Core beliefs](core-beliefs.md) | Engineering principles for the whole repository | verified | all | harness sensors and docs | n/a | 2026-11-05 | n/a |
| [harness-engineering.md](../contribute/harness-engineering.md) | How guides, sensors, bundles and the tracker protocol fit together | verified | process | `scripts/harness/`, `harness/`, `.symphony/templates/`, `WORKFLOW.md` | none | 2026-11-05 | n/a |
| [systemvm-bringup.md](../operate/systemvm-bringup.md) | Pinned System VM image, overlay and packages, launch config, launcher, boot smoke and the Phase 0 vsock bridge | verified | runtime | `src/systemvm.rs`, `src/systemvm/`, `launcher/`, `systemvm/overlay/`, `src/proxy.rs`, `scripts/systemvm/`, `scripts/macos/build-vmlauncher.sh` | [0001](adr/0001-systemvm-launcher-swift-helper.md), [0002](adr/0002-systemvm-overlay-via-initramfs.md), [0003](adr/0003-systemvm-control-channel.md) | 2026-11-06 | [WOR-27 plan](../exec-plans/completed/2026-11-06-WOR-27-systemvm-image-pipeline.md), [WOR-25 plan](../exec-plans/completed/2026-11-06-WOR-25-systemvm-control-channel.md) |
| [WOR-32 guest-exec brainstorm](2026-11-09-wor-32-guest-exec-brainstorm.md) | Concepts brief: runc-delegation vs custom agent for exec/PTY/stdio, adversarial review and split verdict | draft | runtime | [ADR 0006](adr/0006-guest-exec-via-runc-delegation.md); `shim/`, `systemvm/overlay/` | 2026-11-09 brainstorm | [WOR-32 plan](../exec-plans/completed/2026-11-08-WOR-32-exec-stdio.md) |
| [Roadmap reassessment (2026-12-02)](2026-12-02-roadmap-reassessment.md) | Rewritten roadmap under 10x cheaper builds with fixed review capacity, ÷30 constraint analysis, testable bets, and clean-sheet startup lens | draft | all | n/a | links to [ADR 0007](adr/0007-vesperd-to-backend-a.md), [ADR 0010](adr/0010-no-container-is-systemvm-root.md), [ADR 0012](adr/0012-sandbox-and-signing.md) | 2026-12-02 snapshot at `c4ed7454` | [Remaining work programme](../exec-plans/completed/2026-11-22-remaining-work-programme.md) |
| [Docs and README overhaul (2026-12-09)](2026-12-09-docs-readme-overhaul.md) | Diátaxis docs layout, thin subsystem-root READMEs, prose rules, and code-coupled doc checks | verified | docs / harness | `docs/`, `harness/check_docs.py`, `README.md` | none | EGM Goldfish + LLM Council + Judge adjudication at `1fbb35b9` | GH #319 |
| [Decision log](decision-log.md) | Append-only record of decisions on purpose and construction that are too small for an ADR or span several plans | verified | all | n/a | links to ADRs where one exists | 2026-11-11 | n/a |
| [ADR index](adr/index.md) | Architecture decision records and candidates | verified | all | n/a | n/a | n/a | n/a |
| [Design doc template](TEMPLATE.md) | Starting point for new designs | n/a | n/a | n/a | n/a | n/a | n/a |

The two `docs/specs/` documents are the source of truth for parity claims
([CLAUDE.md](../../CLAUDE.md)); every parity claim must cite the revision in
[design-v0.baselines.lock.yaml](../specs/design-v0.baselines.lock.yaml).

## Adding a design

1. Copy [TEMPLATE.md](TEMPLATE.md) to `docs/design-docs/<short-name>.md`.
2. Add a row above with status `draft`.
3. When the design is implemented and checked against the code, set status `verified` and fill in Verification.
4. When code moves away from the design, either update the design or mark it `stale` and add a tech-debt entry.
