//go:build linux

package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/containerd/log"
	"golang.org/x/sys/unix"

	"github.com/cityhunteur/vesper/shim/internal/bundle"
	"github.com/cityhunteur/vesper/shim/internal/ctrns"
	"github.com/cityhunteur/vesper/shim/internal/warmpool"
)

const (
	microvmStateDir  = "/run/vesper/microvm"
	lifecycleLock    = microvmStateDir + "/lock"
	warmToggleFile   = microvmStateDir + "/warm-pool"
	warmStatsFile    = microvmStateDir + "/warm.stats"
	warmStatsLock    = microvmStateDir + "/.warm-stats.lock"
	memDir           = "/run/vesper/mem"
	memLockFile      = "/run/vesper/mem.lock"
	fcCgroupDir      = "/sys/fs/cgroup/vesper-vms/firecracker"
	fcParentEvents   = "/sys/fs/cgroup/vesper-vms/memory.events"
	defaultMemMinMiB = 256
)

type prestageState struct {
	done    chan struct{}
	slot    string
	sectors uint64
	err     error
}

var (
	prestageMu sync.Mutex
	prestaged  = map[string]*prestageState{}
)

// openJailSocket opens name inside dirFD without following any symlinks, verifies it is
// a Unix socket owned by JailUID, and returns its O_PATH fd so dialing /proc/self/fd/<fd>
// cannot be redirected to another container's socket (SEC-02).
func openJailSocket(dirFD int, name string) (int, error) {
	sfd, err := unix.Openat2(dirFD, name, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(sfd, &st); err != nil {
		_ = unix.Close(sfd)
		return -1, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != JailUID {
		_ = unix.Close(sfd)
		return -1, fmt.Errorf("%s is not a uid-%d socket (mode=%#o uid=%d)", name, JailUID, st.Mode, st.Uid)
	}
	return sfd, nil
}

// linkDriveIntoJail opens rootfs in root-owned DriveDir with O_NOFOLLOW, sets ownership
// and mode on the fd BEFORE exposing it inside the live uid-10000 jail, and links it
// into rootFD as "c.ext4" via Linkat so a compromised Firecracker cannot plant a symlink
// for host root to chown/chmod (SEC-01).
func linkDriveIntoJail(rootfs string, rootFD int) (uint64, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, rootfs, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return 0, fmt.Errorf("open rootfs: %w", err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size <= 0 {
		return 0, fmt.Errorf("rootfs is not a regular non-empty file: %v", err)
	}
	if err := unix.Fchown(fd, JailUID, JailGID); err != nil {
		return 0, fmt.Errorf("fchown rootfs: %w", err)
	}
	if err := unix.Fchmod(fd, 0o600); err != nil {
		return 0, fmt.Errorf("fchmod rootfs: %w", err)
	}
	if err := unix.Linkat(unix.AT_FDCWD, rootfs, rootFD, "c.ext4", 0); err != nil {
		return 0, fmt.Errorf("linkat c.ext4: %w", err)
	}
	return uint64(st.Size) / 512, nil
}

// StartPrestageWarmRootfs hard-links rootfs into the claimed standby microVM's jail,
// calls PATCH /drives/rootfs, and mounts /dev/vda -> /newroot asynchronously right after
// Create so disk mounting overlaps completely with dockerd's network wiring (~75 ms).
func (m *MicroVM) StartPrestageWarmRootfs(id, rootfs string) {
	if !isValidID(id) || rootfs == "" {
		return
	}
	slotRaw, err := os.ReadFile(ctrns.Path(id) + ".warm")
	if err != nil {
		return
	}
	slot := strings.TrimSpace(string(slotRaw))
	if !isValidWarmSlot(slot) {
		return
	}
	ps := &prestageState{done: make(chan struct{}), slot: slot}
	prestageMu.Lock()
	prestaged[id] = ps
	prestageMu.Unlock()

	go func() {
		defer close(ps.done)
		fcPid, ok := findFirecrackerInCgroup(slot)
		if !ok {
			ps.err = fmt.Errorf("standby firecracker not found")
			return
		}
		jailRoot := filepath.Join(JailDir, "firecracker", slot, "root")
		rootFD, err := unix.Open(jailRoot, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			ps.err = err
			return
		}
		defer unix.Close(rootFD)

		sectors, err := linkDriveIntoJail(rootfs, rootFD)
		if err != nil {
			ps.err = err
			return
		}
		ps.sectors = sectors

		runFD, err := unix.Openat2(rootFD, "run", &unix.OpenHow{
			Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
		})
		if err != nil {
			ps.err = err
			return
		}
		defer unix.Close(runFD)
		apiFD, err := openJailSocket(runFD, "firecracker.socket")
		if err != nil {
			ps.err = err
			return
		}
		defer unix.Close(apiFD)
		vsockFD, err := openJailSocket(rootFD, "v.sock")
		if err != nil {
			ps.err = err
			return
		}
		defer unix.Close(vsockFD)

		apiSock := fmt.Sprintf("/proc/self/fd/%d", apiFD)
		vsockSock := fmt.Sprintf("/proc/self/fd/%d", vsockFD)
		ps.err = warmpool.PatchDriveAndMount(apiSock, vsockSock, JailUID, fcPid, true, "/c.ext4", ps.sectors, 10*time.Second)
	}()
}

func takePrestage(id string) *prestageState {
	prestageMu.Lock()
	ps := prestaged[id]
	delete(prestaged, id)
	prestageMu.Unlock()
	if ps != nil {
		<-ps.done
	}
	return ps
}

func unmountSlotRoot(slot string) error {
	fcPid, ok := findFirecrackerInCgroup(slot)
	if !ok {
		return fmt.Errorf("standby firecracker not running")
	}
	jailRoot := filepath.Join(JailDir, "firecracker", slot, "root")
	rootFD, err := unix.Open(jailRoot, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(rootFD)
	vsockFD, err := openJailSocket(rootFD, "v.sock")
	if err != nil {
		return err
	}
	defer unix.Close(vsockFD)
	vsockSock := fmt.Sprintf("/proc/self/fd/%d", vsockFD)
	return warmpool.UnmountRoot(vsockSock, JailUID, fcPid, true, 500*time.Millisecond)
}

func ctrnsLinksDown(id string) {
	nsPath := ctrns.Path(id)
	if !fileExists(nsPath) {
		return
	}
	_ = exec.Command("nsenter", "--net="+nsPath, "sh", "-c",
		"for k in 0 1 2 3; do tc qdisc del dev eth$k ingress 2>/dev/null; ip link del vd$k 2>/dev/null; done; ip link del vn0 2>/dev/null; ip link del vs0 2>/dev/null; ip link del vh1 2>/dev/null; iptables -w -t nat -F VESPER_DNS 2>/dev/null; iptables -w -F VESPER_DNS_IN 2>/dev/null; iptables -w -F VESPER_DNS_REPLY 2>/dev/null").Run()
}

// tryWarmLaunch is the single owner for handing off a standby microVM claimed at
// Create ($CTRNS/<id>.warm) (ARC-01). Returns (pid, true, nil) on a warm hit,
// (0, true, err) on a hard error, or (0, false, nil) after cleanly tearing down
// the standby slot so vesper-microvm launch runs a clean cold boot.
func (m *MicroVM) tryWarmLaunch(ctx context.Context, id, rootfs string, extra []string) (int, bool, error) {
	if !isValidID(id) {
		return 0, false, nil
	}
	warmFile := ctrns.Path(id) + ".warm"
	slotRaw, err := os.ReadFile(warmFile)
	if err != nil {
		return 0, false, nil
	}
	slot := strings.TrimSpace(string(slotRaw))
	if !isValidWarmSlot(slot) {
		return 0, false, nil
	}
	// Await any Create-time pre-stage before deciding eligibility or touching the jail.
	ps := takePrestage(id)
	wasPrestaged := ps != nil && ps.err == nil && ps.slot == slot
	fallback := func() (int, bool, error) {
		// Always attempt clean unmount of any pre-staged ext4 rootfs even if prestage errored,
		// then kill the standby VMM (waiting for exit) and strip vd0/vn0/tc before cold boot
		// touches the same drive and network namespace (COR-01, ARC-01, REL-02).
		_ = unmountSlotRoot(slot)
		dropWarmSlot(slot)
		ctrnsLinksDown(id)
		_ = os.Remove(warmFile)
		incWarmStat("misses")
		triggerWarmRefill(0)
		return 0, false, nil
	}

	// Parse extra args and enforce the strict warm allow-list (SEC-04).
	memMiB := defaultMemMinMiB
	vcpus := 1
	var cpuMax string
	hasCtrns := false
	for i := 0; i < len(extra); i++ {
		switch extra[i] {
		case "--ctrns":
			hasCtrns = true
		case "--mem-mib":
			if i+1 >= len(extra) {
				return fallback()
			}
			i++
			v, err := strconv.Atoi(extra[i])
			if err != nil || v < defaultMemMinMiB {
				return fallback()
			}
			memMiB = v + v%2
		case "--vcpus":
			if i+1 >= len(extra) {
				return fallback()
			}
			i++
			v, err := strconv.Atoi(extra[i])
			if err != nil || v != 1 {
				return fallback()
			}
			vcpus = v
		case "--cpu-quota":
			if i+1 >= len(extra) {
				return fallback()
			}
			i++
			qStr, pStr, ok := strings.Cut(extra[i], ":")
			q, errQ := strconv.ParseUint(qStr, 10, 64)
			p, errP := strconv.ParseUint(pStr, 10, 64)
			if !ok || errQ != nil || errP != nil || q < 1000 || p < 1000 || p > 1000000 {
				return fallback()
			}
			cpuMax = fmt.Sprintf("%d %d", q+p/4, p)
		default:
			// --share-net, --volume, --docker-api, --reserve-memory, --test-crash, etc. -> cold fallback.
			return fallback()
		}
	}
	if !hasCtrns || vcpus != 1 || rootfs == "" {
		return fallback()
	}
	if fileExists(filepath.Join(microvmStateDir, "test-no-balloon")) || fileExists(filepath.Join(microvmStateDir, "test-net-fail")) {
		return fallback()
	}
	if memMiB != warmDefaultMemMiB() {
		return fallback()
	}
	if ps != nil && ps.err != nil {
		// Prestage failed; fall back cleanly to cold boot.
		return fallback()
	}
	fcPid, ok := findFirecrackerInCgroup(slot)
	if !ok {
		return fallback()
	}

	tStart := time.Now()
	mac := containerMAC(id)

	// Single nsenter using `tc -batch -` (1 tc process instead of 9) to wire eth0 <-> existing vd0
	// and optionally configure VESPER_DNS on existing vn0.
	tNet := time.Now()
	addr, gw, mtu, dnsCIDR, netStatus, netErr := wireWarmNetns(ctx, ctrns.Path(id), mac)
	netMS := time.Since(tNet).Milliseconds()
	if netStatus == warmNetIneligible {
		return fallback()
	}
	if netErr != nil {
		_ = unmountSlotRoot(slot)
		dropWarmSlot(slot)
		ctrnsLinksDown(id)
		_ = os.Remove(warmFile)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR network: %v", id, netErr)
	}

	// Atomically adopt standby cgroup (keeping Firecracker in its original cgroup v2 directory so
	// 100% of boot memory charges stay under memory.max, ARC-02/SEC-05), rename jail, and transfer
	// memadmit under mem.lock + lifecycleLock with zero sweep window (REL-04/SEC-03).
	tHandoff := time.Now()
	lockFD, err := acquireFlock(lifecycleLock)
	if err != nil {
		return fallback()
	}
	if _, already := findFirecrackerInCgroup(id); already {
		releaseFlock(lockFD)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR %s already running", id, id)
	}
	if fileExists(filepath.Join(microvmStateDir, "records", id)) || fileExists(filepath.Join(microvmStateDir, "netns", id)) {
		releaseFlock(lockFD)
		return fallback()
	}
	_ = snapshotParentOOM(id)
	ceiling := ceilingBytes(memMiB)
	if err := adoptStandbyCgroup(slot, id, ceiling, cpuMax); err != nil {
		releaseFlock(lockFD)
		_ = unmountSlotRoot(slot)
		dropWarmSlot(slot)
		ctrnsLinksDown(id)
		_ = os.Remove(warmFile)
		_ = m.Cleanup(context.Background(), id, false)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR warm cgroup handoff: %v", id, err)
	}
	newJail := filepath.Join(JailDir, "firecracker", id)
	oldJail := filepath.Join(JailDir, "firecracker", slot)
	if err := transferJailAndMemAdmit(slot, id, oldJail, newJail); err != nil {
		releaseFlock(lockFD)
		_ = os.Remove(filepath.Join(microvmStateDir, "cgroup."+id))
		_ = os.Remove(warmFile)
		_ = m.Cleanup(context.Background(), id, false)
		dropWarmSlot(slot)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR warm handoff: %v", id, err)
	}
	newLog := m.LogPath(id)
	oldLog := m.LogPath(slot)
	_ = os.Remove(newLog)
	_ = os.Remove(newLog + ".1")
	_ = os.Remove(newLog + ".moved")
	if fileExists(oldLog) {
		if os.Rename(oldLog, newLog) == nil {
			_ = os.WriteFile(oldLog+".moved", []byte(newLog+"\n"), 0o600)
		}
	}
	_ = os.Remove("/var/log/.vesper-microvm-" + slot + ".pipe")
	_ = os.Remove(warmFile)
	releaseFlock(lockFD)
	handoffMS := time.Since(tHandoff).Milliseconds()

	jailRoot := filepath.Join(newJail, "root")
	rootFD, err := unix.Open(jailRoot, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = m.Cleanup(context.Background(), id, false)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR open jail root: %v", id, err)
	}
	defer unix.Close(rootFD)

	var sectors uint64
	if wasPrestaged {
		sectors = ps.sectors
	} else {
		var lerr error
		sectors, lerr = linkDriveIntoJail(rootfs, rootFD)
		if lerr != nil {
			_ = m.Cleanup(context.Background(), id, false)
			return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR warm drive link: %v", id, lerr)
		}
	}

	// Open the exact socket inodes via openat2(O_PATH|O_NOFOLLOW, RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS)
	// and verify Fstat S_IFSOCK + JailUID + SO_PEERCRED (UID == 10000 && PID == fcPid) (SEC-01, SEC-02).
	tCfg := time.Now()
	vsockFD, err := openJailSocket(rootFD, "v.sock")
	if err != nil {
		_ = m.Cleanup(context.Background(), id, false)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR open vsock: %v", id, err)
	}
	defer unix.Close(vsockFD)
	req := warmpool.ConfigureReq{
		MAC:             mac,
		Addr:            addr,
		Gateway:         gw,
		MTU:             mtu,
		ExpectedSectors: sectors,
		DNS:             dnsCIDR,
		TestNetFail:     fileExists(filepath.Join(microvmStateDir, "test-warm-net-fail")),
	}
	vsockSock := fmt.Sprintf("/proc/self/fd/%d", vsockFD)
	var cfgErr error
	if wasPrestaged {
		cfgErr = warmpool.ConfigureOnly(vsockSock, JailUID, fcPid, true, req, 10*time.Second)
	} else {
		runFD, rerr := unix.Openat2(rootFD, "run", &unix.OpenHow{
			Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
		})
		if rerr != nil {
			_ = m.Cleanup(context.Background(), id, false)
			return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR open jail run: %v", id, rerr)
		}
		apiFD, aerr := openJailSocket(runFD, "firecracker.socket")
		_ = unix.Close(runFD)
		if aerr != nil {
			_ = m.Cleanup(context.Background(), id, false)
			return 0, true, fmt.Errorf("vesper-microvm launch %s: ERR open api sock: %v", id, aerr)
		}
		apiSock := fmt.Sprintf("/proc/self/fd/%d", apiFD)
		cfgErr = warmpool.PatchAndConfigure(apiSock, vsockSock, JailUID, fcPid, true, "/c.ext4", req, 10*time.Second)
		_ = unix.Close(apiFD)
	}
	cfgMS := time.Since(tCfg).Milliseconds()
	if cfgErr != nil {
		incWarmStat("failures")
		_ = m.Cleanup(context.Background(), id, false)
		triggerWarmRefill(0)
		return 0, true, fmt.Errorf("vesper-microvm launch %s: FAILED %s warm-configure: %v", id, id, cfgErr)
	}

	incWarmStat("hits")
	// Defer background refill so short-lived containers complete with zero CPU contention;
	// FastDeleteDocker also kicks off immediate refill as soon as the container finishes.
	triggerWarmRefill(300 * time.Millisecond)

	log.G(ctx).WithFields(log.Fields{
		"task": id, "net_ms": netMS, "handoff_ms": handoffMS, "cfg_ms": cfgMS, "prestaged": wasPrestaged,
	}).Infof("LAUNCHED %s pid=%d boot_ms=%d prep_ms=%d mode=warm", id, fcPid, cfgMS, time.Since(tStart).Milliseconds()-cfgMS)
	return fcPid, true, nil
}

// FastDeleteDocker tears down a simple Docker container's microVM, cgroup, jail, logs,
// memadmit booking, and network namespace in-process in ~5 ms instead of spawning two
// vesper-microvm shell invocations (~85 ms). Returns false if anything non-trivial is
// present so the caller falls back to Cleanup + ctrns.Release.
func (m *MicroVM) FastDeleteDocker(ctx context.Context, id string) bool {
	if !isValidID(id) {
		return false
	}
	if fileExists(filepath.Join(microvmStateDir, "netns", id)) ||
		fileExists(filepath.Join(microvmStateDir, "unfs", id+".pid")) ||
		fileExists(filepath.Join(microvmStateDir, "test-listen."+id)) {
		return false
	}
	lockFD, err := acquireFlock(lifecycleLock)
	if err != nil {
		return false
	}
	defer releaseFlock(lockFD)

	// Do not fast-delete if the jail links any named volumes (Cleanup has special wait semantics).
	jailRoot := filepath.Join(JailDir, "firecracker", id, "root")
	if matches, _ := filepath.Glob(filepath.Join(jailRoot, "vol*.ext4")); len(matches) > 0 {
		return false
	}

	// Let vesper-microvm cleanup handle OOM kills so the exact 3-way OOM diagnosis message stays in one place.
	cgName := cgroupNameFor(id)
	cgDir := filepath.Join(fcCgroupDir, cgName)
	if hasOOMKill(cgDir) {
		return false
	}

	// Kill Firecracker exclusively via pidfd_send_signal after verifying cgroup membership (COR-02).
	if pids := readCgroupPIDs(cgDir); len(pids) > 0 {
		var pfds []int
		wantCG := "/vesper-vms/firecracker/" + cgName
		for _, p := range pids {
			fd, err := unix.PidfdOpen(p, 0)
			if err != nil {
				if err == unix.ESRCH {
					continue
				}
				for _, openFD := range pfds {
					_ = unix.Close(openFD)
				}
				return false
			}
			if procCgroup(p) != wantCG {
				_ = unix.Close(fd)
				continue
			}
			_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
			pfds = append(pfds, fd)
		}
		for _, fd := range pfds {
			pollWait(fd, 2*time.Second)
			_ = unix.Close(fd)
		}
	}
	if hasOOMKill(cgDir) {
		return false
	}

	diskJailPath := filepath.Join(JailDir, "firecracker", id)
	tmpfsJailPath := filepath.Join("/srv/jailer/firecracker", id)
	_ = os.RemoveAll(diskJailPath)
	_ = os.RemoveAll(tmpfsJailPath)
	_ = os.Remove("/var/log/.vesper-microvm-" + id + ".pipe")
	lf := m.LogPath(id)
	_ = os.Remove(lf)
	_ = os.Remove(lf + ".1")
	_ = os.Remove(lf + ".moved")
	_ = os.Remove(filepath.Join(microvmStateDir, "oom0."+id))
	_ = os.Remove(filepath.Join(microvmStateDir, "records", id))

	// Remove the microVM cgroup (brief retry while kernel drains dead task refs).
	for range 50 {
		if err := os.Remove(cgDir); err == nil || os.IsNotExist(err) {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Never remove the cgroup mapping or release memory admission if cgroup or jail remains (D-029, SEC-08, judge A).
	if fileExists(cgDir) || fileExists(diskJailPath) || fileExists(tmpfsJailPath) {
		return false
	}
	_ = os.Remove(filepath.Join(microvmStateDir, "cgroup."+id))

	// Release container network namespace (kill holder via verified pidfd + umount destroys taps/tc/iptables).
	if ps := takePrestage(id); ps != nil {
		_ = unmountSlotRoot(ps.slot)
	}
	nsPath := ctrns.Path(id)
	if raw, err := os.ReadFile(nsPath + ".warm"); err == nil {
		slot := strings.TrimSpace(string(raw))
		if isValidWarmSlot(slot) {
			_ = unmountSlotRoot(slot)
			dropWarmSlot(slot)
		}
		_ = os.Remove(nsPath + ".warm")
	}
	if raw, err := os.ReadFile(nsPath + ".holder"); err == nil {
		pid, start := parseHolderRecord(string(raw))
		if pid > 1 && start != "" {
			if pfd, err := unix.PidfdOpen(pid, 0); err == nil {
				// Re-verify starttime AFTER PidfdOpen before sending SIGKILL through the pidfd (COR-02).
				if got, serr := warmpool.ProcStartTime(pid); serr == nil && got == start {
					_ = unix.PidfdSendSignal(pfd, unix.SIGKILL, nil, 0)
				}
				_ = unix.Close(pfd)
			}
		}
	}
	_ = unix.Unmount(nsPath, 0)
	_ = os.Remove(nsPath)
	_ = os.Remove(nsPath + ".holder")
	if fileExists(nsPath) {
		return false
	}

	// Release memory admission under mem.lock.
	if err := releaseMemAdmit(id); err != nil {
		return false
	}

	// Kick off async standby refill immediately now that this container is finished.
	if raw, err := os.ReadFile(warmToggleFile); err == nil && strings.TrimSpace(string(raw)) == "on" {
		triggerWarmRefill(0)
	}
	return true
}

type warmNetResult int

const (
	warmNetOK warmNetResult = iota
	warmNetIneligible
	warmNetError
)

func wireWarmNetns(ctx context.Context, nsPath, mac string) (addr, gw string, mtu int, dns string, status warmNetResult, err error) {
	// Single nsenter with `tc -batch -` (1 tc invocation instead of 9).
	script := `set -e
MAC=$1
IFS_DATA=$(ip -o link | awk -F": " '{print $2}' | sed 's/@.*//' | grep -Ev '^(lo|vd0|vn0)$' | sort | tr '\n' ' ' | sed 's/ $//')
[ "$IFS_DATA" = "eth0" ] || { echo "INELIGIBLE ifs=$IFS_DATA"; exit 2; }
ADDR=$(ip -o -4 addr show dev eth0 | awk '{print $4}')
[ "$(printf "%s\n" "$ADDR" | grep -c .)" = 1 ] || { echo "ERR eth0 needs exactly one IPv4 address, it has: ${ADDR:-none}"; exit 1; }
[ -z "$(ip -o -6 addr show dev eth0 scope global 2>/dev/null)" ] || { echo "ERR IPv6 networks are refused for the vesper runtime (ADR 0011)"; exit 1; }
MTU=$(ip -o link show dev eth0 | sed -n 's/.* mtu \([0-9]*\).*/\1/p')
case "$MTU" in ""|*[!0-9]*) echo "ERR eth0 has no MTU"; exit 1 ;; esac
ETH_MAC=$(ip -o link show dev eth0 | sed -n 's/.* link\/ether \([0-9a-f:]*\).*/\1/p')
GW=$(ip route | awk '/^default/ {for (i=1;i<NF;i++) { if ($i=="via") g=$(i+1); if ($i=="dev") d=$(i+1) }; if (d=="eth0") { print g; exit } }')
IP=${ADDR%/*}
DNS=""
RULES=$(iptables -w -t nat -S DOCKER_OUTPUT 2>/dev/null) && CHAIN=0 || CHAIN=1
UDP=$(printf "%s\n" "$RULES" | sed -n '/-p udp/s/.*--to-destination 127\.0\.0\.11:\([0-9]*\).*/\1/p' | head -1)
TCP=$(printf "%s\n" "$RULES" | sed -n '/-p tcp/s/.*--to-destination 127\.0\.0\.11:\([0-9]*\).*/\1/p' | head -1)
if [ "$CHAIN" = 0 ]; then
  case "$UDP:$TCP" in *[!0-9:]*|:|*:|:*) echo "ERR DNS link: dockerd DOCKER_OUTPUT names no resolver ports"; exit 1 ;; esac
  # TD-105: isolate dockerd embedded DNS outbound queries to ports 61000-61999 (outside the guest's
  # default 32768-60999 range) so replies to explicit --dns servers reach the netns resolver without
  # intercepting the guest's own DNS traffic.
  echo "61000 61999" > /proc/sys/net/ipv4/ip_local_port_range
fi
ip link set dev vd0 mtu "$MTU" up
install_tc() {
  MODE=$1
  {
    echo "qdisc add dev eth0 ingress"
    if [ "$CHAIN" = 0 ] && [ -n "$ETH_MAC" ]; then
      if [ "$MODE" = skbmod ]; then
        echo "filter add dev eth0 parent ffff: prio 1 protocol ip flower dst_ip $IP ip_proto udp src_port 53 dst_port 61000-61999 action skbmod set dmac $ETH_MAC pipe action ok"
        echo "filter add dev eth0 parent ffff: prio 2 protocol ip flower dst_ip $IP ip_proto tcp src_port 53 dst_port 61000-61999 action skbmod set dmac $ETH_MAC pipe action ok"
      else
        echo "filter add dev eth0 parent ffff: prio 1 protocol ip flower dst_ip $IP ip_proto udp src_port 53 dst_port 61000-61999 action pedit ex munge eth dst set $ETH_MAC pipe action ok"
        echo "filter add dev eth0 parent ffff: prio 2 protocol ip flower dst_ip $IP ip_proto tcp src_port 53 dst_port 61000-61999 action pedit ex munge eth dst set $ETH_MAC pipe action ok"
      fi
      echo "filter add dev eth0 parent ffff: prio 3 protocol arp flower arp_tip $IP arp_op reply dst_mac $ETH_MAC action ok"
    fi
    if [ "$MODE" = skbmod ]; then
      echo "filter add dev eth0 parent ffff: prio 4 protocol ip flower dst_ip $IP action skbmod set dmac $MAC pipe action mirred egress redirect dev vd0"
      echo "filter add dev eth0 parent ffff: prio 5 protocol arp flower arp_tip $IP action skbmod set dmac $MAC pipe action mirred egress redirect dev vd0"
    else
      echo "filter add dev eth0 parent ffff: prio 4 protocol ip flower dst_ip $IP action pedit ex munge eth dst set $MAC pipe action mirred egress redirect dev vd0"
      echo "filter add dev eth0 parent ffff: prio 5 protocol arp flower arp_tip $IP action pedit ex munge eth dst set $MAC pipe action mirred egress redirect dev vd0"
    fi
    echo "filter add dev eth0 parent ffff: prio 9 matchall action mirred egress redirect dev vd0"
    echo "qdisc add dev vd0 ingress"
    echo "filter add dev vd0 parent ffff: prio 1 protocol ip flower src_mac $MAC src_ip $IP action mirred egress redirect dev eth0"
    echo "filter add dev vd0 parent ffff: prio 2 protocol arp flower src_mac $MAC arp_sip $IP arp_sha $MAC action mirred egress redirect dev eth0"
    echo "filter add dev vd0 parent ffff: prio 9 matchall action drop"
  } | tc -batch -
}
install_tc skbmod 2>/dev/null || {
  tc qdisc del dev eth0 ingress 2>/dev/null || true
  tc qdisc del dev vd0 ingress 2>/dev/null || true
  install_tc pedit
}
if [ "$CHAIN" = 0 ]; then
  ip addr add 169.254.78.1/30 dev vn0
  ip link set dev vn0 up
  echo 1 > /proc/sys/net/ipv4/conf/vn0/route_localnet
  iptables -w -t nat -N VESPER_DNS 2>/dev/null || iptables -w -t nat -F VESPER_DNS
  iptables -w -N VESPER_DNS_IN 2>/dev/null || iptables -w -F VESPER_DNS_IN
  iptables -w -N VESPER_DNS_REPLY 2>/dev/null || iptables -w -F VESPER_DNS_REPLY
  iptables -w -t nat -C PREROUTING -i vn0 -j VESPER_DNS 2>/dev/null || iptables -w -t nat -A PREROUTING -i vn0 -j VESPER_DNS
  iptables -w -C INPUT -i vn0 -j VESPER_DNS_IN 2>/dev/null || iptables -w -A INPUT -i vn0 -j VESPER_DNS_IN
  iptables -w -C INPUT -i eth+ -j VESPER_DNS_REPLY 2>/dev/null || iptables -w -A INPUT -i eth+ -j VESPER_DNS_REPLY
  iptables -w -t nat -A VESPER_DNS -s 169.254.78.2 -d 169.254.78.1 -p udp --dport 53 -j DNAT --to-destination "127.0.0.11:$UDP"
  iptables -w -t nat -A VESPER_DNS -s 169.254.78.2 -d 169.254.78.1 -p tcp --dport 53 -j DNAT --to-destination "127.0.0.11:$TCP"
  iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p tcp --syn -m conntrack --ctstate DNAT -m connlimit --connlimit-above 16 -j DROP
  iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p udp -m conntrack --ctstate DNAT --ctorigdst 169.254.78.1 --ctorigdstport 53 -j ACCEPT
  iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p tcp -m conntrack --ctstate DNAT --ctorigdst 169.254.78.1 --ctorigdstport 53 -j ACCEPT
  iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT
  iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT
  DNS="169.254.78.2/30"
else
  ip link set dev vn0 down 2>/dev/null || true
fi
printf "OK|%s|%s|%s|%s\n" "$ADDR" "$GW" "$MTU" "$DNS"`

	cmd := exec.CommandContext(ctx, "nsenter", "--net="+nsPath, "sh", "-c", script, "sh", mac)
	out, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(out))
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok && ee.ExitCode() == 2 {
			return "", "", 0, "", warmNetIneligible, nil
		}
		return "", "", 0, "", warmNetError, fmt.Errorf("%s", strings.TrimPrefix(outStr, "ERR "))
	}
	for _, line := range strings.Split(outStr, "\n") {
		if strings.HasPrefix(line, "OK|") {
			parts := strings.Split(line, "|")
			if len(parts) == 5 {
				m, err := strconv.Atoi(parts[3])
				if err == nil {
					return parts[1], parts[2], m, parts[4], warmNetOK, nil
				}
			}
		}
	}
	return "", "", 0, "", warmNetError, fmt.Errorf("malformed netns output: %s", outStr)
}

func containerMAC(id string) string {
	sum := sha256.Sum256([]byte(id))
	hx := hex.EncodeToString(sum[:5])
	return fmt.Sprintf("02:%s:%s:%s:%s:%s", hx[0:2], hx[2:4], hx[4:6], hx[6:8], hx[8:10])
}

func warmDefaultMemMiB() int {
	sysMiB := bundle.SystemMemMiB()
	if sysMiB <= 0 {
		sysMiB = 2048
	}
	m := sysMiB / 4
	if m > bundle.OpenMaxMiB {
		m = bundle.OpenMaxMiB
	}
	if m < defaultMemMinMiB {
		m = defaultMemMinMiB
	}
	return m + m%2
}

func ceilingBytes(memMiB int) int64 {
	return int64(memMiB+96+(memMiB-defaultMemMinMiB)/128) * (1 << 20)
}

func isValidWarmSlot(s string) bool {
	return strings.HasPrefix(s, "warm-") && isValidID(s)
}

func isValidID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func acquireFlock(path string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return -1, err
	}
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return -1, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func releaseFlock(fd int) {
	_ = unix.Flock(fd, unix.LOCK_UN)
	_ = unix.Close(fd)
}

func readCgroupPIDs(cgDir string) []int {
	raw, err := os.ReadFile(filepath.Join(cgDir, "cgroup.procs"))
	if err != nil {
		return nil
	}
	var out []int
	for _, f := range strings.Fields(string(raw)) {
		if p, err := strconv.Atoi(f); err == nil && p > 1 {
			out = append(out, p)
		}
	}
	return out
}

func cgroupNameFor(id string) string {
	if raw, err := os.ReadFile(filepath.Join(microvmStateDir, "cgroup."+id)); err == nil {
		if name := strings.TrimSpace(string(raw)); isValidID(name) {
			return name
		}
	}
	return id
}

func procCgroup(pid int) string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "0::"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func findFirecrackerInCgroup(id string) (int, bool) {
	for _, pid := range readCgroupPIDs(filepath.Join(fcCgroupDir, cgroupNameFor(id))) {
		var st unix.Stat_t
		if err := unix.Stat(fmt.Sprintf("/proc/%d", pid), &st); err != nil || st.Uid != JailUID {
			continue
		}
		if comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil && strings.TrimSpace(string(comm)) == "firecracker" {
			return pid, true
		}
	}
	return 0, false
}

func verifyMemDir() error {
	var st unix.Stat_t
	if err := unix.Lstat(memDir, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 {
		return fmt.Errorf("memory ledger %s is not a root-owned directory", memDir)
	}
	return nil
}

// transferJailAndMemAdmit renames the jail and the memadmit ledger entry under a single
// mem.lock acquisition (refreshing mtime) so concurrent committed() scans can never observe
// either the old or new booking without a backing jail (REL-04, SEC-03).
func transferJailAndMemAdmit(slot, id, oldJail, newJail string) error {
	if err := verifyMemDir(); err != nil {
		return err
	}
	fd, err := acquireFlock(memLockFile)
	if err != nil {
		return err
	}
	defer releaseFlock(fd)
	src := filepath.Join(memDir, "shim."+slot)
	dst := filepath.Join(memDir, "shim."+id)
	if !fileExists(src) || fileExists(dst) {
		return fmt.Errorf("memadmit entry missing or target exists")
	}
	_ = os.RemoveAll(newJail)
	if err := os.Rename(oldJail, newJail); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		if rbErr := os.Rename(newJail, oldJail); rbErr != nil {
			now := time.Now()
			_ = os.Chtimes(src, now, now)
			return fmt.Errorf("rename ledger %s->%s (%w); rollback jail %s->%s failed (%v)", src, dst, err, newJail, oldJail, rbErr)
		}
		return err
	}
	now := time.Now()
	_ = os.Chtimes(dst, now, now)
	return nil
}

func releaseMemAdmit(id string) error {
	if err := verifyMemDir(); err != nil {
		return err
	}
	fd, err := acquireFlock(memLockFile)
	if err != nil {
		return err
	}
	defer releaseFlock(fd)
	_ = os.Remove(filepath.Join(memDir, "shim."+id))
	return nil
}

// adoptStandbyCgroup keeps Firecracker inside its original standby cgroup v2 directory
// (cgroup v2 does not support directory rename, and moving cgroup.procs reparents boot
// memory charges) and records the mapping in $STATE/cgroup.<id> (ARC-02, SEC-05).
func adoptStandbyCgroup(slot, id string, ceiling int64, cpuMax string) error {
	cgDir := filepath.Join(fcCgroupDir, slot)
	if err := os.WriteFile(filepath.Join(cgDir, "pids.max"), []byte("256\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(cgDir, "memory.max"), []byte(strconv.FormatInt(ceiling, 10)+"\n"), 0o644); err != nil {
		return err
	}
	if cpuMax != "" {
		if err := os.WriteFile(filepath.Join(cgDir, "cpu.max"), []byte(cpuMax+"\n"), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(microvmStateDir, "cgroup."+id), []byte(slot+"\n"), 0o600)
}

func snapshotParentOOM(id string) error {
	raw, err := os.ReadFile(fcParentEvents)
	if err != nil {
		return err
	}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("oom ")) {
			val := strings.TrimSpace(string(line[4:]))
			return os.WriteFile(filepath.Join(microvmStateDir, "oom0."+id), []byte(val+"\n"), 0o600)
		}
	}
	return nil
}

func hasOOMKill(cgDir string) bool {
	raw, err := os.ReadFile(filepath.Join(cgDir, "memory.events"))
	if err != nil {
		return false
	}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("oom_kill ")) {
			n, _ := strconv.Atoi(strings.TrimSpace(string(line[9:])))
			return n > 0
		}
	}
	return false
}

func parseHolderRecord(s string) (int, string) {
	var pid int
	var start string
	for _, f := range strings.Fields(s) {
		if v, ok := strings.CutPrefix(f, "pid="); ok {
			pid, _ = strconv.Atoi(v)
		} else if v, ok := strings.CutPrefix(f, "start="); ok {
			start = v
		}
	}
	return pid, start
}

func pollWait(fd int, timeout time.Duration) {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return
		}
		ms := int(rem.Milliseconds())
		if ms < 1 {
			ms = 1
		}
		n, err := unix.Poll(fds, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n > 0 {
			return
		}
	}
}

func dropWarmSlot(slot string) {
	_ = exec.Command(microvmBin, "warm-pool", "drop-slot", slot).Run()
}

func triggerWarmRefill(delay time.Duration) {
	// Double-fork through a tiny shell child that immediately exits and is reaped by a goroutine
	// so refill workers are reparented to init and never accumulate as zombies in a long-lived shim (REL-05).
	body := "setsid " + microvmBin + " warm-pool refill-async </dev/null >/dev/null 2>&1 &"
	if delay > 0 {
		sec := fmt.Sprintf("%.3f", delay.Seconds())
		body = "setsid sh -c 'sleep " + sec + "; exec " + microvmBin + " warm-pool refill-async' </dev/null >/dev/null 2>&1 &"
	}
	cmd := exec.Command("sh", "-c", body)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if devNull, err := os.OpenFile("/dev/null", os.O_RDWR, 0); err == nil {
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = devNull
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
		}
		devNull.Close()
	}
}

func incWarmStat(key string) {
	fd, err := acquireFlock(warmStatsLock)
	if err != nil {
		return
	}
	defer releaseFlock(fd)
	counts := map[string]int{"hits": 0, "misses": 0, "refills": 0, "failures": 0}
	if raw, err := os.ReadFile(warmStatsFile); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				counts[strings.TrimSpace(k)], _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
	}
	counts[key]++
	body := fmt.Sprintf("hits=%d\nmisses=%d\nrefills=%d\nfailures=%d\n",
		counts["hits"], counts["misses"], counts["refills"], counts["failures"])
	tmp := warmStatsFile + ".tmp"
	if os.WriteFile(tmp, []byte(body), 0o600) == nil {
		_ = os.Rename(tmp, warmStatsFile)
	}
}
