//go:build !linux

package relay

import "os"

// give sets the socket's owner and mode. Only Linux runs the shim; this is for the tests on a developer's machine.
func give(name string, uid, gid int) error {
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Chown(name, uid, gid)
}
