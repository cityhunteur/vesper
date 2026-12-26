#!/usr/bin/env bash
# M3.3 / TD-047: Mixed-lifecycle soak harness targeting the design-v0 release checklist bar:
#   "A 24-hour soak with 100 containers in mixed life cycles ends with zero unrecoverable daemon failures"
#
# Usage:
#   make systemvm-soak-suite                                    # full 24h (86400s) / >=100 containers
#   SOAK_DURATION_S=120 SOAK_CONTAINERS=25 make systemvm-soak-suite   # bounded smoke validation
#
# Exercises default `vesper` microVM containers across mixed lifecycles (short-lived, long-running, exec,
# pause/unpause, named volume persistence, published loopback port) while monitoring System VM daemon health
# (dockerd, containerd, vesper-agent) and leak-free teardown. Writes run/systemvm/soak-report.json.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT_DIR}"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
REPORT="${ROOT_DIR}/run/systemvm/soak-report.json"
IMAGE="${SOAK_IMAGE:-alpine:3.22}"
DURATION_S="${SOAK_DURATION_S:-86400}"
MIN_CONTAINERS="${SOAK_CONTAINERS:-100}"
LONG_SLOTS="${SOAK_LONG_SLOTS:-2}"
DOCKER="${DOCKER_BIN:-docker}"
export DOCKER_HOST="unix://${SOCKET}"

[ -S "${SOCKET}" ] || { echo "soak-suite: ${SOCKET} missing; run 'make systemvm-up && make docker-up'" >&2; exit 2; }
cargo build -q --bin systemvmctl --bin baselinectl || exit 2
CTL="${ROOT_DIR}/target/debug/systemvmctl"
mkdir -p "$(dirname "${REPORT}")"
"${DOCKER}" image inspect "${IMAGE}" >/dev/null 2>&1 || "${DOCKER}" pull -q "${IMAGE}" >/dev/null 2>&1 || exit 2

cleanup() {
  "${DOCKER}" ps -aq --filter label=vesper.soak=1 | xargs "${DOCKER}" rm -f >/dev/null 2>&1 || true
  "${DOCKER}" volume rm -f vesper-soak-vol >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

started_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
t_start="$(date +%s)"
total_containers=0
failures=0
daemon_failures=0
failure_details=()
long_ids=()

check_health() {
  local h
  h="$("${CTL}" control health 2>/dev/null || true)"
  case "${h}" in
    *'"docker_ok":true'*'"containerd_ok":true'*|*'"containerd_ok":true'*'"docker_ok":true'*) return 0 ;;
    *) daemon_failures=$((daemon_failures + 1)); failure_details+=("health_failed_at_$(date -u +%H:%M:%S)"); return 1 ;;
  esac
}

echo "soak-suite: target duration=${DURATION_S}s min_containers=${MIN_CONTAINERS} long_slots=${LONG_SLOTS} image=${IMAGE}"
check_health || { echo "soak-suite: System VM unhealthy at start" >&2; exit 1; }

# Seed long-running containers
for i in $(seq 1 "${LONG_SLOTS}"); do
  cid="$("${DOCKER}" run -d --label vesper.soak=1 --name "soak-long-${i}" "${IMAGE}" sleep 90000 2>&1)"
  if [ $? -eq 0 ] && [ -n "${cid}" ]; then
    long_ids+=("soak-long-${i}")
    total_containers=$((total_containers + 1))
  else
    failures=$((failures + 1))
    failure_details+=("long_start_${i}:${cid:0:80}")
  fi
done

round=0
while :; do
  now="$(date +%s)"
  elapsed=$((now - t_start))
  if [ "${elapsed}" -ge "${DURATION_S}" ] && [ "${total_containers}" -ge "${MIN_CONTAINERS}" ]; then
    break
  fi
  round=$((round + 1))
  mode=$((round % 4))

  case "${mode}" in
    0)
      # Short-lived exit-0 microVM
      out="$("${DOCKER}" run --rm --label vesper.soak=1 "${IMAGE}" echo "soak-${round}" 2>&1)"
      total_containers=$((total_containers + 1))
      if [ "${out}" != "soak-${round}" ]; then
        failures=$((failures + 1)); failure_details+=("r${round}_short:${out:0:80}")
      fi
      ;;
    1)
      # Named volume write & read cycle
      out="$("${DOCKER}" run --rm --label vesper.soak=1 -v vesper-soak-vol:/v "${IMAGE}" sh -c "echo r${round} > /v/n && cat /v/n" 2>&1)"
      total_containers=$((total_containers + 1))
      if [ "${out}" != "r${round}" ]; then
        failures=$((failures + 1)); failure_details+=("r${round}_vol:${out:0:80}")
      fi
      ;;
    2)
      # Interactive exec + pause/unpause on a long-running microVM, plus a short-lived non-zero exit check
      target="${long_ids[$((round % ${#long_ids[@]}))]}"
      ex="$("${DOCKER}" exec "${target}" echo "exec-${round}" 2>&1)"
      if [ "${ex}" != "exec-${round}" ] || ! "${DOCKER}" pause "${target}" >/dev/null 2>&1 || ! "${DOCKER}" unpause "${target}" >/dev/null 2>&1; then
        failures=$((failures + 1)); failure_details+=("r${round}_exec_pause:${ex:0:80}")
      fi
      "${DOCKER}" run --rm --label vesper.soak=1 "${IMAGE}" sh -c 'exit 7' >/dev/null 2>&1
      rc=$?
      total_containers=$((total_containers + 1))
      if [ "${rc}" -ne 7 ]; then
        failures=$((failures + 1)); failure_details+=("r${round}_exit7:got_${rc}")
      fi
      ;;
    3)
      # Rotate one long-running container (stop + rm + start fresh) to cover mixed lifecycles
      idx=$((round % ${#long_ids[@]}))
      name="${long_ids[${idx}]}"
      if ! "${DOCKER}" stop -t 5 "${name}" >/dev/null 2>&1 || ! "${DOCKER}" rm -f "${name}" >/dev/null 2>&1; then
        failures=$((failures + 1)); failure_details+=("r${round}_stop:${name}")
      fi
      cid="$("${DOCKER}" run -d --label vesper.soak=1 --name "${name}" "${IMAGE}" sleep 90000 2>&1)"
      total_containers=$((total_containers + 1))
      if [ $? -ne 0 ] || [ -z "${cid}" ]; then
        failures=$((failures + 1)); failure_details+=("r${round}_restart:${cid:0:80}")
      fi
      ;;
  esac

  if [ $((round % 5)) -eq 0 ]; then
    check_health || true
    echo "soak-suite: round=${round} elapsed=${elapsed}s/${DURATION_S}s containers=${total_containers}/${MIN_CONTAINERS} failures=${failures} daemon_failures=${daemon_failures}"
  fi
done

cleanup
check_health || true
leftovers="$("${DOCKER}" ps -aq --filter label=vesper.soak=1 | wc -l | tr -d ' ')"
t_end="$(date +%s)"
wall_s=$((t_end - t_start))
passed=true
[ "${failures}" -eq 0 ] && [ "${daemon_failures}" -eq 0 ] && [ "${leftovers}" -eq 0 ] && [ "${total_containers}" -ge "${MIN_CONTAINERS}" ] || passed=false

META="${ROOT_DIR}/run/systemvm/soak-metadata.json"
CPU="$(sysctl -n machdep.cpu.brand_string 2>/dev/null | tr ' ' '-' | tr '[:upper:]' '[:lower:]' || uname -m)"
"${ROOT_DIR}/target/debug/baselinectl" --mode generate --backend backend-a --host-os macos --host-cpu "${CPU}" --metadata "${META}" >/dev/null 2>&1 || true

python3 -I - "${REPORT}" "${META}" "${started_utc}" "${wall_s}" "${DURATION_S}" "${total_containers}" "${MIN_CONTAINERS}" "${failures}" "${daemon_failures}" "${leftovers}" "${passed}" "${failure_details[*]:-}" <<'PY'
import datetime, json, sys
(report_path, meta_path, started, wall_s, target_s, total_c, min_c,
 fails, dfails, leftovers, passed_s, fdet) = sys.argv[1:13]
try:
    meta = json.load(open(meta_path))
except Exception:
    meta = {}
doc = {
    "schema_version": 1,
    "started_at": started,
    "finished_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "wall_seconds": int(wall_s),
    "target_duration_seconds": int(target_s),
    "containers_completed": int(total_c),
    "target_containers": int(min_c),
    "container_failures": int(fails),
    "daemon_failures": int(dfails),
    "leftover_containers": int(leftovers),
    "failure_details": fdet.split() if fdet else [],
    "baseline_metadata": meta,
    "passed": passed_s == "true",
}
with open(report_path, "w") as f:
    json.dump(doc, f, indent=2)
PY
echo "soak-suite: passed=${passed} wall=${wall_s}s containers=${total_containers} failures=${failures} daemon_failures=${daemon_failures} leftovers=${leftovers} (report: ${REPORT})"
[ "${passed}" = true ]
