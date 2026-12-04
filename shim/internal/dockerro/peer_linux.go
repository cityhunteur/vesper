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
	raw, err := uc.SyscallConn()
	if err != nil {
		return ""
	}
	pid := 0
	if raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			pid = int(cred.Pid)
		}
	}) != nil || pid <= 0 {
		return ""
	}
	cg, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		// The process ended between its connect and this read. Such connections share one cap, so a container
		// cannot get a cap for each connection by connecting from a process that ends at once.
		return gone
	}
	return clientOf(pid, string(cg))
}
