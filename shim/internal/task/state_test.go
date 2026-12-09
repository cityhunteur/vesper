package task

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/containerd/errdefs"
)

func TestLifecycle(t *testing.T) {
	tk := newTask("t1", "/b")
	if tk.Phase() != PhaseCreated {
		t.Fatal("new task must be created")
	}
	if err := tk.MarkDeleted(); err != nil {
		t.Fatalf("delete from created is allowed: %v", err)
	}
	select {
	case <-tk.Exited():
	default:
		t.Fatal("deleting a created task must settle waiters")
	}
	if err := tk.MarkDeleted(); !errdefs.IsNotFound(err) {
		t.Fatalf("second delete must be not found, got %v", err)
	}

	tk = newTask("t2", "/b")
	if err := tk.MarkRunning(42); err != nil || tk.Pid() != 42 {
		t.Fatalf("start: %v", err)
	}
	if err := tk.MarkRunning(43); !errdefs.IsFailedPrecondition(err) {
		t.Fatalf("second start must be a failed precondition, got %v", err)
	}
	if err := tk.MarkDeleted(); !errdefs.IsFailedPrecondition(err) {
		t.Fatalf("delete while running must be a failed precondition, got %v", err)
	}
	at := time.Now()
	if !tk.MarkExited(3, at) {
		t.Fatal("first exit must be recorded")
	}
	if tk.MarkExited(137, time.Now()) {
		t.Fatal("second exit must be ignored")
	}
	st, when := tk.Exit()
	if st != 3 || !when.Equal(at) || tk.Phase() != PhaseStopped {
		t.Fatalf("exit not recorded: %d %v %s", st, when, tk.Phase())
	}
	if err := tk.MarkDeleted(); err != nil || tk.Phase() != PhaseDeleted {
		t.Fatalf("delete after exit: %v", err)
	}
}

func TestHasShareNet(t *testing.T) {
	if hasShareNet([]string{"--ctrns"}) {
		t.Error("a Docker task with no share was said to have a share server")
	}
	if !hasShareNet([]string{"--ctrns", "--share-net", "--unfs-mount", "/Users/me"}) {
		t.Error("a Docker task with shares was said to have none")
	}
}

func TestDiscardUnusedDrive(t *testing.T) {
	img := filepath.Join(t.TempDir(), "c1.ext4")
	if err := os.WriteFile(img, []byte("drive"), 0o600); err != nil {
		t.Fatal(err)
	}
	tk := newTask("c1", "/b")
	tk.Docker, tk.Image, tk.builtDrive = true, img, true
	discardUnusedDrive(tk)
	if _, err := os.Lstat(img); !os.IsNotExist(err) {
		t.Fatalf("unused freshly built drive was not removed: err=%v", err)
	}
	if tk.builtDrive {
		t.Fatal("builtDrive should be cleared after discard")
	}
	// Reused drive (builtDrive == false) must never be removed.
	if err := os.WriteFile(img, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	discardUnusedDrive(tk)
	if _, err := os.Lstat(img); err != nil {
		t.Fatalf("reused drive was removed: %v", err)
	}
}

func TestDockerWarmNetworkEligible(t *testing.T) {
	root := t.TempDir()
	old := dockerStoreRoots
	dockerStoreRoots = func() []string { return []string{root} }
	t.Cleanup(func() { dockerStoreRoots = old })

	writeCtr := func(id, hc, cfg string) {
		d := filepath.Join(root, id)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if hc != "" {
			if err := os.WriteFile(filepath.Join(d, "hostconfig.json"), []byte(hc), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if cfg != "" {
			if err := os.WriteFile(filepath.Join(d, "config.v2.json"), []byte(cfg), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeCtr("single", `{"NetworkMode":"bridge"}`, `{"NetworkSettings":{"Networks":{"bridge":{}}}}`)
	writeCtr("none", `{"NetworkMode":"none"}`, `{"NetworkSettings":{"Networks":{"none":{}}}}`)
	writeCtr("multi", `{"NetworkMode":"net1"}`, `{"NetworkSettings":{"Networks":{"net1":{},"net2":{}}}}`)

	if !dockerWarmNetworkEligible("single") {
		t.Error("single-network bridge container should be warm-eligible")
	}
	if dockerWarmNetworkEligible("none") {
		t.Error("--network=none container should not claim a warm slot")
	}
	if dockerWarmNetworkEligible("multi") {
		t.Error("multi-network container should not claim a warm slot")
	}
	if !dockerWarmNetworkEligible("missing") {
		t.Error("missing store entry should default to warm-eligible")
	}
}
