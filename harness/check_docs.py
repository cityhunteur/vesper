#!/usr/bin/env python3
"""Validate the repository knowledge base.

Checks that AGENTS.md stays a short map, that required documents exist, that
every document is reachable from AGENTS.md and listed in its directory index,
that relative links and anchors resolve, that documents carry front matter with
an owner and a review date, that ExecPlans keep their living sections, and
(when configured in harness/config.toml) code-coupled checks for subsystem
READMEs, Makefile targets, CLI commands, registry IDs, and threat fact boxes.

Every finding ends with a `fix:` hint so an agent can remediate it directly.

Usage:
    python3 harness/check_docs.py                 # fail on structural errors
    python3 harness/check_docs.py --strict        # also fail on unfilled template content
    python3 harness/check_docs.py --prose-lint    # also emit prose hygiene warnings

Requires Python 3.11+ and nothing outside the standard library.
"""

from __future__ import annotations

import argparse
import datetime as dt
import fnmatch
import os
import re
import shlex
import sys
import tomllib
import urllib.parse
from collections import deque
from dataclasses import dataclass
from pathlib import Path

MARKER = "TODO(harness)"
TEMPLATE_NAME = "TEMPLATE.md"
INDEX_NAMES = ("index.md", "README.md")

FENCE_RE = re.compile(r"^\s{0,3}(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*).*$")
INLINE_CODE_RE = re.compile(r"(`+)([^`]+?)\1")
HEADING_RE = re.compile(r"^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$")
LINK_RE = re.compile(r"!?\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+[\"'][^\"']*[\"'])?\s*\)")
REF_DEF_RE = re.compile(r"^\s{0,3}\[[^\]]+\]:\s*<?(\S+?)>?(?:\s+.*)?$")
SCHEME_RE = re.compile(r"^[a-zA-Z][a-zA-Z0-9+.-]*:")
UNCHECKED_RE = re.compile(r"^\s*[-*+]\s+\[ \]")
CHECKED_RE = re.compile(r"^\s*[-*+]\s+\[[xX]\]")

SHELL_LANGS = {"sh", "bash", "console", "zsh"}
MAKE_DEF_RE = re.compile(r"^([A-Za-z0-9_.-]+):(?!=)")
MAKE_GOAL_RE = re.compile(r"^[A-Za-z0-9_.-]+$")
ENV_ASSIGN_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")

REGISTRY_MENTION_RE = re.compile(r"(?<![\w/-])(CE-\d{4}|TD-\d{3}|D-\d{3}|ADR \d{4})(?![\w-])")
CE_DECL_RE = re.compile(r"^\s*-\s*id:\s*(CE-\d{4})\b", re.M)
TD_DECL_RE = re.compile(r"^\|\s*(TD-\d{3})\s*\|", re.M)
D_DECL_RE = re.compile(r"^\|\s*(D-\d{3})\s*\|", re.M)
ADR_FILE_RE = re.compile(r"^(\d{4})-.*\.md$")

THREAT_KEYS = ("Adversary", "Enforced at", "Refusal", "Tests", "Residual")
TABLE_ROW_RE = re.compile(r"^\s*\|([^|]+)\|([^|]+)\|\s*$")
TABLE_SEP_RE = re.compile(r"^\s*\|\s*:?-{2,}:?\s*\|\s*:?-{2,}:?\s*\|\s*$")

PROSE_BANNED_WORDS_RE = re.compile(
    r"\b(delve|delves|underscore|underscores|showcase|showcases|intricate|meticulous|"
    r"commendable|notably|additionally|enhance|enhances|insights?|nuanced|leverage|leverages|"
    r"robust|seamless|seamlessly|comprehensive|crucial|pivotal|vital|landscape|ecosystem|"
    r"testament|foster|empower|streamline|elevate|holistic|journey|realm|powerful|"
    r"simply|just|easily|obviously|please)\b|\bin order to\b",
    re.I,
)
PROSE_BANNED_SYMBOLS_RE = re.compile(r"[—→←↔⇒✓✔✗✘\U0001F300-\U0001FAFF]")
PROSE_BOLD_LIST_RE = re.compile(r"^\s*[-*+]\s+\*\*([^*]+)\*\*")
EVIDENCE_LABELS = {"Verified", "Intended", "Proposed", "Unknown", "Verified.", "Intended.", "Proposed.", "Unknown."}


@dataclass(frozen=True, order=True)
class Finding:
    path: str
    line: int
    severity: str  # "error" or "warning"
    message: str

    def __str__(self) -> str:
        return f"{self.path}:{self.line}: {self.severity}: {self.message}"


@dataclass
class Link:
    line: int
    target: str
    resolved: Path | None  # None for same-document anchors
    fragment: str


@dataclass
class Doc:
    path: Path
    rel: str
    lines: list[str]
    in_code: list[bool]
    fence_lang: list[str]  # language tag for lines inside a fenced block, else ""
    prose: list[str]  # lines with code blocks blanked and inline code removed
    front_matter: dict[str, str] | None
    front_matter_end: int  # index of the first body line

    @property
    def is_template(self) -> bool:
        return self.path.name == TEMPLATE_NAME


def slugify(heading: str) -> str:
    """Approximate GitHub's heading anchor algorithm."""
    text = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", heading)
    text = text.strip().lower()
    text = re.sub(r"[^\w\- ]", "", text)
    return text.replace(" ", "-")


def code_mask_and_langs(lines: list[str]) -> tuple[list[bool], list[str]]:
    mask: list[bool] = []
    langs: list[str] = []
    fence = ""
    lang = ""
    for line in lines:
        m = FENCE_RE.match(line)
        if fence:
            mask.append(True)
            if m and m.group(1)[0] == fence[0] and len(m.group(1)) >= len(fence) and not m.group(2):
                langs.append("")
                fence = ""
                lang = ""
            else:
                langs.append(lang)
        elif m:
            mask.append(True)
            langs.append("")
            fence = m.group(1)
            lang = m.group(2).lower()
        else:
            mask.append(False)
            langs.append("")
    return mask, langs


def parse_front_matter(lines: list[str]) -> tuple[dict[str, str] | None, int]:
    if not lines or lines[0].strip() != "---":
        return None, 0
    for i in range(1, len(lines)):
        if lines[i].strip() == "---":
            fields = {}
            for raw in lines[1:i]:
                key, sep, value = raw.partition(":")
                if sep and key.strip():
                    fields[key.strip()] = value.strip().strip("\"'")
            return fields, i + 1
    return None, 0


def load_doc(path: Path, root: Path) -> Doc:
    lines = path.read_text(encoding="utf-8").splitlines()
    front_matter, end = parse_front_matter(lines)
    mask, langs = code_mask_and_langs(lines)
    prose = [
        "" if (code or i < end) else INLINE_CODE_RE.sub("", line)
        for i, (line, code) in enumerate(zip(lines, mask))
    ]
    return Doc(path, path.relative_to(root).as_posix(), lines, mask, langs, prose, front_matter, end)


def anchors(doc: Doc) -> set[str]:
    seen: dict[str, int] = {}
    result = set()
    for i, line in enumerate(doc.lines):
        if doc.in_code[i] or i < doc.front_matter_end:
            continue
        m = HEADING_RE.match(line)
        if not m:
            continue
        slug = slugify(m.group(2))
        count = seen.get(slug, 0)
        seen[slug] = count + 1
        result.add(slug if count == 0 else f"{slug}-{count}")
    return result


def headings(doc: Doc, level: int) -> dict[str, int]:
    """Map heading text at the given level to its 0-based line index."""
    result = {}
    for i, line in enumerate(doc.lines):
        if doc.in_code[i]:
            continue
        m = HEADING_RE.match(line)
        if m and len(m.group(1)) == level:
            result.setdefault(m.group(2).strip(), i)
    return result


def has_glob(part: str) -> bool:
    return any(c in part for c in "*?[")


def discover(root: Path, patterns: list[str]) -> list[Path]:
    found: set[Path] = set()
    for pattern in patterns:
        parts = pattern.split("/")
        if not any(has_glob(p) for p in parts):
            candidate = root / pattern
            if candidate.is_file():
                found.add(candidate)
            continue
        base = root.joinpath(*[p for p in parts[: next(i for i, p in enumerate(parts) if has_glob(p))]])
        if not base.is_dir():
            continue
        for path in base.rglob("*.md"):
            if path.is_file() and fnmatch.fnmatch(path.relative_to(root).as_posix(), pattern):
                found.add(path)
    return sorted(found)


def pascal_to_kebab(name: str) -> str:
    return re.sub(r"(?<!^)(?=[A-Z])", "-", name).lower()


def parse_makefile_targets(text: str) -> set[str]:
    targets: set[str] = set()
    for line in text.splitlines():
        if not line or line[0] in ("\t", " ", "#"):
            continue
        m = MAKE_DEF_RE.match(line)
        if m and m.group(1) != ".PHONY":
            targets.add(m.group(1))
    return targets


def parse_clap_cli(text: str) -> tuple[set[str], set[str]]:
    """Extract subcommands and flat --flag names from a Rust Clap binary source."""
    subcommands: set[str] = set()
    flags: set[str] = {"--help"}
    if re.search(r"#\[command\([^)]*\bversion\b", text, re.S):
        flags.add("--version")

    # Subcommand enum variants
    for m in re.finditer(r"#\[derive\([^)]*\bSubcommand\b[^)]*\)\]\s*(?:pub\s+)?enum\s+\w+\s*\{", text, re.S):
        idx = m.end()
        depth = 1
        start = idx
        while idx < len(text) and depth > 0:
            ch = text[idx]
            if ch == "{":
                depth += 1
            elif ch == "}":
                depth -= 1
            idx += 1
        body = text[start : idx - 1]
        # Strip nested {...} variant bodies so we only read top-level variant identifiers.
        flat: list[str] = []
        d = 0
        for ch in body:
            if ch == "{":
                d += 1
            elif ch == "}":
                d -= 1
            elif d == 0:
                flat.append(ch)
        for line in "".join(flat).splitlines():
            vm = re.match(r"^\s*([A-Z][A-Za-z0-9_]*)\b", line)
            if vm:
                subcommands.add(pascal_to_kebab(vm.group(1)))

    # Multi-line #[arg(...)] attributes with long
    pos = 0
    while True:
        start = text.find("#[arg(", pos)
        if start == -1:
            break
        idx = start + len("#[arg(")
        depth = 1
        while idx < len(text) and depth > 0:
            ch = text[idx]
            if ch == "(":
                depth += 1
            elif ch == ")":
                depth -= 1
            idx += 1
        attr_body = text[start + len("#[arg(") : idx - 1]
        pos = idx
        if not re.search(r"\blong\b", attr_body):
            continue
        long_m = re.search(r'\blong\s*=\s*"([^"]+)"', attr_body)
        if long_m:
            flags.add(f"--{long_m.group(1)}")
            continue
        # Scan past closing ] and any intervening comments/attributes to the field name.
        after = text[idx:]
        after = re.sub(r"^\s*\]", "", after)
        for line in after.splitlines():
            s = line.strip()
            if not s or s.startswith("//") or s.startswith("#["):
                continue
            fm = re.match(r"^(?:pub\s+)?([a-z_][a-z0-9_]*)\s*:", s)
            if fm:
                flags.add("--" + fm.group(1).replace("_", "-"))
            break

    return subcommands, flags


def iter_shell_commands(doc: Doc) -> list[tuple[int, str]]:
    """Extract joined logical shell lines from sh/bash/console fenced blocks."""
    results: list[tuple[int, str]] = []
    i = 0
    n = len(doc.lines)
    while i < n:
        if not doc.in_code[i] or doc.fence_lang[i] not in SHELL_LANGS:
            i += 1
            continue
        start_line = i + 1
        buf = doc.lines[i].rstrip()
        while buf.endswith("\\") and i + 1 < n and doc.in_code[i + 1] and doc.fence_lang[i + 1] in SHELL_LANGS:
            i += 1
            buf = buf[:-1].rstrip() + " " + doc.lines[i].strip()
        stripped = buf.strip()
        if stripped and not stripped.startswith("#"):
            # Strip common prompts ($ , # , operator$ , target# )
            stripped = re.sub(r"^(?:[A-Za-z0-9_-]+)?[$#]\s+", "", stripped)
            results.append((start_line, stripped))
        i += 1
    return results


def split_shell_segments(line: str) -> list[list[str]]:
    """Split a shell line on &&, ||, ;, | into token lists."""
    try:
        lex = shlex.shlex(line, posix=True)
        lex.whitespace_split = True
        lex.commenters = "#"
        tokens = list(lex)
    except ValueError:
        tokens = line.split()
    segments: list[list[str]] = []
    cur: list[str] = []
    for tok in tokens:
        if tok in ("&&", "||", ";", "|"):
            if cur:
                segments.append(cur)
                cur = []
            continue
        # Handle trailing ';' attached to a token.
        if tok.endswith(";") and len(tok) > 1:
            cur.append(tok[:-1])
            segments.append(cur)
            cur = []
            continue
        cur.append(tok)
    if cur:
        segments.append(cur)
    return segments


class Checker:
    def __init__(self, root: Path, config: dict, strict: bool, today: dt.date, prose_lint: bool = False):
        self.root = root.resolve()
        self.config = config
        self.strict = strict
        self.today = today
        self.prose_lint = prose_lint
        self.findings: list[Finding] = []
        paths = discover(self.root, config.get("scope", []))
        self.docs = {p: load_doc(p, self.root) for p in paths}
        self.links: dict[Path, list[Link]] = {}
        self._anchor_cache: dict[Path, set[str]] = {}
        self._makefile_targets: set[str] | None = None
        self._registry_ids: dict[str, set[str]] | None = None

    def report(self, rel: str, line: int, severity: str, message: str, fix: str) -> None:
        self.findings.append(Finding(rel, line, severity, f"{message} (fix: {fix})"))

    def maintained_docs(self) -> list[Doc]:
        patterns = self.config.get("maintained", [])
        result: list[Doc] = []
        for path in discover(self.root, patterns):
            result.append(self.docs.get(path) or load_doc(path, self.root))
        return result

    def run(self) -> list[Finding]:
        self.check_required()
        self.check_agents_md()
        self.check_mentions()
        for doc in self.docs.values():
            self.links[doc.path] = self.check_links(doc)
            self.check_front_matter(doc)
            self.check_template_content(doc)
            self.check_local_paths(doc)
        self.check_reachability()
        self.check_indexes()
        self.check_exec_plans()
        self.check_readmes()
        self.check_make_targets()
        self.check_cli()
        self.check_registry_ids()
        self.check_threat_model()
        self.check_legacy_paths()
        if self.prose_lint:
            self.check_prose_lint()
        return sorted(set(self.findings))

    def check_required(self) -> None:
        for rel in self.config.get("required", {}).get("files", []):
            if not (self.root / rel).is_file():
                self.report(rel, 0, "error", "required document is missing",
                            f"create {rel}; see harness/README.md for what it must contain")

    def check_agents_md(self) -> None:
        cfg = self.config.get("agents_md", {})
        path = self.root / cfg.get("path", "AGENTS.md")
        doc = self.docs.get(path)
        if doc is None:
            return
        count, target, limit = len(doc.lines), cfg.get("target_lines", 100), cfg.get("max_lines", 150)
        if count > limit:
            self.report(doc.rel, count, "error", f"{count} lines exceeds the {limit}-line limit",
                        "move detail into a focused doc under docs/ and link to it")
        elif count > target:
            self.report(doc.rel, count, "warning", f"{count} lines exceeds the {target}-line target",
                        "AGENTS.md is a map; move detail into docs/")

    def check_mentions(self) -> None:
        # Folded in from scripts/harness/check_docs.py (TD-012): a document that must name others.
        for rel, needles in self.config.get("mentions", {}).items():
            path = self.root / rel
            if not path.is_file():
                continue
            text = path.read_text(encoding="utf-8")
            for needle in needles:
                if needle not in text:
                    self.report(rel, 0, "error", f"does not mention {needle}", f"link {needle} from {rel}")

    def check_local_paths(self, doc: Doc) -> None:
        # A path of one machine's filesystem is wrong for every other reader (folded in, TD-012).
        for prefix in self.config.get("local_path_prefixes", []):
            for n, line in enumerate(doc.lines, 1):
                if prefix in line:
                    self.report(doc.rel, n, "warning", f"contains the local path prefix {prefix}",
                                "use a path relative to the repository root")
                    break

    def check_links(self, doc: Doc) -> list[Link]:
        links = []
        for i, line in enumerate(doc.prose):
            targets = [m.group(1) for m in LINK_RE.finditer(line)]
            ref = REF_DEF_RE.match(line)
            if ref:
                targets.append(ref.group(1))
            for target in targets:
                link = self.resolve(doc, i + 1, target)
                if link is not None:
                    links.append(link)
        return links

    def resolve(self, doc: Doc, line: int, target: str) -> Link | None:
        if SCHEME_RE.match(target) or target.startswith("//"):
            return None
        raw_path, _, fragment = target.partition("#")
        raw_path = urllib.parse.unquote(raw_path)
        if not raw_path:
            if fragment and fragment not in self.anchors_of(doc.path):
                self.report(doc.rel, line, "error", f"anchor #{fragment} not found in this document",
                            "link to an existing heading or rename the heading")
            return Link(line, target, None, fragment)
        base = self.root if raw_path.startswith("/") else doc.path.parent
        resolved = (base / raw_path.lstrip("/")).resolve()
        if not resolved.exists():
            self.report(doc.rel, line, "error", f"broken link to {raw_path}",
                        "point the link at an existing path, or remove it if the target was deleted")
            return Link(line, target, resolved, fragment)
        if fragment and resolved.is_file() and resolved.suffix == ".md":
            if fragment not in self.anchors_of(resolved):
                self.report(doc.rel, line, "error", f"anchor #{fragment} not found in {raw_path}",
                            "link to an existing heading in the target document")
        return Link(line, target, resolved, fragment)

    def anchors_of(self, path: Path) -> set[str]:
        if path not in self._anchor_cache:
            doc = self.docs.get(path) or load_doc(path, self.root)
            self._anchor_cache[path] = anchors(doc)
        return self._anchor_cache[path]

    def doc_for(self, target: Path) -> Path | None:
        if target in self.docs:
            return target
        if target.is_dir():
            for name in INDEX_NAMES:
                if target / name in self.docs:
                    return target / name
        return None

    def check_reachability(self) -> None:
        start = self.root / self.config.get("agents_md", {}).get("path", "AGENTS.md")
        if start not in self.docs:
            return
        seen, queue = {start}, deque([start])
        while queue:
            for link in self.links.get(queue.popleft(), []):
                nxt = self.doc_for(link.resolved) if link.resolved else None
                if nxt and nxt not in seen:
                    seen.add(nxt)
                    queue.append(nxt)
        for path, doc in self.docs.items():
            if path not in seen:
                self.report(doc.rel, 0, "error", "document is not reachable from AGENTS.md",
                            "link it from its directory index, or delete it if obsolete")

    def check_indexes(self) -> None:
        docs_root = self.root / "docs"
        dirs = set()
        for path in self.docs:
            parent = path.parent
            while parent == docs_root or docs_root in parent.parents:
                dirs.add(parent)
                parent = parent.parent
        for directory in sorted(dirs):
            index = next((directory / n for n in INDEX_NAMES if directory / n in self.docs), None)
            rel_dir = directory.relative_to(self.root).as_posix()
            if index is None:
                self.report(rel_dir, 0, "error", "directory has no index.md",
                            f"add {rel_dir}/index.md that lists every document in the directory")
                continue
            linked = {link.resolved for link in self.links.get(index, []) if link.resolved}
            children = [p for p in self.docs if p.parent == directory and p != index]
            children += sorted({d for d in dirs if d.parent == directory})
            for child in sorted(children):
                covered = child in linked or (child.is_dir() and self.doc_for(child) in linked)
                if not covered:
                    name = child.name + ("/" if child.is_dir() else "")
                    self.report(self.docs[index].rel, 0, "error", f"index does not link {name}",
                                f"add a row or bullet for {name} with a one-line description")

    def check_front_matter(self, doc: Doc) -> None:
        cfg = self.config.get("front_matter", {})
        if doc.is_template or any(fnmatch.fnmatch(doc.rel, pattern) for pattern in cfg.get("exempt", [])):
            return
        fm = doc.front_matter
        if fm is None:
            self.report(doc.rel, 1, "error", "missing front matter",
                        "start the file with ---, status, owner, last_reviewed, ---")
            return
        for key in cfg.get("required_keys", []):
            if not fm.get(key):
                self.report(doc.rel, 1, "error", f"front matter lacks {key}", f"add `{key}:` to the front matter")
        status = fm.get("status")
        statuses = cfg.get("statuses", [])
        if status and statuses and status not in statuses:
            self.report(doc.rel, 1, "error", f"unknown status {status!r}", f"use one of: {', '.join(statuses)}")

        # Diataxis page metadata (only in configured page_metadata_dirs, excluding index pages).
        meta_dirs = cfg.get("page_metadata_dirs", [])
        if doc.path.name not in INDEX_NAMES and any(
            doc.rel.startswith(d.rstrip("/") + "/") for d in meta_dirs
        ):
            page_type = fm.get("page_type")
            page_types = cfg.get("page_types", [])
            if not page_type:
                self.report(doc.rel, 1, "error", "front matter lacks page_type",
                            f"add `page_type:` using one of: {', '.join(page_types)}")
            elif page_types and page_type not in page_types:
                self.report(doc.rel, 1, "error", f"unknown page_type {page_type!r}",
                            f"use one of: {', '.join(page_types)}")
            audience = fm.get("audience")
            audiences = cfg.get("audiences", [])
            if not audience:
                self.report(doc.rel, 1, "error", "front matter lacks audience",
                            f"add `audience:` using one of: {', '.join(audiences)}")
            elif audiences and audience not in audiences:
                self.report(doc.rel, 1, "error", f"unknown audience {audience!r}",
                            f"use one of: {', '.join(audiences)}")

        reviewed = fm.get("last_reviewed")
        if not reviewed:
            return
        try:
            date = dt.date.fromisoformat(reviewed)
        except ValueError:
            self.report(doc.rel, 1, "error", f"last_reviewed {reviewed!r} is not a YYYY-MM-DD date",
                        "use an ISO date such as 2026-01-31")
            return
        age = (self.today - date).days
        if age < 0:
            self.report(doc.rel, 1, "error", f"last_reviewed {reviewed} is in the future", "use the real review date")
        elif age > cfg.get("stale_after_days", 90) and status not in ("deprecated", "superseded", "rejected"):
            self.report(doc.rel, 1, "warning", f"last reviewed {age} days ago",
                        "re-verify the document against the code, then update last_reviewed")

    def check_template_content(self, doc: Doc) -> None:
        if doc.is_template:
            return
        markers = [i + 1 for i, line in enumerate(doc.lines[: doc.front_matter_end]) if MARKER in line]
        markers += [i + 1 for i, line in enumerate(doc.prose) if MARKER in line]
        is_template_status = (doc.front_matter or {}).get("status") == "template"
        if not markers and not is_template_status:
            return
        if self.strict:
            for line in markers:
                self.report(doc.rel, line, "error", f"unfilled {MARKER} marker",
                            "replace it with repository-specific content, or state the unknown explicitly")
            if is_template_status:
                self.report(doc.rel, 1, "error", "status is still `template`",
                            "set status to draft or verified once the content is filled in")
            return
        parts = []
        if is_template_status:
            parts.append("status is `template`")
        if markers:
            parts.append(f"{len(markers)} {MARKER} marker(s)")
        self.report(doc.rel, markers[0] if markers else 1, "warning", "unfilled template: " + ", ".join(parts),
                    "fill it in; harness/prompts/bootstrap.md describes how")

    def check_exec_plans(self) -> None:
        cfg = self.config.get("exec_plans", {})
        completed = self.root / cfg.get("completed_dir", "")
        required = cfg.get("required_sections", [])
        for rel_dir in cfg.get("dirs", []):
            directory = self.root / rel_dir
            for path, doc in self.docs.items():
                if path.parent != directory or path.name in INDEX_NAMES:
                    continue
                sections = headings(doc, 2)
                for name in required:
                    if name not in sections:
                        self.report(doc.rel, 0, "error", f"ExecPlan lacks section '## {name}'",
                                    "add it; docs/contribute/plans.md has the skeleton")
                if directory == completed and "Progress" in sections:
                    self.check_progress_done(doc, sections["Progress"])
                elif directory != completed and "Progress" in sections:
                    self.check_active_progress_stale(doc, sections["Progress"])

    def check_progress_done(self, doc: Doc, start: int) -> None:
        for i in range(start + 1, len(doc.lines)):
            if not doc.in_code[i] and HEADING_RE.match(doc.lines[i]):
                break
            if UNCHECKED_RE.match(doc.lines[i]):
                self.report(doc.rel, i + 1, "error", "completed ExecPlan has an unchecked Progress item",
                            "finish the item, or move the plan back to docs/exec-plans/active/")

    def check_active_progress_stale(self, doc: Doc, start: int) -> None:
        checked = 0
        unchecked = 0
        for i in range(start + 1, len(doc.lines)):
            if not doc.in_code[i] and HEADING_RE.match(doc.lines[i]):
                break
            if CHECKED_RE.match(doc.lines[i]):
                checked += 1
            elif UNCHECKED_RE.match(doc.lines[i]):
                unchecked += 1
        if checked > 0 and unchecked == 0:
            self.report(doc.rel, start + 1, "warning", "active ExecPlan has all Progress items checked",
                        "write Outcomes & Retrospective and move it to docs/exec-plans/completed/")

    def check_readmes(self) -> None:
        cfg = self.config.get("readmes")
        if not cfg:
            return
        allowed = set(cfg.get("allowed", []))
        pointers = list(cfg.get("pointers", []))
        allowed.update(pointers)
        max_lines = cfg.get("max_lines", 60)
        ignore_dirs = set(cfg.get("ignore_dirs", ["third_party", "run", "build", "target"]))

        for dirpath, dirnames, filenames in os.walk(self.root):
            dirnames[:] = sorted(d for d in dirnames if not d.startswith(".") and d not in ignore_dirs)
            if "README.md" in filenames:
                rel = (Path(dirpath) / "README.md").relative_to(self.root).as_posix()
                if rel not in allowed:
                    self.report(rel, 0, "error", "code-adjacent README.md is not in [readmes].allowed",
                                "move its content into docs/internals/ or docs/reference/ and delete it")

        link_targets: list[str] = []
        if "README.md" in allowed and (self.root / "README.md").is_file():
            link_targets.append("README.md")
        for rel in pointers:
            path = self.root / rel
            if not path.is_file():
                self.report(rel, 0, "error", "required subsystem pointer README.md is missing",
                            f"create a thin pointer at {rel} (at most {max_lines} lines)")
                continue
            doc = load_doc(path, self.root)
            if len(doc.lines) > max_lines:
                self.report(rel, len(doc.lines), "error",
                            f"subsystem pointer README.md has {len(doc.lines)} lines (limit {max_lines})",
                            "trim it to a thin pointer and move deep contracts into docs/internals/ or docs/reference/")
            link_targets.append(rel)

        for rel in link_targets:
            path = self.root / rel
            if path in self.docs:
                continue
            doc = load_doc(path, self.root)
            self.check_links(doc)

    def _load_makefile_targets(self, table_name: str, rel: str) -> set[str] | None:
        if self._makefile_targets is not None:
            return self._makefile_targets
        path = self.root / rel
        if not path.is_file():
            self.report(rel, 0, "error", f"[{table_name}] source file is missing",
                        f"create {rel} or remove [{table_name}] from harness/config.toml")
            return None
        self._makefile_targets = parse_makefile_targets(path.read_text(encoding="utf-8"))
        return self._makefile_targets

    def check_make_targets(self) -> None:
        cfg = self.config.get("make_targets")
        if not cfg:
            return
        targets = self._load_makefile_targets("make_targets", cfg.get("makefile", "Makefile"))
        if targets is None:
            return
        docs = self.maintained_docs() if cfg.get("paths", "maintained") == "maintained" else [
            self.docs.get(p) or load_doc(p, self.root) for p in discover(self.root, cfg["paths"])
        ]
        for doc in docs:
            # 1. Shell fenced blocks
            for line_no, cmd in iter_shell_commands(doc):
                self._check_make_in_command(doc.rel, line_no, cmd, targets)
            # 2. Inline code spans outside fences/front matter
            for i, line in enumerate(doc.lines):
                if doc.in_code[i] or i < doc.front_matter_end:
                    continue
                for m in INLINE_CODE_RE.finditer(line):
                    span = m.group(2).strip()
                    if "make " in span or span.startswith("make "):
                        self._check_make_in_command(doc.rel, i + 1, span, targets)

    def _check_make_in_command(self, rel: str, line_no: int, cmd: str, targets: set[str]) -> None:
        for seg in split_shell_segments(cmd):
            idx = 0
            while idx < len(seg) and ENV_ASSIGN_RE.match(seg[idx]):
                idx += 1
            if idx >= len(seg) or seg[idx] != "make":
                continue
            for tok in seg[idx + 1 :]:
                if tok.startswith("-") or any(ch in tok for ch in ("=", "*", "<", "[", "/", ">", "$")):
                    continue
                if not MAKE_GOAL_RE.match(tok):
                    continue
                if tok not in targets:
                    self.report(rel, line_no, "error", f"unknown make target {tok!r}",
                                "use an existing target from Makefile or update the command example")

    def check_cli(self) -> None:
        cfg = self.config.get("cli")
        if not cfg:
            return
        binaries_cfg: dict[str, str] = cfg.get("binaries", {})
        parsed: dict[str, tuple[set[str], set[str]]] = {}
        for name, rel in binaries_cfg.items():
            path = self.root / rel
            if not path.is_file():
                self.report(rel, 0, "error", f"[cli] source file for {name} is missing",
                            f"verify {rel} or update [cli].binaries in harness/config.toml")
                continue
            parsed[name] = parse_clap_cli(path.read_text(encoding="utf-8"))
        if not parsed:
            return
        docs = self.maintained_docs() if cfg.get("paths", "maintained") == "maintained" else [
            self.docs.get(p) or load_doc(p, self.root) for p in discover(self.root, cfg["paths"])
        ]
        for doc in docs:
            for line_no, cmd in iter_shell_commands(doc):
                for seg in split_shell_segments(cmd):
                    self._check_cli_segment(doc.rel, line_no, seg, parsed)

    def _check_cli_segment(
        self, rel: str, line_no: int, seg: list[str], parsed: dict[str, tuple[set[str], set[str]]]
    ) -> None:
        idx = 0
        while idx < len(seg) and ENV_ASSIGN_RE.match(seg[idx]):
            idx += 1
        if idx >= len(seg):
            return
        head = seg[idx]
        bin_name: str | None = None
        rest_idx = idx + 1
        if head in parsed:
            bin_name = head
        elif head.startswith("./target/debug/") or head.startswith("./target/release/"):
            cand = head.rsplit("/", 1)[-1]
            if cand in parsed:
                bin_name = cand
        elif head == "cargo" and idx + 4 < len(seg) and seg[idx + 1] == "run" and seg[idx + 2] == "--bin":
            cand = seg[idx + 3]
            if cand in parsed and "--" in seg[idx + 4 :]:
                bin_name = cand
                rest_idx = seg.index("--", idx + 4) + 1
        if bin_name is None:
            return
        subcommands, flags = parsed[bin_name]
        args = seg[rest_idx:]
        if args and not args[0].startswith("-") and not any(ch in args[0] for ch in ("<", ">", "$", "/", "=")):
            if subcommands and args[0] not in subcommands:
                self.report(rel, line_no, "error", f"unknown {bin_name} subcommand {args[0]!r}",
                            f"use one of: {', '.join(sorted(subcommands))}")
        for tok in args:
            if tok == "--":
                break
            if tok.startswith("--") and len(tok) > 2:
                flag = tok.split("=", 1)[0]
                if any(ch in flag for ch in ("<", ">", "$", "*")):
                    continue
                if flag not in flags:
                    self.report(rel, line_no, "error", f"unknown {bin_name} flag {flag!r}",
                                f"check {bin_name} options in src/bin/{bin_name}.rs")

    def _load_registry_ids(self, cfg: dict) -> dict[str, set[str]] | None:
        if self._registry_ids is not None:
            return self._registry_ids
        sources = [
            ("compat", cfg.get("compat", "docs/specs/compat-exceptions.yaml"), False),
            ("tech_debt", cfg.get("tech_debt", "docs/exec-plans/tech-debt-tracker.md"), False),
            ("decisions", cfg.get("decisions", "docs/design-docs/decision-log.md"), False),
            ("adr_dir", cfg.get("adr_dir", "docs/design-docs/adr"), True),
        ]
        missing = False
        for _, rel, is_dir in sources:
            p = self.root / rel
            if (is_dir and not p.is_dir()) or (not is_dir and not p.is_file()):
                self.report(rel, 0, "error", "[registry_ids] source path is missing",
                            f"create {rel} or update [registry_ids] in harness/config.toml")
                missing = True
        if missing:
            return None
        ids: dict[str, set[str]] = {
            "CE": set(CE_DECL_RE.findall((self.root / sources[0][1]).read_text(encoding="utf-8"))),
            "TD": set(TD_DECL_RE.findall((self.root / sources[1][1]).read_text(encoding="utf-8"))),
            "D": set(D_DECL_RE.findall((self.root / sources[2][1]).read_text(encoding="utf-8"))),
            "ADR": set(),
        }
        for p in (self.root / sources[3][1]).iterdir():
            m = ADR_FILE_RE.match(p.name)
            if m:
                ids["ADR"].add(f"ADR {m.group(1)}")
        self._registry_ids = ids
        return ids

    def check_registry_ids(self) -> None:
        cfg = self.config.get("registry_ids")
        if not cfg:
            return
        ids = self._load_registry_ids(cfg)
        if ids is None:
            return
        exempt = cfg.get("exempt", [])
        docs: list[Doc] = [d for d in self.docs.values() if d.rel.startswith("docs/") and not d.is_template]
        extra = ["README.md"] + list(self.config.get("readmes", {}).get("pointers", []))
        seen_paths = {d.path for d in docs}
        for rel in extra:
            p = self.root / rel
            if p.is_file() and p not in seen_paths:
                docs.append(load_doc(p, self.root))
                seen_paths.add(p)
        for doc in docs:
            if any(fnmatch.fnmatch(doc.rel, pat) for pat in exempt):
                continue
            for n, line in enumerate(doc.lines, 1):
                for m in REGISTRY_MENTION_RE.finditer(line):
                    token = m.group(1)
                    prefix = "ADR" if token.startswith("ADR ") else token.split("-", 1)[0]
                    if token not in ids[prefix]:
                        self.report(doc.rel, n, "error", f"unknown registry reference {token!r}",
                                    f"verify {token} exists in its registry or fix the identifier")

    def check_threat_model(self) -> None:
        cfg = self.config.get("threat_model")
        if not cfg:
            return
        rel = cfg.get("path", "docs/security/threat-model.md")
        path = self.root / rel
        if not path.is_file():
            self.report(rel, 0, "error", "[threat_model] file is missing",
                        f"create {rel} or remove [threat_model] from harness/config.toml")
            return
        doc = self.docs.get(path) or load_doc(path, self.root)
        make_targets = self._load_makefile_targets(
            "threat_model", self.config.get("make_targets", {}).get("makefile", "Makefile")
        )
        reg_ids = self._load_registry_ids(self.config.get("registry_ids", {})) if "registry_ids" in self.config else None

        h2 = headings(doc, 2)
        if "Threats" not in h2:
            self.report(doc.rel, 1, "error", "threat model lacks '## Threats' section",
                        "add a '## Threats' section with ### threat entries and fact tables")
            return
        start = h2["Threats"] + 1
        end = len(doc.lines)
        for i in range(start, len(doc.lines)):
            if not doc.in_code[i]:
                m = HEADING_RE.match(doc.lines[i])
                if m and len(m.group(1)) == 2:
                    end = i
                    break

        threat_starts: list[tuple[int, str]] = []
        for i in range(start, end):
            if not doc.in_code[i]:
                m = HEADING_RE.match(doc.lines[i])
                if m and len(m.group(1)) == 3:
                    threat_starts.append((i, m.group(2).strip()))
        if not threat_starts:
            self.report(doc.rel, start, "error", "'## Threats' contains no '###' threat entries",
                        "add ### threat entries each ending with a 5-row fact table")
            return

        for idx, (t_start, title) in enumerate(threat_starts):
            t_end = threat_starts[idx + 1][0] if idx + 1 < len(threat_starts) else end
            # Collect trailing table rows inside [t_start+1, t_end)
            fields: dict[str, tuple[int, str]] = {}
            for i in range(t_start + 1, t_end):
                if doc.in_code[i] or TABLE_SEP_RE.match(doc.lines[i]):
                    continue
                rm = TABLE_ROW_RE.match(doc.lines[i])
                if rm:
                    key = rm.group(1).strip().strip("`* ")
                    val = rm.group(2).strip()
                    if key in THREAT_KEYS:
                        fields[key] = (i + 1, val)
            missing_keys = [k for k in THREAT_KEYS if k not in fields]
            if missing_keys:
                self.report(doc.rel, t_start + 1, "error",
                            f"threat {title!r} fact table missing keys: {', '.join(missing_keys)}",
                            "end each ### threat with a 2-column table containing Adversary, Enforced at, Refusal, Tests, Residual")
                continue

            # Validate Enforced at paths
            enf_line, enf_val = fields["Enforced at"]
            enf_tokens = [m.group(2).strip() for m in INLINE_CODE_RE.finditer(enf_val)]
            if not enf_tokens:
                self.report(doc.rel, enf_line, "error", f"threat {title!r} 'Enforced at' names no backticked path",
                            "cite at least one repository path in backticks")
            for tok in enf_tokens:
                cand = tok.split(":", 1)[0].rstrip("/")
                if not (self.root / cand).exists():
                    self.report(doc.rel, enf_line, "error",
                                f"threat {title!r} 'Enforced at' path {cand!r} does not exist",
                                "point to an existing repository file or directory")

            # Validate Tests
            tst_line, tst_val = fields["Tests"]
            tst_tokens = [m.group(2).strip() for m in INLINE_CODE_RE.finditer(tst_val)]
            if not tst_tokens and not re.match(r"^none\b", tst_val, re.I):
                self.report(doc.rel, tst_line, "error", f"threat {title!r} 'Tests' has no backticked target or path",
                            "cite a backticked `make <target>`, repository test path, or `none (TD-nnn)`")
            for tok in tst_tokens:
                if tok.startswith("make "):
                    goal = tok.split()[1]
                    if make_targets is not None and goal not in make_targets:
                        self.report(doc.rel, tst_line, "error",
                                    f"threat {title!r} 'Tests' cites unknown make target {goal!r}",
                                    "use an existing target from Makefile")
                elif re.match(r"^none\b", tok, re.I):
                    continue
                else:
                    cand = tok.split(":", 1)[0].rstrip("/")
                    if not (self.root / cand).exists():
                        self.report(doc.rel, tst_line, "error",
                                    f"threat {title!r} 'Tests' path {cand!r} does not exist",
                                    "cite an existing test file/directory or `make <target>`")

            # Validate Residual
            res_line, res_val = fields["Residual"]
            if reg_ids is not None and not re.fullmatch(r"`?none`?\.?", res_val.strip(), re.I):
                for m in REGISTRY_MENTION_RE.finditer(res_val):
                    token = m.group(1)
                    prefix = "ADR" if token.startswith("ADR ") else token.split("-", 1)[0]
                    if token not in reg_ids[prefix]:
                        self.report(doc.rel, res_line, "error",
                                    f"threat {title!r} 'Residual' cites unknown ID {token!r}",
                                    "use an existing TD/CE/D/ADR ID or `none`")

    def check_legacy_paths(self) -> None:
        cfg = self.config.get("legacy_paths")
        if not cfg:
            return
        disallowed = cfg.get("disallowed", [])
        if not disallowed:
            return
        docs = self.maintained_docs() if cfg.get("paths", "maintained") == "maintained" else [
            self.docs.get(p) or load_doc(p, self.root) for p in discover(self.root, cfg["paths"])
        ]
        for doc in docs:
            for n, line in enumerate(doc.lines, 1):
                for needle in disallowed:
                    if needle in line:
                        self.report(
                            doc.rel,
                            n,
                            "error",
                            f"references retired pre-D-138 path {needle!r}",
                            "replace with the current Diataxis path under docs/",
                        )

    def check_prose_lint(self) -> None:
        for doc in self.maintained_docs():
            for i, prose in enumerate(doc.prose):
                if not prose.strip():
                    continue
                line_no = i + 1
                bm = PROSE_BANNED_WORDS_RE.search(prose)
                if bm:
                    self.report(doc.rel, line_no, "warning",
                                f"prose lint: avoid filler/promotional word {bm.group(0)!r}",
                                "rewrite plainly with concrete facts; see docs/contribute/writing-docs.md")
                sm = PROSE_BANNED_SYMBOLS_RE.search(prose)
                if sm:
                    self.report(doc.rel, line_no, "warning",
                                f"prose lint: banned symbol {sm.group(0)!r} in prose",
                                "use plain words or punctuation; see docs/contribute/writing-docs.md")
                lm = PROSE_BOLD_LIST_RE.match(prose)
                if lm and lm.group(1).strip() not in EVIDENCE_LABELS:
                    self.report(doc.rel, line_no, "warning",
                                "prose lint: bold lead-in label on list item",
                                "use a plain sentence or a two-column table for labelled values")


def check(
    root: Path,
    config: dict,
    strict: bool = False,
    today: dt.date | None = None,
    prose_lint: bool = False,
) -> list[Finding]:
    return Checker(root, config, strict, today or dt.date.today(), prose_lint=prose_lint).run()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parent.parent,
                        help="repository root (default: parent of harness/)")
    parser.add_argument("--config", type=Path, help="config file (default: <root>/harness/config.toml)")
    parser.add_argument("--strict", action="store_true", help="fail on unfilled template content")
    parser.add_argument("--prose-lint", action="store_true", help="emit prose hygiene warnings on maintained docs")
    args = parser.parse_args(argv)

    config_path = args.config or args.root / "harness" / "config.toml"
    try:
        config = tomllib.loads(config_path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        print(f"check_docs: config not found: {config_path}", file=sys.stderr)
        return 2

    findings = check(args.root, config, strict=args.strict, prose_lint=args.prose_lint)
    for finding in findings:
        print(finding)
    errors = sum(f.severity == "error" for f in findings)
    warnings = len(findings) - errors
    print(f"check_docs: {errors} error(s), {warnings} warning(s)", file=sys.stderr)
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
