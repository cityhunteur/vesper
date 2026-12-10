//go:build !linux

package streamrelay

import (
	"errors"
	"strings"
)

// ChrootAndDialUnix is only supported on Linux (inside the System VM).
func ChrootAndDialUnix(jailRoot, socketPath string) (HalfCloser, error) {
	if jailRoot == "" {
		return nil, errors.New("jail root must not be empty")
	}
	if !strings.HasPrefix(socketPath, "/") {
		return nil, errors.New("socket path must be absolute inside the jail")
	}
	return nil, errors.New("unix-chroot is only supported on Linux")
}
