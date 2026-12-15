"""Rust source control-flow and negative-control mutation verifier.

Connects verified pure Rust components (Kani, Verus, Anneal, Z3) to their
production callers in src/ with exact structural checks and targeted mutations
that must be rejected.
"""

from hashlib import sha256
from pathlib import Path
import re
import sys


def _extract_fn(text, sig_prefix):
    start = text.index(sig_prefix)
    brace = text.index("{", start)
    depth = 0
    for i in range(brace, len(text)):
        ch = text[i]
        if ch == "{":
            depth += 1
        elif ch == "}":
            depth -= 1
            if depth == 0:
                return text[start : i + 1]
    raise ValueError(f"unterminated function {sig_prefix}")


def _check_with_mutations(name, files, validator, mutations):
    sources = {p: Path(p).read_text() for p in files}
    if not validator(sources):
        raise ValueError(f"{name}: source failed structural invariant check")
    for path, old, new in mutations:
        text = sources[path]
        if text.count(old) != 1:
            raise ValueError(f"{name}: stale mutation in {path}: {old!r}")
        mutated = dict(sources)
        mutated[path] = text.replace(old, new, 1)
        if validator(mutated):
            raise ValueError(f"{name}: accepted mutation in {path}: {old!r}")
    hash_lines = [
        f"{p} {sha256(Path(p).read_bytes()).hexdigest()}"
        for p in sorted([*files, "verification/rust_checks.py"])
    ]
    digest = sha256("\n".join(hash_lines).encode()).hexdigest()
    return f"{name} rust call paths checked, {len(mutations)} mutations rejected, inputs {digest}"


def _valid_prt1(sources):
    ports = sources["src/ports.rs"]
    listen = sources["src/ports/listen.rs"]
    addr = sources["src/ports/address.rs"]
    udp = sources["src/ports/udp.rs"]

    plan_fn = _extract_fn(ports, "pub fn plan_binding(")
    if (
        'if b.proto != "tcp" && b.proto != "udp"' not in plan_fn
        or "address::plan(bind_ip, requested, b.host_port)" not in plan_fn
        or '"" | "0.0.0.0" | "::" => None,' not in plan_fn
    ):
        return False

    fb_fn = _extract_fn(listen, "pub fn bind_with_fallback<T>(")
    if (
        "pub const FIRST_OPEN_PORT: u16 = 1024;" not in listen
        or "err.kind() == std::io::ErrorKind::PermissionDenied" not in fb_fn
        or "&& addr.port() < FIRST_OPEN_PORT" not in fb_fn
        or "&& addr.ip().is_loopback()" not in fb_fn
    ):
        return False

    if (
        "ip.is_loopback().then(|| SocketAddr::new(ip, port))" not in addr
        or "peer.ip().to_canonical().is_loopback()" not in addr
    ):
        return False

    fwd_fn = _extract_fn(ports, "async fn forward_capped(")
    peer_idx = fwd_fn.find("if !is_loopback_peer(&peer)")
    drop_idx = fwd_fn.find("drop(client);", peer_idx) if peer_idx >= 0 else -1
    slot_idx = fwd_fn.find("try_acquire_owned()")
    dial_idx = fwd_fn.find("dial_gateway(")
    if not (0 < peer_idx < drop_idx < slot_idx < dial_idx):
        return False

    sess_fn = _extract_fn(udp, "pub async fn session(")
    u_peer = sess_fn.find("if !super::is_loopback_peer(&addr)")
    u_flow = sess_fn.find("f.id_for(addr")
    u_enc = sess_fn.find("encode(DATA,")
    if not (0 < u_peer < u_flow < u_enc):
        return False
    return True


def _valid_prt2(sources):
    udp = sources["src/ports/udp.rs"]
    rf = _extract_fn(udp, "pub async fn read_frame<R:")
    h_idx = rf.find("r.read_exact(&mut head)")
    u_idx = rf.find("codec::unpack(head)")
    alloc_idx = rf.find("let mut payload = vec![0u8; usize::from(len)];")
    p_idx = rf.find("r.read_exact(&mut payload)")
    ret_idx = rf.find("Ok((kind, flow, payload))")
    if not (0 < h_idx < u_idx < alloc_idx < p_idx < ret_idx):
        return False
    # Ensure nothing truncates, clears, or discards `payload` between read_exact and Ok.
    tail = rf[p_idx:].strip()
    expected_tail = (
        'r.read_exact(&mut payload)\n'
        '        .await\n'
        '        .map_err(|e| format!("frame payload: {e}"))?;\n'
        '    Ok((kind, flow, payload))\n'
        '}'
    )
    if tail != expected_tail:
        return False
    sess = _extract_fn(udp, "pub async fn session(")
    return all(
        tok in sess
        for tok in (
            "if wr.write_all(&frame).await.is_err()",
            "while let Ok((kind, id, payload)) = read_frame(&mut rd).await",
            "_ = &mut reader.0 => break,",
            "_ = &mut writer.0 => break,",
            "AbortOnDrop(tokio::spawn(",
        )
    )


def _valid_prt3(sources):
    ports = sources["src/ports.rs"]
    udp = sources["src/ports/udp.rs"]
    fwd = _extract_fn(ports, "async fn forward_capped(")
    if (
        "pub const MAX_CONNECTIONS_PER_PORT: usize = 64;" not in ports
        or "tokio::sync::Semaphore::new(cap)" not in fwd
        or "slots.clone().try_acquire_owned()" not in fwd
        or "let _slot = slot;" not in fwd
    ):
        return False
    id_for = _extract_fn(udp, "pub fn id_for(")
    sess = _extract_fn(udp, "pub async fn session(")
    return all(
        tok in udp
        for tok in (
            "pub const MAX_FLOWS: usize = 1024;",
            "const QUEUE: usize = 256;",
        )
    ) and all(
        tok in id_for
        for tok in (
            "if self.by_addr.len() >= cap",
            "self.by_addr.remove(&old);",
            "self.by_id.remove(&id);",
        )
    ) and all(
        tok in sess
        for tok in (
            "mpsc::channel::<Vec<u8>>(QUEUE)",
            "mpsc::channel::<Vec<u8>>(MAX_FLOWS)",
            "if n > MAX_PAYLOAD {",
            "if ctl.try_send(encode(CLOSE, old, &[])).is_err() {\n                        return;\n                    }",
            "if ctl.try_send(encode(CLOSE, id, &[])).is_err() {\n                        return;\n                    }",
            "if tx.try_send(encode(DATA, id, &buf[..n])).is_err()",
        )
    )


def _valid_vpd1(sources):
    api = sources["src/api.rs"]
    guards = sources["src/api/guards.rs"]
    errors = sources["src/api/errors.rs"]
    if "pub const BODY_LIMIT: usize = 2 * 1024 * 1024;" not in guards:
        return False
    err_fn = _extract_fn(errors, "pub(super) fn error_response(")
    if (
        "baseline_firecracker_revision: firecracker_revision.to_string()," not in err_fn
        or "let body = ErrorEnvelope {" not in err_fn
    ):
        return False
    # Every error_response(...) call in src/api.rs must pass `&state.firecracker_revision`
    # as its first argument so no error path (including 404 NotFound) can stamp a wrong revision.
    call_matches = list(re.finditer(r"\berror_response\s*\(\s*([^,\n]+)", api))
    if not call_matches:
        return False
    for m in call_matches:
        if m.group(1).strip() != "&state.firecracker_revision":
            return False
    ha = _extract_fn(api, "async fn handle_all(")
    if not all(
        tok in ha
        for tok in (
            "error_response(\n            &state.firecracker_revision,",
            "if !body_within_limit(declared)",
            "axum::body::to_bytes(body, BODY_LIMIT).await",
            'StatusCode::PAYLOAD_TOO_LARGE,\n            "PayloadTooLarge",',
            "tokio::task::spawn_blocking(move || dispatch(task_state, task_method, uri, body))",
            'StatusCode::INTERNAL_SERVER_ERROR,\n                    "InternalError",',
        )
    ):
        return False
    disp = _extract_fn(api, "fn dispatch(")
    not_found = disp.find('"NotFound",')
    act = disp.find('route_match.template.template == "/actions"')
    pvm = disp.find('route_match.template.template == "/vm"')
    drv = disp.find('("PUT", "/drives/{drive_id}") =>')
    net = disp.find('("PUT", "/network-interfaces/{iface_id}") =>')
    pmem = disp.find('("PUT", "/pmem/{id}") =>')
    guard = disp.find("if let Some(message) = validate_state_guard(&state, route_match.template)")
    inv = disp.find('"InvalidState",', guard) if guard >= 0 else -1
    root_get = disp.find('("GET", "/") =>', inv) if inv >= 0 else -1
    if not (0 < not_found < act < pvm < drv < net < pmem < guard < inv < root_get):
        return False
    vsg = _extract_fn(api, "fn validate_state_guard(")
    return (
        "state_guard_rejection(preboot_only, postboot_only, vm_state == VmState::PreBoot)" in vsg
        and "Some(GuardRejection::PreBootRequired) =>" in vsg
        and "Some(GuardRejection::PostBootRequired) =>" in vsg
    )


CHECKS = {
    "T-PRT-1": (
        ["src/ports.rs", "src/ports/listen.rs", "src/ports/address.rs", "src/ports/udp.rs"],
        _valid_prt1,
        [
            ("src/ports.rs", 'b.proto != "tcp" && b.proto != "udp"', "false"),
            ("src/ports.rs", "address::plan(bind_ip, requested, b.host_port)", "Some(SocketAddr::new(bind_ip, b.host_port))"),
            ("src/ports/listen.rs", "&& addr.port() < FIRST_OPEN_PORT", "&& true"),
            ("src/ports/listen.rs", "&& addr.ip().is_loopback()", "&& true"),
            ("src/ports/address.rs", "peer.ip().to_canonical().is_loopback()", "true"),
            ("src/ports.rs", "if !is_loopback_peer(&peer)", "if false"),
            ("src/ports/udp.rs", "if !super::is_loopback_peer(&addr)", "if false"),
        ],
    ),
    "T-PRT-2": (
        ["src/ports/udp.rs"],
        _valid_prt2,
        [
            ("src/ports/udp.rs", "r.read_exact(&mut head)", "Ok(0)"),
            ("src/ports/udp.rs", "codec::unpack(head)", "Ok((0, 0, 0))"),
            ("src/ports/udp.rs", "let mut payload = vec![0u8; usize::from(len)];", "let mut payload = Vec::new();"),
            ("src/ports/udp.rs", "r.read_exact(&mut payload)", "Ok(0)"),
            ("src/ports/udp.rs", "Ok((kind, flow, payload))", "Ok((kind, flow, Vec::new()))"),
            ("src/ports/udp.rs", "if wr.write_all(&frame).await.is_err()", "if false"),
            ("src/ports/udp.rs", "_ = &mut writer.0 => break,", "_ = std::future::pending::<()>() => {},"),
        ],
    ),
    "T-PRT-3": (
        ["src/ports.rs", "src/ports/udp.rs"],
        _valid_prt3,
        [
            ("src/ports.rs", "pub const MAX_CONNECTIONS_PER_PORT: usize = 64;", "pub const MAX_CONNECTIONS_PER_PORT: usize = 65;"),
            ("src/ports.rs", "let _slot = slot;", "drop(slot);"),
            ("src/ports/udp.rs", "pub const MAX_FLOWS: usize = 1024;", "pub const MAX_FLOWS: usize = 2048;"),
            ("src/ports/udp.rs", "const QUEUE: usize = 256;", "const QUEUE: usize = 512;"),
            ("src/ports/udp.rs", "if self.by_addr.len() >= cap", "if false"),
            ("src/ports/udp.rs", "if n > MAX_PAYLOAD {", "if false {"),
        ],
    ),
    "T-VPD-1": (
        ["src/api.rs", "src/api/guards.rs", "src/api/errors.rs"],
        _valid_vpd1,
        [
            ("src/api/guards.rs", "pub const BODY_LIMIT: usize = 2 * 1024 * 1024;", "pub const BODY_LIMIT: usize = 1024;"),
            ("src/api.rs", "if !body_within_limit(declared)", "if false"),
            ("src/api.rs", "axum::body::to_bytes(body, BODY_LIMIT).await", "axum::body::to_bytes(body, usize::MAX).await"),
            ("src/api.rs", '"InternalError",', '"PlainError",'),
            (
                "src/api.rs",
                "return error_response(\n            &state.firecracker_revision,\n            StatusCode::NOT_FOUND,",
                'return error_response(\n            "wrong-revision",\n            StatusCode::NOT_FOUND,',
            ),
            (
                "src/api/errors.rs",
                "baseline_firecracker_revision: firecracker_revision.to_string(),",
                'baseline_firecracker_revision: "tampered".to_string(),',
            ),
            ("src/api.rs", "if let Some(message) = validate_state_guard(&state, route_match.template)", "if let Some(message) = Option::<String>::None"),
            ("src/api.rs", "Some(GuardRejection::PreBootRequired) =>", "None =>"),
            ("src/api.rs", "Some(GuardRejection::PostBootRequired) =>", "None =>"),
        ],
    ),
}


def receipt(key):
    files, validator, mutations = CHECKS[key]
    return _check_with_mutations(key, files, validator, mutations)


def replay(key, output):
    line = receipt(key)
    if output.splitlines().count(line) != 1:
        raise ValueError(f"stale or missing {key} rust proof receipt")
    assumptions = {
        "T-PRT-1": ["TCB-1", "TCB-2"],
        "T-PRT-2": ["TCB-1", "TCB-3", "TCB-4"],
        "T-PRT-3": ["TCB-1", "TCB-3", "TCB-4"],
        "T-VPD-1": ["TCB-4"],
    }[key]
    return {"inputs_sha256": line.split()[-1], "assumptions": assumptions}


if __name__ == "__main__":
    print(receipt(sys.argv[1]))
