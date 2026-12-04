//go:build !linux

package dockerro

import "net"

// peerOf has no name for a client where the view does not run.
func peerOf(net.Conn) string { return "" }
