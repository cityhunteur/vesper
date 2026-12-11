---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: host port forwarding, UDP framing and proxy sockets (`vesper-proxy`)

This specification defines the complete host-side port-binding planner, loopback enforcement, TCP and UDP relay protocols, `/events` reconciliation loop, and socket-claiming rules across `src/ports/`, `src/proxy/`, `src/bin/vesperd.rs`, `src/bin/vesper-proxy.rs`, and `systemvm/cmd/vesper-udp-relay/main.go`. It is intended for Kani or Verus (7-byte UDP codec, loopback predicate, bind planner) and TLA+ (flow-table bounds, reconciliation convergence, session liveness).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Bind planner & reconciliation | `src/ports.rs`, `src/ports/plan.rs`, `src/ports/events.rs`, `src/ports/bind.rs` | Plans host bindings, filters loopback peers, watches dockerd `/events`, publishes atomic `ports.json` |
| TCP port relay | `src/ports/tcp.rs` | Caps per-port connections, sends `CONNECT`/`PORT` preface over vsock bridge |
| Host UDP relay | `src/ports/udp.rs`, `src/ports/udp_proto.rs` | Multiplexes UDP flows over length-prefixed vsock stream with LRU eviction |
| Guest UDP relay | `systemvm/cmd/vesper-udp-relay/main.go` | Demultiplexes vsock stream to `127.0.0.1:<port>` inside System VM |
| Socket claiming | `src/proxy/socket.rs`, `src/proxy/server.rs`, `src/bin/vesperd.rs`, `src/bin/vesper-proxy.rs` | Differentiates `vesperd` lock-guarded claiming from `vesper-proxy` listener setup |

## 2. Constants

| Symbol | Value | Source |
|---|---|---|
| `MAX_CONNECTIONS_PER_PORT` (TCP) | `64` | `src/ports/tcp.rs` |
| `TCP_ACCEPT_ERR_SLEEP` | `50 ms` | `src/ports/tcp.rs` |
| `TCP_DIAL_TIMEOUT` | `5 s` | `src/ports/tcp.rs` |
| `TCP_LISTEN_BACKLOG` | `1024` (`SO_REUSEADDR`) | `src/ports/bind.rs` |
| `UDP_SO_SNDBUF`, `UDP_SO_RCVBUF` | `66531` B, `266124` B | `src/ports/bind.rs` |
| `UDP_MAX_PAYLOAD` | `65507` B | `src/ports/udp_proto.rs` |
| `UDP_HOST_MAX_FLOWS` | `1024` (LRU eviction) | `src/ports/udp.rs` |
| `UDP_HOST_IDLE` | `90 s` (reap tick `<= 5 s`) | `src/ports/udp.rs` |
| `UDP_HOST_DATA_CHAN` | `256` (bounded `mpsc`, `try_send` drops on full) | `src/ports/udp.rs` |
| `UDP_HOST_BACKOFF` | `1, 2, 4, 8, 16, 30 s` (resets iff session lasted `>= 10 s`) | `src/ports/udp.rs` |
| `UDP_GUEST_MAX_FLOWS` | `1280` (hard cap, drops excess without eviction) | `vesper-udp-relay/main.go` |
| `UDP_GUEST_IDLE` | `120 s` (janitor tick `10 s`) | `vesper-udp-relay/main.go` |
| `UDP_GUEST_BUF` | `131072` B (`128 KiB` reader/writer) | `vesper-udp-relay/main.go` |
| `EVENTS_RETRY_SLEEP` | `2 s` | `src/ports/events.rs` |
| `VESPER_PROXY_MAX_CONNS` | `256` (default `--max-connections`) | `src/bin/vesper-proxy.rs` |
| `VESPER_PROXY_HANDSHAKE` | `5 s` (default `--handshake-timeout-seconds`) | `src/bin/vesper-proxy.rs` |

## 3. Host bind planner and loopback enforcement

### 3.1 `plan_binding(bind_ip, b)`

Given default loopback `bind_ip` and Docker binding `b = (host_ip, host_port, proto)`:

1. If `proto not in {"tcp", "udp"}` -> status `unsupported`.
2. If `host_ip in {"", "0.0.0.0", "::"}` -> target `Ok((bind_ip, host_port))`.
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

Fallback rule: ONLY when `bind(ip:port)` fails with `ErrorKind::PermissionDenied` AND `port < 1024` AND `ip.is_loopback()`, retry on `0.0.0.0:port` (IPv4) or `[::]:port` (IPv6) and set `peers = Some("loopback")`. Whenever `peers == Some("loopback")`, every accepted TCP connection or received UDP datagram failing `is_loopback_peer(peer)` is dropped before dialling the System VM bridge (UDP increments `counters.drops`).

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

### 4.3 Host and guest UDP flow-table state machines

- Host (`src/ports/udp.rs`):
  - Maps `SocketAddr <-> flow_id` up to `MAX_FLOWS = 1024`.
  - When full on a new client address, evicts the least-recently-used flow and enqueues `CLOSE(evicted_id)` on the unbounded `ctl` channel.
  - Writer loop selects with `biased;` priority on `ctl` (`CLOSE`) over the bounded `DATA` channel (`cap = 256`; `try_send` drops excess datagrams rather than blocking the socket reader).
  - Idle reaper ticks at most every `5 s` and closes flows idle `>= 90 s`, emitting `CLOSE(id)`.
  - On stream disconnect, reconnects with exponential backoff `1 -> 2 -> 4 -> 8 -> 16 -> 30 s`; backoff resets to `1 s` only if the closed session lasted `>= 10 s`.
- Guest (`systemvm/cmd/vesper-udp-relay/main.go`):
  - Maps `flow_id -> UDP socket` connected to `127.0.0.1:<host_port>`, up to `MaxFlows = 1280` (hard cap: new flows above `1280` are dropped without evicting active flows).
  - Ignores `ECONNREFUSED` on UDP socket reads (ICMP port-unreachable does not tear down the flow).
  - Janitor runs every `10 s` and closes flows idle `>= 120 s`.

## 5. Docker `/events` reconciliation loop (`src/ports/events.rs`)

```text
loop:
  1. GET /containers/json -> compute diff against live map
  2. For each new container: GET /containers/{id}/json -> plan and bind ports
  3. For each gone container: unbind ports
  4. Atomically publish ports.json (<path>.json.tmp + rename)
  5. Stream GET /events?filters={"type":["container"]}:
       start | unpause        -> inspect + republish container ports + write ports.json
       die | stop | kill | destroy | pause -> unpublish container ports + write ports.json
  6. On stream error or EOF: sleep 2 s, repeat from step 1
```

## 6. Socket claiming: `vesperd` versus `vesper-proxy`

| Property | `vesperd` (`claim_socket` + `bind_owner_only`) | `vesper-proxy` (`run_server`) |
|---|---|---|
| Parent directory check | Rejects group- or world-writable directory (`mode & 0o022 != 0`) | No directory mode check |
| Sibling lock file | Acquires `flock` on `<socket>.lock` | None |
| Live-socket guard | Probes existing socket; refuses startup if another server answers | Calls `remove_file(socket)` unconditionally |
| Bind and mode ordering | `bind()` -> `chmod 0600` -> `listen(1024)` (never accepts before `0600`) | `UnixListener::bind()` -> `chmod` |
| Connection cap | `16` (in `--backend systemvm` relay) | `--max-connections` (default `256`) |
| Idle / request ceiling | `120 s` / `120 s` | `None` / `None` (handshake timeout default `5 s`) |

## 7. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-PRT-1` | **Loopback-only exposure**: no non-loopback host address is planned as `listening`; whenever privileged-port fallback binds a wildcard socket, no non-loopback peer packet or connection ever triggers a bridge dial. | Kani / Verus | `TCB-2` (macOS kernel peer address reporting), Section 3. |
| `T-PRT-2` | **UDP codec round-trip and rejection**: `encode` followed by `decode` is the identity on all valid `(Kind, FlowID, Payload)` with `len <= 65507` (and `len == 0` for `CLOSE`), and every malformed frame produces a fatal error without panic or out-of-bounds read. | Kani / Verus | `src/ports/udp_proto.rs`. |
| `T-PRT-3` | **Bounded concurrency and memory**: per-port TCP connections `<= 64`; host UDP flows `<= 1024`; guest UDP flows `<= 1280`; host UDP pending `DATA` frames `<= 256`. | TLA+ | Section 4. |
| `T-PRT-4` | **Known bound (`flow_id` ABA on `2^32` wrap)**: `FlowID` is an un-versioned `u32`; after `2^32` flow creations in a single uninterrupted session, a late `CLOSE(id)` could close a newly wrapped flow sharing the same ID. | Model note | `src/ports/udp.rs`; bounded by session reset on reconnect. |
| `T-PRT-5` | **Known bound (write-half failure detection)**: host `session()` does not `select!` on `_writer` exit (stays open until `reader` sees EOF), and guest `r.send()` ignores write/flush errors until the read loop exits. | Model note | `src/ports/udp.rs`, `vesper-udp-relay/main.go`. |
