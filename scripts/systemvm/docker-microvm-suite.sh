#!/usr/bin/env bash
# ADR 0011 slice 2 from macOS: `docker run --runtime vesper` on the default bridge runs the container in a jailed
# Firecracker microVM that owns the container's address. Steps: the runtime is registered; the container runs in a
# microVM; the image's owners are the container's own; dockerd's hostname, hosts and resolv.conf reach it; it reaches
# a runc peer by address and the internet and serves a published port; its writes survive stop and start; frames
# from a spoofed address or MAC go nowhere; every option ADR 0011 refuses is refused, and a runc container cannot
# join a vesper container's namespaces; an amd64 image is refused at create, with or without --platform, naming
# --runtime vesper-runc (D-103); on a user-defined network it reaches a peer by name and external names
# through dockerd's resolver (slice 3); a bind from a shared macOS directory reads and writes through the container's
# own share server, read-only when asked, on its last NIC, reaching nothing but the server (slice 4); a named volume
# is a drive of its own that keeps its data, for one microVM and one kind of runtime, holds a database, and goes with
# its volume (D-120); after
# `docker rm` nothing is left and the sweep removes the drive.
# Needs `make systemvm-up-snapshot && make docker-up` (the share, DOCKER_MICROVM_SHARE) and outbound network for the
# image. Writes
# run/systemvm/docker-microvm-report.json.
set -uo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SOCKET="${DOCKER_SOCKET:-${ROOT_DIR}/run/vesper/docker.sock}"
REPORT="${ROOT_DIR}/run/systemvm/docker-microvm-report.json"
IMAGE="${DOCKER_MICROVM_IMAGE:-alpine:3.22}"
PORT="${DOCKER_MICROVM_PORT:-18091}"
export DOCKER_HOST="unix://${SOCKET}"
CTL=(cargo run -q --bin systemvmctl -- control)
cd "${ROOT_DIR}"; mkdir -p "$(dirname "${REPORT}")"
steps=()
record() { local d; d="$(printf '%s' "$3" | tr '\n' ' ' | cut -c1-600 | sed 's/\\/\\\\/g; s/"/\\"/g')"; steps+=("{\"name\":\"$1\",\"ok\":$2,\"detail\":\"${d}\"}"); if [ "$2" = true ]; then echo "ok   $1"; else echo "FAIL $1: ${d:0:300}"; fi; }
ctl() { "${CTL[@]}" "$@" 2>&1; }
NAMES="vm-o vm-w peer-w1 peer-w2 vm-a vm-b vm-p vm-n vm-s vm-h vm-z vm-t vm-t-runc vm-l vm-m vm-c vm-v vm-v2 vm-v-runc vm-db peer-a peer-n joiner"
VOLS="vesper-suite-vol vesper-suite-runc vesper-suite-late vesper-suite-db vesper-suite-own vesper-suite-two"
NET="${DOCKER_MICROVM_NET:-vesper-microvm-net}"; NET2="${NET}-back"
cleanup() { docker rm -f ${NAMES} >/dev/null 2>&1; docker network rm "${NET}" "${NET2}" >/dev/null 2>&1; docker volume rm ${VOLS} >/dev/null 2>&1; ctl microvm -- test-net-fail off >/dev/null 2>&1; }
trap cleanup EXIT
[ -S "${SOCKET}" ] || { echo "docker-microvm-suite: ${SOCKET} missing; run 'make docker-up'" >&2; exit 2; }
docker image inspect "${IMAGE}" >/dev/null 2>&1 || docker pull -q "${IMAGE}" >/dev/null 2>&1 || { echo "docker-microvm-suite: cannot pull ${IMAGE}" >&2; exit 2; }
cleanup
ctl microvm -- drives-sweep >/dev/null
# Wait until a container's command has started (a vesper container boots its microVM first).
up() { local i; for i in $(seq 1 60); do docker exec "$1" true >/dev/null 2>&1 && return 0; sleep 0.5; done; return 1; }

# --- 1. The runtime is registered as default, beside vesper-runc (D-140) --------------------------------------
rt="$(docker info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}/{{.DefaultRuntime}}' 2>&1)"
case "${rt}" in *vesper\ *vesper-runc\ */vesper|*vesper-runc\ *vesper\ */vesper) record runtime_registered true "${rt}" ;; *) record runtime_registered false "${rt}" ;; esac

# --- 2. It runs in a microVM -------------------------------------------------------------------------------------
docker run -d --name vm-a --runtime vesper --hostname vm-a-host "${IMAGE}" sleep 600 >/dev/null 2>&1
up vm-a; id="$(docker inspect -f '{{.Id}}' vm-a 2>/dev/null)"
st="$(ctl microvm status "${id}" | head -1)"
# docker stats reads the microVM's cgroup: its limit is the ceiling of the microVM of a container without a memory
# limit (judge N1), whose guest has a quarter of the System VM's memory, from 256 to 1024 MiB (D-125).
sys="$(ctl microvm -- limits | head -1 | sed -n 's/.* system_mem_mib=\([0-9]*\).*/\1/p')"
open=$(( ${sys:-0} / 4 )); [ "${open}" -gt 1024 ] && open=1024; [ "${open}" -lt 256 ] && open=256; open=$(( open + open % 2 ))
want=$(( (open + 96 + (open - 256) / 128) * 1048576 ))
ds="$(curl -s --max-time 20 --unix-socket "${DOCKER_HOST#unix://}" "http://d/containers/${id}/stats?stream=false" 2>/dev/null | python3 -I -c 'import json, sys; print(json.load(sys.stdin)["memory_stats"]["limit"])' 2>&1)"
case "${st}|${ds}" in "RUNNING ${id} "*"|${want}") record runs_in_a_microvm true "${st}; docker stats: limit ${ds} bytes (a ${open} MiB guest)" ;;
  *) record runs_in_a_microvm false "${st:-no container}; docker stats: limit ${ds}, wanted ${want} (a ${open} MiB guest)" ;; esac

# --- 3. The image's owners are the container's own (dockerd's remap is shifted out of the drive) -------------------
own="$(docker exec vm-a sh -c 'stat -c %u:%g /bin/busybox /etc/passwd /root | tr "\n" " "; id -u' 2>&1)"
case "${own}" in "0:0 0:0 0:0 0") record owners_are_the_containers true "${own}" ;; *) record owners_are_the_containers false "${own}" ;; esac

# --- 4. dockerd's hostname, hosts and resolv.conf reach the guest --------------------------------------------------
f="$(docker exec vm-a sh -c 'hostname; grep -c vm-a-host /etc/hosts; grep -c ^nameserver /etc/resolv.conf' 2>&1 | tr '\n' ' ')"
case "${f}" in "vm-a-host 1 "[1-9]*) record docker_files_reach_the_guest true "${f}" ;; *) record docker_files_reach_the_guest false "${f}" ;; esac

# --- 5. A runc peer by address, the internet, a published port ------------------------------------------------------
docker run -d --name peer-a --runtime vesper-runc "${IMAGE}" sh -c 'while true; do echo peer-ok | nc -l -p 9000; done' >/dev/null 2>&1
peer="$(docker inspect -f '{{.NetworkSettings.IPAddress}}' peer-a 2>/dev/null)"
docker run -d --name vm-p --runtime vesper --cap-add NET_ADMIN -p "127.0.0.1:${PORT}:8080" "${IMAGE}" sh -c 'while true; do echo vm-ok | nc -l -p 8080; done' >/dev/null 2>&1
up vm-p
p="$(docker exec vm-p sh -c "nc -w 3 ${peer} 9000" 2>&1)"; i="$(docker exec vm-p sh -c 'nc -z -w 3 1.1.1.1 443 && echo open || echo closed' 2>&1)"
pub=""; for _ in $(seq 1 10); do pub="$(nc -w 3 127.0.0.1 "${PORT}" < /dev/null 2>&1)"; [ "${pub}" = vm-ok ] && break; sleep 0.5; done
if [ "${p}" = peer-ok ] && [ "${i}" = open ] && [ "${pub}" = vm-ok ]; then record network_peer_internet_published_port true "peer ${peer}: ${p}; 1.1.1.1:443 ${i}; 127.0.0.1:${PORT}: ${pub}"
else record network_peer_internet_published_port false "peer ${peer}: ${p}; internet: ${i}; published: ${pub}"; fi

# --- 5b. A user-defined network: a peer by name through dockerd's resolver, external names, dockerd's resolv.conf --
docker network create "${NET}" >/dev/null 2>&1
docker run -d --name peer-n --runtime vesper-runc --network "${NET}" "${IMAGE}" sh -c 'while true; do echo named-ok | nc -l -p 9000; done' >/dev/null 2>&1
docker run -d --name vm-n --runtime vesper --network "${NET}" "${IMAGE}" sleep 600 >/dev/null 2>&1
up vm-n
n="$(docker exec vm-n sh -c 'grep ^nameserver /etc/resolv.conf; nc -w 3 peer-n 9000; nslookup example.com >/dev/null 2>&1 && echo external-ok' 2>&1 | tr '\n' ' ')"
closed="$(docker exec vm-n sh -c 'nc -z -w 2 169.254.78.1 22 && echo open || echo closed' 2>&1)"
# Two vesper containers on one network reach each other (each guest has a MAC of its own).
docker run -d --name vm-b --runtime vesper --network "${NET}" "${IMAGE}" sh -c 'while true; do echo vm-b-ok | nc -l -p 9100; done' >/dev/null 2>&1
up vm-b
vv="$(docker exec vm-n sh -c 'nc -w 3 vm-b 9100' 2>&1)"
n="${n}${vv} "
case "${n}|${closed}" in "nameserver 127.0.0.11 named-ok external-ok vm-b-ok |closed") record user_network_names_and_dns true "${n}; other ports on the DNS link: ${closed}" ;;
  *) record user_network_names_and_dns false "${n}; other ports on the DNS link: ${closed}" ;; esac
docker rm -f vm-n vm-b peer-n >/dev/null 2>&1

# --- 5c. A container on two networks has a link for each (TD-111) --------------------------------------------------
# vm-w is on the user network and on an internal one, as a Compose service between a front and a back network is. It
# must reach a runc peer on the first and a vesper peer on the second by name, keep its way out, be reached over the
# second, have dockerd's two addresses, and not be able to send on one network with its address on the other.
docker network create --internal "${NET2}" >/dev/null 2>&1
docker run -d --name peer-w1 --runtime vesper-runc --network "${NET}" "${IMAGE}" sh -c 'while true; do echo front-ok | nc -l -p 9000; done' >/dev/null 2>&1
docker run -d --name peer-w2 --runtime vesper --network "${NET2}" "${IMAGE}" sh -c 'while true; do echo back-ok | nc -l -p 9000; done' >/dev/null 2>&1
wout="$(docker run -d --name vm-w --runtime vesper --network "${NET}" --network "${NET2}" "${IMAGE}" sh -c 'while true; do echo vm-w-ok | nc -l -p 9300; done' 2>&1 | tail -1)"
up vm-w; up peer-w2
w="$(docker exec vm-w sh -c 'nc -w 3 peer-w1 9000; nc -w 3 peer-w2 9000; nslookup example.com >/dev/null 2>&1 && echo external-ok' 2>&1 | tr '\n' ' ')"
wback="$(docker exec peer-w2 sh -c 'nc -w 3 vm-w 9300' 2>&1)"
wwant="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{"\n"}}{{end}}' vm-w 2>/dev/null | grep . | sort | tr '\n' ' ')"
whave="$(docker exec vm-w sh -c 'for d in eth0 eth1; do ip -o -4 addr show dev $d | sed "s/.* inet \([0-9.]*\).*/\1/"; done' 2>&1 | sort | tr '\n' ' ')"
wfront="$(docker inspect -f "{{(index .NetworkSettings.Networks \"${NET}\").IPAddress}}" vm-w 2>/dev/null)"
wpeer="$(docker inspect -f "{{(index .NetworkSettings.Networks \"${NET2}\").IPAddress}}" peer-w2 2>/dev/null)"
wspoof="$(docker exec vm-w sh -c "nc -w 3 -s ${wfront} ${wpeer} 9000 || echo no-reply" 2>&1 | tr '\n' ' ')"
wafter="$(docker exec vm-w sh -c "nc -w 3 ${wpeer} 9000" 2>&1)"
wd="names and DNS: ${w}; reached over the second: ${wback}; dockerd's addresses: ${wwant}; the guest's: ${whave}; ${wfront} sent to ${wpeer}: ${wspoof}; then: ${wafter}"
case "${w}|${wback}|${wspoof}|${wafter}" in
  "front-ok back-ok external-ok |vm-w-ok|"*no-reply*"|back-ok") if [ -n "${wwant}" ] && [ "${wwant}" = "${whave}" ]; then record two_networks_two_links true "${wd}"; else record two_networks_two_links false "${wd}"; fi ;;
  *) record two_networks_two_links false "${wd}; run: ${wout:0:200}" ;; esac
docker rm -f vm-w peer-w1 peer-w2 >/dev/null 2>&1; docker network rm "${NET2}" >/dev/null 2>&1

# --- 6. A spoofed source address and a spoofed MAC go nowhere; the real ones still work ----------------------------
sp="$(docker exec vm-p sh -c "ip addr add 172.17.250.250/16 dev eth0 && (nc -w 3 -s 172.17.250.250 ${peer} 9000 || echo no-reply); ip addr del 172.17.250.250/16 dev eth0" 2>&1 | tr '\n' ' ')"
mac="$(docker exec vm-p sh -c "m=\$(cat /sys/class/net/eth0/address); ifconfig eth0 hw ether 02:00:00:00:00:99 && (nc -w 3 ${peer} 9000 || echo no-reply); ifconfig eth0 hw ether \$m" 2>&1 | tr '\n' ' ')"
after="$(docker exec vm-p sh -c "nc -w 3 ${peer} 9000" 2>&1)"
case "${sp}|${mac}|${after}" in *no-reply*"|"*no-reply*"|peer-ok") record spoofed_frames_go_nowhere true "address: ${sp}; MAC: ${mac}; real: ${after}" ;;
  *) record spoofed_frames_go_nowhere false "address: ${sp}; MAC: ${mac}; real: ${after}" ;; esac
# TD-106: dockerd announces a container's address with eth0's MAC, which is not the guest's. A neighbour that holds
# that MAC for the address must still reach the guest (here: a permanent entry in another guest).
docker run -d --name vm-m --runtime vesper "${IMAGE}" sh -c 'while true; do echo mac-ok | nc -l -p 9200; done' >/dev/null 2>&1; up vm-m
mip="$(docker inspect -f '{{.NetworkSettings.IPAddress}}' vm-m 2>/dev/null)"; dmac="$(docker inspect -f '{{.NetworkSettings.MacAddress}}' vm-m 2>/dev/null)"
gmac="$(docker exec vm-m cat /sys/class/net/eth0/address 2>/dev/null)"
viad="$(docker exec vm-p sh -c "arp -s ${mip} ${dmac} && (nc -w 3 ${mip} 9200 || echo no-reply); arp -d ${mip}" 2>&1 | tr '\n' ' ')"
viag="$(docker exec vm-p sh -c "nc -w 3 ${mip} 9200 || echo no-reply" 2>&1 | tr '\n' ' ')"
docker rm -f vm-m >/dev/null 2>&1
if [ -n "${dmac}" ] && [ -n "${gmac}" ] && [ "${dmac}" != "${gmac}" ] && [ "${viad}" = "mac-ok " ] && [ "${viag}" = "mac-ok " ]; then
  record reached_by_dockerds_mac true "${mip}: dockerd's MAC ${dmac}, the guest's ${gmac}; through dockerd's: ${viad}; through the guest's: ${viag}"
else
  record reached_by_dockerds_mac false "${mip}: dockerd's MAC ${dmac:-none}, the guest's ${gmac:-none}; through dockerd's: ${viad}; through the guest's: ${viag}"
fi

# --- 7. Writes survive stop and start ------------------------------------------------------------------------------
docker exec vm-a sh -c 'echo kept-across-starts > /kept.txt' >/dev/null 2>&1
docker stop -t 2 vm-a >/dev/null 2>&1; stopped="$(ctl microvm status "${id}" | head -1)"
# The reaper's sweep runs every 10 s; a stopped container's drive must survive it (council REL-1, COR-1).
ctl microvm -- drives-sweep >/dev/null
docker start vm-a >/dev/null 2>&1; up vm-a; k="$(docker exec vm-a cat /kept.txt 2>&1)"
case "${stopped}|${k}" in "ABSENT ${id}|kept-across-starts") record writes_survive_stop_and_start true "stopped: ${stopped}; read back: ${k}" ;;
  *) record writes_survive_stop_and_start false "stopped: ${stopped}; read back: ${k}" ;; esac

# --- 8. Every option ADR 0011 refuses is refused by name ----------------------------------------------------------
bad=""
for opt in "--privileged" "--network host" "--network container:peer-a" "-v /tmp:/x" "--read-only" "--device /dev/null" "--pid host" "--ipc host"; do
  # shellcheck disable=SC2086
  out="$(docker create --runtime vesper ${opt} "${IMAGE}" true 2>&1)"
  case "${out}" in *"(ADR 0011)"*) ;; *) bad="${bad} [${opt}: ${out:0:120}]"; docker rm -f "${out}" >/dev/null 2>&1 ;; esac
done
for mode in "--network container:vm-a" "--pid container:vm-a" "--ipc container:vm-a"; do
  # shellcheck disable=SC2086
  out="$(docker create --name joiner --runtime vesper-runc ${mode} "${IMAGE}" true 2>&1)"
  case "${out}" in *"(ADR 0011)"*) ;; *) bad="${bad} [runc ${mode}: ${out:0:120}]"; docker rm -f joiner >/dev/null 2>&1 ;; esac
done
tm="$(docker run --rm --runtime vesper --tmpfs /scratch:size=8m "${IMAGE}" sh -c 'grep " /scratch " /proc/mounts | cut -d" " -f3' 2>&1)"
[ "${tm}" = tmpfs ] || bad="${bad} [--tmpfs is honoured: ${tm}]"
[ -z "${bad}" ] && record refused_options_are_refused true "eight vesper options and three runc joins refused with (ADR 0011); --tmpfs honoured" || record refused_options_are_refused false "${bad}"

# --- 8b. An image for another architecture is refused at create, naming the runtime that runs it (D-099 G3) -------
# Its own image reference, as in the crossarch suite: an amd64 pull of IMAGE would re-tag the native one.
A64="${DOCKER_MICROVM_AMD64_IMAGE:-busybox:1.37}"
docker pull -q --platform linux/amd64 "${A64}" >/dev/null 2>&1
ia="$(docker image inspect --format '{{.Architecture}}' "${A64}" 2>&1)"
# Without --platform the plugin sees nothing to refuse; the shim reads the program's ELF header at create.
na="$(docker run --rm --runtime vesper "${A64}" true 2>&1 | grep -v "^WARNING" | tr '\n' ' ')"
pf="$(docker create --runtime vesper --platform linux/amd64 "${A64}" true 2>&1 | tr '\n' ' ')"
fb="$(docker run --rm --runtime vesper-runc "${A64}" uname -m 2>&1 | tail -1)"
detail="image ${ia}; no --platform: ${na:0:260}; --platform: ${pf:0:160}; vesper-runc: ${fb}"
case "${ia}|${na}|${pf}|${fb}" in
  "amd64|"*"built for linux/amd64"*"--runtime vesper-runc"*"|"*"--runtime vesper-runc"*"|x86_64") record foreign_arch_names_the_fallback true "${detail}" ;;
  *) record foreign_arch_names_the_fallback false "${detail}" ;;
esac

# --- 10. Shares (slice 4): a bind from a shared macOS directory reaches the container through its own server -------
SHARE="${DOCKER_MICROVM_SHARE:-${ROOT_DIR}/run/vesperd-share}"
SD="${SHARE}/docker-microvm"
mkdir -p "${SD}" && echo from-mac > "${SD}/in.txt" && rm -f "${SD}/out.txt" "${SD}/ro.txt"
rw="$(docker run --rm --runtime vesper -v "${SD}:/data" "${IMAGE}" sh -c 'cat /data/in.txt; echo from-vesper > /data/out.txt; grep " /data " /proc/mounts | cut -d" " -f1,3' 2>&1 | tr '\n' ' ')"
ro="$(docker run --rm --runtime vesper -v "${SD}:/data:ro" "${IMAGE}" sh -c 'cat /data/in.txt; (echo x > /data/ro.txt) 2>/dev/null && echo wrote || echo refused' 2>&1 | tr '\n' ' ')"
# --mount ...,readonly may reach the runtime as rro (Docker 25 and later), which must be read-only too.
ro="${ro}$(docker run --rm --runtime vesper --mount "type=bind,source=${SD},target=/data,readonly" "${IMAGE}" sh -c 'cat /data/in.txt; (echo x > /data/ro.txt) 2>/dev/null && echo wrote || echo refused' 2>&1 | tr '\n' ' ')"
back="$(cat "${SD}/out.txt" 2>&1)"; [ -e "${SD}/ro.txt" ] && back="${back} ro.txt-written"
case "${rw}|${ro}|${back}" in "from-mac 169.254.77.1:/s/0 nfs |from-mac refused from-mac refused |from-vesper")
    record share_bind_reads_and_writes true "rw: ${rw}; ro: ${ro}; the Mac reads: ${back}" ;;
  *) record share_bind_reads_and_writes false "rw: ${rw}; ro: ${ro}; the Mac reads: ${back} (is ${SHARE} shared? make systemvm-up-snapshot)" ;; esac
# The share link is the last NIC: eth0 with no network, eth2 after the data and DNS links on a user network.
addr='cat /data/in.txt; ip -o -4 addr | awk "\$4 == \"169.254.77.2/30\" {print \$2}"'
nn="$(docker run --rm --runtime vesper --network none -v "${SD}:/data" "${IMAGE}" sh -c "${addr}" 2>&1 | tr '\n' ' ')"
un="$(docker run --rm --runtime vesper --network "${NET}" -v "${SD}:/data" "${IMAGE}" sh -c "${addr}" 2>&1 | tr '\n' ' ')"
case "${nn}|${un}" in "from-mac eth0 |from-mac eth2 ") record share_link_on_each_network true "none: ${nn}; ${NET}: ${un}" ;;
  *) record share_link_on_each_network false "none: ${nn}; ${NET}: ${un}" ;; esac
# An anonymous volume in a share (Compose's `.:/app` with `/app/node_modules`, D-123): the directory of the container's
# drive covers that place, so a file the Mac has there is not seen, and a write there does not reach the Mac.
mkdir -p "${SD}/deps" && echo from-mac > "${SD}/deps/mac.txt" && rm -f "${SD}/deps/guest.txt"
cv="$(docker run --rm --runtime vesper -v "${SD}:/data" -v /data/deps "${IMAGE}" sh -c 'cat /data/in.txt; ls /data/deps | tr "\n" ","; echo; echo from-vesper > /data/deps/guest.txt && cat /data/deps/guest.txt; grep " /data/deps " /proc/mounts | cut -d" " -f1,3' 2>&1 | tr '\n' ' ')"
onmac="$(ls "${SD}/deps" | tr '\n' ',')"
case "${cv}|${onmac}" in "from-mac  from-vesper /dev/vda ext4 |mac.txt,") record anonymous_volume_covers_a_share true "in the container: ${cv}; on the Mac: ${onmac}" ;;
  *) record anonymous_volume_covers_a_share false "in the container: ${cv}; on the Mac: ${onmac}" ;; esac
rm -rf "${SD:?}/deps"
# The share link reaches the server's NFS ports and nothing else (review of D-086: each check must fail if its guard
# is missing):
# - a listener on another port of the server address is closed (the INPUT rules on vh0);
# - a peer routed through the server is not reached (the share namespace forwards nothing);
# - a spoofed MAC on the share device reaches nothing (the tc allow-list), and the real one works again;
# - a runc peer with a route to the server through the vesper container's address does not reach it (the container
#   namespace's stack never sees the share link);
# - Firecracker is not in the share namespace, which holds lo and vh0 only.
docker run -d --name vm-s --runtime vesper --cap-add NET_ADMIN -v "${SD}:/data" "${IMAGE}" sleep 300 >/dev/null 2>&1; up vm-s
sid="$(docker inspect -f '{{.Id}}' vm-s 2>/dev/null)"; sip="$(docker inspect -f '{{.NetworkSettings.IPAddress}}' vm-s 2>/dev/null)"
sdev="$(docker exec vm-s sh -c 'ip -o -4 addr | awk "\$4 == \"169.254.77.2/30\" {print \$2}"' 2>&1)"
lis="$(ctl microvm -- test-share-listen "${sid}" 4444 | head -1)"
iso="$(docker exec vm-s sh -c "nc -w 2 169.254.77.1 4444 </dev/null 2>/dev/null | grep -q vesper-share && echo other-port-open || echo other-port-closed
  ip route add ${peer}/32 via 169.254.77.1 dev ${sdev} && (nc -w 3 ${peer} 9000 || echo peer-no-reply); ip route del ${peer}/32 via 169.254.77.1 dev ${sdev}
  m=\$(cat /sys/class/net/${sdev}/address); ifconfig ${sdev} hw ether 02:00:00:00:00:98 && (nc -w 3 169.254.77.1 2049 </dev/null >/dev/null 2>&1 && echo spoof-reached || echo spoof-no-reply); ifconfig ${sdev} hw ether \$m
  nc -w 3 169.254.77.1 2049 </dev/null >/dev/null 2>&1 && echo nfs-open || echo nfs-closed" 2>&1 | tr '\n' ' ')"
ctl microvm -- test-share-listen "${sid}" stop >/dev/null
runcpeer="$(docker run --rm --runtime vesper-runc --cap-add NET_ADMIN "${IMAGE}" sh -c "ip route add 169.254.77.1/32 via ${sip} && (nc -w 3 169.254.77.1 2049 </dev/null >/dev/null 2>&1 && echo reached || echo unreachable)" 2>&1)"
topo="$(ctl microvm sharenet "${sid}" | head -1)"
case "${iso}|${runcpeer}|${topo}" in "other-port-closed peer-no-reply spoof-no-reply nfs-open |unreachable|"*"links=lo,vh0 "*"fc_in_ns=no"*)
    record share_link_reaches_only_the_server true "${sdev}: ${iso}; listener: ${lis}; runc peer via ${sip}: ${runcpeer}; ${topo}" ;;
  *) record share_link_reaches_only_the_server false "${sdev}: ${iso}; listener: ${lis}; runc peer via ${sip}: ${runcpeer}; ${topo}" ;; esac
docker rm -f vm-s >/dev/null 2>&1; sleep 2
gone="$(ctl microvm sharenet "${sid}" | head -1); $(ctl microvm unfs "${sid}" | head -1)"
case "${gone}" in "ABSENT ${sid}; "*) record share_link_cleaned_up true "${gone}" ;; *) record share_link_cleaned_up false "${gone}" ;; esac

# --- 11. Honesty and pause (slice 5) ------------------------------------------------------------------------------
# Routes whose answer would be silently wrong for a microVM are refused by name; a runc container keeps them.
docker run -d --name vm-h --runtime vesper "${IMAGE}" sleep 300 >/dev/null 2>&1; up vm-h
bad=""
EXPORT_TO="$(mktemp)"
hid="$(docker inspect -f '{{.Id}}' vm-h 2>/dev/null)"
for op in "cp vm-h:/etc/hostname -" "cp ${hid:0:12}:/etc/hostname -" "diff vm-h" "export -o ${EXPORT_TO} vm-h" "commit vm-h vesper-commit-test" "network connect ${NET} vm-h" "network disconnect bridge vm-h"; do
  # shellcheck disable=SC2086
  out="$(docker ${op} 2>&1)"
  case "${out}" in *"vesper container"*"(ADR 0011)"*) ;; *) bad="${bad} [${op}: ${out:0:100}]" ;; esac
done
ctrl="$(docker diff peer-a 2>&1 | head -1)"; case "${ctrl}" in *"(ADR 0011)"*) bad="${bad} [runc diff refused: ${ctrl}]" ;; esac
# Before its first start a vesper container's drive is still to be built from dockerd's tree: create, cp, start works.
docker rm -f vm-c >/dev/null 2>&1; docker create --name vm-c --runtime vesper "${IMAGE}" cat /copied.txt >/dev/null 2>&1
printf 'copied-before-start\n' > "${EXPORT_TO}.in"; cpo="$(docker cp "${EXPORT_TO}.in" vm-c:/copied.txt 2>&1)"; cst="$(docker start -a vm-c 2>&1)"
docker rm -f vm-c >/dev/null 2>&1; rm -f "${EXPORT_TO}.in"
[ "${cst}" = copied-before-start ] || bad="${bad} [create, cp, start: ${cpo:0:80} ${cst:0:80}]"
[ -z "${bad}" ] && record honesty_refusals true "cp (by name and id prefix), diff, export, commit, network connect and disconnect refused for vesper with (ADR 0011); docker diff on runc works; create, cp, start works before the first start" || record honesty_refusals false "${bad}"
docker rm -f vm-h >/dev/null 2>&1; docker rmi vesper-commit-test >/dev/null 2>&1; rm -f "${EXPORT_TO}"
# Pause freezes the workload's cgroup in the guest (runc pause, D-090): its output stops, exec is refused, unpause
# continues it, kill works while paused.
docker run -d --name vm-z --runtime vesper "${IMAGE}" sh -c 'i=0; while :; do echo $i; i=$((i+1)); sleep 0.2; done' >/dev/null 2>&1; up vm-z
sleep 1; p="$(docker pause vm-z 2>&1)"; st="$(docker inspect -f '{{.State.Status}}' vm-z 2>&1)"
n1="$(docker logs vm-z 2>/dev/null | wc -l | tr -d ' ')"; sleep 2; n2="$(docker logs vm-z 2>/dev/null | wc -l | tr -d ' ')"
ex="$(docker exec vm-z true 2>&1 | head -1)"
u="$(docker unpause vm-z 2>&1)"; sleep 1.5; n3="$(docker logs vm-z 2>/dev/null | wc -l | tr -d ' ')"
# After a pause cycle new connections into the guest still work (a Firecracker vCPU pause broke them, D-090).
ex2="$(timeout 15 docker exec vm-z echo exec-ok 2>&1 | head -1)"
docker pause vm-z >/dev/null 2>&1; t0=$(date +%s); k="$(docker kill vm-z 2>&1)"; kill_s=$(( $(date +%s) - t0 )); after="$(docker inspect -f '{{.State.Status}}' vm-z 2>&1)"
detail="pause: ${st}; lines ${n1} then ${n2} after 2 s paused; exec: ${ex:0:80}; unpaused: ${n3} lines; exec after the cycle: ${ex2}; kill while paused: ${after} in ${kill_s} s"
if [ "${st}" = paused ] && [ "${n1}" = "${n2}" ] && [ "${n3}" -gt "${n2}" ] && case "${ex}" in *paused*) true ;; *) false ;; esac \
  && [ "${ex2}" = exec-ok ] && [ "${after}" = exited ] && [ "${kill_s}" -le 5 ]; then
  record pause_and_resume true "${detail}"
else
  record pause_and_resume false "${detail}; ${p} ${u} ${k}"
fi
docker rm -f vm-z >/dev/null 2>&1
# TD-042: pause with a terminal (the console socket through vesper-console), then docker stop while paused, against
# runc on the same daemon: the TERM a paused workload traps must reach it at once, as with runc.
docker run -dt --name vm-t --runtime vesper "${IMAGE}" sh -c 'trap "echo got-term; exit 3" TERM; i=0; while :; do echo t$i; i=$((i+1)); sleep 0.2; done' >/dev/null 2>&1; up vm-t
sleep 1; docker pause vm-t >/dev/null 2>&1; tp1="$(docker inspect -f '{{.State.Status}}' vm-t 2>&1)"
t1="$(docker logs vm-t 2>/dev/null | wc -l | tr -d ' ')"; sleep 2; t2="$(docker logs vm-t 2>/dev/null | wc -l | tr -d ' ')"
docker unpause vm-t >/dev/null 2>&1; sleep 1.5; t3="$(docker logs vm-t 2>/dev/null | wc -l | tr -d ' ')"
tex="$(timeout 15 docker exec vm-t echo exec-ok 2>&1 | head -1)"
# Each stop starts from a pause that took: a failed pause would let a plain stop pass.
docker pause vm-t >/dev/null 2>&1; tp2="$(docker inspect -f '{{.State.Status}}' vm-t 2>&1)"
t0=$(date +%s); docker stop -t 10 vm-t >/dev/null 2>&1; stop_s=$(( $(date +%s) - t0 ))
tend="$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' vm-t 2>&1)"; tterm="$(docker logs vm-t 2>&1 | grep -c got-term)"
docker rm -f vm-t >/dev/null 2>&1
docker rm -f vm-t-runc >/dev/null 2>&1
docker run -d --name vm-t-runc --runtime runc "${IMAGE}" sh -c 'trap "echo got-term; exit 3" TERM; while :; do sleep 0.2; done' >/dev/null 2>&1; sleep 1
docker pause vm-t-runc >/dev/null 2>&1; rp="$(docker inspect -f '{{.State.Status}}' vm-t-runc 2>&1)"
t0=$(date +%s); docker stop -t 10 vm-t-runc >/dev/null 2>&1; rstop_s=$(( $(date +%s) - t0 ))
rend="$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' vm-t-runc 2>&1)"; rterm="$(docker logs vm-t-runc 2>&1 | grep -c got-term)"
docker rm -f vm-t-runc >/dev/null 2>&1
detail="terminal: ${tp1}, lines ${t1} then ${t2} after 2 s paused, ${t3} after unpause; exec after the cycle: ${tex}; stop from ${tp2}: ${tend} in ${stop_s} s, TERM trapped ${tterm}; runc: stop from ${rp}: ${rend} in ${rstop_s} s, TERM trapped ${rterm}"
if [ "${tp1}" = paused ] && [ "${t1}" = "${t2}" ] && [ "${t3}" -gt "${t2}" ] && [ "${tex}" = exec-ok ] \
  && [ "${tp2}" = paused ] && [ "${tend}" = "exited 3" ] && [ "${tterm}" -ge 1 ] && [ "${stop_s}" -le 5 ] \
  && [ "${rp}" = paused ] && [ "${rend}" = "exited 3" ] && [ "${rterm}" -ge 1 ] && [ "${rstop_s}" -le 5 ]; then
  record pause_terminal_and_stop true "${detail}"
else
  record pause_terminal_and_stop false "${detail}"
fi
# TD-104: the guest carried out a pause or a resume and the shim never heard (here: sent past the shim). The same
# request again must succeed, because the guest answers OK when the workload is already in that state.
docker run -d --name vm-l --runtime vesper "${IMAGE}" sh -c 'i=0; while :; do echo $i; i=$((i+1)); sleep 0.2; done' >/dev/null 2>&1; up vm-l
lid="$(docker inspect -f '{{.Id}}' vm-l 2>/dev/null)"
# An exec that is already running is frozen and thawed with the workload: its lines go to the container's output.
docker exec -d vm-l sh -c 'while :; do echo exec-line > /proc/1/fd/1; sleep 0.2; done' >/dev/null 2>&1; sleep 1.5
g1="$(ctl microvm -- test-guest-freeze "${lid}" pause | head -1)"
l1="$(docker logs vm-l 2>/dev/null | wc -l | tr -d ' ')"; e1="$(docker logs vm-l 2>/dev/null | grep -c exec-line)"; sleep 2; l2="$(docker logs vm-l 2>/dev/null | wc -l | tr -d ' ')"; e2="$(docker logs vm-l 2>/dev/null | grep -c exec-line)"
lp="$(docker pause vm-l 2>&1)"; ls1="$(docker inspect -f '{{.State.Status}}' vm-l 2>&1)"
g2="$(ctl microvm -- test-guest-freeze "${lid}" resume | head -1)"; sleep 1.5; l3="$(docker logs vm-l 2>/dev/null | wc -l | tr -d ' ')"; e3="$(docker logs vm-l 2>/dev/null | grep -c exec-line)"
lu="$(docker unpause vm-l 2>&1)"; ls2="$(docker inspect -f '{{.State.Status}}' vm-l 2>&1)"
lex="$(timeout 15 docker exec vm-l echo exec-ok 2>&1 | head -1)"
docker rm -f vm-l >/dev/null 2>&1
detail="frozen past the shim (${g1}): lines ${l1} then ${l2} after 2 s, a running exec's ${e1} then ${e2}; docker pause: ${ls1}; thawed past the shim (${g2}): ${l3} lines, the exec's ${e3}; docker unpause: ${ls2}; exec: ${lex}"
if [ "${l1}" = "${l2}" ] && [ "${e1}" -ge 1 ] && [ "${e1}" = "${e2}" ] && [ "${e3}" -gt "${e2}" ] && [ "${ls1}" = paused ] && [ "${l3}" -gt "${l2}" ] && [ "${ls2}" = running ] && [ "${lex}" = exec-ok ]; then
  record pause_repeats_after_a_lost_reply true "${detail}"
else
  record pause_repeats_after_a_lost_reply false "${detail}; ${lp} ${lu}"
fi

# --- 12. Named volumes (D-120): a drive for each, kept across containers, for one microVM and one runtime ----------
DB_IMAGE="${DOCKER_MICROVM_DB_IMAGE:-postgres:16-alpine}"
# 12a. A volume is an ext4 drive with the image's own files and owner (dockerd's copy), and no lost+found; what a
# container writes, the next container reads; a read-only mount refuses a write.
v1="$(docker run --rm --name vm-v --runtime vesper -v vesper-suite-vol:/var/spool/cron "${IMAGE}" sh -c 'awk "\$2==\"/var/spool/cron\"{print \$1, \$3}" /proc/mounts; ls -A /var/spool/cron | tr "\n" " "; stat -c %u:%g:%a /var/spool/cron; echo kept > /var/spool/cron/f' 2>&1 | tr '\n' ' ')"
v2="$(docker run --rm --name vm-v --runtime vesper --user 1000:1000 -v vesper-suite-vol:/data:ro "${IMAGE}" sh -c 'cat /data/f; touch /data/g 2>&1 | grep -c Read-only; cat /sys/block/vdb/ro' 2>&1 | tr '\n' ' ')"
case "${v1}|${v2}" in "/dev/vdb ext4 crontabs 0:0:755 |kept 1 1 ") record volume_is_a_drive_that_keeps_data true "first: ${v1}; second, read-only: ${v2}" ;;
  *) record volume_is_a_drive_that_keeps_data false "first: ${v1}; second, read-only: ${v2}" ;; esac
# 12b. One microVM at a time: a second running container is refused by name, and runs after the first stops.
docker run -d --name vm-v --runtime vesper -v vesper-suite-vol:/data "${IMAGE}" sleep 600 >/dev/null 2>&1; up vm-v
busy="$(docker run --rm --name vm-v2 --runtime vesper -v vesper-suite-vol:/data "${IMAGE}" true 2>&1 | tr '\n' ' ')"
docker stop -t 1 vm-v >/dev/null 2>&1
after="$(docker run --rm --name vm-v2 --runtime vesper -v vesper-suite-vol:/data "${IMAGE}" cat /data/f 2>&1 | tr '\n' ' ')"
# A writer killed with its microVM leaves the journal to replay: a read-only mount is refused, a read-write one heals.
docker start vm-v >/dev/null 2>&1; up vm-v; docker exec vm-v sh -c 'echo late > /data/late' >/dev/null 2>&1
ctl microvm -- crash "$(docker inspect -f '{{.Id}}' vm-v 2>/dev/null)" >/dev/null; sleep 2
dirty="$(docker run --rm --name vm-v2 --runtime vesper -v vesper-suite-vol:/data:ro "${IMAGE}" true 2>&1 | tr '\n' ' ')"
healed="$(docker run --rm --name vm-v2 --runtime vesper -v vesper-suite-vol:/data "${IMAGE}" cat /data/f 2>&1 | tr '\n' ' ')"
clean="$(docker run --rm --name vm-v2 --runtime vesper -v vesper-suite-vol:/data:ro "${IMAGE}" cat /data/f 2>&1 | tr '\n' ' ')"
case "${busy}|${after}|${dirty}|${healed}|${clean}" in *"volume busy: the volume vesper-suite-vol"*"|kept |"*"not unmounted cleanly"*"|kept |kept ") record volume_has_one_microvm true "second: ${busy:0:200}; after the stop: ${after}; read-only after a crash: ${dirty:0:200}; then read-write: ${healed}; then read-only: ${clean}" ;;
  *) record volume_has_one_microvm false "second: ${busy:0:300}; after the stop: ${after}; read-only after a crash: ${dirty:0:300}; then read-write: ${healed}; then read-only: ${clean}" ;; esac
# 12c. One kind of runtime: runc is refused on a vesper volume at create, by -v, --mount and --volumes-from, and on a
# volume that a vesper container has; vesper is refused on a volume that a runc container has, started or not.
bad=""
for opt in "-v vesper-suite-vol:/x" "--mount type=volume,source=vesper-suite-vol,target=/x" "--volumes-from vm-v"; do
  # shellcheck disable=SC2086
  out="$(docker create --name vm-v-runc --runtime vesper-runc ${opt} "${IMAGE}" true 2>&1)"
  case "${out}" in *"(ADR 0011)"*) ;; *) bad="${bad} [runc ${opt}: ${out:0:120}]"; docker rm -f vm-v-runc >/dev/null 2>&1 ;; esac
done
# A container counts before its first start: dockerd starts one with a restart policy without asking the plugin.
docker create --name vm-v-runc --runtime vesper-runc -v vesper-suite-late:/x "${IMAGE}" true >/dev/null 2>&1
out="$(docker create --runtime vesper -v vesper-suite-late:/x "${IMAGE}" true 2>&1)"
case "${out}" in *"vm-v-runc"*"(ADR 0011)"*) ;; *) bad="${bad} [vesper on a volume of a runc container that has not started: ${out:0:160}]"; docker rm -f "${out}" >/dev/null 2>&1 ;; esac
docker rm -f vm-v-runc >/dev/null 2>&1
docker create --name vm-v2 --runtime vesper -v vesper-suite-late:/x "${IMAGE}" true >/dev/null 2>&1
out="$(docker create --name vm-v-runc --runtime vesper-runc -v vesper-suite-late:/x "${IMAGE}" true 2>&1)"
case "${out}" in *"vm-v2"*"(ADR 0011)"*) ;; *) bad="${bad} [runc on a volume of a vesper container that has not started: ${out:0:160}]" ;; esac
docker rm -f vm-v2 vm-v-runc >/dev/null 2>&1
docker run -d --name vm-v-runc --runtime vesper-runc -v vesper-suite-runc:/x "${IMAGE}" sleep 600 >/dev/null 2>&1
out="$(docker create --runtime vesper -v vesper-suite-runc:/x "${IMAGE}" true 2>&1)"
case "${out}" in *"vm-v-runc"*"(ADR 0011)"*) ;; *) bad="${bad} [vesper on a runc container's volume: ${out:0:160}]"; docker rm -f "${out}" >/dev/null 2>&1 ;; esac
docker rm -f vm-v-runc >/dev/null 2>&1
# With that container gone, its data moves into the vesper volume.
docker run --rm --runtime vesper-runc -v vesper-suite-runc:/x "${IMAGE}" sh -c 'echo from-runc > /x/f' >/dev/null 2>&1
moved="$(docker run --rm --runtime vesper -v vesper-suite-runc:/x "${IMAGE}" cat /x/f 2>&1 | tr '\n' ' ')"
[ "${moved}" = "from-runc " ] || bad="${bad} [data of a removed runc container: ${moved:0:160}]"
[ -z "${bad}" ] && record volume_has_one_runtime true "runc refused by -v, --mount, --volumes-from and beside a vesper container; vesper refused beside a runc container, started or not; a removed runc container's data moved: ${moved}" || record volume_has_one_runtime false "${bad}"
# 12d. A database keeps its rows across containers (initdb needs an empty directory that the server's user owns).
if docker image inspect "${DB_IMAGE}" >/dev/null 2>&1 || docker pull -q "${DB_IMAGE}" >/dev/null 2>&1; then
  pg() { docker run -d --name vm-db --runtime vesper -e POSTGRES_PASSWORD=x -v vesper-suite-db:/var/lib/postgresql/data "${DB_IMAGE}" >/dev/null 2>&1
    # Over TCP: the image's first start runs a server on the Unix socket only, then stops it, and a statement sent
    # to that one fails with "the database system is shutting down" (seen 2026-12-03).
    local i; for i in $(seq 1 90); do docker exec vm-db psql -h 127.0.0.1 -U postgres -tAc 'select 1' 2>/dev/null | grep -q 1 && return 0; sleep 1; done; return 1; }
  # Two volumes are two drives, in the order of dockerd's mounts (by destination), and a directory the image gives to another user stays that user's.
  two="$(docker run --rm --runtime vesper --entrypoint sh -v vesper-suite-own:/var/lib/postgresql/data -v vesper-suite-two:/two "${DB_IMAGE}" -c 'stat -c %U:%a /var/lib/postgresql/data; awk "\$3==\"ext4\" && \$1!=\"/dev/vda\"{print \$1, \$2}" /proc/mounts' 2>&1 | tr '\n' ' ')"
  pg; w="$(docker exec vm-db psql -U postgres -tAc 'create table t(a int); insert into t values (42); select count(*) from t' 2>&1 | tail -1)"
  docker rm -f vm-db >/dev/null 2>&1
  pg; r="$(docker exec vm-db psql -U postgres -tAc 'select a from t' 2>&1 | tail -1)"; own="$(docker exec vm-db stat -c %U /var/lib/postgresql/data 2>&1)"
  docker rm -f vm-db >/dev/null 2>&1
  case "${w}|${r}|${own}|${two}" in "1|42|postgres|postgres:1777 /dev/vdb /two /dev/vdc /var/lib/postgresql/data ") record volume_holds_a_database true "${DB_IMAGE}: wrote ${w} row, a new container read ${r}; the directory is ${own}'s; two volumes: ${two}" ;;
    *) record volume_holds_a_database false "${DB_IMAGE}: write: ${w}; read: ${r}; owner: ${own}; two volumes: ${two}; $(docker logs vm-db 2>&1 | tail -2 | tr '\n' ' ')" ;; esac
else
  record volume_holds_a_database false "cannot pull ${DB_IMAGE}"
fi
# 12e. The same name made again starts empty though the old image is still there (the shim tells them apart and
# removes the old one), and a removed volume's image goes with the sweep.
docker rm -f vm-v >/dev/null 2>&1
before="$(ctl microvm -- volumes-list | grep -c '^VOLUME vesper-suite-vol ')"
docker volume rm vesper-suite-vol >/dev/null 2>&1
fresh="$(docker run --rm --runtime vesper -v vesper-suite-vol:/data "${IMAGE}" sh -c 'ls -A /data | wc -l' 2>&1 | tr -d ' \n')"
again="$(ctl microvm -- volumes-list | grep -c '^VOLUME vesper-suite-vol ')"
docker volume rm vesper-suite-vol >/dev/null 2>&1; sw="$(ctl microvm -- volumes-sweep | head -1)"
gone="$(ctl microvm -- volumes-list | grep -c '^VOLUME vesper-suite-vol ')"
case "${before}|${fresh}|${again}|${gone}" in "1|0|1|0") record volume_removed_with_its_image true "images before ${before}; the same name again holds ${fresh} files in ${again} image; after rm and ${sw}: ${gone}" ;;
  *) record volume_removed_with_its_image false "images before ${before}; the same name again holds ${fresh} files in ${again} image(s); after rm and ${sw}: ${gone}" ;; esac
docker volume rm ${VOLS} >/dev/null 2>&1; ctl microvm -- volumes-sweep >/dev/null

# --- 13. A bind of dockerd's socket gives the read-only view of Docker's API (D-127, TD-110) -----------------------
# On both runtimes: a list of containers answers, and a create, a delete, a container's logs, an escaped path and an
# upgrade are refused by the view itself. The service runs as a user of its own (10040) with dockerd's group, which is not group 0, and no capability.
RO_IMAGE="${DOCKER_MICROVM_SOCAT_IMAGE:-alpine/socat:1.8.0.3}"
ask() { printf '%s %s HTTP/1.0\r\nHost: d\r\n%s\r\n' "$1" "$2" "${3:-}"; }
ro_try() {   # RUNTIME: one line of "name=status" for each request
  docker run --rm --runtime "$1" -v /var/run/docker.sock:/var/run/docker.sock --entrypoint sh "${RO_IMAGE}" -c '
    q() { printf "$2" | socat -t 5 - UNIX-CONNECT:/var/run/docker.sock 2>&1 | head -1 | tr -d "\r" | awk -v n="$1" "{print n \"=\" \$2}"; }
    q ping "GET /_ping HTTP/1.0\r\n\r\n"; q list "GET /v1.47/containers/json?all=1 HTTP/1.0\r\n\r\n"; q version "GET /version HTTP/1.0\r\n\r\n"
    q create "POST /containers/create HTTP/1.0\r\nContent-Length: 2\r\n\r\n{}"; q delete "DELETE /containers/vm-a HTTP/1.0\r\n\r\n"
    q logs "GET /containers/vm-a/logs?stdout=1 HTTP/1.0\r\n\r\n"; q escaped "GET /containers/vm-a%%2Flogs/json HTTP/1.0\r\n\r\n"
    q upgrade "GET /events HTTP/1.1\r\nHost: d\r\nUpgrade: tcp\r\nConnection: Upgrade\r\n\r\n"; q exec "POST /containers/vm-a/exec HTTP/1.0\r\nContent-Length: 2\r\n\r\n{}"
  ' 2>&1 | tr '\n' ' '
}
ro_want="ping=200 list=200 version=200 create=403 delete=403 logs=403 escaped=403 upgrade=403 exec=403 "
if docker image inspect "${RO_IMAGE}" >/dev/null 2>&1 || docker pull -q "${RO_IMAGE}" >/dev/null 2>&1; then
  rv="$(ro_try vesper)"; rr="$(ro_try vesper-runc)"; view="$(ctl containers docker-ro-view | head -1)"
  still="$(docker inspect -f '{{.State.Running}}' vm-a 2>&1)"
  case "${view}" in "DOCKERRO up socket=666:socket uid=10040 gid=10040 groups="[1-9]*" caps=0000000000000000") vok=true ;; *) vok=false ;; esac
  # The one group the service keeps is dockerd's.
  [ "$(printf '%s' "${view}" | sed -n 's/.* groups=\([0-9]*\) dockerd_gid=\([0-9]*\) .*/\1 \2/p' | awk '{print ($1 == $2) ? "same" : "differ"}')" = same ] || vok=false
  if [ "${rv}" = "${ro_want}" ] && [ "${rr}" = "${ro_want}" ] && [ "${vok}" = true ] && [ "${still}" = true ]; then
    record docker_socket_is_a_read_only_view true "vesper: ${rv}; vesper-runc: ${rr}; ${view}; vm-a still runs"
  else
    record docker_socket_is_a_read_only_view false "vesper: ${rv}; vesper-runc: ${rr}; wanted ${ro_want}; ${view}; vm-a running=${still}"
  fi
else
  record docker_socket_is_a_read_only_view false "cannot pull ${RO_IMAGE}"
fi

# --- 14. The System VM keeps memory free for huge pages (D-128, TD-119) ---------------------------------------------
# A guest whose memory is on 4 KiB pages is several times slower. vesper-services sets what keeps huge pages at hand.
wm="$(ctl microvm -- test-vm watermark_scale_factor | head -1)"; ks="$(ctl microvm -- test-vm scan_sleep_millisecs | head -1)"; thp="$(ctl microvm -- test-thp show | head -1)"
case "${wm}|${ks}|${thp}" in "VM watermark_scale_factor=1000|VM scan_sleep_millisecs=1000|THP [always] "*) record huge_page_reserve_is_set true "${wm}; ${ks}; ${thp}" ;;
  *) record huge_page_reserve_is_set false "${wm}; ${ks}; ${thp}" ;; esac

# --- 15. A guest's memory is as fast as huge pages make it (D-128, TD-119) ----------------------------------------
# Reads of a 160 MiB file in memory, twelve times. A guest on huge pages takes about twice the time of a runc
# container; a guest on 4 KiB pages took seven times and more. The best of three runs of each is compared, so a
# busy Mac does not fail the step, and the bound is four times.
# The script prints a time only when the file is whole and every read worked (council COR-07).
MEM_T='u(){ awk "{print int(\$1*1000)}" /proc/uptime; }; dd if=/dev/zero of=/dev/shm/x bs=1M count=160 2>/dev/null || exit 1; [ "$(wc -c < /dev/shm/x)" = 167772160 ] || exit 1; s=$(u); i=0; while [ $i -lt 12 ]; do dd if=/dev/shm/x of=/dev/null bs=1M 2>/dev/null || exit 1; i=$((i+1)); done; e=$(u); echo "ms=$((e-s))"'
mem_best() { local b="" i t; for i in 1 2 3; do t="$(docker run --rm --runtime "$1" -m 512m --shm-size 256m "${IMAGE}" sh -c "${MEM_T}" 2>/dev/null </dev/null | tr -d '\r' | sed -n 's/^ms=\([0-9][0-9]*\)$/\1/p' | tail -1)"
    [ -n "${t}" ] && [ "${t}" -gt 0 ] && { [ -z "${b}" ] || [ "${t}" -lt "${b}" ]; } && b="${t}"; done; echo "${b}"; }
mg="$(mem_best vesper)"; mr="$(mem_best vesper-runc)"
if [ -n "${mg}" ] && [ -n "${mr}" ] && [ "${mr}" -gt 0 ] && [ "${mg}" -le $((mr * 4)) ]; then record guest_memory_speed true "vesper ${mg} ms, vesper-runc ${mr} ms (bound: 4 times)"
else record guest_memory_speed false "vesper ${mg:-none} ms, vesper-runc ${mr:-none} ms (bound: 4 times); $(ctl microvm -- test-thp show | head -1)"; fi

# --- 16. A guest that could not set up a link fails the start (TD-113) --------------------------------------------
# The launcher waits for the guest's VESPER-NET-READY. test-net-fail makes the guest report a failed link.
nf_on="$(ctl microvm -- test-net-fail on | head -1)"
nf_t0=$(date +%s); nf_out="$(docker run --rm --runtime vesper "${IMAGE}" true 2>&1 </dev/null)"; nf_rc=$?; nf_s=$(( $(date +%s) - nf_t0 ))
nf_off="$(ctl microvm -- test-net-fail off | head -1)"
nf_ok="$(docker run --rm --runtime vesper "${IMAGE}" echo net-ok 2>&1 </dev/null | tr -d '\r' | tail -1)"
case "${nf_on}|${nf_off}|${nf_ok}" in "NETFAIL on|NETFAIL off|net-ok")
    # Well under the launcher's 30 s bound: the refusal must come from the guest's line, not from the wait running out.
    if [ "${nf_rc}" -ne 0 ] && [ "${nf_s}" -lt 15 ] && printf '%s' "${nf_out}" | grep -q "VESPER-NET-FAILED"; then record link_failure_fails_the_start true "exit ${nf_rc} after ${nf_s} s; the error names VESPER-NET-FAILED; the next start works"
    else record link_failure_fails_the_start false "exit ${nf_rc} after ${nf_s} s: $(printf '%s' "${nf_out}" | tail -c 300 | tr '\n"' ' .')"; fi ;;
  *) record link_failure_fails_the_start false "${nf_on}; ${nf_off}; next start: ${nf_ok}" ;; esac

# --- 17. A kill for memory in the guest is reported, and the limits of a process are runc's (TD-117, TD-120) -------
# The guest's kernel kills `tail`, which reads /dev/zero without end; `docker inspect` must then say OOMKilled, as
# it does for a runc container. A container that ends on its own must not say so.
docker rm -f vm-o >/dev/null 2>&1
docker run --name vm-o --runtime vesper -m 64m "${IMAGE}" sh -c 'tail /dev/zero' >/dev/null 2>&1 </dev/null; oo_rc=$?
oo="$(docker inspect -f '{{.State.OOMKilled}}' vm-o 2>/dev/null)"; docker rm -f vm-o >/dev/null 2>&1
docker run --name vm-o --runtime vesper "${IMAGE}" true >/dev/null 2>&1 </dev/null; on_rc=$?
on="$(docker inspect -f '{{.State.OOMKilled}} {{.State.Status}} {{.State.ExitCode}}' vm-o 2>/dev/null)"; docker rm -f vm-o >/dev/null 2>&1
if [ "${oo}" = true ] && [ "${on}" = "false exited 0" ] && [ "${on_rc}" = 0 ] && [ "${oo_rc}" = 137 ]; then record oom_kill_is_reported true "killed for memory: exit ${oo_rc}, OOMKilled=${oo}; a clean exit: OOMKilled=${on}"
else record oom_kill_is_reported false "killed for memory: exit ${oo_rc}, OOMKilled=${oo:-none}; a clean exit: OOMKilled=${on:-none}"; fi
LIM='echo "files=$(ulimit -n) processes=$(ulimit -u)"'
lv="$(docker run --rm --runtime vesper "${IMAGE}" sh -c "${LIM}" 2>&1 </dev/null | tr -d '\r' | tail -1)"; lr="$(docker run --rm --runtime vesper-runc "${IMAGE}" sh -c "${LIM}" 2>&1 </dev/null | tr -d '\r' | tail -1)"
if [ "${lv}" = "files=1048576 processes=unlimited" ] && [ "${lv}" = "${lr}" ]; then record process_limits_match_runc true "${lv}"; else record process_limits_match_runc false "vesper: ${lv}; vesper-runc: ${lr}"; fi

# --- 18. Requested capabilities, no-new-privileges, non-root ambient, and custom seccomp are honoured on run & exec (SEC-01, COR-05, CE-0004) ---
sec_cap="$(docker run --rm --runtime vesper --cap-drop ALL --security-opt no-new-privileges "${IMAGE}" sh -c 'awk "/^NoNewPrivs:/{n=\$2} /^CapEff:/{e=\$2} /^Seccomp:/{s=\$2} END{printf \"nnp=%s capeff=%s seccomp=%s\", n, e, s}" /proc/self/status' 2>&1 </dev/null | tr -d '\r' | tail -1)"
sec_nr="$(docker run --rm --runtime vesper --user 1000:1000 "${IMAGE}" sh -c 'awk "/^CapEff:/{e=\$2} /^CapAmb:/{a=\$2} END{printf \"capeff=%s capamb=%s\", e, a}" /proc/self/status' 2>&1 </dev/null | tr -d '\r' | tail -1)"
sec_prof="$(mktemp /tmp/vesper-seccomp.XXXXXX.json)"
printf '{"defaultAction":"SCMP_ACT_ALLOW","architectures":["SCMP_ARCH_AARCH64"],"syscalls":[{"names":["mkdir","mkdirat"],"action":"SCMP_ACT_ERRNO"}]}\n' > "${sec_prof}"
docker rm -f vm-sec >/dev/null 2>&1
docker run -d --name vm-sec --runtime vesper --cap-drop ALL --security-opt no-new-privileges --security-opt "seccomp=${sec_prof}" "${IMAGE}" sleep 300 >/dev/null 2>&1
up vm-sec
sec_exec_cmd='awk "/^NoNewPrivs:/{n=\$2} /^CapEff:/{e=\$2} /^Seccomp:/{s=\$2} END{printf \"nnp=%s capeff=%s seccomp=%s \", n, e, s}" /proc/self/status; mkdir /tmp/sec-test 2>/dev/null && echo mkdir=ok || echo mkdir=denied'
sec_ex="$(docker exec vm-sec sh -c "${sec_exec_cmd}" 2>&1 </dev/null | tr -d '\r' | tail -1)"
sec_ext="$(docker exec -t vm-sec sh -c "${sec_exec_cmd}" 2>&1 </dev/null | tr -d '\r' | tail -1)"
docker rm -f vm-sec >/dev/null 2>&1; rm -f "${sec_prof}"
case "${sec_cap}|${sec_nr}|${sec_ex}|${sec_ext}" in
  "nnp=1 capeff=0000000000000000 seccomp=2|capeff=0000000000000000 capamb=0000000000000000|nnp=1 capeff=0000000000000000 seccomp=2 mkdir=denied|nnp=1 capeff=0000000000000000 seccomp=2 mkdir=denied")
    record security_posture_is_honoured true "run: ${sec_cap}; user 1000: ${sec_nr}; exec: ${sec_ex}; exec -t: ${sec_ext}" ;;
  *) record security_posture_is_honoured false "run: ${sec_cap}; user 1000: ${sec_nr}; exec: ${sec_ex}; exec -t: ${sec_ext}" ;;
esac

# --- 9. Nothing is left, and the sweep removes the drives ---------------------------------------------------------
pid_vm_p="$(docker inspect -f '{{.Id}}' vm-p 2>/dev/null)"
docker rm -f vm-a vm-p peer-a >/dev/null 2>&1; sleep 2
a="$(ctl microvm status "${id}" | head -1)"; b="$(ctl microvm status "${pid_vm_p}" | head -1)"
# The reaper sweeps drives on its own pass; this one makes sure, then the list must not name either container.
sw="$(ctl microvm -- drives-sweep | head -1)"; dl="$(ctl microvm -- drives-list | tr '\n' ' ')"; left="$(ctl ctr -- leftovers | head -1)"
case "${a}|${b}|${left}" in "ABSENT ${id}|ABSENT ${pid_vm_p}|CLEAN")
    case "${dl}" in *"${id}"*|*"${pid_vm_p}"*) record nothing_left false "drives remain: ${dl}" ;; *) record nothing_left true "${a}; ${b}; ${sw}; ${dl}; ${left}" ;; esac ;;
  *) record nothing_left false "${a}; ${b}; ${sw}; ${dl}; ${left}" ;; esac

passed=true; for s in "${steps[@]}"; do case "$s" in *'"ok":false'*) passed=false ;; esac; done
printf '{"steps":[%s],"passed":%s}\n' "$(IFS=,; echo "${steps[*]}")" "${passed}" > "${REPORT}"
echo "docker-microvm suite: passed=${passed} (report: ${REPORT})"
[ "${passed}" = true ]
