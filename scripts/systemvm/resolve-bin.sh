#!/usr/bin/env bash
# Resolve installed Vesper binaries (`systemvmctl`, `vesper-proxy`) for scripts that run
# either inside a source checkout or from a standalone install prefix (including Homebrew
# `pkgshare` at `<prefix>/share/vesper`). Callers must set `ROOT_DIR` before sourcing.

vesper_systemvmctl() {
  if [ -n "${VESPER_SYSTEMVMCTL:-}" ] && [ -x "${VESPER_SYSTEMVMCTL}" ]; then
    "${VESPER_SYSTEMVMCTL}" "$@"
  elif [ -x "${ROOT_DIR}/../bin/systemvmctl" ]; then
    "${ROOT_DIR}/../bin/systemvmctl" "$@"
  elif [ -x "${ROOT_DIR}/../../bin/systemvmctl" ]; then
    "${ROOT_DIR}/../../bin/systemvmctl" "$@"
  elif [ -f "${ROOT_DIR}/Cargo.toml" ]; then
    (cd "${ROOT_DIR}" && cargo run -q --bin systemvmctl -- "$@")
  elif command -v systemvmctl >/dev/null 2>&1; then
    systemvmctl "$@"
  else
    echo "vesper: systemvmctl not found; install Vesper or set VESPER_SYSTEMVMCTL" >&2
    return 2
  fi
}

vesper_proxy_path() {
  if [ -n "${VESPER_PROXY:-}" ] && [ -x "${VESPER_PROXY}" ]; then
    printf '%s\n' "${VESPER_PROXY}"
  elif [ -x "${ROOT_DIR}/../bin/vesper-proxy" ]; then
    printf '%s\n' "${ROOT_DIR}/../bin/vesper-proxy"
  elif [ -x "${ROOT_DIR}/../../bin/vesper-proxy" ]; then
    printf '%s\n' "${ROOT_DIR}/../../bin/vesper-proxy"
  elif [ -f "${ROOT_DIR}/Cargo.toml" ]; then
    (cd "${ROOT_DIR}" && cargo build -q --bin vesper-proxy >&2)
    # Hardened runtime, ad hoc (ADR 0012); the proxy applies its own seatbelt profile at start.
    bash "${ROOT_DIR}/scripts/macos/sign.sh" debug vesper-proxy >/dev/null
    printf '%s\n' "${ROOT_DIR}/target/debug/vesper-proxy"
  elif command -v vesper-proxy >/dev/null 2>&1; then
    command -v vesper-proxy
  else
    echo "vesper: vesper-proxy not found; install Vesper or set VESPER_PROXY" >&2
    return 2
  fi
}
