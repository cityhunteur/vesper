// vesper-console receives runc's terminal master; it has no vsock listener and never executes workload argv.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/console"
	runc "github.com/containerd/go-runc"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"

	"github.com/cityhunteur/vesper/shim/internal/runcwrap"
	"github.com/cityhunteur/vesper/shim/internal/shares"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "proof-pty" {
		code, err := proofPTY(os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(255)
		}
		os.Exit(code)
	}
	// shares mount|unmount SESSION-DIR: the session's host shares over NFS under /newroot (ADR 0009, GH #160 M4).
	// A failure prints one line on stdout, which vesper-guest-session passes on in its ERROR reply.
	if len(os.Args) == 4 && os.Args[1] == "shares" && (os.Args[2] == "mount" || os.Args[2] == "unmount") {
		f := shares.MountAll
		if os.Args[2] == "unmount" {
			f = shares.UnmountAll
		}
		if err := f(os.Args[3], "/newroot"); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	// volumes SESSION-DIR: check that each named volume's drive is there and carries its label (D-120). A failure
	// prints one line on stdout and fails the session.
	if len(os.Args) == 3 && os.Args[1] == "volumes" {
		if err := checkVolumes(os.Args[2]); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	// shares refresh SESSION-DIR: ask the share server for each mounted share as the task's uid (TD-097). It never
	// fails the session; its one line goes to the console.
	if len(os.Args) == 4 && os.Args[1] == "shares" && os.Args[2] == "refresh" {
		fmt.Fprintln(os.Stderr, refreshShares(os.Args[3]))
		return
	}
	// shares mount1 EXPORT ro|rw: one mount on descriptor 3, the child of `shares mount` (bounded by MountTimeout).
	if len(os.Args) == 5 && os.Args[1] == "shares" && os.Args[2] == "mount1" {
		if err := shares.MountOne(os.Args[3], os.Args[4]); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	// shares replay: share events from the System VM on stdin (vsock port 1026, GH #160 M6).
	if len(os.Args) == 3 && os.Args[1] == "shares" && os.Args[2] == "replay" {
		// The console, not stderr: socat sends stderr to the sender of the events, which may be gone (D-052).
		if tty, err := os.OpenFile("/dev/ttyS0", os.O_WRONLY|os.O_APPEND, 0); err == nil {
			defer tty.Close()
			shares.ReplayLog = tty
		}
		shares.ReplayAnswer = os.Stdout // socat carries it back to the sender of a notice
		shares.ReplayStall = 20 * time.Second
		t, m, r := shares.Replay(os.Stdin, "/run/sessions/p1028", "/newroot")
		fmt.Fprintf(os.Stderr, "VESPER-SHARE-REPLAY touched=%d missing=%d rejected=%d\n", t, m, r)
		return
	}
	// files SESSION-DIR: the files dockerd binds into a Docker task, from its config, under SESSION-DIR/files
	// (ADR 0011 §4). A failure prints one line on stdout, which vesper-guest-session passes on.
	if len(os.Args) == 3 && os.Args[1] == "files" {
		if err := writeDockerFiles(os.Args[2]); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "serve" {
		warm := len(os.Args) > 2 && os.Args[2] == "--warm-standby"
		if err := serveControl(warm); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "configure" {
		if err := configureGuest(os.Stdin); err != nil {
			fmt.Println(strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\"", ""), "\n", " "))
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "wait-dns" {
		if err := waitDNSReady(3 * time.Second); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "prepare" {
		if stage, err := prepareRun(os.Args[2]); err != nil {
			msg := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\"", ""), "\\", ""), "\n", " ")
			if len(msg) > 300 {
				msg = msg[:300]
			}
			fmt.Printf("%s %s\n", stage, msg)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "resize" {
		if err := resize(os.Args[2], os.Args[3], os.Args[4]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 3 || (os.Args[1] != "RUN" && os.Args[1] != "EXEC") {
		fmt.Fprintln(os.Stderr, "usage: vesper-console RUN|EXEC SESSION-DIR | resize SESSION-DIR ROWS COLS")
		os.Exit(1)
	}
	code, err := run(os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(255)
	}
	os.Exit(code)
}

// refreshShares makes the guest's NFS client hold the task's view of its shares. The guest mounted them as root, so
// the client kept root's attributes, and the share server answers each uid with that uid as the owner of the sharing
// user's files: a non-root task saw its shares owned by 0:0 until the cache expired (TD-097). A forced stat as the
// task's uid and gid replaces that view, as vesper-runc does for runc containers in the System VM (TD-062).
func refreshShares(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return "VESPER-SHARE-REFRESH error=no-config"
	}
	var s specs.Spec
	if err := json.Unmarshal(raw, &s); err != nil {
		return "VESPER-SHARE-REFRESH error=bad-config"
	}
	uid, gid, ok := runcwrap.ProcessIDs(&s)
	if !ok || uid == 0 {
		return "VESPER-SHARE-REFRESH none"
	}
	paths, err := shares.Mounted(dir, "/newroot")
	if err != nil {
		return "VESPER-SHARE-REFRESH error=" + strings.ReplaceAll(err.Error(), " ", "_")
	}
	if len(paths) == 0 {
		return "VESPER-SHARE-REFRESH none"
	}
	r := runcwrap.Refresh(runcwrap.Target{Paths: paths, UID: uid, GID: gid}, 5*time.Second)
	line := fmt.Sprintf("VESPER-SHARE-REFRESH uid=%d gid=%d refreshed=%d skipped=%d failed=%d", uid, gid, r.Refreshed, r.Skipped, len(r.Errors))
	if len(r.Errors) > 0 {
		line += " first=" + strings.ReplaceAll(r.Errors[0].Error(), " ", "_")
	}
	return line
}

func resize(dir, rows, cols string) error {
	c, err := net.DialTimeout("unix", filepath.Join(dir, "resize.sock"), time.Second)
	if err != nil {
		return fmt.Errorf("connect resize: %w", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	if _, err = fmt.Fprintf(c, "%s %s\n", rows, cols); err != nil {
		return fmt.Errorf("send resize: %w", err)
	}
	var reply string
	if _, err = fmt.Fscan(c, &reply); err != nil {
		return fmt.Errorf("read resize: %w", err)
	}
	if reply != "OK" {
		return fmt.Errorf("resize failed: %s", reply)
	}
	return nil
}

func run(op, dir string) (int, error) {
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return 0, fmt.Errorf("subreaper: %w", err)
	}
	socket, err := runc.NewConsoleSocket(filepath.Join(dir, "console.sock"))
	if err != nil {
		return 0, fmt.Errorf("console socket: %w", err)
	}
	defer socket.Close()
	ctl, err := net.Listen("unix", filepath.Join(dir, "resize.sock"))
	if err != nil {
		return 0, fmt.Errorf("resize socket: %w", err)
	}
	defer ctl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := []string{"--root", "/run/runc", "--log", filepath.Join(dir, "runc.log"), "--log-format", "json"}
	action := []string{"create", "--bundle", dir}
	if raw, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil && strings.Contains(string(raw), `"type":"mount"`) {
		action = append(action, "--no-pivot") // the guest's root is its initramfs (ADR 0011; see vesper-guest-session)
	}
	if op == "EXEC" {
		action = []string{"exec", "--detach", "--process", filepath.Join(dir, "config.json")}
	}
	action = append(action, "--console-socket", socket.Path(), "--pid-file", filepath.Join(dir, "child.pid"), "workload")
	cmd := exec.CommandContext(ctx, "/usr/bin/runc", append(args, action...)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start runc: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	type received struct {
		master console.Console
		err    error
	}
	masterC := make(chan received, 1)
	go func() { m, e := socket.ReceiveMaster(); masterC <- received{m, e} }()
	var master console.Console
	select {
	case result := <-masterC:
		if result.err != nil {
			<-done
			return 0, fmt.Errorf("receive console: %w", result.err)
		}
		master = result.master
		if err := <-done; err != nil {
			master.Close()
			return 0, fmt.Errorf("runc terminal: %w", err)
		}
	case err := <-done:
		if err != nil {
			return 0, fmt.Errorf("runc terminal: %w", err)
		}
		select {
		case result := <-masterC:
			if result.err != nil {
				return 0, result.err
			}
			master = result.master
		case <-ctx.Done():
			return 0, fmt.Errorf("receive console: %w", ctx.Err())
		}
	case <-ctx.Done():
		<-done
		return 0, fmt.Errorf("runc terminal timeout: %w", ctx.Err())
	}
	defer master.Close()
	epoller, err := console.NewEpoller()
	if err != nil {
		return 0, fmt.Errorf("console poller: %w", err)
	}
	defer epoller.Close()
	terminal, err := epoller.Add(master)
	if err != nil {
		return 0, fmt.Errorf("poll console: %w", err)
	}
	go func() { _ = epoller.Wait() }()
	go serveResize(ctl, master)
	output := make(chan struct{})
	go func() { _, _ = io.Copy(os.Stdout, terminal); close(output) }()
	go func() { _, _ = io.Copy(terminal, os.Stdin) }()
	if op == "RUN" {
		start := exec.CommandContext(ctx, "/usr/bin/runc", append(args, "start", "workload")...)
		start.Stderr = os.Stderr
		if err := start.Run(); err != nil {
			return 0, fmt.Errorf("runc start: %w", err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		return 0, fmt.Errorf("read guest pid: %w", err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid guest pid %q", raw)
	}
	if err := os.Rename(filepath.Join(dir, "child.pid"), filepath.Join(dir, "pid")); err != nil {
		return 0, fmt.Errorf("publish pid: %w", err)
	}
	var status unix.WaitStatus
	for {
		reaped, e := unix.Wait4(-1, &status, 0, nil)
		if e == unix.EINTR {
			continue
		}
		if e != nil {
			err = e
			break
		}
		if reaped == pid {
			err = nil
			break
		}
	}
	if err != nil {
		return 0, fmt.Errorf("wait guest pid %d: %w", pid, err)
	}
	if op == "RUN" {
		cleanup := exec.Command("/usr/bin/runc", append(args, "delete", "--force", "workload")...)
		cleanup.Stderr = os.Stderr
		if err := cleanup.Run(); err != nil {
			return 0, fmt.Errorf("destroy guest container: %w", err)
		}
	}
	_ = terminal.Shutdown(epoller.CloseConsole)
	<-output
	return exitCode(status), nil
}

func exitCode(status unix.WaitStatus) int {
	if status.Signaled() {
		return 128 + int(status.Signal())
	}
	return status.ExitStatus()
}

func serveResize(listener net.Listener, master console.Console) {
	for {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		_ = c.SetDeadline(time.Now().Add(time.Second))
		var rows, cols uint16
		_, err = fmt.Fscan(io.LimitReader(c, 64), &rows, &cols)
		if err == nil && rows > 0 && cols > 0 {
			err = master.Resize(console.WinSize{Height: rows, Width: cols})
		} else {
			err = fmt.Errorf("invalid size")
		}
		if err == nil {
			_, _ = fmt.Fprintln(c, "OK")
		} else {
			_, _ = fmt.Fprintln(c, "ERROR")
		}
		c.Close()
	}
}
