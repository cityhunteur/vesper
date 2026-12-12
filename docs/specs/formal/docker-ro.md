---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: read-only Docker view (`vesper-docker-ro`)

This specification defines the complete normative behaviour of the read-only Docker API proxy (`vesper-docker-ro`), its per-microVM vsock relay (`dockersock/relay`), and the `vesper-runc` bundle-rewrite wrapper. It is intended for direct encoding in TLA+ (connection and slot liveness, relay half-close termination) and Lean 4 or Verus (URI canonicalisation, allow-list soundness, privilege drop).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for the trusted computing base axioms (`TCB-1` through `TCB-8`) and adversary classes (`ADV-1` through `ADV-5`).

## 1. Scope, sources and trust boundary

| Component | Source files | Trust boundary |
|---|---|---|
| Read-only HTTP proxy | `shim/internal/dockerro/dockerro.go`, `peer_linux.go` | System VM `uid=10040, gid=10040` + `docker` group; accepts connections on `/run/vesper/docker-ro.sock` (`0666`) from remapped `vesper-runc` containers (`ADV-2`) and per-microVM vsock relays (`ADV-1`) |
| Process supervisor | `shim/cmd/vesper-docker-ro/main.go`, `dump_linux.go` | Drops root before execing worker; prevents `ptrace` via `PR_SET_DUMPABLE=0` |
| MicroVM vsock relay | `shim/internal/dockersock/dockersock.go`, `relay/relay.go`, `relay/give_linux.go`, `shim/internal/backend/docker_linux.go` | Bridges Firecracker host-side `<jailRoot>/v.sock_1040` (`uid=10000, gid=10000, 0600`) to `/run/vesper/docker-ro.sock` |
| `runc` wrapper | `shim/cmd/vesper-runc/main.go`, `shim/internal/runcwrap/runcwrap.go`, `runcwrap/dockersock.go` | Rewrites `/var/run/docker.sock` and `/run/docker.sock` bind sources in OCI `config.json` to `/run/vesper/docker-ro.sock` before `exec("/usr/bin/runc")` |

Relied-on axioms: `TCB-3` (System VM Linux kernel `SO_PEERCRED`, `/proc/<pid>/cgroup`, Unix socket permissions, `setuid`/`setgid`/`setgroups`, `prctl`), `TCB-4` (`dockerd` listening on `/var/run/docker.sock` with a non-root `docker` group; Go `net/http` framing matching `dockerd`), `TCB-5` (Firecracker vsock transport), `TCB-6` (pinned Go binary).

Adversaries addressed: `ADV-1` (compromised microVM guest connecting on vsock port `1040`), `ADV-2` (compromised userns-remapped `vesper-runc` container connecting directly to `/run/vesper/docker-ro.sock`), and `ADV-3` (untrusted container with `/var/run/docker.sock` bind).

## 2. Constants and parameters

| Symbol | Value | Source |
|---|---|---|
| `ROSocket` | `"/run/vesper/docker-ro.sock"` | `shim/internal/dockersock/dockersock.go:18` |
| `GuestSocket` | `"/run/vesper/docker-api.sock"` | `shim/internal/dockersock/dockersock.go:19` |
| `VsockPort` | `1040` | `shim/internal/dockersock/dockersock.go:22` |
| `RelayMaxConnections` | `8` | `shim/internal/dockersock/dockersock.go:25` |
| `MaxConnections` | `64` | `shim/internal/dockerro/dockerro.go:35` |
| `MaxStreams` | `48` | `shim/internal/dockerro/dockerro.go:39` |
| `MaxPerClient` | `16` | `shim/internal/dockerro/dockerro.go:45` |
| `MaxRejecting` | `16` (`MaxPerClient`) | `shim/internal/dockerro/dockerro.go:246` |
| `WorkerUID`, `WorkerGID` | `10040`, `10040` | `shim/cmd/vesper-docker-ro/identity.go` |
| `JailUID`, `JailGID` | `10000`, `10000` | `shim/internal/backend/docker_linux.go:49-50, 65` |
| `ReadHeaderTimeout` | `10 s` | `shim/internal/dockerro/dockerro.go:242` |
| `IdleTimeout` | `60 s` | `shim/internal/dockerro/dockerro.go:243` |
| `MaxHeaderBytes` | `16384` B (`16 KiB`) | `shim/internal/dockerro/dockerro.go:244` |
| `UpstreamDialTimeout` | `5 s` | `shim/internal/dockerro/dockerro.go:114` |
| `MaxIdleConns` | `8` | `shim/internal/dockerro/dockerro.go:117` |
| `IdleConnTimeout` | `30 s` | `shim/internal/dockerro/dockerro.go:118` |
| `ResponseHeaderTimeout` | `60 s` | `shim/internal/dockerro/dockerro.go:119` |
| `NonStreamWriteDeadline` | `60 s` | `shim/internal/dockerro/dockerro.go:207` |
| `DefaultGrace` | `30 s` | `shim/internal/dockerro/dockerro.go:100` |
| `RejectIODeadline` | `2 s` | `shim/internal/dockerro/dockerro.go:316, 334` |
| `RejectDrainLimit` | `16384` B (`16 KiB` loop guard; reads up to `16 KiB + 1023 B` in `1024 B` chunks) | `shim/internal/dockerro/dockerro.go:320-322` |
| `StreamChunkBytes` | `32768` B (`32 KiB`) | `shim/internal/dockerro/dockerro.go:215` |
| `UpstreamPollMax` | `300 * 200 ms = 60 s` | `shim/cmd/vesper-docker-ro/main.go:46-51` |
| `WorkerRestartDelay` | `1 s` | `shim/cmd/vesper-docker-ro/main.go:107` |
| `RelayUpstreamDialCheck` | `2 s` | `shim/internal/dockersock/relay/relay.go:40` |
| `RelayUpstreamCloseGrace` | `1 s` | `shim/internal/dockersock/relay/relay.go:51` |

## 3. Route allow-list and path canonicalisation

Let `p = r.URL.EscapedPath()` (`dockerro.go:137`) and `m = r.Method`.

```text
NAME    ::= [a-zA-Z0-9][a-zA-Z0-9_.-]*              (dockerro.go:57)
VER_PFX ::= ^/v[0-9]+\.[0-9]+(/.*)$                 (dockerro.go:75)

stripVer(p) =
  if p matches VER_PFX with capture $1 then $1 else p

isStream(p) <=> stripVer(p) == "/events"            (dockerro.go:48-53)

Allowed(m, p) <=>
     p != ""
  /\ '%' not in p
  /\ '\' not in p
  /\ path.Clean(p) == p
  /\ (m + " " + stripVer(p)) matches ^(?:R_1 | ... | R_11)$   (dockerro.go:79-87)
```

Exact 11 route clauses `R_1 .. R_11` (`dockerro.go:61-73`):

| # | Methods | Path pattern after `stripVer(p)` | Stream | Source |
|---|---|---|---|---|
| 1 | `GET`, `HEAD` | `/_ping` | No | `dockerro.go:62` |
| 2 | `GET` | `/version` | No | `dockerro.go:63` |
| 3 | `GET` | `/info` | No | `dockerro.go:64` |
| 4 | `GET` | `/events` | Yes | `dockerro.go:65` |
| 5 | `GET` | `/containers/json` | No | `dockerro.go:66` |
| 6 | `GET` | `/containers/<NAME>/json` | No | `dockerro.go:67` |
| 7 | `GET` | `/networks` | No | `dockerro.go:68` |
| 8 | `GET` | `/networks/<NAME>` | No | `dockerro.go:69` |
| 9 | `GET` | `/images/json` | No | `dockerro.go:70` |
| 10 | `GET` | `/volumes` | No | `dockerro.go:71` |
| 11 | `GET` | `/volumes/<NAME>` | No | `dockerro.go:72` |

Note that `Allowed` forbids percent-encoding (`%`), backslashes (`\`), relative or duplicate path segments (`path.Clean(p) != p`), and trailing slashes on all routes. A path containing double version prefixes (`/v1.45/v1.45/_ping`) fails because `stripVer` strips at most one prefix.

## 4. HTTP request evaluation state machine

Define `refuse(w, code, msg)` (`dockerro.go:125-130`): sets `Connection: close` and `Content-Type: application/json`, writes status `code`, and writes JSON `{"message": msg}`.

Gobra checks steps 1–3 of [admission](../../../shim/internal/dockerro/admission.go)
for all method and Upgrade strings, route decisions, signed content lengths and
nonnegative transfer counts, including refusal precedence. It assumes Go has
parsed the fields and the route matcher has supplied its result. The [T-DRO-1 caller checker](../../../verification/control/forward.go)
binds those arguments to the parsed request and checks that only the
forward case can continue. It checks the actual `Allowed` function,
version extraction, request construction, and no-redirect client.
The ordered initializer must match the eleven rows in section 3 exactly.
The checker accepts only literal route segments and the NAME rule. For
any index in a NAME or version segment Z3 checks the URL-safe alphabet
and a non-dot initial character. The query is appended after a literal
question mark. The T-DRO-2 use check also requires a fresh nil-body
request and permits no forwarding of Upgrade.

The conclusion relies on TCB-4 and TCB-6, the Go parser, regexp, path,
URL and HTTP library contracts, a fresh handler, immutable policy tables,
and no concurrent mutation of the parsed request. It establishes the
properties of forwarded requests. It makes no claim about side effects
inside dockerd or callback policy.
The handler evaluates these steps in order.

| Step | Condition | Outcome | Upstream called |
|---|---|---|---|
| 1 | Method outside GET or HEAD, or `!Allowed(r.Method, p)` | `refuse(w, 403, ...)` | No |
| 2 | `r.ContentLength != 0 \|\| len(r.TransferEncoding) > 0` | `refuse(w, 400, ...)` | No |
| 3 | `r.Header.Get("Upgrade") != ""` | `refuse(w, 403, ...)` | No |
| 4 | `isStream(p)` and non-blocking acquire on `streams` (`cap = 48`) fails | `refuse(w, 503, ...)` | No |
| 5 | `http.NewRequestWithContext(ctx, r.Method, upstreamURL, nil)` errors | `refuse(w, 400, ...)` | No |
| 6 | `client.Do(req)` errors | `refuse(w, 502, ...)` | Attempted |
| 7 | `resp.StatusCode == 101` (`Switching Protocols`) | Close `resp.Body`; `refuse(w, 403, ...)` | Yes (blocked) |
| 8 | Otherwise | Forward filtered headers, write `resp.StatusCode`, flush, stream body in 32 KiB flushed chunks | Yes |

The [T-DRO-2 checker](../../../verification/upgrade.go) parses both
`ServeHTTP` and its refusal function. Its proof rule is specific to this
handler under TCB-4. The ordinary Go server supplies the only client
connection access through the writer and request. Standard library methods
have their specified effects. The transport and request context supply
no hidden client connection aliases. The checked Go code uses no unsafe
conversion, reflection or external modification of these objects.

1. Every use of the writer, request, response controller, outgoing request
   and upstream response must match a permitted syntax tree, including in
   closures. Neither a client body read nor a connection takeover is
   permitted. The controller only flushes or sets a deadline.
2. The sole upstream request has no body. Its only explicit headers are
   Accept and User-Agent. The response body can only be read or closed.
3. The sole dynamic status write follows the round trip and a top-level
   branch that returns on 101. Nonlocal jumps are rejected. The refusal
   function emits only a fixed error status and JSON. Thus no path relays
   101, and no pair of operations can form a raw bidirectional channel.

This is a specialized static proof. The Go parser, checker and library
contracts are trusted. It does not prove the route matcher, the HTTP library
implementation, worker credentials or SYS-02. The audit repeats the check
on the checkout and requires five source mutations to be rejected.

`ServeHTTP` reconstructs the upstream request as follows.

```text
upstreamURL = "http://docker" + p + (if r.URL.RawQuery != "" then "?" + r.URL.RawQuery else "")
req.Body    = nil
req.Headers = { "User-Agent": "vesper-docker-ro" }
              U (if r.Header.Get("Accept") != "" then { "Accept": r.Header.Get("Accept") } else {})
CheckRedirect = always return http.ErrUseLastResponse
DisableCompression = true
```

Response header allow-list (`passed`, `dockerro.go:133, 200-204`): `Content-Type`, `Api-Version`, `Docker-Experimental`, `Ostype`, `Server`, `Builder-Version`, `Swarm`, `Cache-Control`, `Pragma`. Each key is copied via single-value `resp.Header.Get(k)` only if non-empty. All other headers (including `Set-Cookie`, `Upgrade`, `Connection`, `Trailer`, `Transfer-Encoding`) are dropped.

For `!isStream(p)`, `ResponseController.SetWriteDeadline(now + 60 s)` is set before writing headers (`dockerro.go:205-208`).

Half-close grace cancellation (`dockerro.go:167-180`):

```text
ctx, cancel = context.WithCancel(context.WithoutCancel(r.Context()))
spawn watcher:
  select {
  case <-done: return
  case <-r.Context().Done():
      timer = After(Grace)           // DefaultGrace = 30 s
      select { case <-done: return; case <-timer: cancel() }
  }
```

This permits clients that half-close their write side immediately after sending a request (`socat`, `nc`) to receive the full reply up to `Grace`, while bounding stream slot retention after client disconnect to `Grace`.

## 5. Admission, peer identity and concurrency caps

State of the `limited` listener (`dockerro.go:246-337`):

```text
State_Limited:
  slots     : Nat            // 0 <= slots <= 64  (MaxConnections)
  streams   : Nat            // 0 <= streams <= 48 (MaxStreams)
  held      : Key -> Nat     // forall k: 0 <= held[k] <= 16 (MaxPerClient)
  rejecting : Nat            // 0 <= rejecting <= 16 (MaxRejecting)
```

For T-DRO-3 the [Go checker](../../../verification/control/capacity.go)
matches the listener, mutex, channel and release operations to the
[transition proof](../../../verification/models.py). The translation of the
restricted Go rules is trusted. The proof uses Go channel, mutex, defer and
Once semantics and one serial accept loop per HTTP server. An acquired
slot is pending in Accept, assigned to a connection, or being returned
after the peer count has dropped. A rejected connection keeps the pending
slot available to the next eligible peer. Stream and rejection tokens are
bounded independently, including during concurrent teardown.

The 16-place reserve describes capacity when the only assigned connections
are 48 streams and no connection is being torn down. It includes the slot
already waiting in Accept. An eligible client still needs a free place
under its own peer limit. This is a safety property. T-DRO-4 covers
progress and T-DRO-6 covers the peer identity boundary.

Peer identity function `peerKey(c)` (`peer_linux.go:14-41`, `dockerro.go:355-369`):

```text
peerKey(c) =
  if c is not *net.UnixConn                                        then ""
  else if SyscallConn() err \/ GetsockoptUcred() err \/ pid <= 0   then "unnamed"
  else if ReadFile("/proc/<pid>/cgroup") err                       then "gone"
  else if /proc/<pid>/cgroup matches first [0-9a-f]{64} as cid     then cid
  else "pid:" + decimal(pid)
```

Accept loop transitions (`dockerro.go:265-305`):

1. Block until `slots < 64`, increment `slots` (`slots' = slots + 1`).
2. Accept raw connection `c` from underlying listener; on error, decrement `slots` and return error.
3. Compute `k = peerKey(c)`:
   - If `k == ""`: return wrapped connection (no per-client cap).
   - If `k == "gone"` or `held[k] >= 16`: call `reject(c)` and loop (retaining the acquired global `slots` permit for the next `Accept`, without incrementing `held[k]`).
   - Otherwise: `held'[k] = held[k] + 1`; return `slotConn(c, k)` whose `Close()` executes `once`: `held'[k] = held[k] - 1` (deleting zero keys) and `slots' = slots - 1`.

Rejection transition `reject(c)` (`dockerro.go:306-337`):

- If `rejecting == 16` (non-blocking channel full): call `c.Close()` immediately (0 bytes written).
- Otherwise: `rejecting' = rejecting + 1`; spawn goroutine that sets a `2 s` read deadline, drains in `1024`-byte chunks while `seen < 16384` (up to `16 KiB + 1023 B`) until a tail of `len(tail) > 4` ends with `\r\n\r\n` or an error occurs (`dockerro.go:318-333`), sets a `2 s` write deadline, writes raw `HTTP/1.1 503 Service Unavailable` with `Connection: close` and JSON body, closes `c`, and decrements `rejecting`.

## 6. Supervisor privilege drop

Startup sequence (`shim/cmd/vesper-docker-ro/main.go:46-120`):

1. Poll `syscall.Stat(upstream)` every `200 ms` up to `300` attempts (`60 s`). Fail if not `S_IFSOCK`.
2. Group-0 refusal (`main.go`): require `st.Gid != 0`; otherwise exit 1 without creating the listening socket.
3. If `Lstat(listen)` succeeds and `Mode & ModeSocket != 0`, unlink `listen`. Bind Unix socket and `Chmod(listen, 0666)`.
4. Resolve the executable before changing credentials. If `Getuid() == 0`: execute in exact order `Setgroups([st.Gid])`, `Setgid(10040)`, `Setuid(10040)`, and assert `Setuid(0) != nil` (exit 1 if root can be regained).
5. Supervisor clears unlink-on-close (`SetUnlinkOnClose(false)`) and loops: `exec` self with `VESPER_DOCKER_RO_WORKER=<upstream>` and listener fd as fd 3 (`ExtraFiles`), sleeping `1 s` after any worker exit.
6. Each Linux worker requires a successful `prctl(PR_SET_DUMPABLE, 0, 0, 0, 0)`.
   Before adopting fd 3 it rechecks the upstream socket, real, effective and
   saved user and group IDs and the supplementary group. A mismatch or
   failed check terminates the worker, including on direct worker invocation.

[The worker checker](../../../verification/control/worker.go) inspects the
Linux service files and the only call to `dockerro.Serve`. It checks the
complete path from the kernel observations through the exit branch and
listener adoption. [Gobra checks the identity predicate](../../../shim/cmd/vesper-docker-ro/identity.go)
for arbitrary inputs. The supervisor ordering check is supplementary. The
proof applies independently to each serving worker, including restarts.
It trusts Linux credential and prctl semantics (TCB-3), the Go libraries
and stable Docker socket group (TCB-4), the pinned binary (TCB-6), and
the checker. A failed worker need not become available. This establishes
the identity at entry to service, not the eventual success of a restart.

## 7. Per-microVM vsock relay and `vesper-runc` swap

### 7.1 `dockersock/relay` (`relay/relay.go`, `relay/give_linux.go`, `backend/docker_linux.go`)

- `IsDockerd(src)` (`dockersock.go:29-35`): `src != ""` and `path.Clean(src) in {"/var/run/docker.sock", "/run/docker.sock"}`.
- Pre-check: `relay.Answers(ROSocket)` dials `/run/vesper/docker-ro.sock` with `2 s` timeout before starting.
- Safe bind: opens `<jailRoot>` with `O_PATH | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC` and binds `/proc/self/fd/<dirFD>/v.sock_1040` (immune to intermediate symlink swaps and the 108-byte `sun_path` limit).
- Safe chown/chmod (`give`, `give_linux.go:15-37`): opens socket with `O_PATH | O_NOFOLLOW | O_CLOEXEC`, verifies `Fstat` is `S_IFSOCK`, calls `Fchownat(fd, "", 10000, 10000, AT_EMPTY_PATH)` and `Chmod("/proc/self/fd/<fd>", 0600)`.
- Connection cap: non-blocking acquire on `slots` (`cap = 8`); if full, immediately `c.Close()`.
- Half-close state machine (`relay.go:106-139`):
  - Two copy directions run concurrently: `client -> upstream` (`clientDone`) and `upstream -> client` (`upDone`).
  - If `clientDone` arrives first: call `u.CloseWrite()` and wait for `upDone`.
  - If `upDone` arrives first: call `c.CloseWrite()` and start `1 s` timer (`upstreamCloseGrace`). If `clientDone` does not arrive before the timer fires, close both `c` and `u` and wait for `clientDone` to exit.
  - Only after both goroutines terminate does the relay release its slot in `slots`.

### 7.2 `vesper-runc` swap (`cmd/vesper-runc/main.go`, `runcwrap/`)

- Non-`create` subcommands `syscall.Exec("/usr/bin/runc", argv, env)` unchanged.
- On `create`: parses bundle path (default `"."`), verifies `Lstat(bundle/config.json)` is a regular file, replaces `"source"` with `"/run/vesper/docker-ro.sock"` on every entry of top-level `"mounts"` where `IsDockerd(source)` holds (preserving all other JSON fields verbatim), verifies `Stat("/run/vesper/docker-ro.sock")` is `ModeSocket`, writes `config.json.vesper.<pid>` preserving mode and `uid:gid`, and atomically renames over `config.json`.
- Any swap error is non-fatal and leaves the original `config.json` intact (under `TCB-3`, userns-remapped `vesper-runc` containers cannot open root/docker-group `/var/run/docker.sock`).

## 8. Proof obligations and known bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-DRO-1` | **Mutation exclusion**: no request forwarded to upstream `dockerd` uses a method outside `{GET, HEAD}`, carries a non-empty body, carries `Upgrade`, or targets a path outside `R_1 .. R_11` after canonicalisation. | Gobra / Z3 | `TCB-4` (`dockerd` HTTP framing agrees with Go `net/http`; `r.URL.EscapedPath()` equals path sent on wire), `TCB-6`. |
| `T-DRO-2` | **No protocol upgrade**: neither client-initiated `Upgrade` nor upstream `101 Switching Protocols` ever switches a connection to a raw bidirectional stream. | Go syntax and control flow | Steps 3 and 7 of Section 4; `TCB-4`. |
| `T-DRO-3` | **Bounded resource reservation**: `slots <= 64`, `streams <= 48`, `forall k != "": held[k] <= 16`, `rejecting <= 16`. Under maximum `/events` stream load alone (`streams == 48`, zero idle keep-alive finite connections), at least `64 - 48 = 16` connection slots remain available for finite requests (note: 4 collaborating non-stream clients holding `16` keep-alive connections each can still saturate all `64` slots, `dockerro.go:44`). | Go control flow and Z3 | TCB-4, TCB-6 and the listener assumptions above. |
| `T-DRO-4` | **Non-starvation of finite slots by gone stream clients**: once a client disconnects, its `/events` stream slot is released within `Grace` (`30 s`) and its per-microVM relay slot is released within `upstreamCloseGrace` (`1 s`) after upstream EOF. | TLA+ | `TCB-3`, `TCB-4` (kernel delivers EOF on peer close). |
| `T-DRO-5` | **Non-root worker invariant**: when started as System VM root (`Getuid() == 0`), the worker process executes with `euid = ruid = suid = 10040`, `egid = rgid = sgid = 10040`, supplementary groups `[docker_gid]` where `docker_gid != 0`, and successfully requests `PR_SET_DUMPABLE = 0` before serving. | Gobra / Go caller audit | `TCB-3`, `TCB-4`, `TCB-6` as detailed in section 6. |
| `T-DRO-6` | **Known bound (single-client bucket for unnamed peers)**: peers whose `SO_PEERCRED` fails share the `"unnamed"` bucket (`cap = 16`); a host process running outside any 64-hex container cgroup uses `"pid:<pid>"` (each distinct PID gets its own 16-slot bucket). | Model note | `peer_linux.go:25-41`; all microVM relays run inside the shim process (one PID per container shim, so each microVM's relay is bounded by both `RelayMaxConnections = 8` and `MaxPerClient = 16`). |
