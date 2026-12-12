//go:build linux

package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerCredentials(t *testing.T) {
	valid := [9]int{uid, uid, uid, uid, uid, uid, 1, 1234, 1234}
	allowed := func(x [9]int) bool { return workerIdentity(x[0], x[1], x[2], x[3], x[4], x[5], x[6], x[7], x[8]) }
	if !allowed(valid) {
		t.Fatal("valid identity rejected")
	}
	for i := range valid {
		x := valid
		x[i] = 0
		if allowed(x) {
			t.Fatalf("accepted zero at index %d", i)
		}
	}
	x := valid
	x[6] = 2
	if allowed(x) {
		t.Fatal("accepted extra groups")
	}
	x = valid
	x[7], x[8] = 0, 0
	if allowed(x) {
		t.Fatal("accepted group zero")
	}
}

// Re-enter the actual worker branch before any supervisor setup. Run in
// a child so prctl and os.Exit cannot change the test runner.
func TestWorkerRejectsUnprepared(t *testing.T) {
	if os.Getenv("VESPER_WORKER_CHILD_TEST") == "1" {
		main()
		return
	}
	if os.Getuid() == uid {
		t.Skip("already running as service user")
	}
	path := filepath.Join(t.TempDir(), "upstream")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestWorkerRejectsUnprepared$")
	cmd.Env = []string{"VESPER_WORKER_CHILD_TEST=1", workerEnv + "=" + path}
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "unexpected Docker worker credentials") {
		t.Fatalf("worker admission: %v %s", err, output)
	}
}
