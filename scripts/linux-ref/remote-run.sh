#!/usr/bin/env bash
# M3.1 Steps D, E, F: Runs on the disposable Linux aarch64 KVM bare-metal host (c4a-highmem-96-metal).
# Records host/KVM/UFFD diagnostics, checks out Firecracker at pinned v1.16.0 (d83d72b7...),
# verifies pinned CI artefacts + release tarball, runs unmodified upstream functional & security
# integration suites inside pinned fcuvm:v90, captures a 20-cycle stock Firecracker boot-latency
# & create-rate reference benchmark, and archives /tmp/linux-ref-evidence.tar.gz.
set -euo pipefail

OUT="/tmp/linux-ref-out"
RES="/tmp/linux-ref-results"
mkdir -p "${OUT}" "${RES}"
exec > >(tee -a "${OUT}/runner.log") 2>&1

FC_SHA="d83d72b710361a10294480131377b1b00b163af8"
FC_REPO="https://github.com/firecracker-microvm/firecracker.git"
FC_TAG="v1.16.0"
FC_ARCH="aarch64"
REL_ASSET="firecracker-${FC_TAG}-${FC_ARCH}.tgz"
REL_SHA="531c713cdbc37d4b8bc2533d851aabc0267096afa1768086a37672abb668efd7"
FCUVM_IMG="public.ecr.aws/firecracker/fcuvm:v90"
ART_PREFIX="firecracker-ci/20260603-e656faf58d6c-0/aarch64"
ART_DIR="build/artifacts/20260603-e656faf58d6c-0/aarch64"
WORKERS="${LINUX_REF_WORKERS:-8}"

say() { echo "[linux-ref $(date -u +%H:%M:%S)] $*"; }

on_err() {
  local rc=$?
  say "ERROR exit=${rc}; tailing build/setup logs:"
  for lf in "${OUT}/setup-ci-artifacts.log" "${OUT}/build-examples.log"; do
    if [ -f "${lf}" ]; then
      echo "--- tail ${lf} ---"
      tail -n 60 "${lf}" || true
    fi
  done
  tar -czf /tmp/linux-ref-evidence.tar.gz -C "${OUT}" . 2>/dev/null || true
  exit "${rc}"
}
trap on_err ERR

say "=== Step D: Host & KVM verification ==="
{
  echo "date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "uname=$(uname -a)"
  echo "arch=$(uname -m)"
  lscpu
  free -h
  df -h /
  ls -la /dev/kvm /dev/net/tun
  grep -i userfaultfd "/boot/config-$(uname -r)" 2>/dev/null || true
} | tee "${OUT}/host-info.txt"

[ "$(uname -m)" = "aarch64" ] || { echo "FATAL: expected aarch64, got $(uname -m)"; exit 1; }
modprobe tun || true

python3 - <<'PY' | tee "${OUT}/kvm-probe.txt"
import fcntl, os
KVM_GET_API_VERSION = 0xAE00
KVM_CREATE_VM = 0xAE01
fd = os.open("/dev/kvm", os.O_RDWR)
ver = fcntl.ioctl(fd, KVM_GET_API_VERSION, 0)
assert ver == 12, f"expected KVM API 12, got {ver}"
vm = fcntl.ioctl(fd, KVM_CREATE_VM, 0)
assert vm >= 0, f"KVM_CREATE_VM failed: {vm}"
os.close(vm)
os.close(fd)
print(f"KVM_OK api_version={ver}")
PY

say "=== Step E: Dependencies, pinned Firecracker checkout (${FC_SHA}), artefacts, and release binaries ==="
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq git curl docker.io python3 squashfs-tools >/dev/null
# Match GCP VPC MTU (1460) so TLS / git fetches inside containers never stall or RST on path MTU.
mkdir -p /etc/docker
printf '{"mtu": 1460}\n' > /etc/docker/daemon.json
systemctl restart docker

# Keep /srv/firecracker and /srv/binaries on the same ext4 mount so jailer link(2) never hits EXDEV.
WORK="/srv/firecracker"
rm -rf /srv/firecracker /srv/binaries
mkdir -p "${WORK}" /srv/binaries/examples
git init -q "${WORK}"
git -C "${WORK}" remote add origin "${FC_REPO}"
git -C "${WORK}" fetch -q --depth 1 origin "${FC_SHA}"
git -C "${WORK}" -c advice.detachedHead=false checkout -q FETCH_HEAD
[ "$(git -C "${WORK}" rev-parse HEAD)" = "${FC_SHA}" ]
git -C "${WORK}" status --short > "${OUT}/git-status.txt"

say "Downloading and verifying pinned CI artefacts..."
mkdir -p "${WORK}/${ART_DIR}"
python3 - "${WORK}/${ART_DIR}" "/tmp/upstream-suite-artifacts.sha256" "${ART_PREFIX}" <<'PY'
import hashlib, os, sys, urllib.request
artdir, manifest, prefix = sys.argv[1:4]
n = 0
for line in open(manifest):
    line = line.strip()
    if not line or line.startswith("#"):
        continue
    rel, size_s, want_sha = line.split()
    dest = os.path.join(artdir, rel)
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    url = f"https://s3.amazonaws.com/spec.ccfc.min/{prefix}/{rel}"
    urllib.request.urlretrieve(url, dest)
    got_sz = os.path.getsize(dest)
    h = hashlib.sha256()
    with open(dest, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    assert got_sz == int(size_s) and h.hexdigest() == want_sha, f"mismatch on {rel}"
    n += 1
print(f"ARTEFACTS_VERIFIED count={n}")
PY
echo "${ART_DIR}" > "${WORK}/build/current_artifacts"

say "Downloading and verifying pinned Firecracker ${FC_TAG} release tarball..."
curl -fsSL --retry 5 -o "/tmp/${REL_ASSET}" "https://github.com/firecracker-microvm/firecracker/releases/download/${FC_TAG}/${REL_ASSET}"
echo "${REL_SHA}  /tmp/${REL_ASSET}" | sha256sum -c -
rm -rf /tmp/fc-rel && mkdir -p /tmp/fc-rel
tar -xzf "/tmp/${REL_ASSET}" -C /tmp/fc-rel
for f in /tmp/fc-rel/release-*/*-"${FC_TAG}-${FC_ARCH}" /tmp/fc-rel/release-*/*-"${FC_TAG}-${FC_ARCH}".debug; do
  [ -f "$f" ] || continue
  base="${f##*/}"
  base="${base/-${FC_TAG}-${FC_ARCH}/}"
  cp "$f" "/srv/binaries/${base}"
done
chmod 755 /srv/binaries/*
ls -la /srv/binaries | tee "${OUT}/release-binaries.txt"

say "Pulling pinned ${FCUVM_IMG}..."
for attempt in 1 2 3 4 5; do
  docker pull -q "${FCUVM_IMG}" && break
  say "docker pull attempt ${attempt} failed; sleeping 20s..."
  sleep 20
done
docker inspect --format='{{index .RepoDigests 0}}' "${FCUVM_IMG}" | tee "${OUT}/fcuvm-digest.txt"

say "Running setup-ci-artifacts.sh..."
docker run --rm --ulimit nofile=65536:65536 -v "${WORK}:/firecracker" -w /firecracker "${FCUVM_IMG}" \
  ./tools/setup-ci-artifacts.sh "${ART_DIR}" > "${OUT}/setup-ci-artifacts.log" 2>&1

say "Building upstream test examples (cargo -j 16)..."
docker run --rm --network=host --ulimit nofile=65536:65536 -v "${WORK}:/firecracker" -w /firecracker \
  -e CARGO_TARGET_DIR=/firecracker/build/cargo_target "${FCUVM_IMG}" bash -c "
  set -euo pipefail
  cargo build -j 16 --release --target ${FC_ARCH}-unknown-linux-musl --examples
  cargo build -j 16 --release --target ${FC_ARCH}-unknown-linux-musl -p clippy-tracing
  cargo build -j 16 --release --target ${FC_ARCH}-unknown-linux-musl -p log-instrument --examples
" > "${OUT}/build-examples.log" 2>&1

TARGET="${WORK}/build/cargo_target/${FC_ARCH}-unknown-linux-musl/release"
mkdir -p "${TARGET}/examples"
for f in /srv/binaries/*; do [ -f "$f" ] && cp -n "$f" "${TARGET}/" || true; done
for f in "${TARGET}"/*; do [ -f "$f" ] && [ -x "$f" ] && cp "$f" /srv/binaries/ || true; done
for f in "${TARGET}"/examples/*; do [ -f "$f" ] && [ -x "$f" ] && cp "$f" /srv/binaries/examples/ || true; done
ls /srv/binaries /srv/binaries/examples | tee "${OUT}/staged-binaries.txt"

say "=== Step F1: Linux aarch64 KVM stock Firecracker boot/create perf baseline (CE-0003) ==="
KERNEL_IMG="${WORK}/${ART_DIR}/vmlinux-6.1.172"
ROOTFS_IMG="${WORK}/${ART_DIR}/ubuntu-24.04.ext4"
python3 - "/srv/binaries/firecracker" "${KERNEL_IMG}" "${ROOTFS_IMG}" "${OUT}/linux-perf-baseline.json" <<'PY'
import datetime, http.client, json, math, os, socket, subprocess, sys, tempfile, time

fc_bin, kernel, rootfs, out_path = sys.argv[1:5]

class UHTTP(http.client.HTTPConnection):
    def __init__(self, p): super().__init__("localhost", timeout=15); self._p = p
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.settimeout(15); s.connect(self._p); self.sock = s

def req(sock, m, p, body=None, want=204):
    c = UHTTP(sock)
    try:
        hdr = {"Accept": "application/json"}; pl = None
        if body is not None:
            pl = json.dumps(body).encode(); hdr["Content-Type"] = "application/json"; hdr["Content-Length"] = str(len(pl))
        c.request(m, p, body=pl, headers=hdr)
        r = c.getresponse(); raw = r.read()
        if r.status != want: raise RuntimeError(f"{m} {p} -> {r.status}: {raw}")
    finally:
        c.close()

def run_batch(n=20):
    boot_ms, cycle_ms = [], []
    t_batch0 = time.monotonic()
    failures = 0
    for i in range(n):
        t0 = time.monotonic()
        with tempfile.TemporaryDirectory() as td:
            sock = os.path.join(td, "fc.sock")
            p = subprocess.Popen([fc_bin, "--api-sock", sock], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                for _ in range(200):
                    if os.path.exists(sock): break
                    time.sleep(0.005)
                req(sock, "PUT", "/machine-config", {"vcpu_count": 1, "mem_size_mib": 256})
                req(sock, "PUT", "/boot-source", {"kernel_image_path": kernel, "boot_args": "console=ttyS0 reboot=k panic=1 pci=off"})
                req(sock, "PUT", "/drives/rootfs", {"drive_id": "rootfs", "path_on_host": rootfs, "is_root_device": True, "is_read_only": True})
                tb0 = time.monotonic()
                req(sock, "PUT", "/actions", {"action_type": "InstanceStart"})
                boot_ms.append((time.monotonic() - tb0) * 1000.0)
            except Exception:
                failures += 1
            finally:
                p.terminate()
                try: p.wait(timeout=3)
                except Exception: p.kill(); p.wait()
            cycle_ms.append((time.monotonic() - t0) * 1000.0)
    wall_ms = (time.monotonic() - t_batch0) * 1000.0
    def pct(xs, p):
        s = sorted(xs)
        return round(s[max(0, math.ceil(p / 100 * len(s)) - 1)], 2) if s else 0.0
    return {
        "n": n, "failures": failures, "wall_ms": round(wall_ms, 1),
        "boot_p50_ms": pct(boot_ms, 50), "boot_p95_ms": pct(boot_ms, 95), "boot_max_ms": round(max(boot_ms), 2) if boot_ms else 0.0,
        "cycle_p50_ms": pct(cycle_ms, 50), "create_rate_per_min": round(n * 60000.0 / max(wall_ms, 1.0), 1),
    }

r1 = run_batch(20)
r2 = run_batch(20)
doc = {
    "schema_version": 1,
    "generated_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "baseline_firecracker_revision": "d83d72b710361a10294480131377b1b00b163af8",
    "kernel": os.path.basename(kernel),
    "runs": [r1, r2],
}
with open(out_path, "w") as f:
    json.dump(doc, f, indent=2)
print("LINUX_PERF", json.dumps(doc))
PY

say "=== Step F2: Collect & run upstream functional & security integration suites (workers=${WORKERS}) ==="
COMMON=(--privileged --security-opt seccomp=unconfined --ulimit core=0 --ulimit nofile=4096:4096
  --ulimit memlock=-1:-1 --volume /dev:/dev --volume /srv:/srv --volume "${RES}:/results"
  --volume /boot:/boot --env PYTHONDONTWRITEBYTECODE=1 --workdir /)
INSRV=(sh -c 'rm -rf /firecracker && ln -s /srv/firecracker /firecracker && cd /firecracker && exec "$@"' sh)

docker run --rm "${COMMON[@]}" "${FCUVM_IMG}" "${INSRV[@]}" \
  ./tools/test.sh --binary-dir /srv/binaries --collect-only -qqq -p no:cacheprovider -- \
  integration_tests/functional integration_tests/security > "${OUT}/collected.txt" 2>&1 || true
COLLECTED="$(grep -c '::' "${OUT}/collected.txt" || true)"
say "Collected ${COLLECTED} tests"
[ "${COLLECTED}" -gt 0 ] || { say "FATAL: collected 0 tests (see ${OUT}/collected.txt)"; cat "${OUT}/collected.txt"; exit 2; }

trap - ERR
set +e
START=$(date +%s)
timeout 10800 docker run --rm "${COMMON[@]}" "${FCUVM_IMG}" "${INSRV[@]}" \
  ./tools/test.sh --binary-dir /srv/binaries -rA \
  -n "${WORKERS}" --dist worksteal --timeout 300 --timeout-method=thread \
  --junitxml=/results/junit.xml --json-report-file=/results/report.json -- \
  integration_tests/functional integration_tests/security \
  2>&1 | gzip -6 > "${OUT}/pytest.log.gz"
PYTEST_RC=${PIPESTATUS[0]}
WALL_S=$(( $(date +%s) - START ))
set -e
trap on_err ERR
echo "rc=${PYTEST_RC} wall_s=${WALL_S} collected=${COLLECTED}" | tee "${OUT}/run.txt"

[ -f "${RES}/junit.xml" ] && gzip -9 -c "${RES}/junit.xml" > "${OUT}/junit.xml.gz"
[ -f "${RES}/report.json" ] && gzip -9 -c "${RES}/report.json" > "${OUT}/report.json.gz"
{ gzip -dc "${OUT}/pytest.log.gz" | grep -E '^\[gw[0-9]+\] |^replacing crashed|^worker .* crashed'
  gzip -dc "${OUT}/pytest.log.gz" | awk '/short test summary info/{f=1} f'; } > "${OUT}/pytest-progress.log" || true

# Emit canonical outcomes JSON + TSV using uploaded collect.py if present, plus direct report.json parser
if [ -f /tmp/collect.py ] && [ -s "${RES}/report.json" ]; then
  python3 -I /tmp/collect.py "${OUT}/results.json" --collected "${OUT}/collected.txt" --meta "${OUT}/meta.json" \
    --exitcode "${PYTEST_RC}" --log "${OUT}/pytest-progress.log" --junit "${RES}/junit.xml" "${RES}/report.json" || true
fi

if [ -s "${OUT}/results.json" ]; then
  python3 - "${OUT}/results.json" "${OUT}/linux-outcomes.tsv" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
tests = doc.get("tests", doc) if isinstance(doc, dict) else {}
with open(sys.argv[2], "w") as f:
    f.write("nodeid\toutcome\tmessage\n")
    for nid in sorted(tests):
        v = tests[nid]
        if isinstance(v, dict):
            out = str(v.get("outcome", ""))
            msg = str(v.get("message", "") or "").replace("\n", " ").replace("\t", " ")[:300]
        else:
            out, msg = str(v), ""
        f.write(f"{nid}\t{out}\t{msg}\n")
print(f"WROTE_TSV count={len(tests)}")
PY
fi

tar -czf /tmp/linux-ref-evidence.tar.gz -C "${OUT}" .
say "DONE /tmp/linux-ref-evidence.tar.gz"
