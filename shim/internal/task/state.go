package task

import (
	"fmt"
	"github.com/cityhunteur/vesper/shim/internal/bundle"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cityhunteur/vesper/shim/internal/backend"
	"github.com/containerd/errdefs"
)

// Phase is the task state machine: created -> running -> stopped -> deleted, with kill allowed from
// created (the task exits without ever running) and running.
type Phase int

const (
	PhaseCreated Phase = iota
	PhaseRunning
	PhaseStopped
	PhaseDeleted
)

func (p Phase) String() string {
	switch p {
	case PhaseCreated:
		return "created"
	case PhaseRunning:
		return "running"
	case PhaseStopped:
		return "stopped"
	case PhaseDeleted:
		return "deleted"
	}
	return fmt.Sprintf("phase(%d)", int(p))
}

// Task is one container task; the shim serves exactly one.
type Task struct {
	// paused: the workload's cgroup is frozen in the guest by runc pause (ADR 0011 slice 5, D-090); changed under
	// opMu, read by State.
	paused atomic.Bool
	// pauseUnknown: a pause or resume got no answer, so the guest may or may not have carried it out (TD-104). While
	// it is set, Pause and Resume both go to the guest, which answers OK when the workload is already in that state.
	pauseUnknown atomic.Bool
	opMu         sync.Mutex
	mu           sync.Mutex
	ID           string
	Bundle       string
	Image        string
	Config       []byte
	LaunchArgs   []string // vesper-microvm launch arguments for the task's host shares (GH #160 M5)
	SizeArgs     []string // vesper-microvm launch arguments for the machine the spec's resources ask for (TD-048)
	Docker       bool     // a dockerd task: its own drive and network namespace (ADR 0011)
	builtDrive   bool     // true when Create built a fresh container drive that has not yet started a workload (COR-03)
	Holder       int      // pid of the namespace holder of a Docker task
	holderDead   bool
	vmmPid       int // a Docker task's Firecracker pid; its pid is the holder's (ADR 0011 §2)
	dockerSpec   *specs.Spec
	dockerFiles  []bundle.DockerFile
	// dockerAnnotations carries the share list to the guest config built at Start (ADR 0011 slice 4).
	dockerAnnotations map[string]string
	// dockerAPI is the relay of a task that bound dockerd's socket (D-127); closed when the task's microVM ends.
	dockerAPI   io.Closer
	Port        uint32
	Session     *backend.Session
	stdinClosed bool
	// guestKnows is set once the guest may hold a session directory for Port (Start asked for one); its port is
	// then reused only after the guest released it (TD-041).
	guestKnows bool
	exiting    bool
	watchDone  chan struct{}
	Stdout     string
	Stderr     string
	Stdin      string
	Terminal   bool
	phase      Phase
	pid        int
	exitStatus uint32
	exitedAt   time.Time
	exited     chan struct{}
}

func newTask(id, bundle string) *Task {
	return &Task{ID: id, Bundle: bundle, phase: PhaseCreated, exited: make(chan struct{}), watchDone: make(chan struct{})}
}

// setDockerAPI keeps the task's Docker API relay, and closeDockerAPI ends it; a second close does nothing.
func (t *Task) setDockerAPI(c io.Closer) {
	t.mu.Lock()
	t.dockerAPI = c
	t.mu.Unlock()
}

func (t *Task) closeDockerAPI() {
	t.mu.Lock()
	c := t.dockerAPI
	t.dockerAPI = nil
	t.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (t *Task) Phase() Phase {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.phase
}

func (t *Task) Pid() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pid
}

// SetVMMPid records a Docker task's Firecracker pid.
func (t *Task) SetVMMPid(pid int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.vmmPid = pid
}

// CgroupPid is the pid whose cgroup is the microVM's: Firecracker's for a Docker task, else the task's pid.
func (t *Task) CgroupPid() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.vmmPid > 0 {
		return t.vmmPid
	}
	return t.pid
}

// HolderDead reports whether a Docker task's namespace holder has exited.
func (t *Task) HolderDead() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.holderDead
}

// SetCreatedPid is the pid a created task reports until it starts: a Docker task's namespace holder, which
// containerd hands dockerd through Connect to wire the network (ADR 0011 §2).
func (t *Task) SetCreatedPid(pid int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pid = pid
}

// MarkRunning records the VMM pid; only valid from created.
func (t *Task) MarkRunning(pid int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.phase != PhaseCreated {
		return fmt.Errorf("task %s is %s, not created: %w", t.ID, t.phase, errdefs.ErrFailedPrecondition)
	}
	t.phase = PhaseRunning
	t.pid = pid
	return nil
}

// MarkExited records the exit once; later calls are ignored so a kill racing the natural exit is safe.
func (t *Task) MarkExited(status uint32, at time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.phase == PhaseStopped || t.phase == PhaseDeleted {
		return false
	}
	t.phase = PhaseStopped
	t.exitStatus = status
	t.exitedAt = at
	close(t.exited)
	return true
}

// MarkDeleted is only valid from created or stopped.
func (t *Task) MarkDeleted() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch t.phase {
	case PhaseRunning:
		return fmt.Errorf("task %s is running; kill it before delete: %w", t.ID, errdefs.ErrFailedPrecondition)
	case PhaseDeleted:
		return fmt.Errorf("task %s already deleted: %w", t.ID, errdefs.ErrNotFound)
	}
	if t.phase == PhaseCreated {
		t.exitStatus = 0
		t.exitedAt = time.Now()
		close(t.exited)
	}
	t.phase = PhaseDeleted
	return nil
}

// Exited is closed once the task has an exit status.
func (t *Task) Exited() <-chan struct{} { return t.exited }

func (t *Task) Exit() (uint32, time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exitStatus, t.exitedAt
}
