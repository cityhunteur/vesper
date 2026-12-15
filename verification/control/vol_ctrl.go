package main

import (
	"go/ast"
	"strings"
)

// T-VOL-2 generation preservation check: verify statx STATX_BTIME, Sweep
// moving mismatched nlink==1 images to PreservedDir, PrepareVolume refusing
// reseed when PreservedFor is non-empty, and AuthZRes 2xx delete/prune discard.
func vol2() {
	const (
		vols    = "internal/volumes/volumes.go"
		volsLin = "internal/volumes/volumes_linux.go"
		backend = "internal/backend/docker_linux.go"
		authSrv = "internal/authz/server.go"
	)

	const volsLinRule = `package volumes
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
	}`

	check(
		[]string{vols, volsLin, backend, authSrv},
		[]string{"package volumes", volsLinRule, "package backend", "package authz"},
		[]mutation{
			{volsLin, `st.Mask&unix.STATX_BTIME == 0`, `false`},
			{volsLin, `unix.AT_SYMLINK_NOFOLLOW`, `0`},
			{vols, "if n, err := links(path); err != nil || n != 1 {\n\t\t\tcontinue\n\t\t}\n\t\tif ok {", "if false {\n\t\t\tcontinue\n\t\t}\n\t\tif ok {"},
			{vols, `if os.Rename(path, dst) == nil`, `if os.Remove(path) == nil`},
			{vols, "if n, err := links(p); err != nil || n != 1 {", "if false {"},
			{vols, "if err != nil || ok {\n\t\t\tcontinue\n\t\t}", "if err != nil {\n\t\t\tcontinue\n\t\t}"},
			{backend, `if err := checkPreservedVolume(name, image); err != nil`, `if err := checkPreservedVolume(name, image); false`},
			{authSrv, `m.ResponseStatusCode >= 200 && m.ResponseStatusCode < 300`, `true`},
		},
		func(f *ast.File) bool {
			var sawSweep, sawSweepRem, sawRemPres, sawPrep, sawAuth bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "Sweep":
					sawSweep = strings.Contains(body, "if n, err := links(path); err != nil || n != 1 {") &&
						strings.Contains(body, "if ok {") &&
						strings.Contains(body, "if os.Rename(path, dst) == nil {")
				case "SweepRemoved":
					sawSweepRem = strings.Contains(body, "if err != nil || ok {\n\t\t\tcontinue\n\t\t}") &&
						strings.Contains(body, "if n, err := links(path); err != nil || n != 1 {")
				case "RemovePreserved":
					sawRemPres = strings.Contains(body, "if n, err := links(p); err != nil || n != 1 {")
				case "PrepareVolume":
					sweepIdx := strings.Index(body, "volumes.Sweep()")
					checkIdx := strings.Index(body, "if err := checkPreservedVolume(name, image); err != nil {")
					buildIdx := strings.Index(body, "buildExt4(")
					sawPrep = sweepIdx > 0 && checkIdx > sweepIdx && buildIdx > checkIdx
				case "Handler":
					sawAuth = strings.Contains(body, "m.ResponseStatusCode >= 200 && m.ResponseStatusCode < 300") &&
						strings.Contains(body, "volumes.SweepRemoved()") &&
						strings.Contains(body, "volumes.RemovePreserved(name)")
				}
			}
			switch f.Name.Name {
			case "volumes":
				// volumes_linux.go checked by volsLinRule; volumes.go has Sweep/SweepRemoved/RemovePreserved.
				for _, d := range f.Decls {
					if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "Sweep" {
						return sawSweep && sawSweepRem && sawRemPres
					}
				}
			case "backend":
				return sawPrep
			case "authz":
				return sawAuth
			}
			return true
		},
	)
}

// T-VOL-3 ext4 superblock identity & dirty-RO refusal check.
func vol3() {
	const (
		guest = "cmd/vesper-console/volumes_linux.go"
		vols  = "internal/volumes/volumes.go"
	)

	const guestRule = `package main
	import (
		"bytes"
		"encoding/json"
		"fmt"
		"os"
		"path/filepath"
		"regexp"
		"time"
		"golang.org/x/sys/unix"
		"github.com/cityhunteur/vesper/shim/internal/bundle"
	)
	` + "var volumeDevice = regexp.MustCompile(`^/dev/vd[b-i]$`)" + `
	func ext4Label(path string) (label string, needsRecovery bool, err error) {
		f, err := os.Open(path)
		if err != nil {
			return "", false, err
		}
		defer f.Close()
		sb := make([]byte, 1024)
		if _, err := f.ReadAt(sb, 1024); err != nil {
			return "", false, fmt.Errorf("read the superblock: %w", err)
		}
		magicOK, dirty := ext4SuperblockCheck(sb[0x38], sb[0x39], sb[0x60])
		if !magicOK {
			return "", false, fmt.Errorf("no ext4 file system")
		}
		name := sb[0x78 : 0x78+16]
		if i := bytes.IndexByte(name, 0); i >= 0 {
			name = name[:i]
		}
		return string(name), dirty, nil
	}`

	const labelRule = `package volumes
	func Label(name string) string {
		sum := sha256.Sum256([]byte(name))
		return "vv" + hex.EncodeToString(sum[:7])
	}`

	check(
		[]string{guest, vols},
		[]string{guestRule, labelRule},
		[]mutation{
			{guest, `if !magicOK`, `if false`},
			{guest, `return string(name), dirty, nil`, `return string(name), false, nil`},
			{guest, `if !volumeMountAllowed(true, label == v.Label, v.ReadOnly, dirty)`, `if false`},
			{guest, `if label != v.Label`, `if false`},
			{guest, `!volumeDevice.MatchString(v.Device) || v.Label == ""`, `false`},
			{vols, `sum[:7]`, `sum[:8]`},
		},
		func(f *ast.File) bool {
			if f.Name.Name != "main" {
				return true
			}
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Name.Name != "checkVolumes" {
					continue
				}
				body := canonical(fn)
				return strings.Contains(body, `if !volumeDevice.MatchString(v.Device) || v.Label == "" {`) &&
					strings.Contains(body, "if !volumeMountAllowed(true, label == v.Label, v.ReadOnly, dirty) {") &&
					strings.Contains(body, "if label != v.Label {")
			}
			return false
		},
	)
}

// T-VOL-4 pre-EXIT volsync barrier check.
func vol4() {
	const (
		guest = "cmd/vesper-console/volumes_linux.go"
		serve = "cmd/vesper-console/serve_linux.go"
	)

	const syncRule = `package main
	import (
		"bytes"
		"encoding/json"
		"fmt"
		"os"
		"path/filepath"
		"regexp"
		"time"
		"golang.org/x/sys/unix"
		"github.com/cityhunteur/vesper/shim/internal/bundle"
	)
	func syncVolumeFDsWith(fds []volumeSyncFD, ops volumeSyncOps) error {
		var firstErr error
		for _, vf := range fds {
			serr := ops.syncfs(vf.fd)
			_ = ops.closeFD(vf.fd)
			var uerr error
			if vf.mountPoint != "" {
				uerr = ops.unmount(vf.mountPoint, 0)
				_ = os.Remove(vf.mountPoint)
			}
			if serr != nil && firstErr == nil {
				firstErr = fmt.Errorf("sync volume %s (%s): %w", vf.name, vf.device, serr)
			} else if uerr != nil && firstErr == nil {
				firstErr = fmt.Errorf("unmount volume %s (%s): %w", vf.name, vf.device, uerr)
			}
		}
		return firstErr
	}`

	const serveRule = `package main
	import (
		"bufio"
		"bytes"
		"fmt"
		"io"
		"os"
		"os/exec"
		"path/filepath"
		"strconv"
		"strings"
		"sync"
		"syscall"
		"time"
		"github.com/cityhunteur/vesper/shim/internal/shares"
		"golang.org/x/sys/unix"
	)`

	check(
		[]string{guest, serve},
		[]string{syncRule, serveRule},
		[]mutation{
			{guest, `serr := ops.syncfs(vf.fd)`, `var serr error`},
			{guest, `ops.mount(v.Device, mp, "ext4", unix.MS_NOSUID|unix.MS_NODEV, "")`, `nil`},
			{serve, `serr := syncGuestFS(dir, volFDs)`, `var serr error`},
			{serve, `if flushErr != nil {`, `if false {`},
			{serve, `writeFail(conn, "flush", flushErr.Error())`, `_ = flushErr`},
			{serve, `shares.UnmountAll(dir, "/newroot")`, `nil`},
		},
		func(f *ast.File) bool {
			var sawOpen, sawRun bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "openVolumeSyncFDsWith":
					sawOpen = strings.Contains(body, `ops.mount(v.Device, mp, "ext4", unix.MS_NOSUID|unix.MS_NODEV, "")`) &&
						strings.Contains(body, "ops.openDir(mp)")
				case "handleRun":
					syncIdx := strings.Index(body, "serr := syncGuestFS(dir, volFDs)")
					unmountIdx := strings.Index(body, `shares.UnmountAll(dir, "/newroot")`)
					flushIdx := strings.Index(body, "if flushErr != nil {\n\t\twriteFail(conn, \"flush\", flushErr.Error())\n\t\treturn\n\t}")
					exitIdx := strings.Index(body, `fmt.Fprintf(conn, "EXIT %d\n", res.rc)`)
					sawRun = syncIdx > 0 && unmountIdx > syncIdx && flushIdx > unmountIdx && exitIdx > flushIdx
				}
			}
			return sawOpen || sawRun
		},
	)
}

// T-SHM-4 ErrBeforeExec drive preservation check: OpenSession wraps
// ErrBeforeExec strictly on the 4 pre-READY failure paths, and Service.Start
// discards a fresh drive on OpenSession error only when errors.Is(err, ErrBeforeExec).
func shm4() {
	const (
		sess = "internal/backend/session.go"
		task = "internal/task/service.go"
	)

	check(
		[]string{sess, task},
		[]string{"package backend", "package task"},
		[]mutation{
			{sess, `return nil, fmt.Errorf("send config: %w", err)`, `return nil, fmt.Errorf("%w: send config: %w", ErrBeforeExec, err)`},
			{sess, "if !strings.HasPrefix(line, \"STARTED \") {\n\t\treturn nil, fmt.Errorf(\"guest start p%d: %s\", port, line)", "if !strings.HasPrefix(line, \"STARTED \") {\n\t\treturn nil, fmt.Errorf(\"%w: guest start p%d: %s\", ErrBeforeExec, port, line)"},
			{sess, `strings.HasPrefix(line, "ERROR ") || strings.HasPrefix(line, "FAIL ")`, `true`},
			{task, `if shouldDiscardFreshDrive(t.Docker, t.builtDrive, t.Image != "", errors.Is(err, backend.ErrBeforeExec)) {`, `if true {`},
			{task, "} else {\n\t\t\t\tt.builtDrive = false", "} else {\n\t\t\t\t_ = t.builtDrive"},
			{task, "if shouldDiscardFreshDrive(t.Docker, t.builtDrive, t.Image != \"\", errors.Is(err, backend.ErrBeforeExec)) {\n\t\t\t\tdiscardUnusedDrive(t)", "if shouldDiscardFreshDrive(t.Docker, t.builtDrive, t.Image != \"\", errors.Is(err, backend.ErrBeforeExec)) {\n\t\t\t\t_ = t"},
		},
		func(f *ast.File) bool {
			switch f.Name.Name {
			case "backend":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "OpenSession" {
						continue
					}
					body := canonical(fn)
					// Exactly 4 ErrBeforeExec occurrences, all before/at the READY check.
					if strings.Count(body, "ErrBeforeExec") != 4 {
						return false
					}
					readyEnd := strings.Index(body, "var dialed [3]*net.UnixConn")
					lastErr := strings.LastIndex(body, "ErrBeforeExec")
					return readyEnd > 0 && lastErr > 0 && lastErr < readyEnd &&
						strings.Contains(body, `return nil, fmt.Errorf("send config: %w", err)`) &&
						strings.Contains(body, `if strings.HasPrefix(line, "ERROR ") || strings.HasPrefix(line, "FAIL ") {`) &&
						strings.Contains(body, `return nil, fmt.Errorf("guest start p%d: %s", port, line)`)
				}
				return false
			case "task":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "Start" {
						continue
					}
					body := canonical(fn)
					return strings.Contains(body, "if shouldDiscardFreshDrive(t.Docker, t.builtDrive, t.Image != \"\", errors.Is(err, backend.ErrBeforeExec)) {\n\t\t\t\tdiscardUnusedDrive(t)\n\t\t\t} else {\n\t\t\t\tt.builtDrive = false\n\t\t\t}")
				}
				return false
			}
			return true
		},
	)
}
