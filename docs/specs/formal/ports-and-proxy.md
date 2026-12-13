---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: host port forwarding, UDP framing and proxy sockets (`vesper-proxy`)

This specification defines the complete host-side port-binding planner, loopback enforcement, TCP and UDP relay protocols, `/events` reconciliation loop, and socket-claiming rules across `src/ports.rs`, `src/ports/`, `src/proxy.rs`, `src/bin/vesperd.rs`, `src/bin/vesper-proxy.rs`, and `shim/cmd/vesper-udp-relay/main.go`. It is intended for Kani or Verus (7-byte UDP codec, loopback predicate, bind planner) and TLA+ (flow-table bounds, reconciliation convergence, session liveness).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Bind planner, TCP relay & reconciliation | `src/ports.rs`, `src/ports/listen.rs` | Plans host bindings, filters loopback peers, caps TCP connections, watches dockerd `/events`, publishes atomic `ports.json` |
| Host UDP relay & wire codec | `src/ports/udp.rs`, `src/ports/udp/codec.rs`, `src/ports/udp/header.rs` | Multiplexes UDP flows over length-prefixed vsock stream with LRU eviction |
| Guest UDP relay | `shim/cmd/vesper-udp-relay/main.go` | Demultiplexes vsock stream to `127.0.0.1:<port>` inside System VM |
| Socket claiming | `src/proxy.rs`, `src/bin/vesperd.rs`, `src/bin/vesper-proxy.rs` | Differentiates `vesperd` lock-guarded claiming from `vesper-proxy` listener setup |

## 2. Constants

| Symbol | Value | Source |
|---|---|---|
| `MAX_CONNECTIONS_PER_PORT` (TCP) | `64` | `src/ports.rs` |
| `TCP_ACCEPT_ERR_SLEEP` | `50 ms` | `src/ports.rs` |
| `TCP_DIAL_TIMEOUT` | `5 s` | `src/ports.rs` |
| `TCP_LISTEN_BACKLOG` | `1024` (`SO_REUSEADDR`) | `src/ports/listen.rs` |
| `UDP_SO_SNDBUF`, `UDP_SO_RCVBUF` | `66531` B, `266124` B | `src/ports/listen.rs` |
| `UDP_MAX_PAYLOAD` | `65507` B (receive buffer `65508` B; `n > 65507` dropped) | `src/ports/udp.rs` |
| `UDP_HOST_MAX_FLOWS` | `1024` (LRU eviction) | `src/ports/udp.rs` |
| `UDP_HOST_IDLE` | `90 s` (reap tick `<= 5 s`, evicts `>= 90 s`) | `src/ports/udp.rs` |
| `UDP_HOST_DATA_CHAN` | `256` (bounded `mpsc`, `try_send` drops on full) | `src/ports/udp.rs` |
| `UDP_HOST_BACKOFF` | `1, 2, 4, 8, 16, 30 s` (resets iff session lasted `>= 10 s`) | `src/ports/udp.rs` |
| `UDP_GUEST_MAX_FLOWS` | `1280` (hard cap, drops excess without eviction) | `shim/cmd/vesper-udp-relay/main.go` |
| `UDP_GUEST_IDLE` | `120 s` (janitor tick `10 s`, evicts strictly `> 120 s`) | `shim/cmd/vesper-udp-relay/main.go` |
| `UDP_GUEST_BUF` | `131072` B (`128 KiB` reader/writer) | `shim/cmd/vesper-udp-relay/main.go` |
| `EVENTS_RETRY_SLEEP` | `2 s` | `src/ports.rs` |
| `VESPER_PROXY_MAX_CONNS` | `256` (default `--max-connections`) | `src/bin/vesper-proxy.rs` |
| `VESPER_PROXY_HANDSHAKE` | `5 s` (default `--handshake-timeout-seconds`) | `src/bin/vesper-proxy.rs` |

## 3. Host bind planner and loopback enforcement

### 3.1 `plan_binding(bind_ip, b)`

Given default loopback `bind_ip` and Docker binding `b = (host_ip, host_port, proto)`:

1. If `proto not in {"tcp", "udp"}` -> status `unsupported`.
2. If `host_ip in {"", "0.0.0.0", "::"}` -> target `Ok((bind_ip, host_port))` only if `bind_ip.is_loopback()`, otherwise `unsupported`.
3. Else parse `addr = IpAddr::from_str(host_ip)`:
   - If `Ok(addr) && addr.is_loopback()` -> target `Ok((addr, host_port))`.
   - Otherwise -> status `unsupported`.
4. Deduplication: an IPv6 `::` binding is dropped when a sibling `0.0.0.0` binding exists for the same `(host_port, proto)`.
5. Ordering: planned bindings are sorted lexicographically by `(host_port, proto)`.
6. Bind result: bind failure yields status `conflict`; success yields status `listening`.

### 3.2 `bind_with_fallback` and peer filter

```text
is_loopback_peer(peer) <=> peer.ip().to_canonical().is_loopback()
```

This accepts `127.0.0.0/8`, `::1`, and IPv4-mapped `::ffff:127.0.0.0/104`, and rejects all non-loopback addresses.

Fallback rule: ONLY when `bind(ip:port)` fails with `ErrorKind::PermissionDenied` AND `port < 1024` AND `ip.is_loopback()`, retry on `0.0.0.0:port` (IPv4) or `[::]:port` (IPv6) and record `peers = Some("loopback")` in `ports.json`. In both direct-loopback and fallback modes, every accepted TCP connection (`src/ports.rs:615`) and every received UDP datagram (`src/ports/udp.rs:246`) failing `is_loopback_peer(peer)` is dropped unconditionally before dialling the System VM bridge (UDP increments `counters.drops`).

[Kani](../../../verification/addresses.rs) checks the production
[address decisions](../../../src/ports/address.rs) against independent byte-prefix
conditions for arbitrary IPv4, IPv6, port, flow and scope values. It covers the
configured default as well as an explicitly parsed host address. Parsing,
fallback socket behaviour and the ordering of async calls still require
separate evidence.

## 4. TCP and UDP wire protocols

### 4.1 TCP relay preface

On each accepted TCP connection passing the loopback filter:

1. Non-blocking `try_acquire_owned` on per-port semaphore (`64` permits). On failure, drop the connection immediately with 0 bytes written.
2. Dial the host bridge socket within `5 s`.
3. Send ASCII preface:
   ```text
   CONNECT <relay_port>\n
   PORT <host_port>\n
   ```
4. Bridge proxies bidirectionally to `vesper-stream-relay tcp 127.0.0.1:<host_port>` inside the System VM.

### 4.2 UDP framing grammar (7-byte header)

```text
Frame     ::= Kind FlowID Length Payload
Kind      ::= 0x00 (DATA) | 0x01 (CLOSE)           // 1 byte (u8)
FlowID    ::= <4 bytes, big-endian u32>
Length    ::= <2 bytes, big-endian u16, 0..=65507>
Payload   ::= <Length bytes>
```

Stream-fatal decode errors (terminate session and trigger reconnect):

1. `Kind not in {0, 1}`.
2. `Length > 65507`.
3. `Kind == 1 (CLOSE) && Length != 0`.
4. Short read or unexpected EOF in header or payload.

#### Machine check for the header decision (T-PRT-2, partial)

Use an unprivileged account on x86-64 Linux with glibc and either bubblewrap or
Landlock with seccomp available. Run these commands from the repository root.

```sh
cargo install --locked --debug cargo-anneal@0.2.0-alpha.18
cargo anneal setup
make verify-anneal
```

[Anneal](https://github.com/google/anneal) compiles
[`valid_header`](../../../src/ports/udp/header.rs) as a standalone Rust unit.
The [Lean contract](../../../verification/udp/Spec.lean) requires termination and the
exact boolean result for all unsigned 8-bit kinds and 16-bit lengths.
The [proof](../../../verification/udp/Proof.lean) symbolically executes the captured
compiler representation. CI requires `selected_unit_verified` in
`target/verification/udp.json` and an audit rejection in `udp-mutant.json` for a
temporary copy admitting 65508 bytes. Both receipts are in the Anneal workflow artifact.

This covers errors 1–3 after decoding. It assumes Anneal's alpha semantics, toolchain
and execution environment. It does not establish equivalence to the macOS binary,
byte order, full round-trip correctness, short reads, allocations or the Go decoder.
Run `cargo test --lib ports::udp` for the exhaustive Rust comparison and reader tests.

[Kani 0.68.0](../../../verification/udp/kani.rs) checks the production pack and
unpack functions for all seven-byte headers, including invalid inputs, and
the encoder with arbitrary payloads up to eight bytes. Run `make verify-kani`.
`make verify-wire` streams one patterned payload of each valid length from
Rust to Go, compares both encoders and checks the Go reader, CLOSE and EOF.
These tests exercise the adapters with real buffers.

#### All legal lengths and cross-language byte order

Run `make verify-codec` after the [verifier setup](../../contribute/formal-verification.md).
The [Verus driver](../../../verification/verus.py) attaches contracts to the
signatures of the production Rust functions and preserves their bodies.
Verus checks the whole generated crate with `--no-cheating`. It verifies
`pack`, `unpack`, `valid_header` and `encode`. The [stream proof](../../../verification/udp/contracts.rs)
covers every legal kind, flow ID, byte sequence and suffix. Decoding one
encoded frame preserves the suffix. A short header, invalid kind or length,
or truncated payload gives a fatal error in the exact-read model.

Gobra checks the inline contracts of the [Go implementation](../../../shim/internal/udpframe/codec.go)
with overflow checking. They specify header fields by base-256 arithmetic,
the same admission predicate and preservation of every input byte under
read permission. The Verus lemmas `network_order`, `rust_to_go` and
`go_to_rust` connect that arithmetic specification to Rust bit operations.
Review the correspondence between the Go postconditions and `go_frame`
when changing either. There is no certified translation between the solvers.
The negative controls omit the payload in Rust and allow 65508 bytes in Go.
Both must fail their intended postconditions.

The proofs assume successful allocation, standard collection semantics,
valid encoder inputs, and exact reads from a finite stream. Tokio scheduling,
error propagation, partial transport writes, cancellation, and the adapter
calls in `read_frame`, `Read` and `Write` still need implementation proofs.
Tests check the actual adapters, including short writes and truncation.
The proofs apply to these source functions. Compiler and binary correspondence
remain open.

### 4.3 Host and guest UDP flow-table state machines

- Host (`src/ports/udp.rs`):
  - Receives into a `65508`-byte (`MAX_PAYLOAD + 1`) buffer; any datagram with `n > 65507` is dropped and increments `counters.drops` (`src/ports/udp.rs:240, 250-253`).
  - Maps `SocketAddr <-> flow_id` up to `MAX_FLOWS = 1024`.
  - When full on a new client address, evicts the least-recently-used flow and enqueues `CLOSE(evicted_id)` on the `ctl` channel (capacity 1024). A full or closed control queue ends the session.
  - Writer loop selects with `biased;` priority on `ctl` (`CLOSE`) over the bounded `DATA` channel (`cap = 256`; `try_send` drops excess datagrams rather than blocking the socket reader).
  - Idle reaper ticks at most every `5 s` and closes flows idle `>= 90 s`, emitting `CLOSE(id)` (`src/ports/udp.rs:120`).
  - Reader or writer exit ends the session. On stream disconnect, reconnects with exponential backoff `1 -> 2 -> 4 -> 8 -> 16 -> 30 s`; backoff resets to `1 s` only if the closed session lasted `>= 10 s`.
- Guest (`shim/cmd/vesper-udp-relay/main.go`):
  - Maps `flow_id -> UDP socket` connected to `127.0.0.1:<host_port>`, up to `MaxFlows = 1280` (hard cap: new flows above `1280` are dropped without evicting active flows).
  - The process exits on an input error, frame write error or flush failure.
  - Ignores `ECONNREFUSED` on UDP socket reads (ICMP port-unreachable does not tear down the flow).
  - Janitor runs every `10 s` and closes flows idle strictly `> 120 s` (`time.Since(f.last) > IdleClose`, `main.go:84`).

## 5. Docker `/events` reconciliation loop (`src/ports.rs`)

```text
loop:
  1. GET /containers/json -> compute diff against live map
  2. For each new container: GET /containers/{id}/json -> plan and bind ports
  3. For each gone container: unbind ports
  4. Atomically publish ports.json (<path>.json.tmp + rename)
  5. Stream GET /events?filters={"type":["container"]}:
       start | unpause                    -> inspect + republish container ports + write ports.json
       die | stop | kill | destroy | pause -> if live.contains_key(id): unpublish + write ports.json
  6. On stream error or EOF: sleep 2 s, repeat from step 1
```

## 6. Socket claiming: `vesperd` versus `vesper-proxy`

| Property | `vesperd` (`claim_socket` + `bind_owner_only`, `src/proxy.rs`) | `vesper-proxy` (`run_server`, `src/proxy.rs`) |
|---|---|---|
| Parent directory check | Rejects group- or world-writable directory (`mode & 0o022 != 0`) | No directory mode check |
| Sibling lock file | Acquires non-blocking `try_lock()` on `<socket>.lock` (`src/proxy.rs:323`) | None |
| Live-socket / path guard | Refuses startup if existing path is a non-socket file (`src/proxy.rs:326-331`) or if another server answers on the socket | Calls `remove_file(socket)` unconditionally |
| Bind and mode ordering | `bind()` -> `chmod 0600` -> `listen(1024)` (never accepts before `0600`) | `UnixListener::bind()` -> `chmod` |
| Connection cap | `16` (in `--backend systemvm` relay) | `--max-connections` (default `256`) |
| Idle / request ceiling | `120 s` / `120 s` | `None` / `None` (handshake timeout default `5 s`) |

## 7. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-PRT-1` | **Loopback-only exposure**: no non-loopback host address is planned as `listening`; in both direct-loopback and privileged-port fallback modes, no non-loopback peer packet or connection ever triggers a bridge dial. | Kani / Verus | `TCB-1` (macOS kernel peer address reporting), `ADV-5`, Section 3. |
| `T-PRT-2` | **UDP codec round-trip and rejection**: `encode` followed by `decode` is the identity on all valid `(Kind, FlowID, Payload)` with `len <= 65507` (and `len == 0` for `CLOSE`), and every malformed frame produces a fatal error without panic or out-of-bounds read. | Anneal / Lean 4 (header decision), Verus / Gobra (byte operations), Kani (independent header check) | Section 4.2. I/O adapters remain open. |
| `T-PRT-3` | **Bounded concurrency and memory**: per-port TCP connections `<= 64`; host UDP flows `<= 1024`; guest UDP flows `<= 1280`; host UDP queued `DATA` frames `<= 256` and queued `CLOSE` frames `<= 1024`, excluding the in-flight write. | Z3 / TLA+ | Section 4. |
| `T-PRT-4` | **Known bound (`flow_id` ABA on `2^32` wrap)**: `FlowID` is an un-versioned `u32`; after `2^32` flow creations in a single uninterrupted session, a late `CLOSE(id)` could close a newly wrapped flow sharing the same ID. | Model note | `src/ports/udp.rs`; bounded by session reset on reconnect. |
| `T-PRT-5` | **Known bound (write-half failure detection)**: a blocked write without an error has no independent deadline. Both sides terminate the session on a reported write failure. | Model note | `src/ports/udp.rs`, `shim/cmd/vesper-udp-relay/main.go`. |
