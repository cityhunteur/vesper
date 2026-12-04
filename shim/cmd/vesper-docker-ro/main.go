// vesper-docker-ro serves the read-only view of Docker's API (D-127, TD-110); see internal/dockerro. It makes its
// socket as root, then keeps only dockerd's group, which it needs to reach dockerd's socket, and no other privilege.
// It then holds the socket and runs a worker of itself that serves it, so that a worker that ends does not take the
// socket with it.
// Usage: vesper-docker-ro [LISTEN-SOCKET [DOCKERD-SOCKET]].
package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/cityhunteur/vesper/shim/internal/dockerro"
)

// uid is the user and group the service runs as: its own, shared with no other service, so that no other process
// of the System VM may trace or signal it (council SEC-02). It has no entry in /etc/passwd and needs none.
const uid = 10040

// workerEnv marks the worker and carries dockerd's socket path to it.
const workerEnv = "VESPER_DOCKER_RO_WORKER"

func main() {
	if up := os.Getenv(workerEnv); up != "" {
		worker(up)
		return
	}
	listen, upstream := dockerro.Socket, "/var/run/docker.sock"
	if len(os.Args) > 3 {
		fmt.Fprintln(os.Stderr, "usage: vesper-docker-ro [LISTEN-SOCKET [DOCKERD-SOCKET]]")
		os.Exit(2)
	}
	if len(os.Args) > 1 {
		listen = os.Args[1]
	}
	if len(os.Args) > 2 {
		upstream = os.Args[2]
	}
	// dockerd's socket belongs to root and dockerd's group; that group is all this process keeps. The service
	// starts after dockerd, and the socket can be a moment late.
	var st syscall.Stat_t
	var err error
	for i := 0; i < 300; i++ {
		if err = syscall.Stat(upstream, &st); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		fail(fmt.Errorf("dockerd's socket %s: %w", upstream, err))
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFSOCK {
		fail(fmt.Errorf("%s is not a socket", upstream))
	}
	if st.Gid == 0 {
		// dockerd leaves its socket to root's group when it has no group of its own; that group is not kept.
		fail(fmt.Errorf("%s belongs to group 0; the view needs dockerd's own group", upstream))
	}
	// A socket left by an earlier run is in the way; nothing else is removed.
	if fi, err := os.Lstat(listen); err == nil && fi.Mode()&os.ModeSocket != 0 {
		_ = os.Remove(listen)
	}
	l, err := net.Listen("unix", listen)
	if err != nil {
		fail(err)
	}
	// Every user may connect: a container's root is a remapped user here, and the view is read-only for all.
	if err := os.Chmod(listen, 0o666); err != nil {
		fail(err)
	}
	if os.Getuid() == 0 {
		if err := syscall.Setgroups([]int{int(st.Gid)}); err != nil {
			fail(fmt.Errorf("setgroups: %w", err))
		}
		if err := syscall.Setgid(uid); err != nil {
			fail(fmt.Errorf("setgid: %w", err))
		}
		if err := syscall.Setuid(uid); err != nil {
			fail(fmt.Errorf("setuid: %w", err))
		}
		if syscall.Setuid(0) == nil {
			fail(fmt.Errorf("root could be taken back"))
		}
	}
	// This process only keeps the socket: a worker of the same program serves it and is started again if it ends.
	// A container under vesper-runc has the socket's file bound, and a new socket under the same name would be
	// another file that the container cannot see, so the socket must outlive the worker (council COR-01).
	f, err := l.(*net.UnixListener).File()
	if err != nil {
		fail(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	self, err := os.Executable()
	if err != nil {
		fail(err)
	}
	for {
		cmd := exec.Command(self)
		cmd.Env = []string{workerEnv + "=" + upstream}
		cmd.ExtraFiles = []*os.File{f}
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		fmt.Fprintf(os.Stderr, "vesper-docker-ro: the worker ended (%v); starting it again\n", err)
		time.Sleep(time.Second)
	}
}

// worker serves the socket it was given as descriptor 3.
func worker(upstream string) {
	notDumpable()
	l, err := net.FileListener(os.NewFile(3, "listener"))
	if err != nil {
		fail(err)
	}
	fail(dockerro.Serve(l, upstream))
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "vesper-docker-ro: %v\n", err)
	os.Exit(1)
}
