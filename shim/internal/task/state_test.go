package task

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	taskAPI "github.com/containerd/containerd/api/runtime/task/v3"
	"github.com/containerd/errdefs"

	"github.com/cityhunteur/vesper/shim/internal/backend"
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

type startDriveBackend struct {
	backend.Backend
	sessionErr error
}

func (b *startDriveBackend) Launch(context.Context, string, string, []string) (int, error) {
	return 1234, nil
}
func (b *startDriveBackend) Cleanup(context.Context, string, bool) error { return nil }
func (b *startDriveBackend) LogPath(string) string                       { return "/tmp/console.log" }
func (b *startDriveBackend) OpenSession(context.Context, string, uint32, []byte, bool, backend.IO) (*backend.Session, error) {
	return nil, b.sessionErr
}

func TestStartDriveDiscardBoundary(t *testing.T) {
	// COR-03: an ambiguous OpenSession error (e.g. lost STARTED ack after runc started) MUST preserve a fresh drive.
	imgKeep := filepath.Join(t.TempDir(), "keep.ext4")
	if err := os.WriteFile(imgKeep, []byte("first-start-writes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sKeep, err := NewService(context.Background(), nil, nil, &startDriveBackend{
		sessionErr: errors.New(`guest control reply "": EOF`),
	})
	if err != nil {
		t.Fatal(err)
	}
	tkKeep := newTask("keep", t.TempDir())
	tkKeep.Docker, tkKeep.Image, tkKeep.builtDrive, tkKeep.Config = true, imgKeep, true, []byte(`{}`)
	sKeep.task = tkKeep
	if _, err := sKeep.Start(context.Background(), &taskAPI.StartRequest{ID: "keep"}); err == nil {
		t.Fatal("expected Start error on lost STARTED ack")
	}
	if _, err := os.Lstat(imgKeep); err != nil {
		t.Fatalf("fresh drive was deleted on ambiguous OpenSession error: %v", err)
	}
	if tkKeep.builtDrive {
		t.Fatal("builtDrive should be cleared after ambiguous OpenSession failure")
	}

	// An error provably before guest runc execution (wrapping backend.ErrBeforeExec) discards the unused fresh drive.
	imgDrop := filepath.Join(t.TempDir(), "drop.ext4")
	if err := os.WriteFile(imgDrop, []byte("unused"), 0o600); err != nil {
		t.Fatal(err)
	}
	sDrop, err := NewService(context.Background(), nil, nil, &startDriveBackend{
		sessionErr: fmt.Errorf("%w: guest start p1028: FAIL volumes bad label", backend.ErrBeforeExec),
	})
	if err != nil {
		t.Fatal(err)
	}
	tkDrop := newTask("drop", t.TempDir())
	tkDrop.Docker, tkDrop.Image, tkDrop.builtDrive, tkDrop.Config = true, imgDrop, true, []byte(`{}`)
	sDrop.task = tkDrop
	if _, err := sDrop.Start(context.Background(), &taskAPI.StartRequest{ID: "drop"}); err == nil {
		t.Fatal("expected Start error on pre-exec refusal")
	}
	if _, err := os.Lstat(imgDrop); !os.IsNotExist(err) {
		t.Fatalf("unused fresh drive was not discarded on ErrBeforeExec: err=%v", err)
	}
}

type failedRelayBackend struct{ startDriveBackend }

func (*failedRelayBackend) RelayDockerAPI(string) (io.Closer, error) {
	return nil, errors.New("relay unavailable")
}

func TestRelaySetupFailure(t *testing.T) {
	for _, fresh := range []bool{true, false} {
		s, err := NewService(context.Background(), nil, nil, &failedRelayBackend{})
		if err != nil {
			t.Fatal(err)
		}
		task := newTask("relay", t.TempDir())
		img := filepath.Join(t.TempDir(), "root.ext4")
		if err := os.WriteFile(img, []byte("drive"), 0o600); err != nil {
			t.Fatal(err)
		}
		task.Docker, task.Image, task.builtDrive = true, img, fresh
		task.LaunchArgs = []string{dockerAPIArg}
		s.task = task
		if _, err := s.Start(context.Background(), &taskAPI.StartRequest{ID: task.ID}); err == nil {
			t.Fatal("expected relay setup error")
		}
		_, err = os.Stat(img)
		if task.guestKnows || task.builtDrive || (fresh && !os.IsNotExist(err)) || (!fresh && err != nil) {
			t.Fatalf("fresh=%t: guestKnows=%t builtDrive=%t stat=%v", fresh, task.guestKnows, task.builtDrive, err)
		}
	}
}
