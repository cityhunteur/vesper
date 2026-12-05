//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/cityhunteur/vesper/shim/internal/warmpool"
	"golang.org/x/sys/unix"
)

const (
	warmStandbyMarker = "/run/vesper-warm-standby"
	mountRootLockPath = "/run/vesper-mountroot.lock"
	rootMountedPath   = "/run/vesper-root-mounted"
	configureLockPath = "/run/vesper-configure.lock"
	configuredPath    = "/run/vesper-configured"
)

// mountRootOnly handles the one-shot MOUNT_ROOT command sent during Create-time
// pre-staging (overlapped with dockerd network wiring).
func mountRootOnly(expectedSectors uint64) error {
	if _, err := os.Stat(warmStandbyMarker); err != nil {
		return fmt.Errorf("not a warm standby guest")
	}
	if _, err := os.Stat(configureLockPath); err == nil {
		return fmt.Errorf("guest configure already claimed")
	}
	if _, err := os.Stat(configuredPath); err == nil {
		return fmt.Errorf("guest already configured")
	}
	if expectedSectors == 0 {
		return fmt.Errorf("expected_sectors must be positive")
	}
	lf, err := os.OpenFile(mountRootLockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("mountroot already claimed: %w", err)
	}
	_ = lf.Close()
	if err := mountRootDrive(expectedSectors); err != nil {
		return fmt.Errorf("mount rootfs: %w", err)
	}
	return os.WriteFile(rootMountedPath, []byte(strconv.FormatUint(expectedSectors, 10)+"\n"), 0o600)
}

// unmountPrestagedRoot cleanly unmounts /newroot if a claimed standby VM falls back to
// cold boot or is deleted before Start. Refused once CONFIGURE has completed.
func unmountPrestagedRoot() error {
	if _, err := os.Stat(warmStandbyMarker); err != nil {
		return fmt.Errorf("not a warm standby guest")
	}
	if _, err := os.Stat(configureLockPath); err == nil {
		return fmt.Errorf("guest configure already claimed")
	}
	if _, err := os.Stat(configuredPath); err == nil {
		return fmt.Errorf("guest already configured")
	}
	if _, err := os.Stat(rootMountedPath); err != nil {
		return nil
	}
	_ = unix.Unmount("/newroot/dev/pts", 0)
	_ = unix.Unmount("/newroot/dev", 0)
	_ = unix.Unmount("/newroot/sys", unix.MNT_DETACH)
	_ = unix.Unmount("/newroot/proc", unix.MNT_DETACH)
	if err := unix.Unmount("/newroot", 0); err != nil {
		return fmt.Errorf("unmount /newroot: %w", err)
	}
	_ = os.Remove(rootMountedPath)
	return nil
}

// configureGuest handles the one-shot CONFIGURE command inside a pre-booted warm standby guest
// (TD-100: SEC-02, SEC-05, SEC-08, REL-04, REL-05, REL-06, ARC-02).
func configureGuest(r io.Reader) error {
	if _, err := os.Stat(warmStandbyMarker); err != nil {
		return fmt.Errorf("not a warm standby guest")
	}
	// Atomically claim one-shot configure lock; never remove on failure (SEC-02).
	lf, err := os.OpenFile(configureLockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("configure already claimed: %w", err)
	}
	_ = lf.Close()

	raw, err := io.ReadAll(io.LimitReader(r, warmpool.MaxConfigureBytes+1))
	if err != nil {
		return fmt.Errorf("read configure payload: %w", err)
	}
	req, ent, pfx, gw, err := warmpool.DecodeConfigure(raw)
	if err != nil {
		return err
	}

	if req.TestNetFail {
		return fmt.Errorf("VESPER-NET-FAILED test")
	}

	// 1. Re-seed guest CRNG before any network or container work (SEC-05).
	if err := injectEntropy(ent); err != nil {
		return fmt.Errorf("reseed entropy: %w", err)
	}
	// 2. Sync guest wall clock to host CLOCK_REALTIME (SEC-05).
	ts := unix.NsecToTimespec(req.ClockUnixNS)
	if err := unix.ClockSettime(unix.CLOCK_REALTIME, &ts); err != nil {
		return fmt.Errorf("set wall clock: %w", err)
	}

	// 3. Configure eth0 strictly in DOWN -> MAC -> MTU -> UP -> IP/route order (SEC-08, ARC-02).
	if err := configureEth0(req.MAC, req.MTU, pfx, gw); err != nil {
		return fmt.Errorf("VESPER-NET-FAILED eth0: %w", err)
	}

	// 4. Optional DNS link (eth1 -> 169.254.78.2/30 + 127.0.0.11 forwarders, REL-06).
	if req.DNS != "" {
		if err := configureDNSLink(req.DNS); err != nil {
			return fmt.Errorf("VESPER-DNS-FAILED %w", err)
		}
	}

	// 5. Verify pre-staged rootfs mount (matching expected sectors) or mount /dev/vda now (REL-04, SEC-08).
	if raw, err := os.ReadFile(rootMountedPath); err == nil {
		got, perr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
		if perr != nil || got != req.ExpectedSectors {
			return fmt.Errorf("pre-staged rootfs sectors=%d, want %d", got, req.ExpectedSectors)
		}
	} else {
		if err := mountRootDrive(req.ExpectedSectors); err != nil {
			return fmt.Errorf("mount rootfs: %w", err)
		}
	}

	// 6. Publish ready marker only after every step succeeded (SEC-02, REL-05).
	rf, err := os.OpenFile(configuredPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("publish configured marker: %w", err)
	}
	return rf.Close()
}

// injectEntropy credits 512 bits of host entropy via RNDADDENTROPY and forces immediate
// CRNG reseed via RNDRESEEDCRNG (SEC-05).
func injectEntropy(seed []byte) error {
	if len(seed) != warmpool.EntropyBytes {
		return fmt.Errorf("expected %d entropy bytes, got %d", warmpool.EntropyBytes, len(seed))
	}
	f, err := os.OpenFile("/dev/urandom", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	// struct rand_pool_info { int entropy_count; int buf_size; __u32 buf[]; }
	var buf [8 + warmpool.EntropyBytes]byte
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(seed)*8))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(seed)))
	copy(buf[8:], seed)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uintptr(unix.RNDADDENTROPY), uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		return fmt.Errorf("RNDADDENTROPY: %w", errno)
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uintptr(unix.RNDRESEEDCRNG), 0); errno != 0 {
		return fmt.Errorf("RNDRESEEDCRNG: %w", errno)
	}
	return nil
}

func netIoctlSock() (int, error) {
	return unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
}

// setInterfaceMAC sets dev's MAC via SIOCSIFHWADDR while the interface is DOWN.
func setInterfaceMAC(fd int, dev, macStr string) error {
	hw, err := net.ParseMAC(macStr)
	if err != nil || len(hw) != 6 {
		return fmt.Errorf("parse MAC %q: %v", macStr, err)
	}
	var ifr [40]byte
	copy(ifr[0:15], dev)
	binary.LittleEndian.PutUint16(ifr[16:18], unix.ARPHRD_ETHER)
	copy(ifr[18:24], hw)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.SIOCSIFHWADDR), uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		return fmt.Errorf("SIOCSIFHWADDR %s: %w", dev, errno)
	}
	return nil
}

func setInterfaceMTU(fd int, dev string, mtu int) error {
	var ifr [40]byte
	copy(ifr[0:15], dev)
	binary.LittleEndian.PutUint32(ifr[16:20], uint32(mtu))
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.SIOCSIFMTU), uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		return fmt.Errorf("SIOCSIFMTU %s: %w", dev, errno)
	}
	return nil
}

func setInterfaceUp(fd int, dev string) error {
	var ifr [40]byte
	copy(ifr[0:15], dev)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.SIOCGIFFLAGS), uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		return fmt.Errorf("SIOCGIFFLAGS %s: %w", dev, errno)
	}
	flags := binary.LittleEndian.Uint16(ifr[16:18])
	flags |= unix.IFF_UP | unix.IFF_RUNNING
	binary.LittleEndian.PutUint16(ifr[16:18], flags)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.SIOCSIFFLAGS), uintptr(unsafe.Pointer(&ifr[0]))); errno != 0 {
		return fmt.Errorf("SIOCSIFFLAGS %s: %w", dev, errno)
	}
	return nil
}

func ifIndex(dev string) (uint32, error) {
	raw, err := os.ReadFile(filepath.Join("/sys/class/net", dev, "ifindex"))
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil {
		return 0, err
	}
	return uint32(n), nil
}

func appendRtAttr(buf []byte, attrType uint16, payload []byte) []byte {
	attrLen := 4 + len(payload)
	aligned := (attrLen + 3) &^ 3
	start := len(buf)
	buf = append(buf, make([]byte, aligned)...)
	binary.LittleEndian.PutUint16(buf[start:start+2], uint16(attrLen))
	binary.LittleEndian.PutUint16(buf[start+2:start+4], attrType)
	copy(buf[start+4:], payload)
	return buf
}

func netlinkDo(nlType uint16, flags uint16, body []byte) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	msg := make([]byte, 16+len(body))
	binary.LittleEndian.PutUint32(msg[0:4], uint32(len(msg)))
	binary.LittleEndian.PutUint16(msg[4:6], nlType)
	binary.LittleEndian.PutUint16(msg[6:8], flags|unix.NLM_F_REQUEST|unix.NLM_F_ACK)
	binary.LittleEndian.PutUint32(msg[8:12], 1)
	copy(msg[16:], body)
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	resp := make([]byte, 4096)
	n, _, err := unix.Recvfrom(fd, resp, 0)
	if err != nil {
		return err
	}
	if n < 20 {
		return fmt.Errorf("short netlink response (%d bytes)", n)
	}
	respType := binary.LittleEndian.Uint16(resp[4:6])
	if respType != unix.NLMSG_ERROR {
		return fmt.Errorf("unexpected netlink reply type %d", respType)
	}
	code := int32(binary.LittleEndian.Uint32(resp[16:20]))
	if code != 0 {
		return unix.Errno(-code)
	}
	return nil
}

func addAddr4(ifIdx uint32, pfx netip.Prefix) error {
	addr4 := pfx.Addr().As4()
	// struct ifaddrmsg (8 bytes): family, prefixlen, flags, scope, index(u32)
	body := make([]byte, 8)
	body[0] = unix.AF_INET
	body[1] = uint8(pfx.Bits())
	binary.LittleEndian.PutUint32(body[4:8], ifIdx)
	body = appendRtAttr(body, unix.IFA_LOCAL, addr4[:])
	body = appendRtAttr(body, unix.IFA_ADDRESS, addr4[:])
	return netlinkDo(unix.RTM_NEWADDR, unix.NLM_F_CREATE|unix.NLM_F_REPLACE, body)
}

func addDefaultRoute4(ifIdx uint32, gw netip.Addr) error {
	gw4 := gw.As4()
	var oif [4]byte
	binary.LittleEndian.PutUint32(oif[:], ifIdx)
	// struct rtmsg (12 bytes)
	body := make([]byte, 12)
	body[0] = unix.AF_INET
	body[4] = unix.RT_TABLE_MAIN
	body[5] = unix.RTPROT_BOOT
	body[6] = unix.RT_SCOPE_UNIVERSE
	body[7] = unix.RTN_UNICAST
	body = appendRtAttr(body, unix.RTA_GATEWAY, gw4[:])
	body = appendRtAttr(body, unix.RTA_OIF, oif[:])
	return netlinkDo(unix.RTM_NEWROUTE, unix.NLM_F_CREATE|unix.NLM_F_REPLACE, body)
}

func interfaceIsUp(dev string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join("/sys/class/net", dev, "flags"))
	if err != nil {
		return false, err
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 0, 32)
	if err != nil {
		return false, err
	}
	return v&unix.IFF_UP != 0, nil
}

func configureEth0(mac string, mtu int, pfx netip.Prefix, gw netip.Addr) error {
	up, err := interfaceIsUp("eth0")
	if err != nil {
		return fmt.Errorf("read eth0 state: %w", err)
	}
	if up {
		return fmt.Errorf("eth0 was already up before configure")
	}
	fd, err := netIoctlSock()
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	if err := setInterfaceMAC(fd, "eth0", mac); err != nil {
		return err
	}
	if mtu != 1500 {
		if err := setInterfaceMTU(fd, "eth0", mtu); err != nil {
			return err
		}
	}
	if err := setInterfaceUp(fd, "eth0"); err != nil {
		return err
	}
	idx, err := ifIndex("eth0")
	if err != nil {
		return fmt.Errorf("eth0 ifindex: %w", err)
	}
	if err := addAddr4(idx, pfx); err != nil {
		return fmt.Errorf("add addr %s on eth0: %w", pfx, err)
	}
	if gw.IsValid() {
		if err := addDefaultRoute4(idx, gw); err != nil {
			return fmt.Errorf("add default route via %s: %w", gw, err)
		}
		if err := os.MkdirAll("/etc", 0o755); err != nil {
			return err
		}
		if err := os.WriteFile("/etc/resolv.conf", []byte("nameserver "+gw.String()+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func configureDNSLink(dnsCIDR string) error {
	rawMAC, err := os.ReadFile("/sys/class/net/eth1/address")
	if err != nil {
		return fmt.Errorf("eth1 missing: %w", err)
	}
	if strings.TrimSpace(string(rawMAC)) != warmpool.DNSMAC {
		return fmt.Errorf("eth1 is not the DNS link (mac %s)", strings.TrimSpace(string(rawMAC)))
	}
	dnsPfx, err := netip.ParsePrefix(dnsCIDR)
	if err != nil {
		return fmt.Errorf("parse dns CIDR %q: %w", dnsCIDR, err)
	}
	fd, err := netIoctlSock()
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	if err := setInterfaceUp(fd, "eth1"); err != nil {
		return err
	}
	eth1Idx, err := ifIndex("eth1")
	if err != nil {
		return fmt.Errorf("eth1 ifindex: %w", err)
	}
	if err := addAddr4(eth1Idx, dnsPfx); err != nil {
		return fmt.Errorf("add addr %s on eth1: %w", dnsCIDR, err)
	}
	loIdx, err := ifIndex("lo")
	if err != nil {
		return fmt.Errorf("lo ifindex: %w", err)
	}
	if err := addAddr4(loIdx, netip.MustParsePrefix("127.0.0.11/32")); err != nil {
		return fmt.Errorf("add 127.0.0.11/32 on lo: %w", err)
	}
	udp := exec.Command("/usr/bin/socat", "-t", "5", "UDP4-RECVFROM:53,bind=127.0.0.11,fork", "UDP4-SENDTO:169.254.78.1:53")
	udp.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := udp.Start(); err != nil {
		return fmt.Errorf("start UDP DNS forwarder: %w", err)
	}
	tcp := exec.Command("/usr/bin/socat", "TCP4-LISTEN:53,bind=127.0.0.11,fork,reuseaddr", "TCP4:169.254.78.1:53")
	tcp.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := tcp.Start(); err != nil {
		_ = udp.Process.Kill()
		return fmt.Errorf("start TCP DNS forwarder: %w", err)
	}
	// Verify both exact loopback listeners are bound before reporting ready (REL-06, TD-113 COR-01).
	if err := waitDNSReady(3 * time.Second); err != nil {
		_ = udp.Process.Kill()
		_ = tcp.Process.Kill()
		return err
	}
	return nil
}

// waitDNSReady polls /proc/net/udp and /proc/net/tcp until 127.0.0.11:53 (little-endian
// 0B00007F:0035) is bound on both UDP (state 07) and TCP LISTEN (state 0A) (REL-06, TD-113 COR-01).
func waitDNSReady(timeout time.Duration) error {
	const wantAddr = "0B00007F:0035"
	deadline := time.Now().Add(timeout)
	for {
		udpOK := procNetHas("/proc/net/udp", wantAddr, "07")
		tcpOK := procNetHas("/proc/net/tcp", wantAddr, "0A")
		if udpOK && tcpOK {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("DNS forwarders not bound on 127.0.0.11:53 (udp=%v tcp=%v)", udpOK, tcpOK)
		}
		time.Sleep(3 * time.Millisecond)
	}
}

func procNetHas(path, localAddr, wantState string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) >= 4 && strings.EqualFold(fields[1], localAddr) && strings.EqualFold(fields[3], wantState) {
			return true
		}
	}
	return false
}

func mountRootDrive(expectedSectors uint64) error {
	// Wait for virtio-blk capacity update to reach the guest kernel (REL-04).
	deadline := time.Now().Add(2 * time.Second)
	var lastSectors uint64
	for {
		raw, err := os.ReadFile("/sys/block/vda/size")
		if err == nil {
			if n, perr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); perr == nil {
				lastSectors = n
				if n == expectedSectors {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("/dev/vda sectors=%d, want %d", lastSectors, expectedSectors)
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Flush any block-device buffers cached during template boot probe (SEC-08).
	dev, err := os.OpenFile("/dev/vda", os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("open /dev/vda: %w", err)
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, dev.Fd(), uintptr(unix.BLKFLSBUF), 0)
	dev.Close()
	if errno != 0 {
		return fmt.Errorf("BLKFLSBUF /dev/vda: %w", errno)
	}
	if err := os.MkdirAll("/newroot", 0o755); err != nil {
		return err
	}
	if err := unix.Mount("/dev/vda", "/newroot", "ext4", unix.MS_NOATIME, ""); err != nil {
		return fmt.Errorf("mount ext4 /dev/vda: %w", err)
	}
	for _, dir := range []string{"/run/sessions", "/newroot/proc", "/newroot/sys", "/newroot/dev"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := unix.Mount("/proc", "/newroot/proc", "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("rbind /proc: %w", err)
	}
	if err := unix.Mount("/sys", "/newroot/sys", "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("rbind /sys: %w", err)
	}
	if err := unix.Mount("tmpfs", "/newroot/dev", "tmpfs", 0, ""); err != nil {
		return fmt.Errorf("mount /newroot/dev: %w", err)
	}
	// Create standard character device nodes directly via mknod (no subprocess forks).
	for _, node := range []string{"null", "zero", "full", "random", "urandom", "tty"} {
		var st unix.Stat_t
		if err := unix.Stat("/dev/"+node, &st); err != nil {
			return fmt.Errorf("stat /dev/%s: %w", node, err)
		}
		dst := "/newroot/dev/" + node
		if err := unix.Mknod(dst, st.Mode, int(st.Rdev)); err != nil {
			return fmt.Errorf("mknod %s: %w", dst, err)
		}
		if err := unix.Chmod(dst, st.Mode&0o7777); err != nil {
			return fmt.Errorf("chmod %s: %w", dst, err)
		}
	}
	for _, dir := range []string{"/newroot/dev/pts", "/newroot/dev/shm"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := unix.Mount("/dev/pts", "/newroot/dev/pts", "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind /dev/pts: %w", err)
	}
	_ = os.Remove("/newroot/dev/ptmx")
	if err := os.Symlink("pts/ptmx", "/newroot/dev/ptmx"); err != nil {
		return err
	}
	if err := os.WriteFile("/newroot/dev/console", nil, 0o600); err != nil {
		return err
	}
	return nil
}
