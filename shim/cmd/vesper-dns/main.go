// vesper-dns is the System VM's DNS forwarder for containers (TD-039, D-117); see internal/dnsfwd. It binds UDP and
// TCP port 53 on one address as root, then gives up root for good, and serves. Usage: vesper-dns ADDRESS UPSTREAM-RESOLV-CONF [UID].
package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"

	"github.com/cityhunteur/vesper/shim/internal/dnsfwd"
)

func main() {
	if len(os.Args) < 3 || len(os.Args) > 4 || net.ParseIP(os.Args[1]) == nil {
		fmt.Fprintln(os.Stderr, "usage: vesper-dns ADDRESS UPSTREAM-RESOLV-CONF [UID]")
		os.Exit(2)
	}
	uid := 65534
	if len(os.Args) == 4 {
		n, err := strconv.Atoi(os.Args[3])
		if err != nil || n <= 0 {
			fmt.Fprintln(os.Stderr, "vesper-dns: UID must be a positive number")
			os.Exit(2)
		}
		uid = n
	}
	addr := net.JoinHostPort(os.Args[1], "53")
	udp, err := net.ListenPacket("udp", addr)
	if err != nil {
		fail(err)
	}
	tcp, err := net.Listen("tcp", addr)
	if err != nil {
		fail(err)
	}
	// Both sockets are bound; nothing after this needs root. The Go runtime applies each call to every thread.
	if os.Getuid() == 0 {
		if err := syscall.Setgroups(nil); err != nil {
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
	s := &dnsfwd.Server{Self: os.Args[1], Upstream: os.Args[2]}
	errs := make(chan error, 2)
	go func() { errs <- s.ServeUDP(udp) }()
	go func() { errs <- s.ServeTCP(tcp) }()
	fail(<-errs)
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "vesper-dns: %v\n", err)
	os.Exit(1)
}
