#!/usr/bin/env bash
# M2.3 / TD-046 / TD-121: Build, sign, optionally notarise, and archive a macOS arm64 Vesper release bundle.
#
# Usage:
#   scripts/release/build-release.sh <version-tag> [--out-dir DIR]
#
# Environment:
#   SIGNING_IDENTITY   Code-signing identity. Defaults to "-" (ad-hoc, hardened runtime).
#                      For notarised GA releases, pass "Developer ID Application: <Name> (<TEAMID>)".
#   NOTARY_PROFILE     Keychain profile name for `xcrun notarytool submit --wait`.
#                      Required when SIGNING_IDENTITY is a Developer ID; skipped for ad-hoc "-".
#
# Output under <out-dir> (default dist/<version-tag>):
#   vesper-<version-tag>-darwin-arm64.tar.gz
#   vesper-<version-tag>-darwin-arm64.tar.gz.sha256
#   release-manifest.json
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT_DIR}"

if [ $# -lt 1 ]; then
  echo "Usage: $0 <version-tag> [--out-dir DIR]" >&2
  exit 2
fi

VERSION="$1"
shift
OUT_DIR="${ROOT_DIR}/dist/${VERSION}"
while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    *) echo "build-release: unknown argument: $1" >&2; exit 2 ;;
  esac
done

SIGNING_IDENTITY="${SIGNING_IDENTITY:--}"
NOTARY_PROFILE="${NOTARY_PROFILE:-}"

echo "build-release: version=${VERSION} signing_identity=${SIGNING_IDENTITY} notary_profile=${NOTARY_PROFILE:-<none>}"

# 1. Validate entitlements before building anything
bash scripts/ci/validate-entitlements.sh

# 2. Build Rust release binaries, Swift launcher, and Linux arm64 Go shim/guest tools
cargo build --release --bins
swift build -c release --package-path launcher
bash scripts/systemvm/build-shim.sh

STAGE="${OUT_DIR}/stage/vesper-${VERSION}-darwin-arm64"
rm -rf "${STAGE}"
mkdir -p "${STAGE}/bin" "${STAGE}/libexec" "${STAGE}/share/vesper/docs" "${STAGE}/share/vesper/build" "${STAGE}/share/vesper/systemvm" "${STAGE}/share/vesper/third_party"

cp target/release/vesper "${STAGE}/bin/vesper"
cp target/release/vesperd "${STAGE}/bin/vesperd"
cp target/release/vesper-proxy "${STAGE}/bin/vesper-proxy"
cp target/release/systemvmctl "${STAGE}/bin/systemvmctl"
cp launcher/.build/release/vesper-vmlauncher "${STAGE}/libexec/vesper-vmlauncher"

cp -R scripts packaging "${STAGE}/share/vesper/"
cp -R docs/specs "${STAGE}/share/vesper/docs/"
cp -R build/shim "${STAGE}/share/vesper/build/"
cp -R systemvm/overlay "${STAGE}/share/vesper/systemvm/"
cp -R third_party/unfs3 "${STAGE}/share/vesper/third_party/"

# 3. Sign all host binaries with hardened runtime and exact minimal entitlements (ADR 0012)
sign_bin() {
  local bin_path="$1" ent="$2"
  local args=(--force --sign "${SIGNING_IDENTITY}" --options runtime)
  [ "${SIGNING_IDENTITY}" != "-" ] && args+=(--timestamp)
  [ -n "${ent}" ] && args+=(--entitlements "${ent}")
  /usr/bin/codesign "${args[@]}" "${bin_path}"
  /usr/bin/codesign --verify --strict "${bin_path}"
}

sign_bin "${STAGE}/bin/vesper" ""
sign_bin "${STAGE}/bin/systemvmctl" ""
sign_bin "${STAGE}/bin/vesperd" "${ROOT_DIR}/packaging/macos/vesperd.entitlements"
sign_bin "${STAGE}/bin/vesper-proxy" "${ROOT_DIR}/packaging/macos/vesper-proxy.entitlements"
sign_bin "${STAGE}/libexec/vesper-vmlauncher" "${ROOT_DIR}/packaging/macos/vesper-vmlauncher.entitlements"

# 4. Optional Apple notarisation when signed with a Developer ID Application certificate
NOTARIZED=false
if [ "${SIGNING_IDENTITY}" != "-" ]; then
  if [ -z "${NOTARY_PROFILE}" ]; then
    echo "build-release: SIGNING_IDENTITY set without NOTARY_PROFILE; skipping notarytool" >&2
  else
    NOTARY_ZIP="${OUT_DIR}/vesper-${VERSION}-notary.zip"
    rm -f "${NOTARY_ZIP}"
    /usr/bin/ditto -c -k --keepParent "${STAGE}" "${NOTARY_ZIP}"
    /usr/bin/xcrun notarytool submit "${NOTARY_ZIP}" --keychain-profile "${NOTARY_PROFILE}" --wait
    rm -f "${NOTARY_ZIP}"
    NOTARIZED=true
  fi
fi

# 5. Deterministic release tarball + SHA-256 checksum + manifest
TARBALL="${OUT_DIR}/vesper-${VERSION}-darwin-arm64.tar.gz"
rm -f "${TARBALL}" "${TARBALL}.sha256"
COPYFILE_DISABLE=1 tar -czf "${TARBALL}" -C "${OUT_DIR}/stage" "vesper-${VERSION}-darwin-arm64"
rm -rf "${OUT_DIR}/stage"
SHA256="$(shasum -a 256 "${TARBALL}" | awk '{print $1}')"
printf '%s  %s\n' "${SHA256}" "$(basename "${TARBALL}")" > "${TARBALL}.sha256"

COMMIT="$(git rev-parse HEAD)"
SIGNED_MODE="ad-hoc"
[ "${SIGNING_IDENTITY}" != "-" ] && SIGNED_MODE="developer-id"

python3 -I - "${OUT_DIR}/release-manifest.json" "${VERSION}" "${COMMIT}" "${SIGNED_MODE}" "${NOTARIZED}" "$(basename "${TARBALL}")" "${SHA256}" <<'PY'
import datetime, json, sys
out, ver, sha, smode, not_s, tb, tb_sha = sys.argv[1:8]
doc = {
    "schema_version": 1,
    "version": ver,
    "git_sha": sha,
    "built_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "arch": "darwin-arm64",
    "signing_mode": smode,
    "notarized": not_s == "true",
    "tarball": tb,
    "sha256": tb_sha,
}
with open(out, "w") as f:
    json.dump(doc, f, indent=2)
PY

echo "build-release: wrote ${TARBALL}"
echo "build-release: sha256=${SHA256} signing_mode=${SIGNED_MODE} notarized=${NOTARIZED}"
