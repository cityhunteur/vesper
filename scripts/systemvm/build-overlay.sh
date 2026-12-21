#!/usr/bin/env bash
# Build the overlay archive and the derived initramfs named by the image lock's
# overlay section, from systemvm/overlay and the verified package cache, then
# re-verify the image so build/systemvm/image-manifest.json records the result.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=scripts/systemvm/resolve-bin.sh
source "${ROOT_DIR}/scripts/systemvm/resolve-bin.sh"
LOCK_PATH="${1:-${ROOT_DIR}/docs/specs/systemvm-image.lock.yaml}"
IMAGE_DIR="${ROOT_DIR}/build/systemvm"
APKS_DIR="${IMAGE_DIR}/cache/apks"

cd "${ROOT_DIR}"
eval "$(vesper_systemvmctl lock-env --lock "${LOCK_PATH}")"

if [ -z "${VESPER_IMAGE_OVERLAY_FILE}" ]; then
  echo "build-overlay: the image lock has no overlay section; nothing to build"
  exit 0
fi
[ -f "${IMAGE_DIR}/${VESPER_IMAGE_INITRD_FILE}" ] || { echo "build-overlay: ${IMAGE_DIR}/${VESPER_IMAGE_INITRD_FILE} missing; run 'make systemvm-fetch' first" >&2; exit 2; }

PACKAGES_LOCK="${ROOT_DIR}/${VESPER_IMAGE_OVERLAY_PACKAGES_LOCK}"
ARCHIVES_DIR="${IMAGE_DIR}/cache/archives"
vesper_systemvmctl verify-packages --lock "${PACKAGES_LOCK}" --dir "${APKS_DIR}" --archives-dir "${ARCHIVES_DIR}" >/dev/null

APK_ARGS=()
while IFS=$'\t' read -r file url sha; do
  APK_ARGS+=(--apk "${APKS_DIR}/${file}")
done < <(vesper_systemvmctl package-list --lock "${PACKAGES_LOCK}")
while IFS=$'\t' read -r name url sha member file msha guest mode; do
  APK_ARGS+=(--file "${ARCHIVES_DIR}/${name}/${file}:${guest}:${mode}")
done < <(vesper_systemvmctl archive-list --lock "${PACKAGES_LOCK}")
# The containerd shim v2 runtime (Go, static linux/arm64) goes where the OpenRC containerd PATH finds it (GH #22).
if [ -f "${ROOT_DIR}/shim/go.mod" ] && [ "${VESPER_SKIP_SHIM_BUILD:-0}" != 1 ]; then
  bash "${ROOT_DIR}/scripts/systemvm/build-shim.sh" >/dev/null
else
  for bin in containerd-shim-vesper-v2 vesper-console vesper-authz vesper-runc vesper-unfs vesper-udp-relay vesper-stream-relay vesper-docker-ro vesper-dns vesper-warm; do
    if [ ! -f "${ROOT_DIR}/build/shim/${bin}" ]; then
      echo "build-overlay: missing prebuilt guest binary ${ROOT_DIR}/build/shim/${bin}" >&2
      exit 2
    fi
  done
fi
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/containerd-shim-vesper-v2:/usr/bin/containerd-shim-vesper-v2:0755")
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-console:/usr/bin/vesper-console:0755")
# dockerd's authorisation plugin (ADR 0010); etc/init.d/vesper-authz runs it.
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-authz:/usr/bin/vesper-authz:0755")
# dockerd's default runtime in a normal boot: runc, then the share-ownership refresh after create (TD-062).
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-runc:/usr/bin/vesper-runc:0755")
# The share server's sandbox and probe (ADR 0009, GH #160 M3); vesper-microvm launch --unfs-* runs it.
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-unfs:/usr/bin/vesper-unfs:0755")
# The guest side of UDP published ports (TD-037, D-077); vesper-port-relay-conn runs it for a `UDP <port>` preface.
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-udp-relay:/usr/bin/vesper-udp-relay:0755")
# The guest side of the Docker relay and TCP published ports (TD-093): passes both half-closes, so a server that
# closes first is seen as closed on the Mac.
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-stream-relay:/usr/bin/vesper-stream-relay:0755")
# The read-only view of Docker's API for containers (D-127); etc/init.d/vesper-docker-ro runs it.
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-docker-ro:/usr/bin/vesper-docker-ro:0755")
# The DNS forwarder for containers (TD-039, D-117); etc/init.d/vesper-dns runs it.
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-dns:/usr/bin/vesper-dns:0755")
# The chroot-confined Firecracker snapshot create/restore helper (TD-100).
APK_ARGS+=(--file "${ROOT_DIR}/build/shim/vesper-warm:/usr/bin/vesper-warm:0755")
# The patched unfsd it runs (D-044; built by scripts/systemvm/build-unfs3.sh, which CI repeats on arm64). Checked
# against its pinned digest here, so the overlay never ships a binary that differs from the reviewed one.
(cd "${ROOT_DIR}/third_party/unfs3" && shasum -a 256 -c unfsd-aarch64.sha256 >/dev/null) \
  || { echo "build-overlay: third_party/unfs3/unfsd-aarch64 does not match its pinned digest" >&2; exit 1; }
APK_ARGS+=(--file "${ROOT_DIR}/third_party/unfs3/unfsd-aarch64:/usr/libexec/vesper/unfsd:0755")
# The baseline lock rides along so guest-built artifacts can embed the pinned revisions (GH #19 provenance).
APK_ARGS+=(--file "${ROOT_DIR}/docs/specs/design-v0.baselines.lock.yaml:/var/lib/vesper/baselines.lock.yaml:0644")

python3 -I "${ROOT_DIR}/scripts/systemvm/build-initramfs.py" \
  --overlay-dir "${ROOT_DIR}/${VESPER_IMAGE_OVERLAY_DIR}" \
  "${APK_ARGS[@]}" \
  --base-initrd "${IMAGE_DIR}/${VESPER_IMAGE_INITRD_FILE}" \
  --apkovl-path "${VESPER_IMAGE_OVERLAY_APKOVL_PATH}" \
  --out-apkovl "${IMAGE_DIR}/localhost.apkovl.tar.gz" \
  --out-initrd "${IMAGE_DIR}/${VESPER_IMAGE_OVERLAY_FILE}"

vesper_systemvmctl verify-image --require-overlay --lock "${LOCK_PATH}" --dir "${IMAGE_DIR}" --out "${IMAGE_DIR}/image-manifest.json"
