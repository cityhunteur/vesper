# harness/

Knowledge-base linter (`check_docs.py`), template installer (`install.py`), offline architecture viewer (`architecture-viz.html`), and recurring maintenance prompts. Uses Python 3.11+ standard library only.

## Layout

| Path | Role |
|---|---|
| `check_docs.py` | Checks required files, front matter, links, indexes, ExecPlans, READMEs, `Makefile` targets, CLI flags, registry IDs, threat fact boxes, and optional `--prose-lint` |
| `config.toml` | Active checker configuration (required files list, scope, metadata dirs, opt-in code checks) |
| `install.py` | Copies the harness template into another repository without overwriting existing files |
| `architecture-viz.html` | Offline interactive architecture and data-flow page |
| `prompts/` | Recurring prompts (`bootstrap.md`, `doc-gardening.md`, `entropy-sweep.md`, `update-architecture-viz.md`) |
| `tests/` | Unit tests for `check_docs.py`, `install.py`, and guest session shell validation |

## Build and test

```sh
python3 harness/check_docs.py --strict
python3 -m unittest discover -s harness/tests
```

## Documentation

- Harness design and required document rules: [docs/contribute/harness-engineering.md](../docs/contribute/harness-engineering.md)
- ExecPlan skeleton and rules: [docs/contribute/plans.md](../docs/contribute/plans.md)
- Writing and diagram standards: [docs/contribute/writing-docs.md](../docs/contribute/writing-docs.md)
