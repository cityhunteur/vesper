#!/usr/bin/env bash
# Run an untrusted command (or self-test) inside a disposable, hardened `vesper` microVM container.
# Defaults: --rm, --init, --cap-drop ALL, no-new-privileges, tmpfs /tmp, unprivileged
# user 65534:65534, --network none, 512m memory, 1 vCPU. (`--read-only` is refused by
# vesper-authz under ADR 0011; the per-container drive is destroyed on exit.)
set -euo pipefail

IMAGE="alpine:3.22"
MEMORY="512m"
CPUS="1"
USER_SPEC="65534:65534"
ALLOW_NET=0
WORKSPACE=""
SCRATCH=""
DRY_RUN=0
SELF_TEST=0

usage() {
  cat <<'EOF'
Usage: vesper-sandbox.sh [OPTIONS] [-- COMMAND...]

Options:
  --image IMG        Container image (default: alpine:3.22)
  --memory LIMIT     Memory limit (default: 512m)
  --cpus N           CPU limit (default: 1)
  --user UID:GID     User inside the container (default: 65534:65534)
  --workspace DIR    Bind-mount DIR read-only at /workspace (sets -w /workspace)
  --scratch DIR      Bind-mount DIR read-write at /scratch
  --allow-net        Allow outbound container networking (default: --network none)
  --dry-run          Print the docker run command and exit 0 without executing it
  --self-test        Verify sandbox hardening inside a live vesper microVM
  -h, --help         Show this help text
EOF
}

CMD_ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --image) IMAGE="$2"; shift 2 ;;
    --memory) MEMORY="$2"; shift 2 ;;
    --cpus) CPUS="$2"; shift 2 ;;
    --user) USER_SPEC="$2"; shift 2 ;;
    --workspace) WORKSPACE="$2"; shift 2 ;;
    --scratch) SCRATCH="$2"; shift 2 ;;
    --allow-net) ALLOW_NET=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    --self-test) SELF_TEST=1; shift ;;
    -h|--help) usage; exit 0 ;;
    --) shift; CMD_ARGS=("$@"); break ;;
    *) echo "vesper-sandbox: unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

DOCKER_ARGS=(
  run --rm --init
  --memory "${MEMORY}"
  --cpus "${CPUS}"
  --cap-drop ALL
  --security-opt no-new-privileges
  --tmpfs /tmp:rw,nosuid,nodev,size=128m
  --user "${USER_SPEC}"
)

if [ "${ALLOW_NET}" -eq 0 ]; then
  DOCKER_ARGS+=(--network none)
fi
if [ -n "${WORKSPACE}" ]; then
  DOCKER_ARGS+=(-v "${WORKSPACE}:/workspace:ro" -w /workspace)
fi
if [ -n "${SCRATCH}" ]; then
  DOCKER_ARGS+=(-v "${SCRATCH}:/scratch:rw")
fi

DOCKER_ARGS+=("${IMAGE}")

if [ "${SELF_TEST}" -eq 1 ]; then
  EXPECT_NO_NET="${ALLOW_NET}"
  EXPECT_WS=0
  [ -n "${WORKSPACE}" ] && EXPECT_WS=1
  PROBE='
set -eu
capeff="$(awk "/^CapEff:/ {print \$2}" /proc/self/status)"
[ "${capeff}" = "0000000000000000" ] || { echo "FAIL CapEff=${capeff}"; exit 1; }
nnp="$(awk "/^NoNewPrivs:/ {print \$2}" /proc/self/status)"
[ "${nnp}" = "1" ] || { echo "FAIL NoNewPrivs=${nnp}"; exit 1; }
if touch /root-probe 2>/dev/null; then echo "FAIL root directory writable"; exit 1; fi
echo ok > /tmp/scratch-ok
test -f /tmp/scratch-ok
if [ "$1" = "0" ]; then
  if awk "NR>1 && \$2==\"00000000\" {found=1} END {exit !found}" /proc/net/route; then
    echo "FAIL default route present under --network none"
    exit 1
  fi
fi
if [ "$2" = "1" ]; then
  ls /workspace >/dev/null
  if touch /workspace/.ro-probe 2>/dev/null; then echo "FAIL workspace writable"; exit 1; fi
fi
echo "vesper-sandbox: self-test passed"
'
  DOCKER_ARGS+=(/bin/sh -c "${PROBE}" -- "${EXPECT_NO_NET}" "${EXPECT_WS}")
elif [ "${#CMD_ARGS[@]}" -gt 0 ]; then
  DOCKER_ARGS+=("${CMD_ARGS[@]}")
else
  echo "vesper-sandbox: pass --self-test or -- COMMAND..." >&2
  exit 2
fi

if [ "${DRY_RUN}" -eq 1 ]; then
  printf 'docker'
  for arg in "${DOCKER_ARGS[@]}"; do
    printf ' %q' "${arg}"
  done
  printf '\n'
  exit 0
fi

exec docker "${DOCKER_ARGS[@]}"
