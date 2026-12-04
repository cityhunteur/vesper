//go:build linux

package main

import "golang.org/x/sys/unix"

// notDumpable keeps another process of the same user from tracing the worker, which holds dockerd's group, and
// keeps it from leaving a core file.
func notDumpable() { _ = unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }
