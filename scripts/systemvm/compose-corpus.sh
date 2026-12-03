#!/usr/bin/env bash
# The Compose corpus (D-119, the roadmap reassessment's test 3): real open-source Compose stacks, each at a pinned
# commit, run unchanged with `vesper` as dockerd's default runtime. A stack passes when `docker compose up -d --build`
# succeeds as its repository ships it, its probe URL answers with a listed HTTP code, and no microVM of it is left
# after `down`. A stack that fails is run again to say why:
#   legacy   the same stack with DOCKER_BUILDKIT=0, when the first attempt failed and the stack builds an image
#   runc     the same stack with every service on vesper-runc, when a failure was not in the build
# The report gives, for each stack, the failing stage (build, up, probe, leak), a class (refused: the authorisation
# plugin's own message; build; up; probe; leak) and the outcome of each attempt. The System VM is restarted with the
# corpus directory shared, CORPUS_CPUS and CORPUS_MEMORY_MIB, and `vesper.default-runtime=vesper`; the launch config
# is restored and the System VM restarted on every exit. CORPUS_BOOTED=1 uses the running System VM as it is.
#   usage: compose-corpus.sh [NAME...]     (no name: every stack of fixtures/compose-corpus.txt)
# Needs outbound network (git and image pulls), docker compose, and a few GiB on the data disk. Writes
# run/systemvm/compose-corpus-report.json and one log for each attempt in run/systemvm/compose-corpus/.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT_DIR}"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
REPORT="${ROOT_DIR}/run/systemvm/compose-corpus-report.json"
LOGS="${ROOT_DIR}/run/systemvm/compose-corpus"
MANIFEST="${CORPUS_MANIFEST:-${ROOT_DIR}/scripts/systemvm/fixtures/compose-corpus.txt}"
WORK="${ROOT_DIR}/run/compose-corpus"
CFG="${ROOT_DIR}/build/systemvm/launch-config.json"
SAVED="${ROOT_DIR}/build/systemvm/launch-config.corpus-saved.json"
UP_S="${CORPUS_UP_S:-1200}"
WAIT_S="${CORPUS_WAIT_S:-300}"
IMAGE="${CORPUS_IMAGE:-alpine:3.22}"
RUNS="${CORPUS_RUNS:-10}"
export DOCKER_HOST="unix://${SOCKET}"
mkdir -p "${LOGS}" "${WORK}"
cargo build -q --bin systemvmctl || exit 2
CTL="${ROOT_DIR}/target/debug/systemvmctl"
command -v git >/dev/null && docker compose version >/dev/null 2>&1 || { echo "compose-corpus: git and docker compose are required" >&2; exit 2; }

restart() { bash scripts/systemvm/docker-down.sh >/dev/null 2>&1; bash scripts/systemvm/down.sh >/dev/null 2>&1
  bash scripts/systemvm/up.sh >/dev/null 2>&1 && bash scripts/systemvm/docker-up.sh >/dev/null 2>&1; }
restore() {
  trap - EXIT INT TERM
  [ -f "${SAVED}" ] || return 0
  cp "${SAVED}" "${CFG}" && rm -f "${SAVED}"
  restart || echo "compose-corpus: the restart with the restored launch config failed; run 'make systemvm-up docker-up'" >&2
}
if [ "${CORPUS_BOOTED:-0}" != 1 ]; then
  [ -f "${CFG}" ] || { echo "compose-corpus: ${CFG} missing; run 'make systemvm-up' first" >&2; exit 2; }
  if [ -f "${SAVED}" ]; then cp "${SAVED}" "${CFG}" && rm -f "${SAVED}"; fi
  cp "${CFG}" "${SAVED}"
  trap restore EXIT
  trap 'exit 130' INT TERM
  VESPER_SHARES="${WORK}" VESPER_SYSTEMVM_CPUS="${CORPUS_CPUS:-4}" VESPER_SYSTEMVM_MEMORY_MIB="${CORPUS_MEMORY_MIB:-8192}" \
    bash scripts/systemvm/generate-launch-config.sh >/dev/null 2>&1 || { echo "compose-corpus: cannot write the launch config" >&2; exit 2; }
  python3 -I -c 'import json, sys
c = json.load(open(sys.argv[1]))
words = [w for w in c.get("kernel_cmdline", "").split() if not w.startswith("vesper.default-runtime=")]
c["kernel_cmdline"] = " ".join(words + ["vesper.default-runtime=vesper"])
json.dump(c, open(sys.argv[1], "w"), indent=2)' "${CFG}"
  restart || { echo "compose-corpus: the System VM did not start with vesper as the default" >&2; exit 2; }
fi
dr="$(docker info --format '{{.DefaultRuntime}} {{.NCPU}} {{.MemTotal}}' 2>&1)"
case "${dr}" in "vesper "*) ;; *) echo "compose-corpus: dockerd's default runtime is not vesper: ${dr}" >&2; exit 2 ;; esac

# limit SECONDS COMMAND...: the command, ended after SECONDS (macOS has no timeout(1)).
limit() { perl -e 'my $s = shift; my $p = fork; if (!$p) { setpgrp(0, 0); exec @ARGV; exit 127 }
  $SIG{ALRM} = sub { kill "TERM", -$p; sleep 2; kill "KILL", -$p; exit 124 }; alarm $s; waitpid $p, 0; exit($? >> 8)' "$@"; }
now_ms() { python3 -I -c 'import time; print(int(time.time() * 1000))'; }
one_line() { tr '\n\t\r' '   ' | sed 's/  */ /g' | cut -c1-"${1:-400}"; }

# checkout REPOSITORY COMMIT -> the clean tree's path. One clone for each repository, reset before each stack.
checkout() {
  local dir="${WORK}/$(basename "$1" .git)"
  if [ ! -d "${dir}/.git" ]; then git init -q "${dir}" && git -C "${dir}" remote add origin "$1" || return 1; fi
  git -C "${dir}" cat-file -e "$2^{commit}" 2>/dev/null || git -C "${dir}" fetch -q --depth 1 origin "$2" </dev/null || return 1
  git -C "${dir}" checkout -q -f "$2" && git -C "${dir}" clean -fdxq && echo "${dir}"
}
base_file() { local f; for f in compose.yaml compose.yml docker-compose.yaml docker-compose.yml; do [ -f "$1/$f" ] && { echo "$f"; return; }; done; }

# attempt NAME DIR FILE URL CODES MODE -> sets A_OK A_STAGE A_CLASS A_DETAIL A_MS A_LEAK
attempt() {
  local name=$1 dir=$2 file=$3 url=$4 codes=$5 mode=$6 log="${LOGS}/$1.$6.log" args=() rc code="" t0 ids id st states
  A_OK=false; A_STAGE=up; A_CLASS=up; A_DETAIL=""; A_LEAK=0
  [ -n "${file}" ] || file="$(base_file "${dir}")"
  args=(-p "corpus-${name}" --project-directory "${dir}" -f "${dir}/${file}")
  if [ "${mode}" = runc ]; then
    { echo "services:"; docker compose "${args[@]}" config --services 2>/dev/null | while read -r s; do [ -n "$s" ] && printf '  %s:\n    runtime: vesper-runc\n' "$s"; done; } > "${LOGS}/${name}.runc.yml"
    args+=(-f "${LOGS}/${name}.runc.yml")
  fi
  local bk=(); [ "${mode}" = unchanged ] || [ "${A_BUILDER:-}" = buildkit ] || bk=(DOCKER_BUILDKIT=0)
  [ "${mode}" = legacy ] && bk=(DOCKER_BUILDKIT=0)
  t0="$(now_ms)"
  limit "${UP_S}" env ${bk[@]+"${bk[@]}"} docker compose "${args[@]}" up -d --build --quiet-pull > "${log}" 2>&1 </dev/null; rc=$?
  if [ ${rc} -ne 0 ]; then
    if grep -q 'authorization denied by plugin vesper-authz' "${log}"; then A_CLASS=refused; A_DETAIL="$(grep -o 'vesper-authz: vesper: .*' "${log}" | head -1 | one_line 300)"
    else A_DETAIL="rc=${rc} $(grep -v '^ *$' "${log}" | tail -4 | one_line 400)"; fi
    if grep -qE 'Created|Creating|Starting|Started' "${log}"; then A_STAGE=up; else A_STAGE=build; [ "${A_CLASS}" = refused ] || A_CLASS=build; fi
    [ ${rc} -eq 124 ] && A_DETAIL="no result in ${UP_S} s; ${A_DETAIL}"
  else
    A_STAGE=probe; A_CLASS=probe
    local end=$(( $(date +%s) + WAIT_S ))
    while [ "$(date +%s)" -lt "${end}" ]; do
      code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "${url}" 2>/dev/null)"
      case ",${codes}," in *",${code},"*) A_OK=true; break ;; esac
      sleep 2
    done
    states="$(docker compose "${args[@]}" ps -a --format '{{.Service}}={{.State}}' 2>/dev/null | sort | one_line 300)"
    if [ "${A_OK}" = true ]; then A_STAGE=ok; A_CLASS=ok; A_DETAIL="${url} -> ${code}; ${states}"
    else A_DETAIL="${url} -> ${code:-none} in ${WAIT_S} s (wanted ${codes}); ${states}"
      docker compose "${args[@]}" logs --tail 15 >> "${log}" 2>&1; fi
  fi
  A_MS=$(( $(now_ms) - t0 ))
  ids="$(docker compose "${args[@]}" ps -aq --no-trunc 2>/dev/null)"
  limit 180 docker compose "${args[@]}" down -v --remove-orphans --rmi local -t 5 >> "${log}" 2>&1 </dev/null
  for id in ${ids}; do
    st="$("${CTL}" control microvm status "${id}" 2>/dev/null | head -1)"
    case "${st}" in RUNNING*) A_LEAK=$(( A_LEAK + 1 )); echo "LEAK ${st}" >> "${log}" ;; esac
  done
  if [ "${A_LEAK}" -gt 0 ]; then A_OK=false; A_STAGE=leak; A_CLASS=leak; A_DETAIL="${A_LEAK} microVM(s) still run after down; ${A_DETAIL}"; fi
}

RESULTS="${LOGS}/results.tsv"; : > "${RESULTS}"
want=" $* "
while IFS='|' read -r name repo commit sub file url codes; do
  case "${name}" in ''|'#'*) continue ;; esac
  [ $# -eq 0 ] || case "${want}" in *" ${name} "*) ;; *) continue ;; esac
  tree="$(checkout "${repo}" "${commit}")" || { printf '%s\t%s\t%s\tfalse\tclone\tclone\tcannot fetch %s\t0\tnone\tnone\n' "${name}" "${repo}" "${commit}" "${commit}" >> "${RESULTS}"; echo "FAIL ${name}: cannot fetch ${repo} ${commit}"; continue; }
  dir="${tree}/${sub}"; builds=false
  docker compose --project-directory "${dir}" ${file:+-f "${dir}/${file}"} config 2>/dev/null | grep -qE '^ +build:' && builds=true
  A_BUILDER=buildkit; attempt "${name}" "${dir}" "${file}" "${url}" "${codes}" unchanged
  ok=${A_OK}; stage=${A_STAGE}; class=${A_CLASS}; detail=${A_DETAIL}; ms=${A_MS}; legacy=none; runc=none
  if [ "${ok}" != true ] && [ "${builds}" = true ] && [ "${stage}" = build ]; then
    tree="$(checkout "${repo}" "${commit}")"; A_BUILDER=legacy; attempt "${name}" "${dir}" "${file}" "${url}" "${codes}" legacy
    legacy="${A_STAGE}: ${A_DETAIL}"
  fi
  if [ "${ok}" != true ] && [ "${A_STAGE}" != build ] && [ "${A_STAGE}" != ok ]; then
    tree="$(checkout "${repo}" "${commit}")"; attempt "${name}" "${dir}" "${file}" "${url}" "${codes}" runc
    runc="${A_STAGE}: ${A_DETAIL}"
  fi
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "${name}" "${repo}" "${commit}" "${ok}" "${stage}" "${class}" "${detail}" "${ms}" "${legacy}" "${runc}" >> "${RESULTS}"
  if [ "${ok}" = true ]; then echo "ok   ${name}: ${detail:0:160} (${ms} ms)"; else echo "FAIL ${name}: ${stage}/${class}: ${detail:0:220}"; [ "${legacy}" = none ] || echo "       legacy builder -> ${legacy:0:200}"; [ "${runc}" = none ] || echo "       vesper-runc -> ${runc:0:200}"; fi
done < "${MANIFEST}"

# `docker run --rm IMAGE true` after the corpus: the start time a user of the default runtime sees.
times=()
if docker image inspect "${IMAGE}" >/dev/null 2>&1 || docker pull -q "${IMAGE}" >/dev/null 2>&1; then
  docker run --rm "${IMAGE}" true >/dev/null 2>&1
  for _ in $(seq 1 "${RUNS}"); do t0="$(now_ms)"; docker run --rm "${IMAGE}" true >/dev/null 2>&1 && times+=("$(( $(now_ms) - t0 ))"); done
fi

python3 -I - "${RESULTS}" "${REPORT}" "${dr}" "$(git rev-parse HEAD)" ${times[@]+"${times[@]}"} <<'PY'
import json, math, sys, time
rows, report, dr, sha, times = sys.argv[1], sys.argv[2], sys.argv[3].split(), sys.argv[4], sorted(int(x) for x in sys.argv[5:])
stacks = []
for line in open(rows):
    f = line.rstrip("\n").split("\t")
    stacks.append({"name": f[0], "repository": f[1], "commit": f[2], "ok": f[3] == "true", "stage": f[4], "class": f[5],
                   "detail": f[6], "ms": int(f[7]), "legacy_builder": None if f[8] == "none" else f[8],
                   "vesper_runc": None if f[9] == "none" else f[9]})
passed = sum(s["ok"] for s in stacks)
classes = {}
for s in stacks:
    if not s["ok"]:
        classes[s["class"]] = classes.get(s["class"], 0) + 1
pct = lambda p: times[max(0, math.ceil(p / 100 * len(times)) - 1)] if times else None
out = {"suite": "compose-corpus", "timestamp": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "git_sha": sha,
       "default_runtime": dr[0], "systemvm_cpus": int(dr[1]), "systemvm_memory_bytes": int(dr[2]),
       "stacks": stacks, "passed_stacks": passed, "total_stacks": len(stacks), "failure_classes": classes,
       "run_true_ms": {"runs": len(times), "p50": pct(50), "p95": pct(95)},
       "passed": bool(stacks) and passed == len(stacks)}
json.dump(out, open(report, "w"), indent=2)
print(f"compose-corpus: {passed} of {len(stacks)} stacks run unchanged; failures by class: {classes or 'none'}; "
      f"docker run --rm true p50 {pct(50)} ms, p95 {pct(95)} ms (report: {report})")
PY
