//go:build linux

package warmpool

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// APIPath is the chroot-relative Firecracker HTTP API socket.
	APIPath = "/run/firecracker.socket"
	// VsockPath is the chroot-relative Firecracker vsock host Unix socket.
	VsockPath = "/v.sock"
	// GuestControlPort is the guest vsock port served by vesper-guest-session.
	GuestControlPort = 1025
)

// ChrootJail confines the current helper process to jailRoot before touching any
// socket inside the uid-10000-owned jail directory (SEC-01, SEC-02). Uses openat2
// with RESOLVE_NO_SYMLINKS + Fchdir + Chroot(".") to close Lstat->Chroot TOCTOU.
func ChrootJail(jailRoot string) error {
	fd, err := unix.Openat2(unix.AT_FDCWD, jailRoot, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return fmt.Errorf("open jail root %q: %w", jailRoot, err)
	}
	defer unix.Close(fd)
	if err := unix.Fchdir(fd); err != nil {
		return fmt.Errorf("fchdir %q: %w", jailRoot, err)
	}
	if err := syscall.Chroot("."); err != nil {
		return fmt.Errorf("chroot %q: %w", jailRoot, err)
	}
	if err := os.Chdir("/"); err != nil {
		return fmt.Errorf("chdir /: %w", err)
	}
	return nil
}

// StartHolder starts a detached /bin/sleep holder in isolated net/pid/ipc/uts/cgroup
// namespaces (without CLONE_NEWNS, matching ctrns.Start COR-6) and returns its PID
// and /proc/<pid>/stat starttime (field 22).
func StartHolder() (int, string, error) {
	cmd := exec.Command("/bin/sleep", "2147483647")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: unix.CLONE_NEWNET | unix.CLONE_NEWPID | unix.CLONE_NEWIPC | unix.CLONE_NEWUTS | unix.CLONE_NEWCGROUP,
		Setsid:     true,
	}
	if err := cmd.Start(); err != nil {
		return 0, "", fmt.Errorf("start standby holder: %w", err)
	}
	pid := cmd.Process.Pid
	startTime, err := ProcStartTime(pid)
	if err != nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		return 0, "", fmt.Errorf("read holder start time: %w", err)
	}
	_ = cmd.Process.Release()
	return pid, startTime, nil
}

// ProcStartTime reads field 22 (starttime) from /proc/<pid>/stat.
func ProcStartTime(pid int) (string, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	idx := bytes.LastIndexByte(raw, ')')
	if idx < 0 || idx+2 >= len(raw) {
		return "", fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(string(raw[idx+2:]))
	// After ") ", fields[0] is state (field 3), so field 22 is fields[19].
	if len(fields) < 20 {
		return "", fmt.Errorf("short /proc/%d/stat", pid)
	}
	return fields[19], nil
}

// dialVerified connects to sockPath, checks that the peer UID (and PID when expectedPID > 0)
// matches via SO_PEERCRED (when checkPeer is true), and returns the connected UnixConn (SEC-01, SEC-02).
func dialVerified(sockPath string, expectedUID uint32, expectedPID int, checkPeer bool, deadline time.Time) (*net.UnixConn, error) {
	var lastErr error
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("dial %s: timeout (%v)", sockPath, lastErr)
		}
		d := net.Dialer{Timeout: remaining}
		conn, err := d.Dial("unix", sockPath)
		if err == nil {
			uc := conn.(*net.UnixConn)
			if checkPeer {
				if peerErr := verifyPeerCred(uc, expectedUID, expectedPID); peerErr != nil {
					uc.Close()
					return nil, fmt.Errorf("peer check %s: %w", sockPath, peerErr)
				}
			}
			return uc, nil
		}
		lastErr = err
		time.Sleep(1 * time.Millisecond)
	}
}

func verifyPeerCred(uc *net.UnixConn, expectedUID uint32, expectedPID int) error {
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *unix.Ucred
	var ctlErr error
	if err := raw.Control(func(fd uintptr) {
		cred, ctlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if ctlErr != nil {
		return ctlErr
	}
	if cred.Uid != expectedUID {
		return fmt.Errorf("unexpected peer uid %d (want %d)", cred.Uid, expectedUID)
	}
	if expectedPID > 0 && int(cred.Pid) != expectedPID {
		return fmt.Errorf("unexpected peer pid %d (want %d)", cred.Pid, expectedPID)
	}
	return nil
}

type fcClient struct {
	conn *net.UnixConn
	br   *bufio.Reader
}

func newFCClient(sockPath string, expectedUID uint32, expectedPID int, checkPeer bool, deadline time.Time) (*fcClient, error) {
	uc, err := dialVerified(sockPath, expectedUID, expectedPID, checkPeer, deadline)
	if err != nil {
		return nil, err
	}
	return &fcClient{conn: uc, br: bufio.NewReader(uc)}, nil
}

func (c *fcClient) Close() error { return c.conn.Close() }

func (c *fcClient) do(method, path string, payload any, wantStatus int, deadline time.Time) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_ = c.conn.SetDeadline(deadline)
	req, err := http.NewRequest(method, "http://localhost"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(body))
	if err := req.Write(c.conn); err != nil {
		return fmt.Errorf("%s %s write: %w", method, path, err)
	}
	resp, err := http.ReadResponse(c.br, req)
	if err != nil {
		return fmt.Errorf("%s %s read: %w", method, path, err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != wantStatus {
		return fmt.Errorf("%s %s: status %d (want %d): %s", method, path, resp.StatusCode, wantStatus, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// PatchDriveAndMount swaps the rootfs backing file on a claimed standby microVM and
// tells the guest to mount /dev/vda at /newroot (Create-time pre-staging overlapped
// with dockerd network wiring).
func PatchDriveAndMount(apiSock, vsockSock string, expectedUID uint32, expectedPID int, checkPeer bool, drivePath string, expectedSectors uint64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	fc, err := newFCClient(apiSock, expectedUID, expectedPID, checkPeer, deadline)
	if err != nil {
		return err
	}
	defer fc.Close()
	if err := fc.do("PATCH", "/drives/rootfs", map[string]string{
		"drive_id":     "rootfs",
		"path_on_host": drivePath,
	}, http.StatusNoContent, deadline); err != nil {
		return err
	}
	return sendSimpleCmd(vsockSock, expectedUID, expectedPID, checkPeer, fmt.Sprintf("MOUNT_ROOT 1028 %d 0\n", expectedSectors), deadline)
}

// ConfigureOnly sends the one-shot CONFIGURE payload over vsock to a standby microVM
// whose rootfs drive was already patched and mounted at Create time.
func ConfigureOnly(vsockSock string, expectedUID uint32, expectedPID int, checkPeer bool, req ConfigureReq, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var seed [EntropyBytes]byte
	if _, err := io.ReadFull(rand.Reader, seed[:]); err != nil {
		return fmt.Errorf("read host entropy: %w", err)
	}
	req.EntropyHex = hex.EncodeToString(seed[:])
	req.ClockUnixNS = time.Now().UnixNano()
	if _, _, _, err := req.Validate(); err != nil {
		return fmt.Errorf("invalid configure request: %w", err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return sendConfigure(vsockSock, expectedUID, expectedPID, checkPeer, payload, deadline)
}

// UnmountRoot asks a pre-staged (unconfigured) standby microVM to cleanly unmount /newroot
// before fallback to cold boot or early delete.
func UnmountRoot(vsockSock string, expectedUID uint32, expectedPID int, checkPeer bool, timeout time.Duration) error {
	return sendSimpleCmd(vsockSock, expectedUID, expectedPID, checkPeer, "UNMOUNT_ROOT 1028 0 0\n", time.Now().Add(timeout))
}

func sendSimpleCmd(vsockSock string, expectedUID uint32, expectedPID int, checkPeer bool, cmdLine string, deadline time.Time) error {
	var conn *net.UnixConn
	var lastErr error
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("vsock connect %d: timeout (%v)", GuestControlPort, lastErr)
		}
		uc, err := dialVerified(vsockSock, expectedUID, expectedPID, checkPeer, deadline)
		if err != nil {
			return err
		}
		_ = uc.SetDeadline(minTime(deadline, time.Now().Add(2*time.Second)))
		if _, err = fmt.Fprintf(uc, "CONNECT %d\n", GuestControlPort); err == nil {
			line, rerr := readLineByteByByte(uc, 80)
			if rerr == nil && strings.HasPrefix(line, "OK ") {
				conn = uc
				break
			}
			if rerr != nil {
				lastErr = rerr
			} else {
				lastErr = fmt.Errorf("vsock bridge reply %q", strings.TrimSpace(line))
			}
		} else {
			lastErr = err
		}
		uc.Close()
		time.Sleep(3 * time.Millisecond)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, cmdLine); err != nil {
		return fmt.Errorf("send cmd: %w", err)
	}
	reply, err := readLineByteByByte(conn, 4096)
	if err != nil {
		return fmt.Errorf("read reply: %w", err)
	}
	if strings.TrimSpace(reply) != "OK" {
		return fmt.Errorf("guest reply: %s", strings.TrimSpace(reply))
	}
	return nil
}

// PatchAndConfigure swaps the rootfs backing file on an already-running pre-booted
// standby microVM (100% MAP_ANONYMOUS 2 MiB huge pages, no pause/resume) and sends
// the one-shot CONFIGURE payload over vsock.
func PatchAndConfigure(apiSock, vsockSock string, expectedUID uint32, expectedPID int, checkPeer bool, drivePath string, req ConfigureReq, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	fc, err := newFCClient(apiSock, expectedUID, expectedPID, checkPeer, deadline)
	if err != nil {
		return err
	}
	defer fc.Close()
	if err := fc.do("PATCH", "/drives/rootfs", map[string]string{
		"drive_id":     "rootfs",
		"path_on_host": drivePath,
	}, http.StatusNoContent, deadline); err != nil {
		return err
	}
	var seed [EntropyBytes]byte
	if _, err := io.ReadFull(rand.Reader, seed[:]); err != nil {
		return fmt.Errorf("read host entropy: %w", err)
	}
	req.EntropyHex = hex.EncodeToString(seed[:])
	req.ClockUnixNS = time.Now().UnixNano()
	if _, _, _, err := req.Validate(); err != nil {
		return fmt.Errorf("invalid configure request: %w", err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return sendConfigure(vsockSock, expectedUID, expectedPID, checkPeer, payload, deadline)
}

func sendConfigure(vsockSock string, expectedUID uint32, expectedPID int, checkPeer bool, payload []byte, deadline time.Time) error {
	var conn *net.UnixConn
	var lastErr error
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("vsock connect %d: timeout (%v)", GuestControlPort, lastErr)
		}
		uc, err := dialVerified(vsockSock, expectedUID, expectedPID, checkPeer, deadline)
		if err != nil {
			return err
		}
		_ = uc.SetDeadline(minTime(deadline, time.Now().Add(2*time.Second)))
		if _, err = fmt.Fprintf(uc, "CONNECT %d\n", GuestControlPort); err == nil {
			line, rerr := readLineByteByByte(uc, 80)
			if rerr == nil && strings.HasPrefix(line, "OK ") {
				conn = uc
				break
			}
			if rerr != nil {
				lastErr = rerr
			} else {
				lastErr = fmt.Errorf("vsock bridge reply %q", strings.TrimSpace(line))
			}
		} else {
			lastErr = err
		}
		uc.Close()
		time.Sleep(3 * time.Millisecond)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	if _, err := fmt.Fprintf(conn, "CONFIGURE 1028 %d 0\n", len(payload)); err != nil {
		return fmt.Errorf("send CONFIGURE header: %w", err)
	}
	if _, err := conn.Write(payload); err != nil {
		return fmt.Errorf("send CONFIGURE payload: %w", err)
	}
	reply, err := readLineByteByByte(conn, 4096)
	if err != nil {
		return fmt.Errorf("read CONFIGURE reply: %w", err)
	}
	reply = strings.TrimSpace(reply)
	if reply != "OK" {
		// Never echo the request payload (which carries host entropy, SEC-05).
		return fmt.Errorf("guest CONFIGURE failed: %s", reply)
	}
	return nil
}

func readLineByteByByte(r io.Reader, maxLen int) (string, error) {
	buf := make([]byte, 0, maxLen)
	var b [1]byte
	for len(buf) < maxLen {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", err
		}
		buf = append(buf, b[0])
		if b[0] == '\n' {
			return string(buf), nil
		}
	}
	return "", fmt.Errorf("line exceeded %d bytes", maxLen)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
