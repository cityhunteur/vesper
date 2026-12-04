// Package dockersock names the sockets of the read-only view of Docker's API (D-127, TD-110) and carries the view
// into a microVM. It has no part in the filter itself (internal/dockerro), so the runtimes that only need the
// names stay small.
//
// A container that binds dockerd's socket gets the view in its place. Under vesper-runc the bind's source is
// changed to ROSocket. A vesper container has no System VM file: its guest listens on GuestSocket and dials the
// host's vsock port VsockPort for each client, Firecracker passes that to the Unix socket <jail>/v.sock_<port>,
// and relay.Listen there connects it to ROSocket.
package dockersock

import (
	"fmt"
	"path"
)

const (
	// ROSocket is where vesper-docker-ro listens in the System VM.
	ROSocket = "/run/vesper/docker-ro.sock"
	// GuestSocket is the listener in a microVM's guest that the guest's runc binds to the place the container asked for.
	GuestSocket = "/run/vesper/docker-api.sock"
	// VsockPort is the host port the guest dials. Nothing listens for it unless the container bound dockerd's socket.
	VsockPort = 1040
	// MaxConnections is how many connections one microVM's relay carries at once: a small part of what the view
	// serves in all (dockerro.MaxConnections), so that a few microVMs cannot hold it all (council SEC-01).
	MaxConnections = 8
)

// IsDockerd reports whether a bind source is dockerd's socket in the System VM (/var/run is a link to /run there).
func IsDockerd(src string) bool {
	switch path.Clean(src) {
	case "/var/run/docker.sock", "/run/docker.sock":
		return src != ""
	}
	return false
}

// HostSocket is the Unix socket in a microVM's jail root that Firecracker connects to when the guest dials VsockPort.
func HostSocket(jailRoot string) string {
	return fmt.Sprintf("%s/v.sock_%d", jailRoot, VsockPort)
}
