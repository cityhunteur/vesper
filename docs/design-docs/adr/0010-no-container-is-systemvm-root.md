---
status: accepted
owner: cityhunteur
last_reviewed: 2026-12-11
---

# 0010. No container is root on the System VM: dockerd remaps every container to an unprivileged user namespace

Date: 2026-11-14. Supersedes: none. Superseded by: none. Amended by: [ADR 0011](0011-docker-containers-in-microvms.md), `D-122` (BuildKit microVM), `D-127` (`vesper-docker-ro`), `D-140` (`vesper` default runtime). Revised on acceptance after an llm-council design review
(`run/GH-194/council-adr0010.md`: 2 High, 9 Medium, 4 Low) and accepted by the owner with those fixes (D-035).

## Context and problem

On 2026-11-14 the owner put one more actor inside ADR 0009's threat model (D-034): a container that is given the
System VM's root, for example `docker run --privileged --pid=host -v /:/host …`. Until then `docs/security/threat-model.md`
called that container "outside the boundary".

Today dockerd in the System VM grants what the client asks for. Such a container is root on the System VM. It can
enter any namespace, so a share server's private network namespace (ADR 0009) does not keep it out. It can also
trace a share server, read a Firecracker process's memory and load kernel modules. No part of the share design can
stop a process that is root on the same kernel. The only defence is that no container becomes that root.

The requests come from a process of the same user on macOS, which the threat table trusts. The actor here is the
workload inside the container, which the user may not trust, and which must not gain the System VM by being started
with broad flags.

Two spikes on the live System VM (dockerd 28.3.3, kernel 6.12.115-virt) measured what `userns-remap` does there.
The second (`run/GH-194/spike2/out.txt`) ran each probe once and kept its exit status; the table cites it. The first
(`run/GH-160/spike-userns-remap/out.txt`) is kept as history: three of its probes did not test what they claimed.

| Request, always with `-v /:/host` | With `userns-remap` |
|---|---|
| default capabilities | a root-only file under `/run`, the disk, `/dev/kvm`, `/dev/vsock`, the Docker and containerd sockets: all denied; `setns` into a namespace bound under `/run`: denied |
| `--cap-add ALL`, seccomp and AppArmor unconfined | the same denials; `modprobe nbd` denied (`lsmod` before and after agrees); `sethostname` changes the container's own name only |
| `--uts=host`, `--cgroupns=host`, `--security-opt systempaths=unconfined`, each with all capabilities | accepted; cannot set the System VM's hostname, cannot write the cgroup tree, cannot `mknod` |
| `--device /dev/kvm`, `--device /dev/vsock` | accepted; the node belongs to an unmapped uid and cannot be opened |
| `--privileged`, `--pid=host`, `--network=host` | dockerd refuses the request |
| `--ipc=host` | the container fails to start (runc cannot mount `mqueue`) |
| `docker build` with the legacy builder | build steps run remapped |
| `-v <macOS share>:/s` | reads a `0600` file, writes, and `:ro` stays read-only |
| `--userns=host` | **root on the System VM again**: it read the root-only file |

What a remapped container can still do, from the same run:

- **Read another container's named volume** through `/host/var/lib/docker/100000.100000/volumes/…`, because every
  container shares one mapping.
- **Read world-readable state:** `/run/vesper/microvm`, `/var/lib/vesper/workloads` and `/var/log/docker.log`.
- **Read and write every macOS share** it is given a path to. The System VM's virtio-fs mounts do not check the
  caller's uid.
- **Make the kernel load a link-type module** (`ip link add … type ifb` loaded `ifb`), and open `/dev/net/tun`,
  which gives it devices in its own network namespace only.

Not measured: whether an unconfined container can connect a vsock socket. The spike's connects to CIDs 1, 2 and 3
failed, but its output does not show whether the socket or the connect failed. BuildKit (`/session`, `/grpc`) was
not measured either: the System VM has no `buildx`.

## Decision

We will run dockerd in the System VM with `userns-remap`, so that every container's root is an unprivileged uid on
the System VM, and we will refuse every Docker API request that is not known to stay inside that mapping.

1. **Remapping is the default and the only mode a normal boot has.** The overlay creates the `dockremap` user and
   its subordinate ranges and sets `userns-remap` in dockerd's configuration.

2. **A default-deny authorisation plugin.** Vesper owns it: a Go program in this repository, standard library only,
   on dockerd's `--authorization-plugin` interface.
   - It parses the request URI, rejects non-canonical paths (`..`, `.`, `//`, `%`, `\`) rather than cleaning and
     matching them, strips the API version prefix, and looks the method and path up in an allow-list
     (`shim/internal/authz/policy.go`). A request that is not listed is refused. Swarm, services, nodes, tasks,
     secrets, configs and managed plugins are not listed. A route joins the list only with a test that shows it cannot
     start an unmapped container; BuildKit's `/session` and `/grpc` stay outside the list, and under
     `default-runtime=vesper` legacy `POST /build` is also refused with guidance to use `BUILDX_BUILDER=vesper`
     (`COR-04`, `D-140`).
   - **Container create is refused unless the plugin can read it.** dockerd passes a body to a plugin only when
     it is JSON, has a declared length and is under 1 MiB, yet dockerd itself decodes any body. So the plugin
     refuses a create with no body, decodes the body with Go's `encoding/json` into a struct with dockerd's field
     names (the same case-insensitive, last-key-wins rules dockerd applies), and refuses unless
     `HostConfig.UsernsMode` is empty.
   - **Additional create, start, and response rules:**
     - Allowed runtimes are `vesper` (default since `D-140`), `vesper-runc`, and `runc`; any other runtime is refused
       (amended by ADR 0011).
     - Volume driver options, and drivers other than `local`, are refused on volume create and on a container's mounts.
       Direct bind mounts of `/var/lib/docker/(?:[0-9]+\.[0-9]+/)?volumes(?:/|$)` (`TD-108`) and direct bind mounts of
       `/run/vesper/docker-ro.sock` or `/var/run/vesper/docker-ro.sock` are refused on all runtimes.
     - `checkStart` re-checks `container:*` namespace joins and volume runtime-affinity rules at container start and
       restart (`SEC-04`).
     - `AuthZRes` runs volume cleanup / `.preserved/` discard on `DELETE /volumes/<name>` (`COR-01`).
   - **No directory is made for a container on the System VM.** dockerd creates a missing bind source and gives
     it to container root. The plugin refuses a bind whose source does not exist unless it lies inside a shared
     macOS directory.
   - **Fail closed.** dockerd refuses every request when the plugin does not answer. The plugin is an OpenRC
     service under `supervise-daemon`, started before dockerd, which removes a stale socket before it binds;
     `vesper-services` waits for its activation before it starts dockerd.
   - It logs each refusal (method, path, reason; never a body) to a bounded log.

3. **What `docker run` no longer accepts** is stated to the user: `--privileged`, `--pid=host`, `--network=host`,
   `--ipc=host` and `--userns=host` fail. `--cap-add`, `--device` and `--security-opt` are accepted and give
   nothing on the System VM beyond what the list above measures.

4. **Vesper's own callers of a privileged container change.** There are four:
   - `vesper-microvm test-share-reach` (the share-network suite) uses `--cap-add ALL --security-opt
     seccomp=unconfined` on the bridge; its host-network row becomes "refused by dockerd".
   - `scripts/systemvm/data-disk-suite.sh` uses new read-only `vesper-data` verbs over the agent.
   - `scripts/systemvm/upstream-suite/run.sh` (two calls) runs in the unmapped boot below.
   - No general root shell is added to the agent. Diagnosis uses the agent's named verbs and the serial console.

5. **One unmapped boot, for the upstream Firecracker suite only.** That suite needs `/dev/kvm` and real root in
   containers.
   - The switch is a kernel command-line token, `vesper.containers=unmapped`. The runner already writes a
     temporary launch config for its boot; the token goes in that config's command line, so it lasts one boot and
     nothing inside the System VM can set it.
   - **Its own data disk.** Each data disk records the mode of the first dockerd that used it (`mapped` or
     `unmapped`). A boot in the other mode does not start dockerd and says why in `HEALTH`. The suite gets a
     separate disk image. A normal disk therefore never runs unmapped, and old containers with a restart policy
     never start as root.
   - The runner keeps its saved launch config outside every shared directory. Today it sits in a directory shared
     read-write into the suite's boot.
   - The launcher prints the mode it booted with; `HEALTH` repeats it from inside as a cross-check. A test shows
     that `make systemvm-up` after a suite run is remapped.
   - `docs/security/threat-model.md` states that ADR 0009's host-root row does not hold in that boot.

6. **Private state is not readable by other uids.** The work inventories what Vesper writes under `/run/vesper`,
   `/var/lib/vesper` and `/var/log` (console logs, workload records, leases, launch records) and creates each as
   owner-only, including on log rotation. Tests bind both the directory and a single file into a container.

7. **vsock.** The agent and the other vsock listeners refuse a peer that is not the macOS host (CID 2), and the
   `vsock_loopback` module is blocked from loading. A test with an unconfined container connects to CIDs 1, 2 and
   the System VM's own.

8. **Existing Docker data is not adopted silently.** dockerd keeps a separate store per mapping, so images, named
   volumes and stopped containers from before the change are invisible afterwards. Images are rebuilt or pulled.
   Volumes are data: `vesper-data legacy status` counts them, `HEALTH` and `make docker-up` report a populated old
   store, and `vesper-data legacy import-volume NAME` copies one into the new store with its ownership shifted.
   The old store is never deleted without the owner's approval; `vesper-data legacy delete --yes` deletes it once
   approved (D-041), and keeps the remapped stores. Going back to an older build shows the old store
   and none of the writes made since; the release note says so.

## What this guarantees, and what it does not

- **Guaranteed:** no container, whatever flags started it, is root on the System VM. It cannot enter a microVM's
  share namespace, signal or trace a share server, read root-owned microVM state, or reach the Docker, containerd
  or agent endpoints.
- **Not guaranteed: isolation between containers.** They share one mapping and one kernel. A container given `/`
  reads other containers' volumes and every macOS share. That is Docker's model, and a microVM per container
  (GH #53) is the answer to it.
- **Not a kernel boundary.** A remapped container reaches more of the kernel with capabilities in its own
  namespace. A kernel exploit stays the risk that GH #53 answers.

## Alternatives considered

- **Refuse the dangerous flags and keep containers in the host user namespace.** Smaller, and containers are
  otherwise unchanged. A missed field gives root back; with remapping a missed field yields uid 100000.
- **Rootless dockerd.** The daemon itself runs unprivileged, so `--userns=host` and `--privileged` mean the
  daemon's own namespace and no plugin is needed. It brings new runtime dependencies (RootlessKit and a user-mode
  network stack), routes all container networking through them, which the port relay, DNS and Compose suites would
  have to be proven on again, and loses cgroup limits without delegation. It is the fallback if the plugin's
  allow-list proves unmaintainable.
- **A microVM per container (GH #53).** The strongest boundary. It depends on the shares ADR 0009 builds, so
  GH #160 could not close first.
- **Keep the actor out of scope,** as Docker does for `--privileged`. Rejected by the owner (D-034).
- **A second System VM for runc containers.** Doubles the memory, image store and share plumbing.
- **Sysbox,** which confines `--privileged` in a user namespace: a new runtime with a kernel contract of its own.
- **Patch dockerd to drop the `host` user-namespace mode.** No plugin, at the cost of carrying a fork.

## Rationale and consequences

Remapping moves the guarantee from "we listed every dangerous request" to "a container's root is not the System
VM's root", which the kernel enforces for requests we did not think of. The plugin closes the one switch that
turns remapping off, and it is default-deny so that a new Docker route is refused until someone tests it.

- **Compatibility cost.** dockerd refuses `--privileged` under remapping; it does not confine it. Docker-in-Docker
  and tools that mount filesystems do not run on the Docker path, and neither does `--network=host`. Routes outside
  the allow-list (Swarm, managed plugins, at first BuildKit) fail. Each is a recorded deviation.
- **Every Docker call passes through the plugin** twice (request and response). Its latency and its behaviour
  while dockerd or the plugin restarts are measured in the work, not assumed.
- **The Vesper runtime (`ADR 0011`, `D-140`).** Originally only `ctr` reached `io.containerd.vesper.v2`; since
  ADR 0011 and `D-140`, `vesper` is `dockerd`'s default runtime on persistent data-disk boots, with `vesper-runc` and
  `runc` allowed as explicit runtimes. The containerd socket and its other namespaces remain outside remapping and stay
  root-only.
- **ADR 0009's condition 3** is then tested with the broadest request Docker accepts.

Found while building it (2026-11-14):

- **Ownership on shares flickered (TD-062, resolved 2026-11-15).** The share reports the asking uid as each file's
  owner and the System VM caches that for about a second across uids. Container root is no longer the System VM's
  root, so after dockerd resolved a bind at container start, or the host-edit replay touched a file, a container
  saw it as owned by `nobody` for up to a second, and `chmod`, `touch` and `git` could fail. `vesper-runc` asks the
  share for each bind source again as the container's uid after `runc create`, and the replay runs as container root
  with `CAP_FOWNER` only (D-036, [security-model.md](../../security/security-model.md)); `vesper` microVMs mount
  shares over `vesper-unfs` (`ADR 0009`).
- Compose, published ports, the cross-architecture path and the DNS suite (`vesper-dns`, `D-117`) pass unchanged.
- An unconfined remapped container can make a vsock socket; its connects reach no listener.

Still unknown: whether BuildKit builds stay mapped, and so whether `/session` and `/grpc` can join the allow-list.
Since TD-107 (D-122) the question does not block `docker build`: see "BuildKit in a microVM" below.

## BuildKit in a microVM (TD-107, D-122)

dockerd's own BuildKit stays refused. A build that needs BuildKit goes to a `buildkitd` that is not dockerd's:

- `make docker-builder-up` starts the container `vesper-buildkit` with the `vesper` runtime (ADR 0011), from the
  rootless BuildKit image, pinned by digest. `buildkitd` and every build step are processes of that microVM's guest,
  under a user that is not root there. Nothing of a build runs on the System VM, mapped or not.
- The Docker CLI reaches it through `docker exec` (buildx's `remote` driver with the endpoint
  `docker-container://vesper-buildkit`), a route the plugin already allows and checks. No socket is added on the
  Mac or in the System VM, and the builder publishes no port.
- A built image comes back through the CLI and `POST /images/load` (`default-load`), as `docker load` does. The
  build context goes the other way through the same `docker exec` stream.
- The build cache is the named volume `vesper-buildkit-state`, a drive of the microVM (D-120).
- The guest loads the `overlay` filesystem for every Docker task, because a workload cannot load a module. Without
  it BuildKit copies the root of an image for each step (measured: 107 s for a `WORKDIR` step on a Go image, and a
  4 GiB drive full after three stacks).
- The container runs with `seccomp=unconfined`, `apparmor=unconfined` and `--oci-worker-no-process-sandbox`, which
  rootless BuildKit needs. They widen what a build step can do to the builder's own guest (it can signal
  `buildkitd`), not to the System VM: the boundary of a `vesper` container is its microVM.

Rejected:

| Alternative | Why not |
| --- | --- |
| Allow `/session` and `/grpc` for dockerd's BuildKit | The plugin cannot read a hijacked gRPC stream, so it could not refuse a build on the host network or an entitlement; and a build step would be a process of the System VM |
| buildx's `docker-container` driver | It creates its container with `--privileged` and `--userns=host`, which this ADR and ADR 0011 refuse |
| Rootful `buildkitd` with `--privileged` in the microVM | It needs the `vesper` runtime to accept `--privileged`; rootless works without that change |
| A TCP or Unix socket for `buildkitd` on the Mac | A new host-visible socket to secure and keep; `docker exec` adds none |

Limits: plain `docker build` uses the builder only with `BUILDX_BUILDER=vesper` in the environment (the Docker CLI
gives it the Docker context's builder otherwise); `docker compose build` and `docker buildx build` follow
`docker buildx use`, which `docker-builder-up` runs. The builder's memory is booked while it runs (2 GiB by default,
so the System VM needs more than its default 2 GiB). Its cache drive is 8 GiB (TD-108). One builder serves all
builds, so two builds share a guest and a cache: a builder is one trust domain, and a build that is not trusted
needs a builder and a cache volume of its own (`VESPER_BUILDER`, `VESPER_BUILDER_CONTAINER`,
`VESPER_BUILDER_VOLUME`).

## A read-only view of Docker's API for a container (TD-110, D-127)

A container that binds `/var/run/docker.sock` (Traefik's Docker provider, Portainer, a dashboard) had no API on any
runtime: `vesper` refused the bind, and under `vesper-runc` the socket mounted and the remapped container could not
open it. The owner decided on 2026-12-04 (D-127) that such a container gets a read-only view, and not Docker's API.

- **The view.** `vesper-docker-ro` (`shim/internal/dockerro`) listens on `/run/vesper/docker-ro.sock` in the System
  VM. It passes these requests to dockerd's socket and answers every other disallowed method/path/Upgrade request with
  `403`, requests carrying a body with `400`, upstream transport errors with `502`, and concurrency-cap exhaustion with
  `503` (so no disallowed request reaches dockerd): `GET` or `HEAD /_ping`; `GET /version`, `/info`, `/events`, `/containers/json`,
  `/containers/<name>/json`, `/networks`, `/networks/<name>`, `/images/json`, `/volumes`, `/volumes/<name>`; each also
  with a `/v<N.M>` prefix. A name is dockerd's own pattern for one, so it holds no `/`. The path is checked as it was
  sent: one with a `%`, a `\`, a dot segment or a doubled slash is refused (`403`). A request with a body (`400`) or an `Upgrade`
  header (`403`) is refused. The request to dockerd is a new one, built from the checked path and the query; of the client's
  headers only `Accept` goes with it. After a refusal the view closes the connection. A client that closes its
  sending side after its request still gets the reply, for up to 30 s after that end of input; an events stream
  whose client has gone is ended then too, or sooner when an event cannot be written. So an events reader that
  closes its sending side and keeps reading loses the stream after 30 s; Docker's clients do not do that.
- **What is not in it.** Nothing that changes state; no `logs`, `attach`, `exec`, `top`, `stats`, `changes`,
  `archive` or `export` of a container; no image content; no swarm, secret, config, plugin, build or session route.
- **What it still shows.** The configuration of every container on this daemon, with its environment and labels,
  the Mac paths of its binds and the output of its health checks (`State.Health.Log`); the events of the daemon,
  which carry the command line of every `docker exec`; the daemon's own configuration (`/info`); and the lists of
  images, networks and volumes. All of it to any container that was created with the bind. The owner
  accepted this; do not give the bind to a container you would not show those to.
- **Who runs it.** The service makes its socket as root (mode `0666`: a container's root is a remapped user in the
  System VM, and the view is the same for all), then runs as a user of its own (uid and gid 10040, shared with no other service) with dockerd's group as its only
  group and no capability. That parent process holds the socket and starts a worker of the same program (which sets
  `PR_SET_DUMPABLE=0` before serving) and restarts it if it exits: a container under `vesper-runc` has the socket's
  file bound, and a new socket under the same name would be a file it cannot see. If the service itself is restarted, such a container must be restarted
  to get the view back; a `vesper` container need not be. That group opens dockerd's socket, so the filter is the boundary, as the plugin is for the Mac's
  clients. dockerd still puts each passed request to the plugin. At most 64 connections are served at once, of which at most 48 are events streams (the next gets `503`), and at most 16 for one client (a container's control group, or a microVM's relay; D-129); a reply
  that is not a stream must be taken within 60 s. The service does not start when dockerd's socket belongs to
  group 0, and it never follows a redirect from dockerd.
- **How a container gets it.** The plugin allows a bind whose source is `/var/run/docker.sock` or
  `/run/docker.sock`, and explicitly refuses direct binds of `/run/vesper/docker-ro.sock` or
  `/var/run/vesper/docker-ro.sock` on all runtimes. Under `vesper-runc`, `vesper-runc` checks `os.Stat` on
  `/run/vesper/docker-ro.sock` (no connection probe) and rewrites the mount source in `config.json` before `runc`
  reads it (if the socket file is absent, the config stays as it is and the container gets a socket it cannot open).
  A `vesper` container
  has no System VM file: its guest listens on `/run/vesper/docker-api.sock`, the guest's runc binds that where the
  container asked for the socket, and for each client the guest dials the host's vsock port 1040. Firecracker
  passes the dial to the Unix socket `v.sock_1040` in the microVM's jail, where the shim connects it to the view
  (`shim/internal/dockersock/relay`, at most 8 connections for one microVM, with `upstreamCloseGrace = 1 s`, `TD-118`). A `vesper` container with the bind does not start while the view does not answer, and the error says so. The shim
  makes that socket only for a container that has the bind, after the launch and before the workload starts, and ends it with the task. No socket
  is added on the Mac.
- **Other runtimes.** `--runtime runc` is unchanged: the socket mounts and cannot be opened.
- **Limits.** Portainer shows containers and cannot act on them. A tool that needs `logs`, `stats` or `exec`
  (Watchtower, Testcontainers in a container, a log shipper) does not work; widening the list is the owner's
  decision. A bind of the socket to a place inside a shared macOS directory is refused for `vesper`.

## Implementation and migration impact

The ExecPlan is `docs/exec-plans/completed/2026-11-14-GH194-no-container-is-systemvm-root.md`. In order:

1. The plugin, with unit tests for the body rules and path handling, and the route inventory.
2. Overlay: remapping, the plugin service and its ordering, the disk mode record, `HEALTH` fields.
3. Private state modes and the vsock peer check.
4. The four callers, the unmapped boot and its disk, and the saved-config move.
5. `make systemvm-confine-suite`: the rows of the table above, the body-size and path cases against the live
   plugin, plugin loss, and the ADR 0009 step.
6. The legacy-store verbs; rerun every Docker suite; record deviations; update `design-v0.md`, `docs/security/threat-model.md`
   and the conformance notes.

GH #160 milestones 3 to 7 do not depend on this work. GH #160 closes only after GH #194.

## References

- D-034, D-035, D-021 and D-032 in `docs/design-docs/decision-log.md`; ADR 0009; GH #194, GH #160, GH #53.
- `run/GH-194/spike2/` (script and output), `run/GH-160/spike-userns-remap/` (first spike),
  `run/GH-194/council-adr0010.md` (the review).
- moby v28.3.3 `pkg/authorization/authz.go` (when a plugin is given the body).
- `docs/specs/design-v0.md` (threat table), `docs/security/threat-model.md`.
- `systemvm/overlay/usr/local/bin/vesper-microvm` (`test_share_reach`), `scripts/systemvm/data-disk-suite.sh`,
  `scripts/systemvm/upstream-suite/run.sh`, `systemvm/overlay/etc/init.d/vesper-services`.
