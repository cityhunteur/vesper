//go:build !linux

package volumes

import (
	"fmt"
	"os"
	"syscall"
)

// generation on a development host, for the tests: the directory's inode.
func generation(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("%s has no inode", dir)
	}
	return fmt.Sprintf("%x", sys.Ino), nil
}

func links(path string) (uint64, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("%s has no link count", path)
	}
	return uint64(sys.Nlink), nil
}
