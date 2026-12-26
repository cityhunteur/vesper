#!/usr/bin/env bash
# M3.3 / TD-047 / TD-033: Pre-GA Backend A verification suite on Apple silicon.
# Covers:
#   1. Firecracker virtio-blk & virtio-net rate-limiter conformance via vesperd (real token-bucket throttling)
#   2. Firecracker logger & metrics pipe emission, FlushMetrics burst responsiveness, and error handling
#   3. Idle System VM memory measurement against the design-v0 1.5 GiB target
#   4. Storage (fio sequential + 4 KiB random sync) and network (iperf3 + ping RTT) baselines: vesper vs vesper-runc
#   5. Sudden-stop / simulated macOS crash recovery (SIGKILL on vesper-vmlauncher -> reboot -> volume SHA-256 intact)
#
# Needs `make systemvm-up-snapshot && make docker-up` and internet access for alpine/fio/iperf3 image build.
# Writes run/systemvm/ga-verify-report.json stamped with the pinned baseline revisions.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT_DIR}"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
REPORT="${ROOT_DIR}/run/systemvm/ga-verify-report.json"
IMAGE="${GA_IMAGE:-alpine:3.22}"
BENCH_IMAGE="vesper-ga-bench:local"
DOCKER="${DOCKER_BIN:-docker}"
export DOCKER_HOST="unix://${SOCKET}"
mkdir -p "$(dirname "${REPORT}")" "${ROOT_DIR}/run/vesperd-share" "${ROOT_DIR}/run/ga-verify"
chmod 700 "${ROOT_DIR}/run/ga-verify"

[ -S "${SOCKET}" ] || { echo "ga-verify-suite: ${SOCKET} missing; run 'make systemvm-up-snapshot && make docker-up'" >&2; exit 2; }
cargo build -q --bin systemvmctl --bin vesperd --bin baselinectl || exit 2
bash scripts/macos/sign.sh debug vesperd >/dev/null 2>&1 || true
CTL="${ROOT_DIR}/target/debug/systemvmctl"
VESPERD="${ROOT_DIR}/target/debug/vesperd"

steps=()
record() {
  local d
  d="$(printf '%s' "$3" | tr '\n' ' ' | cut -c1-500 | sed 's/\\/\\\\/g; s/"/\\"/g')"
  steps+=("{\"name\":\"$1\",\"ok\":$2,\"detail\":\"${d}\"}")
  if [ "$2" = true ]; then echo "ok   $1: ${d:0:220}"; else echo "FAIL $1: ${d:0:300}"; fi
}

cleanup() {
  "${DOCKER}" rm -f ga-iperf-srv-vesper ga-iperf-srv-runc ga-crash-writer >/dev/null 2>&1 || true
  "${DOCKER}" network rm ga-bench-net >/dev/null 2>&1 || true
  "${DOCKER}" volume rm -f vesper-ga-crash-vol >/dev/null 2>&1 || true
  rm -rf "${ROOT_DIR}/run/ga-verify" "${ROOT_DIR}/run/vesperd-share/ga-rl-"* 2>/dev/null || true
}
trap cleanup EXIT

# Helper: start vesperd for a test id and wait for socket.
start_vesperd() {
  local id="$1" sock="$2"
  shift 2
  rm -f "${sock}" "${sock}.lock"
  "${VESPERD}" --backend systemvm --id "${id}" --socket "${sock}" "$@" >"${ROOT_DIR}/run/ga-verify/${id}.log" 2>&1 &
  VPID=$!
  for _ in $(seq 1 100); do
    [ -S "${sock}" ] && return 0
    kill -0 "${VPID}" 2>/dev/null || return 1
    sleep 0.1
  done
  return 1
}

stop_vesperd() {
  local pid="$1"
  kill -TERM "${pid}" 2>/dev/null || true
  wait "${pid}" 2>/dev/null || true
}

# --- 1. Idle System VM memory against 1.5 GiB (1536 MiB) design-v0 threshold ---------------------------------------
mem_line="$("${CTL}" control fcparity mem 2>/dev/null | grep '^MEM' | head -1)"
total_mib="$(python3 -I -c 'import json; print(json.load(open("build/systemvm/launch-config.json")).get("memory_mib", 0))' 2>/dev/null || echo 0)"
idle_res="$(python3 -I - "${mem_line}" "${total_mib}" <<'PY'
import sys
kv = dict(p.split("=", 1) for p in sys.argv[1].split()[1:] if "=" in p)
total_mib = float(sys.argv[2])
avail_mib = int(kv.get("avail_kib", 0)) / 1024.0
fc_n = int(kv.get("firecracker", 0))
fc_rss_mib = int(kv.get("firecracker_rss_kib", 0)) / 1024.0
used_total_mib = total_mib - avail_mib
used_excl_fc_mib = max(0.0, used_total_mib - fc_rss_mib)
ok = total_mib > 0 and avail_mib > 0 and used_total_mib <= 1536.0
print(f"{'true' if ok else 'false'} used_mib={used_total_mib:.1f} excl_warm_fc_mib={used_excl_fc_mib:.1f} fc_count={fc_n} total_mib={total_mib:.0f} avail_mib={avail_mib:.1f} limit_mib=1536")
PY
)"
record idle_systemvm_memory "${idle_res%% *}" "${idle_res#* }"

# --- 2. Rate-limiter conformance via vesperd (real virtio-blk throttling + virtio-net config/patch) ---------------
"${DOCKER}" image inspect "${IMAGE}" >/dev/null 2>&1 || "${DOCKER}" pull -q "${IMAGE}" >/dev/null 2>&1
RL_ROOTFS="${ROOT_DIR}/run/vesperd-share/ga-rl-rootfs.ext4"
RL_DATA="${ROOT_DIR}/run/vesperd-share/ga-rl-data.img"
rm -f "${RL_ROOTFS}" "${RL_DATA}"
# Build a minimal 16 MiB ext4 rootfs with busybox (+ musl loader) + 8 MiB scratch drive inside the shared directory.
"${DOCKER}" run --rm -v "${ROOT_DIR}/run/vesperd-share:/share" "${IMAGE}" sh -c '
  apk add --no-cache -q e2fsprogs >/dev/null 2>&1
  mkdir -p /tmp/r/bin /tmp/r/lib /tmp/r/dev /tmp/r/proc /tmp/r/tmp
  cp /bin/busybox /tmp/r/bin/busybox
  cp /lib/ld-musl-*.so.1 /tmp/r/lib/
  ln -sf busybox /tmp/r/bin/sh
  dd if=/dev/zero of=/share/ga-rl-rootfs.ext4 bs=1M count=16 2>/dev/null
  mke2fs -q -t ext4 -d /tmp/r /share/ga-rl-rootfs.ext4
  dd if=/dev/urandom of=/share/ga-rl-data.img bs=1M count=8 2>/dev/null
' >/dev/null 2>&1

run_rl_case() {
  local id="$1" limiter_json="$2"
  local sock="${ROOT_DIR}/run/ga-verify/${id}.sock"
  start_vesperd "${id}" "${sock}" \
    --stage "share:${RL_ROOTFS}:/rootfs.ext4" \
    --stage "share:${RL_DATA}:/data.img" \
    --tap tap0 || { echo "ERR start_vesperd failed"; return 1; }
  local res
  res="$(python3 -I - "${sock}" "${limiter_json}" <<'PY'
import base64, http.client, json, socket, sys

sock_path, lim_raw = sys.argv[1], sys.argv[2]
lim = json.loads(lim_raw) if lim_raw else None

class UHTTP(http.client.HTTPConnection):
    def __init__(self, p): super().__init__("localhost", timeout=30); self._p = p
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.settimeout(30); s.connect(self._p); self.sock = s

def req(m, p, body=None, want=204):
    c = UHTTP(sock_path)
    try:
        hdr = {"Accept": "application/json"}
        pl = None
        if body is not None:
            pl = json.dumps(body).encode()
            hdr["Content-Type"] = "application/json"
            hdr["Content-Length"] = str(len(pl))
        c.request(m, p, body=pl, headers=hdr)
        r = c.getresponse(); raw = r.read()
        if r.status != want:
            raise RuntimeError(f"{m} {p} -> {r.status}: {raw.decode(errors='replace')}")
        return json.loads(raw) if raw else None
    finally:
        c.close()

cmd = 't0=$(/bin/busybox cut -d" " -f1 /proc/uptime); /bin/busybox dd if=/dev/vdb of=/dev/null bs=1M count=8 2>/dev/null; t1=$(/bin/busybox cut -d" " -f1 /proc/uptime); echo "RL_TIMING $t0 $t1"'
b64 = base64.b64encode(cmd.encode()).decode()

req("PUT", "/machine-config", {"vcpu_count": 1, "mem_size_mib": 128})
req("PUT", "/boot-source", {
    "kernel_image_path": "/Image",
    "initrd_path": "/initrd.gz",
    "boot_args": f"console=ttyS0 reboot=k panic=1 pci=off rdinit=/init vesper_rootfs=1 vesper_cmd={b64}",
})
req("PUT", "/drives/rootfs", {"drive_id": "rootfs", "path_on_host": "/rootfs.ext4", "is_root_device": True, "is_read_only": False})
data_drive = {"drive_id": "data", "path_on_host": "/data.img", "is_root_device": False, "is_read_only": True}
if lim is not None:
    data_drive["rate_limiter"] = lim
req("PUT", "/drives/data", data_drive)
net_cfg = {"iface_id": "eth0", "host_dev_name": "tap0", "guest_mac": "06:00:ac:10:00:02"}
if lim is not None:
    net_cfg["rx_rate_limiter"] = lim
    net_cfg["tx_rate_limiter"] = lim
req("PUT", "/network-interfaces/eth0", net_cfg)
cfg = req("GET", "/vm/config", want=200)
if lim is not None:
    d_cfg = [d for d in cfg.get("drives", []) if d["drive_id"] == "data"][0]
    n_cfg = [n for n in cfg.get("network-interfaces", []) if n["iface_id"] == "eth0"][0]
    assert d_cfg.get("rate_limiter", {}).get("bandwidth", {}).get("size") == lim["bandwidth"]["size"], f"drive rl mismatch: {d_cfg}"
    assert n_cfg.get("rx_rate_limiter", {}).get("bandwidth", {}).get("size") == lim["bandwidth"]["size"], f"net rx rl mismatch: {n_cfg}"
req("PUT", "/actions", {"action_type": "InstanceStart"})
print("STARTED")
PY
)"
  if [ "${res}" != "STARTED" ]; then
    stop_vesperd "${VPID}"
    echo "ERR ${res}"
    return 1
  fi
  # Wait for guest workload exit in console log (up to 25 s)
  local log_out="" timing=""
  for _ in $(seq 1 50); do
    log_out="$("${CTL}" control vesperd log "${id}" 200 2>/dev/null || true)"
    timing="$(printf '%s\n' "${log_out}" | grep 'RL_TIMING ' | tail -1 || true)"
    [ -n "${timing}" ] && break
    sleep 0.5
  done
  stop_vesperd "${VPID}"
  if [ -z "${timing}" ]; then
    echo "ERR no RL_TIMING in console log"
    return 1
  fi
  python3 -I - "${timing}" <<'PY'
import sys
parts = sys.argv[1].split()
t0, t1 = float(parts[-2]), float(parts[-1])
print(f"{max(0.0, t1 - t0):.3f}")
PY
}

unthrottled_s="$(run_rl_case ga-rl-fast "")"
# 2 MiB/s bandwidth token bucket (refill 2 MiB every 1000 ms) on 8 MiB read -> >= 2.5 s (1 initial bucket + 3 refills)
throttled_s="$(run_rl_case ga-rl-slow '{"bandwidth":{"size":2097152,"refill_time":1000},"ops":{"size":500,"refill_time":1000}}')"
rl_ok="$(python3 -I - "${unthrottled_s}" "${throttled_s}" <<'PY'
import sys
try:
    u, t = float(sys.argv[1]), float(sys.argv[2])
    ok = (u < 1.5) and (t >= 1.8) and (t > u * 5.0)
    print(f"{'true' if ok else 'false'} unthrottled_8mib_s={u:.3f} throttled_2mibs_8mib_s={t:.3f} ratio={t/max(u,0.001):.1f}x")
except Exception as e:
    print(f"false parse_err={e} raw=({sys.argv[1]!r}, {sys.argv[2]!r})")
PY
)"
record rate_limiter_conformance "${rl_ok%% *}" "${rl_ok#* }"

# Also verify runtime PATCH /drives/data and PATCH /network-interfaces/eth0 rate-limiter updates
rl_patch_sock="${ROOT_DIR}/run/ga-verify/ga-rl-patch.sock"
if start_vesperd ga-rl-patch "${rl_patch_sock}" --stage "share:${RL_DATA}:/data.img" --tap tap0; then
  patch_out="$(python3 -I - "${rl_patch_sock}" <<'PY'
import http.client, json, socket, sys
sock_path = sys.argv[1]
class UHTTP(http.client.HTTPConnection):
    def __init__(self, p): super().__init__("localhost", timeout=20); self._p = p
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.settimeout(20); s.connect(self._p); self.sock = s
def req(m, p, body=None, want=204):
    c = UHTTP(sock_path)
    try:
        hdr = {"Accept": "application/json"}; pl = None
        if body is not None:
            pl = json.dumps(body).encode(); hdr["Content-Type"] = "application/json"; hdr["Content-Length"] = str(len(pl))
        c.request(m, p, body=pl, headers=hdr)
        r = c.getresponse(); raw = r.read()
        if r.status != want: raise RuntimeError(f"{m} {p} -> {r.status}: {raw.decode(errors='replace')}")
        return json.loads(raw) if raw else None
    finally:
        c.close()
req("PUT", "/machine-config", {"vcpu_count": 1, "mem_size_mib": 128})
req("PUT", "/boot-source", {"kernel_image_path": "/Image", "initrd_path": "/initrd.gz", "boot_args": "console=ttyS0 reboot=k panic=1 pci=off rdinit=/init"})
req("PUT", "/drives/data", {"drive_id": "data", "path_on_host": "/data.img", "is_root_device": False, "is_read_only": True})
req("PUT", "/network-interfaces/eth0", {"iface_id": "eth0", "host_dev_name": "tap0", "guest_mac": "06:00:ac:10:00:03"})
req("PUT", "/actions", {"action_type": "InstanceStart"})
req("PATCH", "/drives/data", {"drive_id": "data", "rate_limiter": {"bandwidth": {"size": 4194304, "refill_time": 1000}}})
req("PATCH", "/network-interfaces/eth0", {"iface_id": "eth0", "rx_rate_limiter": {"bandwidth": {"size": 1048576, "refill_time": 1000}}, "tx_rate_limiter": {"bandwidth": {"size": 1048576, "refill_time": 1000}}})
cfg = req("GET", "/vm/config", want=200)
d = [x for x in cfg["drives"] if x["drive_id"] == "data"][0]
n = [x for x in cfg["network-interfaces"] if x["iface_id"] == "eth0"][0]
assert d["rate_limiter"]["bandwidth"]["size"] == 4194304
assert n["rx_rate_limiter"]["bandwidth"]["size"] == 1048576
assert n["tx_rate_limiter"]["bandwidth"]["size"] == 1048576
print("OK drive=4MiB/s net_rx=1MiB/s net_tx=1MiB/s")
PY
  2>&1)"
  stop_vesperd "${VPID}"
  case "${patch_out}" in OK*) record rate_limiter_runtime_patch true "${patch_out}" ;; *) record rate_limiter_runtime_patch false "${patch_out}" ;; esac
else
  record rate_limiter_runtime_patch false "failed to start vesperd"
fi

# --- 3. Logger & metrics pipes, FlushMetrics burst & error-resilience under back-pressure -------------------------
pipe_sock="${ROOT_DIR}/run/ga-verify/ga-pipes.sock"
"${CTL}" control vesperd store-rm ga-pipes-metrics >/dev/null 2>&1 || true
if start_vesperd ga-pipes "${pipe_sock}"; then
  pipe_out="$(python3 -I - "${pipe_sock}" <<'PY'
import http.client, json, socket, sys, time
sock_path = sys.argv[1]
class UHTTP(http.client.HTTPConnection):
    def __init__(self, p): super().__init__("localhost", timeout=20); self._p = p
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.settimeout(20); s.connect(self._p); self.sock = s
def req(m, p, body=None, want=204):
    c = UHTTP(sock_path)
    try:
        hdr = {"Accept": "application/json"}; pl = None
        if body is not None:
            pl = json.dumps(body).encode(); hdr["Content-Type"] = "application/json"; hdr["Content-Length"] = str(len(pl))
        c.request(m, p, body=pl, headers=hdr)
        r = c.getresponse(); raw = r.read()
        if r.status != want: raise RuntimeError(f"{m} {p} -> {r.status}: {raw.decode(errors='replace')}")
        return json.loads(raw) if raw else None
    finally:
        c.close()

# Unwritable logger path fails cleanly with 400 and leaves VMM alive
err_doc = req("PUT", "/logger", {"log_path": "/no-such-dir/fc.log", "level": "Info"}, want=400)
assert "fault_message" in err_doc
req("PUT", "/logger", {"log_path": "/fc.log", "level": "Info", "show_level": True, "show_log_origin": True}, want=204)
req("PUT", "/metrics", {"metrics_path": "/fc.metrics"}, want=204)
req("PUT", "/machine-config", {"vcpu_count": 1, "mem_size_mib": 128}, want=204)
req("PUT", "/boot-source", {"kernel_image_path": "/Image", "initrd_path": "/initrd.gz", "boot_args": "console=ttyS0 reboot=k panic=1 pci=off rdinit=/init"}, want=204)
req("PUT", "/actions", {"action_type": "InstanceStart"}, want=204)
t0 = time.monotonic()
for _ in range(50):
    req("PUT", "/actions", {"action_type": "FlushMetrics"}, want=204)
elapsed = time.monotonic() - t0
info = req("GET", "/", want=200)
assert info["state"] == "Running"
print(f"OK flushes=50 elapsed_s={elapsed:.3f} state={info['state']}")
PY
  2>&1)"
  files_out="$("${CTL}" control vesperd files ga-pipes 2>/dev/null || true)"
  log_bytes="$(printf '%s\n' "${files_out}" | awk '/^FILE \/fc\.log / {for(i=1;i<=NF;i++) if($i~/^bytes=/){sub("bytes=","",$i); print $i}}')"
  met_bytes="$(printf '%s\n' "${files_out}" | awk '/^FILE \/fc\.metrics / {for(i=1;i<=NF;i++) if($i~/^bytes=/){sub("bytes=","",$i); print $i}}')"
  staged_met="$("${VESPERD}" stage --id ga-pipes jail:/fc.metrics store:ga-pipes-metrics 2>&1 || true)"
  stop_vesperd "${VPID}"
  "${CTL}" control vesperd store-rm ga-pipes-metrics >/dev/null 2>&1 || true
  if [[ "${pipe_out}" == OK* ]] && [ "${log_bytes:-0}" -gt 0 ] && [ "${met_bytes:-0}" -gt 1000 ] && [[ "${staged_met}" == STAGED* ]]; then
    record logger_metrics_pipes true "${pipe_out} log_bytes=${log_bytes} metrics_bytes=${met_bytes} ${staged_met}"
  else
    record logger_metrics_pipes false "out=${pipe_out} log_bytes=${log_bytes:-0} metrics_bytes=${met_bytes:-0} staged=${staged_met}"
  fi
else
  record logger_metrics_pipes false "failed to start vesperd"
fi

# --- 4. Storage (fio) & Network (iperf3 + ping) baselines: vesper vs vesper-runc ---------------------------------
if ! "${DOCKER}" image inspect "${BENCH_IMAGE}" >/dev/null 2>&1; then
  "${DOCKER}" rm -f ga-bench-builder >/dev/null 2>&1 || true
  "${DOCKER}" run --name ga-bench-builder --runtime vesper-runc "${IMAGE}" sh -c 'apk add --no-cache -q fio iperf3 iputils-ping >/dev/null' >/dev/null 2>&1
  "${DOCKER}" commit ga-bench-builder "${BENCH_IMAGE}" >/dev/null 2>&1
  "${DOCKER}" rm -f ga-bench-builder >/dev/null 2>&1
fi

fio_summary=""
fio_ok=true
for rt in vesper-runc vesper; do
  out="$("${DOCKER}" run --rm --runtime "${rt}" "${BENCH_IMAGE}" sh -c '
    seq_w="$(fio --name=seqw --filename=/tmp/f.bin --rw=write --bs=1M --size=32M --fsync=1 --output-format=json 2>/dev/null)"
    rand_rw="$(fio --name=rand --filename=/tmp/r.bin --rw=randrw --bs=4k --size=8M --fsync=1 --time_based=1 --runtime=3 --output-format=json 2>/dev/null)"
    printf "%s\n---SPLIT---\n%s\n" "$seq_w" "$rand_rw"
  ' 2>&1)"
  parsed="$(printf '%s' "${out}" | python3 -I -c '
import json, sys
rt = sys.argv[1]
raw = sys.stdin.read()
parts = raw.split("---SPLIT---")
if len(parts) != 2:
    print(f"FAIL {rt}: split failed")
    sys.exit(0)
try:
    j1 = json.loads(parts[0][parts[0].find("{"):])
    j2 = json.loads(parts[1][parts[1].find("{"):])
    seq_bw = j1["jobs"][0]["write"]["bw_bytes"] / (1024*1024)
    riops = j2["jobs"][0]["read"]["iops"]
    wiops = j2["jobs"][0]["write"]["iops"]
    print(f"OK {rt}: seq_write_fsync={seq_bw:.1f}MiB/s rand4k_fsync_read_iops={riops:.0f} write_iops={wiops:.0f}")
except Exception as e:
    print(f"FAIL {rt}: {e}")
' "${rt}")"
  [[ "${parsed}" == OK* ]] || fio_ok=false
  fio_summary="${fio_summary}${parsed#OK }; "
done
record storage_fio_baseline "${fio_ok}" "${fio_summary}"

"${DOCKER}" network rm ga-bench-net >/dev/null 2>&1 || true
"${DOCKER}" network create ga-bench-net >/dev/null 2>&1
net_summary=""
net_ok=true
for rt in vesper-runc vesper; do
  srv="ga-iperf-srv-${rt}"
  "${DOCKER}" rm -f "${srv}" >/dev/null 2>&1 || true
  "${DOCKER}" run -d --name "${srv}" --network ga-bench-net --runtime "${rt}" "${BENCH_IMAGE}" iperf3 -s >/dev/null 2>&1
  sleep 1
  out="$("${DOCKER}" run --rm --network ga-bench-net --runtime "${rt}" "${BENCH_IMAGE}" sh -c "
    ping_out=\$(ping -c 10 -i 0.05 ${srv} 2>&1 | tail -1)
    iperf_json=\$(iperf3 -c ${srv} -t 3 -J 2>/dev/null)
    printf 'PING:%s\n---SPLIT---\n%s\n' \"\$ping_out\" \"\$iperf_json\"
  " 2>&1)"
  "${DOCKER}" rm -f "${srv}" >/dev/null 2>&1 || true
  parsed="$(printf '%s' "${out}" | python3 -I -c '
import json, re, sys
rt = sys.argv[1]
raw = sys.stdin.read()
parts = raw.split("---SPLIT---")
if len(parts) != 2:
    print(f"FAIL {rt}: split failed")
    sys.exit(0)
m = re.search(r"([0-9.]+)/([0-9.]+)/([0-9.]+)", parts[0])
rtt = f"{m.group(2)}ms" if m else "?"
try:
    j = json.loads(parts[1][parts[1].find("{"):])
    mbps = j["end"]["sum_received"]["bits_per_second"] / 1e6
    print(f"OK {rt}: tcp={mbps:.1f}Mbps rtt_avg={rtt}")
except Exception as e:
    print(f"FAIL {rt}: {e}")
' "${rt}")"
  [[ "${parsed}" == OK* ]] || net_ok=false
  net_summary="${net_summary}${parsed#OK }; "
done
"${DOCKER}" network rm ga-bench-net >/dev/null 2>&1 || true
record network_iperf3_baseline "${net_ok}" "${net_summary}"

# --- 5. Sudden-stop / simulated macOS crash recovery (SIGKILL vesper-vmlauncher) ---------------------------------
"${DOCKER}" volume rm -f vesper-ga-crash-vol >/dev/null 2>&1 || true
expected_sha="$("${DOCKER}" run --rm -v vesper-ga-crash-vol:/data "${IMAGE}" sh -c '
  dd if=/dev/urandom of=/data/committed.bin bs=1M count=4 2>/dev/null
  sync
  sha256sum /data/committed.bin | awk "{print \$1}"
' 2>&1 | tr -d '\r\n')"
# Start an active writer container on the same volume, then SIGKILL vesper-vmlauncher!
"${DOCKER}" run -d --name ga-crash-writer -v vesper-ga-crash-vol:/data "${IMAGE}" sh -c '
  i=0; while :; do i=$((i+1)); echo "tick-$i" >> /data/live.log; sleep 0.2; done
' >/dev/null 2>&1
sleep 1
lpid="$(cat "${ROOT_DIR}/run/systemvm/vmlauncher.pid" 2>/dev/null || true)"
if [ -n "${lpid}" ] && kill -0 "${lpid}" 2>/dev/null; then
  kill -9 "${lpid}" 2>/dev/null || true
  for _ in $(seq 1 30); do kill -0 "${lpid}" 2>/dev/null || break; sleep 0.1; done
  # Bring System VM + Docker back cleanly (preserving run/systemvm/data.img)
  make -s docker-down >/dev/null 2>&1 || true
  rm -f "${ROOT_DIR}/run/systemvm/vmlauncher.pid" "${ROOT_DIR}/run/systemvm/vsock/bridge.sock" "${ROOT_DIR}/run/systemvm/vsock/3.sock"
  make -s systemvm-up-snapshot >/dev/null 2>&1
  make -s docker-up >/dev/null 2>&1
  for _ in $(seq 1 60); do "${DOCKER}" version >/dev/null 2>&1 && break; sleep 1; done
  data_st="$("${CTL}" control data status 2>&1 | tr '\n' ' ')"
  # Clean up exited crashed writer container before mounting volume in fresh container
  "${DOCKER}" rm -f ga-crash-writer >/dev/null 2>&1 || true
  actual_sha="$("${DOCKER}" run --rm -v vesper-ga-crash-vol:/data "${IMAGE}" sh -c 'sha256sum /data/committed.bin | awk "{print \$1}"' 2>&1 | tr -d '\r\n')"
  fresh_ok="$("${DOCKER}" run --rm "${IMAGE}" echo recovered-ok 2>&1 | tr -d '\r\n')"
  "${DOCKER}" volume rm -f vesper-ga-crash-vol >/dev/null 2>&1 || true
  if [ -n "${expected_sha}" ] && [ "${actual_sha}" = "${expected_sha}" ] && [ "${fresh_ok}" = "recovered-ok" ] && [[ "${data_st}" == *"DATA mounted"* ]]; then
    record sudden_stop_crash_recovery true "SIGKILL launcher pid=${lpid}; ${data_st}; volume sha256=${actual_sha:0:16}... intact; fresh vesper container OK"
  else
    record sudden_stop_crash_recovery false "expected=${expected_sha:0:16} actual=${actual_sha:0:16} fresh=${fresh_ok} data=${data_st}"
  fi
else
  record sudden_stop_crash_recovery false "could not locate running vmlauncher.pid (${lpid:-empty})"
fi

# --- Assemble baseline-stamped report ----------------------------------------------------------------------------
META="${ROOT_DIR}/run/systemvm/ga-verify-metadata.json"
CPU="$(sysctl -n machdep.cpu.brand_string 2>/dev/null | tr ' ' '-' | tr '[:upper:]' '[:lower:]' || uname -m)"
"${ROOT_DIR}/target/debug/baselinectl" --mode generate --backend backend-a --host-os macos --host-cpu "${CPU}" --metadata "${META}" >/dev/null 2>&1 || true
passed=true
for s in "${steps[@]}"; do case "$s" in *'"ok":false'*) passed=false ;; esac; done
python3 -I - "${REPORT}" "${META}" "${passed}" "$(IFS=,; echo "${steps[*]}")" <<'PY'
import datetime, json, sys
report_path, meta_path, passed_s, steps_json = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
try:
    meta = json.load(open(meta_path))
except Exception:
    meta = {}
doc = {
    "schema_version": 1,
    "generated_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "baseline_metadata": meta,
    "steps": json.loads(f"[{steps_json}]"),
    "passed": passed_s == "true",
}
with open(report_path, "w") as f:
    json.dump(doc, f, indent=2)
PY
echo "ga verify suite: passed=${passed} (report: ${REPORT})"
[ "${passed}" = true ]
