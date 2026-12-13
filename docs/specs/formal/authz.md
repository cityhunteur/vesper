---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
---

# Formal specification: Docker authorisation plugin (`vesper-authz`)

This specification defines the complete request and response policy of `vesper-authz`, the Docker Engine authorisation plugin that mediates every request reaching `dockerd`. It is intended for Lean 4 or Verus (URI canonicalisation, allow-list soundness, fail-closed policy invariants) and TLA+ (create-to-start TOCTOU analysis and volume ownership isolation).

See [index.md](index.md) for notation and [security-model.md](../../security/security-model.md#tcb-axioms-and-adversary-classes) for `TCB-1` through `TCB-8` and `ADV-1` through `ADV-5`.

## 1. Scope and authoritative sources

| Component | Source files | Role |
|---|---|---|
| Plugin HTTP server | `shim/internal/authz/server.go` | Serves `/Plugin.Activate`, `/AuthZPlugin.AuthZReq`, `/AuthZPlugin.AuthZRes` on `/run/docker/plugins/vesper.sock` |
| Route allow-list and policy | `shim/internal/authz/policy.go` | Canonicalises URI, matches 32 routes, runs create/start/volume/build checks |
| Honesty checks | `shim/internal/authz/honesty.go` | Rejects `diff`, `export`, `cp`, `commit`, and `network connect/disconnect` where host state would diverge from microVM state |
| Default runtime reader | `shim/internal/authz/defaultruntime.go` | Reads `default-runtime` from `/etc/docker/daemon.json` per request (`D-140`) |
| Container store scanner | `shim/internal/authz/store.go` | Reads `config.v2.json` and `hostconfig.json` from `dockerd` data root |
| Share and source checks | `shim/cmd/vesper-authz/source_linux.go` | Checks `statfs` `FUSE_SUPER_MAGIC` (`0x65735546`) for virtiofs share paths |
| Volume ownership and cleanup | `shim/internal/volumes/volumes.go`, `volumes_linux.go` | Checks `Named(n)`, `Owned(n)`, `SweepRemoved()`, and `RemovePreserved(name)` |

Relied-on axioms: `TCB-3` (System VM Linux kernel), `TCB-4` (`dockerd` invokes `AuthZReq` before executing every external API call and `AuthZRes` after responses, and writes container metadata under `/var/lib/docker`), `TCB-6`.

## 2. Envelope, URI canonicalisation and route matching

Envelope guard (`server.go:16, 44-56`): reads at most `maxMessage + 1` bytes to detect overflow. Any plugin envelope exceeding `maxMessage = 4194304` bytes or failing JSON decode returns `{"Allow": false}` (fail closed).

The [T-AZ-1 checker](../../../verification/control/authz.go) matches the Go
syntax trees for the bounded read, decode, decision and reply against two
reviewable rules. It checks all Linux package files for other uses of the
route table. [The policy model](../../../verification/policy.py) compares
the ordered entries with this specification. Z3 checks the read and error
branches for every nonnegative input length, and dispatch for arbitrary
matcher and callback results, including overlapping matches. The translation
from each restricted Go rule to the model is trusted. The theorem assumes
Go's standard library semantics for HTTP, JSON, paths, regexps and encoding,
a faithful dockerd envelope, normal return of callbacks and logging, and
successful delivery of the reply. It establishes default denial under
TCB-4 and TCB-6. Callback correctness and side effects have separate targets.

Version prefix regex (`policy.go:99`): `VER_PFX = ^/v[0-9]+(\.[0-9]+)*(/|$)`.

`Decide(req)` (`policy.go:102-129`):

1. Parse `u, err = url.ParseRequestURI(req.URI)`. Deny if `err != nil || u.Host != "" || u.Scheme != "" || !HasPrefix(u.Path, "/")`.
2. Let `p = u.Path`. Deny if `path.Clean(p) != p` (rejects `//`, `.`, `..`, and non-root trailing `/`).
3. If `m = VER_PFX.FindString(p)` is non-empty, set `p = "/" + TrimPrefix(p, m)`. If `p == "/"`, deny.
4. Scan the 32 entries of `routes` in order. On the first entry where `req.Method` equals one complete method token in `rt.methods` and `rt.path` matches `p`, return `allow` if `rt.check == nil`, else `rt.check(u, req.Body)`.
5. If no entry matches, return `deny`.

### 2.1 Complete 32-entry allow-list (`policy.go:61-96`)

Every pattern is anchored as `^<pattern>$`. `seg` denotes `[^/]+`.

| # | Methods | Pattern | Check function | Source |
|---|---|---|---|---|
| 1 | `GET`, `HEAD` | `/_ping` | `nil` | `policy.go:61` |
| 2 | `GET` | `/(version\|info\|events\|system/df)` | `nil` | `policy.go:62` |
| 3 | `POST` | `/auth` | `nil` | `policy.go:63` |
| 4 | `GET` | `/containers/json` | `nil` | `policy.go:65` |
| 5 | `POST` | `/containers/create` | `checkCreate` | `policy.go:66` |
| 6 | `POST` | `/containers/prune` | `nil` | `policy.go:67` |
| 7 | `GET` | `/containers/<seg>/(json\|top\|logs\|stats\|attach/ws)` | `nil` | `policy.go:68` |
| 8 | `GET` | `/containers/<seg>/changes` | `checkContainerFiles("docker diff")` | `policy.go:69` |
| 9 | `GET` | `/containers/<seg>/export` | `checkContainerFiles("docker export")` | `policy.go:70` |
| 10 | `GET`, `HEAD`, `PUT` | `/containers/<seg>/archive` | `checkContainerFiles("docker cp")` | `policy.go:71` |
| 11 | `POST` | `/containers/<seg>/(start\|restart)` | `checkStart` | `policy.go:72` |
| 12 | `POST` | `/containers/<seg>/(stop\|kill\|pause\|unpause\|wait\|resize\|attach\|rename\|update\|exec)` | `nil` | `policy.go:73` |
| 13 | `DELETE` | `/containers/<seg>` | `nil` | `policy.go:74` |
| 14 | `POST` | `/exec/<seg>/(start\|resize)` | `nil` | `policy.go:75` |
| 15 | `GET` | `/exec/<seg>/json` | `nil` | `policy.go:76` |
| 16 | `POST` | `/commit` | `checkCommit` | `policy.go:77` |
| 17 | `GET` | `/images/(json\|search\|get)` | `nil` | `policy.go:79` |
| 18 | `POST` | `/images/(create\|load\|prune)` | `nil` | `policy.go:80` |
| 19 | `GET` | `/images/.+/(json\|history\|get)` | `nil` | `policy.go:81` |
| 20 | `POST` | `/images/.+/(push\|tag)` | `nil` | `policy.go:82` |
| 21 | `DELETE` | `/images/.+` | `nil` | `policy.go:83` |
| 22 | `GET` | `/distribution/.+/json` | `nil` | `policy.go:84` |
| 23 | `POST` | `/build` | `checkBuild` | `policy.go:85` |
| 24 | `POST` | `/build/prune` | `nil` | `policy.go:86` |
| 25 | `GET` | `/networks` | `nil` | `policy.go:88` |
| 26 | `POST` | `/networks/(create\|prune)` | `nil` | `policy.go:89` |
| 27 | `GET`, `DELETE` | `/networks/<seg>` | `nil` | `policy.go:90` |
| 28 | `POST` | `/networks/<seg>/(connect\|disconnect)` | `checkNetworkMember` | `policy.go:91` |
| 29 | `GET` | `/volumes` | `nil` | `policy.go:93` |
| 30 | `POST` | `/volumes/create` | `checkVolumeCreate` | `policy.go:94` |
| 31 | `POST` | `/volumes/prune` | `nil` | `policy.go:95` |
| 32 | `GET`, `DELETE` | `/volumes/<seg>` | `nil` | `policy.go:96` |

All other Docker routes (including Swarm `/swarm`, `/services`, `/nodes`, `/secrets`, `/configs`, `/plugins`, and `POST /session` BuildKit hijack when unrouted) are denied by default.

## 3. Auxiliary predicates

### 3.1 `DefaultRuntime()` (`defaultruntime.go:10-32`)

Reads `/etc/docker/daemon.json` and decodes `{"default-runtime": *string}`:
- Any `os.ReadFile` error (including `ENOENT` when `/etc/docker/daemon.json` is missing) or JSON parse error returns an error and causes callers (`checkCreate`, `checkBuild`) to fail closed (`defaultruntime.go:18-27`).
- A present, valid JSON file with omitted, `null`, or `""` `"default-runtime"` yields `"runc"` (`defaultruntime.go:28-30`).

### 3.2 Store resolution (`store.go:20-160`)

- `StoreRoots()`: glob `/var/lib/docker/[0-9]*.[0-9]*/containers` if non-empty, else `["/var/lib/docker/containers"]`.
- `readStore()`: reads `config.v2.json` and `hostconfig.json` in each container subdirectory; `ENOENT` skips that subdirectory; any other read or JSON error fails closed. If no root exists, returns `errNoStore`.
- For each stored container `c`:
  - `c.started <=> StartedAt != "" && !HasPrefix(StartedAt, "0001-01-01")`.
  - `c.volumes = { m.Name | m in MountPoints, m.Type == "volume", volumes.Named(m.Name) }`.
- `resolveContainer(ref, all)`: trims leading `/`, then matches in strict precedence: (1) exact `c.id == ref`, (2) exact `c.name == ref`, (3) unique prefix `HasPrefix(c.id, ref)` when `ref != ""`. Multiple prefix matches yield `found = false`.
- `joinsVesper(option, mode)` (`store.go:143-160`): if `HasPrefix(mode, "container:")`, fails closed if `readStore()` returns any error (including `errNoStore`), if target is not found, or if target has `runtime == "vesper"`.

### 3.3 Volume and share predicates

- `volumes.Named(n)` (`volumes.go:36-47`): `n` matches `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$` AND does NOT match `^[0-9a-f]{64}$`.
- `volumes.Owned(n)` (`volumes.go:88-114`, `volumes_linux.go:10-19`): computes `<gen> = "%x-%x-%x"` from `statx(AT_SYMLINK_NOFOLLOW, STATX_BTIME | STATX_INO)` on the dockerd volume directory and checks `Lstat("/var/lib/vesper/state/microvm/volumes/<n>@<gen>.ext4") == nil`. Errors fail closed.
- `OnShare(p)` (`shim/cmd/vesper-authz/source_linux.go:10-25`): checks `statfs.Type == 0x65735546` (`FUSE_SUPER_MAGIC`) on `path.Clean(p)` or its deepest existing ancestor.
- `MissingSourceOK(p)` (`shim/cmd/vesper-authz/source_linux.go:27-40`): returns `(exists, creatable bool)` where `exists <=> Lstat(p) == nil` (note: true for a dangling symlink) and, if `!exists`, `creatable` checks `FUSE_SUPER_MAGIC` on the deepest existing ancestor starting at `filepath.Dir(p)`. `bindProblem` allows iff `exists || creatable`.
- `vesperVolumeProblem(n)` (`policy.go:363-388`):
  1. Deny if `Anonymous(n)` or `!Named(n)`.
  2. Call `owned, err = volumes.Owned(n)`: deny on error; if `owned == true`, **return allow immediately without reading the container store** (`policy.go:374-376`).
  3. Call `all, err = readStore()`: deny if `err != nil && !errors.Is(err, errNoStore)` (`errNoStore` is allowed, `policy.go:378`).
  4. Deny if any stored container `c` with `c.runtime != "vesper"` has `n in c.volumes`.

## 4. Per-route decision predicates

### 4.1 `checkCreate(u, body)` (`policy.go:278-352`)

Evaluated in order; the first failing condition denies the request:

1. Require `len(body) > 0` and valid JSON. A `nil` `HostConfig` defaults to `{}`.
2. Require `h.UsernsMode == ""`.
3. Resolve effective runtime `rt = h.Runtime` if non-empty else `DefaultRuntime()` (deny on error).
4. Require `rt in {"vesper-runc", "runc", "vesper"}`.
5. For each `m in {h.NetworkMode, h.PidMode, h.IpcMode}`: require `joinsVesper(m) == ""`.
6. If `rt == "vesper"`, run `checkVesperCreate` (`policy.go:197-274`):
   - Require `!h.Privileged`, `len(h.Devices) == 0`, `len(h.DeviceRequests) == 0`, `!h.ReadonlyRootfs`, `len(h.VolumesFrom) == 0`.
   - For each `b in h.Binds` with `src = Cut(b, ":").before`:
     - If `!HasPrefix(src, "/")`: require `vesperVolumeProblem(src) == ""` and increment `named`.
     - Else: require `OnShare(src) || dockersock.IsDockerd(src)`.
   - For each `m in h.Mounts`:
     - `EqualFold(m.Type, "volume") && m.Source == ""`: require `m.VolumeOptions == nil || (m.VolumeOptions.Subpath == "" && m.VolumeOptions.DriverConfig == nil)`.
     - `EqualFold(m.Type, "volume") && m.Source != ""`: require `m.VolumeOptions == nil || m.VolumeOptions.Subpath == ""`, `vesperVolumeProblem(m.Source) == ""`, and increment `named`.
     - `EqualFold(m.Type, "bind")`: require `OnShare(m.Source) || dockersock.IsDockerd(m.Source)`.
     - Any other `m.Type` (including `tmpfs` mount specs): deny. (`HostConfig.Tmpfs` remains allowed.)
   - Require `named <= 8` (`volumes.Max`).
   - Require `h.NetworkMode != "host"` and `!HasPrefix(h.NetworkMode, "container:")`.
   - Require `h.PidMode, h.IpcMode, h.UTSMode in {"", "private"}`.
   - In `NetworkingConfig.EndpointsConfig`: require `len <= 4` (`vesperNetworksMax`) and no key equal to `"host"`.
   - Query `p = u.Query().Get("platform")`: require `p == "" || HasPrefix(p, "linux/arm64")`.
7. Require `h.VolumeDriver in {"", "local"}`.
8. If `rt != "vesper"`, run `otherRuntimeVolumeProblem(h)` (`policy.go:410-461`):
   - For every non-`/` bind source and every non-empty `volume` mount source `n`: deny if `volumes.Owned(n)` (or error) or if any stored `vesper` container lists `n in c.volumes` (`errNoStore` allows when `len(h.VolumesFrom) == 0`, `policy.go:431`).
   - For every `vf in h.VolumesFrom` with `ref = Cut(vf, ":").before`: deny if store unreadable (including `errNoStore`), `!found`, `c.runtime == "vesper"`, or any `n in c.volumes` satisfies `volumes.Owned(n)`.
9. For every `Binds` source `src` and every `bind` `Mounts` source `src`, run `bindProblem(src)` (`policy.go:527-550`):
   - If `!HasPrefix(src, "/")`: allow (handled as named volume).
   - Deny if `path.Clean(src) != src`.
   - Deny if `src` matches `^/var/lib/docker/(?:[0-9]+\.[0-9]+/)?volumes(?:/|$)` (`TD-108`).
   - Allow if `dockersock.IsDockerd(src)`.
   - Deny if `src in {"/run/vesper/docker-ro.sock", "/var/run/vesper/docker-ro.sock"}` (`BUG-04` fix, `policy.go:542-544`).
   - Allow iff `MissingSourceOK(src)`.
10. For every `m in h.Mounts` where `m.VolumeOptions != nil && m.VolumeOptions.DriverConfig != nil`: require `Name in {"", "local"}` and `len(Options) == 0`.

### 4.2 `checkStart(u, _)` (`SEC-04`, `policy.go:463-515`)

1. Extract `ref` from `/containers/([^/]+)/(?:start|restart)$`; deny if no match.
2. Read store: `errNoStore` allows; any other store error denies.
3. Resolve `c, found = resolveContainer(ref, all)`:
   - If `!found`: if ANY stored container with `runtime != "vesper"` holds an owned (or unreadable) vesper volume, deny (guards concurrent rename race); otherwise allow.
   - Re-check `joinsVesper` on `c.networkMode`, `c.pidMode`, `c.ipcMode` (`SEC-04`, guards target rename onto a `vesper` container between create and start).
   - If `c.runtime == "vesper"`: re-check `vesperVolumeProblem(n)` for every `n in c.volumes`.
   - If `c.runtime != "vesper"`: deny if `vesperVolumeOf(c.volumes)` reports an owned volume or error.

### 4.3 `checkVolumeCreate`, `checkBuild`, honesty checks and `AuthZRes`

- `checkVolumeCreate(_, body)` (`policy.go:552-567`): deny if empty body, invalid JSON, `Driver not in {"", "local"}`, or `len(DriverOpts) != 0`.
- `checkBuild(u, _)` (`COR-04`, `policy.go:573-595`):
  1. Resolve `rt = DefaultRuntime()`; deny on error.
  2. If `rt == "vesper"`, deny (legacy builder `RUN` commits miss microVM root-drive writes; direct user to BuildKit builder microVM).
  3. Otherwise require every `version` query param in `{"", "1"}` and every lowercased `networkmode` query param in `{"", "default", "bridge", "none"}`.
- Honesty helper `vesperContainer(op, ref, filesOnly)` (`honesty.go:31-58`):
  - If `ref == ""` or `errNoStore`, allow. Store read error denies.
  - If `!found || c.runtime != "vesper"`, allow.
  - If `filesOnly && !c.started`: allow iff `len(c.volumes) == 0` AND `!DriveExists(c.id)` (`Lstat("/var/lib/vesper/state/microvm/drives/<id>.ext4") != nil`, `COR-03`); else deny.
  - Otherwise (`!filesOnly || c.started`): deny.
- Honesty routes (`honesty.go:71-106`):
  - `docker diff`, `docker export`, `docker cp`: `vesperContainer(op, containerRef(u), filesOnly=true)`.
  - `docker commit`: `vesperContainer("docker commit", u.Query().Get("container"), filesOnly=true)`.
  - `docker network connect|disconnect`: deny on empty or invalid JSON body; `vesperContainer(op, body.Container, filesOnly=false)` (denies every `vesper` container, started or stopped).
- `AuthZRes` cleanup (`COR-01`, `server.go:67-105`, `volumes.go:148-206`):
  - Always replies `{"Allow": true}`.
  - When `200 <= ResponseStatusCode < 300`:
    - Cleans path, strips `VER_PFX`.
    - Matches `POST /volumes/prune` (`name = ""`) or `DELETE /volumes/<seg>` (`name = <seg>`).
    - Calls `volumes.SweepRemoved()` (unlinks `<n>@<gen>.ext4` iff its dockerd volume dir no longer exists AND `st_nlink == 1`; never moves to `.preserved/`).
    - If `name != ""`, also calls `volumes.RemovePreserved(name)` (unlinks matching `.preserved/<name>@*.ext4` with `st_nlink == 1`).

## 5. Proof obligations and known TOCTOU bounds

| ID | Statement | Proof engine | Preconditions / bounds |
|---|---|---|---|
| `T-AZ-1` | **Default-deny soundness**: any request whose canonicalised `(method, path)` is not matched by entries 1..32, whose URI has a scheme, host or uncleaned path, or whose plugin envelope is invalid JSON or exceeds 4 MiB, yields `Allow = false`. | Go control flow and Z3 | `TCB-4` (`dockerd` forwards verbatim request URI and method), `TCB-6` and §2. |
| `T-AZ-2` | **No host-bind or raw-volume escape for `vesper` containers**: no `checkCreate` with effective runtime `"vesper"` permits a bind mount outside `{OnShare, IsDockerd}`, a `volumes/_data` host bind (`TD-108`), a direct bind of `docker-ro.sock` (`BUG-04`), privileged mode, host devices, `network=host`, or `container:` namespace sharing. | Lean 4 | Combined steps 5, 6, and 9 of Section 4.1. |
| `T-AZ-3` | **Runtime-class volume disjointness (sequential)**: under sequential API execution, no named volume is simultaneously owned by a `vesper` container and mounted by a `vesper-runc` or `runc` container. | TLA+ | Sequential `create`/`start`; see TOCTOU bound 2 below for concurrent starts. |
| `T-AZ-4` | **Known TOCTOU 1 (rename race on unresolved `checkStart`)**: if a container is renamed and started before `config.v2.json` flushes, `resolveContainer` returns `!found`. `checkStart` fails closed if any non-vesper container holds an owned volume, but falls through to allow if none does (relying on `dockerd` 404 or assuming no concurrent namespace-join rename). | Model note | `policy.go:480-493`. |
| `T-AZ-5` | **Known TOCTOU 2 (concurrent `vesper` vs `vesper-runc` start)**: `vesper-authz` does not acquire `/var/lib/vesper/state/microvm/drives/.admit`; a racing `vesper` start can seed a volume image concurrently with a `vesper-runc` `checkStart` (mitigated at `create` time if both containers existed then). | Model note | `docs/security/threat-model.md`. |
| `T-AZ-6` | **Known TOCTOU 3 (advisory `OnShare`)**: `vesper-authz`'s `statfs` check is advisory; confinement is enforced by shim symlink resolution (`bundle.CheckDocker`, `shares.MakePlan`) and `vesper-unfs` `openat2(RESOLVE_NO_SYMLINKS \| RESOLVE_NO_XDEV)`. | Model note | See [unfs-shares.md](unfs-shares.md). |
| `T-AZ-7` | **Known bound (implicit restart policies and 1 MiB body omission)**: `dockerd` does not invoke `AuthZReq` on automatic restart-policy restarts (mitigated by enforcing volume disjointness at `create` across all stored containers) and omits `RequestBody` when `>= 1 MiB` or non-JSON (mitigated by failing closed on empty body in `checkCreate`, `checkVolumeCreate`, `checkNetworkMember`). | Model note | `policy.go:26, 276, 358`. |
