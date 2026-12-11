---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: `vesperd` API state machine, relay, `vesper-agent` and egress (`vesperd-api`)

This specification defines the complete 38-route model-backend state machine of `vesperd`, the `--backend systemvm` HTTP-over-vsock relay automaton, the `vesper-agent` v1 control-channel wire grammar, and the ADR 0008 microVM network egress rules. It is intended for Lean 4 or Verus (API error precedence, `vesper-agent` BNF parser, IPv4 CIDR / RFC 1918 / RFC 6890 validation) and TLA+ (VM lifecycle transitions, relay turn-clock timeouts, NAT flow limits).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Model-backend API | `src/api.rs`, `src/api/*.rs`, `src/api/errors.rs` | Serves 38 pinned Firecracker v1.16.0 OpenAPI routes with `ErrorEnvelope` baseline stamping |
| System VM relay | `src/proxy/relay.rs`, `src/bin/vesperd/systemvm.rs` | Relays client HTTP traffic on `vesperd` socket through `vesper-agent` `FCAPI` to jailed Firecracker |
| Control-channel agent | `systemvm/overlay/usr/local/bin/vesper-agent` | Text-line vsock port `1024` protocol inside System VM |
| Egress & NAT | `systemvm/overlay/usr/local/bin/vesper-vesperd` | Tap validation, RFC 1918/6890 filtering, `198.18.0.0/16` `/30` pool, `NAT_FLOWS=1024` cap |

## 2. `vesperd` model-backend state machine

### 2.1 Lifecycle states and transitions

```text
VmState ::= PreBoot | Running | Paused
Init: vm_state = PreBoot
```

Only three routes mutate `vm_state`:

| Route | Precondition | Mutation |
|---|---|---|
| `PUT /actions` (`action_type == "InstanceStart"`) | `vm_state == PreBoot` and required boot config valid | `vm_state' = Running` |
| `PUT /snapshot/load` | `vm_state == PreBoot` and all 10 forbidden pre-config fields are `None` | `vm_state' = if resume_vm then Running else Paused` |
| `PATCH /vm` (`state in {"Paused", "Resumed"}`) | `vm_state in {Running, Paused}` | `"Paused" -> Paused`, `"Resumed" -> Running` |

The 10 configuration fields that block `PUT /snapshot/load` are the core VM/device definitions (boot source, drives, machine config, network interfaces, balloon, vsock, entropy, pmem, memory hotplug, mmds config). The 5 fields `cpu_config`, `logger`, `metrics`, `serial`, and `mmds_data_store` do NOT block `PUT /snapshot/load`.

### 2.2 Route classification and evaluation order

Across the 38 pinned OpenAPI operations:
- `10` routes are `Any` (permitted in `PreBoot`, `Running`, and `Paused`).
- `16` routes are `PreBoot`-only (`PB`).
- `12` routes are `PostBoot`-only (`PO`, permitted in `Running` and `Paused`).
- `5` pre-guard routes bypass `validate_state_guard`: `PUT /actions`, `PATCH /vm`, `PUT /drives/{drive_id}`, `PUT /network-interfaces/{iface_id}`, `PUT /pmem/{id}`. The three device `PUT` routes parse JSON and validate path-vs-body ID equality first, then invoke `reject_runtime_hotplug` in post-boot state (`400 "PCI is not enabled"`).

Deterministic error precedence on the model backend:

1. Body size limit: `BODY_LIMIT = 2097152` B (`2 MiB`) -> `413` / `400`.
2. Route lookup: unknown method or path -> `404`.
3. State guard & MMDS access: `validate_state_guard` -> `400 InvalidState`, and MMDS `ensure_mmds_runtime_access` -> `400 InvalidRequest`, evaluated BEFORE JSON body parsing.
4. JSON decoding: `serde_json` with `deny_unknown_fields` on all request bodies EXCEPT `VsockOverrideRequest`; `PATCH /balloon/hinting/start` accepts an empty body.
5. Domain validation: field ranges, CIDR rules, cross-field checks -> `400` or `413`.
6. State mutation: `200` / `204`; a `spawn_blocking` `JoinError` returns `500 InternalError` in `ErrorEnvelope`.

Noteworthy field-level rules verified against code:
- `GET /vm/config` always serialises `cpu-config: null`, `logger: null`, `metrics: null`, and omits `serial`.
- `PUT /vsock` accepts any `u32` `guest_cid`.
- `PUT /mmds/config` rejects link-local subranges `169.254.0.0/24` and `169.254.255.0/24`.
- `AppState` stores 17 independent `RwLock` fields; cross-field invariants assume sequential requests (no multi-lock transaction across concurrent HTTP requests).

## 3. `--backend systemvm` relay automaton (`src/proxy/relay.rs`, `src/bin/vesperd/systemvm.rs`)

### 3.1 Constants

| Symbol | Value |
|---|---|
| `DIAL_TIMEOUT` | `5 s` |
| `HANDSHAKE_TIMEOUT` | `5 s` |
| `READY_TIMEOUT` | `30 s` (`+120 s` when `--stage` is set) |
| `MAX_LINE` | `1024` B |
| `READ_BUFFER` | `8192` B |
| `IDLE_TIMEOUT` | `120 s` |
| `REQUEST_CEILING` | `120 s` |
| `MAX_CONNECTIONS` | `16` |
| `REUSE_WAIT` | `15 s` / `1 s` |
| `STOP_WAIT` | `20 s` |

### 3.2 Turn-clock automaton

```text
Clock = {
  client_last : Bool,      // true while awaiting upstream response to client bytes
  since       : Instant,   // timestamp when client_last transitioned false -> true
  last        : Instant    // timestamp of most recent byte in either direction
}

deadline(clock) =
  if clock.client_last then clock.since + 120 s      // RequestCeiling
  else                      clock.last  + 120 s      // IdleTimeout
```

- On client -> upstream bytes: `last' = now`; if `!client_last`, `since' = now`; `client_last' = true`.
- On upstream -> client bytes: `last' = now`; `client_last' = false`.
- Early upstream write error: drains the client read side instead of immediately resetting the connection so Firecracker's HTTP error refusal reaches the client (`TD-103`).
- Known bound: HTTP/1.1 pipelining (sending a second request before the first reply completes) defeats turn inference because `client_last` is a single boolean rather than a request counter.

## 4. `vesper-agent` v1 control-channel grammar

Transport: vsock port `1024`, enforced `vsock_host_only` (peer CID `2`).

| Constant | Value |
|---|---|
| `AGENT_IDLE_S` | `900 s` |
| `HANDLERS_MAX` | `64` |
| `CONTROL_RESERVE` | `8` (`LAUNCHAPI` and `FCAPI` require `handlers <= 56`) |
| `LEASE_POLL_S` | `1 s` |

Tokenisation: `set -f; set -- $line; set +f` (whitespace-delimited, glob expansion disabled).

```text
Request      ::= ControlVerb [ SP Arg ]* LF
               | ToolVerb [ SP Arg ]* LF

ControlVerb  ::= "PING" | "HOSTFREE" | "VERSION" | "ECHO" | "HEALTH"
               | "KILL" | "LOGPIPES" | "LOGS" | "LAUNCHAPI" | "FCAPI"
               | "DROP" | "SHUTDOWN" | "QUIT"                        // 13 control verbs (vesper-agent:94-200)

ToolVerb     ::= "MICROVM" | "ROOTFS" | "WORKLOAD" | "FCPARITY"
               | "CTR" | "SHARE" | "ARCH" | "DATA" | "VESPERD"
               | "CONTAINERS"                                        // 10 tool verbs (vesper-agent:187-197)
```

Restrictions:
- `VESPERD` tool verb forbids `launch` and `connect` subcommands (only the dedicated `LAUNCHAPI` and `FCAPI` control verbs, bounded by `handlers <= 56`, may spawn or connect to a jailed Firecracker API socket).
- `FCAPI` bridges directly via `vesper-stream-relay unix-chroot` to the Firecracker jail socket.

## 5. ADR 0008 microVM network egress (`vesper-vesperd`)

### 5.1 Tap and address validation

- `MAX_TAPS = 8` per microVM.
- Valid tap name: length `1..=15`, characters `[A-Za-z0-9_-]+`, NOT equal to `"lo"`, NOT starting with `"-"`, `"veth"`, or `"vpd"`.
- `tapaddr=` is valid ONLY with `net=nat` and is required whenever `net=nat`.
- CIDR validation for `tapaddr = ip/prefix`:
  1. `prefix in [16, 30]`.
  2. Host bits of `ip` are neither all-zero (network address) nor all-one (broadcast address).
  3. `ip/prefix` is contained within RFC 1918 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`).
  4. Non-overlapping with all other taps on the microVM, with `172.17.0.0/16`, with `198.18.0.0/15`, with System VM `eth0` subnet, and with the upstream IPv4 resolver address.
- Upstream resolver (`resolver4()`): reads `/etc/resolv.conf.upstream`, skipping Vesper's own `169.254.79.1`.

### 5.2 NAT pool and deny list

- Outer namespace `/30` pool: `POOL_SIZE = 16384` disjoint `/30` subnets inside `198.18.0.0/16`.
- Concurrency cap: `NAT_FLOWS = 1024` enforced before every `accept` rule in both the inner network namespace layer and the root namespace layer.
- Egress deny list (`DENY4`): all `15` RFC 6890 non-global IPv4 prefixes plus the System VM `eth0` subnet.

## 6. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-VPD-1` | **Deterministic model-backend error stamping**: every `4xx`/`5xx` reply from `--backend model` is a valid `ErrorEnvelope` containing the pinned baseline lock revision, and every state-guarded route rejects invalid `VmState` before JSON parsing. | Lean 4 / Kani | Sequential requests (17 independent `RwLock`s in `AppState`). |
| `T-VPD-2` | **Control-channel handler reservation**: even under maximum `LAUNCHAPI`/`FCAPI` load (`56` slots), `8` control handlers remain available for `PING`, `HEALTH`, `KILL`, `SHUTDOWN`, `HOSTFREE`, and tool verbs. | TLA+ | `TCB-4`; `vesper-agent` `HANDLERS_MAX = 64`, `CONTROL_RESERVE = 8`. |
| `T-VPD-3` | **Egress non-overlap and RFC 6890 filtering**: every `net=nat` microVM receives a unique `/30` from `198.18.0.0/16` and cannot initiate new flows to any of the 15 RFC 6890 special-purpose prefixes or `eth0`. | Lean 4 / Verus | `TCB-3` (Linux netfilter programmed via `iptables`/`iptables-restore`, `vesper-vesperd:339-424`), `TCB-4`. |
| `T-VPD-4` | **Known bound (DHCP resolver refresh and conntrack residual)**: upstream DHCP changes to `eth0` or `/etc/resolv.conf.upstream` take effect on the next `net=nat` launch; established conntrack entries expire after Linux defaults (`30 s` UDP, `5 d` TCP). | Model note | `vesper-vesperd` ADR 0008. |
| `T-VPD-5` | **Known bound (HTTP pipelining on relay turn clock)**: pipelined requests over `--backend systemvm` reset `client_last` on the first response while a second request is still in flight. | Model note | `src/proxy/relay.rs`. |
