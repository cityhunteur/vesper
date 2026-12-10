//go:build linux

package streamrelay

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ChrootAndDialUnix enters jailRoot without following symlinks or magic links, then dials the chroot-relative Unix
// socket path. This keeps sun_path short and prevents a symlink planted inside a jail from escaping it (vesper-vesperd
// FCAPI, TD-093, TD-102).
func ChrootAndDialUnix(jailRoot, socketPath string) (HalfCloser, error) {
	if jailRoot == "" {
		return nil, errors.New("jail root must not be empty")
	}
	if !strings.HasPrefix(socketPath, "/") {
		return nil, errors.New("socket path must be absolute inside the jail")
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, jailRoot, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return nil, fmt.Errorf("open jail root %q: %w", jailRoot, err)
	}
	if err := unix.Fchdir(fd); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("fchdir %q: %w", jailRoot, err)
	}
	_ = unix.Close(fd)
	if err := syscall.Chroot("."); err != nil {
		return nil, fmt.Errorf("chroot %q: %w", jailRoot, err)
	}
	if err := os.Chdir("/"); err != nil {
		return nil, fmt.Errorf("chdir /: %w", err)
	}
	return Dial("unix", socketPath)
}
