package main

import (
	"go/ast"
	"strings"
)

// T-MEM-2 Go lock-ordering check: verify warm_handoff_linux.go only acquires
// lifecycleLock before memLockFile (never reversed, never warm.lock inside
// lifecycleLock or mem.lock), transferJailAndMemAdmit/releaseMemAdmit hold
// memLockFile as a leaf lock, and ctrns.Claim holds only warmLockPath.
func mem2() {
	const (
		warm  = "internal/backend/warm_handoff_linux.go"
		ctrns = "internal/ctrns/ctrns.go"
	)

	check(
		[]string{warm, ctrns},
		[]string{"package backend", "package ctrns"},
		[]mutation{
			{warm, "lockFD, err := acquireFlock(lifecycleLock)\n\tif err != nil {\n\t\treturn false", "lockFD, err := acquireFlock(memLockFile)\n\tif err != nil {\n\t\treturn false"},
			{warm, "fd, err := acquireFlock(memLockFile)\n\tif err != nil {\n\t\treturn err\n\t}\n\tdefer releaseFlock(fd)\n\tsrc :=", "fd, err := acquireFlock(lifecycleLock)\n\tif err != nil {\n\t\treturn err\n\t}\n\tdefer releaseFlock(fd)\n\tsrc :="},
			{warm, "fd, err := acquireFlock(memLockFile)\n\tif err != nil {\n\t\treturn err\n\t}\n\tdefer releaseFlock(fd)\n\t_ = os.Remove", "fd, err := acquireFlock(lifecycleLock)\n\tif err != nil {\n\t\treturn err\n\t}\n\tdefer releaseFlock(fd)\n\t_ = os.Remove"},
			{ctrns, `lockFile, err := os.OpenFile(warmLockPath, os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)`, `lockFile, err := os.OpenFile("/run/vesper/mem.lock", os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)`},
		},
		func(f *ast.File) bool {
			switch f.Name.Name {
			case "backend":
				var sawTry, sawFast, sawTransfer, sawRelease bool
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok {
						continue
					}
					body := canonical(fn)
					switch fn.Name.Name {
					case "tryWarmLaunch":
						lockIdx := strings.Index(body, "acquireFlock(lifecycleLock)")
						xferIdx := strings.Index(body, "transferJailAndMemAdmit(")
						sawTry = lockIdx > 0 && xferIdx > lockIdx &&
							!strings.Contains(body, "warm.lock")
					case "FastDeleteDocker":
						lockIdx := strings.Index(body, "acquireFlock(lifecycleLock)")
						relIdx := strings.Index(body, "releaseMemAdmit(id)")
						sawFast = lockIdx > 0 && relIdx > lockIdx &&
							!strings.Contains(body, "warm.lock")
					case "transferJailAndMemAdmit":
						sawTransfer = strings.Contains(body, "acquireFlock(memLockFile)") &&
							strings.Contains(body, "defer releaseFlock(fd)") &&
							!strings.Contains(body, "lifecycleLock") &&
							!strings.Contains(body, "warm.lock")
					case "releaseMemAdmit":
						sawRelease = strings.Contains(body, "acquireFlock(memLockFile)") &&
							strings.Contains(body, "defer releaseFlock(fd)") &&
							!strings.Contains(body, "lifecycleLock") &&
							!strings.Contains(body, "warm.lock")
					}
				}
				return sawTry && sawFast && sawTransfer && sawRelease
			case "ctrns":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "Claim" {
						continue
					}
					body := canonical(fn)
					return strings.Contains(body, "os.OpenFile(warmLockPath,") &&
						strings.Contains(body, "unix.Flock(int(lockFile.Fd()), unix.LOCK_EX)") &&
						!strings.Contains(body, "mem.lock") &&
						!strings.Contains(body, "lifecycleLock")
				}
				return false
			}
			return true
		},
	)
}

// T-MEM-3 atomic warm-handoff transfer check: verify verifyMemDir checks
// root-owned non-symlink directory, and transferJailAndMemAdmit holds mem.lock
// across both jail rename and shim.<slot>->shim.<id> ledger rename with rollback
// and mtime refresh.
func mem3() {
	const warm = "internal/backend/warm_handoff_linux.go"
	const rule = `package backend
	func verifyMemDir() error {
		var st unix.Stat_t
		if err := unix.Lstat(memDir, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 {
			return fmt.Errorf("memory ledger %s is not a root-owned directory", memDir)
		}
		return nil
	}
	func transferJailAndMemAdmit(slot, id, oldJail, newJail string) error {
		if err := verifyMemDir(); err != nil {
			return err
		}
		fd, err := acquireFlock(memLockFile)
		if err != nil {
			return err
		}
		defer releaseFlock(fd)
		src := filepath.Join(memDir, "shim."+slot)
		dst := filepath.Join(memDir, "shim."+id)
		if !fileExists(src) || fileExists(dst) {
			return fmt.Errorf("memadmit entry missing or target exists")
		}
		_ = os.RemoveAll(newJail)
		if err := os.Rename(oldJail, newJail); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			if rbErr := os.Rename(newJail, oldJail); rbErr != nil {
				now := time.Now()
				_ = os.Chtimes(src, now, now)
				return fmt.Errorf("rename ledger %s->%s (%w); rollback jail %s->%s failed (%v)", src, dst, err, newJail, oldJail, rbErr)
			}
			return err
		}
		now := time.Now()
		_ = os.Chtimes(dst, now, now)
		return nil
	}`

	check(
		[]string{warm},
		[]string{rule},
		[]mutation{
			{warm, `st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0`, `false`},
			{warm, `if !fileExists(src) || fileExists(dst)`, `if false`},
			{warm, `if rbErr := os.Rename(newJail, oldJail); rbErr != nil`, `if rbErr := error(nil); rbErr != nil`},
			{warm, `_ = os.Chtimes(src, now, now)`, `_ = src`},
			{warm, `_ = os.Chtimes(dst, now, now)`, `_ = now`},
			{warm, `if err := os.Rename(src, dst); err != nil`, `if err := os.Rename(src, dst); false`},
			{warm, "defer releaseFlock(fd)\n\tsrc := filepath.Join(memDir, \"shim.\"+slot)", "releaseFlock(fd)\n\tsrc := filepath.Join(memDir, \"shim.\"+slot)"},
		},
	)
}
