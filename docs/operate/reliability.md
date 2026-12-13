---
status: verified
owner: cityhunteur
last_reviewed: 2026-12-11
page_type: explanation
audience: operators
---

# Reliability

Harness engineering for Vesper means making runtime behavior legible to the agent and durable for reviewers.

## Principle

For runtime-sensitive work, terminal output is not enough. The repository and issue bundle need durable artifacts that can be re-read by a later agent or reviewer.

## Required artifact classes

### 1. Command transcripts

Always preserve:
- exact commands run,
- exit status,
- relevant environment flags,
- the Git SHA.

### 2. Control-plane artifacts

When API behavior changes, preserve:
- request / response examples,
- deterministic error envelopes,
- route and state-machine test outputs.

### 3. Proxy artifacts

When transport changes, preserve:
- proxy logs,
- target parsing examples,
- socket-forwarding proof (unix, tcp, or vsock as relevant).

### 4. System VM artifacts

When System VM behavior changes, preserve:
- `build/systemvm/image-manifest.json` if generated,
- `build/systemvm/launch-config.json` if generated,
- `run/systemvm/boot.log`,
- `run/systemvm/boot-report.json`,
- any console or launcher logs.

### 5. Governance artifacts

When baseline or compat rules change, preserve:
- baseline metadata,
- compat registry validation output,
- any new exception IDs and rationale.

## Standard directories

Use:
- `run/<ISSUE-ID>/` for worktree-local runtime artifacts,
- `.symphony/runs/<ISSUE-ID>/current/` for durable verification bundles.

The helper scripts:
- `scripts/harness/init_issue_run.sh`
- `scripts/harness/collect_verification_bundle.sh`

exist to keep these directories predictable. `init_issue_run.sh` creates `run/<ISSUE-ID>/{api,proxy,systemvm}` and
`.symphony/runs/<ISSUE-ID>/current/{api,proxy,systemvm,council}`; `collect_verification_bundle.sh` copies
`run/vesperd.log`, `run/vesper-proxy.log`, `run/vesper/vesper-proxy.log`, `run/<ISSUE-ID>/proxy/proxy.log`,
and `run/<ISSUE-ID>/systemvm/{boot.log,boot-report.json}` when present. Nothing writes
into `run/<ISSUE-ID>/` automatically: `make dev-up` writes `run/vesperd.log` and `run/vesper-proxy.log`, and
`make systemvm-boot-smoke` writes `run/systemvm/`, so copy artifacts into the issue directory before collecting.
`.symphony/runs/` is gitignored; a bundle is durable only once its contents are attached to the GitHub issue or PR.

## Stage-gated reliability expectations

### API / parity work

Minimum:
- targeted regression,
- broad contract regression,
- deterministic error proof if the endpoint can fail.

### Proxy work

Minimum:
- targeted proxy regression,
- direct forwarding proof,
- captured connection logs (`vesper-proxy` emits structured `tracing` connection-accept/close and error lines to stderr when `VESPER_LOG` is configured, default `info`).

### System VM work

Minimum:
- targeted `cargo test systemvm`,
- `make systemvm-fetch` green (digests and `image_id` verified),
- launch-config artifact,
- `make systemvm-boot-smoke` report with zero failures on Apple silicon, copied with `console.log` into
  `run/<ISSUE-ID>/systemvm/`; the 200-boot reliability bar from design-v0 for any change to the launcher, the
  image lock or the kernel command line,
- `make systemvm-up && make systemvm-control-suite && make systemvm-down` with `passed: true` in
  `run/systemvm/control-report.json` for any change to the launcher bridge, the overlay services or the agent,
- `make systemvm-services-suite` with `passed: true` in `run/systemvm/services-report.json` for any change to
  the guest services, the package pins or cgroup configuration,
- `make systemvm-reliability` (50 cycles; 200 for launcher, lock or kernel command-line changes) with
  `passed: true` in `run/systemvm/reliability-report.json`, copied into `run/<ISSUE-ID>/systemvm/`.

### Governance work

Minimum:
- validation command output,
- updated docs or registry evidence,
- milestone note explaining the policy impact.

## Reliability budgets

The design spec remains the normative source for hard targets. For local issue work:
- prefer 1–5 iteration local boot proof for fast validation,
- reserve 200-iteration stage gates for dedicated verification environments,
- do not infer long-run reliability from a single successful boot.

## Shared System VM bounds (TD-055, TD-056)

Every Firecracker microVM in the System VM, the shim's and `vesperd`'s, is admitted against one memory budget
(`vesper-memadmit`): `MemTotal` less a 640 MiB reserve for what runs outside the microVMs (dockerd, containerd, the
agent, the shims, runc containers, the tmpfs root). Since D-107 the budget is also a hard cap: every microVM's
cgroup is under one parent, `/sys/fs/cgroup/vesper-vms` (`firecracker/ID` for the shim's, `vesperd/ID` for
`vesperd`'s), whose `memory.max` is the budget less what the admitted launches use outside it (the tmpfs jail copies
of a `ctr` or workload launch, a share server's 32 MiB): those are booked too, and the cap goes down by them while
their microVM lives. A launch fails at once with `ERR memory: …` when its booking does not fit, with `ERR parent: …`
when the parent cannot be made or capped, so no guest runs outside the cap, and with `ERR lock: …` when the ledger
cannot be locked.

What a launch books depends on whether its task asked for memory (bounded overcommit, D-107):
- A task with a memory limit (the shim passes `--reserve-memory`), every `vesperd` microVM and a launch with
  `--snapshot-room` book their whole ceiling: their memory is a reservation.
- A task without one books an idle allowance `idle_of(mem) = 128 + (mem - 256) / 64` MiB (`128 MiB` for a 256 MiB
  guest; `131 MiB` for a 494 MiB guest). Ten such tasks fit the default 2 GiB System VM (`TD-100`).

A guest without a limit can still grow to its ceiling. A launch that would lower the shared cap below observed
guest usage is refused before the cap changes. Usage can still rise after the check. At the shared cap the kernel
can kill multiple guests in succession inside the parent (their tasks exit 137). Core System VM daemons (`dockerd`, `containerd`,
`vesper-agent`, `vesper-authz`, `vesper-dns`, `vesper-docker-ro`, `vesper-docker-relay`, and `vesper-port-relay`) run
with `oom_score_adj` `-900`, set where OpenRC starts their `supervise-daemon`, so a respawn keeps it, and
`vesper-services` also sets it on the running daemons and their supervisors and says so on the console when that fails;
reserved microVMs (`--reserve-memory`) and `vesperd` microVMs run at `oom_score_adj` `-500` with hierarchical
`memory.min` protection (`D-135`). Unreserved and warm microVMs run at `+1000` (`D-141`). Both launchers check
the adjustment before starting the jailer. This favours killing an unreserved guest at the shared cap.
The [score model](../specs/formal/memadmit.md#51-two-domain-oom-ordering-and-tightness-witness) explains when
this ordering holds. Both classes can still die at their own limits. Measured 2026-11-24 (`make vesper-overcommit-check`): 10 idle containers ran at once and the 11th was refused; each
guest then wrote 60 MB into its `/dev/shm` at once; the parent reached its cap, the kernel killed 3 guests (each
with its own line naming the shared cap), the other 7 ran on holding their 60 MB, dockerd and containerd kept their
pids, and the bookings were released. Memory outside the parent (runc containers above all) is bounded only by the reserve; there the daemons'
score is what protects them. A `ctr` task run with runc inherits containerd's score, because its spec sets none.

A microVM's memory must be on huge pages in the System VM (D-128, TD-119): under nested virtualization a guest on
4 KiB pages is 6 to 15 times slower at memory work, and its start takes 9 to 10 s. The kernel gives a huge page at
a guest's fault only when one is free, so `vesper-services` makes kswapd keep about a tenth of memory free
(`vm.watermark_scale_factor=1000`) and khugepaged scan each second. To check a slow guest, read `thp_fault_fallback`
in the System VM's `/proc/vmstat` before and after its work; `vesper-microvm test-thp show` and `test-vm KEY` print
the settings. A guest's memory is an even number of MiB for the same reason (TD-116).

A shim microVM's ceiling follows its task's memory limit (TD-048, D-051): with no limit the guest is a quarter of the System VM's memory (`[256 + (VCPUs-1)*8, 1024]` MiB rounded up to even MiB, D-125; 494 MiB under a 591 MiB ceiling on the default System VM), and it books `128 + (mem - 256) / 64` MiB (`131 MiB` there), not its full size. Reserved microVMs (`--reserve-memory`) and `vesperd` microVMs carry hierarchical `memory.min` (`D-135`) and `oom_score_adj -500` so unreserved guests are reclaimed and killed before reserved ones (`TD-117`). For a limit of
`L` MiB the guest size (`guestBaseMiB = 160`) is `L + 160 + ceil(L/32) + 8*(vcpus - 1)` MiB, plus `112 MiB` when the sum exceeds `2,048 MiB`, rounded up to an even MiB;
the ceiling is `mem + 96 + (mem - 256) / 128` MiB. For a task with a limit the
whole ceiling is booked at launch, whatever the task uses, and stays booked until the task is deleted, not until it
stops: a memory limit is a reservation. A 2,048 MiB System VM (a 1,333 MiB budget) therefore holds one task with a
limit of about 1 GiB, or one with a 512 MiB limit (688 MiB guest, 787 MiB booked ceiling) beside four tasks without limits. Two tasks with 512 MiB
limits no longer fit: the reserve rose from 256 MiB to 640 MiB with D-107, because the System VM used about 475 MiB
before any microVM, so the old budget over-promised. `VESPER_SYSTEMVM_MEMORY_MIB` and
`VESPER_SYSTEMVM_CPUS` size the System VM. `make systemvm-microvm-size-suite` checks the sizing and the refusals.
The parity conformance check (`make systemvm-parity-baseline`) launches its microVM with `--snapshot-room` (TD-085):
its ceiling is 608 MiB, not 352, because the snapshot's memory file lies in the jail on tmpfs and is charged to the
microVM's cgroup. With the jail's copies it books about 650 MiB, so it fails with `ERR launch: ERR memory: …` while
tasks hold most of the budget.

When a share server ends, its supervisor writes one line to the System VM's log (`vesper-microvm unfs-log ID`
shows it): whether it ended `as told` or `by itself`, its exit code, how long it ran and the last 80 bytes of what
it wrote; `segmentation fault` there is unfsd's own report (TD-075, D-054). A supervisor that is killed writes no
line. A mount that fails in the guest names the state of the server's two ports.

A share server's supervisor that ends with an error (a bad argument, a refused source, a step of its sandbox that
fails, a watcher of its sources that cannot start, a limit of open files that is too low and cannot be raised)
writes a line that begins `vesper-unfs fatal:` to its log. While the launch waits for the server to listen
it looks for that prefix only. It takes such a line as final and fails at once, with the last three lines of the
server's log in its error; it does not wait for the respawn a second later, though a few of these errors can pass
(macOS replaced a source at that moment). The supervisor's other lines begin `vesper-unfs run:` (one test hook's
line begins `vesper-unfs test:`): warnings of a start that goes on (a source served read-only, a hold not made, a
watcher not started) and the watcher's lines while the server runs. They do not fail a launch (TD-082). A server that neither listens nor writes a fatal line
fails the launch after 10 s.

A Docker task with a network starts only when its guest has set up every link (TD-113, D-129): the guest prints
`VESPER-NET-READY` after the last data link and the DNS link, or `VESPER-NET-NOT-READY` when an address, a route, an
MTU or the resolver's link failed, and `vesper-microvm launch` waits for the first and fails on the second, with
the failed link's line in the error `docker run` shows. The wait is 30 to 40 ms that the guest spent before its
workload could start in any case: 30 starts with it and 30 without had the same p50 (1513 and 1510 ms).

A task that dies of memory exits 137 in five cases that look the same to its client: the workload's cgroup in the
guest killed its first process; the System VM killed Firecracker at the microVM's ceiling; the guests together
reached the shared cap and the kernel chose this one; the whole System VM ran out of memory and the kernel chose
this one; someone sent `SIGKILL`. For the first case, and for every kill for memory by the guest's own kernel, the
guest sends `OOM` before `EXIT` on the task's session and the shim publishes containerd's OOM event, so
`docker inspect` shows `OOMKilled=true` as it does for a runc container (D-129; MySQL 9 needs about 480 MiB and
fails so in the default 494 MiB guest of a 2 GiB System VM: give it `--memory 512m` or a larger System VM). For
the other cases no OOM event is published. For the second to fourth cases `vesper-microvm cleanup`
writes a `VESPER-MICROVM-OOM` line to the System VM's log and to the microVM's console log before it removes the
cgroup. The line says which case it was: the microVM's own OOM count names its ceiling; otherwise a rise in the
parent's OOM count since the launch names the shared cap, with `-m` as the way to reserve memory; otherwise it names
the System VM. `vesper-vesperd` writes a `VESPERD-MICROVM-OOM` line when it ends a lease whose Firecracker was
killed for memory. `ctr task metrics` reads the
microVM's cgroup, so its memory limit is the ceiling, not the task's limit, and its usage includes the guest
kernel.
Each microVM's console log is at most 2 MiB (two 1 MiB files). `make systemvm-bounds-suite` checks both.

## Escalation rule

If a change cannot be made legible with the current artifacts, stop and extend the harness before shipping more code.

## Bridge resilience

`vesper-vmlauncher` ignores `SIGPIPE` (`SO_NOSIGPIPE`) on bridge clients so a proxy restart does not bring down the System VM (`make ports-suite`), runs each relay loop on its own thread, closes clients that send no `CONNECT` preface within 10 s, and caps concurrent bridge connections at 512 (`D-075`, `systemvmctl control suite` step `control_slots_reserved`).

## A directory bind when macOS replaces its directory (TD-083, D-062)

A directory bind of a task in a microVM stays with the directory that was bound, as a bind mount does on Docker on
Linux. It does not follow the path. Measured on 2026-11-21 (`run/TD-083/notes.txt`), for a read-only and a
read-write bind, inside another bind or not:

| What the user does on macOS while the task runs | What the task sees at the mount point |
|---|---|
| Moves the directory aside and makes a new one (`mv conf conf.old; mkdir conf`) | The first directory, as before; what it writes lands in the first directory (`conf.old`) |
| Removes the directory and makes a new one (`rm -r conf; mkdir conf`, a checkout or a build that cleans it) | Errors: "No such file or directory" on a read, "Stale file handle" on a write |
| Either of the two, and then the task's share server starts again (it ended, or its supervisor ended it) | "Stale file handle" on every read and write, until the task is launched again |

The next launch binds the directory that is then at the path. The first row is what Docker on Linux does. In the
second, a task there gets errors too, by the rules of Linux for a removed directory (not measured here; the error
texts can differ). The third row is Vesper's own: the
server opens its sources by path at each start (ADR 0009), so after a start it serves the new directory, and the
guest's mount still holds the first one. A server starts again rarely: after a crash, or when its supervisor ends it
on purpose (its list grew past 1 MiB, or it could not tell the server of a replaced file or directory).

A bound file is different: a file that macOS replaces is bound again within seconds (D-052), because editors and
`git checkout` replace files all the time. What a task may do to a directory that macOS put at a read-only bind's
path is in [Threat model](../security/threat-model.md) (D-058, D-059).

Evidence: binds suite step `directory_bind_stays_with_its_directory` (the first row, both modes); the other rows
are measurements, not suite steps.

## Share watcher (GH #150)

The launcher's share watcher sends the paths of host edits on watched read-write shares to the guest's sink
(`vesper-share notify`, guest vsock port 2401), which replays them as inotify events
([System VM bring-up](systemvm-bringup.md)). It is a convenience layered on the shares, not part of
them.

A watcher or sink failure is degraded, never fatal. Events stop; the VM, Docker and the shares keep working, and
files stay current on access. The cases:

- The FSEvents stream cannot start: status line `share-watch-failed` and stderr
  `share-watch: FSEventStreamCreate failed; host edits will not reach the guest` (or `FSEventStreamStart`). No
  events until the launcher restarts.
- The sink is not reachable or goes away: stderr `share-watch: write to guest port 2401 failed (…); reconnecting`.
  The watcher retries every 2 s and logs `connected to guest port 2401 (connection N)` when it is back; the
  guest's `supervise-daemon` restarts the listener, which runs at most four handlers (`max-children=4`).
- The sink stops reading: the watcher queues lines and retries the write every 50 ms (`stalls` grows).

The watcher cannot hold up shutdown. Its writes are non-blocking and the exit report reads counters published
under a lock, so SIGTERM and a guest shutdown never wait for the sink. Until 2026-11-11 a sink that stopped
reading could block SIGTERM until the launcher was killed; the council's runtime judge rejected GH #150 for it
([decision log](../design-docs/decision-log.md) D-006). `make share-watch-selftest` keeps the check
`stalled_sink_sigterm_exits`, which reports `hung` when the blocking write is restored. Measured on a booted VM
with the sink handler stopped and a 30,000-file host burst (`run/GH-150/m5-stalled-sink.txt`, local): the
launcher exited 0.18 s after SIGTERM with `queued=26149 stalls=621 rescans=5`, and 8.05 s after a guest
shutdown with status `stopped`.

Notifications can be lost; file contents cannot. The known losses:

- The queue holds 100,000 lines. Beyond that the watcher drops the oldest lines not yet on the wire (`dropped`)
  and forgets them, so a later edit of the same path is sent again.
- A rescan after FSEvents drops events visits at most 50,000 entries and sends only those modified in the last
  60 s.
- Lines already written when the sink handler dies can be lost, normally one batch of up to 1,000: they are
  counted `sent` and are not sent again until the path changes again.

The `share-watch-summary` status line, printed before `terminating` or `stopped`, carries the counters as of the
watcher's last write attempt:

| Counter | Meaning |
|---|---|
| `forwarded` | Paths accepted for sending; equals `sent` + `queued` + `dropped` |
| `sent` | Lines written to the sink |
| `echoes` | Events dropped because the path's mtime and size were already sent; mostly the guest's own replay coming back |
| `ignored` | Events outside the watched shares, for a share's root directory, or with a newline in the path |
| `dropped` | Lines discarded because the queue passed its limit |
| `connects` | Connections made to the sink; more than 1 means it reconnected |
| `stalls` | Write attempts that found the sink not reading |
| `rescans` | Times FSEvents reported dropped events and the watcher walked the directory; each logs `FSEvents dropped events under <path>; rescan found <n> recently changed path(s)` |
| `queued` | Lines still waiting for the sink |
