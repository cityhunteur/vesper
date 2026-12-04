//go:build linux

package dockerro

import (
	"net"
	"os"
	"strconv"
	"syscall"
)

// peerOf names the client of a connection on the view's Unix socket, from the process the kernel recorded at the
// connect. A socket that is not a Unix socket has no name.
func peerOf(c net.Conn) string {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ""
	}
	// A Unix peer that cannot be named shares one cap with all such peers: the cap does not fail open (council
	// SEC-02).
	raw, err := uc.SyscallConn()
	if err != nil {
		return unnamed
	}
	pid := 0
	if raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			pid = int(cred.Pid)
		}
	}) != nil || pid <= 0 {
		return unnamed
	}
	cg, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		// The process ended between its connect and this read. A client of Docker's API does not do that, and a
		// container could use it to hold connections outside its own cap, so the connection is refused (council
		// SEC-01).
		return gone
	}
	return clientOf(pid, string(cg))
}
