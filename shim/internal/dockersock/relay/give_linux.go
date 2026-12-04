//go:build linux

package relay

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// give sets the owner and mode 0600 of the socket at name without following the name a second time: it opens
// whatever is there now with O_PATH and O_NOFOLLOW, checks that it is a socket, and changes that inode. If the
// name was swapped for a link or another file, the check fails or the change lands on the swapper's own file.
func give(name string, uid, gid int) error {
	fd, err := unix.Open(name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: name, Err: err}
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return &os.PathError{Op: "stat", Path: name, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return fmt.Errorf("%s is not the socket that was just made", name)
	}
	if err := unix.Fchownat(fd, "", uid, gid, unix.AT_EMPTY_PATH); err != nil {
		return &os.PathError{Op: "chown", Path: name, Err: err}
	}
	// The kernel has no fchmodat with AT_EMPTY_PATH on every version this runs on; the descriptor's own entry in
	// /proc names the same inode, which is a socket, so nothing is followed from it.
	if err := unix.Chmod(fmt.Sprintf("/proc/self/fd/%d", fd), 0o600); err != nil {
		return &os.PathError{Op: "chmod", Path: name, Err: err}
	}
	return nil
}
