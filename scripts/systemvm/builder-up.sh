#!/usr/bin/env bash
# BuildKit for `docker build` and `docker compose build` (TD-107, D-121). dockerd's own BuildKit is refused
# (ADR 0010), so builds go to a `buildkitd` that runs rootless in a `vesper` container, a microVM of its own: a build
# step is a process of that guest and never of the System VM. The Docker CLI reaches it through `docker exec`
# (buildx's `remote` driver with a `docker-container://` endpoint), so no socket is added on the Mac or in the System
# VM, and a built image is loaded into dockerd's store through the API (`default-load`).
#   1. the container VESPER_BUILDER_CONTAINER (vesper-buildkit), its build cache in the named volume
#      VESPER_BUILDER_VOLUME (vesper-buildkit-state), a drive of the microVM (D-120);
#   2. the buildx builder VESPER_BUILDER (vesper) in the user's buildx configuration, made the current builder for
#      this DOCKER_HOST only (buildx keys the choice by endpoint; VESPER_BUILDER_USE=0 leaves the choice alone).
#      `docker compose build` and `docker buildx build` follow that choice. Plain `docker build` does not: the Docker
#      CLI gives it the builder of the Docker context unless BUILDX_BUILDER is set, so export BUILDX_BUILDER=vesper
#      beside DOCKER_HOST.
# VESPER_BUILDER_MEMORY and VESPER_BUILDER_CPUS size the microVM; when unset, builder-up.sh auto-sizes to fit
# the running System VM (768m on a 2 GiB System VM, 1536m on 4 GiB, 2g on 6 GiB+; TD-112). Run again at any time:
# it starts a stopped builder and keeps a running one. `builder-up.sh --status` prints the builder's current state.
# `make docker-builder-down` removes the builder and the container and keeps the cache volume.
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
NAME="${VESPER_BUILDER_CONTAINER:-vesper-buildkit}"
BUILDER="${VESPER_BUILDER:-vesper}"
# Pinned by digest: the image runs as the build service of every build.
IMAGE="${VESPER_BUILDER_IMAGE:-moby/buildkit:v0.26.3-rootless@sha256:d2d84019c976ee62863bb5eb0c98c796a324cfbecb220d692119184382def15e}"
VOLUME="${VESPER_BUILDER_VOLUME:-vesper-buildkit-state}"
export DOCKER_HOST="unix://${SOCKET}"
fail() { echo "builder-up: $*" >&2; exit 1; }
[ -S "${SOCKET}" ] || { echo "builder-up: ${SOCKET} missing; run 'make docker-up'" >&2; exit 2; }
docker buildx version >/dev/null 2>&1 || { echo "builder-up: the docker buildx plugin is required" >&2; exit 2; }

if [ "${1:-}" = "--status" ]; then
  running="$(docker inspect -f '{{.State.Running}}' "${NAME}" 2>/dev/null </dev/null | tr -d '\r\n' || true)"
  [ -n "${running}" ] || running=absent
  mem_b="$(docker inspect -f '{{.HostConfig.Memory}}' "${NAME}" 2>/dev/null </dev/null | tr -d '\r\n' || true)"
  case "${mem_b}" in ''|*[!0-9]*) mem_b=0 ;; esac
  mem_m=$(( mem_b / 1048576 ))
  bx="$(docker buildx inspect "${BUILDER}" 2>/dev/null </dev/null | awk '$1 == "Status:" {print $2; exit}' || true)"
  [ -n "${bx}" ] || bx=absent
  echo "builder=${BUILDER} container=${NAME} running=${running} memory_mib=${mem_m} buildx=${bx} volume=${VOLUME}"
  [ "${running}" = true ] && exit 0 || exit 1
fi

# Auto-size memory and CPUs to fit the System VM when the caller did not pin them (TD-112).
read -r sys_bytes sys_cpus < <(docker info --format '{{.MemTotal}} {{.NCPU}}' 2>/dev/null </dev/null || echo "0 0")
sys_mib=$(( ${sys_bytes:-0} / 1048576 ))
if [ -n "${VESPER_BUILDER_MEMORY:-}" ]; then
  MEMORY="${VESPER_BUILDER_MEMORY}"
elif [ "${sys_mib}" -gt 0 ] && [ "${sys_mib}" -lt 3072 ]; then
  MEMORY="768m"
elif [ "${sys_mib}" -gt 0 ] && [ "${sys_mib}" -lt 6144 ]; then
  MEMORY="1536m"
else
  MEMORY="2g"
fi
if [ -n "${VESPER_BUILDER_CPUS:-}" ]; then
  CPUS="${VESPER_BUILDER_CPUS}"
elif [ "${sys_cpus:-0}" -ge 1 ] && [ "${sys_cpus:-0}" -lt 2 ]; then
  CPUS="1"
else
  CPUS="2"
fi

# The label marks the container as this script's: builder-down.sh removes no container without it (council SEC-03).
LABEL="io.vesper.builder"
state="$(docker inspect -f "{{.State.Running}} {{.HostConfig.Runtime}} {{.Config.Image}} {{index .Config.Labels \"${LABEL}\"}}" "${NAME}" 2>/dev/null || true)"
case "${state}" in
  "true vesper ${IMAGE} 1") ;;
  "false vesper ${IMAGE} 1") docker start "${NAME}" >/dev/null </dev/null || fail "cannot start ${NAME}" ;;
  "")
    # Rootless BuildKit needs the two security options, and --oci-worker-no-process-sandbox because the container
    # may not mount a new /proc: a build step can then signal buildkitd, which is inside the same microVM.
    docker run -d --name "${NAME}" --runtime vesper --label "${LABEL}=1" --memory "${MEMORY}" --cpus "${CPUS}" \
      --security-opt seccomp=unconfined --security-opt apparmor=unconfined \
      -v "${VOLUME}:/home/user/.local/share/buildkit" \
      "${IMAGE}" --oci-worker-no-process-sandbox >/dev/null </dev/null \
      || fail "cannot start ${NAME} (image ${IMAGE}, memory ${MEMORY}, cpus ${CPUS}, System VM ${sys_mib} MiB / ${sys_cpus} CPUs; lower VESPER_BUILDER_MEMORY or raise VESPER_SYSTEMVM_MEMORY_MIB)" ;;
  *" 1") fail "the builder ${NAME} exists with other settings (${state}); run 'make docker-builder-down' first" ;;
  *) fail "a container ${NAME} exists and is not a builder of this script (${state}); remove it or set VESPER_BUILDER_CONTAINER" ;;
esac
ok=""
for _ in $(seq 1 60); do
  if docker exec "${NAME}" buildctl debug workers >/dev/null 2>&1 </dev/null; then ok=1; break; fi
  [ "$(docker inspect -f '{{.State.Running}}' "${NAME}" 2>/dev/null)" = true ] || break
  sleep 0.5
done
[ -n "${ok}" ] || { docker logs --tail 5 "${NAME}" >&2 2>&1 || true; fail "buildkitd in ${NAME} did not answer"; }

endpoint="docker-container://${NAME}"
have="$(docker buildx inspect "${BUILDER}" 2>/dev/null </dev/null | awk '$1 == "Driver:" || $1 == "Endpoint:" {printf "%s ", $2}' || true)"
case "${have}" in
  "remote ${endpoint} ") ;;
  "") docker buildx create --name "${BUILDER}" --driver remote --driver-opt default-load=true "${endpoint}" >/dev/null </dev/null \
        || fail "cannot create the buildx builder ${BUILDER}" ;;
  *) fail "a buildx builder ${BUILDER} exists and is not this one (${have}); remove it or set VESPER_BUILDER" ;;
esac
if [ "${VESPER_BUILDER_USE:-1}" = 1 ]; then
  docker buildx use --default "${BUILDER}" </dev/null || docker buildx use "${BUILDER}" </dev/null || fail "cannot select the builder ${BUILDER}"
fi
echo "builder-up: buildkitd in the vesper container ${NAME} (memory ${MEMORY}, cpus ${CPUS}); buildx builder ${BUILDER}; for plain docker build with DOCKER_HOST set: export BUILDX_BUILDER=${BUILDER}"
