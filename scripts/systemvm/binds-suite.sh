#!/usr/bin/env bash
# GH #29 checklist: virtio-fs shares configured in the launch config are mounted in the guest at the same
# absolute path, so Docker bind mounts of those host paths work from macOS; ownership at once (TD-062), chmod,
# read-only enforcement (share-level and `:ro`), promptness of host edits, inotify behaviour and the path
# policy are recorded. Needs `make systemvm-up-shares` (three shares: run/WOR-39/share, watched;
# run/WOR-39/share-ro:ro; run/WOR-39/share-nowatch:nowatch), `make docker-up`, and the alpine:3.22 image.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
REPORT="${ROOT_DIR}/run/systemvm/binds-report.json"
SHARE="${BINDS_SHARE:-${ROOT_DIR}/run/WOR-39/share}"
SHARE_RO="${BINDS_SHARE_RO:-${ROOT_DIR}/run/WOR-39/share-ro}"
SHARE_NW="${BINDS_SHARE_NW:-${ROOT_DIR}/run/WOR-39/share-nowatch}"
IMAGE="${BINDS_IMAGE:-alpine:3.22}"
DOCKER="${DOCKER_BIN:-docker}"
CTL=(cargo run -q --bin systemvmctl -- control)
export DOCKER_HOST="unix://${SOCKET}"
cd "${ROOT_DIR}"; mkdir -p "$(dirname "${REPORT}")" "${SHARE}" "${SHARE_RO}" "${SHARE_NW}"
steps=()
record() { local d; d="$(printf '%s' "$3" | tr '\n' ' ' | cut -c1-300 | sed 's/\\/\\\\/g; s/"/\\"/g')"; steps+=("{\"name\":\"$1\",\"ok\":$2,\"detail\":\"${d}\"}"); if [ "$2" = true ]; then echo "ok   $1: ${d:0:150}"; else echo "FAIL $1: ${d:0:200}"; fi; }
run() { "${DOCKER}" run --rm "$@"; }
[ -S "${SOCKET}" ] || { echo "binds-suite: ${SOCKET} missing; run 'make docker-up'" >&2; exit 2; }
"${DOCKER}" image inspect "${IMAGE}" >/dev/null 2>&1 || "${DOCKER}" pull -q "${IMAGE}" >/dev/null 2>&1 || { echo "binds-suite: cannot pull ${IMAGE}" >&2; exit 2; }
rm -f "${SHARE}"/* "${SHARE}"/sub/*; mkdir -p "${SHARE}/sub"; echo "quiet" > "${SHARE_NW}/nw.txt"; echo "from-host" > "${SHARE}/hello.txt"; echo "read-only content" > "${SHARE_RO}/ro.txt"; "${DOCKER}" rm -f binds-inot >/dev/null 2>&1

out="$("${CTL[@]}" share list 2>&1)"
if echo "${out}" | grep -q "SHARE share0 ${SHARE} mode=rw" && echo "${out}" | grep -q "SHARE share1 ${SHARE_RO} mode=ro"; then record shares_mounted_at_host_paths true "${out}"; else record shares_mounted_at_host_paths false "${out}"; fi

out="$(run -v "${SHARE}:/data" "${IMAGE}" cat /data/hello.txt 2>&1)"
[ "${out}" = "from-host" ] && record host_file_readable_in_container true "cat /data/hello.txt -> ${out}" || record host_file_readable_in_container false "${out}"

# The share reports every file as owned by whoever asks, and the System VM caches that answer for about a second
# for all uids. dockerd and runc look up each bind source as root while they create a container, so without the
# refresh in vesper-runc (TD-062) a remapped container sees its bind owned by "nobody" in its first second and
# cannot chmod it. These checks look at once, with no wait; plain runc, which has no refresh, shows the fault. They
# bind a directory inside the share: no uid can set attributes on a share's root directory (see TD-038).
mkdir -p "${SHARE}/own"
first_look='stat -c %u:%g /data; chmod "$(stat -c %a /data)" /data && echo chmod-ok'
bad=""; for i in 1 2 3 4 5; do out="$(run -v "${SHARE}/own:/data" "${IMAGE}" sh -c "${first_look}" 2>&1 | tr '\n' ' ')"; [ "${out}" = "0:0 chmod-ok " ] || bad="${bad}run ${i}: ${out}; "; done
[ -z "${bad}" ] && record bind_owned_by_container_root_at_start true "5 of 5 containers saw the bind owned by 0:0 and could chmod it in their first command" || record bind_owned_by_container_root_at_start false "${bad}"
out="$(run -u 1000:1000 -v "${SHARE}/own:/data" "${IMAGE}" sh -c "${first_look}" 2>&1 | tr '\n' ' ')"
[ "${out}" = "1000:1000 chmod-ok " ] && record bind_owned_by_container_user_at_start true "a container running as 1000:1000 saw the bind owned by 1000:1000 and could chmod it at once" || record bind_owned_by_container_user_at_start false "${out}"
# The control needs the share's cached answer to be one that plain runc's own lookup made. The run before left an
# answer from vesper-runc's refresh in the cache for about a second, so each try first waits that out; three tries,
# because a lookup by dockerd can still land first (TD-092).
tries=""; for i in 1 2 3; do
  sleep 2
  out="$(run --runtime runc -v "${SHARE}/own:/data" "${IMAGE}" sh -c "${first_look}" 2>&1 | tr '\n' ' ')"
  tries="${tries}try ${i}: ${out}; "
  case "${out}" in *65534:65534*) break ;; esac
done
# stderr and stdout can arrive in either order through a relay, so the owner may follow the chmod error.
case "${out}" in *65534:65534*) record plain_runc_shows_the_fault true "with --runtime runc (no refresh) the first look saw ${out} (${tries% }): the checks above can fail" ;; *) record plain_runc_shows_the_fault false "${tries}plain runc did not show the fault, so the checks above prove nothing: ${out}" ;; esac
rmdir "${SHARE}/own"
host_owner="$(stat -f '%u:%g' "${SHARE}/hello.txt")"; guest_owner="$(run -v "${SHARE}:/data" "${IMAGE}" sh -c 'stat -c %u:%g /data/hello.txt' 2>&1)"
[ "${guest_owner}" = "0:0" ] && record ownership_mapped_to_root_in_guest true "host ${host_owner} appears as ${guest_owner} in the container (the sharing user owns the share; containers see root)" || record ownership_mapped_to_root_in_guest false "host ${host_owner}, guest ${guest_owner}"

run -v "${SHARE}:/data" "${IMAGE}" sh -c 'echo from-container > /data/c.txt && chmod 640 /data/c.txt && chown 1000:1000 /data/c.txt' >/dev/null 2>&1
h="$(stat -f '%u:%g %Lp' "${SHARE}/c.txt" 2>&1)"; c="$(cat "${SHARE}/c.txt" 2>&1)"; g="$(run -v "${SHARE}:/data" "${IMAGE}" sh -c 'stat -c "%u:%g %a" /data/c.txt' 2>&1)"
if [ "${c}" = "from-container" ] && [ "${h}" = "${host_owner} 640" ] && [ "${g}" = "0:0 640" ]; then record container_write_owned_by_host_user true "container wrote c.txt, chmod 640 kept, chown 1000:1000 ignored; host sees ${h}, guest sees ${g}"; else record container_write_owned_by_host_user false "host ${h} content ${c}; guest ${g}"; fi

# TD-114: a file on a share runs when it has an execute bit, for root and for another user, and not without one. On
# the vesper runtime the share server's own view of the share is noexec, and it once answered that nothing may run.
printf '#!/bin/sh\necho ran-as-$(id -u)\n' > "${SHARE}/run.sh"; chmod 755 "${SHARE}/run.sh"; cp "${SHARE}/run.sh" "${SHARE}/norun.sh"; chmod 644 "${SHARE}/norun.sh"
out="$(run -v "${SHARE}:/data" "${IMAGE}" sh -c '/data/run.sh; (/data/norun.sh) 2>/dev/null || echo refused' 2>&1 | tr '\n' ' ')"
outu="$(run -u 1000:1000 -v "${SHARE}:/data" "${IMAGE}" /data/run.sh 2>&1 | tr '\n' ' ')"
[ "${out}" = "ran-as-0 refused " ] && [ "${outu}" = "ran-as-1000 " ] && record share_file_is_executable true "root: ${out}; uid 1000: ${outu}" || record share_file_is_executable false "root: ${out}; uid 1000: ${outu}"
rm -f "${SHARE}/run.sh" "${SHARE}/norun.sh"
out="$(run -v "${SHARE_RO}:/ro" "${IMAGE}" sh -c 'cat /ro/ro.txt && echo x > /ro/y.txt' 2>&1 | tr '\n' ' ')"
case "${out}" in *"Read-only file system"*) record readonly_share_enforced true "${out}" ;; *) record readonly_share_enforced false "${out}" ;; esac
out="$(run -v "${SHARE}:/data:ro" "${IMAGE}" sh -c 'echo x > /data/z.txt' 2>&1 | tail -1)"
case "${out}" in *"Read-only file system"*) record docker_ro_flag_enforced true "${out}" ;; *) record docker_ro_flag_enforced false "${out}" ;; esac

stamp="prompt-$(date +%s%N)"; echo "${stamp}" > "${SHARE}/p.txt"; out="$(run -v "${SHARE}:/data" "${IMAGE}" cat /data/p.txt 2>&1)"
[ "${out}" = "${stamp}" ] && record host_edit_visible_promptly true "host wrote p.txt and the next container read saw it" || record host_edit_visible_promptly false "expected ${stamp}, got ${out}"

# inotify (GH #150): guest writes fire natively; host edits reach containers because the launcher watches each
# read-write share and the guest replays every changed path as an mtime-preserving touch (IN_MODIFY).
now_ms() { python3 -c 'import time; print(int(time.time()*1000))'; }
events() { "${DOCKER}" exec binds-inot cat /tmp/ev.log 2>&1 | tr '\t' ' ' | tr '\n' ';'; }
# wait_event NAME: polls up to ~2 s for an event naming NAME; prints the elapsed ms, or nothing on timeout.
wait_event() { local t0; t0="$(now_ms)"; for _ in $(seq 1 20); do case "$(events)" in *" $1;"*) echo $(( $(now_ms) - t0 )); return 0 ;; esac; sleep 0.1; done; return 1; }
"${DOCKER}" run -d --name binds-inot -v "${SHARE}:/data" -v "${SHARE_RO}:/ro" -v "${SHARE_NW}:/nw" "${IMAGE}" sh -c 'inotifyd - /data:cwnd /data/sub:cwnd /ro:cwnd /nw:cwnd > /tmp/ev.log 2>&1 & sleep 120' >/dev/null 2>&1; sleep 1
"${DOCKER}" exec binds-inot sh -c 'echo b > /data/from-guest.txt' >/dev/null 2>&1; sleep 1
# A container that acts on each host edit at once: the replay runs as container root (TD-062), so the owner it leaves
# in the cache is the container's, and a chmod in the event handler works.
"${DOCKER}" rm -f binds-own >/dev/null 2>&1
"${DOCKER}" run -d --name binds-own -v "${SHARE}:/data" "${IMAGE}" sh -c 'printf "%s\n" "#!/bin/sh" "[ \"\$3\" = owned.txt ] || exit 0" "echo \"\$(stat -c %u /data/owned.txt) \$(chmod 644 /data/owned.txt 2>&1 && echo chmod-ok)\" >> /tmp/own.log" > /own.sh; chmod +x /own.sh; inotifyd /own.sh /data:c & sleep 120' >/dev/null 2>&1; sleep 1
for i in 1 2 3 4 5; do echo "edit ${i}" >> "${SHARE}/owned.txt"; sleep 0.6; done; sleep 1
own="$("${DOCKER}" exec binds-own cat /tmp/own.log 2>&1 | tr '\n' ';')"
n_ok="$(printf '%s' "${own}" | tr ';' '\n' | grep -c '^0 chmod-ok$')"; n_all="$(printf '%s' "${own}" | tr ';' '\n' | grep -c .)"
[ "${n_all}" -ge 4 ] && [ "${n_ok}" = "${n_all}" ] && record replayed_file_owned_by_container_root true "${n_all} replayed host edits: each event handler saw owner 0 and could chmod at once (${own})" || record replayed_file_owned_by_container_root false "handler lines: ${own}"
"${DOCKER}" rm -f binds-own >/dev/null 2>&1; rm -f "${SHARE}/owned.txt"
ev="$(events)"
case "${ev}" in *from-guest.txt*) record inotify_guest_writes_seen true "events: ${ev}" ;; *) record inotify_guest_writes_seen false "events: ${ev}" ;; esac
hint="no event within 2 s; is the share watched (launch config \"watch\": true, launcher status share-watch) and is vesper-share-notify started?"
echo "host-edit" >> "${SHARE}/hello.txt"; mtime_at_write="$(stat -f '%Fm' "${SHARE}/hello.txt")"
if ms="$(wait_event hello.txt)"; then [ "${ms}" -le 500 ] && record inotify_host_edit_propagated true "host append to hello.txt reached the container as an inotify event after ${ms} ms (polled)" || record inotify_host_edit_propagated false "event after ${ms} ms, bound 500 ms"; else record inotify_host_edit_propagated false "${hint} events: $(events)"; fi
echo "new" > "${SHARE}/from-host.txt"
if ms="$(wait_event from-host.txt)"; then [ "${ms}" -le 500 ] && record inotify_host_create_propagated true "host create of from-host.txt reached the container as an inotify event (IN_MODIFY, not IN_CREATE) after ${ms} ms (polled)" || record inotify_host_create_propagated false "event after ${ms} ms, bound 500 ms"; else record inotify_host_create_propagated false "${hint} events: $(events)"; fi
sleep 5
mtime_after="$(stat -f '%Fm' "${SHARE}/hello.txt")"; content="$(tail -1 "${SHARE}/hello.txt")"
[ "${mtime_after}" = "${mtime_at_write}" ] && [ "${content}" = "host-edit" ] && record inotify_host_mtime_preserved true "the replay left hello.txt's contents and mtime (${mtime_after}) unchanged; only the host ctime moves" || record inotify_host_mtime_preserved false "mtime ${mtime_at_write} -> ${mtime_after}, last line ${content}"
n="$(events | tr ';' '\n' | grep -c ' hello.txt$')"
[ "${n}" -ge 1 ] && [ "${n}" -le 2 ] && record inotify_no_echo_storm true "one host edit produced ${n} event(s) for hello.txt in 5 s; the replay's own FSEvents echo is dropped" || record inotify_no_echo_storm false "one host edit produced ${n} events for hello.txt in 5 s"
echo "ro-edit" >> "${SHARE_RO}/ro.txt"; sleep 2
case "$(events)" in *ro.txt*) record inotify_ro_share_host_edits_not_propagated false "unexpected: a read-only share produced inotify events: $(events)" ;; *) record inotify_ro_share_host_edits_not_propagated true "host edits on a read-only share produce no inotify events (the guest cannot touch files there; documented residual, TD-038)" ;; esac
# What a watcher sees for host deletes and renames, a burst, and a share that opted out (GH #150, TD-038).
count_ev() { events | tr ';' '\n' | grep -c -- "$1"; }
# wait_more PATTERN BASE: polls up to ~2 s until more than BASE events match PATTERN.
wait_more() { for _ in $(seq 1 20); do [ "$(count_ev "$1")" -gt "$2" ] && return 0; sleep 0.1; done; return 1; }
echo d > "${SHARE}/sub/d.txt"; wait_event d.txt >/dev/null; sleep 1
base="$(count_ev '^c /data sub$')"; /bin/rm -f "${SHARE}/sub/d.txt"
wait_more '^c /data sub$' "${base}" && record inotify_host_delete_seen_on_parent true "host delete of sub/d.txt reached the container as a change of the directory sub (IN_MODIFY on the parent, not IN_DELETE)" || record inotify_host_delete_seen_on_parent false "no event for the parent directory within 2 s; events: $(events | cut -c1-200)"
echo e > "${SHARE}/sub/e.txt"; wait_event e.txt >/dev/null; sleep 1
base="$(count_ev '^c /data sub$')"; mv "${SHARE}/sub/e.txt" "${SHARE}/sub/f.txt"
wait_more '^c /data sub$' "${base}" && wait_more ' f.txt$' 0 && record inotify_host_rename_seen true "host rename sub/e.txt -> sub/f.txt reached the container as a change of sub and an event for f.txt (no IN_MOVED_FROM/TO)" || record inotify_host_rename_seen false "events: $(events | cut -c1-200)"
# Counts every event, named or not: a replay of the share root would show as an event on /data itself.
sleep 1; base="$(events | tr ';' '\n' | grep -c .)"; /bin/rm -f "${SHARE}/from-host.txt"; sleep 2
[ "$(events | tr ';' '\n' | grep -c .)" = "${base}" ] && record inotify_share_root_delete_not_propagated true "a host delete directly in the share's root directory produces no event (the guest cannot touch a share root; documented residual, TD-038)" || record inotify_share_root_delete_not_propagated false "unexpected events: $(events | cut -c1-200)"
python3 -c 'import sys
for i in range(500): open(f"{sys.argv[1]}/burst-{i}.txt", "w").write("x\n")' "${SHARE}/sub"
t0="$(now_ms)"; n=0; for _ in $(seq 1 50); do n="$(events | tr ';' '\n' | grep -o 'burst-[0-9]*\.txt' | sort -u | wc -l | tr -d ' ')"; [ "${n}" -ge 500 ] && break; sleep 0.2; done
health="$("${CTL[@]}" health 2>&1 | grep -c '"docker_ok":true')"
[ "${n}" = 500 ] && [ "${health}" = 1 ] && record inotify_burst_delivered true "500 files created on the host in one burst: events for all 500 within $(( $(now_ms) - t0 )) ms (polled); System VM healthy" || record inotify_burst_delivered false "events for ${n} of 500 files after $(( $(now_ms) - t0 )) ms; healthy=${health}"
echo "nw-edit" >> "${SHARE_NW}/nw.txt"; sleep 2
case "$(events)" in *nw.txt*) record inotify_nowatch_share_silent false "unexpected: a :nowatch share produced inotify events" ;; *) if "${CTL[@]}" share list 2>&1 | grep -q " ${SHARE_NW} mode=rw"; then record inotify_nowatch_share_silent true "host edits on the read-write share mounted with :nowatch produce no inotify events (opt-out honoured)"; else record inotify_nowatch_share_silent false "the :nowatch share ${SHARE_NW} is not mounted; boot with 'make systemvm-up-shares'"; fi ;; esac
# Rapid edits of one file while a container keeps stat-ing it (so the guest holds cached attributes): the
# replay reads the mtime and writes it back, and must never leave the host with an older mtime than the
# last host write (GH #150 council, parity and runtime judges). 5 rounds of 40 appends, 25 ms apart.
echo r > "${SHARE}/sub/rapid.txt"; wait_event rapid.txt >/dev/null
"${DOCKER}" exec -d binds-inot sh -c 'while [ -e /data/sub/rapid.txt ]; do stat -c %Y /data/sub/rapid.txt >/dev/null 2>&1; done'
rapid="$(python3 -c 'import os, sys, time
p = sys.argv[1]; bad = []
for r in range(5):
    for i in range(40):
        with open(p, "a") as f: f.write("x\n")
        time.sleep(0.025)
    want = os.stat(p).st_mtime_ns; time.sleep(2); got = os.stat(p).st_mtime_ns
    if got != want: bad.append(f"round {r}: {want} -> {got}")
print("; ".join(bad) if bad else "same")' "${SHARE}/sub/rapid.txt")"
lines="$(wc -l < "${SHARE}/sub/rapid.txt" | tr -d ' ')"
[ "${rapid}" = "same" ] && [ "${lines}" = 201 ] && record inotify_host_rapid_edits_mtime_preserved true "200 host appends to one file, 25 ms apart, while a container stat-ed it in a loop: after each of 5 rounds the host mtime (ns) equalled the last host write and all 201 lines were intact" || record inotify_host_rapid_edits_mtime_preserved false "host mtime changed after the last write (${rapid}); lines=${lines}"
/bin/rm -f "${SHARE}/sub/rapid.txt"
"${DOCKER}" rm -f binds-inot >/dev/null 2>&1
rm -f "${SHARE}"/sub/*; rmdir "${SHARE}/sub" 2>/dev/null

# A path that is not shared and does not exist in the System VM: Docker would create it there for the container.
# Since ADR 0010 the authorisation plugin refuses that, so nothing is created on either side.
out="$(run -v /tmp/vesper-not-shared:/x "${IMAGE}" sh -c 'ls -A /x | wc -l' 2>&1)"; rc=$?
[ "${rc}" = 125 ] && case "${out}" in *"does not exist"*"shared macOS directory"*|*"refused for the vesper runtime"*"shared macOS directory"*) true ;; *) false ;; esac && [ ! -e /tmp/vesper-not-shared ] && record unshared_path_is_refused true "-v /tmp/vesper-not-shared is refused; only configured shares map host paths, and no directory is made in the System VM (path policy)" || record unshared_path_is_refused false "rc ${rc}: ${out}; host dir exists: $([ -e /tmp/vesper-not-shared ] && echo yes || echo no)"

rm -f "${SHARE}"/c.txt "${SHARE}"/p.txt "${SHARE}"/from-guest.txt "${SHARE}"/from-host.txt
passed=true; for s in "${steps[@]}"; do case "$s" in *'"ok":false'*) passed=false;; esac; done
printf '{"share":"%s","share_ro":"%s","steps":[%s],"passed":%s}\n' "${SHARE}" "${SHARE_RO}" "$(IFS=,; echo "${steps[*]}")" "${passed}" > "${REPORT}"
echo "binds suite: passed=${passed} (report: ${REPORT})"
[ "${passed}" = true ]
