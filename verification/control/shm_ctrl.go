package main

import (
	"go/ast"
	"strings"
)

// T-SHM-2 process-identity and socket-ownership check: verify ChrootJail
// openat2(RESOLVE_NO_SYMLINKS|RESOLVE_NO_MAGICLINKS) + Fchdir + Chroot("."),
// dialVerified SO_PEERCRED (Uid + Pid), ctrns.Claim post-PidfdOpen ProcStartTime,
// and FastDeleteDocker cgroup + holder pidfd verification before SIGKILL.
func shm2() {
	const (
		fc    = "internal/warmpool/fc_linux.go"
		ctrns = "internal/ctrns/ctrns.go"
		warm  = "internal/backend/warm_handoff_linux.go"
	)

	const fcRule = `package warmpool
	func ChrootJail(jailRoot string) error {
		fd, err := unix.Openat2(unix.AT_FDCWD, jailRoot, &unix.OpenHow{
			Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
		})
		if err != nil {
			return fmt.Errorf("open jail root %q: %w", jailRoot, err)
		}
		defer unix.Close(fd)
		if err := unix.Fchdir(fd); err != nil {
			return fmt.Errorf("fchdir %q: %w", jailRoot, err)
		}
		if err := syscall.Chroot("."); err != nil {
			return fmt.Errorf("chroot %q: %w", jailRoot, err)
		}
		if err := os.Chdir("/"); err != nil {
			return fmt.Errorf("chdir /: %w", err)
		}
		return nil
	}
	func verifyPeerCred(uc *net.UnixConn, expectedUID uint32, expectedPID int) error {
		raw, err := uc.SyscallConn()
		if err != nil {
			return err
		}
		var cred *unix.Ucred
		var ctlErr error
		if err := raw.Control(func(fd uintptr) {
			cred, ctlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		}); err != nil {
			return err
		}
		if ctlErr != nil {
			return ctlErr
		}
		if cred.Uid != expectedUID {
			return fmt.Errorf("unexpected peer uid %d (want %d)", cred.Uid, expectedUID)
		}
		if expectedPID > 0 && int(cred.Pid) != expectedPID {
			return fmt.Errorf("unexpected peer pid %d (want %d)", cred.Pid, expectedPID)
		}
		return nil
	}`

	check(
		[]string{fc, ctrns, warm},
		[]string{fcRule, "package ctrns", "package backend"},
		[]mutation{
			{fc, `unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS`, `0`},
			{fc, `if cred.Uid != expectedUID`, `if false`},
			{fc, `if expectedPID > 0 && int(cred.Pid) != expectedPID`, `if false`},
			{fc, `if peerErr := verifyPeerCred(uc, expectedUID, expectedPID); peerErr != nil`, `if peerErr := verifyPeerCred(uc, expectedUID, expectedPID); false`},
			{ctrns, `if serr != nil || gotStart != holderStart`, `if false`},
			{warm, `if procCgroup(p) != wantCG`, `if false`},
			{warm, `if got, serr := warmpool.ProcStartTime(pid); serr == nil && got == start`, `if true`},
		},
		func(f *ast.File) bool {
			switch f.Name.Name {
			case "warmpool":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "dialVerified" {
						continue
					}
					body := canonical(fn)
					return strings.Contains(body, "if checkPeer {\n\t\t\t\tif peerErr := verifyPeerCred(uc, expectedUID, expectedPID); peerErr != nil {")
				}
				return false
			case "ctrns":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "Claim" {
						continue
					}
					body := canonical(fn)
					openIdx := strings.Index(body, "pidfd, err := unix.PidfdOpen(holderPid, 0)")
					startIdx := strings.Index(body, "gotStart, serr := warmpool.ProcStartTime(holderPid)")
					checkIdx := strings.Index(body, "if serr != nil || gotStart != holderStart {")
					return openIdx > 0 && startIdx > openIdx && checkIdx > startIdx
				}
				return false
			case "backend":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "FastDeleteDocker" {
						continue
					}
					body := canonical(fn)
					cgOpen := strings.Index(body, "fd, err := unix.PidfdOpen(p, 0)")
					cgCheck := strings.Index(body, "if procCgroup(p) != wantCG {")
					cgKill := strings.Index(body, "unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)")
					hOpen := strings.Index(body, "if pfd, err := unix.PidfdOpen(pid, 0); err == nil {")
					hCheck := strings.Index(body, "if got, serr := warmpool.ProcStartTime(pid); serr == nil && got == start {")
					hKill := strings.Index(body, "unix.PidfdSendSignal(pfd, unix.SIGKILL, nil, 0)")
					return cgOpen > 0 && cgCheck > cgOpen && cgKill > cgCheck &&
						hOpen > cgKill && hCheck > hOpen && hKill > hCheck
				}
				return false
			}
			return true
		},
	)
}

// T-SHM-3 exec port allocator and guest RELEASE non-aliasing check.
func shm3() {
	const (
		task  = "internal/task/service.go"
		serve = "cmd/vesper-console/serve_linux.go"
	)

	const taskRule = `package task
	func (s *Service) releasePort(ctx context.Context, id string, t *Task) {
		if t.Port == 0 {
			return
		}
		releaseOK := false
		if t.guestKnows {
			if s.backend == nil {
				return
			}
			if err := s.backend.Release(ctx, id, t.Port); err != nil {
				log.G(ctx).WithError(err).WithField("port", t.Port).Warn("exec session not released; its port is not reused")
				return
			}
			releaseOK = true
		}
		if !canRecycleExecPort(t.Port, t.guestKnows, releaseOK) {
			return
		}
		s.mu.Lock()
		s.freePorts = append(s.freePorts, t.Port)
		s.mu.Unlock()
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
	)
	func (s *sessionServer) handleRelease(conn io.Writer, port uint32, dir string) {
		if port == 1028 {
			writeFail(conn, "release", "workload-session")
			return
		}
		if !fileExists(dir) {
			_, _ = fmt.Fprintln(conn, "OK")
			return
		}
		if !fileExists(filepath.Join(dir, "status")) {
			writeFail(conn, "release", "session-running")
			return
		}
		s.sessMu.Lock()
		done := s.sessions[port]
		s.sessMu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				writeFail(conn, "release", "session-still-running")
				return
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			writeFail(conn, "release", "remove-failed")
			return
		}
		_, _ = fmt.Fprintln(conn, "OK")
	}`

	check(
		[]string{task, serve},
		[]string{taskRule, serveRule},
		[]mutation{
			{task, `nextPort: 1032`, `nextPort: 1028`},
			{task, `if !ok {`, `if false {`},
			{task, `s.nextPort = newNext`, `_ = newNext`},
			{task, `if !canRecycleExecPort(t.Port, t.guestKnows, releaseOK) {`, `if false {`},
			{serve, "if port == 1028 {\n\t\twriteFail(conn, \"release\", \"workload-session\")", "if false {\n\t\twriteFail(conn, \"release\", \"workload-session\")"},
			{serve, `if !fileExists(filepath.Join(dir, "status"))`, `if false`},
			{serve, `if err := os.RemoveAll(dir); err != nil`, `if err := os.RemoveAll(dir); false`},
		},
		func(f *ast.File) bool {
			if f.Name.Name != "task" {
				return true
			}
			var sawNew, sawExec bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "NewService":
					sawNew = strings.Contains(body, "nextPort: 1032")
				case "Exec":
					sawExec = strings.Contains(body, "port, newNext, fromFree, ok := nextExecPortStep(n > 0, topFree, s.nextPort)") &&
						strings.Contains(body, "if !ok {") &&
						strings.Contains(body, "s.nextPort = newNext")
				}
			}
			return sawNew && sawExec
		},
	)
}

// T-SHM-5 Go DNS isolation check: verify warm_handoff_linux.go installs the
// exact D-136 port range, tc filters, and iptables VESPER_DNS* rules, and
// cmd/vesper-dns/main.go irreversibly drops root privileges.
func shm5() {
	const (
		warm = "internal/backend/warm_handoff_linux.go"
		dns  = "cmd/vesper-dns/main.go"
	)

	const dnsRule = `package main
	import (
		"fmt"
		"net"
		"os"
		"strconv"
		"syscall"
		"github.com/cityhunteur/vesper/shim/internal/dnsfwd"
	)`

	check(
		[]string{warm, dns},
		[]string{"package backend", dnsRule},
		[]mutation{
			{warm, `echo "61000 61999" > /proc/sys/net/ipv4/ip_local_port_range`, `echo "32768 60999" > /proc/sys/net/ipv4/ip_local_port_range`},
			{warm, `iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT`, `iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 -j ACCEPT`},
			{warm, `iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT`, `iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 -j ACCEPT`},
			{warm, `iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p tcp --syn -m conntrack --ctstate DNAT -m connlimit --connlimit-above 16 -j DROP`, `true`},
			{dns, `if syscall.Setuid(0) == nil {`, `if false {`},
			{dns, `if err := syscall.Setgroups(nil); err != nil`, `if err := syscall.Setgroups(nil); false`},
		},
		func(f *ast.File) bool {
			switch f.Name.Name {
			case "backend":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "wireWarmNetns" {
						continue
					}
					body := canonical(fn)
					return strings.Contains(body, `echo "61000 61999" > /proc/sys/net/ipv4/ip_local_port_range`) &&
						strings.Contains(body, `prio 1 protocol ip flower dst_ip $IP ip_proto udp src_port 53 dst_port 61000-61999`) &&
						strings.Contains(body, `prio 2 protocol ip flower dst_ip $IP ip_proto tcp src_port 53 dst_port 61000-61999`) &&
						strings.Contains(body, `iptables -w -A VESPER_DNS_IN -s 169.254.78.2 -p tcp --syn -m conntrack --ctstate DNAT -m connlimit --connlimit-above 16 -j DROP`) &&
						strings.Contains(body, `iptables -w -A VESPER_DNS_REPLY -p udp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT`) &&
						strings.Contains(body, `iptables -w -A VESPER_DNS_REPLY -p tcp --sport 53 --dport 61000:61999 -m conntrack --ctstate ESTABLISHED -j ACCEPT`)
				}
				return false
			case "main":
				for _, d := range f.Decls {
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "main" {
						continue
					}
					body := canonical(fn)
					sg := strings.Index(body, "if err := syscall.Setgroups(nil); err != nil {")
					sgid := strings.Index(body, "if err := syscall.Setgid(uid); err != nil {")
					suid := strings.Index(body, "if err := syscall.Setuid(uid); err != nil {")
					rechk := strings.Index(body, "if syscall.Setuid(0) == nil {")
					serve := strings.Index(body, "s.ServeUDP(udp)")
					return sg > 0 && sgid > sg && suid > sgid && rechk > suid && serve > rechk
				}
				return false
			}
			return true
		},
	)
}
