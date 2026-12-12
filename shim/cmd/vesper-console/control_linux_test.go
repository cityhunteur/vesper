package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"
)

func controlRequest(t *testing.T, s *sessionServer, request string) string {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	client := os.NewFile(uintptr(pair[0]), "client")
	defer client.Close()
	server := os.NewFile(uintptr(pair[1]), "server")
	defer server.Close()
	if _, err := io.WriteString(client, request); err != nil {
		t.Fatal(err)
	}
	if err := unix.Shutdown(pair[0], unix.SHUT_WR); err != nil {
		t.Fatal(err)
	}
	s.handleControl(server)
	reply, err := io.ReadAll(client)
	if err != nil {
		t.Fatal(err)
	}
	return string(reply)
}

func TestUnconfiguredWarmControl(t *testing.T) {
	for _, tc := range []struct{ request, reason string }{
		{"CONFIGURE", "invalid-request"},
		{"CONFIGURE 1028\n", "invalid-request"},
		{"CONFIGURE 12 1 0\n", "invalid-port"},
		{"CONFIGURE 1028 0 0\n", "invalid-size"},
		{"CONFIGURE 1028 16385 0\n", "invalid-size"},
		{"CONFIGURE 1028 1 1\n", "invalid-terminal"},
		{"CONFIGURE 1028 3 0\n{}", "read configure payload"},
		{"CONFIGURE 1028 1 0\n{", "parse configure JSON"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			dir := t.TempDir()
			c := configuration{lock: filepath.Join(dir, "lock"), ready: filepath.Join(dir, "ready")}
			s := &sessionServer{warmStandby: true}
			if err := s.arm(c); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(c.lock); err != nil {
				t.Fatal(err)
			}
			if reply := controlRequest(t, s, tc.request); !strings.Contains(reply, tc.reason) {
				t.Fatal(reply)
			}
			if reply := controlRequest(t, s, "CONFIGURE 1028 1 0\n"); !strings.Contains(reply, "configure already claimed") {
				t.Fatal(reply)
			}
			for _, op := range []string{"RUN", "EXEC"} {
				// A zero length prevents execution even if the guard regresses.
				if reply := controlRequest(t, s, op+" 1028 0 0\n"); !strings.Contains(reply, "guest-not-configured") {
					t.Fatal(reply)
				}
			}
			if _, err := os.Stat(c.lock); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(c.ready); !os.IsNotExist(err) {
				t.Fatal("unexpected ready marker", err)
			}
			restarted := &sessionServer{warmStandby: true}
			if err := restarted.arm(c); err == nil || restarted.pending {
				t.Fatal("rearmed after failure")
			}
		})
	}
}

func TestWarmClaimBeforeDispatch(t *testing.T) {
	dir := t.TempDir()
	s := &sessionServer{warmStandby: true}
	c := configuration{lock: filepath.Join(dir, "missing", "lock"), ready: filepath.Join(dir, "ready")}
	if err := s.arm(c); err == nil || s.pending {
		t.Fatal("armed with no lock")
	}
	c.lock = filepath.Join(dir, "lock")
	if err := s.arm(c); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var refused atomic.Int32
	for range 32 {
		wg.Go(func() {
			err := s.configure([]string{"CONFIGURE", "1028", "0", "0"}, strings.NewReader(""))
			if err == nil {
				t.Error("accepted malformed request")
				return
			}
			switch err.Error() {
			case "configure already claimed":
				refused.Add(1)
			case "invalid-size":
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if refused.Load() != 31 || s.pending {
		t.Fatalf("refused=%d pending=%t", refused.Load(), s.pending)
	}
}
