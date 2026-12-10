// vesper-stream-relay is the guest side of one bridge stream (TD-093, TD-102): vesper-docker-relay-conn runs it for
// the Docker socket, vesper-port-relay-conn for a published TCP port, and vesper-vesperd for FCAPI. stdin and stdout
// are the host's connection (socat EXEC gives each its own socketpair).
// Usage: vesper-stream-relay unix PATH | tcp HOST:PORT | unix-chroot ROOT PATH.
// It exits when the target ends the stream, after passing that end to the host, so a server that closes first is seen
// as closed and an early response (such as Firecracker's 503 connection-limit refusal) is not dropped on client write.
package main

import (
	"fmt"
	"os"

	"github.com/cityhunteur/vesper/shim/internal/streamrelay"
)

func main() {
	var (
		target streamrelay.HalfCloser
		err    error
		label  string
	)
	switch {
	case len(os.Args) == 3 && (os.Args[1] == "unix" || os.Args[1] == "tcp"):
		label = os.Args[1] + " " + os.Args[2]
		target, err = streamrelay.Dial(os.Args[1], os.Args[2])
	case len(os.Args) == 4 && os.Args[1] == "unix-chroot":
		label = os.Args[1] + " " + os.Args[2] + " " + os.Args[3]
		target, err = streamrelay.ChrootAndDialUnix(os.Args[2], os.Args[3])
	default:
		fmt.Fprintln(os.Stderr, "usage: vesper-stream-relay unix PATH | tcp HOST:PORT | unix-chroot ROOT PATH")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "vesper-stream-relay: %s: %v\n", label, err)
		os.Exit(1)
	}
	if err := streamrelay.Relay(os.Stdin, os.Stdout, target, streamrelay.HalfCloseLimit); err != nil {
		fmt.Fprintf(os.Stderr, "vesper-stream-relay: %s: %v\n", label, err)
		os.Exit(1)
	}
}
