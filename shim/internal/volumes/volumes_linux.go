package volumes

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// generation tells one making of a volume directory from the next under the same name: its birth time and inode.
func generation(dir string) (string, error) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, dir, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME|unix.STATX_INO, &st); err != nil {
		return "", err
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return "", fmt.Errorf("%s has no birth time", dir)
	}
	return fmt.Sprintf("%x-%x-%x", st.Btime.Sec, st.Btime.Nsec, st.Ino), nil
}

func links(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Nlink), nil
}
