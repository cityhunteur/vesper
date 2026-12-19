---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-16
page_type: reference
audience: contributors
---

# Writing docs

These rules govern Markdown documentation under `docs/`, top-level `README.md`, and the six subsystem-root pointer `README.md` files. When a document and the code disagree, the document is a bug; fix the document or the code in the same change.

## Readers

Every maintained page names one audience in its front matter and writes for that reader:

| Audience | Reader profile |
|---|---|
| `users` | Developers evaluating, installing, or running Vesper on macOS |
| `operators` | Engineers running, diagnosing, or packaging the System VM and runtime |
| `security-reviewers` | Reviewers judging isolation boundaries, entitlements, and residuals |
| `contributors` | Engineers and coding agents changing Vesper, its tests, and its docs |

## Page types

Each maintained page has one Diátaxis type. Do not mix types on one page; link to the owning page instead.

| `page_type` | Purpose and voice |
|---|---|
| `tutorial` | Teaches by doing from a clean start to a verified result. Second person, numbered steps, short confirmation after each step. |
| `how-to` | Completes one task. Second person and imperative mood: prerequisites, numbered single-action steps, verification step, next steps. |
| `explanation` | Explains a concept, mechanism, or trade-off. Short paragraphs with one idea each: the problem, why the obvious approach fails, the mechanism, and its limits. |
| `reference` | States facts to look up: commands, options, schemas, paths, ports, errors, and test suites. Tables and exact syntax, no narrative filler. |

## Front matter

Non-index pages under the seven Diátaxis directories (`start/`, `concepts/`, `operate/`, `security/`, `internals/`, `reference/`, `contribute/`) open with five YAML keys and no inline comments:

```yaml
---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-09
page_type: explanation
audience: operators
---
```

- Valid `status` values: `template`, `draft`, `verified`, `stale`, `deprecated` (ADRs use `proposed`, `accepted`, `rejected`, `superseded`, `deprecated`).
- Do not add inline `#` comments on YAML values; `harness/check_docs.py` parses everything after `:` as the field value.
- `docs/README.md` and directory `index.md` files carry `status`, `owner`, and `last_reviewed` only.
- `ARCHITECTURE.md`, `docs/specs/*.md`, `docs/design-docs/*`, `docs/exec-plans/tech-debt-tracker.md`, `docs/progress/symphony-milestones.md`, and `docs/references/*` carry the three-key front matter only and are exempt from `page_type` and `audience`.
- `AGENTS.md`, `WORKFLOW.md`, `docs/generated/*`, `docs/exec-plans/active/*`, `docs/exec-plans/completed/*`, root `README.md`, and the six subsystem-root `README.md` files carry no front matter.

## Headings and layout

- Use sentence case for page titles and headings (`System VM bring-up`, not `System VM Bring-Up`).
- Do not start a heading with `The`, do not use `Topic: detail` colons, and do not number headings.
- Keep heading depth to `#`, `##`, and `###`; split a page rather than nesting deeper.
- Keep one authoritative document per subject and link to it instead of duplicating content.
- Governance files (`AGENTS.md`, `docs/specs/`, `docs/design-docs/`, `docs/exec-plans/`, `docs/progress/`, `docs/references/`) are exempt from prose and heading rules.

## Prose rules

These rules apply to maintained paths (`README.md`, the six subsystem-root `README.md` files, and the seven Diátaxis directories):

- Write British English: `behaviour`, `licence` (noun), `virtualisation`, `authorisation`, `organisation`.
- Write in present tense and active voice, and name the actor: `vesper-authz refuses the bind`, not `the bind is refused`.
- Describe what exists now. Change history, bug stories, and words such as `now` or `new` belong in commit messages and `docs/design-docs/decision-log.md`.
- Keep one idea per sentence and short paragraphs.
- Do not use bold or italics for emphasis in prose, and do not place bold lead-in labels at the start of list items; use a table for labelled values. One exception applies: Vesper's Evidence labels (`**Verified**`, `**Intended**`, `**Proposed**`, `**Unknown**`) keep their bold form as defined in [docs/README.md](../README.md#evidence-labels).
- Do not use em-dashes or `--` as prose connectors; use commas, periods, or parentheses.
- Do not use emojis, Unicode arrows, or check/cross symbols in place of words.
- Leave out filler words (`simply`, `just`, `easily`, `obviously`, `please`, `in order to`) and promotional adjectives (`seamless`, `robust`, `comprehensive`, `crucial`, `leverage`, `elevate`, `streamline`, `delve`, `powerful`).
- Every security claim names its enforcing code path and links its limit or residual (`TD-nnn` or `CE-nnnn`).
- Format every command, flag, file path, socket, port, error code, and identifier as inline code.

## Threat model fact boxes

In `docs/security/threat-model.md`, every `###` threat under `## Threats` ends with one two-column Markdown table carrying five fixed keys:

| Field | Format |
|---|---|
| `Adversary` | Who acts and from what boundary |
| `Enforced at` | Backticked repository paths (`:line` suffix stripped by the checker) |
| `Refusal` | Exact error, status code, or kernel/sandbox failure |
| `Tests` | Backticked `make <target>`, existing repository test path, or `none (TD-nnn)` |
| `Residual` | Registry IDs (`TD-nnn`, `CE-nnnn`) or `none` |

`harness/check_docs.py` verifies that every referenced path, test target, and registry ID exists. Passing the check proves the references exist; human review judges whether coverage is adequate.

## Mermaid diagrams

Give each figure one question. In the [runtime walkthrough](../start/how-it-works.md#two-ways-microvms-run),
a reader can follow one client across the host boundary. In the [replay sequence](../../ARCHITECTURE.md#one-verdict-per-replay-case),
the reader can see why failed setup prevents a verdict on the final reply.

- Keep one GitHub-native Mermaid block per figure. Write `accTitle` and `accDescr` so a reader can follow the path without colour.
- Use `LR` for short paths and `TB` for branches. Split a figure before exceeding five nodes across or five participants.
- Use short quoted labels with real line breaks, up to three lines per node. Keep flags, long paths and exceptions in nearby prose.
- Draw execution environments as labelled subgraphs. Explain dashed frames and arrows beside the figure. Use diamonds for decisions and cylinders for stores.
- Highlight one component or decision. In a sequence, use an activation bar for the participant doing the work. Label replies and show failure paths.
- Use straight connectors. Set `linkStyle default stroke:#707F98,stroke-width:1.5px` for contrast across light frames and dark backgrounds.

The Meister / Continuum Signal 3.3.0-rc.1 Nord palette uses a 2 px focal outline and 1 px outlines elsewhere.
Set `fill`, `stroke` and `color` together in each GitHub `classDef`. Reserve green for an observed outcome with linked evidence.

| Role | `fill` | `stroke` | `color` | Use |
|---|---|---|---|---|
| `accent` | `#DCE6F2` | `#5E81AC` | `#2E3440` | One focal component per diagram |
| `neutral` | `#F7F9FC` | `#616E88` | `#2E3440` | Standard service or document node |
| `boundary` | `#E5E9F0` | `#616E88` | `#2E3440` | Trust or subsystem boundary (`stroke-dasharray:4 3`) |
| `success` | `#DFEBD8` | `#5B7F4A` | `#2E3440` | Verified outcome |
| `fault` | `#F2DFE2` | `#BF616A` | `#2E3440` | Refusal or fault path |

Preview both themes at reading width. Check arrowheads, line crossings, clipping and label contrast.
GitHub controls the final fonts and theme. For the [historical PNGs](../specs/design-v0.md#appendix-mermaid-source),
edit the shared Mermaid source and regenerate both appearances with IBM Plex Sans at 16 px.

## Checking documentation

Run the knowledge-base checker and its unit tests locally before opening a pull request:

```sh
python3 harness/check_docs.py --strict
python3 -m unittest discover -s harness/tests
```

To inspect prose hygiene warnings on maintained pages without failing `--strict`, run:

```sh
python3 harness/check_docs.py --strict --prose-lint
```
