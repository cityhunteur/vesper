#!/usr/bin/env bash
# The builder suite (TD-107, D-121): `docker build` with BuildKit through a buildkitd in a vesper microVM.
# Needs `make systemvm-up docker-up`, outbound network (image pulls) and the docker buildx and compose plugins. The
# suite has a builder, a container, a cache volume and a buildx configuration of its own (run/systemvm/builder-suite),
# so it does not touch the user's builder or ~/.docker. Steps:
#   1. dockerd's own BuildKit stays refused (ADR 0010)
#   2. builder-up: the builder is a running vesper microVM, and buildx lists it
#   3. a current Dockerfile builds with no flag (--platform=$BUILDPLATFORM, a cache mount, a heredoc, a secret) and
#      the image is in dockerd's store
#   4. a build step ran in the builder's guest, not on the System VM (the kernel's boot id)
#   5. `docker compose up --build` builds and starts a service, with the builder chosen by `buildx use` alone
#   6. the build cache survives the builder's removal (it is the named volume, a drive)
#   7. builder-down leaves no microVM and no buildx builder
# Writes run/systemvm/builder-report.json.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT_DIR}"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
REPORT="${ROOT_DIR}/run/systemvm/builder-report.json"
WORK="${ROOT_DIR}/run/systemvm/builder-suite"
BASE="${BUILDER_SUITE_IMAGE:-alpine:3.22}"
TAG="vesper-builder-suite"
export DOCKER_HOST="unix://${SOCKET}"
export BUILDX_CONFIG="${WORK}/buildx"
export VESPER_BUILDER=vesper-suite VESPER_BUILDER_CONTAINER=vesper-buildkit-suite VESPER_BUILDER_VOLUME=vesper-buildkit-suite-state
# Leave VESPER_BUILDER_MEMORY unset unless caller pins it so builder-up.sh auto-sizing is exercised (TD-112).
unset BUILDX_BUILDER DOCKER_BUILDKIT
[ -S "${SOCKET}" ] || { echo "builder-suite: ${SOCKET} missing; run 'make docker-up'" >&2; exit 2; }
docker buildx version >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 || { echo "builder-suite: the docker buildx and compose plugins are required" >&2; exit 2; }
cargo build -q --bin systemvmctl || exit 2
CTL="${ROOT_DIR}/target/debug/systemvmctl"
steps=()
record() { local d; d="$(printf '%s' "$3" | tr '\n\r' '  ' | cut -c1-600 | sed 's/\\/\\\\/g; s/"/\\"/g')"; steps+=("{\"name\":\"$1\",\"ok\":$2,\"detail\":\"${d}\"}"); if [ "$2" = true ]; then echo "ok   $1"; else echo "FAIL $1: ${d:0:400}"; fi; }
last() { grep -v '^ *$' | tail -"${1:-3}" | tr '\n' ' '; }
down() { VESPER_BUILDER_PRUNE="${1:-0}" bash scripts/systemvm/builder-down.sh >/dev/null 2>&1; }
cleanup() {
  docker compose -p vesper-builder-suite down -t 2 --rmi local >/dev/null 2>&1 </dev/null
  docker image rm -f "${TAG}:1" "${TAG}:2" >/dev/null 2>&1; down 1
}
trap cleanup EXIT
# What an interrupted run left is removed with its own files, before they are made again (council COR-05).
cleanup
rm -rf "${WORK:?}/ctx" "${WORK:?}/buildx"; mkdir -p "${WORK}/ctx" "${BUILDX_CONFIG}"
cat > "${WORK}/ctx/Dockerfile" <<DOCKERFILE
# syntax=docker/dockerfile:1
FROM --platform=\$BUILDPLATFORM ${BASE} AS build
RUN <<SCRIPT
set -e
echo heredoc-ok > /heredoc.txt
SCRIPT
RUN --mount=type=secret,id=token cat /run/secrets/token > /token.txt 2>/dev/null || echo no-secret > /token.txt
ARG STAMP=0
RUN --mount=type=cache,target=/cache echo "\$STAMP" >> /cache/stamps && cp /cache/stamps /stamps
RUN cat /proc/sys/kernel/random/boot_id > /boot_id
FROM ${BASE}
COPY --from=build /stamps /token.txt /boot_id /heredoc.txt /out/
COPY file.txt /out/
CMD ["sh", "-c", "cat /out/file.txt /out/heredoc.txt /out/token.txt; while true; do sleep 60; done"]
DOCKERFILE
echo context-ok > "${WORK}/ctx/file.txt"; echo secret-ok > "${WORK}/token"
printf 'services:\n  app:\n    build: .\n    image: %s:2\n    runtime: vesper-runc\n' "${TAG}" > "${WORK}/ctx/compose.yaml"

# --- 1. dockerd's own BuildKit stays refused ----------------------------------------------------------------------
out="$(docker buildx build --builder default -t "${TAG}:1" "${WORK}/ctx" 2>&1 </dev/null)"; rc=$?
case "${rc}|${out}" in 0"|"*) record dockerd_buildkit_refused false "the build with dockerd's BuildKit passed" ;;
  *"vesper-authz"*) record dockerd_buildkit_refused true "$(printf '%s' "${out}" | grep -o 'vesper-authz.*' | head -1)" ;;
  *) record dockerd_buildkit_refused false "rc=${rc} $(printf '%s' "${out}" | last)" ;; esac

# --- 2. The builder is a vesper microVM ----------------------------------------------------------------------------
out="$(bash scripts/systemvm/builder-up.sh 2>&1 </dev/null)"; rc=$?
id="$(docker inspect -f '{{.Id}}' "${VESPER_BUILDER_CONTAINER}" 2>/dev/null)"
rt="$(docker inspect -f '{{.HostConfig.Runtime}}' "${VESPER_BUILDER_CONTAINER}" 2>/dev/null)"
st="$("${CTL}" control microvm status "${id:-none}" 2>&1 | head -1)"
ls="$(docker buildx ls 2>/dev/null </dev/null | grep -c "docker-container://${VESPER_BUILDER_CONTAINER}.*running")"
case "${rc}|${rt}|${st}|${ls}" in "0|vesper|RUNNING "*"|1") record builder_is_a_microvm true "${st}; ${out}" ;;
  *) record builder_is_a_microvm false "rc=${rc} runtime=${rt} microVM: ${st}; buildx lists it: ${ls}; ${out}" ;; esac

# --- 2b. builder-up.sh --status reports running builder and auto-sized memory --------------------------------------
st_out="$(bash scripts/systemvm/builder-up.sh --status 2>&1 </dev/null)"; st_rc=$?
case "${st_rc}|${st_out}" in "0|builder=${VESPER_BUILDER} container=${VESPER_BUILDER_CONTAINER} running=true "*) record builder_status_reports_running true "${st_out}" ;;
  *) record builder_status_reports_running false "rc=${st_rc} ${st_out}" ;; esac

# --- 3. A current Dockerfile builds with no flag, and the image is in dockerd's store ------------------------------
# When DOCKER_HOST is set in the environment, plain `docker build` needs BUILDX_BUILDER (docker compose build and
# docker buildx build follow `docker buildx use --default`).
export BUILDX_BUILDER="${VESPER_BUILDER}"
out="$(docker build --secret "id=token,src=${WORK}/token" -t "${TAG}:1" "${WORK}/ctx" 2>&1 </dev/null)"; rc=$?
got="$(docker run --rm --runtime vesper-runc "${TAG}:1" sh -c 'cat /out/file.txt /out/heredoc.txt /out/token.txt' 2>&1 </dev/null | tr '\n' ' ')"
case "${rc}|${got}" in "0|context-ok heredoc-ok secret-ok ") record current_dockerfile_builds true "docker build: rc=0; the image prints: ${got}" ;;
  *) record current_dockerfile_builds false "rc=${rc} $(printf '%s' "${out}" | last 4); the image prints: ${got}" ;; esac

# --- 4. The build step ran in the builder's guest ------------------------------------------------------------------
step="$(docker run --rm --runtime vesper-runc "${TAG}:1" cat /out/boot_id 2>&1 </dev/null)"
guest="$(docker exec "${VESPER_BUILDER_CONTAINER}" cat /proc/sys/kernel/random/boot_id 2>&1 </dev/null)"
sysvm="$(docker run --rm --runtime vesper-runc "${BASE}" cat /proc/sys/kernel/random/boot_id 2>&1 </dev/null)"
if [ -n "${step}" ] && [ "${step}" = "${guest}" ] && [ "${step}" != "${sysvm}" ]; then record build_step_in_the_guest true "boot id of the step and of the builder's guest: ${step}; of the System VM: ${sysvm}"
else record build_step_in_the_guest false "boot id of the step: ${step}; of the builder's guest: ${guest}; of the System VM: ${sysvm}"; fi

# --- 5. docker compose builds and starts a service -----------------------------------------------------------------
out="$(env -u BUILDX_BUILDER docker compose -p vesper-builder-suite -f "${WORK}/ctx/compose.yaml" up -d --build 2>&1 </dev/null)"; rc=$?
got=""; for _ in $(seq 1 20); do got="$(docker compose -p vesper-builder-suite -f "${WORK}/ctx/compose.yaml" logs --no-log-prefix app 2>/dev/null </dev/null | tr '\n' ' ')"; [ -n "${got}" ] && break; sleep 0.5; done
case "${rc}|${got}" in "0|context-ok heredoc-ok "*) record compose_builds_and_starts true "the service prints: ${got}" ;;
  *) record compose_builds_and_starts false "rc=${rc} $(printf '%s' "${out}" | last 4); the service prints: ${got}" ;; esac
docker compose -p vesper-builder-suite -f "${WORK}/ctx/compose.yaml" down -t 2 --rmi local >/dev/null 2>&1 </dev/null

# --- 6. The cache survives the builder's removal -------------------------------------------------------------------
down 0; up2="$(bash scripts/systemvm/builder-up.sh 2>&1 </dev/null)"; rc2=$?
out="$(docker build --progress plain --build-arg STAMP=1 --secret "id=token,src=${WORK}/token" -t "${TAG}:1" "${WORK}/ctx" 2>&1 </dev/null)"; rc=$?
stamps="$(docker run --rm --runtime vesper-runc "${TAG}:1" cat /out/stamps 2>&1 </dev/null | tr '\n' ' ')"
cached="$(printf '%s\n' "${out}" | grep -c 'CACHED')"
# The cache mount keeps the first build's line, and the steps that did not change are not run again.
if [ "${rc2}" = 0 ] && [ "${rc}" = 0 ] && [ "${stamps}" = "0 1 " ] && [ "${cached}" -ge 1 ]; then record cache_survives_the_builder true "cache mount: ${stamps}; cached steps: ${cached}"
else record cache_survives_the_builder false "builder-up rc=${rc2} ${up2}; build rc=${rc}; cache mount: ${stamps}; cached steps: ${cached}; $(printf '%s' "${out}" | last 3)"; fi

# --- 7. builder-down leaves no microVM and no builder --------------------------------------------------------------
id="$(docker inspect -f '{{.Id}}' "${VESPER_BUILDER_CONTAINER}" 2>/dev/null)"
down 1
st="$("${CTL}" control microvm status "${id:-none}" 2>&1 | head -1)"
ls="$(docker buildx ls 2>/dev/null </dev/null | grep -c "${VESPER_BUILDER}")"
vol="$(docker volume ls -q 2>/dev/null </dev/null | grep -c "^${VESPER_BUILDER_VOLUME}$")"
case "${st}|${ls}|${vol}" in "ABSENT "*"|0|0") record builder_down_leaves_nothing true "${st}; buildx builders: ${ls}; volumes: ${vol}" ;;
  *) record builder_down_leaves_nothing false "${st}; buildx builders: ${ls}; volumes: ${vol}" ;; esac

passed=true; for s in "${steps[@]}"; do case "$s" in *'"ok":false'*) passed=false ;; esac; done
printf '{"suite":"builder","git_sha":"%s","steps":[%s],"passed":%s}\n' "$(git rev-parse HEAD)" "$(IFS=,; echo "${steps[*]}")" "${passed}" > "${REPORT}"
echo "builder-suite: passed=${passed} (report: ${REPORT})"
[ "${passed}" = true ]
