"""Fetch pinned verification tools under target/, without installing runtime packages."""

import hashlib
import json
from pathlib import Path
import platform
import shutil
import subprocess
import tarfile
import tempfile

TOOLS = Path("target/formal-tools")
VERSION = "0.2026.12.06.d8ac11a"
VERUS = {
    ("Darwin", "arm64"): (
        "arm64-macos",
        "b2badb8e5bed98e2b476ee1d1541c0d45a864e5f592b7eba3afa38a9b6421195",
    ),
    ("Linux", "x86_64"): (
        "x86-linux",
        "48b15010f46aa5a8f9bf3452dd8729643db2b99bd536dc74367310e15a156d0e",
    ),
}
# gobra/gobra.jar layer from ghcr.io/viperproject/gobra:v26.09 linux/amd64.
LAYER = "34b8c5343280183db2e1f7ac985267a61033cd04ed2ee4ee57fcb27d8d0ca071"
JAR = "3a073bf03a033d4763f5a0a12879b2ad11d2e78475e6aa5758c73c69e44dc943"
CURL = ["curl", "--fail", "--silent", "--show-error", "--location", "--retry", "3"]


def verify(path, expected):
    with path.open("rb") as f:
        if hashlib.file_digest(f, "sha256").hexdigest() != expected:
            raise ValueError(f"digest mismatch for {path}")


def verus():
    host, digest = VERUS[platform.system(), platform.machine()]
    archive = TOOLS / f"verus-{VERSION}-{host}.zip"
    if not archive.exists():
        url = f"https://github.com/verus-lang/verus/releases/download/release/{VERSION}/{archive.name}"
        with tempfile.TemporaryDirectory(dir=TOOLS) as tmp:
            dest = Path(tmp) / archive.name
            subprocess.run([*CURL, url, "-o", dest], check=True)
            verify(dest, digest)
            dest.replace(archive)
    verify(archive, digest)
    subprocess.run(["unzip", "-oq", archive, "-d", TOOLS], check=True)
    return TOOLS / f"verus-{host}" / "verus"


def gobra():
    jar = TOOLS / "gobra.jar"
    if not jar.exists():
        # Public container registry, anonymous pull. Only extract the jar.
        token = json.loads(
            subprocess.check_output(
                [
                    *CURL,
                    "https://ghcr.io/token?service=ghcr.io&scope=repository:viperproject/gobra:pull",
                ]
            )
        )["token"]
        url = f"https://ghcr.io/v2/viperproject/gobra/blobs/sha256:{LAYER}"
        with tempfile.TemporaryDirectory(dir=TOOLS) as tmp:
            layer = Path(tmp) / "layer.tgz"
            dest = Path(tmp) / "gobra.jar"
            subprocess.run(
                [*CURL, "-H", "@-", url, "-o", layer],
                input=f"Authorization: Bearer {token}\n",
                text=True,
                check=True,
            )
            verify(layer, LAYER)
            with tarfile.open(layer) as archive, dest.open("wb") as output:
                shutil.copyfileobj(archive.extractfile("gobra/gobra.jar"), output)
            verify(dest, JAR)
            dest.replace(jar)
    verify(jar, JAR)
    return jar
