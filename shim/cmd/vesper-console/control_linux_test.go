package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Exercise the real control parser without a guest or any files under /run.
// An invalid payload size also prevents execution if the readiness guard
// regresses. It must be rejected after, not before, the warm guest check.
func TestUnconfiguredWarmControl(t *testing.T) {
	for _, path := range []string{warmStandbyMarker, configuredPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("requires an ordinary test host without %s", path)
		}
	}
	for _, op := range []string{"RUN", "EXEC"} {
		t.Run(op, func(t *testing.T) {
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			client := os.NewFile(uintptr(pair[0]), "client")
			defer client.Close()
			server := os.NewFile(uintptr(pair[1]), "server")
			defer server.Close()
			if _, err := fmt.Fprintf(client, "%s 1028 0 0\n", op); err != nil {
				t.Fatal(err)
			}
			s := sessionServer{warmStandby: true}
			s.handleControl(server)
			reply, err := io.ReadAll(client)
			if err != nil || !strings.Contains(string(reply), "guest-not-configured") {
				t.Fatalf("got %q, %v", reply, err)
			}
		})
	}
}
