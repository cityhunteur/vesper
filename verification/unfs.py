"""Compile the patched list reader and identity stores in isolation."""

from pathlib import Path
import subprocess
import tempfile

PATCH = Path("third_party/unfs3/patches/0006-protect-by-identity.patch")

PREAMBLE = r"""
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#define TRUE 1
#define FALSE 0
#define NFS_MAXPATHLEN 1024
typedef uint64_t uint64;
static int prot_broken;
static size_t prot_told, prot_off;
"""
MAIN = r"""
static int stores(void) {
    if (PROT_SEEN != 768 || PROT_PATHS != 64 || PROT_ANCHORS != 2048) return 1;
    prot_id active[PROT_PATHS];
    for (int i = 0; i < PROT_PATHS; i++) active[i] = (prot_id){1,i};
    for (int i = 0; i < 2 * PROT_SEEN; i++)
        prot_remember(1,i,active,PROT_PATHS);
    if (prot_nseen != PROT_SEEN || prot_match(1,PROT_PATHS)) return 2;
    for (int i = 0; i < PROT_PATHS; i++)
        if (!prot_match(1,i) || prot_match(2,i)) return 3;
    for (int i = 0; i < PROT_ANCHORS; i++) prot_anchor(1,i);
    prot_anchor(1,0);
    prot_anchor(1,PROT_ANCHORS);
    if (prot_nanch != PROT_ANCHORS || !prot_among(prot_anch,prot_nanch,1,0)
        || prot_among(prot_anch,prot_nanch,1,1)) return 4;
    return 0;
}

int main(int argc, char **argv) {
    (void)argv;
    if (argc > 1) return stores();
    prot_read(stdin);
    printf("%d %d %d %zu\n", prot_broken, prot_fixed, prot_np, prot_off);
    for (int i = 0; i < prot_np; ++i) free(prot_paths[i]);
    return 0;
}
"""


def check():
    added = "\n".join(
        s[1:] for s in PATCH.read_text().splitlines() if s.startswith("+")
    )

    def part(start, end):
        i = added.index(start)
        return added[i : added.index(end, i)]

    code = PREAMBLE + part("#define PROT_FIXED", "static int prot_loaded")
    code += part("static prot_id prot_anch", "/* how far")
    code += part("static int prot_among(", "static void prot_refresh(")
    code += part("static int prot_match(", "static nfsstat3 prot_check(") + MAIN
    with tempfile.TemporaryDirectory() as tmp:
        exe = Path(tmp) / "check"
        subprocess.run(
            [
                "cc",
                "-std=gnu11",
                "-Wall",
                "-Wextra",
                "-Werror",
                "-x",
                "c",
                "-",
                "-o",
                exe,
            ],
            input=code.encode(),
            check=True,
        )
        subprocess.run([exe, "stores"], check=True, timeout=5)
        print("T-UNFS-1 protected IDs and anchor eviction examples passed")

        def expect(data, expected):
            actual = (
                subprocess.check_output([exe], input=data, timeout=5).decode().strip()
            )
            if actual != expected:
                raise ValueError(f"{data[:40]!r} got {actual}, expected {expected}")

        for tag in (b"i", b"s", b"a"):
            good = tag + b" 0 18446744073709551615\n"
            expect(good, f"0 {int(tag == b'i')} 0 {len(good)}")
            for pair in [
                b"",
                b"1",
                b"0 0 ",
                b"-1 2",
                b"1 +2",
                b"1  2",
                b"1 18446744073709551616",
            ]:
                line = tag + b" " + pair + b"\n"
                expect(line, f"1 0 0 {len(line)}")
        for line in (b"x 1 2\n", b"p relative\n"):
            expect(line, f"1 0 0 {len(line)}")
        expect(b"i 1 2\np /partial", "0 1 0 6")
        expect(b"p /x\0y\n", "1 0 0 0")
        expect(b"p /" + b"x" * 1028 + b"\n", "1 0 0 0")
        for n in (256, 257):
            expect(b"i 1 2\n" * n, f"{n - 256} 256 0 {6 * n}")
        for n in (64, 65):
            expect(b"p /x\n" * n, f"{n - 64} 0 64 {5 * n}")
    print("T-UNFS-2 patched prot_pair and prot_read examples passed")


if __name__ == "__main__":
    check()
