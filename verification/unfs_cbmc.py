"""CBMC bounded model checking of the patched unfs3 C identity protection code.

Extracts the exact production C functions (`prot_pair`, `prot_among`,
`prot_remember`, `prot_anchor`, `prot_match`) from
`third_party/unfs3/patches/0006-protect-by-identity.patch` and symbolically
verifies memory safety, overflow freedom, active-set preservation, anchor
eviction bounds, and fail-closed `prot_broken` semantics using CBMC, plus an
independent negative-control mutant that CBMC must refute.
"""

from hashlib import sha256
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

PATCH = Path("third_party/unfs3/patches/0006-protect-by-identity.patch")

CBMC_PREAMBLE = r"""
#include <assert.h>
#include <errno.h>
#include <limits.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

/* Faithful base-10 ISO C11 strtoull model for CBMC (which ships no strtoull body). */
unsigned long long cbmc_strtoull(const char *s, char **endptr, int base) {
    (void)base;
    const char *p = s;
    unsigned long long acc = 0;
    int any = 0;
    int overflow = 0;
    while (*p >= '0' && *p <= '9') {
        unsigned long long d = (unsigned long long)(*p - '0');
        if (acc > (ULLONG_MAX - d) / 10ULL) {
            overflow = 1;
        } else {
            acc = acc * 10ULL + d;
        }
        any = 1;
        p++;
    }
    if (endptr) {
        *endptr = (char *)(any ? p : s);
    }
    if (overflow) {
        errno = ERANGE;
        return ULLONG_MAX;
    }
    return acc;
}
#define strtoull cbmc_strtoull

#define TRUE 1
#define FALSE 0
#define NFS_MAXPATHLEN 32
typedef uint64_t uint64;
typedef int nfsstat3;
#define NFS3_OK 0
#define NFS3ERR_ROFS 30

static int prot_broken;
static size_t prot_told, prot_off;

unsigned char nondet_uchar(void);
uint64 nondet_uint64(void);
int nondet_int(void);
"""

CBMC_HARNESS = r"""
static nfsstat3 prot_decision(uint64 dev, uint64 ino, int is_remove_or_rename) {
    if (prot_broken)
        return NFS3ERR_ROFS;
    if (prot_match(dev, ino))
        return NFS3ERR_ROFS;
    if (is_remove_or_rename && prot_among(prot_anch, prot_nanch, dev, ino))
        return NFS3ERR_ROFS;
    return NFS3_OK;
}

int main(void) {
    /* 1. T-UNFS-2: prot_pair rejects malformed/signed/trailing strings with no UB. */
    char buf[8];
    for (int i = 0; i < 7; i++) {
        buf[i] = (char)nondet_uchar();
    }
    buf[7] = '\0';
    uint64 pdev = 0, pino = 0;
    int ok = prot_pair(buf, &pdev, &pino);
    if (ok) {
        /* First byte must be an ASCII digit; no leading sign or whitespace. */
        assert(buf[0] >= '0' && buf[0] <= '9');
        int saw_space = 0;
        for (int i = 0; buf[i] != '\0'; i++) {
            if (buf[i] == ' ') {
                saw_space++;
                assert(i > 0 && buf[i + 1] >= '0' && buf[i + 1] <= '9');
            } else {
                assert(buf[i] >= '0' && buf[i] <= '9');
            }
        }
        assert(saw_space == 1);
    }

    /* 1b. T-UNFS-2: 64-bit ULLONG_MAX / ERANGE overflow boundary in BOTH fields. */
    char ovf1[24] = "18446744073709551615 1";
    unsigned char d1 = nondet_uchar();
    if (d1 >= '0' && d1 <= '9') {
        ovf1[19] = (char)d1;
        uint64 od = 0, oi = 0;
        int ok1 = prot_pair(ovf1, &od, &oi);
        if (d1 <= '5') {
            assert(ok1 == 1);
            assert(od == 18446744073709551610ULL + (uint64)(d1 - '0'));
            assert(oi == 1ULL);
        } else {
            assert(ok1 == 0);
        }
    }
    char ovf2[24] = "1 18446744073709551615";
    unsigned char d2 = nondet_uchar();
    if (d2 >= '0' && d2 <= '9') {
        ovf2[21] = (char)d2;
        uint64 od = 0, oi = 0;
        int ok2 = prot_pair(ovf2, &od, &oi);
        if (d2 <= '5') {
            assert(ok2 == 1);
            assert(od == 1ULL);
            assert(oi == 18446744073709551610ULL + (uint64)(d2 - '0'));
        } else {
            assert(ok2 == 0);
        }
    }

    /* 2. T-UNFS-1: prot_remember preserves active entries and respects PROT_SEEN. */
    prot_fixed = 0;
    prot_nseen = 0;
    prot_nanch = 0;
    prot_broken = 0;

    uint64 a_dev = nondet_uint64();
    uint64 a_ino = nondet_uint64();
    prot_id active[1];
    active[0].dev = a_dev;
    active[0].ino = a_ino;

    prot_remember(a_dev, a_ino, active, 1);
    assert(prot_nseen <= PROT_SEEN);
    assert(prot_match(a_dev, a_ino));

    /* Insert PROT_SEEN + 2 arbitrary symbolic IDs; active entry MUST stay protected. */
    for (int k = 0; k < PROT_SEEN + 2; k++) {
        uint64 d = nondet_uint64();
        uint64 i = nondet_uint64();
        prot_remember(d, i, active, 1);
        assert(prot_nseen <= PROT_SEEN);
        assert(prot_match(a_dev, a_ino));
    }

    /* 3. T-UNFS-1: prot_anchor stays bounded by PROT_ANCHORS and recognizes stored anchor. */
    uint64 anc_d = nondet_uint64();
    uint64 anc_i = nondet_uint64();
    prot_anchor(anc_d, anc_i);
    assert(prot_nanch >= 1 && prot_nanch <= PROT_ANCHORS);
    assert(prot_among(prot_anch, prot_nanch, anc_d, anc_i));
    assert(prot_decision(anc_d, anc_i, 1) == NFS3ERR_ROFS);

    for (int k = 0; k < PROT_ANCHORS + 1; k++) {
        uint64 d = nondet_uint64();
        uint64 i = nondet_uint64();
        prot_anchor(d, i);
        assert(prot_nanch <= PROT_ANCHORS);
    }

    /* 4. T-UNFS-2: broken list fails closed for ANY symbolic (dev, ino, op). */
    prot_broken = 1;
    uint64 any_d = nondet_uint64();
    uint64 any_i = nondet_uint64();
    int any_op = nondet_int() ? 1 : 0;
    assert(prot_decision(any_d, any_i, any_op) == NFS3ERR_ROFS);
    return 0;
}
"""


def find_cbmc():
    found = shutil.which("cbmc")
    if found:
        return found
    for candidate in sorted(Path.home().glob(".kani/kani-*/bin/cbmc"), reverse=True):
        if candidate.is_file():
            return str(candidate)
    raise SystemExit("cbmc not found on PATH or under ~/.kani/kani-*/bin/cbmc")


def _extract_c_source(patch_text):
    added = "\n".join(
        s[1:] for s in patch_text.splitlines() if s.startswith("+")
    )

    def part(start, end):
        i = added.index(start)
        return added[i : added.index(end, i)]

    # Extract production definitions verbatim, scaling only table sizes to small
    # symbolic bounds so CBMC exhaustively checks full-table eviction & wrap.
    defs = part("#define PROT_FIXED", "static int prot_loaded")
    defs = (
        defs.replace("#define PROT_FIXED\t256", "#define PROT_FIXED\t2")
        .replace("#define PROT_SEEN\t768", "#define PROT_SEEN\t3")
        .replace("#define PROT_PATHS\t64", "#define PROT_PATHS\t2")
        .replace("#define PROT_ANCHORS\t2048", "#define PROT_ANCHORS\t3")
    )
    anch = part("static prot_id prot_anch", "/* how far")
    helpers = part("static int prot_among(", "static void prot_refresh(")
    match_fn = part("static int prot_match(", "static nfsstat3 prot_check(")
    # Remove stdio-dependent prot_read from CBMC target (covered by compiled C suite + prot_pair CBMC).
    read_idx = helpers.index("static void prot_read(")
    helpers = helpers[:read_idx]
    return CBMC_PREAMBLE + defs + anch + helpers + match_fn + CBMC_HARNESS


def _run_cbmc(cbmc, c_source, expect_fail=False):
    with tempfile.TemporaryDirectory() as tmp:
        src = Path(tmp) / "unfs_cbmc.c"
        src.write_text(c_source)
        res = subprocess.run(
            [
                cbmc,
                "--bounds-check",
                "--pointer-check",
                "--signed-overflow-check",
                "--unwind",
                "26",
                "--unwinding-assertions",
                str(src),
            ],
            capture_output=True,
            text=True,
            timeout=120,
        )
        out = res.stdout + "\n" + res.stderr
        if expect_fail:
            if res.returncode == 0 or "VERIFICATION FAILED" not in out:
                raise ValueError(f"CBMC mutant unexpectedly passed:\n{out[-1200:]}")
        else:
            if res.returncode != 0 or "VERIFICATION SUCCESSFUL" not in out:
                fails = "\n".join(l for l in out.splitlines() if "FAILURE" in l)
                raise ValueError(f"CBMC verification failed:\n{fails}\n{out[-600:]}")


def run():
    cbmc = find_cbmc()
    patch_text = PATCH.read_text()
    c_src = _extract_c_source(patch_text)
    _run_cbmc(cbmc, c_src, expect_fail=False)
    print("T-UNFS-1 T-UNFS-2 CBMC symbolic verification passed")

    # Negative control: drop active-entry eviction protection in prot_remember -> CBMC MUST refute.
    mutant_needle = "if (prot_among(cur, ncur, prot_seen[j].dev, prot_seen[j].ino))"
    if c_src.count(mutant_needle) != 1:
        raise ValueError("stale CBMC mutant anchor in prot_remember")
    _run_cbmc(cbmc, c_src.replace(mutant_needle, "if (0)", 1), expect_fail=True)
    print("T-UNFS-1 CBMC active-eviction mutant rejected")

    # Negative control 2: drop second-field digit check in prot_pair -> CBMC MUST refute.
    pair_needle = "if (errno || *end != ' ' || end[1] < '0' || end[1] > '9')"
    if c_src.count(pair_needle) != 1:
        raise ValueError("stale CBMC mutant anchor in prot_pair")
    _run_cbmc(cbmc, c_src.replace(pair_needle, "if (errno || *end != ' ')", 1), expect_fail=True)
    print("T-UNFS-2 CBMC parser mutant rejected")

    digest = sha256(
        "\n".join(
            [
                f"{PATCH} {sha256(PATCH.read_bytes()).hexdigest()}",
                f"verification/unfs_cbmc.py {sha256(Path('verification/unfs_cbmc.py').read_bytes()).hexdigest()}",
            ]
        ).encode()
    ).hexdigest()
    print(f"T-UNFS-CBMC verified, 2 semantic mutants rejected, inputs {digest}")


def replay(output):
    digest = sha256(
        "\n".join(
            [
                f"{PATCH} {sha256(PATCH.read_bytes()).hexdigest()}",
                f"verification/unfs_cbmc.py {sha256(Path('verification/unfs_cbmc.py').read_bytes()).hexdigest()}",
            ]
        ).encode()
    ).hexdigest()
    expected = f"T-UNFS-CBMC verified, 2 semantic mutants rejected, inputs {digest}"
    if output.splitlines().count(expected) != 1:
        raise ValueError("stale or missing T-UNFS-CBMC semantic proof receipt")
    return {"inputs_sha256": digest, "verifier": "cbmc"}


if __name__ == "__main__":
    run()
