#!/usr/bin/env bash
# M3.1 (CE-0001, CE-0003, D-023, D-024): Run the upstream Firecracker v1.16.0 integration suite
# on a disposable GCP c4a-highmem-96-metal (Linux aarch64 KVM) host, retrieve evidence, compare
# against Backend A, and delete the host.
#
# Usage:
#   scripts/linux-ref/run-gcp-ref.sh --check          # read-only Step A: quota, image, machine type
#   scripts/linux-ref/run-gcp-ref.sh --dry-run        # print exact create/run/delete commands without spending
#   scripts/linux-ref/run-gcp-ref.sh --execute        # execute Steps C-G (requires CPUS_ALL_REGIONS >= 96)
#
# Environment:
#   GCP_PROJECT   default pg-lab-1
#   GCP_SA        default vesper-parity@pg-lab-1.iam.gserviceaccount.com
#   GCP_ZONE      default europe-west4-a
#   GCP_REGION    default europe-west4
#   GCLOUD_BIN    default gcloud (auto-resolves CLOUDSDK_PYTHON=/usr/bin/python3 if needed)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT}"

PROJECT="${GCP_PROJECT:-pg-lab-1}"
SA="${GCP_SA:-vesper-parity@${PROJECT}.iam.gserviceaccount.com}"
ZONE="${GCP_ZONE:-europe-west4-a}"
REGION="${GCP_REGION:-europe-west4}"
MACHINE="c4a-highmem-96-metal"
# Pin pre-6.12.117 Debian 13 (Linux 6.12 LTS with IDPF) so unmodified Firecracker v1.16.0 tests
# (which create ownerless TAPs via `ip tuntap add` for jailer uid 1234) are not blocked by the
# CVE-2026-99281 `tun_not_capable()` change backported in Linux >= 6.12.117.
IMAGE_NAME="${GCP_IMAGE:-debian-13-trixie-arm64-v20261027}"
IMAGE_PROJECT="${GCP_IMAGE_PROJECT:-debian-cloud}"
MODE="${1:---check}"

export CLOUDSDK_PYTHON="${CLOUDSDK_PYTHON:-/usr/bin/python3}"
GCLOUD="${GCLOUD_BIN:-$(command -v gcloud || echo /Volumes/Workspace/tools/google-cloud-sdk/bin/gcloud)}"
[ -x "${GCLOUD}" ] || { echo "run-gcp-ref: gcloud not found" >&2; exit 2; }

g() { "${GCLOUD}" --quiet --project="${PROJECT}" --impersonate-service-account="${SA}" "$@"; }

check_prereqs() {
  echo "=== Step A: Read-only GCP checks (${PROJECT}, ${ZONE}, ${SA}) ==="
  g compute machine-types describe "${MACHINE}" --zone="${ZONE}" --format='value(name,guestCpus,memoryMb)'
  local cpus_limit
  cpus_limit="$(g compute project-info describe --format='json(quotas)' | /usr/bin/python3 -c '
import json, sys
for q in json.load(sys.stdin).get("quotas", []):
    if q.get("metric") == "CPUS_ALL_REGIONS":
        print(int(q.get("limit", 0)))
        break
')"
  local img
  img="$(g compute images describe "${IMAGE_NAME}" --project="${IMAGE_PROJECT}" --format='value(name)')"
  echo "CPUS_ALL_REGIONS limit: ${cpus_limit:-unknown} (required: 96)"
  echo "Pinned IDPF arm64 image: ${img:-unknown}"
  echo "Estimated cost (4h max-run-duration): ~\$24.50 ex-VAT (~\$29.50 inc 20% VAT) at ~\$5.94/h"
  if [ "${cpus_limit:-0}" -lt 96 ]; then
    echo "BLOCKED: CPUS_ALL_REGIONS=${cpus_limit:-0} < 96."
    echo "Increase quota at: https://console.cloud.google.com/iam-admin/quotas?project=${PROJECT}&metric=compute.googleapis.com%2Fcpus_all_regions"
    return 1
  fi
  echo "READY: quota sufficient for ${MACHINE}."
}

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
INSTANCE="vesper-ref-$(echo "${STAMP}" | tr '[:upper:]' '[:lower:]')"
OUT_DIR="${ROOT}/run/GH-166/linux-ref-${STAMP}"

case "${MODE}" in
  --check)
    check_prereqs
    ;;
  --dry-run)
    check_prereqs || true
    echo ""
    echo "=== Dry-run plan for instance ${INSTANCE} ==="
    cat <<EOF
1. Create bounded host (auto-deletes after 4h, no service account, no scopes):
   ${GCLOUD} --project=${PROJECT} --impersonate-service-account=${SA} compute instances create ${INSTANCE} \\
     --zone=${ZONE} --machine-type=${MACHINE} --maintenance-policy=TERMINATE \\
     --provisioning-model=STANDARD --max-run-duration=4h --instance-termination-action=DELETE \\
     --no-restart-on-failure --no-service-account --no-scopes \\
     --create-disk=boot=yes,auto-delete=yes,type=hyperdisk-balanced,size=250GB,image=${IMAGE_NAME},image-project=${IMAGE_PROJECT}
2. Verify scheduling.maxRunDuration & autoDelete=true via instances describe.
3. SCP scripts/linux-ref/remote-run.sh + docs/specs/upstream-suite-artifacts.sha256 and run under timeout 3h.
4. Retrieve evidence tarball to ${OUT_DIR}/.
5. Delete ${INSTANCE} and verify 0 leftover instances/disks/addresses.
6. Run python3 scripts/linux-ref/compare-linux-ref.py against Backend A results.
EOF
    ;;
  --execute)
    check_prereqs || exit 2
    mkdir -p "${OUT_DIR}"
    cleanup_vm() {
      echo "=== Step G: Deleting ${INSTANCE} ==="
      g compute instances delete "${INSTANCE}" --zone="${ZONE}" --delete-disks=all || true
      echo "Remaining instances:"
      g compute instances list || true
      echo "Remaining disks matching ${INSTANCE}:"
      g compute disks list --filter="name~${INSTANCE}" || true
    }
    trap cleanup_vm EXIT

    echo "=== Step C: Creating ${INSTANCE} (${MACHINE} in ${ZONE}) with ephemeral SSH key ==="
    SSH_KEY="${OUT_DIR}/id_ed25519"
    rm -f "${SSH_KEY}" "${SSH_KEY}.pub" "${OUT_DIR}/ssh-keys.txt"
    ssh-keygen -q -t ed25519 -N "" -C "vesper-ref" -f "${SSH_KEY}"
    printf 'vesper:%s\n' "$(cat "${SSH_KEY}.pub")" > "${OUT_DIR}/ssh-keys.txt"

    g compute instances create "${INSTANCE}" \
      --zone="${ZONE}" \
      --machine-type="${MACHINE}" \
      --maintenance-policy=TERMINATE \
      --provisioning-model=STANDARD \
      --max-run-duration=4h \
      --instance-termination-action=DELETE \
      --no-restart-on-failure \
      --no-service-account \
      --no-scopes \
      --metadata="block-project-ssh-keys=TRUE" \
      --metadata-from-file="ssh-keys=${OUT_DIR}/ssh-keys.txt" \
      --create-disk="boot=yes,auto-delete=yes,type=hyperdisk-balanced,size=250GB,image=${IMAGE_NAME},image-project=${IMAGE_PROJECT}"

    # Verify deadline & auto-delete immediately (delete at once if missing)
    g compute instances describe "${INSTANCE}" --zone="${ZONE}" --format='yaml(scheduling,disks)' | tee "${OUT_DIR}/instance-describe.yaml"
    grep -q "maxRunDuration" "${OUT_DIR}/instance-describe.yaml" || { echo "FATAL: maxRunDuration missing; aborting"; exit 2; }
    grep -q "autoDelete: true" "${OUT_DIR}/instance-describe.yaml" || { echo "FATAL: autoDelete missing; aborting"; exit 2; }

    EXT_IP="$(g compute instances describe "${INSTANCE}" --zone="${ZONE}" --format='get(networkInterfaces[0].accessConfigs[0].natIP)')"
    [ -n "${EXT_IP}" ] || { echo "FATAL: no external IP on ${INSTANCE}"; exit 2; }
    SSH_OPTS=(-i "${SSH_KEY}" -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=10)

    echo "=== Waiting for SSH on ${INSTANCE} (${EXT_IP}) ==="
    SSH_OK=0
    for _ in $(seq 1 60); do
      if ssh "${SSH_OPTS[@]}" "vesper@${EXT_IP}" "echo SSH_READY" >/dev/null 2>&1; then
        SSH_OK=1
        break
      fi
      sleep 5
    done
    [ "${SSH_OK}" -eq 1 ] || { echo "FATAL: SSH never became ready on ${EXT_IP}"; exit 2; }

    echo "=== Uploading remote runner, collect.py & pinned manifest ==="
    scp "${SSH_OPTS[@]}" \
      "${ROOT}/scripts/linux-ref/remote-run.sh" \
      "${ROOT}/scripts/systemvm/upstream-suite/collect.py" \
      "${ROOT}/docs/specs/upstream-suite-artifacts.sha256" \
      "${ROOT}/docs/specs/design-v0.baselines.lock.yaml" \
      "vesper@${EXT_IP}:/tmp/"

    echo "=== Running Steps D-F on ${INSTANCE} (outer timeout 3h) ==="
    set +e
    ssh "${SSH_OPTS[@]}" "vesper@${EXT_IP}" "sudo bash /tmp/remote-run.sh" | tee "${OUT_DIR}/remote-console.log"
    REMOTE_RC=${PIPESTATUS[0]}
    set -e

    echo "=== Retrieving evidence to ${OUT_DIR} (remote_rc=${REMOTE_RC}) ==="
    scp "${SSH_OPTS[@]}" "vesper@${EXT_IP}:/tmp/linux-ref-evidence.tar.gz" "${OUT_DIR}/linux-ref-evidence.tar.gz" || true
    rm -f "${SSH_KEY}" "${SSH_KEY}.pub" "${OUT_DIR}/ssh-keys.txt"
    [ -f "${OUT_DIR}/linux-ref-evidence.tar.gz" ] && tar -xzf "${OUT_DIR}/linux-ref-evidence.tar.gz" -C "${OUT_DIR}"
    [ "${REMOTE_RC}" -eq 0 ] || { echo "FATAL: remote-run.sh exited ${REMOTE_RC}"; exit "${REMOTE_RC}"; }
    echo "Evidence extracted to ${OUT_DIR}"

    BA_RESULTS="${ROOT}/run/GH-172/20261117T110730Z/results.json"
    [ -f "${BA_RESULTS}" ] || BA_RESULTS="${ROOT}/run/GH-166/results/combined-classified.tsv"
    if [ -f "${OUT_DIR}/results.json" ] && [ -f "${BA_RESULTS}" ]; then
      python3 "${ROOT}/scripts/linux-ref/compare-linux-ref.py" \
        --linux "${OUT_DIR}/results.json" \
        --backend-a "${BA_RESULTS}" \
        --out "${OUT_DIR}/comparison.json" \
        --markdown-out "${OUT_DIR}/comparison.md"
    fi
    ;;
  *)
    echo "Usage: $0 [--check|--dry-run|--execute]" >&2
    exit 2
    ;;
esac
