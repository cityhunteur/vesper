#!/usr/bin/env bash
# Remove what builder-up.sh made: the buildx builder (only when it is the one that names the container) and the
# container. The cache volume is kept; VESPER_BUILDER_PRUNE=1 removes it too.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
NAME="${VESPER_BUILDER_CONTAINER:-vesper-buildkit}"
BUILDER="${VESPER_BUILDER:-vesper}"
VOLUME="${VESPER_BUILDER_VOLUME:-vesper-buildkit-state}"
export DOCKER_HOST="unix://${SOCKET}"
# The builder's record is on the Mac, so it is read without the daemon (BUILDX_CONFIG, or ~/.docker/buildx).
record="${BUILDX_CONFIG:-${DOCKER_CONFIG:-${HOME}/.docker}/buildx}/instances/${BUILDER}"
if [ -f "${record}" ] && grep -q "\"Endpoint\":\"docker-container://${NAME}\"" "${record}"; then
  docker buildx rm -f "${BUILDER}" >/dev/null 2>&1 </dev/null || echo "builder-down: cannot remove the buildx builder ${BUILDER}" >&2
fi
# Only a container that builder-up.sh made (its label) is removed, and the volume only with it or when no container has
# the name (council SEC-03).
rc=0
if [ -S "${SOCKET}" ]; then
  mark="$(docker inspect -f '{{index .Config.Labels "io.vesper.builder"}}' "${NAME}" 2>/dev/null </dev/null)"; found=$?
  if [ "${found}" -eq 0 ] && [ "${mark}" != 1 ]; then
    echo "builder-down: the container ${NAME} is not a builder of builder-up.sh; it is left alone" >&2; rc=1
  else
    if [ "${found}" -eq 0 ]; then docker rm -f "${NAME}" >/dev/null 2>&1 </dev/null || { echo "builder-down: cannot remove ${NAME}" >&2; rc=1; }; fi
    if [ "${VESPER_BUILDER_PRUNE:-0}" = 1 ] && docker volume inspect "${VOLUME}" >/dev/null 2>&1 </dev/null; then
      docker volume rm "${VOLUME}" >/dev/null 2>&1 </dev/null || { echo "builder-down: cannot remove the volume ${VOLUME}" >&2; rc=1; }
    fi
  fi
else
  echo "builder-down: ${SOCKET} missing; only the buildx builder was looked at" >&2
fi
[ "${rc}" -eq 0 ] && echo "builder-down: removed"
exit "${rc}"
