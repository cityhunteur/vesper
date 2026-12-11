---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: reference
audience: contributors
---

# Quality score

This file tracks the quality dimensions that matter most for agent-driven work on Vesper. It is updated from the
sensor output, not intuition. Run:

```sh
python3 scripts/harness/compute_quality_score.py --root . --markdown-out artifacts/quality-score.md --json-out artifacts/quality-score.json
```

then copy the stable numbers here, summarise the deltas, and link the artifact from the milestone log.

## Scoring model

| Dimension | Weight | Goal | How it is measured |
|---|---:|---|---|
| Knowledge base and docs map | 20 | Agents reliably find the right source of truth without oversized prompt files | Presence of the nine `CORE_DOCS` listed in the sensor |
| Harness sensors | 25 | Computational and inferential checks catch regressions and drift early | Presence of the four `harness-*` workflows, six harness scripts and four Symphony templates |
| Parity surface coverage | 25 | Route coverage and behavior proofs move toward full Firecracker parity | Golden routes with an explicit dispatch arm in `src/api.rs` |
| Architectural coherence | 15 | Boundaries stay clear and hotspots shrink over time | `src/api.rs` line count against the 1200 / 2500 / 3200 budgets |
| Truthful delivery process | 15 | Tracker state and milestones match the real code and evidence | Absence of the retired optimistic promotion workflows |

## Current signals (sensor run on 2026-12-09)

| Dimension | Score | Signal |
|---|---:|---|
| Knowledge base and docs map | 20 / 20 | 9 / 9 core docs present (`docs/contribute/`, `docs/operate/`, `docs/security/`, plus Diátaxis sections and code-coupled checks) |
| Harness sensors | 25 / 25 | 14 / 14 workflows, scripts and templates present |
| Parity surface coverage | 25 / 25 | 38 / 38 golden routes dispatched explicitly |
| Architectural coherence | 11 / 15 | `src/api.rs` is under the 2500 warning budget and above the 1200 mark of the full score |
| Truthful delivery process | 15 / 15 | no optimistic promotion workflows remain |
| **Total** | **96 / 100 (A)** | |

## History

| Date | Score | Notes |
|---|---:|---|
| 2026-12-11 | 96 / 100 (A) | Full conformance & formal-proof sync: `src/api.rs` at 2043 lines (under 2500 warn budget), 38/38 golden routes dispatched, 9/9 `CORE_DOCS` preserved, `TD-003`/`TD-004`/`TD-011` resolved |
| 2026-12-09 | 96 / 100 (A) | Docs and README overhaul (`#319`, `D-138`): Diátaxis layout, thin subsystem READMEs, code-coupled doc checks (`make`, CLI, registry IDs, threat fact boxes); 9/9 `CORE_DOCS` preserved |
| 2026-11-21 | 96 / 100 (A) | `src/api.rs` reduced to 1958 lines under `TD-001`; 38/38 golden routes dispatched |

The sensor measures route dispatch presence and file presence; it does not measure behaviour parity, runtime evidence
or CI coverage. Read it together with the [parity matrix](../specs/firecracker-feature-parity.md) and the
[tech-debt tracker](../exec-plans/tech-debt-tracker.md).

## Target state

- Knowledge base and docs map: A
- Harness sensors: A-
- Parity surface coverage: A, with behaviour proofs per route family rather than dispatch presence
- Architectural coherence: B+ or better (`src/api.rs` under 2500 lines)
- Truthful delivery process: A

## Current debt anchors

- `src/api.rs` is under its warning budget (2043 lines) since TD-001; the families still inline are listed in
  [ARCHITECTURE.md](../../ARCHITECTURE.md#hotspots-and-decomposition-queue).
- Run System VM runtime suites in CI on Apple Silicon runners when available (`TD-005`; `TD-003`, `TD-004`, and `TD-011` are resolved).
- Expand metrics and per-API audit logging beyond `tracing` request/connection logs (`TD-007`).
