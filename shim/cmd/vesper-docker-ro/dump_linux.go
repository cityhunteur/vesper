//go:build linux

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// The worker marker selects a code path. Only a verified process can serve
// the inherited listener. Recheck the upstream socket group on each restart.
func prepareWorker(upstream string) error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("disable worker dumps: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Stat(upstream, &st); err != nil {
		return fmt.Errorf("stat Docker socket: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return errors.New("Docker upstream is not a socket")
	}
	groups, err := unix.Getgroups()
	if err != nil {
		return fmt.Errorf("worker groups: %w", err)
	}
	r, e, s := unix.Getresuid()
	g, eg, sg := unix.Getresgid()
	if len(groups) == 0 || !workerIdentity(r, e, s, g, eg, sg, len(groups), groups[0], int(st.Gid)) {
		return errors.New("unexpected Docker worker credentials")
	}
	return nil
}
