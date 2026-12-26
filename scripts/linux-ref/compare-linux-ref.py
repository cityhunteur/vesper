#!/usr/bin/env python3
"""Compare Linux aarch64 KVM reference outcomes against Backend A upstream-suite outcomes (CE-0001 / CE-0003).

Usage:
  compare-linux-ref.py --linux PATH --backend-a PATH --out JSON [--markdown-out MD]
  compare-linux-ref.py --self-test
"""

from __future__ import annotations

import argparse
import collections
import datetime
import json
import sys
import tempfile
import unittest
from pathlib import Path

PINNED_FC_REV = "d83d72b710361a10294480131377b1b00b163af8"


def load_outcomes(path: Path) -> dict[str, tuple[str, str]]:
    if path.suffix.lower() == ".json":
        raw_doc = json.loads(path.read_text(encoding="utf-8"))
        tests = raw_doc.get("tests", raw_doc) if isinstance(raw_doc, dict) else {}
        out: dict[str, tuple[str, str]] = {}
        for nid, val in tests.items():
            if isinstance(val, dict):
                out[nid] = (str(val.get("outcome", "")).strip().lower(), str(val.get("message", "") or "").strip())
            else:
                out[nid] = (str(val).strip().lower(), "")
        return out
    out = {}
    nid_idx, out_idx, msg_idx = 0, 1, 2
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split("\t")
        if "nodeid" in parts and "outcome" in parts:
            nid_idx = parts.index("nodeid")
            out_idx = parts.index("outcome")
            msg_idx = parts.index("message") if "message" in parts else len(parts)
            continue
        if len(parts) <= max(nid_idx, out_idx):
            continue
        nodeid = parts[nid_idx].strip()
        outcome = parts[out_idx].strip().lower()
        msg = parts[msg_idx].strip() if msg_idx < len(parts) else ""
        out[nodeid] = (outcome, msg)
    return out


def classify_diff(linux_outcome: str, ba_outcome: str, ba_msg: str) -> str:
    if linux_outcome == ba_outcome:
        return "matched"
    if linux_outcome in ("failed", "error") and ba_outcome in ("failed", "error"):
        return "reproduced_on_linux"
    if linux_outcome == "skipped" and ba_outcome == "skipped":
        return "matched"
    if ba_outcome == "passed" and linux_outcome in ("failed", "error"):
        return "linux_only_failure"
    low = ba_msg.lower()
    if any(k in low for k in ("userfaultfd", "uffd", "dmi", "cache", "ssb", "cpu", "kernel")):
        return "cpu_or_kernel_feature"
    if any(k in low for k in ("timeout", "timed out", "overshoot", "memory", "duration", "latency")):
        return "timing_or_nested_overhead"
    if any(k in low for k in ("not found", "missing", "no module", "command not found")):
        return "missing_dependency"
    if linux_outcome == "passed" and ba_outcome in ("failed", "error"):
        return "systemvm_only"
    return "unresolved"


def compare(
    linux: dict[str, tuple[str, str]],
    backend_a: dict[str, tuple[str, str]],
    revision: str = PINNED_FC_REV,
) -> dict:
    all_ids = sorted(set(linux) | set(backend_a))
    counts: collections.Counter[str] = collections.Counter()
    details: list[dict[str, str]] = []

    for nid in all_ids:
        in_l, in_b = nid in linux, nid in backend_a
        if in_l and not in_b:
            counts["missing_in_backend_a"] += 1
            details.append({"nodeid": nid, "category": "missing_in_backend_a", "linux": linux[nid][0], "backend_a": ""})
            continue
        if in_b and not in_l:
            counts["extra_in_backend_a"] += 1
            details.append({"nodeid": nid, "category": "extra_in_backend_a", "linux": "", "backend_a": backend_a[nid][0]})
            continue
        lo, _ = linux[nid]
        bo, bm = backend_a[nid]
        cat = classify_diff(lo, bo, bm)
        counts[cat] += 1
        if cat != "matched":
            details.append({"nodeid": nid, "category": cat, "linux": lo, "backend_a": bo, "detail": bm})

    linux_pass_set = sorted(k for k, (o, _) in linux.items() if o == "passed")
    ba_pass_on_linux_pass = sum(1 for k in linux_pass_set if backend_a.get(k, ("", ""))[0] == "passed")
    return {
        "schema_version": 1,
        "generated_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "baseline_firecracker_revision": revision,
        "linux_total": len(linux),
        "linux_passed": len(linux_pass_set),
        "backend_a_total": len(backend_a),
        "backend_a_passed_within_linux_pass_set": ba_pass_on_linux_pass,
        "categories": dict(counts),
        "differences": details,
    }


def render_markdown(doc: dict) -> str:
    lines = [
        "# Linux aarch64 KVM vs Backend A Upstream Suite Comparison",
        "",
        f"- Baseline Firecracker revision: `{doc['baseline_firecracker_revision']}`",
        f"- Linux reference passed: `{doc['linux_passed']} / {doc['linux_total']}`",
        f"- Backend A passed within Linux pass set: `{doc['backend_a_passed_within_linux_pass_set']} / {doc['linux_passed']}`",
        "",
        "## Category counts",
        "",
        "| Category | Count |",
        "|---|---:|",
    ]
    for k, v in sorted(doc["categories"].items()):
        lines.append(f"| `{k}` | {v} |")
    return "\n".join(lines) + "\n"


class SelfTests(unittest.TestCase):
    def test_compare_classifies_categories(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            lp = Path(td) / "linux.tsv"
            bp = Path(td) / "ba.tsv"
            lp.write_text(
                "nodeid\toutcome\tmessage\n"
                "t::pass\tpassed\t\n"
                "t::uffd\tpassed\t\n"
                "t::timeout\tpassed\t\n"
                "t::both_fail\tfailed\tboom\n"
                "t::sysvm_only\tpassed\t\n"
                "t::linux_extra\tpassed\t\n",
                encoding="utf-8",
            )
            bp.write_text(
                "nodeid\toutcome\tmessage\n"
                "t::pass\tpassed\t\n"
                "t::uffd\tfailed\tFailed to UFFD object\n"
                "t::timeout\tfailed\tVMM memory overshoot 5.4 MiB\n"
                "t::both_fail\tfailed\tboom\n"
                "t::sysvm_only\tfailed\tunexpected error\n"
                "t::ba_extra\tskipped\t\n",
                encoding="utf-8",
            )
            doc = compare(load_outcomes(lp), load_outcomes(bp))
            self.assertEqual(doc["linux_passed"], 5)
            self.assertEqual(doc["backend_a_passed_within_linux_pass_set"], 1)
            cats = doc["categories"]
            self.assertEqual(cats["matched"], 2)
            self.assertEqual(cats["cpu_or_kernel_feature"], 1)
            self.assertEqual(cats["timing_or_nested_overhead"], 1)
            self.assertEqual(cats["systemvm_only"], 1)
            self.assertEqual(cats["missing_in_backend_a"], 1)
            self.assertEqual(cats["extra_in_backend_a"], 1)
            md = render_markdown(doc)
            self.assertIn(PINNED_FC_REV, md)


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--linux", type=Path)
    ap.add_argument("--backend-a", type=Path)
    ap.add_argument("--out", type=Path)
    ap.add_argument("--markdown-out", type=Path)
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()
    if args.self_test:
        suite = unittest.defaultTestLoader.loadTestsFromTestCase(SelfTests)
        res = unittest.TextTestRunner(verbosity=2).run(suite)
        return 0 if res.wasSuccessful() else 1
    if not (args.linux and args.backend_a and args.out):
        ap.error("--linux, --backend-a, and --out are required unless --self-test is set")
    doc = compare(load_outcomes(args.linux), load_outcomes(args.backend_a))
    args.out.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
    if args.markdown_out:
        args.markdown_out.write_text(render_markdown(doc), encoding="utf-8")
    print(f"comparison written to {args.out}: {doc['categories']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
